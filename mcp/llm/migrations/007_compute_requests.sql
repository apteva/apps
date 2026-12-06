CREATE TABLE IF NOT EXISTS compute_requests (
  usage_id INTEGER PRIMARY KEY,
  install_id INTEGER NOT NULL,
  target TEXT NOT NULL,
  submit_key TEXT NOT NULL,
  input_json BLOB NOT NULL,
  job_id INTEGER NOT NULL DEFAULT 0,
  cancel_requested INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  next_check INTEGER NOT NULL,
  prior_attempts BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_compute_requests_due ON compute_requests(next_check);
