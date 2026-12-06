-- Existing RunPod rows keep their executor, endpoint, connection, and upstream job ID.
ALTER TABLE compute_invocations ADD COLUMN worker_origin TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_invocations ADD COLUMN worker_path TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_invocations ADD COLUMN credential_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_invocations ADD COLUMN instances_install_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE compute_invocations ADD COLUMN instance_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE compute_invocations ADD COLUMN target_port INTEGER NOT NULL DEFAULT 0;
ALTER TABLE compute_invocations ADD COLUMN invocation_id TEXT NOT NULL DEFAULT '';
