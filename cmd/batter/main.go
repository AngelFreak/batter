package main

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/XpertaDK/batter/internal/api"
	"github.com/XpertaDK/batter/internal/api/handlers"
	"github.com/XpertaDK/batter/internal/auth"
	"github.com/XpertaDK/batter/internal/config"
	"github.com/XpertaDK/batter/internal/device"
	"github.com/XpertaDK/batter/internal/lan"
	"github.com/XpertaDK/batter/internal/migrate"
	"github.com/XpertaDK/batter/internal/vpn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	// Helper run as a profile's checker uid to see where its phones exit.
	if len(os.Args) > 1 && os.Args[1] == vpn.ExitIPSubcommand {
		os.Exit(vpn.ExitIPCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	// Run by the container's start script before anything listens.
	if len(os.Args) > 1 && os.Args[1] == lan.GuardSubcommand {
		os.Exit(lanGuard())
	}

	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
	}))

	// Connect to database and bring the schema up to date
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	db, err := handlers.ConnectDB(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	logger.Info("connected to database")

	if err := migrate.Up(ctx, db, logger); err != nil {
		logger.Error("failed to apply database migrations", "error", err)
		os.Exit(1)
	}

	// Initialize device manager
	dm, err := device.NewManager(device.ManagerConfig{
		ScrcpyServerPath:   cfg.ScrcpyServerPath,
		ScrcpyVersion:      cfg.ScrcpyVersion,
		ScreenshotCacheDir: cfg.DataDir,
		Logger:             logger,
	})
	if err != nil {
		logger.Error("failed to initialize device manager", "error", err)
		os.Exit(1)
	}

	// VPN profiles: each phone's traffic goes through one, each profile
	// with its own WireGuard tunnel and routing table.
	vpnSvc := &vpn.Service{DB: db, Logger: logger.With("component", "vpn")}
	if exe, err := os.Executable(); err == nil {
		vpnSvc.CheckExitAs = func(ctx context.Context, uid uint32) (string, error) {
			return vpn.ExitIPChecker(exe, cfg.VPNExitIPURL, uid)(ctx)
		}
	}

	// The phone network: phones on ethernet adapters, routed through their
	// VPN profiles, on the box NIC an admin picks (off until then). USB
	// phones are controlled only; they get no internet.
	phoneLAN, err := newPhoneLAN(cfg, db, dm, vpnSvc, logger.With("component", "lan"))
	if err != nil {
		logger.Error("invalid phone network addressing", "error", err)
		os.Exit(1)
	}

	// Initialize JWT manager
	jwtManager := auth.NewJWTManager(cfg.JWTSecret, cfg.JWTExpirySecs)

	// UDP is optional. A failed bind must not prevent WebSocket viewing.
	rtc, err := handlers.ListenRTC(cfg.RTCPort, cfg.RTCIP)
	if err != nil {
		logger.Warn("WebRTC unavailable, using WebSocket video", "error", err)
	} else if rtc != nil {
		defer rtc.Close()
		logger.Info("WebRTC listening", "udp_port", cfg.RTCPort)
	}

	// Set up router
	routerCfg := api.RouterConfig{
		RTC:            rtc,
		DeviceManager:  dm,
		DB:             db,
		JWTManager:     jwtManager,
		Logger:         logger,
		AllowedOrigins: cfg.AllowedOrigins,
		TrustedProxies: cfg.TrustedProxies,
		VPN:            vpnSvc,
		LAN:            phoneLAN,
	}
	router, err := api.NewRouter(routerCfg)
	if err != nil {
		logger.Error("failed to set up router", "error", err)
		os.Exit(1)
	}

	// Start session health checker (cleans up dead sessions every 30s)
	stopHealthCheck := dm.StartHealthChecker(30 * time.Second)
	stopProtectedWatch := dm.StartProtectedWatcher(3 * time.Second)

	// Bring up every profile: each tunnel comes up only once its kill
	// switch is in. The single-tunnel version's config becomes "Default".
	if err := vpnSvc.ImportLegacy(ctx, filepath.Join(cfg.DataDir, "wireguard.json")); err != nil {
		logger.Error("failed to import the previous version's VPN config", "error", err)
	}
	if err := vpnSvc.Sync(ctx); err != nil {
		logger.Error("failed to apply VPN profiles", "error", err)
	}

	// The phone network takes its port (profiles' tables are in by now),
	// fencing it before the NIC arrives. On shutdown it gives the NIC back.
	// Watch every tunnel's handshakes and say when one is dead. Its own
	// lifetime context: ctx above is only for startup.
	healthCtx, stopHealth := context.WithCancel(context.Background())
	healthDone := vpnSvc.WatchHealth(healthCtx, 30*time.Second)

	lanCtx, stopLAN := context.WithCancel(context.Background())
	lanDone := make(chan struct{})
	go func() {
		defer close(lanDone)
		phoneLAN.Run(lanCtx)
	}()

	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		logger.Error("failed to listen", "addr", addr, "error", err)
		os.Exit(1)
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger.Info("starting batter server", "addr", addr)
	serveErr := serve(sigCtx, newHTTPServer(router), ln, shutdownDrainTimeout)

	// Teardown order: stop taking requests (done by serve), then device
	// sessions, then the DB pool that in-flight handlers were still using.
	logger.Info("shutting down...")
	stopLAN()
	<-lanDone
	stopHealth()
	<-healthDone
	stopHealthCheck()
	stopProtectedWatch()
	dm.Shutdown()
	db.Close()

	if serveErr != nil {
		logger.Error("server error", "error", serveErr)
		os.Exit(1)
	}
	logger.Info("shutdown complete")
}

// newPhoneLAN sets up the phone network's controller. It reaches the box's
// NICs through the box's network namespace (the container runs with pid:
// host); without that the network is reported unavailable.
func newPhoneLAN(cfg *config.Config, db *pgxpool.Pool, dm *device.Manager, vpnSvc *vpn.Service, logger *slog.Logger) (*lan.Controller, error) {
	n, err := lan.ParseNetwork(cmp.Or(cfg.PhoneLAN, lan.DefaultAddr), cmp.Or(cfg.PhoneLANPool, defaultPool(cfg)))
	if err != nil {
		return nil, err
	}
	return &lan.Controller{
		Net:      n,
		Leases:   &lan.Leases{DB: db, Net: n},
		Ports:    &lan.PortSetting{DB: db},
		Host:     &lan.HostNet{NS: "/proc/1/ns/net", PID: os.Getpid(), AllowVeth: lan.AllowVethFromEnv()},
		Firewall: &lan.Firewall{Iface: lan.Iface, Net: n, Logger: logger},
		ADB:      dm.ADB(),
		Profiles: vpnSvc,
		Logger:   logger,
	}, nil
}

// defaultPool is the default DHCP pool for the default address; a custom
// PHONE_LAN without PHONE_LAN_POOL gets the upper half of its subnet.
func defaultPool(cfg *config.Config) string {
	if cfg.PhoneLAN == "" {
		return lan.DefaultPool
	}
	return ""
}

// lanGuard fences the phone network's port if it is already in Batter's
// namespace when the container starts; see lan.Guard.
func lanGuard() int {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := lan.Guard(ctx, nil, logger); err != nil {
		logger.Error("phone network not fenced", "error", err)
		return 1
	}
	return 0
}

// shutdownDrainTimeout bounds how long in-flight HTTP requests may finish
// after SIGTERM. Keep it under compose's stop_grace_period, leaving room for
// device session teardown.
const shutdownDrainTimeout = 10 * time.Second

// newHTTPServer returns the HTTP server with connection-level timeouts.
// There's deliberately no ReadTimeout/WriteTimeout: those bound the whole
// request, which would cut off large APK uploads and WebSocket streams.
func newHTTPServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// serve runs srv on ln until ctx is cancelled, then stops accepting
// connections and waits up to drainTimeout for in-flight requests. Hijacked
// connections (WebSockets) aren't waited for; device teardown ends them.
func serve(ctx context.Context, srv *http.Server, ln net.Listener, drainTimeout time.Duration) error {
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	select {
	case err := <-errCh:
		return err // Serve never returns nil before Shutdown
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("draining requests: %w", err)
	}
	return nil
}
