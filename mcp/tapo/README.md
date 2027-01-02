# Tapo Cameras 0.6.0

Control Tapo cameras over the local network from Apteva. The Cameras panel groups visible previews by room. Star a camera to pin it in this browser, open a tile for live controls, or choose Motion history to filter events by camera, local day and type.

## Upgrading from 0.3.9

* Keep the existing credential key. Before upgrading, back up the database and key separately. Restore the original key if encrypted cameras are unreadable. Changing the setting does not rotate existing keys.
* New registrations require a base64-encoded 32-byte key in the app's Credential encryption secret setting or in APTEVA_SECRET. The environment value takes precedence. For a fresh install, generate a unique key with a password manager or locally with `openssl rand -base64 32`. Store it privately and restart the app. Avoid sending this key in chat.
* On startup with a valid key, the app verifies existing encrypted rows and migrates legacy plaintext passwords to AES-GCM in one transaction. Without a valid key, legacy plaintext rows remain readable and new registrations are disabled. Earlier backups can still contain plaintext.
* Update callers of `stream_get_url` to consume an authenticated, relative MJPEG URL in Apteva. The tool accepts id, quality (hd or sd), protocol (mjpeg) and ttl_seconds (1 to 86400, default 3600). Links expire during playback and are revoked on pause, removal or app restart. The app no longer hands out camera passwords in RTSP links. Previously issued direct RTSP URLs remain usable outside Apteva until the device credentials change.
* The third database migration adds capture_status to motion_events. Updating the app does not change settings on the camera.

## Setup

1. Enable Third-Party Compatibility in Tapo and configure dedicated local credentials. The app uses the supplied credentials for camera commands, RTSP and ONVIF. Check support on your firmware. Keep the camera and host on a trusted LAN.
2. Install FFmpeg on the sidecar host with the executable available on PATH. The optional FFmpeg app provides slower single-frame fallback when the executable is absent. Only bind a trusted instance because fallback capture sends it the credential-bearing RTSP input.
3. Bind Storage for private motion pictures. Disable Auto-snapshot on motion for an events-only installation. The local retention setting prunes event records only. Manage saved files separately in Storage.
4. Choose Add camera and enter a name, room, IPv4 address and local credentials. Registration probes the camera. The health worker checks reachability every 30 seconds. Test connection also refreshes capabilities and can stop a moving camera.

## Viewer and automation

SD previews refresh every five seconds when visible. The viewer reads up to six JPEG frames per second from a shared decoder per camera and quality. Actual frame rate depends on the network and host. The last frame time and request duration appear on the video. A stalled picture is marked stale. Unused decoders close after 12 seconds.

Snapshot downloads a JPEG. Record saves a silent WebM or MP4 clip locally in browsers with canvas capture and MediaRecorder support. A clip ends after five minutes, when playback stops or when you leave the viewer. Keep the viewer visible while recording.

Pause stops Apteva previews, streams and ONVIF monitoring. Camera privacy and motion detection are independent device commands. Check warnings after using them. Resume restarts monitoring on the next worker pass.

The app emits tapo.motion for each accepted event and tapo.person for a person detection. Both share event_id. Subscribe to one or deduplicate by event_id. Capture and private upload run separately with up to four concurrent jobs. A tapo.capture event reports the outcome of each started job. Check motion_events_recent or the timeline for saved, pending, busy, interrupted or failed attempts.

## Verification

Run `TAPO_LIVE=0 go test -race ./...` and `go vet ./...` here. The decoder test uses a synthetic FFmpeg video source when available. Run `bun run scripts/build-panels.ts --app tapo` from the repository root to regenerate the panel and chat card.
