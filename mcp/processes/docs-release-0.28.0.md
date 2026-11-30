# Processes 0.28.0

Agents can delete event triggers, and blocked runs no longer count as work in
progress on the Assignments page.

## Delete event triggers

Agents could only switch a trigger between active and paused, so a trigger
they meant to remove stayed listed under the assignment's starts as paused.

- `trigger_status` accepts `archived`, which deletes the trigger: its listener
  stops for good and it leaves trigger lists and the assignment's starts. Runs
  it already started and its event history are kept.
- Archiving is final. Reactivating, pausing, editing or test-running an
  archived trigger is refused with "trigger is archived; create a new trigger
  instead". It can still be read by ID with its event history.
- HTTP: `POST /processes/<id>/triggers/<trigger_id>/archive` with
  `expected_revision`.
- The panel's trigger card has a Delete button, with a confirmation.
- The agent skill explains that pausing stops a trigger for now, while
  archiving removes it.

## Blocked runs on the Assignments page

- `ongoing_count` no longer includes blocked runs; a new `blocked_count`
  carries them. Running, waiting and queued runs still count as in progress.
- "Runs in progress" no longer counts blocked runs, and a paused or archived
  assignment whose only open run is blocked leaves the default Active view. It
  still shows under its own filter, with "N blocked" on the row.
- The overview widget is unchanged: it lists only active assignments and keeps
  counting blocked runs as open runs, flagged for attention.
