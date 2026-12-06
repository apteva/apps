ALTER TABLE compute_jobs ADD COLUMN target TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_jobs ADD COLUMN phase TEXT NOT NULL DEFAULT '';

CREATE TABLE compute_invocations (
  job_id INTEGER PRIMARY KEY REFERENCES compute_jobs(id) ON DELETE CASCADE,
  connection_id INTEGER NOT NULL,
  endpoint_id TEXT NOT NULL,
  in_flight_limit INTEGER NOT NULL,
  request_hash TEXT NOT NULL,
  input_json TEXT NOT NULL DEFAULT '',
  result_json TEXT NOT NULL DEFAULT '',
  upstream_id TEXT NOT NULL DEFAULT '',
  queue_deadline_ms INTEGER NOT NULL,
  upstream_expiry_ms INTEGER NOT NULL DEFAULT 0,
  next_check_ms INTEGER NOT NULL DEFAULT 0,
  failures INTEGER NOT NULL DEFAULT 0,
  stop_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX ix_compute_invocation_due ON compute_invocations(next_check_ms, job_id);
CREATE INDEX ix_compute_target ON compute_jobs(project_id, target, status);
