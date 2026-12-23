# Call queues

See [Routing policies](routing-policies.md) to check each queue round or choose an outside number with local rules or a Function.

A call queue keeps callers on the line when no adviser is free. They hear
music and messages. As soon as an adviser can take a call, the caller who has
waited longest is connected. The adviser is chosen by the project's routing
function or by a ring group.

A queue has two parts:

- **The queue**, a project resource. It holds what callers hear and the
  waiting limits. Several flows, numbers and IVR branches can share one queue.
- **The queue step** in a flow. It points at a queue and says how advisers are
  chosen and where callers go when they stop waiting.

## The queue

Save queues in the Calls panel (Routing → Call queues), with
`telephony_queues_save`, or with `POST /routing/queues/save`.

```json
{
  "id": "support",
  "name": "Support",
  "enabled": true,
  "settings": {
    "entry_message": { "text": "Thank you for calling. An adviser will be with you shortly." },
    "music": { "storage_file_id": 812 },
    "periodic_message": { "every_seconds": 45, "text": "Thank you for waiting.", "announce_position": true, "position_text": "You are number {position} in line." },
    "max_wait_seconds": 300,
    "max_callers": 50,
    "voice": "Polly.Celine",
    "language": "fr-FR"
  }
}
```

| Setting | Meaning | Default |
|---|---|---|
| `entry_message` | Played once when the caller joins: `text`, or a recording (`storage_file_id`). | none |
| `music` | A Storage file (`storage_file_id`) or an HTTPS `url`. Leave it empty to use the project's hold music. `off: true` plays silence. | project hold music |
| `periodic_message` | Interrupts the music every `every_seconds` (15–600). It plays `text` or a recording, then the caller's position when `announce_position` is on. `position_text` must contain `{position}`. | off; 45 s when set |
| `max_wait_seconds` | How long a caller waits before the step's `timeout` branch (10–1800). | 300 |
| `max_callers` | Callers waiting at once (1–500). Callers beyond the limit take the `full` branch. | 50 |
| `voice`, `language` | Voice and language for spoken text. The voice is the carrier's voice name (Twilio `<Say voice>`, Telnyx `speak` voice) or the direct-SIP speech voice. | carrier default; Telnyx `fr-FR` |

Changes apply to callers who join afterwards. Callers already waiting keep the
settings they joined with.

A **disabled** queue admits no new callers; they take the `full` branch.
Callers already waiting stay until they are served or time out.

## The queue step

```json
{
  "id": "q", "type": "queue",
  "config": {
    "queue_id": "support",
    "selection": "decision",
    "decision": { "function_id": 42, "destination_ids": ["alice", "bob"], "timeout_ms": 2000, "ring_timeout_seconds": 20 },
    "callback_digit": "9",
    "priority": 0
  },
  "branches": { "timeout": "voicemail", "full": "busy-message", "callback": "take-callback" }
}
```

| Field | Meaning |
|---|---|
| `queue_id` | The queue. Required. |
| `selection` | `decision` (the routing function chooses) or `ring_group`. Defaults to `ring_group` when only `ring_group_id` is set. |
| `decision` | The routing-function policy, as on a [decision step](routing-decisions.md#dynamic-browser-lines), with `function_id`, `destination_ids` and/or `destination_prefixes`, `timeout_ms` (100–5000, default 2000), `ring_timeout_seconds` (5–60, default 20), `retry_delay_seconds`, `function_stage`, `variables`. `allow_repeat` defaults to true: an adviser who was busy a minute ago can be offered again. |
| `ring_group_id` | The ring group, for `selection: ring_group`. |
| `retry_seconds` | For a ring group: how long to wait before trying again when every member is busy (1–30, default 5). |
| `callback_digit` | A keypad key that leaves the queue through the `callback` branch. |
| `forward` | Optional. Rings an outside number once after a set wait, while the caller stays queued: `{"destination_id": "duty-mobile", "after_seconds": 120, "ring_seconds": 20}`. See [Ringing an outside number](#ringing-an-outside-number). |
| `priority` | 0–9. Higher-priority callers in the same queue are served first. Use it to put one number or IVR branch ahead of another. |

| Branch | Taken when |
|---|---|
| `timeout` | Required. The caller waited `max_wait_seconds`, or the routing function answered `fallback` or `exhausted`. |
| `full` | The queue is full or disabled. Without it, the `timeout` branch is used. |
| `callback` | The caller pressed `callback_digit`. The flow continues there, for example to an announcement and a hangup, while the CRM reads the `callback` event. |

Announcements before the queue step play once, before the entry message.

The simulator mocks a queue with `context.queues`, for example
`{"q": "timeout"}`. The values are `wait`, `timeout`, `full` and `callback`.

## Who is connected, and when

Each waiting caller's routing runs in **rounds** on the queue step. In the
call history they appear as `q`, `q#2`, `q#3`, and so on.

- **One round per queue at a time.** The oldest caller goes first: highest
  `priority`, then the longest wait. Another caller's round starts only when the
  current round has finished.
- A ring-group queue also waits while one of its callers is ringing, so the
  group rings for one caller at a time.
- If the offer is not answered, or the function answers `wait_retry`, the
  caller keeps their place and tries again after the retry delay.
- A round that fails (the function errors or times out) also retries. The
  caller only leaves on the deadline or a `fallback`/`exhausted` answer.

### With a routing function (`selection: decision`)

The function receives the usual decision request, plus a `queue` block:

```json
"queue": {
  "queue_id": "support", "entry_id": "qe_<call>_q",
  "position": 1, "waiting_callers": 3, "waiting_seconds": 42,
  "entered_at": "…", "deadline_at": "…", "priority": 0, "offers": 1,
  "wake_reason": "adviser_free", "freed_destination_id": "alice"
}
```

- `deadline_at` on the request is the function's own deadline: `timeout_ms`
  from now, but never past the caller's queue deadline.
- `total_deadline_at` is the caller's queue deadline.
- `wake_reason` and `freed_destination_id` are present when a wake started this
  round (see below).

It answers as on a decision step:

| Answer | Effect |
|---|---|
| `offer` + `destination_id` | Ring that adviser. The caller hears the queue audio while it rings. |
| `wait_retry` + `retry_after_seconds` (1–30) | Nobody suitable is free. Try again later, or sooner on a wake. |
| `fallback` / `exhausted` | Leave through the `timeout` branch now. |

### With a ring group (`selection: ring_group`)

There is no function. A round offers the call to the group when at least one
enabled member has free capacity, and otherwise waits `retry_seconds`.

## Ringing an outside number

A queue can send callers to a telephone outside the project in two ways. Both
can be used on the same step.

- **When the wait runs out:** point the `timeout` branch at a `destination`
  step for the outside number.
- **After a set wait, while still queued:** add `forward` to the queue step.

| `forward` field | Meaning |
|---|---|
| `destination_id` | An enabled outside number (a `pstn` or `sip` destination). |
| `after_seconds` | Ring it once the caller has waited this long (5–1800). |
| `ring_seconds` | How long it rings (5–120, default 20). |

With `forward`, the outside number rings once per caller. The caller keeps
their place and the queue's waiting audio. If nobody there takes the call, the
wait carries on and advisers are offered the caller as before. The ring starts
on the queue's next round after `after_seconds`, so it can be a few seconds
later. A number that is busy with its `concurrent_call_limit` is tried again
on a later round, and a call the carrier refused does not use the caller's
forward (up to three rounds try). While one caller rings at the
outside number, the queue's advisers keep being offered to the other callers.

It works with both selection modes. The outside number's own options (press 1
to accept, the number shown, calls at once) and the project's forwarding rules
apply: see [outside-number-forwarding.md](outside-number-forwarding.md).

## Waking the queues

A round waiting for its retry starts at once when the queues are woken:

- **Automatically**, when an adviser hangs up a call (`adviser_free`, with
  their destination) or opens the call-notification stream (`adviser_online`).
- **From a CRM or operator**, with `telephony_queue_wake` or
  `POST /routing/queues/wake`. All fields are optional:

```json
{ "queue_id": "support", "destination_id": "alice", "reason": "adviser_available" }
```

The answer gives the number of rounds started: `{"woken": 2}`. Bound services
may call `telephony_queue_wake`. The other `telephony_queues_*` tools are for
operators; bound services use the scoped resource API.

## What the caller hears, per carrier

| Transport | How |
|---|---|
| Direct SIP (Twilio, Telnyx, DIDWW trunks) | Telephony renders the greeting, answers, then plays the entry message and loops the music itself. Periodic messages interrupt the music. The keypad is read from RTP events and SIP INFO. Music longer than 300 s is cut at 300 s. |
| Telnyx Call Control | The call is answered. Text is played with `speak_text` and files with `play_audio`; the music loops (`loop: infinity`). A periodic message sends `stop_audio`, speaks, then restarts the music. Every command carries a `client_state` with a sequence number, so late or repeated webhooks are ignored. |
| Twilio | The wait URL returns `<Say>`/`<Play>` for the greeting, then `<Play>` of the music, inside a `<Gather>` when a callback key is set, then a `<Redirect>` back. A periodic message replaces the running TwiML (`update_call`). When the caller leaves the queue, the music is cut with a redirect, so the next step starts at once. |
| Bandwidth, Plivo, Sinch, SIP forwarding | Not supported. Publishing a flow with a queue step on these routes is refused. |

While the caller waits, the call stays `pending` and is shown as **queued**.
The carrier leg is answered for the audio, but no one has the call yet. The
carrier's answer is recorded in `carrier_answered_at` only: `answered_at` and
the `call.answered` event come when somebody takes the call. A caller who
leaves the queue therefore counts as abandoned, not answered.

On Telnyx, a message or music file that cannot be played is skipped: the caller
hears the next part of the waiting audio.

When an adviser answers, the queue audio stops before their audio starts.

## Events

Queue events go through the call's lifecycle outbox, like other call events:

| Topic | When |
|---|---|
| `telephony.queue.entered` | The caller joined. Adds `position` and `waiting_callers`. |
| `telephony.queue.offered` | An adviser or group is ringing. Adds `destination_ids` and `runtime_node_id`. |
| `telephony.queue.connected` | An adviser answered. Adds `attempt`. |
| `telephony.queue.left` | The caller left without being connected. `status` says how: `timed_out`, `full`, `callback`, `abandoned` (hung up) or `left` (the flow moved on). |

Each payload has `queue_id`, `entry_id`, `call_id`, `node_id`, `status`,
`reason`, `priority`, `entered_at`, `deadline_at`, `waited_seconds`, `offers`,
`destination_id`, `caller` and `called`.

Queue rounds do not publish `telephony.routing.decision.*` events. The queue
events above replace them.

## Live view and statistics

- The **live calls** widget shows waiting callers as `queued`, with the queue
  name. Its summary counts them.
- **Routing → Call queues** in the Calls panel lists each queue with the callers
  waiting now, their position and wait, and 24-hour statistics. It refreshes
  every 5 seconds and has a **Wake** button.
- `telephony_queues_status` / `GET /routing/queues/live?queue_id=` list the
  callers waiting, in service order.
- `telephony_queues_stats` / `GET /routing/queues/stats?queue_id=&from=&to=`
  (RFC 3339, up to 93 days, default the last 24 hours) report, per queue:
  `entered`, `connected`, `abandoned`, `timed_out`, `callback`, `full`, `left`,
  `waiting_now`, `answered_within_30s`, `avg_wait_answered_seconds`,
  `max_wait_answered_seconds`, `avg_wait_abandoned_seconds`, `answer_rate` and
  `service_level_30s` (percentages of the callers who finished waiting), and
  `forwarded` (of the `connected` callers, how many an outside number
  answered).

## Limits

- A caller's whole wait is capped at 1800 s.
- `max_callers` is a soft cap. Callers who arrive at the same instant can
  exceed it by the number who arrived together.
- A queue's ring group cannot contain a voicemail destination. Put voicemail in
  the `timeout` branch instead.
- `voice` must be a voice name the carrier knows. The queue does not check it.
