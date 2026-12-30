# Changelog

## 0.19.0 — 2026-12-30

- Added optional private runner maintenance sessions. Prepared Android test devices support a cleanup fixture, independent verification and bounded Wi-Fi, simulated disconnect and supervised restart drills.
- Added Wi-Fi loss and restoration events, managed radio recovery and per-stream statistics including the first frame drawn by the Mobile panel.
- Upgrade the app and runner together and repeat preparation and baseline capture between rentals. Migration 007 retains pending test seeds until verification. See MAINTENANCE.md for operator setup and limitations.

## 0.18.0 — 2026-12-28

- Signed Android helper 1.2 requests USB debugging recovery on changes and boot, restricts safe boot and supports credential reset during Direct Boot.
- Confirmed managed cleanup waits for user unlock before account removal and app or file inspection. Verification rejects inaccessible storage or disabled USB debugging.
- Upgrade the app and runner together. Prepare existing managed devices again between rentals and recapture their baselines. See LIFECYCLE.md for migration and hardware qualification. No public API or database changes.

## 0.17.2 — 2026-12-28

- Reboot now survives the expected ADB disconnect and waits for the same session to resume. This also applies to the reboot phase of managed cleanup.
- Stop and close interrupt reboot. A secure lock returns `device_locked`, a reconnect timeout returns `device_unavailable`, and an interrupted session returns `session_stopped`.
- Upgrade the app and runner together. Remote runners use `-clean-system-apps`. The call format and database schema are unchanged.

## 0.17.1 — 2026-12-28

- Managed cleanup reads settings again after app and file cleanup, restores defaults and verifies the result.
- Standard builds include the signed Android helper. Enrollment still requires explicit confirmation. Account removal and PIN reset require device qualification.
- Added read-only system_apps discovery for built-in packages, detected roles and cleanup policy. Upgrade remote runners with the app.

## 0.17.0 — 2026-12-28

- Added private APK and IPA uploads through mobile_app for local and remote runners. Parts support retries. The runner verifies size and SHA-256, binds installs to the uploading session and removes files when it ends.
- Upgrade the app and remote runner together. Managed Android qualification remains pending.

## 0.16.0 — 2026-12-28

- Added lifecycle capabilities, session-preserving reboot and an opt-in Android device-owner build. Hardware qualification is pending.
- Redacted account identities and report failed app-data clears even when the baseline otherwise matches.
- Added managed settings restoration, required app clears and post-clean checks. See LIFECYCLE.md.

## 0.15.0 — 2026-12-23

Recordings
- A copy to Storage interrupted by a restart is retried, automatically or with
  `mobile_record(action=upload)`; it used to stay at `uploading` for good.
  Failed copies keep being retried, up to 6 hours apart, instead of stopping
  after five attempts. The oldest uncopied recordings go first.
- The runner keeps a recording for 7 days once Storage has it, and for 30 days
  otherwise. With less than 1 GB free, uncopied recordings older than 7 days
  are removed, oldest first.
- Downloads and Storage copies from a runner are no longer cut off after 165
  seconds; they end only when the reader stops for a minute.
- The time allowed to finish an Android recording grows with its length. If it
  still runs out, or the runner stops, the video is kept as captured.
- Closing a session waits for the capture to stop, not for encoding, so the
  phone is free sooner.

Sessions and phones
- Installing a runner file may take 10 minutes instead of 45 seconds.
- Live video retries when its first start fails, and the phone stops encoding
  10 seconds after the last viewer leaves.
- `mobile_device` clean and verify_clean keep what other projects' baselines
  recorded on a shared phone, and files from before the newest baseline.
  clear_data refuses apps known only from another project's baseline.
- `assert_text` and `wait_for_text` find text containing `&`, `<`, `>` or `"`.
- On ADB phones `mobile_action(text)` adds accents, `%` and other scripts to the
  end of a focused regular text field and checks the result. Password fields
  still accept plain characters only; use `secure_text`.
- Taps and gestures ask the phone for its screen size instead of taking a
  screenshot, and the helper file is copied to a phone once.
- Test-step screenshots are deleted after 30 days; reports stay.

Panel
- Reopening the panel returns to the open session.
- An unreachable runner is shown as such, not as "No devices connected", and
  the message disappears when it is back.
- "Live" shows only while the screen is live.
- Taps and keys no longer reload every list or take a second screenshot.

## 0.14.1 — 2026-12-20

- Android replacement and clear checks preserve nonempty text when the hint
  is missing or differs from the text, even if Android reports a visible hint.

## 0.14.0 — 2026-12-20

- Android UI source identifies multiline fields so Computer can check before sending Enter.
- ADB text input preserves pieces containing only spaces, including across chunk boundaries.

## 0.13.2 — 2026-12-20

- Android UI source includes hint text and its display state for non-password fields.
- Replacement and clear checks treat a displayed hint as an empty value. A literal
  value matching a hidden hint remains protected.

## 0.13.1 — 2026-12-09

- Opening a phone that another session holds now fails with `device_busy`
  (HTTP 409) instead of `device_unavailable`. This covers a named phone with
  an active session or reserved lease, a phone locked by another Mobile
  process on the same host, and a selector whose matching phones are all
  busy. Test runs that cannot get their phone report `failure_kind:
  device_busy`.
- `device_unavailable` keeps meaning the phone is missing, not allowed for
  this project, offline or failing, so callers can wait and retry on
  `device_busy` only. On a shared install a phone a project may not use still
  answers like a missing one, even while another project holds it.
- Callers that do not know `device_busy` still see a failed call with the
  same HTTP status, as before.

## 0.13.0 — 2026-12-09

- Mobile can be installed globally, so one install (and one set of phones)
  serves several projects. Each call runs in the calling project: sessions,
  test runs, recordings, artifacts, events and password references stay
  separate per project, as they already were inside the runner.
- New `device_projects_json` setting (global installs only) lists which
  projects may use each phone, or `"*"` for all. It fails closed: when empty,
  no project gets a phone. A project sees only its allowed phones; any other
  phone answers exactly like a missing one. A phone another project is using
  shows as busy, without that project's session.
- On a global install, changing host setup (`mobile_setup` actions other than
  status) needs a project allowed on every phone.
- A global install sends each project's allowed phones to a remote runner.
  Runners must be 0.13.0 or later for a global install; an older runner is
  refused with a clear error instead of ignoring the limit. Project installs
  send nothing new and keep working with older runners.
- Project installs behave exactly as before: same project checks, same
  phones, no new setting to fill in.

## 0.12.3 — 2026-12-04

- Repeated `navigate` actions reuse Mobile's Chrome tab on Android. ADB and
  Appium screen sessions send the same caller ID with each URL. Chrome opens
  a tab when it has no matching one.

## 0.12.2 — 2026-12-02

- Mobile can now be deployed onto a machine managed by Instances (for
  example a Raspberry Pi with phones plugged in) through the server's native
  deployment backend, which refuses manifests that declare storage mounts.
  The unused `artifacts` mount at `/data` is removed from the manifest; it
  also blocked moving an existing install between machines. Mobile keeps its
  files in its app data directory as before, so existing installs are
  unaffected.

## 0.12.1 — 2026-11-28

- Mobile no longer fails to start with `OnMount: $HOME is not defined` when
  its service has no home directory (systemd sets no `$HOME` by default).
  Device locks still go in `lock_dir` when set, else `~/.apteva/mobile-locks`;
  without a home directory they go in a `locks` folder in Mobile's data
  directory. In that case locks are per install rather than shared by every
  Mobile install on the machine, so two installs on one host would not see
  each other's device locks; set `lock_dir` to share them.

## 0.12.0 — 2026-11-28

- Lock state: device health reports `keyguard` (`none`, `swipe` or `secure`
  when a PIN, pattern or password is set) and `locked` (lock screen showing),
  read passively from the phone, never by trying a credential. The baseline
  records it and `verify_clean` flags `lock_changed`, so a PIN set by the last
  user is caught.
- `mobile_device action=wake` turns the screen on and dismisses a lock screen
  without a PIN. On a secure lock that is showing it refuses with
  `device_locked`; it never enters a PIN.
- Wider baseline (coverage 2): saved Wi-Fi networks, accessibility services,
  notification listeners, device admins, Bluetooth pairing count, always-on
  VPN and connected VPNs, number of users, and the runtime permissions granted
  to each third-party app. `verify_clean` also counts files added anywhere on
  shared storage (outside `Android/`). Older baselines are compared only on
  what they recorded; capture again to get the new checks.
- Deeper clean: removes device admins (before uninstalling, since an active
  admin blocks it), accessibility services and notification listeners added
  since the baseline; revokes permissions granted since; forgets added Wi-Fi
  networks; resets always-on VPN; deletes every file added to shared storage
  outside `Android/` (and empty folders it leaves). `clear_data` also accepts
  system apps the operator lists in the new `clean_system_apps` setting.
- The clean report lists `not_undone`: everything still different after the
  clean (a new PIN, Bluetooth pairings, admins that refused removal, extra
  users). `clean` is true only when that list is empty, and false with
  `verify_error` if the phone could not be read afterwards.
- Live-video links can be bound to one viewer: `mobile_stream owner` takes
  `<subject_type>:<subject_id>` (a signed-in app user, verified from the
  platform's signed principal) or `operator:<user_id>`. Anyone else is refused
  with close code 4003; renewals cannot change the owner. Links opened from the
  Mobile panel are bound to the operator who opened them. Remote runners get
  the viewer from the sidecar.
- New capabilities: `lock_state`, `wake`, `deep_clean`, `stream_owner`.

## 0.11.0 — 2026-11-28

- Text replacement no longer fails when the field wraps the new text and
  changes height (long comments, LinkedIn's comment bar above the keyboard).
  The check before typing still requires the exact box the caller saw. The
  check afterwards matches a field with a resource ID by ID, class and text,
  and accepts an anonymous field that keeps its left and right edges (within
  2 px), has a positive height no taller than its window, and overlaps its old
  vertical range, so boxes that grow down, up or both ways pass while focus
  moving to another field still fails.
- A verified replacement returns the field's new `bounds`.
- New device capability `replace_text_resizable`, so Computer can tell this
  Mobile accepts long replacements.

## 0.10.0 — 2026-11-27

- Password references: `mobile_action action=secure_text` takes exactly one
  of `secret_ref` or `password`. A reference names an entry in the new
  encrypted `mobile_secrets` setting (project ID → reference →
  `{value, package, resource_id?, device_id?, expires_at}`, the same shape and
  expiry rule as Actors' `browser_secrets`). Mobile looks the value up itself,
  so it never passes through the agent's context, Core telemetry or
  app-to-app calls.
- A reference's `package`, `resource_id` and `device_id` (inventory ID or
  serial) become guards: a call that names a different package or field, or a
  session on another device, is refused. Missing, expired, unbound or
  other-project references fail with `secret_unavailable`; no error contains
  the value.
- `allow_literal_secure_text` (default on): when off, `password` is refused and
  only `secret_ref` is accepted.

## 0.9.1 — 2026-11-27

- Live video recovers on its own when its connection to the phone breaks
  while the session stays active (a USB drop shorter than the 3 s presence
  check, adb restarting): it restarts with backoff (0.5 s up to 10 s), tells
  viewers `{"type":"reconnecting"}` and sends a fresh key frame. The panel
  shows "Reconnecting…".
- A new adb transport id for a phone that is still listed counts as a drop:
  its session pauses and resumes, `mobile.device.offline`/`online` are sent,
  and streams restart.
- An action cancelled by `mobile_session stop` returns `session_stopped`
  instead of `infrastructure_error`.

## 0.9.0 — 2026-11-27

- Stop: `mobile_session action=stop` (session_id, device_id or all=true, with
  an optional reason) cancels the running action without waiting for the phone
  lock, kills half-done input on the phone and cancels any held touch, ends
  streams and recordings, and records `ended_at`, `end_reason`, `stop_reason`
  and `stopped_by`. Nothing new runs on a stopping session.
- Events on the app bus: `mobile.session.started`, `mobile.session.ended`
  (duration and end reason), `mobile.device.online`/`offline`, and
  `mobile.action.performed` when `action_events=all`. Optional `caller_ref` on
  open is copied onto the session's events. Text is reported as a length,
  secrets as `[secret]`; no screens or elements.
- Health: every 10 s per Android phone (battery, temperature, charging,
  thermal, Wi-Fi, signal, screen, free storage, uptime) with alerts, shown in
  `mobile_devices` with `last_seen_at`. A phone that drops off is detected
  within ~3 s; its session is paused (it keeps the phone), adb reconnect is
  retried with backoff, and the session resumes when the phone returns, or
  ends as `device_lost` after `offline_grace_seconds`.
- Runner: token-protected `GET /v1/health` with versions, phones, sessions
  and streams; the open `/health` stays minimal.
- Live video: `mobile_stream mode=video` returns a WebSocket URL with a
  5-minute renewable token. H.264 from scrcpy-server (default 1280 px, 4 Mbps),
  frames with scrcpy's 12-byte header, a key frame for each new viewer, slow
  viewers skip to the next key frame, touch/key/text input on the same socket
  with one event per gesture. The panel plays it with WebCodecs.
- Input: `long_press`, `drag` (paths), any Android keycode with an operator
  block-list (`blocked_keycodes`, default power/sleep), Unicode `replace` via
  accessibility set-text, and `wait_for` (text or element).
- `mobile_device`: `baseline_capture`, `clean` (confirm=true) and
  `verify_clean` for shared phones. Clean uninstalls apps added since the
  baseline, clears the clipboard, deletes downloads and screenshots newer than
  the baseline (older files stay) and closes apps. No factory reset.

## 0.8.0 — 2026-11-18

- Report Android selection state in UI source: the bundled collector now writes
  `checkable`, `checked`, `selected` and `scrollable` with the same names and
  values as `uiautomator dump`. Previously these were missing on the fast path,
  so callers could not tell checked from unchecked rows.
- Advertise `selection_state` on the ADB driver only (not Appium, not iOS).
- Rebuilt `source.dex.jar` (android-35, build-tools 36.1.0); the secure-input
  helper in the same jar is unchanged in source.

## 0.7.0 — 2026-11-14

- Add guarded Android password entry using accessibility ACTION_SET_TEXT and a
  private stdin pipe. Require an empty focused password field, screen/account
  guards and a positive input receipt; never expose the secret in command
  arguments, helper files, output, errors or screenshots.
- Add source-only Android observation with no screenshot fallback. Wait for the
  accessibility root before checking guards and reject active/finalizing captures.
- Retain iOS/Android recording, embedded panels, keep-awake controls, and verified
  regular-field replacement/clearing. Pin app-sdk v0.115.2 by tag ancestry.

## 0.6.0 — 2026-11-14

- Collect bounded, read-only Android UI source during animations, with a stock
  collector fallback. Embed the collector and its reproducible SDK build script.
- Add opt-in verified text replacement and explicit clearing. Check foreground
  package, focused field identity and current value before input; require exact
  readback afterward. Bind anonymous EditText fields to their class and bounds.
- Reject unsupported bytes before modifying fields. ADB input supports printable
  ASCII excluding percent; structured drivers remain required for other text.
- Preserve the iOS/Android Keep awake controls, recording timing and embedded UI
  assets from 0.5.0 and earlier releases. Pin app-sdk v0.115.2 by tag ancestry.

## 0.5.0 — 2026-11-14

- Share the Keep awake control and `mobile_power` status/set API between Android
  ADB and native iOS. Return `keep_awake` and `scope` so clients show charging-only
  Android behavior and always-on iPhone Auto-Lock behavior accurately.
- Use native iOS Settings automation to read and verify Auto-Lock changes, save
  the previous timeout across sessions, and restore it when disabling (30 seconds
  if no timeout was saved). Surface Low Power Mode, policy and unsupported layout
  errors. No Appium dependency or app-specific idle-timer workaround.
- Read power settings on connection or explicit refresh, without background
  Settings polling. Block iOS power operations during recordings.
- Pin app-sdk v0.115.2, selected by tag ancestry.

## 0.4.1 — 2026-11-14

- Embed the production panel, source map and icon in the app binary and serve
  them through exact asset routes. Packaged installs with an empty runtime UI
  directory can load the Mobile panel, including Android power controls.
- Add an asset-serving regression check using an empty working directory.

## 0.4.0 — 2026-11-14

- Add an Android **Stay awake while charging** option under session controls.
  Read and verify the actual phone preference; changes persist on the device
  after the session closes. AC, USB, wireless and dock charging are supported.
- Add the mobile_power status/set tool and keep_awake capability for Android
  ADB sessions. Require an owned active session, explicit boolean changes,
  and successful readback; surface policy/permission failures.
- Keep the normal unplugged timeout unchanged and leave manual locking available.
  Opening a session does not automatically alter power preferences.

Validation: race-enabled Go suite, vet, macOS/Linux builds, nine UI tests,
panel bundle/import checks, and a physical Samsung SM-A176B preference toggle
off/on with persistence verified after closing and reopening its session.

## 0.3.3 — 2026-11-14

- Fix Android take duration by freezing the monotonic stop boundary before
  encoder shutdown and USB copy, trimming encoder drain and preserving idle
  tails with held frames. Finalize H.264 at 30 fps; require ffmpeg/ffprobe.
- Run scrcpy headlessly without a desktop window or input controller. Read
  its actual muxer-ready message through a private terminal before starting
  the timer, and finalize cleanly on interrupt. Require requested device audio.
- Fail recorded smoke tests when capture is missing, unplayable, interrupted
  early, or cannot finalize. Retain step evidence and the original assertion
  or cancellation failure classification.
- Add timeline trim/pad/audio fixtures, recorder startup/shutdown regressions,
  failure-propagation tests, and opt-in physical Android recording checks.
- Pin app-sdk v0.115.1, selected by tag ancestry.

Validation: race-enabled Go suite (64.0% coverage), vet, Darwin/Linux builds,
and a physical Samsung SM-A176B on Android 16. Eight-second standard and
high-quality video takes measured 8.000 s and 8.033 s; an 18-second take with
device audio measured 18.000 s. Failure regressions cover invalid media,
shutdown errors, missing audio, early exit, and preservation of assertion errors.

## 0.3.2 — 2026-11-07

- Fix shortened iPhone USB recordings caused by overlapping QuickTime edit
  lists and discontinuous device timestamps. Write H.264/AAC on a shared
  monotonic host timeline, preserving continuous audio sample timing.
- Hold the latest video frame on a host-clock cadence and through stop so
  static screens and idle tails retain their real elapsed duration.
- Start the panel timer after capture is ready, excluding compilation and
  encoder warm-up; align markers and recording limits with the same boundary.
- Add compiled Swift regression fixtures for backward device-clock jumps,
  audio/video sync, static tails, exact duration and monotonic packet timestamps.

Validation: Go race suite, vet, Darwin/Linux builds, compiled Swift media
fixtures, and a physical iPhone capture measuring 18.0005 seconds elapsed
versus 18.0017 seconds of media, with monotonic audio/video packet timestamps.

## 0.3.1 — 2026-11-07

- Bootstrap native iPhone signing from Xcode team metadata before a development
  certificate exists. Automatically provision certificates, app IDs, profiles
  and device registration through Xcode; remember an explicit team choice.
- Add mobile_setup and a live setup panel with Apple sign-in guidance and team
  selection. Keep manual steps to Apple account/device approvals.
- Show first-build progress and reconnect automatically; smoke tests also wait
  for native runner preparation. Re-provision expired cached device builds.
- Fix configured native iPhone inventory and report the iOS 17 minimum.
- Authenticate every native runner request; restrict simulator listeners to
  loopback and cancel background preparation when Mobile shuts down.
- Pin app-sdk v0.115.0, selected by tag ancestry.

## 0.3.0 — 2026-11-01

- Native iOS control without Appium (`ios_driver=native`, the default on a
  Mac with Xcode). iPhones and iPads are discovered through `devicectl` with
  pairing, Developer Mode and connection state; booted iOS Simulators through
  `simctl`.
- A bundled XCUITest runner (`runner/`) serves screenshots, the UI tree,
  taps, long presses, swipes, Unicode typing, home/enter, links and
  tap-by-accessibility-id. Mobile builds it on first use (automatic signing
  for devices, with the team from the keychain or `ios_team_id`), keeps it
  warm across sessions and stops it on shutdown. Devices are reached through
  usbmuxd, Simulators over loopback.
- Native iOS app install (devicectl/simctl; `.app` bundles on Simulators),
  launch, stop, uninstall and status; App Store and TestFlight flows run
  through the runner.
- Simulator screen recording through `simctl io recordVideo` (full
  resolution, no audio).
- Signing, trust, Developer Mode and lock-screen failures come back as
  `setup_required` with the step to take; a first-time build returns a
  retryable `setup_in_progress`.

Validation: unit tests for discovery, signing-team detection, the usbmux
protocol (fake usbmuxd), runner protocol and error mapping; an opt-in
end-to-end test that discovered a booted iOS 18.5 Simulator, built and
started the runner, observed, launched Settings, tapped by label, swiped,
opened Safari and recorded a 17.6 s H.264 video. Physical-device signing and
the usbmux path against a real iPhone are not yet exercised.

## 0.2.0 — 2026-11-01

- Screen recording: `mobile_record` start/stop/mark/get/list/delete. Standard
  capture uses adb screenrecord (Android, chunked past 170 s) or Appium (iOS);
  high quality uses scrcpy (Android, audio on 11+) or USB capture on a Mac
  through AVFoundation (iOS, full resolution with audio). Captures finish
  before their session closes and are failed cleanly after a runner restart.
- Recordings are probed with ffprobe, streamed with range support, kept on the
  runner for 7 days and copied to Storage under `/.mobile/` when Storage is bound
  (`mobile.recording.uploaded`).
- `mobile_record_export` with data-driven presets: raw, app_store_preview
  (Apple display classes), play_promo, social_vertical, social_square, project
  presets from `export_presets_json`, or a one-off custom preset. Trims by
  seconds or markers, refuses selections outside the preset's limits, and
  validates the output (checks + valid).
- Recorded test runs (`record`), with a marker per step, plus `wait`,
  `record_mark` and `wait_for_app` steps.
- `mobile_app` installs from the Play Store, App Store and TestFlight through
  editable flows, and reports install status.
- Panel: recording controls with markers, a Recordings tab with playback,
  export and per-check results, store install sources, and recorded test runs.

Validation: Go vet, race-enabled tests including real ffmpeg capture, export
and Storage upload paths, and browser checks of the panel against the real
HTTP handlers with a simulated phone. Not yet exercised on a physical phone.

## 0.1.0 — 2026-10-26

- Initial standalone Mobile app for physical Android and iOS automation.
- Android ADB and Android/iOS Appium adapters, device inventory and setup diagnostics.
- Exclusive device sessions with expiry, renewal, host-wide locks and restart recovery.
- Website navigation, screen gestures, UI source inspection and native MCP screenshots.
- APK/IPA installation from the runner artifact directory, plus app launch, stop and confirmed uninstall.
- Authenticated remote runner using the same binary.
- Bounded asynchronous smoke tests, cancellation, per-step screenshots and durable reports.
- Native Apteva panel following CRM/Deploy layout and Terminal/Clean light/dark themes.

Validation: 32 Go tests with race detection, Go vet, macOS/Linux builds,
runner/sidecar API smoke checks and browser UI checks. Physical-device
acceptance testing remains pending; no phone was connected during this release.
Live view uses screenshot polling rather than video.
