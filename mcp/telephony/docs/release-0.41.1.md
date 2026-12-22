# Telephony 0.41.1

## The adviser's voice no longer disappears mid-call

On WebRTC calls, an adviser could stop being heard by the caller until hang-up, with a live microphone and no packet loss. Short pauses in the browser's audio capture caused it. Each pause of about 0.1 s leaves the adviser's audio that much further behind its own media time, and nothing brought it back. After about three pauses the audio counted as older than 250 ms, so Telephony discarded it, but it was not late enough to trigger the existing timing recovery. The call stayed in that range until it ended.

Telephony now starts that recovery when the delay holds steady at 180 ms or more. The caller misses a moment, up to about 0.2 s, instead of the rest of the call. Short network spikes and delivery bursts that clear on their own do not trigger it. The recovery still runs at most once every two seconds, and requires a steady run of valid audio. Coaching audio over WebRTC uses the same code and gets the same fix.

Call audio diagnostics (`GET /audio-health?call_id=`) report it as a `resynchronized` timing event with the reason `standing_delay`.

## Compatibility

This changes the server only. The browser client is rebuilt for its version number, without other changes. There is no database migration, setting or CRM change.

## Verification

Simulated one-minute calls with 0.1 s capture pauses, through the receive path and a model of the carrier queue:

| Pauses | Unheard in 0.41.0 | Unheard in 0.41.1 |
| --- | --- | --- |
| Two | 0 s | 0 s |
| Three, five seconds apart | 34.8 s | 0.1 s |

Steady delays from 180 to 420 ms were checked with up to 30 ms of jitter. A test over a real local WebRTC connection repeats the three pauses with natural speech. No real browser capture pause or carrier call has been tried. On staging, make a call from a busy computer and check the diagnostics and the adviser channel of the recording.

The fix removes the lasting silence, not the pauses. An adviser with many `standing_delay` events should close heavy programs or try another headset or computer.
