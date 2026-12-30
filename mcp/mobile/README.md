# Mobile

Standalone mobile automation for Apteva: physical Android and iOS phones,
exclusive sessions, website navigation, native app installation/control,
screenshots, UI inspection, and repeatable smoke tests with saved evidence.

This app is self-contained. It does not require or modify Deploy, Code,
Computer, Devices, Instances, or Simulator. Other apps can call its MCP surface
through the normal app-to-app bridge when integrations are added separately.

## What works

| Backend | Discovery | Screen/input | Structured interaction | Installation |
|---|---|---|---|---|
| Android ADB | Automatic, USB or already-paired Wi-Fi | Screenshot, tap, swipe, text, keys, Chrome URL opening | Native UI source only | APK |
| Android Appium / UiAutomator2 | ADB discovery or configured inventory | Screenshot, touch actions, focused-field text, keys | Native elements, browser sessions, contexts | APK, Appium on the same runner |
| iOS native (Xcode on the Mac running Mobile) | Automatic: USB or Wi-Fi paired iPhones/iPads via devicectl, and booted iOS Simulators | Screenshot, tap, swipe, long press, Unicode text, home/enter, Safari and deep links | Native UI source, tap by accessibility id or label | Device-signed IPA; `.app` bundles on Simulators |
| iOS Appium / XCUITest | Configured inventory | Screenshot, touch actions, focused-field text, home, Safari URL opening | Native elements, Safari sessions, contexts | Device-signed IPA, Appium on the same Mac |

ADB types printable ASCII. Accents, `%` and other scripts are added to the end of
the focused regular text field and checked; password fields refuse them.
Structured mode starts Chrome/Safari. Screen mode starts a native automation
session and can launch apps or open browser URLs. Use `mobile_action(context)`
to list/switch Appium contexts for hybrid/native flows. Available operations
depend on the installed Appium driver and device configuration. iOS does not
provide an Android-style system Back key; Back in a browser session navigates
browser history.

The dashboard includes device inventory, manual control, screenshot polling,
source inspection, app installation/launch/stop, store and TestFlight installs,
screen recording with markers, a recordings library with playback and export,
test authoring, run history, and per-step screenshots. Live view is
**screenshot polling**; recordings are real video files.

| Recording | Android | iOS |
|---|---|---|
| `standard` | `adb screenrecord`, joined across its 170 s limit. Requires ffmpeg and ffprobe. No audio. | Appium `start/stop_recording_screen` (ffmpeg on the Appium host). No audio. |
| `high` | scrcpy 2.1+ on the runner: full resolution, audio on Android 11+. | USB capture on the Mac running Mobile, the path QuickTime uses: full resolution, up to 60 fps, with audio. |
| Simulator | — | `simctl io recordVideo`: full resolution H.264, no audio (both qualities). |

Emulator/simulator booting, building/signing apps, cloud device providers,
network traces, and deployment gates are not part of this release.
Already-running Android emulators and booted iOS Simulators are discovered,
but Mobile does not own their boot/shutdown lifecycle.

## Build and test

```sh
cd mcp/mobile
GOWORK=off go build -o /tmp/apteva-mobile .
GOWORK=off go test -race ./...
```

`GOWORK=off` makes this independently installable module use its published SDK
pin without changing the workspace's go.work. The SDK pin is v0.115.0, selected
from fetched tags by ancestry (it descends from v0.108.0 and local HEAD's
v0.82.0). No local SDK replace directive is distributed.

On macOS with Xcode and ffprobe, the suite compiles the shipped Swift capture
helper and tests discontinuous device timestamps and long static tails without
a phone or Camera permission (`TestIOSCaptureMonotonicTimeline`).

Build just this panel from the apps root:

```sh
bun run scripts/build-panels.ts --app mobile
```

The shared script also verifies other apps' existing bundles. Mobile's
generated bundle is `ui/MobilePanel.mjs` with React externalized for the
dashboard import map.

## Local Android setup

1. Install Android Platform Tools and put `adb` on the runner's PATH.
2. Enable Developer options and USB debugging on a dedicated test phone.
3. Plug it in, unlock it, and accept its debugging authorization prompt.
4. Confirm it appears as `device` in `adb devices -l`.
5. Install Mobile in an Apteva project and open its panel.

USB is a convenient starting point. Paired wireless ADB works too; Mobile uses
the existing ADB connection and does not pair devices or expose ADB to the
network. See the [Android ADB documentation](https://developer.android.com/tools/adb).

## iOS native setup (no Appium)

With `ios_driver=native` (the default) on a Mac with Xcode 15+, Mobile lists
connected iPhones/iPads (`xcrun devicectl`) and booted Simulators (`simctl`) on
its own. Touch input, typing, the UI tree and screenshots go through a small
XCUITest bundle shipped in `runner/`: on the first session for a device Mobile
builds it with `xcodebuild`, installs it and keeps it running, reaching it over
usbmuxd (devices) or loopback (Simulators). Later sessions reuse the warm
runner. The dashboard shows preparation progress and retries the connection automatically.
MCP callers receiving `setup_in_progress` should retry after a few seconds;
smoke tests wait automatically within their overall deadline.

One-time steps Apple requires for a physical device:

1. Sign in to your Apple Account under Xcode > Settings > Accounts, including
   any Apple two-factor authentication. A free account works. No manual
   certificate or provisioning-profile creation is needed. Mobile discovers
   teams from Xcode before any certificate exists, uses a single team
   automatically, and lets you select between multiple teams in Mobile > Setup.
   The selection is remembered. `ios_team_id` remains an optional advanced override.
2. Connect the device, unlock it and tap Trust.
3. Enable Developer Mode (Settings > Privacy & Security > Developer Mode) and
   restart the device.
4. Free accounts only: after the first install, trust the developer app under
   Settings > General > VPN & Device Management.

The native runner requires iOS 17 or newer. Xcode creates certificates, app IDs
and provisioning profiles automatically, registers the phone, and builds and
installs the runner. Cached device builds are re-provisioned when their embedded
profile is missing or expires within an hour (free-team profiles last 7 days).

Mobile > Setup checks signing status automatically and can open Xcode for
sign-in. The `mobile_setup` tool provides the same status, `select_team` and
`open_xcode` actions. For a remote runner, these actions apply to its Mac.

Simulators need none of this. Errors from these steps come back as
`setup_required` with the step to take. The runner listens on device port
22087 and Mobile connects through the Mac's USB mux. Every runner request,
including screenshots, requires a random per-process bearer token passed by
Mobile automatically. Simulator listeners bind loopback only. Mobile must run outside
any sandbox that blocks `xcodebuild` from reaching `testmanagerd`.

The opt-in end-to-end test drives a booted Simulator through the real runner:

```sh
MOBILE_IOS_E2E=1 GOWORK=off go test -run TestNativeIOSEndToEnd -v .
```

## iOS through Appium (optional)

Set `ios_driver=appium` to use Appium instead. Use a Mac with Xcode for the supported iOS runner configuration. Prepare
Appium and its XCUITest driver, trust the phone, enable Developer Mode/UI
automation, and configure a valid signing/provisioning profile for
WebDriverAgent. Safari structured automation also needs Web Inspector and
Remote Automation enabled. These device approvals and Apple provisioning
steps remain operator setup.

Set `appium_url` (usually `http://127.0.0.1:4723`) and `devices_json`:

```json
[
  {
    "id": "iphone-test",
    "name": "Test iPhone",
    "platform": "ios",
    "udid": "YOUR-DEVICE-UDID",
    "physical": true,
    "browser": "Safari"
  }
]
```

For Android element/browser automation, install Appium's UiAutomator2 driver,
set `android_driver=appium`, and configure `appium_url`. Android devices on the
local ADB host are discovered automatically. For devices on a separate Appium
host, add inventory records with `platform=android`, `driver=appium`, and their
UDIDs. Configured inventory reports `configured`, not a verified online state;
opening a session performs the connection check.

Keep Appium private. Mobile does not expose arbitrary WebDriver scripts,
arbitrary shell commands, or driver capabilities supplied by tool callers.
The supported installation path puts Appium and Mobile on the same runner.
A separately hosted Appium server can handle interactive sessions, but file
installation is rejected because the artifact filesystem is not shared.

References: [XCUITest requirements](https://appium.github.io/appium-xcuitest-driver/latest/getting-started/system-requirements/),
[device setup](https://appium.github.io/appium-xcuitest-driver/latest/getting-started/device-setup/).

## Recording and export

Start a capture on an open session, mark moments, and stop it:

```json
{"action":"start","session_id":"ses_...","quality":"high","audio":true,"max_seconds":600}
{"action":"mark","recording_id":"rec_...","name":"gameplay"}
{"action":"stop","recording_id":"rec_..."}
```

`quality=auto` (default) picks high when its tool is available. Asking for
`audio:true` on a method without audio fails instead of silently recording
without sound. One capture runs per session, up to `max_seconds` (default 600,
maximum 1800). Closing, expiring or recovering a session finishes its capture
first, so the driver session is never torn down under a recorder. A runner
restart marks unfinished captures as failed.

Stopping returns the finished recording with duration, resolution, frame rate,
codecs, size and markers (read with ffprobe; without it the file is kept but
unverified). `file_url` streams it with range support for playback and
`&download=1` downloads it. Files stay on the runner for
7 days once Storage has them and 30 days otherwise (7 when less than 1 GB is
free). Test-step screenshots stay 30 days. When Storage
is installed and bound, Mobile also copies each finished recording to
`/.mobile/recordings/` and each export to `/.mobile/exports/` (1 MiB parts,
SHA-256 verified, retried with backoff, `mobile_record(action=upload)` to retry
now) and emits `mobile.recording.uploaded`.

Export a clip with a preset:

```json
{"recording_id":"rec_...","preset":"app_store_preview","variant":"iphone","from_mark":"gameplay","to":31.5}
```

| Preset | Output |
|---|---|
| `raw` | Trim only, streams copied (cuts land on keyframes) |
| `app_store_preview` | 15–30 s, H.264 High ≤ level 4.0, ≤30 fps, 10–12 Mbps, stereo 256 kbps AAC (silent track added if the capture has none), ≤500 MB. Variants: `iphone` 886×1920, `iphone_home_large` 1080×1920, `iphone_home_medium` 750×1334, `ipad` 1200×1600, `ipad_9_7` 900×1200, `mac` / `apple_tv` 1920×1080 landscape only |
| `play_promo` | 1080p H.264 for a YouTube upload linked from Google Play |
| `social_vertical`, `social_square` | 1080×1920 and 1080×1080 |

Sizes are portrait and swap for landscape; orientation follows the recording
unless set. `fit` is `pad` (default, black bars), `crop` or `stretch`. Trim
with `from`/`to` seconds or `from_mark`/`to_mark`; a selection outside the
preset's duration limits is rejected before encoding. Exports run in the
background (two at a time per runner). When done, the export lists `checks`
(duration, resolution, codec, frame rate, audio, size) and `valid`. App Store
sizes follow Apple's [app preview specifications](https://developer.apple.com/help/app-store-connect/reference/app-information/app-preview-specifications).

Projects add presets in `export_presets_json`, and callers can pass a one-off
`custom` preset with the same fields. Presets are validated data; ffmpeg
arguments are never taken from callers.

For a repeatable take, record a test run. Each step adds a marker named after
its label, `record_mark` adds a named one, and `wait` holds the shot:

```json
{"device_id":"ios-test","record":{"quality":"high","audio":true},"steps":[
  {"action":"launch","params":{"app_id":"com.example.game"}},
  {"action":"wait","params":{"ms":3000}},
  {"action":"record_mark","params":{"name":"gameplay"}},
  {"action":"tap","label":"Start","params":{"x":0.5,"y":0.8}},
  {"action":"wait","params":{"ms":25000}}
]}
```

`mobile_test_get` then reports `recording_id`.

Recorded tests require a verified, successfully finalized recording as well as
passing steps. Capture failure, missing requested audio, an early recorder exit,
or a finalization error fails the run while retaining its step evidence and any
usable media. An existing assertion/cancellation failure keeps its classification.

### Keep a test phone awake

Open a session, then use **Power → Keep awake** in the session controls.
The shared `mobile_power` API returns `keep_awake` and `scope`, allowing clients
to present the phone's actual behavior without choosing a platform themselves:

- Android ADB: `scope=while_charging` uses Stay awake while charging for AC,
  USB, wireless and dock power. On battery its normal screen timeout applies.
  Turning it off does not change that normal timeout. The existing
  `keep_awake_while_charging` and `charging_sources` fields remain available.
- Native iOS: `scope=always` uses Settings → Display & Brightness → Auto-Lock →
  Never, including on battery. Turning it off restores the timeout saved by the
  runner when enabling; if the phone was already on Never without a saved
  timeout, it uses 30 seconds. The saved timeout survives runner/session restarts
  in the runner app's preferences; removing the runner app removes that history.

Both preferences persist after closing Mobile or the session. Manual locking
still works. Mobile reads the actual preference and verifies requested changes;
opening a session never automatically changes the power preference.

Agents can use the same option through an owned active session:

```json
{"tool":"mobile_power","args":{"session_id":"ses_...","action":"status"}}
{"tool":"mobile_power","args":{"session_id":"ses_...","action":"set","enabled":true}}
```

This option is advertised as the `keep_awake` capability for ADB and native
XCTest sessions. iOS requires an unlocked phone with Low Power Mode off and
device policy permitting Never. It uses native UI automation, without Appium,
private preference writes or synthetic activity in the app under test. Settings
accessibility identifiers are preferred, with English labels as a fallback;
unsupported languages/layouts return an actionable error without guessing an
option. No setting change is claimed until its value has been read back.

Reading or changing iOS power settings briefly visits Settings, then restores
the runner's previously known foreground app (or Home). Stop recording first;
Mobile rejects these operations during an active recording. The panel reads
once per connection and on **Refresh power**, rather than polling Settings in
the background. Use refresh after changing the preference directly on the phone.

### Android capture timing

Install ffmpeg and ffprobe on the runner for both recording qualities. Android
captures are finalized against the monotonic take duration: encoder drain is
trimmed, static tails hold the last image, and audio timing is preserved with
silence only for gaps in an existing captured audio stream. Missing requested
device audio fails capture. High quality waits for scrcpy's actual recording
readiness and runs without a desktop window or input controller. Finalization
re-encodes H.264 at 30 fps and may take a few seconds after stopping.

An opt-in real-device regression test is available:

```sh
RUN_ANDROID_E2E=1 ANDROID_TEST_UDID=<adb-serial> GOWORK=off go test -run TestAndroidRecordingE2E -v
```

### iOS USB capture

On first use Mobile compiles a small Swift helper (`capture/ioscapture.swift`)
with `xcrun swiftc` into its data directory. USB video uses a monotonic host
clock and continuous audio sample timing; static frames are held through stop
so idle sections retain their duration. Device-clock jumps cannot shorten or
rewind a recording. The phone must be connected by
cable, unlocked and trusted. macOS asks for Camera permission for the app that
runs Mobile (Terminal, the Apteva app or the runner's service); grant it under
System Settings > Privacy & Security > Camera. If the capture device ID
differs from the UDID, set `capture_id` on the device in `devices_json`.

## Remote runner

The same binary can serve the device execution API without an Apteva server
on that machine. It owns device locks, session records, test execution and
evidence. The Apteva app proxies the API and images and emits completion events.

```sh
export APTEVA_MOBILE_RUNNER_TOKEN="$(openssl rand -hex 32)"
/tmp/apteva-mobile --runner \
  --listen 127.0.0.1:9086 \
  --data-dir "$HOME/.apteva/mobile-runner" \
  --appium-url http://127.0.0.1:4723 \
  --devices-file /path/to/phones.json
```

Omit the last two flags for ADB-only Android. Optional flags:
`--android-driver adb|appium`, `--artifact-dir`, `--lock-dir`.

Recording and export run on the runner, so install ffmpeg (and scrcpy, or
Xcode for iOS USB capture) there. The app streams videos from the runner for
playback and Storage uploads.

The runner only binds loopback. Use an SSH tunnel or an HTTPS reverse proxy,
then configure the project's Mobile app with `runner_url` and the same
`runner_token`. Remote URLs require HTTPS; HTTP is accepted only on loopback.
Tokens must be at least 32 characters, stay out of URLs/logs, and are not
forwarded on redirects. The runner key is a trusted administrative credential:
it authorizes project-scoped calls from Mobile installations, not end users.

All Mobile processes accessing the same host's phones must use the same
`lock_dir` (default `~/.apteva/mobile-locks`). One Mobile runner must own a
given Appium host/device pool. Locks cannot coordinate independent runners on
different machines targeting the same external Appium server, or unrelated
ADB/Appium clients outside Mobile. Do not run other controllers concurrently.

## Tools and API

| Tool | Operations |
|---|---|
| `mobile_setup` | Native iPhone signing status, team selection and opening Xcode for Apple sign-in |
| `mobile_devices` | Inventory, platform/physical filters, setup diagnostics |
| `mobile_session` | open, list, get, renew, close, recover |
| `mobile_observe` | Screenshot image content; optional UI source |
| `mobile_action` | navigate, tap, swipe, text, key, tap_element, context |
| `mobile_device` | capabilities, system_apps, prepare, release, baseline_capture, baseline_get, clean, verify_clean, wake, reboot |
| `mobile_app` | upload_init, upload_part, upload_complete, upload_abort, install (artifact, store, beta), launch, stop, status, uninstall (confirm required) |
| `mobile_stream` | Screenshot polling metadata |
| `mobile_record` | start, stop, mark, get, list, delete, presets, upload |
| `mobile_record_export` | Export a ready recording with a preset |
| `mobile_test_run` | Submit a deterministic test, return run_id |
| `mobile_test_get` | Retrieve a report or list recent runs |
| `mobile_test_cancel` | Request cancellation |

Reserve by exact device ID or a selector:

```json
{"action":"open","platform":"android","physical":true,"mode":"screen","ttl_seconds":900}
```

Then call `mobile_action` with the returned `session_id`:

```json
{"session_id":"ses_...","action":"navigate","url":"https://example.com"}
```

Coordinates are normalized 0..1 relative to the displayed device screen.
`tap_element` accepts `using` (`accessibility id`, `id`, `xpath`, `css selector`)
and `value`. These depend on the active native/web context. For Appium
`context`, omit `context` to list contexts, or provide the desired context name.

Dashboard routes, authenticated by the platform:

- `POST /api/apps/mobile/api/call` with `{ "tool": "...", "args": {} }`
- `GET /api/apps/mobile/api/screen/{session_id}` for a PNG
- `GET /api/apps/mobile/api/artifacts/{artifact_id}` for saved test evidence
- `GET /api/apps/mobile/api/recordings/{recording_id}/file` for a video (Range supported, `?download=1` to download)

An optional `project_id` query must match this installation's project. Session
IDs can be handed between authorized callers within that project. They do not
grant access across projects. This version uses project authority, not
per-agent session ownership, so panel operators can take over an agent's session.

## Installing an application

Put the file into the runner's `artifact_dir`, which defaults to
`<data-dir>/uploads`. Pass its relative filename to `mobile_app`:

```json
{"session_id":"ses_...","action":"install","artifact":"my-app.apk"}
```

Only regular files inside that directory are accepted; path traversal and
symlink escapes are rejected. Limit: 512 MiB. Android takes an APK, not an AAB;
use [bundletool](https://developer.android.com/tools/bundletool) externally to
prepare device APKs. iOS takes a device-compatible signed IPA, not a simulator
`.app`. Mobile does not build, sign, re-sign or fetch arbitrary artifact URLs.
### Session-private uploads

The same `mobile_app` calls work through the local app and an authenticated
remote runner. Use 0.17.0 or later at both ends. Use the same exclusive session
throughout. There are no shared filenames or download URLs for these uploads.

1. Call `upload_init` with `session_id`, `filename`, `size_bytes` and the file's
   hex `sha256`. Keep the returned `artifact_id`. Android accepts APKs and
   physical iOS devices accept signed IPAs. The device validates signing.
2. Call `upload_part` with `session_id`, `artifact_id`, byte `offset` starting at
   zero and `content_base64`. Encode each part separately. Use at most 512 KiB
   of source bytes per call. Choose smaller parts for slower links so each
   request can arrive within the runner's 10-second read deadline. Retry the
   same bytes at the same offset after a timeout. Use the returned offset for
   the next part.
3. Call `upload_complete` with both IDs. Mobile checks file size, digest and
   archive layout before accepting an install. For `action=install`, pass
   `session_id` and `artifact_id` in place of the shared `artifact` path.
4. Call `upload_abort` with both IDs to discard an incomplete or completed
   upload. The runner deletes the session directory on close, stop, expiry or
   interrupted-session recovery. Cleanup failure keeps the lease reserved.

Each session may reserve up to 16 files and 512 MiB total, including partial
uploads. Do not put files intended for one session in the shared operator
artifact directory.

### From the App Store, Play Store or TestFlight

```json
{"session_id":"ses_...","action":"install","source":"beta","app_name":"My Game"}
{"session_id":"ses_...","action":"install","source":"store","app_id":"com.example.game"}
{"session_id":"ses_...","action":"status","app_id":"com.example.game"}
```

Mobile opens the store page (Play: `app_id`; App Store: numeric `store_id`;
TestFlight: `app_name` as listed, or `store_id`), taps Install or Update and
returns `result: installing` or `already_installed`. It does not wait for the
download: poll `status`, or use a `wait_for_app` test step. Play testing
tracks install from the normal Play listing once the signed-in account has
joined the test, so `beta` and `store` behave the same on Android.

The phone must already be signed in to the store account, with any TestFlight
invitation accepted or acceptable in the app. App Store purchases that need
Face ID or a password are not automated. Store layouts change: pass `flow`
(steps of `launch`, `open_url`, `tap`, `expect` or `wait`, matching visible
text) to override the built-in steps without waiting for a release.

## Smoke tests

```json
{
  "device_id": "android:YOUR-SERIAL",
  "name": "Website smoke",
  "build_ref": "build-or-commit-reference",
  "mode": "screen",
  "steps": [
    {"action":"navigate","params":{"url":"https://example.com"}},
    {"action":"wait_for_text","params":{"text":"Example Domain","timeout_ms":10000}},
    {"action":"screenshot","label":"Landing page"}
  ]
}
```

Tests reserve their own device session, so close an interactive session first.
Tests fail promptly with `device_busy` when another session holds the phone;
there is no unbounded device queue. Limits: 8 concurrent/pending runs per runner, 50 steps,
10 minutes per test, 30 seconds per text wait or `wait` step, 5 minutes per
`wait_for_app`, 12 MiB per PNG, 4 MiB per UI source. `record` films the run;
see Recording and export.

`assert_text` and `wait_for_text` perform literal matches against UI/HTML source;
they are not OCR or proof that a matched node is visible. Browser accessibility
exposure varies. Use Appium browser mode/element actions for structured web
flows, and inspect screenshots to assess visual layout. Test plans execute
deterministically; exploratory AI reasoning belongs to the calling agent.

Reports distinguish `assertion_failed`, `device_busy`, `device_unavailable`, infrastructure
errors, cancellation, timeout and restart interruption. Each executed step
captures a screenshot where possible. A screenshot-capture failure fails the
run rather than reporting a complete pass without evidence. Reports retain
`build_ref`; Mobile does not act on it or promote releases. Text inputs and
test plans are not saved in reports, but screenshots can contain sensitive data.
Evidence and history remain on disk until the operator removes them; configure
appropriate disk capacity and cleanup for your test volume.

The app tracks submitted runs and emits `mobile.test.completed` after observing
a terminal report (including when the runner is remote). Callers can poll
`mobile_test_get` independently. The event integration does not require changes
to any other app.

## Leases and failure recovery

Leases default to 15 minutes, accept 30..3600 seconds, and can be renewed.
Commands on one device are serialized, including screenshots and manual input.
Expired sessions cannot send commands. Closing a session preserves app data;
there is no implicit device wipe, app data reset, network switch, or account reset.

Host file locks prevent a second Mobile process from controlling the same
device. SQLite preserves lease/run history across restarts. On restart,
unfinished runs become `interrupted`; old device sessions are closed before
reuse. If Appium cleanup fails, the device remains reserved and cleanup retries.

An Appium session-creation timeout has an unknown outcome. Mobile quarantines
the lease instead of guessing whether the phone is free. Stop any orphaned
session on the Appium host, then explicitly call:

```json
{"action":"recover","session_id":"ses_...","confirm":true}
```

Use dedicated phones/accounts. Ordinary screen interaction does not promise
undetectable automation. The device's actual network carries browser/app traffic;
it must be able to reach any preview URL being tested. `localhost` on a phone
refers to the phone itself.


## Shared phones: lock state, clean and stream owners

Use `mobile_device(action=system_apps)` with a session ID to discover built-in
Android packages and check the current cleanup allowlist. Standard builds
bundle the signed management helper. Enrollment requires explicit confirmation.
Version 0.19.0 adds [private maintenance drills and stream metrics](MAINTENANCE.md).
Mobile restores USB debugging and restricts safe boot on prepared
Android devices. Upgrade the runner with the app, repeat preparation on each
unlocked, credential-free and account-free managed device and capture a fresh
baseline. See [Device lifecycle](LIFECYCLE.md) for configuration and device qualification.

The following describes unmanaged devices.

- Health and the baseline report the lock (`none`, `swipe`, `secure`).
  `mobile_device action=wake` wakes the phone and dismisses a lock screen
  without a PIN; it refuses (`device_locked`) on a PIN and never enters one.
- `baseline_capture` records apps, accounts, settings, Wi-Fi networks,
  accessibility services, notification listeners, device admins, Bluetooth
  pairings, VPN state, users, app permissions and lock state.
  `clean(confirm=true)` undoes what it can and returns `not_undone` for the
  rest (a PIN, pairings, extra users); `clean` is true only when nothing is
  left. Use `clean_system_apps` for local devices. For remote devices, the
  runner's `-clean-system-apps` flag controls which system apps may be cleared.
  On a shared phone, what other projects' baselines recorded is kept.
- Upgrade Mobile and its runner together. After a successful `reboot` the same
  session is active and ready for `verify_clean`. See [reboot errors](LIFECYCLE.md#reboot).
- `mobile_stream owner=<subject_type>:<subject_id>` (or `operator:<id>`) binds
  a live-video link to one viewer; others are refused with close code 4003.

## Android guarded input

Mobile v0.6.0 supports guarded Android field readback and verified replacement.
Android inputs check the foreground package, exact markers and unique targets.
Field value guards bind account identity; password fields are never read.
ADB replacements verify the focused field and resulting text and accept printable
ASCII only (excluding percent); unsupported bytes fail before clearing a field.
Since v0.11.0 (`replace_text_resizable`), the check before typing still needs the
exact field box, but the check afterwards lets the field wrap its new text: a
field with a resource ID is matched by ID, class and text, and an anonymous one
must keep its left and right edges (within 2 px), stay no taller than its window
and overlap its old vertical range. The result includes the field's new `bounds`.
No input is automatically retried by the Instagram Android operations.

Passwords go through `secure_text`, preferably as `secret_ref`: a name from the
encrypted `mobile_secrets` setting, bound to a package and optionally a field
and phone, that Mobile resolves itself so the agent never sees the value. See
[ANDROID_SECURE_INPUT.md](ANDROID_SECURE_INPUT.md).
