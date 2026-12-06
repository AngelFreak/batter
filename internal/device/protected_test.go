package device

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readDump(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// edit replaces exactly one occurrence of old in s.
func edit(t *testing.T, s, old, new string) string {
	t.Helper()
	if n := strings.Count(s, old); n != 1 {
		t.Fatalf("%q occurs %d times in the dump, want 1", old, n)
	}
	return strings.Replace(s, old, new, 1)
}

const (
	pixelDump = "window-visible-pixel8a-android17.txt"
	a06Dump   = "window-visible-a06-android16.txt"
	// The app windows in the two captures (Spectra on the Pixel, Wolfpack on
	// the A06), neither protected.
	pixelAppFlags = "fl=LAYOUT_IN_SCREEN LAYOUT_INSET_DECOR SPLIT_TOUCH HARDWARE_ACCELERATED DRAWS_SYSTEM_BAR_BACKGROUNDS"
	a06AppFlags   = "fl=81810100"
)

func TestParseProtectedRealDumps(t *testing.T) {
	for _, name := range []string{pixelDump, a06Dump} {
		if app, ok := parseProtected(readDump(t, name)); ok {
			t.Errorf("%s: detected %q, but nothing on screen is protected", name, app)
		}
	}
}

// The fixture app (a FLAG_SECURE activity) captured on both phones: the
// Pixel names the flag, the A06 prints it as hex.
func TestParseProtectedRealSecureDumps(t *testing.T) {
	for _, name := range []string{"window-visible-pixel8a-android17-secure.txt", "window-visible-a06-android16-secure.txt"} {
		app, ok := parseProtected(readDump(t, name))
		if !ok || app != "dk.vesperx.securefixture" {
			t.Errorf("%s: parseProtected = %q, %v; want dk.vesperx.securefixture, true", name, app, ok)
		}
	}
}

func TestParseProtectedFlagNames(t *testing.T) {
	dump := edit(t, readDump(t, pixelDump), pixelAppFlags, pixelAppFlags+" SECURE")
	app, ok := parseProtected(dump)
	if !ok || app != "com.vesperxlabs.spectra.phone" {
		t.Fatalf("parseProtected = %q, %v; want com.vesperxlabs.spectra.phone, true", app, ok)
	}
}

func TestParseProtectedHexFlags(t *testing.T) {
	for _, flags := range []string{"fl=81812100", "fl=0x81812100"} {
		dump := edit(t, readDump(t, a06Dump), a06AppFlags, flags)
		app, ok := parseProtected(dump)
		if !ok || app != "com.wolfpack.app" {
			t.Errorf("%s: parseProtected = %q, %v; want com.wolfpack.app, true", flags, app, ok)
		}
	}
}

// block builds one window block in the Pixel's format.
func block(header, display, pkg, flagLines, onScreen string) string {
	b := "  Window #0 Window{abc123 " + header + "}:\n"
	b += "    mDisplayId=" + display + " mSession=Session{1 2:u0a1}\n"
	if pkg != "" {
		b += "    mOwnerUid=10001 showForAllUsers=false package=" + pkg + " appop=NONE\n"
	}
	b += "    mAttrs={(0,0)(fillxfill) ty=BASE_APPLICATION\n"
	b += flagLines
	b += "      bhv=DEFAULT}\n"
	b += "    isOnScreen=" + onScreen + "\n"
	return b
}

func TestParseProtectedPins(t *testing.T) {
	const secure = "      fl=LAYOUT_IN_SCREEN SECURE\n"
	const plain = "      fl=LAYOUT_IN_SCREEN\n"
	head := "WINDOW MANAGER WINDOWS (dumpsys window windows)\n"
	cases := []struct {
		name    string
		dump    string
		wantApp string
		wantOK  bool
	}{
		{"secure app window", block("u0 com.bank/com.bank.Main", "0", "com.bank", secure, "true"), "com.bank", true},
		{"other display", block("u0 com.bank/com.bank.Main", "1", "com.bank", secure, "true"), "", false},
		{"not on screen", block("u0 com.bank/com.bank.Main", "0", "com.bank", secure, "false"), "", false},
		{"SECURE only on pfl", block("u0 com.bank/com.bank.Main", "0", "com.bank", plain+"      pfl=SECURE\n", "true"), "", false},
		{"SECURE only on sfl", block("u0 com.bank/com.bank.Main", "0", "com.bank", plain+"      sfl=SECURE\n", "true"), "", false},
		{"pfl and sfl before fl", block("u0 com.bank/com.bank.Main", "0", "com.bank", "      pfl=SECURE\n      sfl=SECURE\n"+plain, "true"), "", false},
		{"pfl with no fl line", block("u0 com.bank/com.bank.Main", "0", "com.bank", "      pfl=SECURE\n", "true"), "", false},
		{"SECURE as a substring", block("u0 com.bank/com.bank.Main", "0", "com.bank", "      fl=SECURE_X NOT_SECURE\n", "true"), "", false},
		{"SECURE only in nested params", block("u0 com.bank/com.bank.Main", "0", "com.bank", plain+"          fl=SECURE\n", "true"), "", false},
		{"letters-only name is not hex", block("u0 com.bank/com.bank.Main", "0", "com.bank", "      fl=EEEE\n", "true"), "", false},
		{"global trailer after the last window", block("u0 com.bank/com.bank.Main", "1", "com.bank", secure, "true") + "  mGlobalConfiguration={1.0}\n  mDisplayId=0 isOnScreen=true\n", "", false},
		{"hex without the bit", block("u0 com.bank/com.bank.Main", "0", "com.bank", "      fl=81810100\n", "true"), "", false},
		{"work profile user", block("u10 com.bank/com.bank.Main", "0", "com.bank", secure, "true"), "com.bank", true},
		{"name without slash, package line", block("u0 InputMethod", "0", "com.keyboard", secure, "true"), "com.keyboard", true},
		{"name without slash, no package", block("u0 InputMethod", "0", "", secure, "true"), "An app", true},
		{"name with slash, no package", block("u0 com.bank/com.bank.Main", "0", "", secure, "true"), "com.bank", true},
		{"topmost wins", block("u0 com.top/com.top.A", "0", "com.top", secure, "true") + block("u0 com.below/com.below.B", "0", "com.below", secure, "true"), "com.top", true},
		{"clean window above a protected one", block("u0 com.top/com.top.A", "0", "com.top", plain, "true") + block("u0 com.below/com.below.B", "0", "com.below", secure, "true"), "com.below", true},
		{"garbage", "error: closed\n\x00\xff fl=SECURE isOnScreen=true mDisplayId=0\n", "", false},
		{"empty", "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			app, ok := parseProtected(head + c.dump)
			if app != c.wantApp || ok != c.wantOK {
				t.Fatalf("parseProtected = %q, %v; want %q, %v", app, ok, c.wantApp, c.wantOK)
			}
		})
	}
}

// newProtectedManager returns a Manager whose fake adb lists the given serials
// and answers `dumpsys window visible` for each with the file dir/dump-SERIAL
// (empty if missing). Each dumpsys call holds dir/lock-SERIAL while it runs,
// sleeping dir/delay seconds if that file exists, and logs to dir/overlap if
// it finds the lock already taken.
func newProtectedManager(t *testing.T, serials ...string) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	var list strings.Builder
	list.WriteString("List of devices attached\n")
	for _, s := range serials {
		list.WriteString(s + "               device usb:1-1 product:p model:m device:d transport_id:1\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "devices"), []byte(list.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "adb")
	err := os.WriteFile(script, []byte(`#!/bin/sh
d="`+dir+`"
if [ "$1" = devices ]; then cat "$d/devices"; exit 0; fi
serial=$2
case "$*" in
  *"dumpsys window visible"*)
    if ! mkdir "$d/lock-$serial" 2>/dev/null; then echo "$serial" >> "$d/overlap"; fi
    if [ -f "$d/delay" ]; then sleep "$(cat "$d/delay")"; fi
    cat "$d/dump-$serial" 2>/dev/null
    rmdir "$d/lock-$serial" 2>/dev/null
    exit 0 ;;
esac
exit 1
`), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := &Manager{
		adb:          &ADB{adbPath: script, logger: logger, listTTL: time.Nanosecond},
		sessions:     make(map[string]*Session),
		sessionTiers: make(map[string]SessionTier),
		fullViewers:  make(map[string]int),
		logger:       logger,
	}
	return m, dir
}

func setDump(t *testing.T, dir, serial, dump string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "dump-"+serial), []byte(dump), 0o644); err != nil {
		t.Fatal(err)
	}
}

// protectedOf reads a device's protected_app the way the API does.
func protectedOf(t *testing.T, m *Manager, serial string) string {
	t.Helper()
	list, err := m.ListDevices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range list {
		if d.Serial == serial {
			return d.ProtectedApp
		}
	}
	t.Fatalf("%s not listed", serial)
	return ""
}

func waitProtected(t *testing.T, m *Manager, serial, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := protectedOf(t, m, serial)
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s protected_app = %q, want %q", serial, got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func secureDump(t *testing.T) string {
	return edit(t, readDump(t, a06Dump), a06AppFlags, "fl=81812100")
}

// deadSession is a Session whose stream has ended, as the health checker
// finds it.
func deadSession() *Session {
	done := make(chan struct{})
	close(done)
	audioDone := make(chan struct{})
	close(audioDone)
	return &Session{done: done, audioDone: audioDone, audioReady: make(chan struct{}), cancel: func() {}, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestProtectedWatcherSetsAndClears(t *testing.T) {
	m, dir := newProtectedManager(t, "S1", "S2")
	m.sessions["S1"] = &Session{}
	m.sessions["S2"] = &Session{}
	setDump(t, dir, "S1", secureDump(t))
	setDump(t, dir, "S2", readDump(t, pixelDump))
	stop := m.StartProtectedWatcher(5 * time.Millisecond)
	defer stop()

	waitProtected(t, m, "S1", "com.wolfpack.app")
	if got := protectedOf(t, m, "S2"); got != "" {
		t.Fatalf("S2 protected_app = %q, want none", got)
	}

	// The app leaves the screen: the next clean round clears it.
	setDump(t, dir, "S1", readDump(t, a06Dump))
	waitProtected(t, m, "S1", "")
}

func TestProtectedWatcherDropsEndedSession(t *testing.T) {
	m, dir := newProtectedManager(t, "S1")
	m.sessions["S1"] = deadSession()
	setDump(t, dir, "S1", secureDump(t))
	stop := m.StartProtectedWatcher(5 * time.Millisecond)
	defer stop()

	waitProtected(t, m, "S1", "com.wolfpack.app")

	// The health checker ends the session; the watcher's entry goes with it,
	// even though the phone still shows the protected app.
	m.cleanupDeadSessions()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := m.protectedApps()["S1"]; !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("watcher kept the entry for a session that ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := protectedOf(t, m, "S1"); got != "" {
		t.Fatalf("protected_app = %q after the session ended", got)
	}
}

func TestListDevicesHidesProtectedWithoutSession(t *testing.T) {
	m, _ := newProtectedManager(t, "S1")
	// A stale entry from a round that ran before the session ended.
	m.protected = map[string]string{"S1": "com.bank"}
	if got := protectedOf(t, m, "S1"); got != "" {
		t.Fatalf("protected_app = %q for a phone with no session", got)
	}
}

func TestProtectedWatcherRoundsDoNotOverlap(t *testing.T) {
	m, dir := newProtectedManager(t, "S1")
	m.sessions["S1"] = &Session{}
	setDump(t, dir, "S1", secureDump(t))
	// Each poll takes 50x the interval.
	if err := os.WriteFile(filepath.Join(dir, "delay"), []byte("0.25"), 0o644); err != nil {
		t.Fatal(err)
	}
	stop := m.StartProtectedWatcher(5 * time.Millisecond)
	defer stop()
	waitProtected(t, m, "S1", "com.wolfpack.app")
	time.Sleep(600 * time.Millisecond)
	stop()

	if b, err := os.ReadFile(filepath.Join(dir, "overlap")); err == nil {
		t.Fatalf("two polls of one phone ran at once (%d times)", strings.Count(string(b), "\n"))
	}
}
