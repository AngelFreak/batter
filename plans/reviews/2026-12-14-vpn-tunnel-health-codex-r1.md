# Codex plan review, round 1: 2026-12-14

Reviewer: Codex CLI (gpt-6.3-astra), read-only sandbox. Plan: plans/2026-12-14-vpn-tunnel-health.md

```text
VERDICT: APPROVE WITH CHANGES

The read-only architecture is sound, and I found no proposed change that would bypass the kill switch or allow direct internet access. The detection rule needs correction before implementation, particularly around idle tunnels, failed handshakes, and unreliable observations.

1. **High — A healthy idle tunnel can produce a false outage.**  
   `plans/2026-12-14-vpn-tunnel-health.md:57-63,167-170`  
   After hours of inactivity, a phone sends its first packet immediately before a poll. WireGuard sends an initiation, `tx_bytes` increases, and Batter samples before the response arrives. The plan immediately declares the tunnel down and logs a WARN. The proposed static-counter test misses this case. Require confirmation on a subsequent valid poll with no intervening handshake before declaring down. Test a successful handshake arriving between those polls.

2. **High — Failed handshake attempts can finish before detection begins.**  
   `plans/2026-12-14-vpn-tunnel-health.md:50-74,173-177`  
   A newly applied profile without PersistentKeepalive receives one traffic burst, retries unsuccessfully for roughly 100 seconds, then goes quiet. At 180 seconds, its counter is flat, so the proposed rule reports idle indefinitely. Stickiness cannot help because it never entered down. Retain evidence of unanswered attempts across the grace period, particularly for never-handshaked peers. Clear it on successful handshake or genuine reapplication. Add a test covering this sequence. [Linux retransmission timers](https://github.com/torvalds/linux/blob/master/drivers/net/wireguard/timers.c#L37-L70)

3. **Medium — The kernel signal and detection guarantees are overstated.**  
   `plans/2026-12-14-vpn-tunnel-health.md:45-55,171-177`  
   Linux does count handshake initiations in `tx_bytes`, but only when the local send succeeds. A missing route to the endpoint can leave the counter flat despite repeated attempts. The 120-second time-based rekey also depends on the initiator role and traffic. Retransmissions include jitter. Document these limitations, qualify the 210-second detection bound, and avoid treating flat counters as proof of healthy idleness. [Linux socket accounting](https://github.com/torvalds/linux/blob/master/drivers/net/wireguard/socket.c#L157-L188), [send logic](https://github.com/torvalds/linux/blob/master/drivers/net/wireguard/send.c#L114-L127), [timer constants](https://github.com/torvalds/linux/blob/master/drivers/net/wireguard/messages.h#L37-L46)

4. **High — Command failures are indistinguishable from actual tunnel failures.**  
   `internal/vpn/tunnel.go:236-266,269-279`, `plans/2026-12-14-vpn-tunnel-health.md:77-78,93-98`  
   A failed `ip` command yields `Up=false`. A failed `wg` command yields an empty peer list. Malformed counters silently become zero. These can generate false outages, erase baselines, or incorrectly clear an existing outage. Introduce a health-specific observation result that distinguishes confirmed missing/down interfaces from failed or incomplete samples. Preserve the last valid observation on transient errors, expose its age, and suppress transitions during cancellation. Never log raw dump output, since it contains private and preshared keys.

5. **Medium — Successful interface creation is still being confused with tunnel health.**  
   `internal/vpn/service.go:383-409`, `internal/vpn/tunnel.go:181-195`, `plans/2026-12-14-vpn-tunnel-health.md:61-67,102-105`  
   Using `upAt` as a handshake substitute can label a never-handshaked tunnel up for three minutes. Additionally, route installation can fail after the interface is already UP. Treat `upAt` solely as a grace-period reference, require an actual recent handshake for `up`, and give apply failures explicit precedence. Change the startup log to `vpn: interface configured`. Invalidate old health on every reapply attempt, including failures and early returns.

6. **High — Watcher shutdown and lock acquisition need an explicit design.**  
   `cmd/batter/main.go:48-49,121-154,205-208`, `internal/vpn/service.go:133-135,374-377`, `docker-compose.yml:54`  
   The startup context expires after 60 seconds. Reusing it would silently terminate monitoring. A watcher blocked on `s.mu.Lock()` also cannot respond to cancellation while an apply holds the mutex for up to 30 seconds, consuming the entire container shutdown allowance. Use a separate lifetime context, bounded polling deadlines, cancellation-aware or nonblocking lock acquisition, and a completion channel. Cancel and join the watcher before closing the database on every shutdown path.

7. **Medium — Define lock ordering and snapshot ownership.**  
   `plans/2026-12-14-vpn-tunnel-health.md:85-109,178-179`, `internal/vpn/service.go:209-225,416-427`  
   The separate health mutex is appropriate. Specify `s.mu` → health mutex as the only nested order, keep command execution and database queries outside the health mutex, and return copied maps and immutable `TunnelHealth` snapshots. Otherwise JSON serialization can race with tracker updates. Add `go test -race` coverage for concurrent polling, listing, reapplication, deletion, and device reads, including a deliberately blocked apply.

8. **Medium — One failed peer does not establish that every phone has lost internet.**  
   `internal/vpn/config.go:204-224`, `internal/vpn/tunnel.go:185-194`, `plans/2026-12-14-vpn-tunnel-health.md:75-76,125-138`  
   Multiple peers with distinct AllowedIPs are supported. A failed secondary peer can coexist with a working IPv4 default-route peer. Report partial degradation separately or restrict the categorical phone outage warning to failures affecting the applicable internet route. Also handle never-handshaked peers explicitly and avoid claiming continuous retries since the last handshake.

9. **Low — RBAC is broadly correct, with a small additional disclosure.**  
   `internal/api/handlers/devices.go:133-143,217-244,273-291`, `internal/api/router.go:114-124,170-183`, `plans/2026-12-14-vpn-tunnel-health.md:113-119,203-204`  
   Existing device filtering protects inaccessible phones. The boolean does disclose shared profile availability, and a user with manage permission can infer other profiles' availability by assigning them to a phone. Explicitly accept that disclosure. Test authorized and unauthorized users on both device endpoints, and verify that profile names remain free of health details. Guard against assigning a typed nil `*vpn.Service` to the optional interface.

10. **Medium — Strengthen the fail-closed integration coverage.**  
    `test/vpnit/vpn_test.go:1-16,268-275,336-361`, `test/lanit/lan_test.go:852-877`, `internal/vpn/service_test.go:26-57`  
    Reuse the existing stopped-server-B scenario. Verify a genuine handshake before stopping it, then assert interface UP, stale handshake, increasing TX, `no_handshake`, exactly one WARN, continued blocking, and unaffected profile A. Restore B and verify recovery without reapplication. Add a fake-command allowlist proving health checks execute only the two read operations. Include `make test-lan` in verification because `vpnit` has no phone network.

11. **Medium — The mutation list lacks several essential assertions.**  
    `plans/2026-12-14-vpn-tunnel-health.md:184-217`, `internal/api/router_test.go:124-141`  
    The `>` → `>=` mutation requires an explicit sample at exactly 180 seconds with rising TX. Add deterministic boundary tests immediately below, at, and above the threshold. Include mutations for using RX instead of TX, ignoring handshake recovery, sharing peer baselines, retaining health after failed reapply, and interpreting probe errors as down. The router harness currently accepts a concrete VPN service, so specify how the proposed fake health provider will be injected.

12. **Low — Dashboard counts and viewer visibility need explicit treatment.**  
    `web/src/lib/dashboard-filter.ts:14-27`, `web/src/app/dashboard/page.tsx:150-155,233`, `web/src/components/viewer/viewer-header.tsx:39-66`, `web/src/app/devices/[serial]/page.tsx:146,181`  
    Moving a streaming phone into Attention reduces the displayed streaming count even while it continues streaming. Count active sessions independently if that summary should remain accurate. Render the VPN warning independently of `live`, so it remains visible when a session cannot start. Test streaming-plus-VPN-down and disconnected-plus-VPN-down.

No files were edited. This was a static plan review against the repository and Linux WireGuard source. The proposed implementation and mutation tests have not been executed.
```
