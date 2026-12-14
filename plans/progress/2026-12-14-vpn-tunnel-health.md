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

- **Mixed peer states.** The plan said "up: every peer is up". A profile with one
  peer up and another idle, and none down or connecting, now reads **up**, not
  idle. An unused peer shouldn't make a working tunnel look idle. Down and
  degraded are unchanged.
- **Apply failures log twice.** An apply failure also logs the
  "tunnel down: not applied" WARN, as a transition into down. The plan's logging
  table only named the no-handshake message. The apply ERROR line is still there
  too, so an apply failure produces two lines.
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
