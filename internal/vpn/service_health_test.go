package vpn

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// Tunnel health on the wired path: Service with a real database, the fake
// system serving scripted `wg show dump` output (the handshake source) and
// a fake clock.

// logBuf collects log lines for assertions.
type logBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *logBuf) count(substr string) int { return strings.Count(l.String(), substr) }

// clock is a settable fake time.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) set(secs int) {
	c.mu.Lock()
	c.t = at(secs)
	c.mu.Unlock()
}

type healthEnv struct {
	svc   *Service
	sys   *fakeSystem
	clock *clock
	logs  *logBuf
}

func newHealthEnv(t *testing.T, sys *fakeSystem) *healthEnv {
	t.Helper()
	e := &healthEnv{sys: sys, clock: &clock{t: t0}, logs: &logBuf{}}
	e.svc = &Service{
		DB:     testDB(t, ""),
		Run:    sys.run,
		Logger: slog.New(slog.NewTextHandler(e.logs, nil)),
		Now:    e.clock.now,
	}
	return e
}

// serve sets the dump: one line per peer (handshake at hs seconds, -1 =
// never; tx bytes), with the sample's peer key.
func (e *healthEnv) serve(hs int, tx int64) {
	h := int64(0)
	if hs >= 0 {
		h = at(hs).Unix()
	}
	e.sys.mu.Lock()
	e.sys.dump = fmt.Sprintf("%s\t%s\t51820\toff\n%s\t%s\t192.0.2.1:51820\t0.0.0.0/0,::/0\t%d\t0\t%d\t25\n",
		testPriv, testPub, testPub, testPSK, h, tx)
	e.sys.mu.Unlock()
}

// round sets the clock and runs one health check.
func (e *healthEnv) round(t *testing.T, secs, hs int, tx int64) {
	t.Helper()
	e.clock.set(secs)
	e.serve(hs, tx)
	if !e.svc.CheckHealth(context.Background()) {
		t.Fatalf("CheckHealth at %ds skipped", secs)
	}
}

func (e *healthEnv) tunnel(t *testing.T, id string) TunnelHealth {
	t.Helper()
	p, err := e.svc.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if p.Tunnel == nil {
		t.Fatalf("profile %s has no tunnel health", id)
	}
	return *p.Tunnel
}

// killTunnel takes every enabled profile from up to down: a handshake at
// base, then tx rising with no handshake. It ends at base+250.
func (e *healthEnv) killTunnel(t *testing.T, base int) {
	t.Helper()
	e.round(t, base, base, 1000)
	e.round(t, base+190, base, 1000)
	e.round(t, base+220, base, 1148)
	e.round(t, base+250, base, 1296)
}

func TestCheckHealthReportsADeadTunnelOnce(t *testing.T) {
	e := newHealthEnv(t, &fakeSystem{})
	ctx := context.Background()
	p, err := e.svc.Create(ctx, "PL1", sample, true)
	if err != nil {
		t.Fatal(err)
	}
	addDevice(t, e.svc.DB, "PHONE1")
	assign(t, e.svc.DB, "PHONE1", p.ID)
	if got := e.tunnel(t, p.ID); got.State != TunnelUnknown {
		t.Fatalf("before any check: %q, want unknown", got.State)
	}
	if !strings.Contains(e.logs.String(), "tunnel configured; waiting for a handshake") {
		t.Errorf("apply log doesn't say it's waiting for a handshake:\n%s", e.logs)
	}

	e.round(t, 1000, 1000, 1000)
	if got := e.tunnel(t, p.ID); got.State != TunnelUp {
		t.Fatalf("fresh handshake: %q, want up", got.State)
	}
	e.round(t, 1190, 1000, 1000)
	e.round(t, 1220, 1000, 1148)
	e.round(t, 1250, 1000, 1296)
	got := e.tunnel(t, p.ID)
	if got.State != TunnelDown || got.Reason != ReasonNoHandshake ||
		got.LastHandshake == nil || !got.LastHandshake.Equal(at(1000)) ||
		got.DownSince == nil || !got.DownSince.Equal(at(1250)) {
		t.Fatalf("tunnel %+v, want down/no_handshake since 1250, last handshake 1000", got)
	}
	if !e.svc.DownProfiles()[p.ID] {
		t.Error("DownProfiles doesn't hold the profile")
	}
	list, err := e.svc.List(ctx)
	if err != nil || len(list) != 1 || list[0].Tunnel == nil || list[0].Tunnel.State != TunnelDown {
		t.Fatalf("List: %+v, %v", list, err)
	}
	// More rounds, tx flat or rising: still down, no more warnings.
	e.round(t, 1280, 1000, 1296)
	e.round(t, 1310, 1000, 1444)
	if n := e.logs.count("tunnel down: no handshake"); n != 1 {
		t.Errorf("%d 'tunnel down' warnings, want 1:\n%s", n, e.logs)
	}
	line := e.logs.String()
	if !strings.Contains(line, "level=WARN") || !strings.Contains(line, "phones=1") ||
		!strings.Contains(line, "profile=PL1") || !strings.Contains(line, "last_handshake="+at(1000).Format(time.RFC3339)) {
		t.Errorf("warning lacks level, profile, phones or handshake:\n%s", line)
	}
	for _, secret := range []string{testPriv, testPSK} {
		if strings.Contains(line, secret) {
			t.Fatalf("a key reached the log:\n%s", line)
		}
	}

	// The server answers again.
	e.round(t, 1340, 1335, 1600)
	if got := e.tunnel(t, p.ID); got.State != TunnelUp || got.DownSince != nil {
		t.Errorf("after recovery: %+v", got)
	}
	if e.svc.DownProfiles()[p.ID] {
		t.Error("still in DownProfiles after recovery")
	}
	if n := e.logs.count("tunnel back up"); n != 1 || !strings.Contains(e.logs.String(), "down_for=1m30s") {
		t.Errorf("%d recoveries logged, want 1 with down_for=1m30s:\n%s", n, e.logs)
	}
}

func TestCheckHealthRunsOnlyReadCommands(t *testing.T) {
	e := newHealthEnv(t, &fakeSystem{})
	if _, err := e.svc.Create(context.Background(), "PL1", sample, true); err != nil {
		t.Fatal(err)
	}
	e.sys.reset()
	e.round(t, 1000, 1000, 1000)
	e.sys.mu.Lock()
	defer e.sys.mu.Unlock()
	for _, c := range e.sys.log {
		if c != "ip -o link show wg0" && c != "wg show wg0 dump" {
			t.Errorf("health check ran %q", c)
		}
	}
	if len(e.sys.log) != 2 {
		t.Errorf("ran %q, want the two reads", e.sys.log)
	}
}

func TestApplyFailureIsDownBeforeAnyCheck(t *testing.T) {
	for _, fail := range []string{"nft", "ip rule add", "wg setconf"} {
		t.Run(fail, func(t *testing.T) {
			e := newHealthEnv(t, &fakeSystem{fail: fail})
			p, err := e.svc.Create(context.Background(), "PL1", sample, true)
			if err != nil {
				t.Fatal(err)
			}
			if p.Tunnel == nil || p.Tunnel.State != TunnelDown || p.Tunnel.Reason != ReasonApplyFailed {
				t.Fatalf("tunnel %+v, want down/apply_failed", p.Tunnel)
			}
			if !e.svc.DownProfiles()[p.ID] {
				t.Error("not in DownProfiles")
			}
			if !strings.Contains(e.logs.String(), "tunnel down: not applied") {
				t.Errorf("no warning:\n%s", e.logs)
			}
			// The apply path runs no extra query: its context belongs to
			// the profiles still to apply.
			if strings.Contains(e.logs.String(), "phones=") {
				t.Errorf("apply-failure warning counted phones:\n%s", e.logs)
			}
			// A probe doesn't paper over it.
			e.round(t, 1000, 1000, 1000)
			if got := e.tunnel(t, p.ID); got.Reason != ReasonApplyFailed {
				t.Errorf("after a check: %+v, want apply_failed kept", got)
			}
		})
	}
}

func TestDisableAndDeleteEndTheOutage(t *testing.T) {
	e := newHealthEnv(t, &fakeSystem{})
	ctx := context.Background()
	p, err := e.svc.Create(ctx, "PL1", sample, true)
	if err != nil {
		t.Fatal(err)
	}
	e.killTunnel(t, 1000)
	off := false
	got, err := e.svc.Update(ctx, p.ID, ProfileUpdate{Enabled: &off})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tunnel != nil || e.svc.DownProfiles()[p.ID] {
		t.Errorf("disabled profile still has health %+v / is down", got.Tunnel)
	}
	if !strings.Contains(e.logs.String(), "tunnel down ended: profile disabled") {
		t.Errorf("no 'ended' log on disable:\n%s", e.logs)
	}

	q, err := e.svc.Create(ctx, "PL2", profileConf("10.65.0.1"), true)
	if err != nil {
		t.Fatal(err)
	}
	// q is in slot 1 (wg1); kill it the same way (PL1, disabled, isn't probed).
	e.killTunnel(t, 2000)
	if !e.svc.DownProfiles()[q.ID] {
		t.Fatal("PL2 not down")
	}
	if _, err := e.svc.Delete(ctx, q.ID); err != nil {
		t.Fatal(err)
	}
	if e.svc.DownProfiles()[q.ID] {
		t.Error("deleted profile still down")
	}
	if !strings.Contains(e.logs.String(), "tunnel down ended: profile deleted") {
		t.Errorf("no 'ended' log on delete:\n%s", e.logs)
	}
}

func TestReapplyKeepsTheOutageOpenUntilUp(t *testing.T) {
	e := newHealthEnv(t, &fakeSystem{})
	ctx := context.Background()
	p, err := e.svc.Create(ctx, "PL1", sample, true)
	if err != nil {
		t.Fatal(err)
	}
	e.killTunnel(t, 1000)
	e.clock.set(1300)
	conf := profileConf("10.64.0.9")
	got, err := e.svc.Update(ctx, p.ID, ProfileUpdate{Config: &conf})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tunnel.State != TunnelUnknown || got.Tunnel.DownSince == nil {
		t.Fatalf("after re-apply %+v, want unknown with the outage open", got.Tunnel)
	}
	e.round(t, 1330, -1, 0)
	e.round(t, 1360, 1355, 500)
	if n := e.logs.count("tunnel back up"); n != 1 {
		t.Errorf("%d recoveries logged, want 1:\n%s", n, e.logs)
	}
}

func TestProbeFailureKeepsTheLastState(t *testing.T) {
	e := newHealthEnv(t, &fakeSystem{})
	p, err := e.svc.Create(context.Background(), "PL1", sample, true)
	if err != nil {
		t.Fatal(err)
	}
	e.killTunnel(t, 1000)
	e.sys.mu.Lock()
	e.sys.fail = "wg show"
	e.sys.mu.Unlock()
	e.round(t, 1280, 1000, 1296)
	e.round(t, 1310, 1000, 1296)
	got := e.tunnel(t, p.ID)
	if got.State != TunnelDown || !got.CheckedAt.Equal(at(1250)) {
		t.Errorf("after failed probes %+v, want down, checked_at 1250", got)
	}
	if n := e.logs.count("tunnel health check failed"); n != 1 {
		t.Errorf("%d probe-failure warnings, want 1:\n%s", n, e.logs)
	}
	if got.Stale {
		t.Errorf("stale after 60 s: %+v", got)
	}
	e.clock.set(1250 + int(StaleCheckAfter/time.Second) + 1)
	if got := e.tunnel(t, p.ID); !got.Stale || got.State != TunnelDown {
		t.Errorf("last check over %v ago: %+v, want down and stale", StaleCheckAfter, got)
	}
	if strings.Contains(e.logs.String(), testPriv) {
		t.Fatal("a key reached the log")
	}
}

func TestCheckHealthSkipsWhileProfilesAreBusy(t *testing.T) {
	e := newHealthEnv(t, &fakeSystem{})
	e.svc.mu.Lock()
	skipped := !e.svc.CheckHealth(context.Background())
	e.svc.mu.Unlock()
	if !skipped {
		t.Error("CheckHealth ran while s.mu was held")
	}
}

func TestWatchHealthRetriesWhileProfilesAreBusy(t *testing.T) {
	// A request holding the profiles when the round starts must not cost
	// the round: the watcher retries shortly instead of waiting a period.
	e := newHealthEnv(t, &fakeSystem{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := e.svc.Create(ctx, "PL1", sample, true); err != nil {
		t.Fatal(err)
	}
	e.serve(-1, 0)
	e.sys.reset()
	busy := make(chan struct{}, 1)
	e.svc.onHealthBusy = func() {
		select {
		case busy <- struct{}{}:
		default:
		}
	}
	e.svc.mu.Lock()
	done := e.svc.WatchHealth(ctx, time.Hour)
	select {
	case <-busy: // the first attempt found it busy
	case <-time.After(10 * time.Second):
		e.svc.mu.Unlock()
		t.Fatal("the watcher never tried")
	}
	e.svc.mu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	for !e.sys.has("wg show wg0 dump") {
		if time.Now().After(deadline) {
			t.Fatal("no health check ran after the profiles were free")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestHangingProbeCostsOnlyItsProfile(t *testing.T) {
	old := healthProbeTimeout
	healthProbeTimeout = 200 * time.Millisecond
	defer func() { healthProbeTimeout = old }()
	e := newHealthEnv(t, &fakeSystem{})
	ctx := context.Background()
	p1, err := e.svc.Create(ctx, "PL1", sample, true)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := e.svc.Create(ctx, "PL2", sample, true)
	if err != nil {
		t.Fatal(err)
	}
	e.serve(-1, 0)
	e.sys.hangOn("wg show wg0 dump")
	ran := make(chan bool, 1)
	go func() { ran <- e.svc.CheckHealth(ctx) }()
	select {
	case ok := <-ran:
		if !ok {
			t.Fatal("round with a hanging probe didn't run")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a hanging probe held the round")
	}
	e.sys.hangOn() // reading a profile shows live wg status too
	if got := e.tunnel(t, p2.ID); got.State == TunnelUnknown || got.CheckedAt == nil {
		t.Errorf("profile after the hanging one: %+v, want checked", got)
	}
	if got := e.tunnel(t, p1.ID); got.State != TunnelUnknown {
		t.Errorf("hanging profile: %q, want its last state (unknown)", got.State)
	}
	if n := e.logs.count("tunnel health check failed"); n != 1 {
		t.Errorf("%d probe-failure warnings, want 1:\n%s", n, e.logs)
	}
}

func TestRoundBudgetBoundsTheLockAndResumes(t *testing.T) {
	oldProbe, oldBudget := healthProbeTimeout, healthRoundBudget
	healthProbeTimeout, healthRoundBudget = 200*time.Millisecond, 300*time.Millisecond
	defer func() { healthProbeTimeout, healthRoundBudget = oldProbe, oldBudget }()
	e := newHealthEnv(t, &fakeSystem{})
	ctx := context.Background()
	var ids []string
	for _, name := range []string{"PL1", "PL2", "PL3"} {
		p, err := e.svc.Create(ctx, name, sample, true)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
	}
	e.serve(-1, 0)
	hangs := []string{"wg show wg0 dump", "wg show wg1 dump"}
	checked := func(id string) bool {
		e.sys.hangOn() // reading a profile shows live wg status too
		return e.tunnel(t, id).CheckedAt != nil
	}
	// wg0 and wg1 hang: the round spends its budget on them and stops.
	e.sys.hangOn(hangs...)
	start := time.Now()
	e.svc.CheckHealth(ctx)
	if held := time.Since(start); held > 2*time.Second {
		t.Errorf("round held the profiles %v with a %v budget", held, healthRoundBudget)
	}
	if checked(ids[2]) {
		t.Fatal("PL3 checked in the first round; the test needs the budget to run out first")
	}
	// The next round starts where the last stopped, so PL3 is reached.
	e.sys.hangOn(hangs...)
	e.svc.CheckHealth(ctx)
	if !checked(ids[2]) {
		t.Error("PL3 never checked: a round that runs out of time must resume, not restart")
	}
}

func TestWatchHealthKeepsItsPeriod(t *testing.T) {
	// Rounds start every period, not every period after the last ended:
	// slow rounds mustn't stretch detection.
	old := healthProbeTimeout
	healthProbeTimeout = 300 * time.Millisecond
	defer func() { healthProbeTimeout = old }()
	e := newHealthEnv(t, &fakeSystem{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := e.svc.Create(ctx, "PL1", sample, true); err != nil {
		t.Fatal(err)
	}
	e.sys.reset()
	e.sys.hangOn("wg show wg0 dump") // each round takes 300 ms
	done := e.svc.WatchHealth(ctx, 500*time.Millisecond)
	time.Sleep(2900 * time.Millisecond) // rounds due at 0, 0.5, … 2.5 s: 6
	cancel()
	<-done
	e.sys.mu.Lock()
	rounds := 0
	for _, c := range e.sys.log {
		if c == "ip -o link show wg0" {
			rounds++
		}
	}
	e.sys.mu.Unlock()
	// A period counted from each round's end gives 4 (every 0.8 s).
	if rounds < 5 {
		t.Errorf("%d rounds in 2.9 s with a 0.5 s period, want 6", rounds)
	}
}

func TestWatchHealthSkipsATickMissedDuringARound(t *testing.T) {
	// A round longer than the period must not be followed by another at
	// once (the tick that came due meanwhile): the next waits for a tick.
	old := healthProbeTimeout
	healthProbeTimeout = 600 * time.Millisecond
	defer func() { healthProbeTimeout = old }()
	e := newHealthEnv(t, &fakeSystem{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := e.svc.Create(ctx, "PL1", sample, true); err != nil {
		t.Fatal(err)
	}
	e.sys.reset()
	e.sys.hangOn("wg show wg0 dump") // each round takes 600 ms
	done := e.svc.WatchHealth(ctx, 200*time.Millisecond)
	time.Sleep(3 * time.Second)
	cancel()
	<-done
	e.sys.mu.Lock()
	var starts []time.Time
	for i, c := range e.sys.log {
		if c == "ip -o link show wg0" {
			starts = append(starts, e.sys.when[i])
		}
	}
	e.sys.mu.Unlock()
	if len(starts) < 3 {
		t.Fatalf("%d rounds, want at least 3", len(starts))
	}
	// Back to back would be 600 ms apart; waiting for the next tick, 800.
	for i := 1; i < len(starts); i++ {
		if gap := starts[i].Sub(starts[i-1]); gap < 700*time.Millisecond {
			t.Errorf("round %d started %v after the previous: a catch-up round", i, gap)
		}
	}
}

func TestWatchHealthStopsWhenCancelled(t *testing.T) {
	e := newHealthEnv(t, &fakeSystem{})
	ctx, cancel := context.WithCancel(context.Background())
	done := e.svc.WatchHealth(ctx, time.Hour)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("WatchHealth didn't stop")
	}
}

func TestHealthIsRaceFree(t *testing.T) {
	e := newHealthEnv(t, &fakeSystem{})
	ctx := context.Background()
	p, err := e.svc.Create(ctx, "PL1", sample, true)
	if err != nil {
		t.Fatal(err)
	}
	e.serve(1000, 1000)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 10 {
				switch i {
				case 0:
					e.svc.CheckHealth(ctx)
				case 1:
					_, _ = e.svc.List(ctx)
				case 2:
					on := j%2 == 0
					_, _ = e.svc.Update(ctx, p.ID, ProfileUpdate{Enabled: &on})
				case 3:
					_ = e.svc.DownProfiles()
				}
			}
		}()
	}
	wg.Wait()
}
