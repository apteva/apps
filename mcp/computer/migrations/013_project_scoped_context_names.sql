-- Context names are unique per project, so two projects sharing a global
-- install can each keep a context called "Facebook". Provider context ids
-- stay unique install-wide (idx_computer_contexts_backend_provider): one
-- provider profile can only back one saved context.
DROP INDEX IF EXISTS idx_computer_contexts_backend_name;
CREATE UNIQUE INDEX IF NOT EXISTS idx_computer_contexts_project_backend_name
  ON computer_contexts(project_id, backend, name);
