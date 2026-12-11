# Telephony 0.36.0

## Forward calls to outside numbers

A call can now be sent to a telephone or SIP address outside the project from
every place a call is routed, with one set of options and rules:

- **Flow step and ring group**, as before.
- **Queue**: the `timeout` branch can lead to an outside number, and a queue
  step can ring one once after a set wait while the caller keeps their place
  (`forward: {destination_id, after_seconds, ring_seconds}`).
- **Transfer**: an AI (`telephony_transfer_call`) or an adviser (the softphone
  Transfer button, `transfer()`) can move a connected call to an outside
  number.

Forwarding is automatic by default. A plain outside number rings and whoever
answers has the caller. Each number can turn on:

- **Press 1 to accept** (`accept_key`), so a voicemail or a pocket answer does
  not take the call, with an optional spoken message (`announcement`).
- **The number shown** (`caller_id`): the company number, or the caller's own
  number where the carrier allows it. A refused caller number rings again with
  the company number.
- **What the caller hears** while it rings (`caller_audio`): hold music,
  ringing or nothing.
- **Calls at once** (`concurrent_call_limit`) and **longest call**
  (`max_duration_sec`).

**Forwarding rules** per project are checked on save, on publish, when a
transfer starts and before every outside call: allowed countries, premium-rate
blocking, and never one of the project's own numbers.

The Calls panel has **Routing → Advanced flows → Outside numbers** for the
numbers, their options and the rules, and the queue step editor has the timed
forward.

Reports: call payloads carry `forwarded_to`, `call_classification` is
`forwarded` for an inbound call an outside number answered, the live view
names the outside number, and queue statistics count `forwarded` callers.
`telephony_forwarding_usage` lists, per outside number, the calls placed,
answered and the talk time. The SDK adds `callHandler(call)`.

Full description: [outside-number-forwarding.md](outside-number-forwarding.md).

## Fixes

- The live calls view showed a call answered by an outside number as answered
  by an AI agent.
- An answered caller on a direct SIP line heard silence while an outside
  number rang.
- Hanging up a ring-group call to an outside number that the carrier had
  already ended was tried again on every pass. It now counts as done.

## Upgrade notes

- **Allowed countries.** A project that already has an outside telephone
  number keeps forwarding to any country. A project that adds its first one
  after the upgrade may forward to the countries of its own numbers until
  others are allowed in the forwarding rules.
- **Premium-rate blocking is on** for every project. A flow that forwards to
  a premium-rate or satellite number is refused at its next publish and at
  ring time until blocking is turned off in the forwarding rules.
- **Publishing checks outside numbers.** A flow that uses an outside number on
  a Telnyx direct SIP line without a programmable voice application now fails
  at publish with the reason. It used to fail when the number was rung.
- **`call_classification`** is `forwarded`, not `connected`, for an inbound
  call an outside number answered. Reports that count `connected` should add
  `forwarded`.
- Option changes on an outside number reach a flow when the flow is published
  again. Transfers use them at once.
- Outside-number transfers need a Telnyx call or an inbound direct SIP call.
- The upgrade adds the `forwarding_rules` table and columns on outside legs,
  queue entries and transfers.

## Not in this release

- The carrier hand-over (SIP REFER), which would free the two carrier calls of
  a forwarded call.
- The caller's own number on Twilio lines.
- Music or ringing for an answered caller on Twilio lines while an outside
  number rings.

## Verification

Automated tests cover the rules, the options, the queue forward, both kinds of
transfer, the reports and the recording of a forwarded direct SIP call (both
sides on one recording) with simulated carriers. They also cover the awkward
endings: a dial request the carrier never answered, a transfer canceled while
its outside call is being dialed, a phone picked up as the ring time ends, and
a forward that could not ring. No call was placed on a real
carrier for this release: the caller's number on Telnyx, the `Diversion`
header, key presses from real phones and the bridge handover of an adviser's
call are still to be checked on a real line.
