# Telephony 0.33.1

## An adviser's dial wins over calls that only ring them

- An adviser's outbound dial used to fail with a 502 "persist call owner
  before carrier placement" (the call recorded as failed, "could not persist
  call owner") when an inbound call was offered to them at the same moment.
  The ring offer held their only line, so the dial could not take it.
- The dial now takes priority over inbound offers that only ring the adviser.
  Those offers are withdrawn in the transaction that gives the dial the line
  (`status: failed`, `last_error: adviser_dialing`). The inbound call rings the
  next destination, or goes on to the decision retry or fallback. Each
  withdrawal is logged at INFO (`telephony offer withdrawn for adviser dial`).
- A pick-up the adviser already claimed, or a call they are on, keeps the
  line. The dial then returns `409 {"code": "phone_busy", "reason":
  "incoming_call" | "on_call"}` instead of a 502, and leaves no failed call
  behind. If a claim lands in the instant between the check and the dial
  taking the line, the call is recorded as failed `phone busy: ...` and a
  retry gets the same 409.
- Softphone SDK: `dial()` rejects with `TelephonyPhoneBusyError` (`code`,
  `reason`, `status: 409`), and the next `dial()` is a new request. Host UIs
  can show "Appel entrant en cours" for `incoming_call`. The calls panel shows
  "line busy: ...".
