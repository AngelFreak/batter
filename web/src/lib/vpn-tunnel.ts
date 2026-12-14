// What a VPN profile's tunnel state means to an admin: the header chip and,
// when phones are affected, the banner. The server decides the state from
// WireGuard handshakes (internal/vpn/health.go); the interface merely
// existing (status.up) is not "up".

import type { StatusView } from './device-status';
import type { TunnelHealth, VPNProfile } from './api';

// status is here only so callers can pass whole profiles: it never decides
// the state.
type Profile = Pick<VPNProfile, 'enabled' | 'devices' | 'tunnel' | 'apply_error' | 'status'>;

/** Checks run every 30 s; a last check older than this means they're failing. */
export const STALE_CHECK_MS = 3 * 60_000;

/** The last successful check, when it is too old to trust; otherwise null. */
export function staleSince(p: Profile, now: number): string | null {
  const t = p.tunnel;
  // An apply failure isn't re-checked: it stands until the next apply.
  if (!p.enabled || !t?.checked_at || t.reason === 'apply_failed') return null;
  return now - Date.parse(t.checked_at) > STALE_CHECK_MS ? t.checked_at : null;
}

/** "3m ago", "2h ago", or a date for anything older than a day. */
export function ago(iso: string, now: number): string {
  const secs = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
  if (secs < 60) return `${secs}s ago`;
  if (secs < 3600) return `${Math.round(secs / 60)}m ago`;
  if (secs < 86400) return `${Math.round(secs / 3600)}h ago`;
  return new Date(iso).toLocaleString();
}

export function tunnelView(p: Profile, now: number): StatusView {
  const v = (label: string, tone: StatusView['tone'], icon: StatusView['icon'], code: string, hint = ''): StatusView => ({
    label,
    tone,
    icon,
    hint,
    code,
  });
  // The page says "Its phones have no internet" beside it already.
  if (!p.enabled) return v('Off', 'muted', 'ring', 'off');
  const current = stateView(p.tunnel, now, v);
  const stale = staleSince(p, now);
  if (stale) {
    return v(
      `Not checked since ${ago(stale, now)}`,
      'warn',
      'triangle',
      'stale',
      `Batter couldn't check this tunnel since then; it last read "${current.label}".`,
    );
  }
  return current;
}

function stateView(
  t: TunnelHealth | undefined,
  now: number,
  v: (label: string, tone: StatusView['tone'], icon: StatusView['icon'], code: string, hint?: string) => StatusView,
): StatusView {
  switch (t?.state) {
    case 'up':
      return v('Tunnel up', 'live', 'dot', 'up');
    case 'connecting':
      return v('Connecting…', 'muted', 'ring', 'connecting', 'Waiting for the VPN server to answer a handshake.');
    case 'idle':
      return v('Tunnel idle', 'idle', 'ring', 'idle', 'No handshake in the last 3 minutes, and no unanswered attempt seen. The next packet a phone sends starts one.');
    case 'degraded':
      return v('Partly down', 'warn', 'triangle', 'degraded', "Some of its peers aren't answering.");
    case 'down':
      if (t.reason === 'no_handshake') {
        return t.last_handshake
          ? v(`No handshake since ${ago(t.last_handshake, now)}`, 'warn', 'triangle', 'down:no_handshake')
          : v('No handshake yet', 'warn', 'triangle', 'down:no_handshake');
      }
      return v('Tunnel not running', 'warn', 'triangle', `down:${t.reason ?? 'unknown'}`);
    default:
      return v('Checking…', 'muted', 'ring', 'unknown', 'Batter checks every tunnel every 30 seconds.');
  }
}

function phones(n: number): string {
  return `${n} ${n === 1 ? 'phone has' : 'phones have'}`;
}

/**
 * What the banner under a profile's header says, or null. apply_failed
 * keeps the existing "Saved, but not applied" banner and gets none here.
 */
export function tunnelBanner(p: Profile, now: number): string | null {
  const t = p.tunnel;
  if (!p.enabled || !t || p.apply_error) return null;
  const stale = staleSince(p, now);
  if (stale) {
    return `Batter hasn't been able to check this tunnel since ${new Date(stale).toLocaleString()} (${ago(stale, now)}), so its state may be out of date. The server log says why.`;
  }
  if (t.state === 'degraded') {
    return "Some of this profile's peers aren't answering, so its phones may lose part of their traffic.";
  }
  if (t.state !== 'down') return null;
  const who = `Its ${phones(p.devices)} no internet.`;
  if (t.reason === 'not_running') {
    return `${who} The tunnel interface isn't running. Turn the profile off and on to re-apply it; the server log has details.`;
  }
  if (t.reason === 'no_handshake') {
    const since = t.last_handshake
      ? `has had no answer from the VPN server since ${new Date(t.last_handshake).toLocaleString()} (${ago(t.last_handshake, now)})`
      : 'has never had an answer from the VPN server';
    return `${who} The tunnel ${since}. WireGuard tries again whenever its phones send something; check the VPN server.`;
  }
  return null;
}

const PEER_STATE: Record<string, string> = {
  up: 'answering',
  connecting: 'handshaking',
  idle: 'idle',
  down: 'not answering',
};

/**
 * The word shown beside a peer's live handshake time, or null. The time is
 * read live and the state at the last check, so a handshake newer than the
 * check says it awaits one rather than pairing "2s ago" with "not answering".
 */
export function peerLabel(
  health: TunnelHealth['peers'][number] | undefined,
  liveHandshake: string | undefined,
  stale: boolean,
): { text: string; warn: boolean } | null {
  if (!health || stale) return null;
  const checked = health.last_handshake ? Date.parse(health.last_handshake) : 0;
  if (liveHandshake && Date.parse(liveHandshake) > checked + 1000) {
    return { text: 'new handshake; checking', warn: false };
  }
  const text = PEER_STATE[health.state];
  return text ? { text, warn: health.state === 'down' } : null;
}
