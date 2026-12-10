# Telephony 0.35.0

## Lighter, faster live screens

- `watchCalls()` now receives only live calls: every call in progress, and
  calls that ended in the last ten minutes. It used to download the latest 100
  calls, mostly finished, each time anything changed in the project. With 25
  busy screens, a refresh went from 284 KB to 25 KB and a new offer reached its
  screen in 46 ms instead of 358 ms.
- There is no 100-call limit on live calls, and the cost no longer grows with
  the project's history.
- `GET /calls?view=live` and `/calls/events?view=live` give the same view over
  HTTP. `listLiveCalls()` reads it once, for hosts that poll.
- Call lists no longer include each call's AI `directive`. Reading one call
  still does.
- Checking who may see a call no longer reads the project's whole history.

## Upgrade notes

- The browser client ships with Telephony, so hosts that use `watchCalls()`
  switch to live calls when their pages reload after the upgrade. A host that
  shows a call log from it must pass `view: "history"`. `listCalls()` still
  returns the latest 100 calls.
- Pages that stay open keep working: requests without a view still get the
  latest 100 calls, without `directive`.
- The upgrade adds an index on when calls ended.
