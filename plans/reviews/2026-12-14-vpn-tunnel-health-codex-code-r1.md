# Codex code review, round 1: 2026-12-14

Reviewer: Codex CLI (gpt-6.3-astra), read-only sandbox. Diff: 38f575e..c09a7b1 against plans/2026-12-14-vpn-tunnel-health.md

```text
VERDICT: APPROVE WITH CHANGES

1. **High — `internal/vpn/service.go:563,603`** — Health checks can be starved indefinitely. The watcher runs every 30 seconds, while the admin page polls every five seconds and `List()` holds `s.mu` across every profile’s database query and commands. If those schedules align, every `TryLock` can fail, silently freezing detection. Keep `TryLock`, but schedule a short, cancellable retry with jitter after contention. Test repeated collisions followed by a successful probe.

2. **Medium — `internal/vpn/service.go:579–583`** — A health-round timeout is treated as shutdown. A consistently hanging command on one profile silently prevents every subsequent profile from being checked. Distinguish deadline expiry from lifetime cancellation, give individual probes bounded timeouts, and log a warning once per failure streak. Test a stalled first profile followed by a healthy second profile.

3. **Medium — `internal/vpn/health.go:257–258,368–372`** — The documented mixed-peer deviation can report a false recovery. After a degraded profile is reapplied, its previously broken peer can become idle without ever handshaking. If another peer is up, the profile becomes up, closes the outage and logs “tunnel back up.” Restore the approved all-peers-up rule, or require recovery evidence from previously failed peers before closing an episode. Add a reapply regression test with one recovered and one unconfirmed peer.

4. **Medium — `internal/vpn/service.go:630–632`** — The diagnostic phone-count query can consume the remaining startup or health-round timeout while holding `s.mu`. During `Sync`, this can leave subsequent profiles attempting their firewall and tunnel setup with an expired context. A query failure also produces a misleading `phones=0` warning. Remove the count query from the startup apply-failure path and bound any remaining diagnostic lookup independently. Omit the count when unavailable.

5. **Medium — `web/src/lib/vpn-tunnel.ts:30–37`, `web/src/app/admin/vpn/page.tsx:348–359`** — The admin page ignores `checked_at`, allowing a cached “Tunnel up” to remain green indefinitely after probe failures. It also combines a freshly queried handshake with an older health state, so recovery can display “2s ago · NOT ANSWERING.” Show stale health explicitly after missed checks and render handshake and peer state from the same observation, or indicate when a newer handshake awaits confirmation.

6. **Low — `web/src/lib/vpn-tunnel.ts:37,75`** — The idle hint claims nothing has tried to send, and the outage banner claims WireGuard keeps trying. Both contradict scenarios explicitly covered by the state-machine tests, including failed bursts followed by silence. Describe the observed evidence without asserting current retry activity or the absence of earlier traffic.

7. **Low — `web/src/lib/vpn-tunnel.test.ts:36–40`** — The production-outage regression test never supplies `status.up: true`. I restored interface-UP precedence in memory and all five tunnel tests still passed. Supply a profile containing both `status.up: true` and `tunnel.state: 'down'`, then assert the warning wins.

8. **Low — `internal/vpn/health_test.go:229–235`** — The counter-reset test starts with no attempt evidence, so removing the evidence-clearing branch still passes. Establish a confirmed down state first, drop the counter, then assert idle across subsequent flat samples.

**Other checks:** I found no lock-order inversion, tracker snapshot aliasing, RBAC regression, new private-key disclosure, or direct modification of routing or kill-switch commands. The watcher is joined before database closure.

**Verification:** All 18 focused web tests and both TypeScript checks passed. The Go race-test approval request failed, so I could not independently rerun it. The progress report also lacks the planned `make test-lan` result. No files were edited.
```
