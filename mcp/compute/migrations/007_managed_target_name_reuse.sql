-- Rebuild the parent table to remove its unconditional name constraint.
-- Keep the table name and IDs so invocation foreign keys still reference it.
PRAGMA foreign_keys=OFF;
BEGIN;
CREATE TABLE compute_managed_targets_new (
  id INTEGER PRIMARY KEY,
  project_id TEXT NOT NULL,
  name TEXT NOT NULL,
  owner_install_id INTEGER NOT NULL,
  provider_name TEXT NOT NULL UNIQUE,
  provider_id TEXT,
  connection_id INTEGER NOT NULL,
  requested_spec TEXT NOT NULL,
  requested_revision TEXT NOT NULL,
  deployed_spec TEXT NOT NULL DEFAULT '',
  deployed_revision TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'pending',
  delete_requested INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT '',
  workers TEXT NOT NULL DEFAULT '',
  observed_at_ms INTEGER NOT NULL DEFAULT 0,
  next_check_ms INTEGER NOT NULL DEFAULT 0,
  UNIQUE(provider_id)
);
INSERT INTO compute_managed_targets_new (
  id, project_id, name, owner_install_id, provider_name, provider_id, connection_id,
  requested_spec, requested_revision, deployed_spec, deployed_revision, state,
  delete_requested, error, workers, observed_at_ms, next_check_ms
)
SELECT id, project_id, name, owner_install_id, provider_name, provider_id, connection_id,
  requested_spec, requested_revision, deployed_spec, deployed_revision, state,
  delete_requested, error, workers, observed_at_ms, next_check_ms
FROM compute_managed_targets;
DROP TABLE compute_managed_targets;
ALTER TABLE compute_managed_targets_new RENAME TO compute_managed_targets;
CREATE UNIQUE INDEX compute_managed_targets_current_name
  ON compute_managed_targets(project_id, name) WHERE state!='deleted';
CREATE INDEX compute_managed_targets_latest_name
  ON compute_managed_targets(project_id, name, id DESC);
COMMIT;
PRAGMA foreign_keys=ON;
