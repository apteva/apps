-- Keep the sequence across acknowledgements and restarts. One installation
-- can serve multiple projects, so this also orders each project's snapshots.
CREATE TABLE mission_outbox (
    revision INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id TEXT NOT NULL,
    topic TEXT NOT NULL,
    payload TEXT NOT NULL
);
ALTER TABLE missions ADD COLUMN activity_revision INTEGER NOT NULL DEFAULT 0;
