-- Repeatable (runners apply every migration on each boot).
-- Projects that have called a shared (global) Mobile install. Its background
-- workers route events, notifications and recording uploads per project.
CREATE TABLE IF NOT EXISTS mobile_projects (
  project_id TEXT PRIMARY KEY,
  first_seen_at INTEGER NOT NULL
);
