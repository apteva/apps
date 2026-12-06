ALTER TABLE compute_jobs ADD COLUMN owner_install_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE compute_jobs ADD COLUMN workload_name TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_jobs ADD COLUMN workload_id TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_jobs ADD COLUMN finish_status TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_jobs ADD COLUMN output_truncated INTEGER NOT NULL DEFAULT 0;

DROP INDEX ix_compute_idempotency;
CREATE UNIQUE INDEX ix_compute_idempotency
  ON compute_jobs(project_id, owner_install_id, idempotency_key)
  WHERE idempotency_key != '';

-- Jobs from the original host executor must never start on the new runtime.
UPDATE compute_jobs
SET status = 'failed', error = 'Interrupted by the upgrade to isolated execution. Submit a new job.',
    completed_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
WHERE status IN ('queued', 'running', 'cancelling');
UPDATE compute_jobs SET command = '', cwd = '', env_json = '{}';
