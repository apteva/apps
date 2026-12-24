# Forwarding calls to outside numbers (Telephony 0.36.0)

An **outside number** is a telephone number or SIP address outside the project:
a mobile, another company's switchboard, an answering service. Telephony can
send a call there from four places:

| From | How |
|---|---|
| A flow step | A `destination` step that names the outside number. |
| A ring group | The outside number is a member, next to browsers or other numbers. |
| A queue | The queue's `timeout` branch leads to it, or the queue step rings it once after a set wait (`forward`). |
| A transfer | An AI or an adviser transfers a connected call to it. |

All four use the same code path, so the options and rules below apply to every
forward.

Forwarding is **automatic by default**. A plain outside number rings, and
whoever answers has the caller. Every option below is off until it is turned
on for that number.

## How a forward works

Telephony places a second call to the outside number and joins the two calls.
The caller's call never leaves Telephony, so:

- the caller can come back when nobody answers (next ring-group member, the
  `no_answer` branch, the queue, or the adviser or AI who transferred);
- the call stays in the call log, the live view and the statistics;
- two carrier calls are open for as long as the forwarded call lasts.

Recording follows the caller's call, as for any other call: a line that
records its calls records a forwarded one too, as one recording with the
caller and the person at the outside number on it (one channel each on a
dual-channel line). It is listed, played and exported like every other
recording. The outside call has no recording of its own, and a forward does
not announce the recording to the person who answers: say it in the number's
`announcement` where that is required.

## An outside number

An outside number is a routing destination of kind `pstn` (`phone_number`, in
international format) or `sip` (`uri`). Its optional `forward` object holds the
options:

```json
{
  "name": "Duty mobile", "kind": "pstn",
  "config": {
    "phone_number": "+33612345678",
    "forward": {
      "caller_audio": "music",
      "caller_id": "company",
      "accept_key": false,
      "announcement": "",
      "concurrent_call_limit": 0,
      "max_duration_sec": 0
    }
  }
}
```

| Option | Default | Meaning |
|---|---|---|
| `caller_audio` | `music` | What an already answered caller hears while the outside phone rings: `music` (the project's hold music), `ringing` or `silence`. See [What the caller hears](#what-the-caller-hears). |
| `caller_id` | `company` | The number shown on the outside phone: `company` (the line the caller dialed) or `caller` (the caller's own number). See [The number shown](#the-number-shown). |
| `accept_key` | `false` | When true, the person who answers must press **1** before the caller is connected. |
| `announcement` | empty | Text spoken to the person who answers, before the caller is connected. `{{line}}` and `{{caller}}` are replaced by the two numbers. |
| `concurrent_call_limit` | `0` | How many calls the number takes at once. 0 is no limit. |
| `max_duration_sec` | `0` | Ends a forwarded call after this long (60 or more). 0 uses the project's limit. |

Save one with **Routing → Advanced flows → Outside numbers** in the Calls
panel, `telephony_destinations_create`, or `POST /routing/destinations/save`.

A flow uses an outside number as it was when the flow was published: **publish
the flow again after changing a number's options**. Transfers read the options
at the moment of the transfer.

### Press 1 to accept

With `accept_key`, an answer alone does not take the caller:

1. The outside phone is answered. The caller still hears music or ringing.
2. The person there hears the announcement, twice. Without one, they hear "You
   have a call from *line*. Press 1 to take the call."
3. They press **1**: the caller is connected.
4. No press within 20 seconds of the end of the message: the outside call is
   ended and the caller moves on, as if nobody had answered.

The ring time does not cut this short. Once the outside phone is picked up,
the ring offer or the transfer stays open for the whole message and the wait
for the key, even when its own ring time ends meanwhile. One play of the
message is limited to 45 seconds.

Use it when the outside phone has a voicemail, which would otherwise take the
call, or when the phone is shared.

The message is spoken with the speech integration of the line. Without one, an
accept key is announced by two short tones, and a number with an
`announcement` of its own cannot be published on that line.

### Calls at once

With `concurrent_call_limit`, a number that is ringing or talking on that many
calls is skipped: a ring group rings its next member, and a queue tries again
on a later round. The check and the ring happen in one step, so two callers
cannot both take the last free place; the one who came second keeps their
forward for a later round.

## Forwarding rules

The project's rules are checked when an outside number is saved, when a flow
that uses it is published, when a transfer starts and again just before the
outside call is placed. A refused number is never dialed.

| Rule | Default | Meaning |
|---|---|---|
| `allowed_country_codes` | empty | Country calling codes that may be dialed, for example `["33","32"]`. Empty allows the countries of the project's own numbers. `["*"]` allows any country. |
| `block_premium` | `true` | Refuses known premium-rate and satellite ranges, for forwards and for ordinary outbound calls. |
| `dial_country_codes` | empty | Ordinary outbound calls only: the calling codes people and AI agents may dial. Empty allows any country. |

Two checks are always on: the number must be in international format, and a
call is never forwarded to one of the project's own numbers, which would loop.
SIP addresses carry no country, so only these two apply to them.

Projects that already had an outside telephone number before 0.36.0 start with
`["*"]`, so existing forwards keep working.

- Panel: **Routing → Advanced flows → Outside numbers → Forwarding and dialling rules**.
- Tools: `telephony_forwarding_rules_get`, `telephony_forwarding_rules_set`,
  `telephony_forwarding_usage`. An agent can make the rules stricter. Allowing
  more countries or premium numbers takes a person, in the panel or with an API
  key. The AI on a phone call cannot change them at all.
- HTTP: `GET /routing/forwarding`, `POST /routing/forwarding/save`. Both
  return the rules and `effective_country_codes`, what they allow right now.
  Saving without `dial_country_codes` keeps the current list.

A refused outbound call never reaches the carrier: `POST /softphone/place`
answers 403 with a sentence to show the user, and `telephony_place_call`
returns the same sentence.

## The number shown

`caller_id: company` shows the line the caller dialed. Every carrier accepts
it, because the project owns that number.

`caller_id: caller` shows the caller's own number, so the person at the outside
phone sees who is calling. It depends on the line:

| Line | How the caller's number is shown |
|---|---|
| Telnyx, programmable | The outside call is linked to the caller's call, which lets Telnyx accept a number the project does not own. |
| Telnyx, direct SIP with an outbound SIP trunk | The outside call goes out on the trunk with the caller's number and a `Diversion` header naming the line. |
| Telnyx, direct SIP without an outbound trunk | Not available: the company number is shown. |
| Twilio, DIDWW and others | Not available: the company number is shown. |

When the carrier refuses the caller's number, the same phone rings once more
with the company number. The forward does not fail on a refused number. Only a
clear refusal is retried: a dial request that got no answer from the carrier
may have placed a call, so it is never dialed a second time, and a call that
turns up for it later is hung up.

A caller with a hidden number, and every transfer of an outbound call, shows
the company number.

## What the caller hears

A caller who has not been answered yet hears the carrier's ringing, as on any
ringing call.

A caller who was already answered (after a menu, an announcement, an AI or a
queue) hears, while the outside phone rings:

| Line | `music` | `ringing` | `silence` |
|---|---|---|---|
| Direct SIP | The project's hold music; a ringing tone when no music is set. | A ringing tone. | Nothing. |
| Telnyx, programmable | The project's hold music. | Nothing. | Nothing. |
| Twilio | Nothing. | Nothing. | Nothing. |

In a queue the caller keeps the queue's own waiting audio on every line.
During a transfer the caller hears the hold music of a transfer.

## From a queue

Two ways, which can be combined:

- **When the wait runs out.** Point the queue step's `timeout` branch at a
  `destination` step for the outside number.
- **After a set wait, while still queued.** Add `forward` to the queue step:

  ```json
  "forward": { "destination_id": "duty-mobile", "after_seconds": 120, "ring_seconds": 20 }
  ```

  | Field | Meaning |
  |---|---|
  | `destination_id` | An enabled outside number. |
  | `after_seconds` | Ring it once the caller has waited this long (5–1800). |
  | `ring_seconds` | How long it rings (5–120, default 20). |

  The outside number rings once per caller. The caller keeps their place and
  the waiting audio. If nobody there takes the call, the wait carries on and
  advisers are offered the caller as before. The ring starts on the queue's
  next round after `after_seconds`, so it can be a few seconds later. A round
  that certainly did not ring the number (it was busy, or the carrier refused
  the call) does not use the caller's forward: up to three rounds try. A dial
  request that got no answer from the carrier may have rung it, so that does.

  While one caller rings at the outside number, the queue's advisers keep
  being offered to the other callers.

See [call-queues.md](call-queues.md).

## As a transfer target

An AI or an adviser can transfer a connected call to an outside number. The
caller is on hold while it rings. When the outside number answers (and accepts,
with `accept_key`), it has the call and the AI or adviser leaves it. When
nobody answers, the call returns to whoever transferred it. A transfer that is
canceled, or whose caller hangs up, ends the outside call too, including one
that was still being dialed.

An outside number must be **named** as a target:

| Who transfers | Allowed when |
|---|---|
| AI | Its ID is in the config `ai_transfer_targets`. An empty list allows browsers and ring groups only. |
| Application user | Its ID is in the `transfer_targets` of their user or group grant. |
| Operator | Always. |

It needs a Telnyx call or an inbound direct SIP call, like AI transfers. Other
carriers return `transfer_unsupported`. See
[call-transfers.md](call-transfers.md).

## Before a flow goes live

Publishing a flow, and assigning it to a number, checks every outside number it
uses on every line:

- the forwarding rules;
- that the line can place outside calls (a Telnyx line needs a programmable
  voice application for outgoing calls);
- that a number with an announcement has a speech integration on the line.

A failed check stops the publish with the reason in words.

### Existing Telnyx SIP numbers

In **Numbers**, choose **Configure external forwarding** on an enabled direct SIP
line. Check the outbound voice profile and its destination permissions before
selecting **Enable forwarding**. For a line with a saved application, use
**Check external forwarding** to verify it on the number's carrier account.

Platform operators can also use `telephony_routes_external_forwarding` or
`POST /numbers/external-forwarding` in the route's project. Send
`{"route_id":"<id>"}` to inspect readiness and enabled profiles. To apply,
send `{"route_id":"<id>","apply":true,"profile_id":"<profile>"}`. The profile
can be omitted when only one is enabled.

Setup reuses a working application or provisions a separate Call Control
application with a signed webhook and stores its ID in `outbound_application_id`.
The SIP connection, incoming assignment and routing snapshots for calls already
in progress stay unchanged. No restart is required to configure a line.
After a timeout, retry with the same profile. Telephony looks up the application
by route name and verifies the webhook and profile before saving it. If creation
remains uncertain, check the named application in Telnyx before retrying.

## Reports

- **Call payloads** carry `forwarded_to` when an outside number answered:
  `destination_id`, `name`, `kind`, `shown_number`, `answered_at`,
  `ring_seconds`, `ended_at`, and `transfer_id` when a transfer sent the call
  there.
- **`call_classification`** is `forwarded` for an inbound call that an outside
  number answered. It was `connected` before 0.36.0.
- **Live calls** show such a call with `answered_by: "outside_number"` and the
  number's name.
- **The calls overview** (`GET /audio-health?view=overview`) counts it as
  `answered_outside_number`, in `totals` and in each of `buckets`. It is part
  of `answer_rate`, and no longer of `answered_ai`.
- **Usage per outside number**: `telephony_forwarding_usage` /
  `GET /routing/forwarding/usage?from=&to=` (RFC 3339, default the last 24
  hours, at most 93 days) list every outside number with `rings` (outside
  calls placed to it), `answered` and `seconds` of talk time. The panel shows
  the last 24 hours under each number.
- **Queue statistics** add `forwarded`: of the `connected` callers, how many an
  outside number answered.
- **SDK**: `callHandler(call)` returns `adviser`, `ai`, `outside_number` or
  empty. `TransferTarget.kind` and `CallTransfer.target.kind` can be
  `outside_number`.

## Limits

- The carrier hand-over (SIP REFER), which would free the two carrier calls, is
  not built. Every forward keeps both calls open.
- Twilio lines cannot show the caller's number and play nothing to an answered
  caller while the outside phone rings.
- The accept key is read from the carrier's key-press reports. A phone that
  sends no key presses cannot accept; leave `accept_key` off for it.
