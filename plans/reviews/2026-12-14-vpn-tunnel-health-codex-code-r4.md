# Codex code review, round 4: 2026-12-14

Reviewer: Codex CLI (gpt-6.3-astra), read-only sandbox. Fixes reviewed: 6a550cc; whole branch diff 38f575e..6a550cc.

```text
VERDICT: APPROVE WITH CHANGES

13. **Resolved.** `web/src/lib/vpn-tunnel.ts:46–55` now checks renewals per peer. A healthy peer renewing preserves another peer’s outage warning, and an idle peer renewing triggers confirmation. Both regression cases pass.

14. **Resolved.** `internal/vpn/service.go:658–674` restores the 30-second cadence and discards missed ticks. The UI also removes the unconditional confirmation deadline.

15. **Medium — merge blocker.** `web/src/lib/vpn-tunnel.ts:51–52,110–114,138–151`. I reproduced a partial recovery with two previously down peers. After A handshakes and B remains down, the header says “No handshake yet” and the banner says the tunnel has never received an answer, while A’s row reports a new handshake. Preserve B’s warning, but show partial recovery pending confirmation without asserting a total outage. Add this two-down-peer regression test.

No other merge blockers found across the requested diff.

**Verification:** All 24 focused web tests and both TypeScript checks passed. Go tests were reviewed statically because the test database was unavailable. No files were edited.

```
