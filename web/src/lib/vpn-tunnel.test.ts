import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ago, tunnelBanner, tunnelView } from './vpn-tunnel';
import type { TunnelHealth } from './api';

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
  const v = tunnelView({ ...profile({ state: 'down', reason: 'no_handshake', last_handshake: minsAgo(14400) }) }, now);
  assert.notEqual(v.label, 'Tunnel up');
  assert.match(v.label, /No handshake since/);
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
