-- Analytics v0.23 — goals that repeat, and the results of finished periods.

-- For a repeating target, period_start and period_end hold its first period;
-- the current one is worked out from the calendar in the target's timezone.
ALTER TABLE objective_targets ADD COLUMN repeat TEXT NOT NULL DEFAULT ''
  CHECK (repeat IN ('','week','month','quarter','year'));

-- One row per finished period. target_value and direction are the ones the
-- period was judged on. definition identifies what was measured, so changing
-- the measurement never mixes old and new results.
CREATE TABLE objective_periods (
  target_id    INTEGER NOT NULL REFERENCES objective_targets(id) ON DELETE CASCADE,
  definition   TEXT    NOT NULL,
  period_start INTEGER NOT NULL,
  period_end   INTEGER NOT NULL,
  target_value REAL    NOT NULL,
  direction    TEXT    NOT NULL,
  actual_value REAL,
  achieved     INTEGER NOT NULL DEFAULT 0,
  status       TEXT    NOT NULL CHECK (status IN ('ok','error','no_data')),
  error        TEXT    NOT NULL DEFAULT '',
  measured_at  INTEGER NOT NULL,
  PRIMARY KEY (target_id, definition, period_start)
);
