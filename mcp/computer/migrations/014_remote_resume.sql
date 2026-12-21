-- Private worker handles are not exposed through browser history or provider IDs.
CREATE TABLE IF NOT EXISTS computer_remote_resume (
  session_id TEXT PRIMARY KEY REFERENCES computer_sessions(id) ON DELETE CASCADE,
  checkpoint TEXT NOT NULL
);
