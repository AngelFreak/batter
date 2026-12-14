package vpn

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Tunnel health: whether a profile's WireGuard tunnel is actually carrying
// traffic, as opposed to its interface merely existing. See
// plans/2026-12-14-vpn-tunnel-health.md for the reasoning.
//
// A keypair can't carry data once it is older than REJECT_AFTER_TIME (180 s)
// after the handshake that made it, so while a peer has had no handshake for
// longer than that, everything WireGuard sends it is handshake traffic. The
// kernel counts that traffic in the peer's tx_bytes. tx_bytes rising in such
// a sessionless interval, with still no handshake at a later probe, means
// handshakes are being tried and not completing: the tunnel is down.

// Tunnel states.
const (
	TunnelUnknown    = "unknown"    // not checked since it was (re)applied
	TunnelUp         = "up"         // a handshake within the last 3 minutes
	TunnelConnecting = "connecting" // handshaking: just applied, or tried but not confirmed failed yet
	TunnelIdle       = "idle"       // no recent handshake, and nothing has tried to send
	TunnelDegraded   = "degraded"   // some peers down, not all
	TunnelDown       = "down"       // no traffic gets through
)

// Reasons a tunnel is down.
const (
	ReasonNoHandshake = "no_handshake"
	ReasonNotRunning  = "not_running"
	ReasonApplyFailed = "apply_failed"
)

const (
	// DefaultStaleAfter is WireGuard's REJECT_AFTER_TIME: a handshake older
	// than this can't carry data.
	DefaultStaleAfter = 180 * time.Second
	// handshakeMargin covers `wg show dump` truncating handshake times to
	// whole seconds.
	handshakeMargin = time.Second
	// StaleCheckAfter is how old the last successful check may be before
	// the state is reported stale: several missed 30 s rounds.
	StaleCheckAfter = 3 * time.Minute
	// confirmAfter is the least time between first seeing a sessionless
	// send and confirming it: WireGuard retries an unanswered initiation
	// every 5 s, so this spans at least one retry.
	confirmAfter = 10 * time.Second
	// healthQueryTimeout bounds each database query a health round makes
	// (loading the profiles, counting a profile's phones for a log line).
	healthQueryTimeout = 3 * time.Second
	// healthBusyRetries is how often a watcher round retries, after a short
	// random wait, when an apply or request holds the profiles.
	healthBusyRetries = 10
	healthRetryMin    = 250 * time.Millisecond
	healthRetryJitter = time.Second
)

var (
	// healthProbeTimeout bounds one profile's probe, so a hanging command
	// costs that profile's check only.
	healthProbeTimeout = 5 * time.Second
	// healthRoundBudget bounds how long one round holds the profiles.
	// Profiles it didn't reach go first next round.
	healthRoundBudget = 15 * time.Second
)

// TunnelHealth is a profile's tunnel state for admins.
type TunnelHealth struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// LastHandshake is the newest handshake among the profile's peers; nil
	// means never (since the tunnel was last applied).
	LastHandshake *time.Time `json:"last_handshake,omitempty"`
	// DownSince is when the current outage (down or degraded) began.
	DownSince *time.Time `json:"down_since,omitempty"`
	// CheckedAt is the last successful check.
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	// Stale says checks have stopped succeeding: CheckedAt is older than
	// StaleCheckAfter by the server's clock, so the state may be out of
	// date. Not set for apply_failed, which is never re-checked.
	Stale bool         `json:"stale,omitempty"`
	Peers []PeerHealth `json:"peers"`
}

// PeerHealth is one peer's tunnel state.
type PeerHealth struct {
	PublicKey     string     `json:"public_key"`
	State         string     `json:"state"`
	LastHandshake *time.Time `json:"last_handshake,omitempty"`
}

// copy returns h with no memory shared with the tracker.
func (h TunnelHealth) copy() TunnelHealth {
	h.LastHandshake = copyTime(h.LastHandshake)
	h.DownSince = copyTime(h.DownSince)
	h.CheckedAt = copyTime(h.CheckedAt)
	peers := make([]PeerHealth, len(h.Peers))
	for i, p := range h.Peers {
		p.LastHandshake = copyTime(p.LastHandshake)
		peers[i] = p
	}
	h.Peers = peers
	return h
}

func copyTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// peerSample is one peer's counters from `wg show <iface> dump`.
type peerSample struct {
	key       string
	handshake time.Time // zero = never
	tx        int64
}

// probeResult is what a health probe found. Peers are in config order.
type probeResult struct {
	missing bool // the interface does not exist
	notUp   bool // it exists without the UP flag
	peers   []peerSample
}

// errProbe means the probe couldn't tell; it's never a sign the tunnel is
// down. Its text never includes command output: `wg show dump` output
// carries the private and preshared keys.
var errProbe = errors.New("tunnel health probe failed")

func probeErr(what string) error { return errors.Join(errProbe, errors.New(what)) }

// probe reads the slot's interface flags and its peers' handshakes and
// transmit counters. It runs only `ip -o link show` and `wg show dump`.
// Every configured peer must be in the dump, or the probe fails.
func (t *tunnels) probe(ctx context.Context, s Slot, cfg *Config) (probeResult, error) {
	run := t.run
	if run == nil {
		run = Exec
	}
	iface := s.iface()
	out, err := run(ctx, "", "ip", "-o", "link", "show", iface)
	if err != nil {
		if ctx.Err() == nil && strings.Contains(string(out), "does not exist") {
			return probeResult{missing: true}, nil
		}
		return probeResult{}, probeErr("ip link show " + iface + " failed")
	}
	i := strings.IndexByte(string(out), '<')
	j := strings.IndexByte(string(out), '>')
	if i < 0 || j < i {
		return probeResult{}, probeErr("ip link show " + iface + ": no flags")
	}
	if !strings.Contains(","+string(out[i+1:j])+",", ",UP,") {
		return probeResult{notUp: true}, nil
	}

	out, err = run(ctx, "", "wg", "show", iface, "dump")
	if err != nil {
		return probeResult{}, probeErr("wg show " + iface + " dump failed")
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		return probeResult{}, probeErr("wg show " + iface + " dump: no peers")
	}
	byKey := map[string]peerSample{}
	for _, line := range lines[1:] {
		f := strings.Split(line, "\t")
		if len(f) < 8 {
			return probeResult{}, probeErr("wg show " + iface + " dump: short line")
		}
		hs, err1 := strconv.ParseInt(f[4], 10, 64)
		tx, err2 := strconv.ParseInt(f[6], 10, 64)
		if err1 != nil || err2 != nil || hs < 0 || tx < 0 {
			return probeResult{}, probeErr("wg show " + iface + " dump: bad counters")
		}
		sm := peerSample{key: f[0], tx: tx}
		if hs > 0 {
			sm.handshake = time.Unix(hs, 0).UTC()
		}
		byKey[f[0]] = sm
	}
	res := probeResult{}
	for _, p := range cfg.Peers {
		sm, ok := byKey[p.PublicKey]
		if !ok {
			return probeResult{}, probeErr("wg show " + iface + " dump: a configured peer is missing")
		}
		res.peers = append(res.peers, sm)
	}
	return res, nil
}

// peerTrack is one peer's sampling state between probes.
type peerTrack struct {
	have     bool      // tx, hs and at hold a previous probe
	tx       int64     // tx_bytes at the previous probe
	hs       time.Time // latest handshake at the previous probe
	at       time.Time // when the previous probe ran
	evidence time.Time // first probe that saw sessionless tx growth since the last handshake; zero = none
}

// observe folds one sample in and returns the peer's state.
func (pt *peerTrack) observe(sm peerSample, upAt, now time.Time, stale time.Duration) string {
	fresh := stale + handshakeMargin
	switch {
	case !pt.have:
		// First sample: a baseline only.
	case sm.tx < pt.tx:
		// The counter went back: the interface was recreated.
		pt.evidence = time.Time{}
	case sm.handshake.After(pt.hs):
		// A handshake completed since the previous probe: the peer answers.
		pt.evidence = time.Time{}
	case sm.tx > pt.tx:
		// Something was sent. It's handshake traffic if no session could
		// exist for the whole interval: never handshaked, or the previous
		// probe was already past the session's life.
		sessionless := sm.handshake.IsZero() || pt.at.Sub(sm.handshake) > fresh
		if sessionless && pt.evidence.IsZero() {
			pt.evidence = now
		}
	}
	pt.have, pt.tx, pt.hs, pt.at = true, sm.tx, sm.handshake, now

	if !sm.handshake.IsZero() && now.Sub(sm.handshake) <= fresh {
		return TunnelUp
	}
	ref := sm.handshake
	if upAt.After(ref) {
		ref = upAt // just (re)applied, or never handshaked: age from the apply
	}
	if now.Sub(ref) <= fresh {
		return TunnelConnecting
	}
	switch {
	case !pt.evidence.IsZero() && now.Sub(pt.evidence) >= confirmAfter:
		return TunnelDown // tried at an earlier probe, still no handshake
	case !pt.evidence.IsZero():
		return TunnelConnecting // tried just now; a later probe tells
	default:
		return TunnelIdle
	}
}

// aggregate turns peer states into the profile's.
func aggregate(states []string) string {
	down, up, connecting := 0, 0, 0
	for _, s := range states {
		switch s {
		case TunnelDown:
			down++
		case TunnelUp:
			up++
		case TunnelConnecting:
			connecting++
		}
	}
	switch {
	case len(states) == 0:
		return TunnelUnknown
	case down == len(states):
		return TunnelDown
	case down > 0:
		return TunnelDegraded
	case connecting > 0:
		return TunnelConnecting
	case up == len(states):
		// Every peer, so a peer that was down and is merely quiet after a
		// re-apply can't end an outage while another peer answers.
		return TunnelUp
	default:
		return TunnelIdle
	}
}

// profileTrack is one enabled profile's health.
type profileTrack struct {
	upAt    time.Time // last (re)apply
	peers   map[string]*peerTrack
	health  TunnelHealth
	episode time.Time // start of the open outage; zero = none
	failing bool      // in a streak of failed probes (already logged)
}

// transition is a change of a profile's state that is worth a log line.
type transition struct {
	from, to string
	health   TunnelHealth
	downFor  time.Duration // set when an outage ended
}

// healthTracker holds every enabled profile's tunnel health. It runs no
// commands or queries; callers may hold Service.mu when calling it, never
// the reverse.
type healthTracker struct {
	mu       sync.Mutex
	profiles map[string]*profileTrack
}

func (h *healthTracker) track(id string) *profileTrack {
	if h.profiles == nil {
		h.profiles = map[string]*profileTrack{}
	}
	pt := h.profiles[id]
	if pt == nil {
		pt = &profileTrack{peers: map[string]*peerTrack{}, health: TunnelHealth{State: TunnelUnknown, Peers: []PeerHealth{}}}
		h.profiles[id] = pt
	}
	return pt
}

// reset starts sampling afresh after a (re)apply at now. An open outage
// stays open: it ends when the tunnel is up.
func (h *healthTracker) reset(id string, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	pt := h.track(id)
	pt.upAt = now
	pt.peers = map[string]*peerTrack{}
	pt.failing = false
	pt.health = TunnelHealth{State: TunnelUnknown, DownSince: timePtr(pt.episode), Peers: []PeerHealth{}}
}

// applyFailed marks the profile down because its last apply failed.
func (h *healthTracker) applyFailed(id string, now time.Time) (transition, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	pt := h.track(id)
	next := TunnelHealth{State: TunnelDown, Reason: ReasonApplyFailed, CheckedAt: timePtr(now), Peers: []PeerHealth{}}
	return pt.publish(next, now)
}

// observe folds in a successful probe.
func (h *healthTracker) observe(id string, res probeResult, now time.Time, stale time.Duration) (transition, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	pt := h.track(id)
	pt.failing = false
	if pt.upAt.IsZero() {
		pt.upAt = now // not seen applied (e.g. tracker started late): give it the grace period
	}
	if res.missing || res.notUp {
		next := TunnelHealth{State: TunnelDown, Reason: ReasonNotRunning, CheckedAt: timePtr(now), Peers: []PeerHealth{}}
		return pt.publish(next, now)
	}
	next := TunnelHealth{CheckedAt: timePtr(now), Peers: make([]PeerHealth, 0, len(res.peers))}
	states := make([]string, 0, len(res.peers))
	var newest time.Time
	for _, sm := range res.peers {
		tr := pt.peers[sm.key]
		if tr == nil {
			tr = &peerTrack{}
			pt.peers[sm.key] = tr
		}
		st := tr.observe(sm, pt.upAt, now, stale)
		states = append(states, st)
		next.Peers = append(next.Peers, PeerHealth{PublicKey: sm.key, State: st, LastHandshake: timePtr(sm.handshake)})
		if sm.handshake.After(newest) {
			newest = sm.handshake
		}
	}
	next.State = aggregate(states)
	next.LastHandshake = timePtr(newest)
	if next.State == TunnelDown {
		next.Reason = ReasonNoHandshake
	}
	return pt.publish(next, now)
}

// publish makes next the profile's health, keeps the outage episode, and
// reports a transition worth logging.
func (pt *profileTrack) publish(next TunnelHealth, now time.Time) (transition, bool) {
	prev := pt.health.State
	var downFor time.Duration
	switch next.State {
	case TunnelDown, TunnelDegraded:
		if pt.episode.IsZero() {
			pt.episode = now
		}
	case TunnelUp:
		if !pt.episode.IsZero() {
			downFor = now.Sub(pt.episode)
			pt.episode = time.Time{}
		}
	}
	next.DownSince = timePtr(pt.episode)
	pt.health = next
	tr := transition{from: prev, to: next.State, health: next.copy(), downFor: downFor}
	switch {
	case next.State == TunnelDown && prev != TunnelDown:
		return tr, true
	case next.State == TunnelDegraded && prev != TunnelDegraded && prev != TunnelDown:
		return tr, true
	case next.State == TunnelDegraded && prev == TunnelDown:
		return tr, true
	case downFor > 0:
		return tr, true
	}
	return tr, false
}

// probeFailed reports whether this failure starts a streak (log it once).
func (h *healthTracker) probeFailed(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	pt := h.track(id)
	first := !pt.failing
	pt.failing = true
	return first
}

// drop forgets a disabled or deleted profile and reports whether an
// outage was open.
func (h *healthTracker) drop(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	pt := h.profiles[id]
	delete(h.profiles, id)
	return pt != nil && !pt.episode.IsZero()
}

// get returns a copy of the profile's health.
func (h *healthTracker) get(id string) TunnelHealth {
	h.mu.Lock()
	defer h.mu.Unlock()
	if pt := h.profiles[id]; pt != nil {
		return pt.health.copy()
	}
	return TunnelHealth{State: TunnelUnknown, Peers: []PeerHealth{}}
}

// down returns the ids of profiles whose tunnel is down.
func (h *healthTracker) down() map[string]bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]bool{}
	for id, pt := range h.profiles {
		if pt.health.State == TunnelDown {
			out[id] = true
		}
	}
	return out
}
