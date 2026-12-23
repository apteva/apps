-- History pages filter by project and read newest first. Without this index
-- SQLite sorts the whole table, final screenshots included.
CREATE INDEX IF NOT EXISTS idx_computer_sessions_project_opened
    ON computer_sessions(project_id, opened_at DESC, id DESC);
