# Apteva Simulator

iOS and Android simulators on demand. Boot a device, build a repo's
source into a `.apk`/`.app`, install + launch on a headless
emulator/Simulator, stream the screen back to the browser, and relay
touch + key input.

Called by the **Code** app on `repos_dev_start` when it detects an
iOS/Android repo; also usable standalone (Simulator panel) for any flow
that produces a mobile artifact.

The standalone panel can run source archives directly: pick Android or
iOS, choose one or more devices, and upload a `.zip`, `.tar.gz`, or `.tgz`.
The sidecar boots each device if needed, builds, installs and launches.
Several devices run one after another with a screenshot of each. Devices the
run started are shut down before the next one, and the last stays on.

## Choosing a device

`sims_devices` and the **Boot device** panel list the models a host can run
with their installed system versions. Every device has a `family`: `iphone`,
`ipad`, `watch`, `tv`, `vision` or `android`. `platform` stays `ios` for all
Apple devices.

`sims_run` and `sims_build` accept either `sim_id` for a known device, or
`device_type` with an optional `image` (system version). Without them, they
reuse a running device of the default type or boot the install default. A
running Watch, TV or Vision device is never used for an iPhone app.

The family selects the system version, Xcode destination and build output.
When `ios_scheme` is empty, Watch, TV and Vision builds prefer a scheme named
after the device. Watch, TV and Vision controls depend on IDB support.

## Host requirements

Per-platform, probed at runtime by `sims_capabilities`. Boot/build
availability is reported separately from live streaming/input. iOS can
boot and stream with Xcode alone, while idb improves live view and
enables clicks.

| Platform | Host | Tools on PATH |
|---|---|---|
| Android | Linux (KVM recommended) or macOS | `adb`, `emulator`, `avdmanager`, `aapt`, `gradle` (or a repo `./gradlew`), a JDK 17 |
| iOS | **macOS only** | `xcrun`, `xcodebuild`, `simctl`; optional `idb` (`pipx install fb-idb`) + `idb_companion` (`brew install idb-companion`) for faster raw-frame live view and input |

The Linux production host can run the Android backend; iOS requires macOS.
Simulator runs locally by default and can optionally use a host managed by the
**Instances** app. Provider-provisioned macOS compute, such as a Scaleway Apple
silicon Mac mini, can be an iOS runner while the Simulator panel and public API
remain on the primary Apteva installation.

System images / runtimes are **not** auto-installed (they're large and
slow). Install them once:

```sh
# Android
sdkmanager --install "system-images;android-34;google_apis;x86_64"
# iOS — open Xcode → Settings → Platforms, or:
xcodebuild -downloadPlatform iOS
```

## Optional remote runners

Install Instances alongside Simulator. Keep `ios_host_id` and
`android_host_id` at `0` for local execution. Select a ready provider-managed
machine in either setting to run that platform remotely. A per-operation
`host_id` overrides the selection, including an explicit `0` for local use.

### External Mac or Linux host

1. Register the machine in Instances v0.18.0 or newer. Use direct SSH or
   `reverse_tunnel` for a Mac behind a router. Leave public SSH off.
2. Use a dedicated non-root SSH account. Confirm that Instances reports
   `status=ready`, `connected=true` and the expected OS. For iOS, check
   `xcodebuild -version` and `xcrun simctl list runtimes` as this account.
   Android requires the SDK, emulator and a compatible system image.
3. In the project's Simulator settings, enter the approved external IDs as a
   comma-separated string. For example, to run iOS on external Mac #8 and
   Android locally, use these values.

   ```yaml
   ios_host_id: "8"
   android_host_id: "0"
   allowed_external_host_ids: "8"
   remote_worker_binary_path: ""
   remote_worker_module_ref: ""
   ```

4. Run `sims_capabilities` to provision the selected runner, then `sims_run`
   with a trusted project. Use `sims_screenshot` and the returned stream URL
   to verify the app. Shut down the simulator with `sims_shutdown`.

An empty or malformed allowlist denies all external hosts. This check also
applies to explicit overrides and previously saved devices. The Instances
local row cannot serve as a remote runner. To revoke access, shut down active
simulators and disconnect streams before removing the ID. Removing an ID
blocks subsequent requests but does not stop existing processes.

**Only approve hosts for trusted projects.** Xcode and Gradle run project
build scripts with the SSH user's filesystem and network access. Keep
credentials and personal files out of this account. The worker does not need
sudo. Initial machine enrollment and installing SDKs may require an administrator.

### Worker installation

Simulator detects the OS and architecture over Instances, downloads the
matching GitHub release binary using `net.egress`, verifies its pinned SHA-256,
and uploads it compressed through Instances. The host needs `gzip` and
`sha256sum` or `shasum`. Simulator checks the digest again before replacing
the executable under `~/.apteva/simulator-workers/<install-id>/bin/`.
A cached binary with a matching digest works offline. A missing release or
a failed check stops provisioning.

The worker listens on loopback. Simulator checks its bearer-authenticated
health endpoint for the expected version and protocol over an Instances SSH
tunnel. The Simulator and Instances sidecars must share access to the tunnel's
loopback endpoint. Builds, artifacts, and devices stay on the runner.
The Simulator app proxies the live WebSocket. iOS supports native JPEG
streaming without IDB. Interactive input needs IDB and its companion.

For offline setup, set `remote_worker_binary_path` to an absolute path to a
matching executable. For development, a custom Go revision in
`remote_worker_module_ref` requests a remote Go build. Legacy `simulator/v*`
defaults select the current verified release. A preinstalled path takes precedence.

### Publishing workers

With Go 1.26.8, run these commands from `mcp/simulator` after updating
`simulatorVersion` and the manifest version and source ref.

```sh
./build-workers.sh dist
cp dist/workers.sha256 workers.sha256
GOWORK=off go test -race ./...
GOWORK=off go vet ./...
```

Commit the checksum file with the source. The Simulator workflow rebuilds
all four targets and compares their digests on pull requests and release tags.
A matching `simulator/vX.Y.Z` tag publishes the binaries and checksums to
GitHub Releases. Verify the assets before advertising the update in the registry.

## MCP tools

| Tool | Purpose |
|---|---|
| `sims_capabilities` | Per-platform availability + missing-dep hints |
| `sims_devices` | Device models and system versions each host can run |
| `sims_list` | Sims known to the project |
| `sims_boot` | Boot an emulator/Simulator locally or on optional `host_id` (auto-creates a device) |
| `sims_shutdown` | Shut a sim down (idempotent) |
| `sims_build` | Build source → APK/.app locally or on optional `host_id` (no launch) |
| `sims_install` | Install a local artifact path or remote opaque artifact ID onto a booted sim |
| `sims_launch` | Launch an installed bundle |
| `sims_run` | **Composite**: boot + build + install + launch + stream URL |
| `sims_input` | tap / swipe / key / text (normalized 0..1 coords) |
| `sims_logs` | logcat (android) / unified log (ios) |
| `sims_screenshot` | One-off PNG |
| `sims_stream_url` | Mint a short-lived live-stream WebSocket URL |

## How Code drives it

```
CodePanel "Run" → repos_dev_start (code)
  detectDevIOS / detectDevAndroid match → RemoteRunner="simulator"
  dev_remote.go tars the repo source, strips build caches
  → CallAppResult("simulator", "sims_run", {framework, source_tgz_b64, …})
      capability check → boot-if-needed → build → install → launch
      → mint stream token → return {sim_id, stream_url, …}
  code persists dev_runs row (runner=simulator, sim_id, stream_url)
CodePanel renders <DeviceFrame streamUrl=…> (live video + input)
repos_dev_stop → CallAppResult("simulator","sims_shutdown",…)
```

## Streaming

The live screen is streamed over a WebSocket:

- **Android**: `adb exec-out screenrecord --output-format=h264 -`
- **iOS**: `idb video-stream --format rbga` raw BGRA frames converted to JPEG; falls back to native `xcrun simctl io <udid> screenshot --type=jpeg`

`stream.go` reassembles Android H.264 access units (`annexb.go`) and
ships one per WebSocket binary message. iOS sends complete JPEG frames.
The browser (`ui/components/DeviceFrame.tsx`) draws to canvas and
forwards pointer + keyboard as JSON control messages. Input also has
discrete tool form (`sims_input`) for headless agent flows.

Once the worker sends stream metadata, the panel uses the open WebSocket
for taps, swipes, key presses and text. This reuses the authenticated
Instances tunnel without repeating host and tunnel checks on each event.
While connecting or reconnecting, or when the browser cannot queue a send,
the panel uses the existing project-scoped HTTP input endpoint. A queued
event is never replayed. The worker reports WebSocket input failures to
the panel without echoing typed text or command output.

`screenrecord` has a 180s hard cap per invocation. The sidecar reaps and
restarts it behind the same WebSocket, so Code and Simulator panels keep a
continuous session without reconnecting.

### Idle shutdown

Simulator v0.1.30 shuts down idle iOS simulators and Android emulators
without erasing the devices or their installed apps. Boot the same device
to use it again. Save any in-memory work before leaving it unattended.

| Install setting | Default | Behavior |
|---|---|---|
| `auto_shutdown_enabled` | `true` | Turn off for unattended workloads that need a continuously booted device. |
| `idle_timeout_minutes` | `10` | Whole minutes from 1 through 1440. Invalid values use 10 minutes. |
| `cleanup_idb_on_shutdown` | `true` | Stop the IDB CLI companion for this iOS device on manual and automatic shutdown. |

Boot or reuse, input, screenshots, device logs, builds, installs and launches
reset the timer. In-flight operations hold the device awake until completion.
A passive live view, automatic reconnects and device status polling do not
count as activity. The Simulator panel closes the live socket while the tab
is hidden and reconnects when visible if the device is still running.

Each host checks for idle devices every five seconds. The Instances worker
uses its last synced settings even while disconnected. Changes sync on the
next worker connection. On restart, recovered devices get a fresh timeout.
The app updates the run status and revokes stream tokens when it observes
remote shutdown. The worker refuses streams and commands for stopped devices.

IDB cleanup checks the runner account, simulator UDID, executable and
per-device socket before signaling a companion. Other simulators and
standalone IDB servers are left running. Simulator also asks IDB to forget
the device connection so the next boot can create a fresh socket. Cold IDB
startup can take a few seconds after reboot.

### Persistent iOS input

On the runner, Simulator starts `idb shell --no-prompt --udid <device>`
after the first frame or on the first input. The shell keeps one gRPC client
connected to the IDB companion. The worker checks the device ID and reads
the screen dimensions before sending input. No additional port or runner
installation is required.

Viewers, HTTP requests and `sims_input` share the session for that device.
Commands run one at a time. The worker closes the session on shutdown or
after 30 seconds with no viewer or input request. If the shell fails during
a command, the worker reports the error and reconnects on the next input.
It never resends an event whose outcome is uncertain.

If the shell probe fails before input, Simulator uses individual `idb ui`
commands and can retry the probe after 30 seconds. Text containing line
breaks always uses a single literal argument outside the shell protocol.

### iOS live view settings

With IDB and its companion installed on the runner, Simulator targets 30 FPS
at half the native width and height. On an iPhone 15 Pro this produces
589 × 1278 JPEG frames. One-off screenshots stay at 1179 × 2556.

| Install setting | Default | Accepted values |
|---|---:|---|
| `ios_stream_fps` | 30 | 1–60 frames per second |
| `ios_stream_scale_percent` | 50 | 25, 50, 75 or 100 percent per dimension |
| `ios_stream_jpeg_quality` | 80 | 40–95 |

Save settings and reconnect the viewer to apply them. Local and Instances
runners use the same settings. Invalid values revert individually to their
defaults. For a slower connection, try 12 FPS, 25% scale and quality 65.

The worker drops stale frames before encoding when it falls behind. Delivered
FPS depends on the device, encoder and connection. If IDB stalls or fails,
Simulator streams native screenshots while it retries twice. Without IDB,
or if both retries fail, screenshots continue at up to 5 FPS. Input requires
a working IDB companion.

## Build and stream safety

Source archives are streamed into bounded extraction: 512 MiB compressed,
2 GiB expanded, 512 MiB per file, and 100,000 entries. Builds time out after
20 minutes, terminate their whole process group, and do not inherit Apteva or
common secret environment variables. Operators can explicitly pass named
project secrets with `build_env_allowlist`; `APTEVA_*` credentials are never
forwarded. The sidecar/container remains the filesystem and network isolation
boundary for project-controlled Gradle and Xcode build logic.

Only one live stream encoder is allowed per simulator. Browser WebSockets are
same-origin, input messages and log reads are bounded, and stored artifacts may
only be installed from this app's content-addressed artifact directory.

## Disk layout (per-install data dir)

```
simulator.db                    app DB
artifacts/<sha>.apk             built APKs
artifacts/<sha>.app/            built .app bundles
sim-logs/<sim_run_id>.log       per-run build/install log
boot-logs/<sim_id>.log          per-sim emulator boot log
```

Remote equivalents live under the configured worker data directory on each
runner. The control-plane database stores opaque artifact and device IDs, not
remote filesystem paths.

Inactive run history, unreferenced artifacts, and logs are retained for 30
days and cleaned at mount and periodically after builds.

## Build & test

```sh
GOWORK=off go build ./...
GOWORK=off go test ./...        # store + annex-b framer + manifest + capability probe
```

Panels (TSX → bundled .mjs):

```sh
bun test ui/components/deviceInput.test.ts
cd ../.. && bun run scripts/build-panels.ts --app simulator
```

## Testing against a real device

Tool-level smoke test (Android, with the SDK installed):

```sh
APTEVA_GATEWAY_URL=http://localhost:5280 APTEVA_APP_TOKEN=dev-token \
APTEVA_INSTALL_ID=0 APTEVA_PROJECT_ID=<proj> go run .
# then drive sims_capabilities / sims_boot / sims_run via the gateway
```

End-to-end: install Code + Simulator in a project, create/import an
Android repo (a `settings.gradle` + an `app/` module applying
`com.android.application`), click **Run** in the Code panel.

> Note: the streaming + device-control paths require a real
> emulator/Simulator on the host and a WebCodecs-capable browser; they
> can't be exercised by `go test` alone.
