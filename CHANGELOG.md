# Changelog

What an operator can now do or will now see, per version. Batter ships as one
Docker image, so a version covers both the web UI and the backend. Each released
version is also published in the portal release notes
(`content/manuals/batter-release-notes.md` in the `docs` repo), per the VesperX
baseline §2.7.

## Unreleased

### Added: the screen says when an app hides it from capture

Some apps (banking, password managers, Signal with screen security) mark their
screens as protected. Android shows such a screen as black in any capture, and
Batter can't change that. Batter now spots it: the viewer says which app hides
the screen and that touch and keys still reach the phone, and the dashboard,
Multi View and the multiplexer show a "Protected" chip. It appears within about
8 seconds of the app opening and clears as fast. DRM video (streaming apps)
is blacked out a different way and isn't detected.

### Changed: a new look, in the VesperX brand

Every screen is restyled: dark and square, with one green accent for what is
live. Status is shown as an icon and a word everywhere. The app now works on a
phone: below 820px wide, the menu is behind a button.

### Changed: keys go to a phone only when its screen has focus

Click or tab to the phone's screen to type into it. A `KEYS → PHONE` marker
shows when they do, and Shift+Esc hands the keyboard back to the page. The
viewer no longer takes the keyboard when it opens. Typing in a text field, or pressing Tab or Enter on a
button, now stays in the page, instead of also going to the phone. Ctrl/Cmd+C
and V copy from and paste to the phone only from its screen. The multiplexer
works the same way.

### Added

- **Confirmations before actions that are hard to undo:** stopping a session
  (it ends for everyone watching), removing a phone, revoking access, changing
  a role, disabling or deleting a user, deleting a VPN profile, applying a
  phone-network port, and sending a nav button or text to more than one phone
  from the multiplexer.
- **Feedback for every action:** Wake, Screen off and Screenshot confirm with a
  message. Failures say what went wrong, using only the server's known
  messages. System errors are no longer shown in the browser. That covers the
  VPN apply error, phone-network port errors and warnings, why a port can't be
  used, and why a phone has no audio. Each now gets a plain sentence, and the
  detail stays in the server log.
- **Dashboard:**
  - status tiles that count and filter;
  - search and sort;
  - a banner for phones that need attention;
  - empty states that say why the list is empty.

  When the server can't be reached, the last list stays on screen with a
  "Connection lost" notice.
- **Device viewer:**
  - one toolbar, with the rest under More;
  - a bottom bar on phones;
  - the phone's name in the header;
  - Retry and Start session when a stream fails or never starts;
  - "Watch only" when your access doesn't include control. Before this
    version it showed as "Reconnecting" forever.
- **Multiplexer:**
  - a bar saying how many phones your typing goes to, with Stop;
  - the other screens are labelled "Mirroring".

### Why the version moves

The UI changes how keyboard input reaches phones, and adds confirmation steps
to existing actions. Operators will notice both.
