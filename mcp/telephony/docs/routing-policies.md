# Routing policies

In **Routing → Advanced flows**, add a **Decision** wherever the flow can
point to a step. You can also enable the same rules inside a queue, before an
outside call or before a transfer. Each check is optional. Existing flows keep
their published behaviour. **Adviser selection** is the original
[`decision` node](routing-decisions.md) for choosing a browser adviser.

## Example · check a call before forwarding

Open a queue step, choose an outside number and delay, and enable **Decide
before forwarding**. To keep every caller in the internal queue outside
business hours, add a rule that allows Monday to Friday from 09:00 to 18:00
and choose **Deny** for other calls. To consult a CRM during office hours,
invert the hours condition, set that rule to **Deny** and select **Call a
Function** for unmatched calls.

This example is the queue's `config.forward` object. Replace the destination
IDs with existing telephone or SIP destinations and 42 with a Function ID.

```json
{
  "destination_id": "main_office",
  "after_seconds": 30,
  "targets": {"on_call": "duty_phone"},
  "policy": {
    "timezone": "Europe/Madrid",
    "rules": [{
      "when": {"not": {"all": [
        {"field": "weekday", "op": "in", "value": ["mon","tue","wed","thu","fri"]},
        {"field": "local_time", "op": "between", "value": ["09:00","18:00"]}
      ]}},
      "outcome": "deny"
    }],
    "function_id": 42,
    "timeout_ms": 1200
  }
}
```

The check runs when forwarding is due. A Function can return `"allow"` for
the main office, `"on_call"` for the duty phone, `"defer"` to reconsider on
a later round or `"deny"` to skip forwarding for this queue visit. Both
defer and deny leave the caller eligible for internal advisers. Each alternate
is validated when publishing and remains subject to capacity limits. Up to
16 alternates are supported. The existing queue handles unanswered attempts.
An external IVR answering the call counts as an answer.

## Example · choose a step after a keypad menu

Point the menu at this node and connect each outcome to a step in the same
flow. The label is the result of the decision. Its value in `branches` is the
next step ID. Here the local rule sends a support caller who pressed 1 to
the service queue. For other callers a Function chooses the path.

```json
{
  "id": "check",
  "type": "branch",
  "config": {
    "rules": [{
      "when": {"all": [
        {"field": "digits.menu", "op": "eq", "value": "1"},
        {"field": "number.brand", "op": "eq", "value": "Support"}
      ]},
      "outcome": "yes"
    }],
    "function_id": 42
  },
  "branches": {"yes": "service_queue", "no": "reception", "fallback": "reception"}
}
```

Use 1–32 named outcomes plus the required `fallback`. Names start with a
letter and can contain letters, digits, underscores and hyphens up to 48
characters. To run only local rules, replace `function_id` with
`"otherwise": "no"`. To call a Function for every call, omit `rules`.

## Where a check runs

| Event | Policy location | Allowed outcomes | On error or no match |
| --- | --- | --- | --- |
| `branch` | Decision step's `config` | Any connected branch label | `fallback` |
| `queue_round` | Queue step's `config.round_policy` | `continue`, `wait`, or `exit` if `branches.exit` is connected | `wait` |
| `before_forward` | Queue step's `config.forward.policy` | `allow`, `deny`, `defer`, or an alternate target label | `deny` |
| `before_transfer` | Flow's `transfer_policy` | `allow`, `deny` | `deny` |

A queue round check runs before forwarding and adviser selection. Waiting
skips both for this round. The queue deadline still applies. An exit can lead
to another Decision. A transfer check runs on a connected call from this flow
after the normal access checks and before putting the caller on hold.
Telephony checks the call and target again after approval. An active call
keeps the flow version selected at ingress.

## Rule reference

Rules run in order. The first match wins. Combine tests with `all`, `any`
and `not`. A policy supports 32 rules, 128 conditions, six levels of nesting
and 16 KiB. The existing 16 KiB limit for an entire queue step also applies.

- Use `eq`, `ne`, `in`, `not_in` for typed values and `exists`, `missing` to
  check whether a field is present. A missing field only matches `missing`
  before any group inversion.
- Text supports `prefix`, `suffix`, `contains` and `matches` (Go regular
  expressions). Comparisons are case-sensitive.
- Numbers support `lt`, `lte`, `gt`, `gte` and inclusive `between`.
  For `local_time`, `between` includes the start and excludes the end.
  Overnight windows such as `["22:00","06:00"]` work. The default zone is UTC.
- Common fields include `caller`, `called`, `call_id`, `event`, `digits.<menu>`,
  `number.<key>` for line variables, `variables.<key>` for policy variables,
  `weekday` (mon–sun), `date`, `local_time`, `hour` and `minute`.
- Flow and queue checks can use `node_id`, `attempt`, `node_attempt`,
  `last_decision.status`, `last_decision.outcome`, `last_offer.outcome`,
  `last_offer.destination_id` and `offer_count` (recent offers, up to 20).
- During a queue visit use `queue.queue_id`, `queue.position`,
  `queue.waiting_seconds`, `queue.waiting_callers`, `queue.offers`,
  `queue.priority`, `queue.wake_reason` or `queue.freed_destination_id`.
  After a queue exit the next Decision can inspect the last visit's wait,
  status and reason. Forward and transfer checks expose `target.id` and
  `target.kind`. Transfers also expose `target.source`.

## Opening hours step

The **Business hours** step (`schedule`) takes `timezone` (an IANA name, UTC by
default), `days` (Monday to Friday by default), `start` and `end` as `HH:MM`
(09:00 to 18:00 by default).

- Hours may run past midnight. The night belongs to the day it starts on:
  22:00 to 06:00 on Monday to Friday is open on Saturday at 03:00 and closed on
  Monday at 03:00. An `end` of 00:00 or 24:00 means until midnight.
- Publishing refuses an unknown time zone or day, times that are not `HH:MM`,
  and hours that open and close at the same time. A flow that is already
  published keeps running.

## Functions, simulation and troubleshooting

Bind Functions in the same project. Set `function_id` and optionally
`function_stage`. Only unmatched calls invoke the Function. Its event includes
the relevant fields above, `decision_id`, `project_id`, `flow_version_id` and
`deadline_at`. Make retries idempotent using the decision ID. Keep credentials
out of flow variables and sensitive details out of reasons.

Return a JSON string naming the outcome, a boolean for yes/no or allow/deny,
or an object such as `{"outcome":"on_call","reason":"office busy"}`.
An optional `decision_id` must match the request. The response is limited
to 4 KiB and reasons to 256 bytes on one line. Unknown labels, invalid
responses, timeouts and Function errors use the fallback. The default timeout
is 2,000 ms and the range is 100–5,000 ms. The caller's remaining deadline
can shorten it. A Function cannot supply an arbitrary destination or number.

Use **Simulate** or `telephony_flows_simulate` with a `context` object.
Local rules run normally. Functions use mock outcomes and never run live.
Inspect the trace for the matching rule, Function mock or fallback.

```json
{
  "at": "2026-12-15T10:00:00Z",
  "digits": {"menu": "1"},
  "number": {"brand": "Support"},
  "queues": {"service_queue": "round"},
  "queue": {"waiting_seconds": 45},
  "outcomes": {"check": "yes", "service_queue.queue_round": "continue", "service_queue.before_forward": "on_call"}
}
```

In the editor, enter the `queues` object in **Mock queue outcomes** and the
other keys in **Decision test inputs**. To simulate a transfer policy alone,
use `{"target":{"id":"support"},"outcomes":{"before_transfer":"allow"}}`.
Simulation checks policy choices only. Live availability and permissions are
checked at execution. For a live call, load its decision trace by call ID
in the editor to inspect recorded results and timings.
