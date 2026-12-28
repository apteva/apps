-- Repeatable (runners apply every migration on each boot).
-- Recordings Storage has confirmed; the runner may drop its copy sooner.
CREATE TABLE IF NOT EXISTS mobile_recording_saved (
  recording_id TEXT PRIMARY KEY,
  saved_at INTEGER NOT NULL
);
