-- Analytics v0.24 — objectives that cover several projects.

-- Objectives of the project '__global__' measure across projects: the ones
-- listed here, or every project of the platform when the list is empty.
ALTER TABLE objectives ADD COLUMN project_ids TEXT NOT NULL DEFAULT '[]'
  CHECK (json_valid(project_ids));

-- The platform's projects as last seen. A goal has to be measured with nobody
-- signed in, so the list it covers is kept here.
CREATE TABLE platform_projects (
  project_id TEXT PRIMARY KEY,
  name       TEXT NOT NULL DEFAULT ''
);

-- Changes in any project must refresh the goals across projects: the sum of
-- their revisions that the '__global__' row has already taken in.
ALTER TABLE financial_projects ADD COLUMN inputs_seen INTEGER NOT NULL DEFAULT 0;
