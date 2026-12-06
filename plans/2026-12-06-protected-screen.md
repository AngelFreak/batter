# Plan: say when a phone's screen is protected from capture

**Date:** 2026-12-06 · **Branch:** `feature/protected-screen` (worktree, from `main` @ 38f575e)
**Status:** built and verified; code review APPROVE (GLM-5.3); awaiting founder review and merge.

## What

When an app on a phone marks its screen as protected (Android's `FLAG_SECURE`),
Batter shows that screen as black. Today nothing explains why. This change detects a
protected window on the phone's screen while a session runs, and says so wherever the
picture is shown:
- the viewer;
- the dashboard card's thumbnail;
- the Multi View cell.

Batter can't show the protected content. The point is to replace an unexplained black
picture with the reason, and to say that touch and keys still work.

## Why

The founder reported on 2026-12-06 that "privacy screens in apps … get black", and on
hearing the cause answered "Yes do what we can".

Checked on the two test phones (Pixel 8a, Android 17; Galaxy A06, Android 16):
- **The phone's screen is secure; the capture display isn't.** The phone's own display
  carries `FLAG_SECURE`. The display Batter's capture creates (`scrcpy`) carries only
  `FLAG_PRIVATE`.
- **Android blanks protected windows on capture.** It draws a `FLAG_SECURE` window only
  on secure displays. From Android 12, a capture started over adb can't get a secure
  display.

No Batter setting changes this.

## Out of scope

- **Showing protected content.** That needs root and a module that strips the flag.
  It weakens the app's protection, and many such apps refuse to run on rooted phones.
  The Pixel has Magisk, but this stays a per-phone decision for the founder, not a
  Batter feature.
- **DRM video** (Netflix and the like). It is blacked out by protected buffers, not
  `FLAG_SECURE`, and isn't detected here. The copy doesn't claim it is.
- **Recording or alerting on protected screens.**

## Approach

### Detection (backend)

- **Command:** `adb shell dumpsys window visible`, per phone with a running session,
  every 3 s, with a 3 s timeout.
  - Measured on the two phones: 25–27 KB, 66–163 ms.
  - The fuller `dumpsys window windows` is twice the size and slower.
- **Parsing:** the output is split into window blocks at `Window #N Window{… u<user> <name>}:`.
  Any user number counts (`u0`, or `u10` in a work profile). A block counts as
  protected when all of these hold:
  - `mDisplayId=0`, the phone's own screen;
  - `isOnScreen=true`;
  - its `fl=` flags include `FLAG_SECURE`. Only a line whose first field is `fl=`
    counts, so the `pfl=` and `sfl=` lines don't.
- **Flag formats:** the two phones print `fl=` differently, and both are handled.
  - The Pixel prints flag names (`fl=NOT_FOCUSABLE LAYOUT_IN_SCREEN …`). Only a token
    equal to `SECURE` counts; a substring doesn't.
  - The Samsung prints hex (`fl=21000138`), and some builds prefix it with `0x`. Bit
    `0x2000` counts.
- **Result:** the app behind the first, topmost protected window.
  - It comes from the block's `package=` line, if the block has one.
  - Otherwise it is the window name cut at `/`. A name with no `/`, such as an IME
    window, falls back to "An app".
- **Failing safe:** an unknown format or a failed command means "not detected". It
  never raises a false alarm and never touches the stream.
- **Where it lives:** new file `internal/device/protected.go`.
  - `parseProtected(dump) (app string, ok bool)`, a pure function.
  - A watcher goroutine, `StartProtectedWatcher(interval)`. `main.go` starts it beside
    the health checker and stops it in the same teardown. The interval is a parameter
    so tests can use milliseconds.
  - **Rounds never overlap.** Each round does the following, then the watcher sleeps
    until the next tick; a round that runs long delays the next instead of stacking
    adb processes.
    1. Snapshot the serials in `m.sessions` under `m.mu.RLock`, then release it.
    2. Poll those serials with no lock held, at most 4 at a time, each with a 3 s
       timeout.
    3. Take the watcher's own mutex only to write the results.
  - **Self-pruning.** A round drops every entry whose serial wasn't in its snapshot, and
    every entry whose poll found nothing. That covers all four ways a session ends:
    - `detachSession`, through Start, Stop and Restart;
    - `cleanupDeadSessions`;
    - `Shutdown`;
    - a quality restart, which keeps the key.
  - **Session check when reading.** `ListDevices` reports `protected_app` only for a
    serial that has a session, so a stale entry is never shown.
  - **Lock rule:** `m.mu` and the watcher's mutex are never held together across an adb
    call. `ListDevices` reads the watcher map with the watcher's mutex only, after
    taking its own snapshot.
- **API:** `DeviceInfo` gains `protected_app` (`omitempty`), set on the list and
  single-device responses next to `has_session`. No new endpoint and no schema change.

### Display (web)

- **Viewer:** an overlay over the screen area when `protected_app` is set.
  - Title "Protected screen". Body: "{app} hides this screen from capture, so it shows
    black here. Touch and keys still reach the phone."
  - The overlay is `pointer-events: none`, so clicks still reach the canvas and the
    phone.
- **Dashboard card:** a "Protected" chip over the thumbnail.
- **Multi View cell** and **multiplexer grid cell:** the same chip. Both show live
  video, so both go black.
- **Shared logic:** a pure helper `protectedScreen(device)` in `web/src/lib/` returns
  the label and body, or null.
- **Latency:** the viewer, dashboard and Multi View already poll device info every
  5 s. With the 3 s backend poll, the message appears within about 8 s of the app
  opening, and clears just as fast.

## Files touched

- `internal/device/protected.go`, `protected_test.go`, plus test data under
  `internal/device/testdata/` (real dumps from both phones, trimmed).
- `internal/device/manager.go`: the watcher's start and stop, map cleanup on session
  end, and the field on `DeviceInfo`.
- `internal/api/handlers/devices.go`: copy the field in the merge.
- `cmd/batter/main.go`: start the watcher, and stop it in the teardown.
- Web:
  - `web/src/lib/api.ts` (type);
  - `web/src/lib/protected-screen.ts` and its test;
  - `web/src/components/device/device-viewer.tsx`;
  - the dashboard card;
  - the Multi View cell;
  - the multiplexer grid cell.
- `CHANGELOG.md` (Unreleased), `docs/guides/TEST-MAP.md`, and this plan's progress note.

## Risks

- **Cost per phone:** 1 dumpsys per streaming phone per 3 s. For 20 phones that is
  about 7 per second on the box, with a concurrency limit of 4. The command is
  read-only and comparable to the existing screenshot work.
- **Vendor and version drift:** another Android version may print the dump differently.
  The parser fails to "not detected", and tests pin both formats seen.
- **A protected dialog over a normal app:** reported as protected, which is right,
  because that part of the picture is black.
- **A normal dialog over a protected app:** also reported as protected, though that
  dialog itself renders fine. For example, a system permission prompt over a banking
  app. This is accepted; the copy says the app "hides this screen", not that the
  whole picture is black.
- **Privacy:** the package name of the app in front is shown to anyone who can view
  the phone. They can already see its screen, so nothing new is exposed.

## Tests

- **Go:**
  - `parseProtected` on the real dumps from both phones: nothing protected.
  - The same dumps edited to add `SECURE` (names) and `0x2000` (hex): detected, with
    the right package.
  - A protected window on display 1, or with `isOnScreen=false`: not detected.
  - Garbage input: not detected.
  - **Parser pins:**
    - `SECURE` only on a `pfl=` or `sfl=` line: not detected;
    - a token containing `SECURE` (`SECURE_X`): not detected;
    - a `u10` window header: detected;
    - a no-slash window name with a `package=` line: that package;
    - one without: "An app".
  - **Manager test** with a fake adb (the script pattern in `manager_test.go`) and a
    millisecond interval:
    - a poll sets the field;
    - the next clean poll clears it;
    - a session removed by `cleanupDeadSessions` (not only `StopSession`) is cleared
      within one round;
    - a slow fake adb never runs two polls of one serial at once.
- **Web:** `protected-screen.test.ts` for the helper, including null when the field is
  missing.
- **Mutation check:** each test fails with the implementation reverted.

## Verification (§2.4)

- **Real app, real phones:** `main` + this branch on runcho, both USB phones. A
  ~10-line fixture app sets `FLAG_SECURE`. It is built with the SDK tools, installed
  on both phones for the check, and uninstalled after.
- **What to confirm:**
  - The viewer shows the overlay within about 8 s of opening the fixture, and taps
    still land.
  - Pressing Home clears it.
  - The dashboard and Multi View chips appear.
- **Formats:** confirm on both phones, so both dump formats are covered.
- **Evidence:** screenshots into `plans/progress/2026-12-06-protected-screen/`.

## Roles

| Role | Who |
|---|---|
| Orchestrator, architect, coder | Claude Opus 5.5 (Anthropic) |
| Reviewer (plan and code) | GLM-5.3 (Z.AI). Codex is over its limit until 2026-12-17. |
| Founder | approves and merges |

## Review

**Round 1: GLM-5.3 (Z.AI) through the `glm` CLI, read-only, 2026-12-06. APPROVE WITH
CHANGES.** It judged the approach sound and the cost acceptable. All findings are folded
in above.

1. **Parser pins:**
   - anchor `fl=` so `pfl=` and `sfl=` lines don't match;
   - require token equality for `SECURE`;
   - accept any user number in the window header;
   - fall back to the `package=` line for window names without a `/`.
2. **Session cleanup:** "removed when its session ends" had no single hook, because
   sessions end in four places. Replaced by self-pruning rounds from a snapshot of
   `m.sessions`.
3. **Overlapping rounds:** a 3 s ticker could stack rounds and adb processes on a slow
   fleet. Rounds are now sequential.
4. **Locks:** the lock rule is now written down.
5. **Shutdown:** the watcher's stop goes in `main.go`'s teardown.
6. **Tests:** an injectable interval, a cleanup test through `cleanupDeadSessions`, and
   the parser pins as named cases.
7. **Multiplexer:** it shows live video and was left out. Now in scope.
8. **Release notes:** at release, the portal release notes go out with the changelog
   (§2.7). Recorded for release time; not part of this change.

**Round 2, same reviewer, 2026-12-06: APPROVE.** All 8 findings are resolved and no new
blocking issue was found. Two of its three small notes are folded in above:
- an optional `0x` prefix on hex flags;
- `main.go` both starts and stops the watcher.

The third note is about dump order and the label: with two protected windows, the
topmost is assumed to come first. It is noted in the code.

**Consensus:** reached 2026-12-06.

**Presented to the founder.** The founder had already asked for this ("Yes do what we
can", 2026-12-06, in reply to the offer of exactly this change); the build starts
from this version.

## Code review

**GLM-5.3 (Z.AI) through the `glm` CLI, read-only, 2026-12-06, on commit 30cf1c3.
VERDICT: APPROVE.** It checked the parser against all four real dumps, the lock
rule and shutdown order, that the tests exercise the production paths, the web
overlay and chips (pointer events, no HTML injection), the match with this plan,
and the CHANGELOG and TEST-MAP. It found no blocking issue. Its three nits are fixed in the
follow-up commit:

1. The last window block took in the dump's global trailer. A block now stops at
   its `isOnScreen=` line. Pinned by a test.
2. A lone flag token was tried as hex before the name check. Names are now checked
   first, and a lone token counts as hex only with a `0x` prefix or a digit.
   Pinned by a test.
3. The overlap test didn't defer the watcher's stop. It does now.

Both new pins fail with the old code. After the fixes, the rebuilt backend still
detected the fixture on both phones and cleared after Home.

**Round 2, same reviewer, 2026-12-06, on commit 340345c: APPROVE.** All three
fixes are correct, each pinned by a test that fails if it is reverted. It checked
every window block in all four dumps: `isOnScreen=` always comes after
`mDisplayId=`, `package=` and the first `fl=`. No regression. It had no shell in
that run, so it read the files rather than running the tests. After that the
author ran the whole Go suite with `-race` and the web suite; both pass. One note,
no change asked: an empty `fl=` line would hide a later real one. No Android
format prints that, and it fails toward "not protected".

**Consensus:** reached 2026-12-06. Merge is the founder's (no self-merge).
