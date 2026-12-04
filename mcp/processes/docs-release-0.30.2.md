# Processes 0.30.2

Two fixes from agent feedback on prod.

## Cancelled runs no longer leave live steps

Cancelling a workflow run closed only steps that had not started (pending or
scheduled). Steps that were ready, running, waiting or blocked stayed live, so
agents kept seeing work in runs nobody would finish. A run failed by a required
step left its other branches live the same way.

- Cancelling a run now cancels every live step, each with a step event, and
  frees its worker. The run still notes that external actions already accepted
  may need reconciliation.
- A run that fails because a required step failed cancels its other live steps.
- Claiming a step that was cancelled with its run fails with a clear message
  instead of answering as a read.
- Migration 032 closes the steps still live in runs that already ended
  (cancelled or failed), with a step event from `migration`.

## Assignment parameters merge key by key

`assignment_update` replaced the whole `parameters` object, so changing one
parameter dropped the others.

- Parameters now merge key by key: sent keys change, unsent keys stay, and a
  key set to `null` is removed. Other fields keep their behaviour (top-level
  `null` clears a field; `roles` and `schedule` replace the whole field).
- The dashboard's assignment editor sends `null` for parameters you removed, so
  editing still saves exactly what the form shows.
