-- When a lease first needed release: bounds how long releasing it is retried.
ALTER TABLE computer_provider_leases ADD COLUMN pending_since TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_computer_provider_leases_pending ON computer_provider_leases(pending, retry_after);
-- Ownership lookup before attaching to an existing provider session.
CREATE INDEX IF NOT EXISTS idx_computer_sessions_provider_id ON computer_sessions(backend, replace(lower(backend_session_id), '-', ''));
