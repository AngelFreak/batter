# Codex code review, round 3: 2026-12-14

Reviewer: Codex CLI (gpt-6.3-astra), read-only sandbox. Fixes reviewed: d03aa11.

```text
VERDICT: APPROVE WITH CHANGES

### Round 2 findings

5. **Resolved.** `vpn-tunnel.ts:78–80,127–128` suppresses the obsolete down banner when a newer handshake arrives. `page.tsx:349` falls back to the checked handshake when live status is unavailable.

6. **Resolved.** `vpn-tunnel.ts:94–97` distinguishes mixed up-and-idle profiles from profiles where every peer is idle.

9. **Resolved.** `service.go:597–646` bounds the load, probes and diagnostic queries under one 15-second deadline. Resuming at the interrupted profile preserves fair coverage across rounds.

10. **Resolved.** `service.go:659–668` prevents queued catch-up rounds. `health.go:252` independently requires ten seconds of evidence. Cancellation interrupts both timer waits and active probes. The plan’s 181/182-second boundary remains correct for previously confirmed evidence.

11. **Resolved.** `service.go:467–470` calculates staleness using the server clock, exempts apply failures and modifies only the returned snapshot.

12. **Resolved.** `service_health_test.go:352–367` observes an actual failed lock attempt before releasing the mutex.

### New blocking findings

13. **Medium — `web/src/lib/vpn-tunnel.ts:36–45,78–80,94–97,128`.** Newer-handshake reconciliation operates across the whole profile indiscriminately. I reproduced a degraded profile where healthy peer A renewed its handshake while peer B remained down. The header became muted “New handshake; checking…” and the warning banner disappeared, although B still read “not answering.” Conversely, an idle peer receiving a handshake still leaves the header claiming no recent handshake. Reconcile per peer, preserve warnings for unresolved down peers, and add mixed-peer regression tests.

14. **Medium — `internal/vpn/service.go:659–668`, `web/src/lib/vpn-tunnel.ts:79,108`, `CHANGELOG.md:14–17`.** The new timer adds the entire round duration to the advertised 30-second period. With successful 14-second rounds, probes occur every 44 seconds. For a handshake at zero, samples at 176, 220, 264 and 308 seconds produce up, idle, connecting and down respectively. Detection exceeds the plan’s five-minute bound even without failed probes or contention. The UI also promises confirmation within 30 seconds. Preserve the intended cadence while skipping missed ticks, or explicitly revise the timing guarantees and test the resulting bounds.

**Verification:** All 23 focused web tests and both TypeScript checks passed. The read-only sandbox blocked Go’s temporary build directory, and the escalation request failed. I reviewed the Go tests statically. No files were edited.

```
