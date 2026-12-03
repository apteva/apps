-- Notes for an assignment's next run. Open notes are frozen into each new run
-- of the assignment (process_run_notes); a note stays open, and so carries over
-- to later runs, until a run that received it marks it handled or someone
-- dismisses it. Standing notes are never handled: every run gets them.
CREATE TABLE IF NOT EXISTS process_assignment_notes (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL,
  process_id TEXT NOT NULL,
  assignment_id TEXT NOT NULL,
  body TEXT NOT NULL,
  standing INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL DEFAULT 'open',
  author TEXT NOT NULL DEFAULT '',
  source_run_id TEXT NOT NULL DEFAULT '',
  outcome TEXT NOT NULL DEFAULT '',
  handled_by_run_id TEXT NOT NULL DEFAULT '',
  handled_by TEXT NOT NULL DEFAULT '',
  revision INTEGER NOT NULL DEFAULT 1,
  request_key TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS process_assignment_notes_open ON process_assignment_notes(assignment_id, state, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS process_assignment_notes_request ON process_assignment_notes(assignment_id, request_key) WHERE request_key <> '';

CREATE TABLE IF NOT EXISTS process_run_notes (
  run_id TEXT NOT NULL,
  note_id TEXT NOT NULL,
  body TEXT NOT NULL,
  standing INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  PRIMARY KEY (run_id, note_id)
);
CREATE INDEX IF NOT EXISTS process_run_notes_note ON process_run_notes(note_id);
