# Codex code review, round 2: 2026-12-14

Reviewer: Codex CLI (gpt-6.3-astra), read-only sandbox. Fixes reviewed: 7ace1a4.

```text
VERDICT: APPROVE WITH CHANGES

### Round 1 findings

1. **Resolved.** `service.go:641–658` retries contention ten times with randomized, cancellable waits. This breaks synchronization with periodic admin requests. Shutdown interrupts the waits promptly.

2. **Resolved.** `service.go:598–609` gives each probe an independent five-second timeout. A timed-out probe preserves its previous state, warns once per failure streak, and allows subsequent profiles to run. The aggregate timeout issue is covered in finding 9 below.

3. **Resolved.** `health.go:267–272` requires every peer to be up. The reapply regression test covers false recovery. Single-peer behavior is unchanged.

4. **Resolved.** `service.go:443,672–675,696–703` removes the diagnostic query from apply failures and independently bounds remaining lookups. Failed lookups omit the count.

5. **Not resolved. Medium.** `vpn-tunnel.ts:91–110,127–139` fixes the original peer label, but the banner still contradicts newer live evidence. I reproduced “The tunnel has never had an answer” alongside “new handshake; checking.” A failed live status query can also produce “never · ANSWERING.” Reconcile the banner and handshake row with the same observation.

6. **Not resolved. Low.** `vpn-tunnel.ts:68` removes the original unsupported traffic claim, but its replacement says “No handshake in the last 3 minutes.” The restored aggregation rule makes an up-plus-idle profile idle even when one peer handshaked five seconds ago, exactly as in `health_test.go:259`. Describe the idle peers specifically. The outage banner’s original continuous-retry claim is fixed.

7. **Resolved.** `vpn-tunnel.test.ts:36–48` now supplies `status.up: true` alongside a down tunnel and asserts both warning tone and banner presence.

8. **Resolved.** `health_test.go:237–247` establishes confirmed down evidence before resetting the counter, then checks two consecutive idle samples.

### Additional findings

9. **High — `service.go:579–615,672–675`.** Removing the round deadline allows health checks to monopolize `s.mu` for minutes. For N enabled profiles, the nominal timeout budget is **3 + 5N seconds**, plus up to three seconds per transition into down. At the supported maximum of 32 profiles, that is 163 seconds with hanging probes or up to 259 seconds with slow successful probes and diagnostic lookups. List, Get, Create, Update and Delete all wait behind this lock. Bound aggregate lock occupancy while preserving fair coverage of subsequent profiles.

10. **Medium — `service.go:624–632`, `health.go:236–239`.** An overrun leaves a ticker event ready, so the next round can start immediately. If earlier profiles stalled in one round and respond promptly in the next, a later profile can be sampled twice milliseconds apart. Any later timestamp confirms attempt evidence, potentially declaring a healthy handshake down before its response arrives. Enforce a minimum confirmation interval or prevent catch-up rounds.

11. **Medium — `vpn-tunnel.ts:17–21`, `page.tsx:288–289`.** Staleness compares server timestamps directly against the browser clock. I reproduced a five-second-old check appearing stale with a browser four minutes ahead, and a five-minute-old check remaining green with a browser four minutes behind. Base freshness on server-calculated age or a server-time reference.

12. **Low — `service_health_test.go:334–358`.** The retry test relies on a 600 ms sleep without establishing that the watcher attempted the lock. A delayed goroutine can make the test pass without exercising contention, particularly under a loaded race-test runner. Synchronize on an observed busy attempt before releasing the lock.

**Verification:** All 21 focused web tests and both TypeScript checks passed. I reviewed the Go tests statically. `BATTER_TEST_DATABASE_URL` was unset, so I could not independently verify the database-backed tests under `-race`. No files were edited.

```
