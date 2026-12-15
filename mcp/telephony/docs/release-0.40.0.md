# Telephony 0.40.0

## Adviser audio and recordings

The browser softphone and headless client now level speech before the microphone limiter. Automatic correction is capped at +18 dB and works with zero manual gain. Browser automatic gain takes precedence if explicitly enabled. Set `speechLeveling: false` in the audio options to opt out. Echo cancellation, mute and the peak limiter remain in place.

New stereo WAV recordings converted to MP3 get separate channel corrections during encoding. The default `playback_url` serves the stored stereo MP3 when `levels_balanced` is true. Explicit caller, adviser and mono mix requests still work. Provider MP3s and mono recordings keep their existing behavior.

Migration 083 adds recording level metadata and a retry queue. The installation setting **Balance older stereo MP3s overnight** is off by default. When enabled, each project processes at most one older Telephony stereo MP3 every five minutes between 01:00 and 05:00 UTC. It skips busy periods and pauses conversion if a call starts. The job saves a second private file, leaves the original accessible through `playback_urls.original`, and resumes from the remaining rows after a restart. Allow additional Storage space. Deleting the recording schedules cleanup of the copy too.

## Pickup and automatic answering

The softphone registers its audio processor while opening the microphone. The built-in automatic answer watcher also prepares WebRTC during ringing. The browser still has to attach its microphone before Telephony connects the caller. A failed startup releases the claim for routing.

When a host disables polling, pass complete call snapshots to `phone.observeCalls(calls)`, including empty lists. Keep a single watcher. The single-call method cannot detect new offers or withdrawals.

The client defers becoming unavailable during its own pickup. The server ignores a matching release or cancellation while validating that answer. Genuine expiration returns HTTP 409 with `auto_answer_reservation_expired`. A changed policy or required warning has a separate code. Refused claims emit `telephony.routing.offer.answer_refused` with the reason and automatic flag.

## Rollout checks

Refresh the headless client and verify its version after upgrading Telephony. Compare direct and queued pickups using the answer timing logs and the browser setup events. Check speech loudness, noise and echo on representative headsets. The live targets are −26 to −20 LUFS, median pickup below 700 ms and p90 below one second. Local tests do not establish production percentiles.
