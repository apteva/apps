-- created_at mixes "2026-12-01T10:00:00Z" with SQLite's "2026-12-01 10:00:00",
-- so a plain text sort put same-day rows in the wrong order. Index the
-- normalised value instead of rewriting every message (bodies included). The
-- expression must stay identical to messageSortExpr in main.go. These replace
-- the raw created_at indexes, which nothing orders by any more.
CREATE INDEX ix_msg_proj_sort ON messages(project_id, substr(replace(created_at,' ','T'),1,19) DESC, id DESC);
CREATE INDEX ix_msg_proj_dir_sort ON messages(project_id, direction, substr(replace(created_at,' ','T'),1,19) DESC, id DESC);
DROP INDEX IF EXISTS ix_msg_proj_time;
DROP INDEX IF EXISTS ix_msg_proj_dir_time;

-- An event that cannot be applied backs off instead of blocking later ones.
ALTER TABLE unmatched_provider_events ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE unmatched_provider_events ADD COLUMN next_attempt INTEGER NOT NULL DEFAULT 0;

-- Fixed start of a Gmail catch-up, so its pages do not shift while it runs and
-- an expired cursor resumes from the last successful sync.
ALTER TABLE gmail_sync_state ADD COLUMN backfill_after INTEGER NOT NULL DEFAULT 0;
