-- Items completed from an earlier answer are marked, so a stored answer keeps
-- its real age and is not renewed each time it is reused. Older reused items
-- made no provider attempt.
ALTER TABLE keyword_metric_job_items ADD COLUMN reused INTEGER NOT NULL DEFAULT 0;
UPDATE keyword_metric_job_items SET reused = 1
 WHERE attempts = 0 AND volume_done = 1 AND difficulty_done = 1;
CREATE INDEX idx_keyword_metric_job_items_keyword ON keyword_metric_job_items(keyword_id, updated_at DESC);
