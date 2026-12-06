CREATE TABLE compute_managed_targets (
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
  UNIQUE(project_id, name),
  UNIQUE(provider_id)
);

ALTER TABLE compute_invocations ADD COLUMN managed_target_id INTEGER
  REFERENCES compute_managed_targets(id);
CREATE INDEX compute_invocations_managed_target ON compute_invocations(managed_target_id);
