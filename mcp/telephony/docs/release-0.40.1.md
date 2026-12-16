# Telephony 0.40.1

## Opening words on incoming calls

The headless browser softphone can hold up to three seconds of microphone audio during manual and automatic pickup. This option is **off by default**. Enable `pickupSpeechBuffer: true` in `createSoftphone` on staging to try it. The browser starts retaining samples only after pickup and once microphone access and the audio processor are ready. It adds no audible cue.

The client waits for the answered call and a ready media path. Direct SIP pickup now reports media readiness once the RTP sender is running. WebSocket also checks its capture clock. Retained speech goes through the normal live processing and recording path at normal speed. The client skips quiet gaps to catch up. Continuous speech or loud background noise can keep audio delayed until a pause. At capacity, the buffer preserves the beginning and discards excess input.

Mute, failed pickup, hold, hangup and connection loss clear pending speech. A fallback during initial transport selection can carry the pending microphone into WebSocket. Outgoing calls, rejoins and recovery do not start a buffer.

## Rollout

Use the matching 0.40.1 client and server. Compare `onPickupSpeech(callId, stats)` with caller audio and the recording on staging before enabling the option more widely. Automatic pickup timing now includes the wait for a ringing WebRTC connection. No CRM changes, database migration or recording conversion are required for this release.

The Chromium integration test `TestPickupSpeechBrowser` exercises both pickup modes and both transports with 200, 1500 and 3000 ms of added setup delay, plus initial transport fallback. It compares a natural speech fixture at a local carrier peer and on the adviser channel of a stereo recording. This is a local simulation and does not measure a production carrier.
