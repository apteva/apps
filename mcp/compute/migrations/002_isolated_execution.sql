ALTER TABLE compute_jobs ADD COLUMN owner_install_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE compute_jobs ADD COLUMN submit_key TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_jobs ADD COLUMN workload_name TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_jobs ADD COLUMN workload_id TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_jobs ADD COLUMN finish_status TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_jobs ADD COLUMN output_truncated INTEGER NOT NULL DEFAULT 0;

CREATE UNIQUE INDEX ix_compute_bound_idempotency
  ON compute_jobs(project_id, owner_install_id, submit_key)
  WHERE submit_key != '';

CREATE TABLE compute_job_inputs (
  job_id INTEGER PRIMARY KEY REFERENCES compute_jobs(id) ON DELETE CASCADE,
  command TEXT NOT NULL,
  cwd TEXT NOT NULL,
  env_json TEXT NOT NULL
);

-- Jobs from the original host executor must never start on the new runtime.
UPDATE compute_jobs
SET status = 'failed', error = 'Interrupted by the upgrade to isolated execution. Submit a new job.',
    completed_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE status IN ('queued', 'running', 'cancelling');
UPDATE compute_jobs SET command = '', cwd = '', env_json = '{}';
