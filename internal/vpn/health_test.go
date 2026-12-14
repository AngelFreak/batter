package vpn

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// These tests drive the health tracker with scripted samples (the fake
// handshake source) and a fake clock: no DB, no commands, no sleeps.

var t0 = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

const stale = DefaultStaleAfter

// at is t0 plus secs seconds.
func at(secs int) time.Time { return t0.Add(time.Duration(secs) * time.Second) }

// peerAt is one peer's sample: handshake at hs seconds (-1 = never), tx bytes.
func peerAt(key string, hs int, tx int64) peerSample {
	sm := peerSample{key: key, tx: tx}
	if hs >= 0 {
		sm.handshake = at(hs)
	}
	return sm
}

// script feeds one profile's probes to a tracker that applied it at t0.
type script struct {
	t           *testing.T
	h           *healthTracker
	transitions []transition
}

func newScript(t *testing.T) *script {
	s := &script{t: t, h: &healthTracker{}}
	s.h.reset("p", t0)
	return s
}

// probe observes peers at now (seconds) and returns the profile health.
func (s *script) probe(now int, peers ...peerSample) TunnelHealth {
	s.t.Helper()
	tr, ok := s.h.observe("p", probeResult{peers: peers}, at(now), stale)
	if ok {
		s.transitions = append(s.transitions, tr)
	}
	return s.h.get("p")
}

func (s *script) want(now int, want string, peers ...peerSample) TunnelHealth {
	s.t.Helper()
	got := s.probe(now, peers...)
	if got.State != want {
		s.t.Fatalf("at %ds: state %q, want %q (%+v)", now, got.State, want, got)
	}
	return got
}

func TestHealthFreshHandshakeIsUpWithinMargin(t *testing.T) {
	// Handshake at 1000 s; the tunnel was applied long before.
	for _, c := range []struct {
		age  int
		want string
	}{{0, TunnelUp}, {179, TunnelUp}, {180, TunnelUp}, {181, TunnelUp}, {182, TunnelIdle}} {
		s := newScript(t)
		s.probe(1000, peerAt("A", 1000, 500))
		s.want(1000+c.age, c.want, peerAt("A", 1000, 500))
	}
}

func TestHealthDeadTunnelIsDownAfterConfirmation(t *testing.T) {
	// Last handshake at 1000 s; the server then stops answering while phones
	// keep sending: tx keeps rising, the handshake stays at 1000.
	s := newScript(t)
	s.want(1000, TunnelUp, peerAt("A", 1000, 1000))
	s.want(1190, TunnelIdle, peerAt("A", 1000, 1000)) // nothing sent yet
	// tx rose between two probes both past the session's life: evidence,
	// but unconfirmed: connecting.
	s.want(1220, TunnelConnecting, peerAt("A", 1000, 1148))
	h := s.want(1250, TunnelDown, peerAt("A", 1000, 1296))
	if h.Reason != ReasonNoHandshake {
		t.Errorf("reason %q, want %q", h.Reason, ReasonNoHandshake)
	}
	if h.LastHandshake == nil || !h.LastHandshake.Equal(at(1000)) {
		t.Errorf("last_handshake %v, want %v", h.LastHandshake, at(1000))
	}
	if h.DownSince == nil || !h.DownSince.Equal(at(1250)) {
		t.Errorf("down_since %v, want %v", h.DownSince, at(1250))
	}
	if h.CheckedAt == nil || !h.CheckedAt.Equal(at(1250)) {
		t.Errorf("checked_at %v, want %v", h.CheckedAt, at(1250))
	}
	if len(h.Peers) != 1 || h.Peers[0].State != TunnelDown || h.Peers[0].PublicKey != "A" {
		t.Errorf("peers %+v", h.Peers)
	}
}

func TestHealthIdleTunnelWithFlatTxStaysIdle(t *testing.T) {
	s := newScript(t)
	s.want(1000, TunnelUp, peerAt("A", 1000, 1000))
	for now := 1200; now < 5000; now += 30 {
		s.want(now, TunnelIdle, peerAt("A", 1000, 1000))
	}
	if len(s.transitions) != 0 {
		t.Errorf("transitions %+v, want none", s.transitions)
	}
}

func TestHealthFirstPacketAfterLongIdleIsNotAnOutage(t *testing.T) {
	// Idle for hours, then a phone sends just before a probe: the probe sees
	// the initiation (tx up) but not yet the answer.
	s := newScript(t)
	s.want(1000, TunnelUp, peerAt("A", 1000, 1000))
	s.want(9000, TunnelIdle, peerAt("A", 1000, 1000))
	s.want(9030, TunnelConnecting, peerAt("A", 1000, 1148))
	// The server answered right after: a new handshake by the next probe.
	s.want(9060, TunnelUp, peerAt("A", 9031, 5000))
	for _, tr := range s.transitions {
		if tr.to == TunnelDown {
			t.Fatalf("went down: %+v", s.transitions)
		}
	}
}

func TestHealthResponderTrafficWithPromptHandshakeIsUp(t *testing.T) {
	// The peer initiates; our handshake responses are counted in tx too.
	s := newScript(t)
	s.want(1000, TunnelUp, peerAt("A", 1000, 1000))
	s.want(1300, TunnelIdle, peerAt("A", 1000, 1000))
	s.want(1330, TunnelConnecting, peerAt("A", 1000, 1092)) // a response sent
	s.want(1360, TunnelUp, peerAt("A", 1331, 1400))
}

func TestHealthBurstThenQuietOnNewProfileIsDownAfterGrace(t *testing.T) {
	// Applied at t0, never answers. Phones send a burst; WireGuard retries
	// for about 90 s and goes quiet. The evidence must outlive the quiet.
	s := newScript(t)
	s.want(0, TunnelConnecting, peerAt("A", -1, 0))
	s.want(30, TunnelConnecting, peerAt("A", -1, 740))  // evidence at 30
	s.want(60, TunnelConnecting, peerAt("A", -1, 1480)) // still within grace
	s.want(90, TunnelConnecting, peerAt("A", -1, 1924))
	s.want(120, TunnelConnecting, peerAt("A", -1, 1924)) // quiet from here
	s.want(150, TunnelConnecting, peerAt("A", -1, 1924))
	s.want(180, TunnelConnecting, peerAt("A", -1, 1924))
	s.want(181, TunnelConnecting, peerAt("A", -1, 1924))
	h := s.want(182, TunnelDown, peerAt("A", -1, 1924))
	if h.LastHandshake != nil {
		t.Errorf("last_handshake %v, want never (nil)", h.LastHandshake)
	}
}

func TestHealthNeverHandshakedAgesFromApplyNot1970(t *testing.T) {
	s := newScript(t)
	s.want(10, TunnelConnecting, peerAt("A", -1, 0))
	s.want(100, TunnelConnecting, peerAt("A", -1, 0))
	s.want(200, TunnelIdle, peerAt("A", -1, 0)) // nothing tried to send
}

func TestHealthGrowthInASessionsLastSecondsIsNotEvidence(t *testing.T) {
	// Handshake at 1000. Data sent between probes at 1170 and 1200 may have
	// ridden the session's last seconds, so it doesn't count.
	s := newScript(t)
	s.want(1170, TunnelUp, peerAt("A", 1000, 1000))
	s.want(1200, TunnelIdle, peerAt("A", 1000, 9000))
	s.want(1230, TunnelIdle, peerAt("A", 1000, 9000))
	s.want(1260, TunnelIdle, peerAt("A", 1000, 9000))
}

func TestHealthDownIsStickyAndRecoversOnce(t *testing.T) {
	s := newScript(t)
	s.want(1000, TunnelUp, peerAt("A", 1000, 1000))
	s.want(1190, TunnelIdle, peerAt("A", 1000, 1000))
	s.want(1220, TunnelConnecting, peerAt("A", 1000, 1148))
	s.want(1250, TunnelDown, peerAt("A", 1000, 1296))
	// WireGuard pauses its retries: tx flat. Still down.
	for now := 1280; now < 2000; now += 30 {
		s.want(now, TunnelDown, peerAt("A", 1000, 1296))
	}
	s.want(2000, TunnelUp, peerAt("A", 1995, 2000))
	var downs, ups int
	for _, tr := range s.transitions {
		switch tr.to {
		case TunnelDown:
			downs++
		case TunnelUp:
			ups++
			if tr.downFor != 750*time.Second {
				t.Errorf("down_for %v, want 750s", tr.downFor)
			}
		}
	}
	if downs != 1 || ups != 1 {
		t.Errorf("down transitions %d, up %d; want 1 and 1: %+v", downs, ups, s.transitions)
	}
	if h := s.h.get("p"); h.DownSince != nil {
		t.Errorf("down_since %v after recovery, want nil", h.DownSince)
	}
}

func TestHealthEvidenceIsClearedOnRecovery(t *testing.T) {
	s := newScript(t)
	s.want(1000, TunnelUp, peerAt("A", 1000, 1000))
	s.want(1190, TunnelIdle, peerAt("A", 1000, 1000))
	s.want(1220, TunnelConnecting, peerAt("A", 1000, 1148))
	s.want(1250, TunnelDown, peerAt("A", 1000, 1296))
	s.want(1280, TunnelUp, peerAt("A", 1270, 1400))
	// Idle again afterwards, with nothing sent: idle, not down.
	s.want(1500, TunnelIdle, peerAt("A", 1270, 1400))
	s.want(1530, TunnelIdle, peerAt("A", 1270, 1400))
}

func TestHealthEstablishedTunnelBlindSpot(t *testing.T) {
	// Lost replies soon after a handshake: retries end before 180 s, while
	// a session could still exist, so they don't count: idle. The next
	// packet after the session's life is evidence.
	s := newScript(t)
	s.want(1000, TunnelUp, peerAt("A", 1000, 1000))
	s.want(1030, TunnelUp, peerAt("A", 1000, 1600))
	s.want(1060, TunnelUp, peerAt("A", 1000, 2200))
	s.want(1110, TunnelUp, peerAt("A", 1000, 2600))
	s.want(1200, TunnelIdle, peerAt("A", 1000, 2600))
	s.want(1230, TunnelConnecting, peerAt("A", 1000, 2748))
	s.want(1260, TunnelDown, peerAt("A", 1000, 2748))
}

func TestHealthCounterResetIsABaselineNotEvidence(t *testing.T) {
	s := newScript(t)
	s.want(1000, TunnelUp, peerAt("A", 1000, 5000))
	s.want(1200, TunnelIdle, peerAt("A", 1000, 5000))
	s.want(1230, TunnelIdle, peerAt("A", 1000, 100)) // went back: recreated
	s.want(1260, TunnelIdle, peerAt("A", 1000, 100))
}

func TestHealthConfirmationNeedsTimeForARetry(t *testing.T) {
	// Two probes a moment apart (a round right after a slow one) must not
	// confirm: the handshake's answer may still be on its way.
	s := newScript(t)
	s.want(1000, TunnelUp, peerAt("A", 1000, 1000))
	s.want(1190, TunnelIdle, peerAt("A", 1000, 1000))
	s.want(1220, TunnelConnecting, peerAt("A", 1000, 1148))
	s.want(1221, TunnelConnecting, peerAt("A", 1000, 1148))
	s.want(1229, TunnelConnecting, peerAt("A", 1000, 1296))
	s.want(1230, TunnelDown, peerAt("A", 1000, 1296))
}

func TestHealthCounterResetClearsEvidence(t *testing.T) {
	// Confirmed down, then the counter goes back (interface recreated) and
	// stays flat: the old evidence no longer applies.
	s := newScript(t)
	s.want(1000, TunnelUp, peerAt("A", 1000, 1000))
	s.want(1190, TunnelIdle, peerAt("A", 1000, 1000))
	s.want(1220, TunnelConnecting, peerAt("A", 1000, 1148))
	s.want(1250, TunnelDown, peerAt("A", 1000, 1296))
	s.want(1280, TunnelIdle, peerAt("A", 1000, 100))
	s.want(1310, TunnelIdle, peerAt("A", 1000, 100))
}

func TestHealthQuietPeerAfterReapplyDoesNotEndAnOutage(t *testing.T) {
	// A is dead, B answers: degraded. After a re-apply, B handshakes again
	// and A is merely quiet (no handshake, nothing sent). That is no proof A
	// recovered, so the outage stays open and nothing says "back up".
	s, h := downAt(t, []string{"A", "B"}, map[string]bool{"A": true})
	if h.State != TunnelDegraded {
		t.Fatalf("before re-apply: %q, want degraded", h.State)
	}
	s.h.reset("p", at(1300))
	s.want(1300, TunnelConnecting, peerAt("A", -1, 0), peerAt("B", 1300, 148))
	h = s.probe(1490, peerAt("A", -1, 0), peerAt("B", 1485, 600))
	if h.State == TunnelUp || h.DownSince == nil {
		t.Errorf("one quiet peer after re-apply: %q, down_since %v; want not up, outage open", h.State, h.DownSince)
	}
	for _, tr := range s.transitions {
		if tr.downFor > 0 {
			t.Errorf("outage ended (%v) without the quiet peer answering", tr.downFor)
		}
	}
	h = s.probe(1520, peerAt("A", 1515, 148), peerAt("B", 1485, 748))
	if h.State != TunnelUp || h.DownSince != nil {
		t.Errorf("both peers answering: %q, down_since %v; want up, closed", h.State, h.DownSince)
	}
}

func TestHealthPeersKeepSeparateBaselines(t *testing.T) {
	// B's growth must not count as A's, nor A's flat counter hide B's.
	s := newScript(t)
	s.probe(1000, peerAt("A", 1000, 1000), peerAt("B", 1000, 50))
	s.probe(1190, peerAt("A", 1000, 1000), peerAt("B", 1000, 50))
	s.probe(1220, peerAt("A", 1000, 1000), peerAt("B", 1000, 198))
	h := s.probe(1250, peerAt("A", 1000, 1000), peerAt("B", 1000, 346))
	if h.Peers[0].State != TunnelIdle || h.Peers[1].State != TunnelDown {
		t.Fatalf("peers %+v, want A idle, B down", h.Peers)
	}
	if h.State != TunnelDegraded {
		t.Errorf("profile %q, want degraded", h.State)
	}
}

// downAt drives a peer set to the point where peers in dead are down and
// the rest are up, and returns the profile health.
func downAt(t *testing.T, keys []string, dead map[string]bool) (*script, TunnelHealth) {
	s := newScript(t)
	sample := func(now, hsAlive int, tx int64) []peerSample {
		var out []peerSample
		for _, k := range keys {
			if dead[k] {
				out = append(out, peerAt(k, 1000, tx))
			} else {
				out = append(out, peerAt(k, hsAlive, tx))
			}
		}
		return out
	}
	s.probe(1000, sample(1000, 1000, 1000)...)
	s.probe(1190, sample(1190, 1185, 1000)...)
	s.probe(1220, sample(1220, 1215, 1148)...)
	h := s.probe(1250, sample(1250, 1245, 1296)...)
	return s, h
}

func TestHealthProfileDownOnlyWhenEveryPeerIsDown(t *testing.T) {
	// Single peer, dead: down.
	if _, h := downAt(t, []string{"A"}, map[string]bool{"A": true}); h.State != TunnelDown {
		t.Errorf("one dead peer of one: %q, want down", h.State)
	}
	// Two peers splitting 0/1 + 128/1, one dead: degraded.
	if _, h := downAt(t, []string{"A", "B"}, map[string]bool{"A": true}); h.State != TunnelDegraded {
		t.Errorf("one dead peer of two: %q, want degraded", h.State)
	}
	// Asymmetric split 0/1 + 128/2 + 192/2 with the big half dead: still
	// only degraded, and not in the down set.
	s, h := downAt(t, []string{"A", "B", "C"}, map[string]bool{"A": true})
	if h.State != TunnelDegraded {
		t.Errorf("asymmetric split, 0/1 dead: %q, want degraded", h.State)
	}
	if s.h.down()["p"] {
		t.Error("a degraded profile is in the down set")
	}
	// All dead: down, and in the down set.
	s, h = downAt(t, []string{"A", "B", "C"}, map[string]bool{"A": true, "B": true, "C": true})
	if h.State != TunnelDown || !s.h.down()["p"] {
		t.Errorf("all dead: %q (down set %v), want down", h.State, s.h.down())
	}
}

func TestHealthProfileHandshakeIsTheNewestPeers(t *testing.T) {
	s := newScript(t)
	h := s.probe(1000, peerAt("A", 900, 1), peerAt("B", 990, 1), peerAt("C", -1, 0))
	if h.LastHandshake == nil || !h.LastHandshake.Equal(at(990)) {
		t.Errorf("last_handshake %v, want %v", h.LastHandshake, at(990))
	}
}

func TestHealthEscalationLogsDegradedThenDownThenRecovery(t *testing.T) {
	s := newScript(t)
	alive := func(now int, tx int64) peerSample { return peerAt("B", now-5, tx) }
	s.probe(1000, peerAt("A", 1000, 1000), peerAt("B", 1000, 1000))
	s.probe(1190, peerAt("A", 1000, 1000), alive(1190, 1000))
	s.probe(1220, peerAt("A", 1000, 1148), alive(1220, 1100))
	if h := s.probe(1250, peerAt("A", 1000, 1296), alive(1250, 1200)); h.State != TunnelDegraded {
		t.Fatalf("state %q, want degraded", h.State)
	}
	// B dies too.
	s.probe(1500, peerAt("A", 1000, 1500), peerAt("B", 1245, 1300))
	s.probe(1530, peerAt("A", 1000, 1648), peerAt("B", 1245, 1448))
	if h := s.probe(1560, peerAt("A", 1000, 1796), peerAt("B", 1245, 1596)); h.State != TunnelDown {
		t.Fatalf("state %q, want down", h.State)
	}
	s.probe(1590, peerAt("A", 1000, 1944), peerAt("B", 1245, 1744)) // still down
	s.probe(1620, peerAt("A", 1615, 2000), peerAt("B", 1615, 2000)) // both back
	var got []string
	for _, tr := range s.transitions {
		got = append(got, tr.from+"->"+tr.to)
	}
	want := []string{"connecting->degraded", "degraded->down", "down->up"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("logged transitions %v, want %v", got, want)
	}
	if h := s.h.get("p"); h.DownSince != nil {
		t.Errorf("down_since %v after recovery", h.DownSince)
	}
}

func TestHealthDownToDegradedIsLogged(t *testing.T) {
	s, _ := downAt(t, []string{"A", "B"}, map[string]bool{"A": true, "B": true})
	s.transitions = nil
	h := s.probe(1280, peerAt("A", 1000, 1400), peerAt("B", 1275, 1500))
	if h.State != TunnelDegraded || len(s.transitions) != 1 || s.transitions[0].from != TunnelDown {
		t.Errorf("state %q, transitions %+v; want one down->degraded", h.State, s.transitions)
	}
}

func TestHealthReapplyResetsSamplingButKeepsTheOutage(t *testing.T) {
	s := newScript(t)
	s.want(1000, TunnelUp, peerAt("A", 1000, 1000))
	s.want(1190, TunnelIdle, peerAt("A", 1000, 1000))
	s.want(1220, TunnelConnecting, peerAt("A", 1000, 1148))
	s.want(1250, TunnelDown, peerAt("A", 1000, 1296))
	// Re-applied at 1300: fresh interface, counters from zero.
	s.h.reset("p", at(1300))
	if h := s.h.get("p"); h.State != TunnelUnknown || h.DownSince == nil || !h.DownSince.Equal(at(1250)) {
		t.Fatalf("after reset %+v, want unknown with down_since kept", h)
	}
	if s.h.down()["p"] {
		t.Error("still in the down set right after a re-apply")
	}
	// Evidence was cleared: within grace it's connecting, not down.
	s.want(1330, TunnelConnecting, peerAt("A", -1, 148))
	s.want(1360, TunnelConnecting, peerAt("A", -1, 296))
	// It comes up: the outage that began before the re-apply ends, once.
	s.transitions = nil
	s.want(1390, TunnelUp, peerAt("A", 1385, 900))
	if len(s.transitions) != 1 || s.transitions[0].downFor != 140*time.Second {
		t.Errorf("transitions %+v, want one recovery after 140s", s.transitions)
	}
}

func TestHealthInterfaceMissingOrNotUpIsNotRunning(t *testing.T) {
	for _, res := range []probeResult{{missing: true}, {notUp: true}} {
		h := &healthTracker{}
		h.reset("p", t0)
		tr, ok := h.observe("p", res, at(30), stale)
		got := h.get("p")
		if got.State != TunnelDown || got.Reason != ReasonNotRunning || !ok || tr.to != TunnelDown {
			t.Errorf("%+v: health %+v, logged %v", res, got, ok)
		}
	}
}

func TestHealthApplyFailureIsDownAtOnce(t *testing.T) {
	h := &healthTracker{}
	h.reset("p", t0)
	tr, ok := h.applyFailed("p", t0)
	if !ok || tr.to != TunnelDown {
		t.Fatalf("transition %+v, logged %v", tr, ok)
	}
	if got := h.get("p"); got.State != TunnelDown || got.Reason != ReasonApplyFailed {
		t.Errorf("health %+v", got)
	}
	if !h.down()["p"] {
		t.Error("not in the down set")
	}
}

func TestHealthProbeFailureLogsOncePerStreak(t *testing.T) {
	h := &healthTracker{}
	h.reset("p", t0)
	if !h.probeFailed("p") || h.probeFailed("p") || h.probeFailed("p") {
		t.Error("want true once, then false")
	}
	h.observe("p", probeResult{peers: []peerSample{peerAt("A", 0, 1)}}, at(10), stale)
	if !h.probeFailed("p") {
		t.Error("a new streak after a good probe should log again")
	}
}

func TestHealthDropReportsAnOpenOutage(t *testing.T) {
	h := &healthTracker{}
	h.reset("p", t0)
	if h.drop("p") {
		t.Error("no outage open, drop says there was")
	}
	h.reset("p", t0)
	h.applyFailed("p", t0)
	if !h.drop("p") {
		t.Error("outage open, drop says there wasn't")
	}
	if got := h.get("p"); got.State != TunnelUnknown {
		t.Errorf("after drop %+v, want unknown", got)
	}
}

func TestHealthSnapshotsShareNoMemory(t *testing.T) {
	s := newScript(t)
	h := s.probe(1000, peerAt("A", 1000, 1))
	*h.LastHandshake = time.Time{}
	h.Peers[0].State = "tampered"
	if again := s.h.get("p"); again.LastHandshake.IsZero() || again.Peers[0].State != TunnelUp {
		t.Errorf("tracker changed through a snapshot: %+v", again)
	}
}

// probeRun scripts the probe's two commands and records what ran.
type probeRun struct {
	link, linkErrOut string
	dump             string
	dumpErr          bool
	ran              []string
}

func (p *probeRun) run(_ context.Context, _ string, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	p.ran = append(p.ran, cmd)
	switch {
	case strings.HasPrefix(cmd, "ip -o link show "):
		if p.linkErrOut != "" {
			return []byte(p.linkErrOut), errors.New("exit status 1")
		}
		return []byte(p.link), nil
	case strings.HasPrefix(cmd, "wg show ") && strings.HasSuffix(cmd, " dump"):
		if p.dumpErr {
			return []byte("PRIVATEKEYMATERIAL\tsecret"), errors.New("exit status 1")
		}
		return []byte(p.dump), nil
	}
	return nil, errors.New("unexpected command " + cmd)
}

const upLink = "5: wg0: <POINTOPOINT,NOARP,UP,LOWER_UP> mtu 1420 qdisc noqueue state UNKNOWN\n"

func probeCfg(t *testing.T, keys ...string) *Config {
	t.Helper()
	cfg := &Config{}
	for _, k := range keys {
		cfg.Peers = append(cfg.Peers, Peer{PublicKey: k})
	}
	return cfg
}

func dumpOf(lines ...string) string {
	return "PRIVKEY\tPUBKEY\t51820\toff\n" + strings.Join(lines, "\n") + "\n"
}

func TestProbeReadsHandshakeAndTx(t *testing.T) {
	p := &probeRun{link: upLink, dump: dumpOf(
		"KEYA\tPSK\t192.0.2.1:51820\t0.0.0.0/0\t1765713600\t1000\t2000\t25",
		"KEYB\t(none)\t(none)\t10.0.0.0/8\t0\t0\t148\toff",
	)}
	res, err := (&tunnels{run: p.run, logger: quiet}).probe(context.Background(), 0, probeCfg(t, "KEYA", "KEYB"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.peers) != 2 || res.peers[0].key != "KEYA" || res.peers[0].tx != 2000 ||
		!res.peers[0].handshake.Equal(time.Unix(1765713600, 0)) ||
		!res.peers[1].handshake.IsZero() || res.peers[1].tx != 148 {
		t.Errorf("probe %+v", res)
	}
	// It runs only the two read-only commands.
	want := []string{"ip -o link show wg0", "wg show wg0 dump"}
	if strings.Join(p.ran, "|") != strings.Join(want, "|") {
		t.Errorf("ran %q, want only %q", p.ran, want)
	}
}

func TestProbeInterfaceStates(t *testing.T) {
	tn := func(p *probeRun) *tunnels { return &tunnels{run: p.run, logger: quiet} }
	cfg := probeCfg(t, "KEYA")

	missing := &probeRun{linkErrOut: `Device "wg0" does not exist.`}
	if res, err := tn(missing).probe(context.Background(), 0, cfg); err != nil || !res.missing {
		t.Errorf("missing: %+v, %v", res, err)
	}
	down := &probeRun{link: "5: wg0: <POINTOPOINT,NOARP> mtu 1420 state DOWN\n"}
	if res, err := tn(down).probe(context.Background(), 0, cfg); err != nil || !res.notUp {
		t.Errorf("not up: %+v, %v", res, err)
	}
	if len(down.ran) != 1 {
		t.Errorf("read the dump of a down interface: %q", down.ran)
	}
}

func TestProbeFailuresAreErrorsNotOutages(t *testing.T) {
	cfg := probeCfg(t, "KEYA", "KEYB")
	full := dumpOf(
		"KEYA\t(none)\t(none)\t0.0.0.0/0\t0\t0\t0\toff",
		"KEYB\t(none)\t(none)\t0.0.0.0/0\t0\t0\t0\toff",
	)
	for name, p := range map[string]*probeRun{
		"ip fails":           {linkErrOut: "RTNETLINK answers: Operation not permitted"},
		"no flags":           {link: "garbage\n"},
		"wg fails":           {link: upLink, dumpErr: true},
		"header only":        {link: upLink, dump: "PRIVKEY\tPUBKEY\t51820\toff\n"},
		"peer missing":       {link: upLink, dump: dumpOf("KEYA\t(none)\t(none)\t0.0.0.0/0\t0\t0\t0\toff")},
		"short line":         {link: upLink, dump: dumpOf("KEYA\t(none)", "KEYB\t(none)\t(none)\t0.0.0.0/0\t0\t0\t0\toff")},
		"bad counter":        {link: upLink, dump: strings.Replace(full, "\t0\t0\t0\toff", "\tx\t0\t0\toff", 1)},
		"negative handshake": {link: upLink, dump: strings.Replace(full, "\t0\t0\t0\toff", "\t-5\t0\t0\toff", 1)},
	} {
		res, err := (&tunnels{run: p.run, logger: quiet}).probe(context.Background(), 0, cfg)
		if !errors.Is(err, errProbe) {
			t.Errorf("%s: %+v, %v; want errProbe", name, res, err)
			continue
		}
		if strings.Contains(err.Error(), "PRIVATEKEYMATERIAL") || strings.Contains(err.Error(), "PRIVKEY") {
			t.Errorf("%s: error carries command output: %v", name, err)
		}
	}
}

func TestProbeCancelledIsAnErrorEvenIfOutputSaysMissing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := &probeRun{linkErrOut: `Device "wg0" does not exist.`}
	if _, err := (&tunnels{run: p.run, logger: quiet}).probe(ctx, 0, probeCfg(t, "KEYA")); !errors.Is(err, errProbe) {
		t.Errorf("cancelled probe: %v, want errProbe", err)
	}
}
