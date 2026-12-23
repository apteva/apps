# Generic routing decisions

For named branches, internal rules, queue and transfer checks, see [Routing policies](routing-policies.md). This page covers **Adviser selection**.

Telephony owns offers, capacity, answering and audio. A bound Functions app owns
business selection, such as availability, quotas, customer priority and repeat
caller rules. No consuming app or function name is hard-coded.

## Configure

Use Telephony → Routing → Advanced flow editor, or the existing operator routing
HTTP APIs and `telephony_destinations_create`, `telephony_flows_create`,
`telephony_flows_publish`, and `telephony_flows_assign_numbers` MCP tools. Ordinary
application-user credentials cannot administer routing. Bind/install Functions in
the same project; its dependency is optional for flows without decisions.

Create an individual browser destination with this `config` (replace identity
values with the actual verified issuer identity):

```json
{
  "capacity": {
    "identity": {
      "issuer_app": "auth", "issuer_install_id": "209",
      "subject_type": "user", "subject_id": "40", "organization_id": "1"
    },
    "concurrent_call_limit": 1
  }
}
```

Grant that identity access to the destination using `/access/policy`, as documented
in [application-users.md](application-users.md). Publishing checks the assignment
and grant. Runtime selection checks them again. Revocation continues to be enforced
by the existing authenticated answer/media APIs.

Example flow draft, with a saved static overflow group:

```json
{
  "entry": "choose",
  "nodes": [
    {
      "id": "choose", "type": "decision",
      "config": {
        "function_id": 42,
        "function_stage": "production",
        "timeout_ms": 2000,
        "ring_timeout_seconds": 20,
        "max_attempts": 12,
        "total_wait_seconds": 180,
        "function_retry_limit": 2,
        "retry_delay_seconds": 2,
        "destination_ids": ["dest_alice", "dest_bob"],
        "variables": {"service": "sales"}
      },
      "branches": {"fallback": "overflow"}
    },
    {
      "id": "overflow", "type": "ring_group",
      "config": {"ring_group_id": "group_reception"}
    }
  ]
}
```

`function_stage` (optional, `^[a-z0-9][a-z0-9-]{0,39}$`) is passed to
`functions_invoke` as `stage`, so the decision runs that Functions stage's
promoted version with its vars and access. Without it Functions runs the
function's active version with the function's own settings. Use it when the
same function serves several environments through stages (for example a
staging and a production Telephony install calling `staging` and `production`).

Publish and assign the flow to a Twilio, Telnyx, or manually configured
Bandwidth webhook number, or a direct SIP number from Twilio, Telnyx, or DIDWW.
Direct SIP supports browser and AI decisions while the carrier INVITE rings.
It does not yet support announcement,
DTMF menu, voicemail, or external destination nodes. Bandwidth inbound routing
supports decisions and terminal announcements, but not Telephony-managed DTMF,
voicemail, or external destinations. Its Voice Application is assigned to a
Location, so Telephony returns callback URLs and credentials for manual setup
and never changes a shared Location. Configure a dedicated Bandwidth Voice
Application with the returned initiate and disconnect URLs and Basic credentials,
then assign only the intended Location to that Application. Telephony validates
the account, Application, destination number, and credentials on every callback.
The route is not live until this carrier setup is complete. Disabling the route
locally requires restoring the provider Location assignment manually.

The published version pins the function ID, configuration
and permitted destination snapshots. **Functions executes the active function
version**; it does not pin function source. Deploy business-rule changes with that
policy in mind.

The destination allowlist contains individual browser destinations only. Shared
pools keep their existing behavior and can be used as static fallback groups.
The decision cannot return arbitrary numbers, ring groups or URLs.

## Function contract

Telephony calls `functions_invoke` with `id` and this `event`:

```json
{
  "schema_version": 2,
  "decision_id": "decision_call123_choose", "attempt": 1, "node_attempt": 1,
  "project_id": "project123", "call_id": "call123",
  "flow_version_id": "flow_v1", "node_id": "choose",
  "caller": "+33600000000", "called": "+33100000000",
  "digits": {"menu": "1"}, "variables": {"service": "sales"},
  "previous_decisions": [], "previous_offers": [],
  "deadline_at": "2026-09-13T12:00:02.000000000Z",
  "total_deadline_at": "2026-09-13T12:03:00.000000000Z"
}
```

Return an object as the function result (Functions serializes it in its response):

```json
{
  "decision_id": "decision_call123_choose", "action": "offer",
  "destination_id": "dest_alice", "reservation_id": "reservation456",
  "ring_timeout_seconds": 20
}
```

The function can also return `wait_retry` with `retry_after_seconds` from 1 to
30, or `exhausted` when no eligible adviser remains. `fallback` explicitly
selects the saved fallback immediately. A repeat attempt uses the same published
node and a new decision ID with `#2`, `#3`, and so on; the request includes all
prior decisions and offer outcomes. Implement availability, centre ownership,
priorities, quotas, and permitted overflow groups in the function. The function
should return `exhausted` only after its policy has no more candidates.

`max_attempts` defaults to 1 for existing flows and is capped at 100. The
total waiting budget defaults to 300 seconds and is capped at 1800 seconds;
both limits apply even when the function keeps asking to wait. A failed function
invocation has a separate configurable retry limit (default zero, maximum five)
and retry delay. It ends as `routing_error` if retries or time run out, while a
normal exhausted loop ends as `routing_exhausted`. Repeating a verified adviser
is rejected unless `allow_repeat` is set. `callback_on_ai` requests a callback
opportunity even after AI media connects. Any terminal call without human or AI
handling gets one stable `callback_opportunity_id`; closed-hours and suppressed
calls are excluded. The click-time answer claim remains authoritative.

For example, after Alice times out, the next invocation can receive an entry in
`previous_offers` with `destination_id: "dest_alice"` and `outcome: "expired"`.
It can then return `{"decision_id":"decision_call123_choose#2","action":"offer","destination_id":"dest_bob"}`.

Echo the exact decision ID. The optional reservation ID is an opaque correlation
string, at most 256 characters. Ring time defaults to the configured value and
must be between 5 seconds and that configured maximum (at most 60 seconds).
Unknown fields, malformed responses, unlisted destinations and unavailable
capacity are recorded as errors. A configured loop may request another
decision; otherwise it follows the saved fallback. The decoded response is
limited to 16 KiB.
Only explicitly configured `variables` are sent; no CRM data is fetched implicitly.
To load business facts for an AI destination before the agent speaks, see
[AI context lookup](ai-context-lookup.md).

Use `decision_id` as the business reservation idempotency key. Respect
`deadline_at` and give reservations an expiry. The deadline includes scheduling
and dependency time, defaults to 2 seconds, and is capped at 5 seconds. New decisions wake a bounded dispatcher immediately after their transaction
commits. Results and chained fallback decisions also wake it immediately; deadline
timers enforce expiry without waiting for the recovery scan. The one-second scan
remains for restarts, retries and queue saturation. An expired result is never accepted. A timed-out/canceled
platform invocation may still finish inside Functions because its SDK transport
does not support per-invocation cancellation. Telephony ignores its result and
caps outstanding invocations at 32. Do not rely on cancellation to undo business
side effects; use TTLs and reconcile outcomes.

## Offers, capacity and recovery

For a lightweight snapshot of existing human call owners, use
[`telephony_live_occupancy`](live-occupancy.md), optionally filtered to outbound
calls. It returns all matching owners in one consistent indexed read. Keep the
function's reservation ledger and the atomic capacity checks described below;
the snapshot does not reserve an adviser.

A result, capacity reservation and one-member ring offer commit atomically.
Duplicate provider callbacks never create another independent decision. A restart
expires uncertain running work at its original deadline instead of invoking it
again. Committed offers survive restarts. Carrier delivery uses existing
idempotent commands. Calls that end or advance reject late results.

Capacity is installation/project-local and keyed by verified identity, not
address. Aliases share the strictest configured limit (1–10 calls), including
outbound calls owned by that identity. Destination reservations also cover trusted
operator answers; shared destinations do not gain an implicit per-person limit.
Failed setup, canceled/expired offers and completed calls release reservations.
Connected calls retain occupancy through temporary audio disconnections.
Changing an identity assignment invalidates a pending decision's pinned target.

With `max_attempts` above one, no answer, decline, or failed setup requests
another decision until the policy returns `exhausted`, reaches the attempt or
waiting limit, or takes its fallback. One-shot flows continue to use
`branches.fallback` after an offer. Published graphs remain acyclic and have a
64-node safety limit. Always end with a static fallback.

## Outcomes and diagnostics

`GET /routing/decisions?call_id=...&project_id=...` and
`telephony_decisions_list({call_id})` expose project-scoped decision requests,
results, status, reason, deadline, `started_at`, `dispatch_delay_ms` (commit creation
to invocation claim) and `duration_ms` (creation to completion). An empty
`started_at` means no invocation was admitted; its dispatch delay is zero. The panel has a call-ID trace
viewer. Existing `telephony_call_events_list` provides durable event reconciliation.

New topics start with `telephony.routing.`:

- `requested`, `accepted`, `rejected`, `timed_out`, `fallback`, `waiting`, `exhausted`, `canceled`.
- `offer.offered`, `offer.claimed`, `offer.answerer`, `offer.failed`,
  `offer.expired`, `offer.canceled`, `offer.acknowledged`, `offer.declined`.
- `destination.connected`, `destination.connection_failed`.
- `call.completed`, `call.failed`, `call.busy`, `call.no-answer`, `call.canceled`.

Each includes an event ID, revision, time, call/decision IDs, reservation ID and
selected destination where applicable. Offer events include the offer ID.
`offer.claimed` is not proof of audio. `offer.answerer` records the verified user
once ownership is attached; `destination.connected` records actual media
connection and the verified answering identity when available. Trusted operator
credentials have no application-user identity and are not mislabeled as the
configured destination user. Events are journaled transactionally, then delivered
through the existing retryable outbox. Deduplicate by `event_id`; use revisions
and the read APIs to reconcile after interrupted delivery. Do not settle business
quotas from an offer claim alone.

Simulation accepts `context.decisions`, keyed by node ID, for example
`{"choose":{"action":"offer","destination_id":"dest_alice"}}`. Missing
mock decisions take their fallback. Simulation never invokes Functions or creates
business reservations. Browser microphone processing, playback, codecs and the
shared `createSoftphone()` API are unchanged.

## Browser call notifications (0.5.1)

The shared client's `watchCalls()` and the native Calls panel use authenticated
push hints by default. A hint triggers the usual permission-filtered call-list
request; it never includes call data or other users' identifiers. Reconnects
reconcile a fresh snapshot. Recovery polling remains configurable (default 2000 ms;
500 ms is supported), and `push: false` selects polling only. Older installations
without the endpoint fall back to polling. See the [client options](../frontend/README.md#incoming-call-notifications).

`GET /calls/events` uses trusted operator or scoped delegated `call.read` access.
Online application sessions use `/user/calls/events?auth_provider=...`. Project and
installation scoping follow the existing call APIs. Streams are bounded and
coalesced, with five-second heartbeats and a twenty-second lease. Online sessions
and Telephony permissions are checked before anything is sent and at least on each
heartbeat, so access that ended closes the stream within five seconds; a change to
somebody else's calls sends nothing and asks nothing. When the identity provider
cannot answer (unreachable, 429 or a 5xx), the stream stays open and silent and asks
again every second, until its lease ends. Delegated issuer sessions are revalidated
by the gateway on lease reconnect. No credentials enter stream URLs. `?view=live`, on the call list and on the stream, limits both to calls
in progress and those that ended in the last ten minutes; without it they cover
the latest 100 calls. Access revocation closes the stream and prompts an authorized list
refresh; recreate the watcher after logging in again to restore push.

This reduces scheduling and detection waits; it does not change microphone,
playback or carrier audio latency. Browser presence is still a separate feature.

## Terminal action reliability (0.7.0)

Routing progress and terminal carrier actions commit together. The complete
selected plan is retained so a later callback still includes announcements that
preceded its final node. Telnyx executes answer, answer confirmation, speech,
matching successful speech completion, then hangup. Failed commands are retried
with stable command IDs, with five attempts per phase; waiting for speech does
not consume retries. Existing call deadlines still bound missing callbacks.

Caller termination cancels pending work. Carrier actions share the browser
answer claim lock and recheck current ownership before executing. Exhausting
carrier retries records `routing_error`; ordinary routing exhaustion retains its
routing classification. A process restart recovers pending actions and older
active terminal announcements from persisted state.

## Dynamic browser lines

When creating or updating a flow via MCP, use the following as a decision's
`config` or a queue's `config.decision`. Keep the normal fallback or queue
timeout branch. Validate and publish once with `telephony_flows_validate`
and `telephony_flows_publish`.

```json
{
  "function_id": 42,
  "destination_prefixes": ["desk-east-", "desk-west-"],
  "timeout_ms": 2000, "ring_timeout_seconds": 20
}
```

Supply at least one exact ID or prefix. Each list may contain up to 100 distinct
entries. A prefix is a case-sensitive line ID of 2–127 characters ending in a
hyphen. The selected ID needs a nonempty suffix. Exact IDs win within a step.
Prefix memberships are resolved at offer time. The Function selects a concrete
line, and Telephony checks its owner, capacity and answer permission. See
[resource administration](resource-administration.md) for delegated provisioning.

For a simulation, set `context.decisions.pick` to
`{"action":"offer","destination_id":"desk-east-42"}` where `pick` is the node ID.
For a queue also set `context.queues.pick` to `"round"`. This checks the
selection rule without reserving the line or calling a Function.
