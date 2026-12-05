# Health

Health combines a personal metrics log with an exercise library and activity tracker. Open **Activities** in the Health panel to log a session. **Health overview** contains metric charts, one-line health entries, recent workouts and goal progress.

## Track an activity

1. Open **Exercise library → Create exercise**. Name the activity and choose its measurements. Presets cover bodyweight, strength, endurance, intervals, holds, matches and attempts. Custom activities can use any combination of numbers with units, text, and yes/no fields.
2. Open **Workout templates → Create workout template** to organize exercises and optional targets. Duplicate targets for repeated sets. Parts can be labeled, ordered and nested.
3. Start the template or an empty session. Add an effort for each completed set, lap, hold or attempt. **Save progress** persists the open session. **Finish session** includes the results in history and summaries. Previous sessions can be edited or repeated.
4. Select an exercise in the library for its history, comparisons and goals. **Last results** in the session editor shows the previous performance. A permanent exercise ID keeps history together when a name or alias changes.

For pull-ups, record reps alone, or add weight, machine assistance or a band. Leave unused measurements blank. For a swim, record a distance and time for each interval. For mobility, track duration and side. Choose **Compare sessions** in exercise history to compare a measurement, convert supported display units or compare bodyweight variations. Pace uses total time divided by total distance for efforts with both readings.

## Quick entry

In **Activities → Sessions → Quick log**, enter a saved exercise name or alias. For a new activity, use a vertical bar between the name and its measurements.

- `Pull-up 3x8` creates three eight-rep efforts when Pull-up has a numeric Reps field.
- `Pull-up 6 with 12 kg assistance` records assistance separately from added load.
- `Gardening | Duration=45 min, Harvest=2 kg` creates the activity and its fields on first use and logs a session.
- `Bouldering | Route=Blue V4, Completed=true` records a named route and an outcome.

Use **Undo quick log** to remove the session. The exercise remains available. The Health overview's existing quick entry supports weight, sleep and other health metrics. Prefix a new activity with `activity:` there to create it explicitly.

## Agent tools

Use `exercise_save` and `exercises_list` for definitions, `routine_save` and `routines_list` for templates, and `session_save` and `sessions_list` for recorded sessions. `exercise_history` returns finished sessions containing actual results. `activity_quick_log` accepts the quick-entry syntax above.

Each ordered part has an `exercise_id`, optional `label` and `depth`, and arrays of `targets` and `results`. Each array element is one effort with keys from the exercise's field definitions. An empty result object represents one completed unmeasured effort. Omitting results leaves the part unperformed.

For every structured write, supply a unique `request_id`. Reuse it for retries of the identical payload. For updates, read the current record, send its ID and version, and include the complete record. A stale version requires a fresh read. Saving targets in a template never marks them completed. Session duration is optional and independent of the duration of recorded parts.

Existing workout rows remain finished sessions. Existing workout-count goals include finished sessions marked **Count toward workout goal**. Exercise goals can count sessions, distinct UTC days or the total of a numeric measurement in a daily or weekly period. The project-scoped library and sessions use the same project context as the Health panel and agent tools.
