package device

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/XpertaDK/batter/internal/device/scrcpytest"
)

// fakePhoneManager runs a real Manager against test/fakeadb.
func fakePhoneManager(t *testing.T) *Manager {
	t.Helper()
	bin := t.TempDir()
	if out, err := exec.Command("go", "build", "-o", filepath.Join(bin, "adb"), "../../test/fakeadb").CombinedOutput(); err != nil {
		t.Fatalf("build fakeadb: %v\n%s", err, out)
	}
	t.Setenv("FAKEADB_DIR", t.TempDir())
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	scrcpy := filepath.Join(t.TempDir(), "scrcpy-server")
	if err := os.WriteFile(scrcpy, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(ManagerConfig{ScrcpyServerPath: scrcpy, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Shutdown)
	return m
}

func TestUpgradeReusesSessionAtSameQualityAndRestartsAtAnother(t *testing.T) {
	m := fakePhoneManager(t)
	ctx := context.Background()
	if _, err := m.StartSession(ctx, "FAKE01", TierOptions(TierThumbnail)); err != nil {
		t.Fatal(err)
	}
	if q := m.GetSessionQuality("FAKE01"); q != "" {
		t.Fatalf("thumbnail session reports quality %q", q)
	}

	medium, err := m.UpgradeSession(ctx, "FAKE01", QualityMedium, false)
	if err != nil {
		t.Fatal(err)
	}
	if q := m.GetSessionQuality("FAKE01"); q != QualityMedium {
		t.Fatalf("quality %q after upgrade, want medium", q)
	}
	// A second viewer at the same level shares the running session.
	again, err := m.UpgradeSession(ctx, "FAKE01", QualityMedium, false)
	if err != nil || again != medium {
		t.Fatalf("same-level upgrade restarted the session (%v)", err)
	}
	// A viewer switching level restarts it, for everyone (latest wins), and
	// doesn't count as another viewer.
	high, err := m.UpgradeSession(ctx, "FAKE01", QualityHigh, true)
	if err != nil || high == medium {
		t.Fatalf("level change didn't restart the session (%v)", err)
	}
	if q := m.GetSessionQuality("FAKE01"); q != QualityHigh {
		t.Fatalf("quality %q, want high", q)
	}
	// Two viewers counted, so one leaving keeps full quality.
	if _, err := m.DowngradeSession(ctx, "FAKE01"); err != nil {
		t.Fatal(err)
	}
	if m.GetSessionTier("FAKE01") != TierFull || m.GetSession("FAKE01") != high {
		t.Fatal("one of two viewers leaving dropped full quality")
	}
}

func TestColdMobileUpgradeSharesEncoderAndCountsViewers(t *testing.T) {
	m := fakePhoneManager(t)
	ctx := context.Background()
	first, err := m.UpgradeSession(ctx, "FAKE01", QualityMobile, false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.UpgradeSession(ctx, "FAKE01", QualityMobile, false)
	if err != nil || second != first || m.GetSessionQuality("FAKE01") != QualityMobile {
		t.Fatalf("mobile session was not shared: %v", err)
	}
	if remaining, err := m.DowngradeSession(ctx, "FAKE01"); err != nil || remaining != first {
		t.Fatalf("first viewer leaving interrupted the second: %v", err)
	}
	if _, err := m.DowngradeSession(ctx, "FAKE01"); err != nil || m.GetSessionTier("FAKE01") != TierThumbnail {
		t.Fatalf("last viewer leaving did not restore thumbnails: %v", err)
	}
}

func TestAdaptVideoRatePreservesCeilingAndOtherViewers(t *testing.T) {
	s, dev, _ := startFakeSession(t, scrcpytest.NewADB(t), FullOptions(QualityMobile))
	m := &Manager{
		logger:         s.logger,
		sessions:       map[string]*Session{s.Serial: s},
		sessionTiers:   map[string]SessionTier{s.Serial: TierFull},
		sessionQuality: map[string]Quality{s.Serial: QualityMobile},
		fullViewers:    map[string]int{s.Serial: 1},
	}
	dev.WriteAudioHeader(t, scrcpytest.CodecOpus)
	if !waitAudio(t, s).Available {
		t.Fatal("no audio")
	}
	audio := s.SubscribeAudio("rtc")
	video := s.SubscribeVideo("rtc")
	s.ClaimControl("rtc")
	scrcpytest.WritePacket(t, dev.Video, 1000|scrcpytest.FlagKeyFrame, []byte{0x65})
	recv(t, video, "keyframe")

	adapt := func(session *Session, down bool) {
		t.Helper()
		if err := m.AdaptVideoRate(context.Background(), session, down); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(want []byte) {
		t.Helper()
		dev.Control.SetReadDeadline(time.Now().Add(2 * time.Second))
		got := make([]byte, len(want))
		if _, err := io.ReadFull(dev.Control, got); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("control got %x (%v), want %x", got, err, want)
		}
	}
	rateMsg := func(rate int) []byte {
		return binary.BigEndian.AppendUint32([]byte{128}, uint32(rate))
	}
	// A following clipboard message acts as a barrier for the control reader.
	reply := func(rate int) {
		t.Helper()
		if _, err := dev.Control.Write(append(rateMsg(rate), 0, 0, 0, 0, 1, 'x')); err != nil {
			t.Fatal(err)
		}
		select {
		case <-s.ClipboardCh():
		case <-time.After(2 * time.Second):
			t.Fatal("lost clipboard after bitrate reply")
		}
	}
	checkRate := func(want int) <-chan struct{} {
		t.Helper()
		got, changed := s.VideoRate()
		if got != want || m.GetSession(s.Serial) != s || m.GetSessionQuality(s.Serial) != QualityMobile || !s.IsAlive() {
			t.Fatalf("target %d, want %d on the original mobile session", got, want)
		}
		return changed
	}
	adapt(s, true) // Stock server must receive no extended commands.
	reply(0)
	s.SubscribeVideo("grid")
	adapt(s, true)
	s.UnsubscribeVideo("grid")
	m.fullViewers[s.Serial] = 2
	adapt(s, true)
	m.fullViewers[s.Serial] = 1
	adapt(&Session{Serial: s.Serial}, true)
	adapt(s, false) // ceiling
	if err := s.RequestRecoveryFrame(); err != nil {
		t.Fatal(err)
	}
	expect([]byte{129}) // No rate commands or encoder resets before the sync request.

	changed := checkRate(mobileBitRate)
	adapt(s, true)
	expect(rateMsg(400000))
	checkRate(mobileBitRate)
	reply(6000000) // unrelated response while waiting
	reply(-1)
	reply(400000) // stale response after rejection
	if checkRate(mobileBitRate) != changed {
		t.Fatal("notified on rejection")
	}
	adapt(s, true)
	expect(rateMsg(400000))
	reply(400000)
	select {
	case <-changed:
	default:
		t.Fatal("missing rate notification")
	}
	changed = checkRate(400000)
	adapt(s, true) // floor
	adapt(s, false)
	expect(rateMsg(mobileBitRate))
	reply(mobileBitRate)
	if checkRate(mobileBitRate) == changed {
		t.Fatal("missing recovery notification")
	}

	// The same subscribers and control socket must still work without a new IDR.
	scrcpytest.WritePacket(t, dev.Video, 2000, []byte{0x41})
	if got := recv(t, video, "delta"); got[12] != 0x41 {
		t.Fatal("lost delta")
	}
	scrcpytest.WritePacket(t, dev.Audio, 20000, []byte{0xfc, 0xff, 0xfe})
	recv(t, audio, "audio")
	if err := s.WriteControl([]byte{4, 0}); err != nil {
		t.Fatal(err)
	}
	expect([]byte{4, 0})
}
