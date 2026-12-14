# Progress: protected screens

**Plan:** `plans/2026-12-06-protected-screen.md` · **Branch:** `feature/protected-screen`

## Built

- `internal/device/protected.go`: `parseProtected` and the watcher
  (`StartProtectedWatcher`, 3 s, sequential rounds, at most 4 adb calls at once,
  each round replaces the map). Started and stopped in `cmd/batter/main.go`.
- `DeviceInfo.protected_app`, set in `ListDevices` only for a phone with a session,
  and copied in the handlers' `mergeDevices`.
- Web: `protectedScreen()` helper; `ProtectedOverlay` in the viewer (no pointer
  events, hidden while starting or failed); `ProtectedChip` on the dashboard card,
  Multi View cell and multiplexer tile.
- CHANGELOG (Unreleased) and a TEST-MAP section.

One deviation from the plan's wording: the parser reads only the **first** `fl=`
line of a window block. The navigation and status bars repeat `fl=` lines in
nested per-rotation params, which aren't the window's own flags. This is pinned
by a test.

## Tests

- Go: 9 tests in `protected_test.go`, run with `-race`; the whole suite passes.
- Web: `protected-screen.test.ts`; 135 web tests pass; `tsc` is clean.
- Mutation: 16 Go mutations and 2 web mutations, each caught. The first run
  missed a `pfl=` mutation, because `fl=` came first in every case. Pins were
  added with `pfl=`/`sfl=` before `fl=`, and with no `fl=` line at all.

## Verification (§2.4), 2026-12-06

Rig: runcho, this branch's backend on 127.0.0.1:8080, its web on 127.0.0.1:3001,
Pixel 8a (Android 17) and Galaxy A06 (Android 16) on USB. A fixture app
(`dk.vesperx.securefixture`, one activity setting `FLAG_SECURE`, built with the SDK
tools) was installed on both phones for the check.

- **Real dumps:** the Pixel prints `fl=… SECURE …`; the A06 prints `fl=81812100`
  (bit 0x2000). Both captures are now test data.
- **API:** `/devices` and `/devices/:serial` report the fixture on both phones,
  and nothing on the A06 after Home.
- **Browser:** headless Chrome for Testing, because the Chrome extension was
  unreachable. Screenshots are in this folder:
  - `viewer-a06.png` and `viewer-pixel.png`: overlay over the black picture;
  - `viewer-a06-home.png`: no overlay after Home;
  - `dashboard.png`, `multiview.png` and `multiplexer.png`: the chips;
  - `viewer-pixel-reopened.png`: the overlay back after reopening the app.
- **Taps go through:** a click on the overlay raised the fixture's tap counter from
  0 to 1, read through uiautomator.
- **Timing on an open viewer:** the overlay cleared 4.2 s after Home and came back
  4.6 s after reopening. The plan estimated about 8 s.
- No page errors in any run.

## Review fixes

GLM's code review (APPROVE, three nits) is recorded in the plan. The fixes were
rebuilt and rechecked on both phones over the API. The fixture app was then
uninstalled from both phones (`pm list packages` is empty on each).
After the fixes: `go vet ./...` and `go test -race ./...` pass across every
package, and all 135 web tests pass. GLM's second review approved the fix
commit.

## Not done here

- The overlay's suppression while starting or failed is in the code but wasn't
  seen.
- `next lint` has no ESLint config in this repo, so there is no lint step.
