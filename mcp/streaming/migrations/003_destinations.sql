ALTER TABLE streams ADD COLUMN continuous INTEGER NOT NULL DEFAULT 0;
ALTER TABLE streams ADD COLUMN desired_running INTEGER NOT NULL DEFAULT 0;
ALTER TABLE streams ADD COLUMN live_retention_minutes INTEGER NOT NULL DEFAULT 120;
CREATE UNIQUE INDEX ux_stream_project_id ON streams(project_id,id);

CREATE TABLE stream_destinations (
  id INTEGER PRIMARY KEY,
  project_id TEXT NOT NULL,
  stream_id INTEGER NOT NULL,
  label TEXT NOT NULL,
  endpoint TEXT NOT NULL,
  sealed_key BLOB NOT NULL,
  key_hint TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  status TEXT NOT NULL DEFAULT 'idle',
  consecutive_failures INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  current_bitrate_kbps INTEGER NOT NULL DEFAULT 0,
  current_fps REAL NOT NULL DEFAULT 0,
  last_progress_at TEXT NOT NULL DEFAULT '',
  FOREIGN KEY(project_id,stream_id) REFERENCES streams(project_id,id) ON DELETE CASCADE
);
CREATE INDEX ix_dest_stream ON stream_destinations(project_id,stream_id);
CREATE INDEX ix_dest_status ON stream_destinations(project_id,status);
