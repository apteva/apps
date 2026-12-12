CREATE TABLE IF NOT EXISTS mission_proposals (
  project_id TEXT NOT NULL,
  author INTEGER NOT NULL,
  revision TEXT NOT NULL UNIQUE,
  plan TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY(project_id,author)
);
