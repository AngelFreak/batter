package device

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Protected screens.
//
// An app can mark a window FLAG_SECURE (banking apps, password managers,
// Signal's screen security). Android draws such a window only on secure
// displays, and from Android 12 a capture started over adb can't get one, so
// scrcpy streams it as black. Batter can't show it; it can say why. A watcher
// polls `dumpsys window visible` for every phone with a session and records
// the app behind a protected window on the phone's own screen.

const (
	// flagSecure is WindowManager.LayoutParams.FLAG_SECURE.
	flagSecure = 0x2000
	// protectedPollTimeout bounds one dumpsys call.
	protectedPollTimeout = 3 * time.Second
	// protectedPollConcurrency caps the adb processes one round runs at once.
	protectedPollConcurrency = 4
	// unnamedProtectedApp labels a protected window that names no package.
	unnamedProtectedApp = "An app"
)

// windowHeader matches the line that opens a window block, for any user:
// "  Window #4 Window{89aef6c u0 com.example/com.example.MainActivity}:".
var windowHeader = regexp.MustCompile(`^\s*Window #\d+ Window\{[0-9a-f]+ u\d+ (.*)\}:\s*$`)

// parseProtected reports the app behind the first protected window in a
// `dumpsys window visible` dump. A window counts when it is on display 0 (the
// phone's own screen), is on screen, and its flags include FLAG_SECURE.
//
// Windows are dumped top of the z-order first, so the first match is the
// topmost protected window. Anything the parser doesn't recognise counts as
// not protected: a wrong guess must never raise a false alarm.
func parseProtected(dump string) (app string, ok bool) {
	var b protectedBlock
	for line := range strings.Lines(dump) {
		if m := windowHeader.FindStringSubmatch(line); m != nil {
			if app, ok := b.result(); ok {
				return app, true
			}
			b = protectedBlock{open: true, name: m[1]}
			continue
		}
		if b.open && !b.closed {
			b.add(line)
		}
	}
	return b.result()
}

// protectedBlock collects the facts parseProtected needs from one window
// block.
type protectedBlock struct {
	open, display0, onScreen, secure, sawFlags bool
	// closed is set at the block's "isOnScreen=" line, its last fact; what
	// follows the last window is the dump's global trailer, not window state.
	closed    bool
	name, pkg string
}

func (b *protectedBlock) add(line string) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return
	}
	// The window's own flags are the block's first line starting "fl=";
	// later ones belong to nested params (per-rotation overrides), and
	// "pfl=" and "sfl=" are other flag sets.
	if v, isFlags := strings.CutPrefix(fields[0], "fl="); isFlags {
		if !b.sawFlags {
			b.sawFlags = true
			b.secure = flagsSecure(append([]string{v}, fields[1:]...))
		}
		return
	}
	for _, f := range fields {
		switch {
		case f == "mDisplayId=0":
			b.display0 = true
		case strings.HasPrefix(f, "isOnScreen="):
			b.onScreen = f == "isOnScreen=true"
			b.closed = true
		case strings.HasPrefix(f, "package=") && b.pkg == "":
			b.pkg = strings.TrimPrefix(f, "package=")
		}
	}
}

func (b *protectedBlock) result() (string, bool) {
	if !b.open || !b.display0 || !b.onScreen || !b.secure {
		return "", false
	}
	if b.pkg != "" {
		return b.pkg, true
	}
	if pkg, _, found := strings.Cut(b.name, "/"); found && pkg != "" {
		return pkg, true
	}
	return unnamedProtectedApp, true
}

// flagsSecure reads an "fl=" value in either format Android prints: flag
// names ("NOT_FOCUSABLE SECURE ...", Pixel) or one hex word ("21002138" or
// "0x21002138", Samsung).
func flagsSecure(tokens []string) bool {
	for _, t := range tokens {
		if t == "SECURE" {
			return true
		}
	}
	// A lone hex word: it must carry a 0x prefix or a digit, so a lone flag
	// name made of A-F letters is never read as a number.
	if len(tokens) == 1 {
		t := tokens[0]
		hex := strings.TrimPrefix(strings.TrimPrefix(t, "0x"), "0X")
		if hex != t || strings.ContainsAny(hex, "0123456789") {
			if v, err := strconv.ParseUint(hex, 16, 32); err == nil {
				return v&flagSecure != 0
			}
		}
	}
	return false
}

// StartProtectedWatcher polls every phone with a session for a protected
// window, every interval, and returns the function that stops it.
//
// Rounds never overlap: a slow round delays the next rather than stacking adb
// processes. Each round replaces the whole map, so a phone whose session
// ended, however it ended, drops out within one round.
func (m *Manager) StartProtectedWatcher(interval time.Duration) context.CancelFunc {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			m.pollProtected(ctx)
			timer.Reset(interval)
		}
	}()
	m.logger.Info("protected-screen watcher started", "interval", interval.String())
	return cancel
}

// pollProtected runs one round. Lock rule: m.mu is held only to snapshot the
// serials, never across an adb call, and never together with protectedMu.
func (m *Manager) pollProtected(ctx context.Context) {
	m.mu.RLock()
	serials := make([]string, 0, len(m.sessions))
	for serial := range m.sessions {
		serials = append(serials, serial)
	}
	m.mu.RUnlock()

	found := make(map[string]string)
	var foundMu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, protectedPollConcurrency)
	for _, serial := range serials {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			pctx, cancel := context.WithTimeout(ctx, protectedPollTimeout)
			defer cancel()
			out, err := m.adb.Shell(pctx, serial, "dumpsys", "window", "visible")
			if err != nil {
				return
			}
			if app, ok := parseProtected(string(out)); ok {
				foundMu.Lock()
				found[serial] = app
				foundMu.Unlock()
			}
		}()
	}
	wg.Wait()

	m.protectedMu.Lock()
	m.protected = found
	m.protectedMu.Unlock()
}

// protectedApps returns a copy of the latest round's results.
func (m *Manager) protectedApps() map[string]string {
	m.protectedMu.Lock()
	defer m.protectedMu.Unlock()
	out := make(map[string]string, len(m.protected))
	for k, v := range m.protected {
		out[k] = v
	}
	return out
}
