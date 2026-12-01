-- Inbound cursor for Apteva Mail connections: the largest remote message id
-- already walked by list_messages(after_id).
CREATE TABLE IF NOT EXISTS apteva_mail_sync_state (
  project_id TEXT NOT NULL,
  connection_id INTEGER NOT NULL,
  after_id INTEGER NOT NULL DEFAULT 0,
  last_synced_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  last_error TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(project_id, connection_id)
);
