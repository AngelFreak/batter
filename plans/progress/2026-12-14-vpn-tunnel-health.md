# Progress: say when a VPN profile's tunnel is dead

Plan: `plans/2026-12-14-vpn-tunnel-health.md`. Branch `feature/vpn-tunnel-health`.

## Built

- `internal/vpn/health.go`: the probe (`ip -o link show`, `wg show dump`, nothing
  else), the per-peer evidence rule, profile aggregation, and the tracker with
  outage episodes.
- `internal/vpn/service.go`:
  - `CheckHealth` (`TryLock`), `WatchHealth` (its own context, 20 s per round,
    joined at shutdown) and `DownProfiles`;
  - `ProfileInfo.Tunnel`;
  - `apply` resets sampling on every attempt and publishes `apply_failed` at both
    failure exits;
  - the startup line is now "tunnel configured; waiting for a handshake".
- `DeviceInfo.vpn_down`, set in `mergeDevices`, with a nil guard in the router.
- Web:
  - `vpnStatus` (in `device-status.ts`);
  - `vpn-tunnel.ts` (header chip and banner);
  - the device card chip;
  - the viewer header chip, independent of a session;
  - the Attention filter includes `vpn_down`.

### Deviations from the plan

- **Mixed peer states: deviation withdrawn.** The first build read a profile with
  one peer up and one idle as up. Codex's code review (finding 3) showed that this
  could end an outage falsely: after a re-apply, a dead peer that is merely quiet
  would close it. The plan's rule is back: up means every peer is up.
- **Apply failures log twice.** An apply failure also logs the
  "tunnel down: not applied" WARN, as a transition into down. The plan's logging
  table only named the no-handshake message. The apply ERROR line is still there
  too, so an apply failure produces two lines.
- **Admin page additions** (from the code review, findings 5 and 6):
  - "Not checked since X" when the last successful check is over 3 minutes old;
    apply failures are exempt, since they are never re-checked;
  - a peer's handshake shown with "new handshake; checking" when it is newer than
    the last check;
  - the idle and down texts now claim only what Batter observed.
- **Lint.** `npm run lint` can't run: the repo has no ESLint config, so `next lint`
  stops at its interactive setup prompt. This was already the case. Style is
  checked by `palette-guard.test.ts`, which runs in `npm test`.

## Tests

- `go test -race ./...` with `BATTER_TEST_DATABASE_URL`: a throwaway
  `postgres:16-alpine` on `127.0.0.1:5434`, with `adb` on PATH. All packages pass.
- `npm test` passes: 138 tests, including the new `vpn-tunnel.test.ts` and
  additions to `device-status.test.ts` and `dashboard-filter.test.ts`.
- `npx tsc --noEmit` and `npm run build` pass.

## Mutation check (2026-12-14)

Each mutation was applied to production code, the listed tests were run, and the
file was restored from git. **All 26 were killed by a failing test.** Two first
runs died on a TypeScript compile error rather than a test (`vpnStatus` returns
null; banner never shown), and one did not apply because its pattern matched twice
(`tunnelView`). Those three were re-run with mutations that type-check, and tests
killed them.

| Mutation | Result |
|---|---|
| stale boundary <= -> < | killed: --- FAIL: TestHealthFreshHandshakeIsUpWithinMargin (0.00s) |
| drop the 1 s margin | killed: --- FAIL: TestHealthFreshHandshakeIsUpWithinMargin (0.00s); --- FAIL: TestHealthBurstThenQuietOnNewProfileIsDownAfterGrace (0.00s) |
| drop the tx-rose check | killed: --- FAIL: TestHealthIdleTunnelWithFlatTxStaysIdle (0.00s); --- FAIL: TestHealthNeverHandshakedAgesFromApplyNot1970 (0.00s) |
| rx instead of tx | killed: --- FAIL: TestProbeReadsHandshakeAndTx (0.00s); --- FAIL: TestCheckHealthReportsADeadTunnelOnce (0.53s) |
| drop 'both probes sessionless' | killed: --- FAIL: TestHealthGrowthInASessionsLastSecondsIsNotEvidence (0.00s); --- FAIL: TestHealthEstablishedTunnelBlindSpot (0.00s) |
| drop confirm-on-a-later-probe | killed: --- FAIL: TestHealthDeadTunnelIsDownAfterConfirmation (0.00s); --- FAIL: TestHealthFirstPacketAfterLongIdleIsNotAnOutage (0.00s) |
| don't clear evidence on a new handshake | killed: --- FAIL: TestHealthEvidenceIsClearedOnRecovery (0.00s) |
| share baselines across peers | killed: --- FAIL: TestHealthPeersKeepSeparateBaselines (0.00s); --- FAIL: TestHealthProfileDownOnlyWhenEveryPeerIsDown (0.00s) |
| profile down when any peer is down | killed: --- FAIL: TestHealthPeersKeepSeparateBaselines (0.00s); --- FAIL: TestHealthProfileDownOnlyWhenEveryPeerIsDown (0.00s) |
| don't reset sampling on apply | killed: --- FAIL: TestReapplyKeepsTheOutageOpenUntilUp (0.41s) |
| treat a probe error as down | killed: --- FAIL: TestProbeFailureKeepsTheLastState (0.42s) |
| treat an incomplete dump as up | killed: --- FAIL: TestProbeFailuresAreErrorsNotOutages (0.00s) |
| degraded counted as down for vpn_down | killed: --- FAIL: TestHealthProfileDownOnlyWhenEveryPeerIsDown (0.00s) |
| kill-switch apply failure not published | killed: --- FAIL: TestApplyFailureIsDownBeforeAnyCheck (0.73s); --- FAIL: TestApplyFailureIsDownBeforeAnyCheck/nft (0.23s) |
| bring-up apply failure not published | killed: --- FAIL: TestApplyFailureIsDownBeforeAnyCheck (0.78s); --- FAIL: TestApplyFailureIsDownBeforeAnyCheck/wg_setconf (0.26s) |
| re-apply closes the episode | killed: --- FAIL: TestHealthReapplyResetsSamplingButKeepsTheOutage (0.00s); --- FAIL: TestReapplyKeepsTheOutageOpenUntilUp (0.40s) |
| no WARN on degraded -> down | killed: --- FAIL: TestHealthEscalationLogsDegradedThenDownThenRecovery (0.00s) |
| log on every round | killed: --- FAIL: TestHealthIdleTunnelWithFlatTxStaysIdle (0.00s); --- FAIL: TestHealthDownIsStickyAndRecoversOnce (0.00s) |
| cancelled probe reads as missing | killed: --- FAIL: TestProbeCancelledIsAnErrorEvenIfOutputSaysMissing (0.00s) |
| watcher ignores cancel | killed: --- FAIL: TestWatchHealthStopsWhenCancelled (5.41s) |
| DownProfiles returns empty | killed: --- FAIL: TestDevicesFlagPhonesOnADeadTunnel (0.79s) |
| mergeDevices ignores the flag | killed: --- FAIL: TestDevicesFlagPhonesOnADeadTunnel (0.60s) |
| vpnStatus returns null | killed (re-run): 2 web tests fail |
| tunnelView ignores tunnel health (old status.up behaviour) | killed (re-run): 2 web tests fail |
| attention filter ignores vpn_down | killed (re-run): 1 web test fails |
| banner never shown | killed (re-run): 1 web test fails |

## Real kernel WireGuard: `test/vpnit` (2026-12-14, runcho)

`BATTER_DOCKER_IT=1 go test ./test/vpnit/ -v`: **PASS** in 512 s. Every subtest
passes, old and new. The new ones:

- **"tunnel health: both profiles up after real handshakes"** (25 s).
- **"tunnel health: B's dead server is reported down once; A stays up"** (307 s,
  including a 65 s wait to make sure it doesn't flap):
  - after `compose stop wgserver-b`, B reads `down` / `no_handshake`;
  - its interface is still UP and `tx_bytes` rose;
  - A stays `up`;
  - B is still blocked;
  - exactly one "tunnel down" WARN for B;
  - no key in the API or the logs.
- **"tunnel health: B is reported up again when its server is back"** (31 s): B is
  `up` again with no re-apply, and one "tunnel back up" line.

## Browser (2026-12-14, runcho)

**Rig:** the vpnit compose stack, with the web app published on localhost:
- the real image, real kernel WireGuard, server A working;
- a profile **PL1** pointed at TEST-NET-1 `192.0.2.1:51820`, which never answers,
  with PersistentKeepalive 25;
- **Lab** disabled;
- three phone rows: two on PL1, one on SE-Stockholm. They are not real phones, so
  they read Offline, and their screenshot and session calls 404 or 500 because the
  rig has no adb. That is unrelated to this change.

It was driven by **Playwright 1.57 with headless Chromium 159 (build 1255)** at
1440×900 and 390×844. Claude-in-Chrome wasn't used: the user's Chrome can't reach
the stack's localhost ports on runcho.

PL1 was created at 08:42:58. It read `connecting` from the first check, and
**`down` at 08:46:39**, about 3.7 minutes later. The container log has one line:

```
{"level":"WARN","msg":"vpn: tunnel down: no handshake; its phones have no internet","component":"vpn","profile":"PL1","iface":"wg0","last_handshake":"never","phones":2}
```

Seen, with screenshots in `2026-12-14-vpn-tunnel-health/`:

- **VPN page** (`vpn-PL1-*.png`):
  - header "⚠ No handshake yet · 2 phones";
  - banner "Its 2 phones have no internet. The tunnel has never had an answer from
    the VPN server. WireGuard keeps trying; check the VPN server.";
  - peer "never · NOT ANSWERING", 0 B received / 5.3 KiB sent. That is lungo's
    pattern, which the old page called "Tunnel up".
- **SE-Stockholm** (`vpn-SE-Stockholm-*.png`): "● Tunnel up", handshake 2 m ago,
  "answering".
- **Lab** (`vpn-Lab-*.png`): "○ Off".
- **Dashboard** (`dashboard-*.png`): Desk 1 and Desk 2 show "⚠ No internet: VPN
  down" under Offline; Desk 3 (SE-Stockholm) does not.
- **Attention filter** (`dashboard-attention-1440.png`): the tile shows 2, and the
  list shows Desk 1 and Desk 2. Streaming is 0 and Offline is 3, both unchanged.
- **Viewer** (`viewer-*.png`): the header shows the chip and its sentence with no
  session running.

**Fixed after the first walk:** the Off chip's screen-reader hint repeated the
"Its phones have no internet" text beside it, so the hint was removed. The image
was rebuilt and the stack walked again; the screenshots are from the second walk.

## Code review (Codex, 2026-12-14)

Codex reviewed the code diff `38f575e..c09a7b1` against the plan. Its verdict was
**APPROVE WITH CHANGES** with eight findings; the transcript is in
`plans/reviews/2026-12-14-vpn-tunnel-health-codex-code-r1.md`. It found no lock-order
inversion, no RBAC regression, no key disclosure, and no change to the routing or
kill-switch commands. All eight are fixed:

| # | Finding | Fix | Test |
|---|---|---|---|
| 1 (high) | A request holding the profiles on the same period could make every 30 s `TryLock` fail and freeze detection | A watcher round retries up to 10 times after 0.25–1.25 s random waits | `TestWatchHealthRetriesWhileProfilesAreBusy` |
| 2 (med) | A 20 s round timeout was treated as shutdown, so one hanging command stopped the remaining profiles' checks | Each probe gets its own 5 s timeout, and the profile load and phone count get 3 s each; only the watcher's own context ends a round. A timed-out probe is a probe failure, warned once per streak | `TestHangingProbeCostsOnlyItsProfile` |
| 3 (med) | The mixed-peer deviation could end an outage falsely after a re-apply | The plan's rule is back: up means every peer is up | `TestHealthQuietPeerAfterReapplyDoesNotEndAnOutage` |
| 4 (med) | The phone count query ran under `s.mu` on the apply path's context, and a failed count logged `phones=0` | No count on the apply path; elsewhere it has its own 3 s timeout and is omitted when it fails | `TestApplyFailureIsDownBeforeAnyCheck` (no `phones=`) |
| 5 (med) | The page ignored `checked_at`, so a cached "Tunnel up" could stay green; a live handshake could sit beside an older "not answering" | "Not checked since X" after 3 minutes; "new handshake; checking" | `vpn-tunnel.test.ts` (stale, peer word) |
| 6 (low) | The idle hint and down banner claimed more than was observed | Reworded | `vpn-tunnel.test.ts` (texts) |
| 7 (low) | The prod-outage web test never set `status.up: true` | It now does, and asserts the warning | `vpn-tunnel.test.ts` |
| 8 (low) | The counter-reset test started without evidence | A new test confirms down first, then resets the counter | `TestHealthCounterResetClearsEvidence` |

Codex also noted that `make test-lan` was missing from these notes. It has now run:

- **`test/lanit`** (2026-12-14, runcho, the image before the review fixes): **PASS**
  in 447 s, all 18 subtests, including "a tunnel going down blocks only its phones"
  and "wiped routing blocks instead of leaking". Routing and the kill switch are
  unchanged by this work.

### Mutation check of the fixes (2026-12-14)

Each mutation was applied to a backup-protected file, tested, and restored; the
working tree diff was the same before and after the run. **All 9 were killed.** The
per-probe timeout mutation first failed to build, so it was re-run as a version
that compiles (`WithCancel` instead of `WithTimeout`), and a test killed that too.

| Mutation | Result |
|---|---|
| any peer up is up (old rule) | killed: --- FAIL: TestHealthQuietPeerAfterReapplyDoesNotEndAnOutage |
| no retry while busy | killed: --- FAIL: TestWatchHealthRetriesWhileProfilesAreBusy |
| apply failure counts phones | killed: --- FAIL: TestApplyFailureIsDownBeforeAnyCheck |
| counter reset keeps evidence | killed: --- FAIL: TestHealthCounterResetClearsEvidence |
| stale checks never shown | killed: 1 web test fails |
| apply_failed goes stale | killed: 1 web test fails |
| peer word ignores newer handshake | killed: 1 web test fails |
| peer word shown when stale | killed: 1 web test fails |
| no per-probe timeout (WithCancel; re-run) | killed: TestHangingProbeCostsOnlyItsProfile: a hanging probe held the round |
