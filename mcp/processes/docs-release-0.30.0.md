# Processes 0.30.0

Notes for an assignment's next run.

A weekly editorial, a monthly report or any repeating assignment often needs
"this time, also…" context: something that happened since the last run, or a
follow-up the last run could not finish. Until now that meant editing the
assignment's parameters or the procedure. Notes carry it to the next run only.

- `note_add` leaves a note on an assignment (any project agent or the operator).
  With `run_id`, a run leaves a note for the next one; the assignment comes
  from the run. Max 2048 bytes, 20 open notes per assignment, stable
  `idempotency_key`.
- Each new run (manual `start`, scheduled or triggered) gets the assignment's
  open notes frozen in when it is created. A note added while a run is going
  reaches the next run, not that one.
- Workers get them in the step claim as `notes`, with each note's current
  state and short guidance, or with `step_read` target `notes`; a claim over its
  size budget defers them to that read instead of cutting them.
- `note_update` `state=handled` with `run_id` and `outcome`: the run that acted
  on a one-time note marks it, and later runs no longer get it. Only a run that
  received the note, through its owner or step executors, can do this.
- A note no run handles stays open and reaches each later run; after 3 runs it
  is flagged as not acted on.
- Standing notes (`standing=true`) reach every run until dismissed and can't be
  marked handled. `state=dismissed` drops any open note; omitting `state` edits
  an open note's text.
- `notes` lists an assignment's notes (`state` open by default, or handled,
  dismissed, all), or with `run_id` what that run received and left.
- Panel: each assignment has a "Notes for next run" section (add, standing,
  dismiss, history); the project Assignments list shows "N notes for next run";
  a run shows the notes it received and the ones it left.
- HTTP: `GET|POST /processes/<id>/assignments/<aid>/notes`,
  `POST /processes/<id>/notes/<note_id>`, `GET /processes/<id>/runs/<rid>/notes`.
- Migration 031 adds `process_assignment_notes` and `process_run_notes`.
