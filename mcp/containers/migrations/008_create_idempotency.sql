-- 0.8.2: containers_run idempotency. A retried create with the same key
-- returns the live workload instead of starting a second one.
ALTER TABLE containers_workloads ADD COLUMN create_idempotency_key TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_containers_workloads_owner_idempotency
  ON containers_workloads(project_id, owner_app_install_id, create_idempotency_key)
  WHERE status != 'destroyed' AND create_idempotency_key != '';
