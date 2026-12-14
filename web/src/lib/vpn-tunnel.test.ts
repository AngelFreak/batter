import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ago, peerLabel, tunnelBanner, tunnelView } from './vpn-tunnel';
import type { TunnelHealth, VPNProfile } from './api';

const now = Date.parse('2026-12-14T12:00:00Z');
const minsAgo = (m: number) => new Date(now - m * 60_000).toISOString();
const profile = (tunnel?: Partial<TunnelHealth>, over: { enabled?: boolean; devices?: number; apply_error?: string } = {}) => ({
  enabled: true,
  devices: 3,
  tunnel: tunnel ? ({ peers: [], ...tunnel } as TunnelHealth) : undefined,
  ...over,
});

test('every tunnel state has a label; only a real handshake reads as up', () => {
  const cases: [ReturnType<typeof profile>, string, string][] = [
    [profile(undefined, { enabled: false }), 'Off', 'muted'],
    [profile(), 'Checking…', 'muted'],
    [profile({ state: 'unknown' }), 'Checking…', 'muted'],
    [profile({ state: 'up', last_handshake: minsAgo(1) }), 'Tunnel up', 'live'],
    [profile({ state: 'connecting' }), 'Connecting…', 'muted'],
    [profile({ state: 'idle', last_handshake: minsAgo(60) }), 'Tunnel idle', 'idle'],
    [profile({ state: 'degraded' }), 'Partly down', 'warn'],
    [profile({ state: 'down', reason: 'no_handshake', last_handshake: minsAgo(14400) }), 'No handshake since ', 'warn'],
    [profile({ state: 'down', reason: 'no_handshake' }), 'No handshake yet', 'warn'],
    [profile({ state: 'down', reason: 'not_running' }), 'Tunnel not running', 'warn'],
    [profile({ state: 'down', reason: 'apply_failed' }), 'Tunnel not running', 'warn'],
  ];
  for (const [p, label, tone] of cases) {
    const v = tunnelView(p, now);
    assert.ok(v.label.startsWith(label), `${JSON.stringify(p.tunnel)}: ${v.label}`);
    assert.equal(v.tone, tone, label);
  }
});

test('an interface that exists but never handshakes is not "Tunnel up"', () => {
  // The prod outage: status.up was true for 10 days. Only tunnel.state counts.
  const status: VPNProfile['status'] = {
    up: true,
    peers: [{ public_key: 'K', latest_handshake: minsAgo(14400), rx_bytes: 0, tx_bytes: 5400 }],
  };
  const p = {
    ...profile({
      state: 'down',
      reason: 'no_handshake',
      last_handshake: minsAgo(14400),
      checked_at: minsAgo(0),
      peers: [{ public_key: 'K', state: 'down', last_handshake: minsAgo(14400) }],
    }),
    status,
  };
  const v = tunnelView(p, now);
  assert.notEqual(v.label, 'Tunnel up');
  assert.match(v.label, /No handshake since/);
  assert.equal(v.tone, 'warn');
  assert.ok(tunnelBanner(p, now));
});

test('a check that has stopped succeeding is said, not shown as the old state', () => {
  const old = profile({ state: 'up', last_handshake: minsAgo(6), checked_at: minsAgo(5), stale: true });
  const v = tunnelView(old, now);
  assert.match(v.label, /^Not checked since /);
  assert.equal(v.tone, 'warn');
  assert.match(v.hint, /"Tunnel up"/);
  assert.match(tunnelBanner(old, now) ?? '', /hasn't been able to check this tunnel since /);
  // The server decides staleness, not the browser clock: an old-looking
  // checked_at the server calls fresh stands.
  assert.equal(tunnelView(profile({ state: 'up', checked_at: minsAgo(60) }), now).label, 'Tunnel up');
});

test('a handshake newer than the last check is not paired with "no handshake"', () => {
  const status: VPNProfile['status'] = {
    up: true,
    peers: [{ public_key: 'K', latest_handshake: new Date(now - 2000).toISOString(), rx_bytes: 92, tx_bytes: 5400 }],
  };
  const tunnel = { state: 'down' as const, reason: 'no_handshake' as const, peers: [{ public_key: 'K', state: 'down' as const }] };
  const p = { ...profile(tunnel), status };
  assert.equal(tunnelView(p, now).label, 'New handshake; checking…');
  assert.equal(tunnelBanner(p, now), null);
  // Without the newer handshake it is down as before.
  const before = { ...profile(tunnel), status: { ...status, peers: [{ ...status.peers[0], latest_handshake: undefined }] } };
  assert.equal(tunnelView(before, now).label, 'No handshake yet');
  assert.match(tunnelBanner(before, now) ?? '', /never had an answer/);
  // not_running has no checked peers to compare with: it stays down.
  const off = { ...profile({ state: 'down', reason: 'not_running' }), status };
  assert.equal(tunnelView(off, now).label, 'Tunnel not running');
});

test('a newer handshake is judged per peer', () => {
  const live = (k: string, iso?: string) => ({ public_key: k, latest_handshake: iso, rx_bytes: 1, tx_bytes: 1 });
  const fresh = new Date(now - 2000).toISOString();
  const degraded = (statusPeers: ReturnType<typeof live>[]) => ({
    ...profile({
      state: 'degraded',
      peers: [
        { public_key: 'A', state: 'up', last_handshake: minsAgo(1) },
        { public_key: 'B', state: 'down', last_handshake: minsAgo(600) },
      ],
    }),
    status: { up: true, peers: statusPeers },
  });
  // Healthy A renewed; B still down: the warning stays.
  const aOnly = degraded([live('A', fresh), live('B', minsAgo(600))]);
  assert.equal(tunnelView(aOnly, now).label, 'Partly down');
  assert.ok(tunnelBanner(aOnly, now));
  // B, the down peer, renewed: being checked.
  const bToo = degraded([live('A', minsAgo(1)), live('B', fresh)]);
  assert.equal(tunnelView(bToo, now).label, 'New handshake; checking…');
  assert.equal(tunnelBanner(bToo, now), null);
  // An idle peer that just handshook doesn't leave "no recent handshake" up.
  const idle = {
    ...profile({ state: 'idle', peers: [{ public_key: 'A', state: 'idle', last_handshake: minsAgo(60) }] }),
    status: { up: true, peers: [live('A', fresh)] },
  };
  assert.equal(tunnelView(idle, now).label, 'New handshake; checking…');
});

test('one of two down peers back: partly back, not "never had an answer"', () => {
  const fresh = new Date(now - 2000).toISOString();
  const p = {
    ...profile({
      state: 'down',
      reason: 'no_handshake',
      peers: [
        { public_key: 'A', state: 'down' },
        { public_key: 'B', state: 'down' },
      ],
    }),
    status: {
      up: true,
      peers: [
        { public_key: 'A', latest_handshake: fresh, rx_bytes: 92, tx_bytes: 600 },
        { public_key: 'B', rx_bytes: 0, tx_bytes: 600 },
      ],
    },
  };
  const v = tunnelView(p, now);
  assert.equal(v.label, 'Partly back; checking…');
  assert.equal(v.tone, 'warn', "B's outage keeps the warning");
  const b = tunnelBanner(p, now) ?? '';
  assert.doesNotMatch(b, /never had an answer/);
  assert.doesNotMatch(b, /have no internet/, 'the recovered peer may carry traffic');
  assert.match(b, /others still aren't answering/);
});

test('idle text says which peers are idle', () => {
  const mixed = profile({ state: 'idle', peers: [{ public_key: 'A', state: 'up' }, { public_key: 'B', state: 'idle' }] });
  assert.match(tunnelView(mixed, now).hint, /^Some peers are answering/);
  const quiet = profile({ state: 'idle', peers: [{ public_key: 'A', state: 'idle' }] });
  assert.match(tunnelView(quiet, now).hint, /^No handshake in the last 3 minutes/);
});

test('a peer word comes from the same check as its handshake', () => {
  const down = { public_key: 'K', state: 'down' as const, last_handshake: minsAgo(600) };
  assert.deepEqual(peerLabel(down, minsAgo(600), false), { text: 'not answering', warn: true });
  // A handshake newer than the check: not "2s ago · not answering".
  assert.deepEqual(peerLabel(down, new Date(now - 2000).toISOString(), false), { text: 'new handshake; checking', warn: false });
  assert.deepEqual(peerLabel({ public_key: 'K', state: 'down' }, new Date(now - 2000).toISOString(), false)?.text, 'new handshake; checking');
  assert.deepEqual(peerLabel({ public_key: 'K', state: 'up', last_handshake: minsAgo(1) }, minsAgo(1), false), { text: 'answering', warn: false });
  assert.equal(peerLabel(down, minsAgo(600), true), null, 'stale: no word');
  assert.equal(peerLabel(undefined, minsAgo(1), false), null);
});

test('state texts claim only what was observed', () => {
  const idle = tunnelView(profile({ state: 'idle' }), now);
  assert.doesNotMatch(idle.hint, /nothing has tried/);
  const b = tunnelBanner(profile({ state: 'down', reason: 'no_handshake' }), now) ?? '';
  assert.doesNotMatch(b, /keeps trying/);
});

test('the down banner says how many phones, since when, and what to do', () => {
  const b = tunnelBanner(profile({ state: 'down', reason: 'no_handshake', last_handshake: minsAgo(90) }), now);
  assert.ok(b);
  assert.match(b, /^Its 3 phones have no internet\./);
  assert.match(b, /since .*\(2h ago\)/);
  assert.match(b, /check the VPN server/);
  const never = tunnelBanner(profile({ state: 'down', reason: 'no_handshake' }, { devices: 1 }), now);
  assert.match(never ?? '', /^Its 1 phone has no internet\. The tunnel has never had an answer/);
  assert.match(tunnelBanner(profile({ state: 'down', reason: 'not_running' }), now) ?? '', /interface isn't running/);
  assert.match(tunnelBanner(profile({ state: 'degraded' }), now) ?? '', /some of this profile's peers|Some of this profile's peers/);
});

test('no banner when the tunnel is fine, off, or apply_failed (it has its own)', () => {
  for (const p of [
    profile({ state: 'up' }),
    profile({ state: 'idle' }),
    profile({ state: 'connecting' }),
    profile(),
    profile({ state: 'down', reason: 'no_handshake' }, { enabled: false }),
    profile({ state: 'down', reason: 'apply_failed' }, { apply_error: 'wg setconf: …' }),
  ]) {
    assert.equal(tunnelBanner(p, now), null, JSON.stringify(p));
  }
});

test('ago is short for recent times', () => {
  assert.equal(ago(new Date(now - 30_000).toISOString(), now), '30s ago');
  assert.equal(ago(minsAgo(5), now), '5m ago');
  assert.equal(ago(minsAgo(180), now), '3h ago');
});
