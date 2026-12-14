# Plan: say when a VPN profile's tunnel is dead

**Date:** 2026-12-14 · **Branch:** `feature/vpn-tunnel-health` (worktree, from `main` @ 38f575e)
**Status:** plan approved by Codex (round 4); built; code approved by Codex (code review round 6)

**Roles:** Orchestrator, Tech Architect, Coder: Claude Opus 5.5. Reviewer (plan and
code): Codex (OpenAI, different vendor); GLM was asked but blocked. See [Review](#review). Founder: approves the
plan and the merge.

## What

Batter watches every enabled VPN profile's WireGuard tunnel. When a tunnel is trying
to send but has had no handshake for more than 3 minutes, Batter:

- logs one `WARN` on the transition to down, and one `INFO` when it recovers;
- reports the profile's tunnel state on `GET /api/v1/vpn/profiles` (and `/profiles/:id`):
  up, idle, or down with "no handshake since <time>";
- flags each phone on a down profile in `DeviceInfo` (`vpn_down: true`);
- shows it in the web UI: the VPN admin page shows the real tunnel state, and device
  cards and the viewer header show **No internet: VPN down** for affected phones.

## Why

On 2026-12-14 the PL1 tunnel on prod (lungo, `wg0` in the batter container) had not
completed a handshake for 10 days. lungo kept sending handshake initiations, and the
relay host still answered ping, but no handshake response came back. The phones on PL1
had no internet. That part is by design: the kill switch fails closed. But Batter
logged `vpn: tunnel up` at startup and nothing after it, and the admin page said
**Tunnel up**, because that label only reads the interface's `UP` flag. No operator
could see the outage.

## Out of scope (unchanged)

- **The kill switch, routing, nftables and DNS.** This change only reads
  `ip -o link show` and `wg show <iface> dump`, which the admin page already runs.
  Phones stay cable-only and VPN-only. There is no direct-internet fallback, and no
  automatic restart or re-apply of a tunnel. (A self-heal could be a follow-up,
  but it changes behaviour and needs its own plan.)
- Phones on a **disabled** profile also have no internet, but that is the admin's
  choice and the admin page already says so. They are not flagged `vpn_down`.
- Alerting outside Batter (mail, push). The log line is what a log shipper would match.

## How a dead tunnel is told from an idle one

WireGuard only handshakes when it has something to send. An idle tunnel with no
PersistentKeepalive can go hours without a handshake and still be healthy. So an old
handshake alone does not mean the tunnel is down.

**The signal.** A keypair can't carry data once it is older than REJECT_AFTER_TIME
(180 s) after the handshake that made it. So while a peer's latest handshake is more
than 180 s old, or it has never handshaked, anything WireGuard sends to it is a
handshake initiation. Kernel WireGuard counts initiations in the peer's `tx_bytes`
when the local send succeeds (`wg_socket_send_skb_to_peer` in `socket.c`). Handshake
*responses*, which we send when the peer initiates, are counted there too. **So
`tx_bytes` rising while no session can exist is evidence of handshake traffic.** A
later probe that still shows no completed handshake makes that evidence of a handshake
that fails. That is the state lungo was in.

`wg show dump` gives the handshake time in whole seconds (truncated), so every age
comparison allows a **1 s margin**: *fresh* means `now − latest_handshake ≤ 181 s`.

**Per peer, on each successful probe (every 30 s), with `stale` = 180 s (+1 s margin):**

1. A handshake newer than at the previous probe clears the peer's *attempt evidence*.
2. If `tx_bytes` rose since the previous probe, no new handshake arrived, and during
   that interval no session could exist, record *attempt evidence* at this probe, if
   none is recorded yet. "No session could exist" means the peer has never
   handshaked, or the previous probe was already more than `stale` after the latest
   handshake. Both probes must sit in the sessionless period, so data sent in a
   session's last seconds is not counted.
3. The state is:
   - **up**: a real handshake at most `stale` old. Interface creation never counts
     as up.
   - **down** (`no_handshake`): attempt evidence from an *earlier* probe, still no
     handshake since, and the age reference is more than `stale` old. The age
     reference is the latest handshake, or, if the peer never handshaked, the time
     Batter last applied the tunnel.
   - **connecting**: never handshaked and applied at most `stale` + 1 s (181 s) ago, or evidence
     recorded at this probe that a later probe has not yet confirmed. A handshake is
     under way.
   - **idle**: otherwise (stale and no evidence: nothing has tried to send).

Why this shape:

- **No false alarm on the first packet after hours idle** (Codex #1). The first probe
  after the packet records evidence. If the server answers, the next probe sees a new
  handshake, which clears the evidence and makes the peer up. Down needs evidence
  that survived a later probe with no handshake.
- **Attempts that finish before the 3 minutes are up still count** (Codex #2). A new
  profile with one burst of traffic retries for about 90 s, then goes quiet. The
  evidence is kept until a handshake arrives or the tunnel is re-applied. The peer
  is connecting through 181 s after the apply and down from 182 s (in practice, at
  the first probe after that), not idle.
- **Down is sticky for free.** Evidence clears only on a new handshake, so a dead
  tunnel doesn't flap between down and idle when WireGuard pauses its retries.
- **A `tx_bytes` drop** (the interface was recreated) resets the peer's baseline and
  its evidence.

**Profile state** (Codex #8, #15, round 3). WireGuard routes by AllowedIPs, and a
profile's peers can split the address space in any shape (`0.0.0.0/1` +
`128.0.0.0/2` + `192.0.0.0/2` is valid). So Batter does not try to work out which
peers "are the internet". Peers are matched to the config by public key, and the
profile is:

- **down**: *every* peer is down. Nothing the phones send gets through. Only this
  sets `vpn_down`. This never over-reports.
- **degraded**: at least one peer is down, but not all. Some traffic gets through and
  Batter can't tell which phones' traffic. Phones are not flagged. The admin page
  names the failing peers.
- **up**: every peer is up.
- **connecting**: no peer is down, and some peer is connecting.
- **idle**: otherwise.
- **The profile's `last_handshake`** is the newest handshake among its peers.

**Logging is per transition of the profile state** (Codex #18, round 3):

| Transition | Log |
|---|---|
| into **down**, from anything (degraded included) | `WARN "vpn: tunnel down: no handshake; its phones have no internet"` |
| into **degraded**, from up, idle or connecting | `WARN "vpn: tunnel degraded"` |
| down → degraded | `INFO "vpn: tunnel partly back"` |
| into **up**, from an open episode | `INFO "vpn: tunnel back up"` |

So `degraded → down → down → up` gives two WARNs and one INFO.

**Interface and apply state take precedence:**

- **down / `apply_failed`**: the last apply of an enabled profile failed, at either
  exit (kill switch or bring-up, `service.go` `apply`). It is published **into the
  tracker** at once, not only overlaid in `ProfileInfo`, so `DownProfiles` and
  `vpn_down` see it without waiting for a probe (Codex #16). `ApplyError` stays as it
  is now.
- **down / `not_running`**: `ip -o link show` confirms the interface does not exist,
  or exists without the `UP` flag.

**Incomplete probes** (Codex #17) count as *failed* probes:
- a dump that lacks a configured peer, or carries only the header line;
- `ip` link output with no flags field.

These are never read as a vacuous "up".

**Probe failures are not outages** (Codex #4). The health probe is its own function,
not `status()`, which swallows errors. A failed `ip` or `wg` command (other than
"does not exist"), a cancelled context, or an unparsable dump line makes the probe
*failed*. A failed probe keeps the last state and baselines, records no transition,
and logs at most one WARN per failing streak, without the command output: `wg show
dump` output holds the private and preshared keys. `TunnelHealth.checked_at` is the
last *successful* probe, so a stale check is visible.

**Limits, documented rather than hidden** (Codex #3):

- If the endpoint has no route, the local send fails and `tx_bytes` stays flat, so the
  peer reads idle. The interface is still up and the kill switch still holds, and no
  phone is getting through either way. Batter can't tell "no route" from "nothing to
  send" via counters.
- **Detection takes 3–5 minutes** after the last successful handshake, when traffic
  keeps trying to flow and probes succeed. That is 180 s, plus one probe interval to
  collect evidence, plus one to confirm it, with retransmit jitter on top.
- **Blind spot on an established tunnel** (Codex #14). If replies are lost shortly
  after a successful handshake, WireGuard retries for about 90 s and gives up, all
  before the 180 s mark, and then nothing more is sent. That growth never counts,
  because a session could still exist, so the peer reads **idle**. The next packet
  after 180 s produces evidence and the peer goes down. Until then no phone is
  sending, so nothing is being lost. This is tested as idle, on purpose.
- A dead tunnel with nothing trying to send is idle, not down. Nothing is being lost
  yet. With PersistentKeepalive set, keepalives keep it measurable.

## Approach

### Backend (`internal/vpn`)

- **New `health.go`:**
  - A `healthTracker`: a pure state machine, no DB, no commands, with its own
    `sync.Mutex`.
  - `observe(id string, peers []peerSample, internet []bool, upAt, now time.Time)
    TunnelHealth` applies the rules above and returns a fresh value: no shared
    pointers or slices (Codex #7).
  - A `probe(ctx, slot) (probeResult, error)` on `tunnels` runs only
    `ip -o link show <iface>` and `wg show <iface> dump`. It returns
    `missing` / `notUp` / peer samples, or an error.
  - `StaleAfter` and the clock are fields (defaults 180 s and `time.Now`), so tests
    need no sleeps.
- **`TunnelHealth`** (exported, JSON):
  `{state: "up"|"down"|"degraded"|"idle"|"connecting"|"unknown",
  reason?: "no_handshake"|"not_running"|"apply_failed",
  last_handshake?, down_since?, checked_at?, peers: [{public_key, state, last_handshake?}]}`.
- **`Service.CheckHealth(ctx)`:**
  - Takes `s.mu` with `TryLock`. If an apply (up to 30 s) or another handler holds
    it, this round is skipped, so a probe never sees a half-recreated interface and
    the watcher never blocks shutdown (Codex #6).
  - Under `s.mu`, it loads profiles and runs the probes.
  - The tracker mutex is taken only to fold in results. Lock order is `s.mu` → tracker,
    never the reverse. No command or query runs under the tracker mutex.
  - It logs on transitions only:
    - `WARN "vpn: tunnel down: no handshake; its phones have no internet"`, with
      profile, iface, last_handshake or "never", and phones;
    - `WARN "vpn: tunnel down: interface not running"`;
    - `INFO "vpn: tunnel back up"`, with profile and down_for.
- **`Service.WatchHealth(ctx, every) (done <-chan struct{})`:**
  - Each round runs under `context.WithTimeout(ctx, 20s)`.
  - Its context is a lifetime context of its own, not main's 60 s startup `ctx`
    (Codex #6).
  - `main` cancels it and waits on `done` before `db.Close()`, next to `stopLAN`.
- **Two kinds of tracker state per profile** (Codex #18):
  - **Sampling state:** per-peer tx baselines, previous handshake, evidence.
  - **Outage episode:** `down_since` and the reason, open from the first down or
    degraded transition.

  A re-apply resets only the sampling state. The episode stays open through
  `connecting`, and ends only when the profile reaches **up**. That logs
  `INFO "vpn: tunnel back up"` with `down_for`. Disabling or deleting the profile
  ends the episode with `INFO "vpn: tunnel down ended: profile disabled|deleted"`.
- **`apply`:**
  - On **every** attempt it resets the profile's sampling state and records `upAt`
    (Codex #5).
  - On failure it then publishes `down/apply_failed` (above).
  - Delete drops the entry.
  - The success log becomes `vpn: tunnel configured; waiting for a handshake`.
- **`ProfileInfo.Tunnel *TunnelHealth`** (`json:"tunnel,omitempty"`), enabled
  profiles only:
  - It comes from the tracker, plus `apply_failed` precedence. It is not recomputed
    per request.
  - It is `unknown` before the first probe. `Status` stays as it is.
- **`Service.DownProfiles() map[string]bool`**: a fresh map of profile ids in state
  down, under the tracker mutex only. The device list never waits on `s.mu`.

### API (`internal/api/handlers`)

- **`DeviceInfo.VPNDown bool`** (`json:"vpn_down,omitempty"`).
- **`DeviceHandler`** gets an optional `VPNHealth interface{ DownProfiles() map[string]bool }`.
  The router sets it only when `cfg.VPN != nil`, which avoids the typed-nil trap
  (Codex #9). `mergeDevices` sets `VPNDown` for a phone whose `vpn_profile_id` is in
  the set. The flag is computed before the RBAC filter, which then drops phones the
  caller can't see.
- **Accepted disclosure:** a user who can see a phone learns whether that phone's
  profile currently works. A user who may change a phone's profile can learn the same
  about any profile by assigning it. Neither reveals config, endpoint or keys.
  `/vpn/profile-names` stays names-only.
- The VPN profile endpoints are admin-only, as now, and return `tunnel`.

### Web

- **`lib/api.ts`:** `VPNProfile.tunnel?` and `DeviceInfo.vpn_down?`.
- **`lib/device-status.ts`:** add `vpnStatus(d): StatusView | null`.
  - When set, it returns `{label: 'No internet: VPN down', tone: 'warn',
    icon: 'triangle', code: 'vpn_down', hint: "Its VPN tunnel (<profile>) isn't
    answering. It has no internet until the tunnel is back."}`; otherwise null.
  - It is separate from `deviceStatus`, because a phone can be Streaming and have no
    internet at the same time.
- **`lib/vpn-tunnel.ts`** (new): `tunnelView(profile, now): StatusView` for the admin
  page:
  - Off;
  - Checking… (unknown);
  - Tunnel up;
  - Connecting…;
  - Tunnel idle (hint: nothing has tried to send since the last handshake);
  - **No handshake since <time>** or **No handshake yet** (warn);
  - **Tunnel not running** (`not_running`, `apply_failed`).
- **Admin VPN page:**
  - The header chip uses `tunnelView`. This replaces the `status.up` check that hid
    the outage.
  - A down or degraded profile gets a warn `Banner` whose text depends on the reason
    (Codex #18):
    - `no_handshake`: "Its N phones have no internet. The tunnel has had no answer
      from the server since <time> (or: has never had one). WireGuard keeps trying;
      check the VPN server."
    - `not_running`: "Its N phones have no internet: the tunnel interface isn't
      running. Turn the profile off and on to re-apply it; the server log has
      details."
    - `apply_failed`: the existing "Saved, but not applied" banner, and nothing more.
    - `degraded`: "Some of this profile's peers aren't answering, so phones may lose
      part of their traffic." The failing peers are named by endpoint.
  - Per-peer handshake facts stay, with a per-peer state.
- **Device card:** under the status chip, a second `StatusChip` from `vpnStatus`
  when it is set.
- **Viewer header:** the same chip, rendered **independently of `live`**, so it shows
  even when no session runs (Codex #12). The viewer page passes `device` in and
  already polls `getDevice` every few seconds.
- **Dashboard:** the buckets and tiles stay as they are, so a streaming phone still
  counts as streaming (Codex #12). The **Needs attention** filter also matches
  `vpn_down`, a phone with no internet that needs someone to act. Its tile count
  becomes "phones needing attention" (bucket attention, or vpn_down), so that count
  and the filter list agree.

## Files touched

- `internal/vpn/health.go` (new), `internal/vpn/health_test.go` (new)
- `internal/vpn/service.go`: tracker fields, CheckHealth, WatchHealth, DownProfiles,
  `ProfileInfo.Tunnel`, apply/disable/delete hooks
- `internal/vpn/service_test.go`: DB-backed wiring tests
- `internal/device/manager.go`: `DeviceInfo.VPNDown`
- `internal/api/handlers/devices.go`, `internal/api/router.go`: pass the VPN service
  as VPNHealth
- `cmd/batter/main.go`: start and stop the watcher
- `test/vpnit/vpn_test.go`: end-to-end subtest
- `web/src/lib/api.ts`, `device-status.ts` (+ test), `vpn-tunnel.ts` (+ test),
  `dashboard-filter.ts` (+ test)
- `web/src/app/admin/vpn/page.tsx`, `web/src/components/device/device-card.tsx`,
  `web/src/components/viewer/viewer-header.tsx`, `web/src/app/devices/[serial]/page.tsx`
- `docs/guides/TEST-MAP.md`, `CHANGELOG.md` (Unreleased)
- `plans/progress/2026-12-14-vpn-tunnel-health.md`: evidence and screenshots

No new dependencies. No migration.

## Risks

- **False "down" on a healthy tunnel.** Down needs three things together: tx growth
  while no session could exist, a later probe with still no handshake, and an age
  past 180 s. A healthy peer answers an initiation in about one RTT, well inside the
  30 s between probes. Tests cover:
  - the first packet after hours idle, answered before the next probe;
  - growth in a session's last seconds, which is not counted;
  - the exact 180 s boundary.
- **False "up".** Up needs a real handshake that is at most 180 s old, and nothing
  weaker.
- **Missed "down".** This happens when the endpoint has no route (counters stay flat)
  or nothing tries to send. Both are documented above. Lungo's failure mode, with
  initiations sent and unanswered, is covered.
- **Probe errors.** These are kept apart from outages: no transitions, no raw output
  in logs.
- **Locking.** `TryLock` means a round can be skipped during an apply, and that is
  harmless. Lock order is `s.mu` → tracker only. Run `go test -race` on the VPN and
  API packages.
- **Log noise.** At most one WARN per down episode per profile, and one per probe
  failure streak.
- **Kill switch and routing.** These are untouched. The probe runs two read-only
  commands, and a test asserts it runs nothing else.

## Tests (§7) and mutation check

1. **`health_test.go`** (no DB, the fake samples are the handshake source):
   - **Threshold boundaries:**
     - at 180 s and 181 s, up (the 1 s margin);
     - at 182 s with no evidence, idle;
     - down only with confirmed qualifying evidence.
   - **Dead tunnel:** stale with tx rising over two probes is down, with
     `last_handshake` and `down_since` set.
   - **Healthy idle:** stale with flat tx stays idle.
   - **First packet after a long idle:** tx rises, then a handshake arrives before the
     next probe. The peer is up and never down (Codex #1).
   - **Burst then quiet on a new profile:** tx rises at 30 s and 60 s with no
     handshake, then stays flat. With confirmed evidence the peer is connecting at
     180 s and 181 s after the apply, and down at 182 s
     (Codex #2).
   - **Session's last seconds:** tx growth between a probe at 170 s and one at 200 s
     is not counted as evidence.
   - **Sticky:** a down peer with tx flat for several probes stays down. A fresh
     handshake makes it up, with exactly one recovery transition.
   - **Evidence cleared on recovery** (kills the "don't clear evidence" mutation):
     after recovery, advance past 182 s with tx flat and assert idle, not down.
   - **Blind spot:** a failed burst 20–110 s after a handshake, then quiet, reads
     idle at 200 s. New tx at 230 s and none confirmed at 260 s reads down.
   - **Responder:** tx growth from our responses, with the handshake completing
     before the next probe, reads up.
   - **Never handshaked:** age runs from upAt, not 1970.
   - **Baseline reset:** a tx counter that drops resets the baseline.
   - **Peers are tracked separately:** two peers keep separate baselines.
   - **Peer aggregation:**
     - one broken peer of two (0/1 + 128/1) makes the profile **degraded**;
     - in the asymmetric split 0/1 + 128/2 + 192/2, a broken 0/1 peer makes it
       **degraded**, and `DownProfiles` stays empty;
     - all peers broken makes it **down**;
     - a single broken peer means down;
     - the profile's `last_handshake` is the newest among its peers.
   - **Escalation logging:** `degraded → down → down → up` gives exactly two WARNs
     and one INFO.
   - **Incomplete dump:** a configured peer missing from the dump, or a header-only
     dump, fails the probe and keeps the state.
   - **Apply reset:** a reset clears the evidence, so the profile reads connecting,
     not down.
   - **Probe results:** a missing interface is `not_running`, and an interface
     without UP is `not_running`.
   - **Probe failure:** state and baselines are kept, and `checked_at` does not move.
   - **Command allowlist:** the probe runs only `ip -o link show` and
     `wg show … dump`.
2. **`service_test.go`** (DB, `fakeSystem` serving scripted dumps, fake clock), which
   is the wired path:
   - `CheckHealth` over several rounds fills `List()[i].Tunnel`;
   - exactly one WARN on the down transition, and one INFO on recovery, counted by a
     capturing slog handler;
   - the WARN never contains key material;
   - `DownProfiles` holds the id;
   - disable and delete end the episode (with INFO), and a re-apply keeps it open
     until up;
   - **apply failure, at both exits:** `DownProfiles` and `List().Tunnel` show
     `down/apply_failed` before any probe;
   - `CheckHealth` skips the round while `s.mu` is held;
   - `WatchHealth` stops and closes `done` when its context is cancelled;
   - a race test: polling, List, Update and DownProfiles run concurrently under
     `-race`.
3. **Router test** (real `api.NewRouter`, real `vpn.Service` with a scripted `Run`):
   - after the tunnel goes down, `GET /api/v1/devices` and `GET /api/v1/devices/:serial`
     set `vpn_down` for the phone on the down profile only;
   - a viewer with access sees it, and a viewer without access does not see the phone
     at all;
   - `/vpn/profile-names` carries no health;
   - `/vpn/profiles` carries `tunnel.state == "down"`.
4. **Web unit tests:**
   - `vpnStatus`, including streaming + vpn_down and disconnected + vpn_down;
   - `tunnelView`, every state;
   - the dashboard attention filter and count with vpn_down, where streaming stays
     streaming.
5. **`test/vpnit`** (Docker, real kernel WireGuard), which reuses "B's server gone"
   (Codex #10):
   - before stopping B, B's `tunnel.state` is up with a real handshake;
   - after the stop, generate traffic as uid B. Within 6 minutes B is `down` /
     `no_handshake`, its interface is still UP, `tx_bytes` has risen, and B is still
     blocked;
   - A stays up;
   - the container log has exactly one "tunnel down" WARN for B;
   - restart B, generate traffic, and B returns to up without a re-apply, with one
     "back up" INFO.
6. **`make test-lan`** is run as well, since vpnit has no phone network, to show the
   phone network still works with the watcher running.
7. **Mutation check.** Apply each mutation to the production code, confirm at least
   one test fails, revert, and record the result in progress:
   - `>` → `>=` at the stale boundary;
   - drop the "tx rose" check;
   - use rx instead of tx;
   - drop the "both probes sessionless" condition;
   - drop the confirm-on-a-later-probe step;
   - don't clear evidence on a new handshake;
   - share baselines across peers;
   - profile down when *any* peer is down;
   - no WARN on degraded → down;
   - don't reset on apply;
   - treat a probe error as down;
   - treat an incomplete dump as up;
   - degraded counted as down for `vpn_down`;
   - apply failure not published to the tracker;
   - re-apply closes the episode, so no recovery INFO;
   - log on every round instead of on transitions;
   - `DownProfiles` returns empty;
   - `mergeDevices` ignores the flag;
   - `vpnStatus` returns null;
   - `tunnelView` reads `status.up`.

## Verification (§2.4)

- `go test -race ./...` with `BATTER_TEST_DATABASE_URL` (throwaway Postgres on
  runcho), `go vet`, and in `web/`: `npm test`, `npm run lint`, `npx tsc --noEmit`,
  `npm run build`.
- `make test-vpn` and `make test-lan` on runcho.
- **Browser (Claude in Chrome):**
  - Set up the stack on runcho with a profile pointed at an endpoint that never
    answers: TEST-NET-1 `192.0.2.1:51820`, `PersistentKeepalive = 25`, so tx keeps
    rising. Assign a phone row to it.
  - Look at the VPN admin page, the dashboard card plus the attention filter, and the
    viewer.
  - Save screenshots to `plans/progress/2026-12-14-vpn-tunnel-health/`.
  - lungo (prod) is not touched.

## Review

### Round 1 — 2026-12-14

- **GLM (glm-5.3 via `glm -r`): BLOCKED, did not review.** The API returned 429
  "Insufficient balance or no resource package". It is recorded here as a review that
  did not happen.
- **Codex (OpenAI `gpt-6.3-astra`, codex-cli, read-only sandbox): APPROVE WITH CHANGES,
  12 findings.** All 12 are accepted and folded in above:

| # | Sev | Finding | Change |
|---|---|---|---|
| 1 | high | The first packet after a long idle could read as down | Down needs evidence confirmed on a later probe |
| 2 | high | Attempts that end before 180 s were missed | Evidence is kept until a handshake or a re-apply |
| 3 | med | The kernel-signal claims were overstated | Limits section; "sessionless" growth only; 3–5 min bound |
| 4 | high | Command failures looked like outages | Separate probe, probe-failure state, no raw output in logs |
| 5 | med | upAt was treated as health; apply failures | Up needs a real handshake; `apply_failed`; reset on every apply; log text |
| 6 | high | Watcher lifetime and lock blocking | Own context, 20 s round timeout, `TryLock`, `done` joined before DB close |
| 7 | med | Lock order and snapshots | `s.mu` → tracker only; fresh values; `-race` test |
| 8 | med | Multi-peer | Internet peers decide the profile state; per-peer states shown |
| 9 | low | RBAC disclosure and typed nil | Disclosure accepted in writing; nil guard; RBAC tests |
| 10 | med | Integration coverage | vpnit down and recovery on B; `make test-lan` |
| 11 | med | Mutation list | Boundary tests; 15 mutations |
| 12 | low | Dashboard counts and the viewer | Buckets unchanged; attention filter matches vpn_down; viewer chip independent of `live` |

### Round 2: 2026-12-14

**Codex (same model): APPROVE WITH CHANGES.**

- **Round-1 findings:** 1, 4, 6, 7, 9, 10 and 12 are resolved. 2, 3, 5, 8 and 11 are
  partly resolved.
- **New findings 13–19:** all accepted and folded in above:

| # | Sev | Finding | Change |
|---|---|---|---|
| 13 | med | Responses are counted too; dump time is truncated | Wording is now "handshake traffic"; 1 s margin (fresh ≤ 181 s) |
| 14 | high | A failed burst on an established tunnel is missed | Documented as a blind spot and tested as idle; bound qualified |
| 15 | high | A partial outage reads as total | New `degraded` state; `vpn_down` only when every internet peer is down; profile handshake is the newest internet peer's |
| 16 | high | An apply failure was missing from the device flag | `apply_failed` published into the tracker at both exits; tested on both surfaces |
| 17 | med | Incomplete dumps | Peers reconciled by key; incomplete counts as a failed probe; no verbatim errors logged |
| 18 | med | Recovery lost on re-apply; generic banner | Outage episode kept separate from sampling state; reason-specific banners; pending evidence reads connecting |
| 19 | med | Boundary contradictions | Tests at 180/181 up and 182 idle; a test that evidence is cleared after recovery |

### Round 3: 2026-12-14

**Codex: APPROVE WITH CHANGES.**

- **Resolved:** 2, 3, 5, 13, 14, 16 and 17.
- **Blocking, and fixed above:**
  - **#8/#15 (high):** an asymmetric split such as 0/1 + 128/2 + 192/2 defeats the
    internet-peer rule. The rule is dropped: down means every peer is down, degraded
    means some are, and there is an asymmetric-split test.
  - **#18 (med):** degraded → down must still WARN. Logging is now per transition
    (table above), and `degraded → down → down → up` is tested for two WARNs and one
    INFO.
  - **#19 (med):** the never-handshaked boundary contradicted the rule. With
    confirmed evidence the profile is connecting at 180 s and 181 s, and down at
    182 s.

### Round 4: 2026-12-14

**Codex: APPROVE.** #8/#15, #18 and #19 are resolved, with no blocking findings:
"Ready to implement."

**Consensus recorded.** Codex (OpenAI `gpt-6.3-astra`) approved the plan after four
rounds. GLM, the other reviewer asked for, did not review: its account had
insufficient balance. Transcripts are in `plans/reviews/2026-12-14-vpn-tunnel-health-*.md`.
The founder said on 2026-12-14 to go ahead once Codex approves.

### Code review: 2026-12-14

**Codex: APPROVE WITH CHANGES** on the built diff, with eight findings: one high,
four medium, three low. All eight were fixed. Round 2 resolved six, partly reopened two, and raised four
more (one high: lock occupancy); all were fixed. Round 3 resolved those and raised two
mediums (per-peer reconciliation, the watcher's period); both were fixed. Round 4 resolved those
and found one last blocker (partial recovery of a down profile), fixed; round 5 tightened its
banner, and **round 6 approved** with no merge blockers. See the progress notes
(`plans/progress/2026-12-14-vpn-tunnel-health.md`, "Code review"). Finding 3 withdrew
the mixed-peer deviation, so the plan's rule that up means every peer is up stands.
