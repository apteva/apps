# Telephony 0.34.0

## Call queues

- New project resource: **call queues** (Calls panel → Routing → Call
  queues, `telephony_queues_save`, `POST /routing/queues/save`). A queue holds
  an entry message, music (a Storage file, an HTTPS URL, the project's hold
  music, or silence), a periodic message that can announce the caller's
  position, a maximum wait (10–1800 s, default 300) and a maximum number of
  waiting callers (default 50). Several flows, numbers and IVR branches can
  share one queue.
- New flow step **queue**. It points at a queue and picks the adviser with
  the project's routing function (`selection: decision`, the same contract as
  a decision step plus a `queue` block) or a ring group. Branches: `timeout`
  (required; also taken on a `fallback` or `exhausted` answer), `full` (queue
  full or disabled) and `callback` (the caller pressed `callback_digit`).
  `priority` 0–9 serves one number or IVR branch ahead of another in a shared
  queue.
- Dispatch: one round per queue at a time, oldest caller first (highest
  priority, then longest wait). An unanswered offer or a `wait_retry` keeps
  the caller's place. A ring-group queue rings for one caller at a time.
- Wakes: a waiting round starts at once when an adviser hangs up
  (`adviser_free`) or opens the call-notification stream (`adviser_online`), or
  when a CRM calls `telephony_queue_wake` / `POST /routing/queues/wake`. Bound
  services may call the wake tool.
- Waiting audio on every supported transport: direct SIP (Telephony plays the
  audio itself and reads the keypad from RTP events and SIP INFO), Telnyx Call
  Control (`speak_text` / `play_audio` with sequenced `client_state`) and
  Twilio (TwiML with `<Gather>` and `<Redirect>`, `update_call` for periodic
  messages and leaving). Publishing a flow with a queue step on Bandwidth,
  Plivo, Sinch or SIP forwarding routes is refused.
- Events through the call outbox: `telephony.queue.entered`, `.offered`,
  `.connected` and `.left` (with `status` `timed_out`, `full`, `callback`,
  `abandoned` or `left`). Queue rounds do not publish
  `telephony.routing.decision.*`.
- Live view and statistics: waiting callers show as `queued` in the live
  calls widget. The Call queues view lists callers in service order and
  24-hour statistics (answer rate, service level at 30 s, average and maximum
  waits) and has a Wake button. API: `telephony_queues_status` /
  `GET /routing/queues/live`, `telephony_queues_stats` /
  `GET /routing/queues/stats` (up to 93 days).
- The simulator mocks queue outcomes with `context.queues`.
- Full reference: `docs/call-queues.md`.

## Browser microphone delay

- After a network stall, a burst or a lost packet, browser (WebRTC) calls
  now return to their earlier mouth-to-carrier delay. Before, a delivery
  stall shorter than the 180 ms recovery left 40–100 ms of added delay for
  the rest of the call, and every lost packet left the carrier 20 ms without
  audio and then 20 ms of added delay.
- A packet after a gap now plays when the missing audio was due, so the gap
  is concealed in its own slot.
- When frames keep waiting in the capture release queue, one is dropped with
  a crossfade: after about 200 ms in a pause, about 500 ms in speech. Drops
  show in audio diagnostics as `webrtc_capture_release_backlog` and count in
  `server_webrtc_ingress_discarded_ms`.
- `receive_timing.target_ms` now reports the live adaptive receive reserve.
  Before, it showed the value at the last timing event.

## Upgrade notes

- The upgrade adds the `call_queues` and `call_queue_entries` tables and
  a `queue_id` column on routing decisions. Existing flows are unchanged until a
  queue step is added.
- Callers already waiting keep the queue settings they joined with.
