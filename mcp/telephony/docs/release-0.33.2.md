# Telephony 0.33.2

## Less silence when an adviser picks up

- Saving a call's new status used to send its lifecycle events to the
  platform gateway over HTTP before the adviser's browser heard about the
  change and before the caller's audio started. Where the gateway is on
  another host, every pick-up waited for that round trip: about 1 s
  (median 939 ms from `answered_at` to media ready) on a split deployment.
- The browser is now told first and the events go out in the background,
  one publisher per call, so they keep their order. Delivery is unchanged:
  undelivered events stay in the outbox and the lifecycle worker retries
  them; consumers already dedupe by `event_id`.

## An automatic answer waits for the ring-time connection

- An automatic answer that fires while the ring-time WebRTC connection
  ("standby") for its call is still opening now waits for it, up to
  `ringStandbyWaitMs` (3000 ms default), and answers on it. Before, it
  dropped the connection and opened a new one after the answer, which threw
  away the head start. If the connection fails or the wait runs out, the
  answer connects anew as before. A manual pick-up still claims at once.
- The wait shows in the browser diagnostics as an `audio_transport` event
  with outcome `standby_awaited` or `standby_not_ready` and its
  `duration_ms`.
- Softphone SDK hosts that watch calls themselves must pass every call list
  to `observeCalls()` and create the softphone with `pollIntervalMs: 0`; a
  ring-time connection only opens from `observeCalls()`. See
  `frontend/README.md`, "Connecting while a call rings".

## Platform callers see every call's recordings

- `telephony_recordings_list`, `telephony_recording_get`,
  `telephony_recording_retry_import` and `telephony_recording_delete`
  required the call's agent to be the caller's agent. A project API key has
  no agent, so it only saw adviser calls, and AI calls looked unrecorded.
  The recording tools now follow the route and call tools: an agent reaches
  its own calls' recordings, a platform caller the whole project.
