# Codex plan review, round 3: 2026-12-14

Reviewer: Codex CLI (gpt-6.3-astra), read-only sandbox. Plan: plans/2026-12-14-vpn-tunnel-health.md

```text
VERDICT: APPROVE WITH CHANGES

The plan is close, but three correctness issues remain before implementation.

### Per-finding status

- **#2 — Resolved.** Early attempt evidence survives quiet periods.
- **#3 — Resolved.** Detection limits and timing assumptions are documented.
- **#5 — Resolved.** Apply resets sampling, and only real handshakes establish health.
- **#8 — Partially resolved.** Multi-peer aggregation still misses valid routing configurations.
- **#11 — Partially resolved.** Mutation coverage improved, but the boundary contradiction remains.
- **#13 — Resolved.** Response accounting and timestamp truncation are addressed.
- **#14 — Resolved.** The established-session blind spot is explicitly accepted and tested.
- **#15 — Partially resolved.** `degraded` handles symmetric splits but misses asymmetric splits.
- **#16 — Resolved.** Both apply failure exits publish into the tracker.
- **#17 — Resolved.** Incomplete probes preserve existing state.
- **#18 — Partially resolved.** Re-apply preserves recovery tracking, but escalation logging remains ambiguous.
- **#19 — Partially resolved.** Recovery coverage is fixed. The never-handshaked boundary still conflicts with the detection rule.

### Blocking findings

**#8/#15 — High — `plans/2026-12-14-vpn-tunnel-health.md:98–110`**

A valid three-peer split of `0.0.0.0/1`, `128.0.0.0/2`, and `192.0.0.0/2` counts only the first peer. If it fails while both others remain healthy, Batter reports total internet loss despite half the address space remaining reachable. [WireGuard routes by AllowedIPs](https://www.wireguard.com/#cryptokey-routing), and `internal/vpn/tunnel.go:185–194` installs all these prefixes.

**Change:** Account for peers contributing to IPv4 internet coverage regardless of prefix length. Add this asymmetric split as a regression test, asserting `degraded`, no `DownProfiles` entry and no `vpn_down`.

**#18 — Medium — `plans/2026-12-14-vpn-tunnel-health.md:103–107,194–200,312–313`**

A degraded episode that subsequently becomes fully down has already consumed its single WARN allowance. The total-outage alert can therefore be suppressed.

**Change:** Allow one degraded WARN and one subsequent down WARN within the same episode. Test `degraded → down → down → up`, expecting two distinct WARNs and one recovery INFO.

**#19 — Medium — `plans/2026-12-14-vpn-tunnel-health.md:74–79,89–92,329–331`**

The rule requires age greater than 181 seconds, but the new-profile example and test still specify down at 180 seconds.

**Change:** With confirmed evidence, explicitly assert connecting at 180 and 181 seconds and down at 182 seconds. Align the example and boundary mutation with that rule.

No files edited.
```
