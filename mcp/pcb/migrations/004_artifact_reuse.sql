-- An identical result reuses its artifact row. last_saved orders artifacts by
-- when they were last produced, so "newest" stays right after a reuse.
ALTER TABLE pcb_artifacts ADD COLUMN last_saved INTEGER NOT NULL DEFAULT 0;
UPDATE pcb_artifacts SET last_saved = id;
CREATE INDEX IF NOT EXISTS idx_pcb_artifacts_content ON pcb_artifacts(design_id, revision_id, kind, sha256);
