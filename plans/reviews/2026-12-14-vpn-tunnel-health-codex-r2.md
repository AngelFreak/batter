# Codex plan review, round 2: 2026-12-14

Reviewer: Codex CLI (gpt-6.3-astra), read-only sandbox. Plan: plans/2026-12-14-vpn-tunnel-health.md

```text
VERDICT: APPROVE WITH CHANGES

The revised detector addresses the original outage and the common idle-tunnel false positive. Several edge cases and state transitions still need specification before implementation.

### Round 1 findings

| # | Status | Assessment |
|---|---|---|
| 1 | Resolved | Later-probe confirmation protects the normal first packet after idle. |
| 2 | Partially | Retained evidence covers new profiles, but misses some failed rekeys. See #14. |
| 3 | Partially | Local-send limitation documented. Kernel assumptions and detection bound remain overstated. |
| 4 | Resolved | Separate probe, preserved baselines and sanitized logging. |
| 5 | Partially | Real handshake required, but failed-apply propagation is contradictory. |
| 6 | Resolved | Independent context, bounded rounds, `TryLock` and joined shutdown. |
| 7 | Resolved | Consistent lock order, independent snapshots and race testing. |
| 8 | Partially | Per-peer tracking works. Internet-peer aggregation can misreport partial outages. |
| 9 | Resolved | Explicit disclosure, nil guard and RBAC coverage. |
| 10 | Resolved | Real-kernel outage, recovery, isolation and LAN coverage planned. |
| 11 | Partially | Good mutation list, but boundary expectations conflict and evidence clearing needs a stronger test. |
| 12 | Resolved | Attention count/filter agree. Viewer polling and independent chip are compatible with existing code. |

### New and remaining findings

Line references below are to `plans/2026-12-14-vpn-tunnel-health.md`.

13. **Medium — `:49–65` — Kernel signal is overstated.** Linux also sends handshake responses through the [counted socket path](https://github.com/torvalds/linux/blob/master/drivers/net/wireguard/socket.c#L157-L188), before responder confirmation. [Linux send.c](https://github.com/torvalds/linux/blob/master/drivers/net/wireguard/send.c#L78-L99) and [timers.c](https://github.com/torvalds/linux/blob/master/drivers/net/wireguard/timers.c#L175-L184) confirm this. Describe growth as evidence of handshake traffic, not exclusively unanswered initiations. Allow one second of margin for the [dump’s truncated timestamp](https://git.zx2c4.com/wireguard-tools/tree/src/show.c).

14. **High — `:60–65,82–85,122–126` — Established tunnels can still miss a failed burst.** After a successful handshake, lost replies can trigger retries around 15 seconds later. [Linux retry timers](https://github.com/torvalds/linux/blob/master/drivers/net/wireguard/timers.c) can exhaust before 180 seconds. All growth is then discarded and the peer remains idle. Document and test this unavoidable counter-only blind spot. Qualify 3–5 minutes as conditional on continuing eligible traffic and successful probes.

15. **High — `:91–99,195–197` — Partial outage becomes total outage.** Two peers owning opposite `/1` prefixes can lose one half while the other works. The fallback can also promote an unrelated peer. Introduce `degraded` for partial failure, reserve the categorical no-internet warning for confirmed total failure, and specify which peer supplies the profile handshake timestamp.

16. **High — `:103–104,165–175,307–308` — Failed apply can disappear from device health.** Resetting the tracker while overlaying `apply_failed` only in `ProfileInfo` leaves `DownProfiles()` empty. Publish enabled apply failures into the tracker immediately, including both failure exits in `internal/vpn/service.go:392–406`. Test both API surfaces before another probe.

17. **Medium — `:108–114,138–140` — Incomplete successful dumps are undefined.** A header-only dump or missing configured peer can produce vacuous `up` or erase evidence. Reconcile samples by public key, reject incomplete snapshots and malformed link output, and preserve previous state. Never log the error returned by `internal/vpn/tunnel.go:277` verbatim.

18. **Medium — `:154–167,206–214` — Recovery and messaging are inconsistent.** Resetting state on reapply loses the outstanding recovery transition. Pending evidence also reads idle, and the generic banner claims Batter keeps retrying even for `apply_failed`. Preserve outage history separately from sampling baselines, define recovery explicitly, and use reason-specific messages.

19. **Medium — `:274–286,339–344` — Boundary and mutation tests need correction.** The plan says 181 seconds is up, contradicting the rules. Assert 180 seconds up, 181 seconds idle without evidence, and down only with qualifying evidence. After recovery, advance beyond 180 seconds with flat TX and assert idle to kill the evidence-clearing mutation.

Read-only review completed. No files changed or tests run.
```
