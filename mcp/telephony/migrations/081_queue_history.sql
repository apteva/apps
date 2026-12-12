-- Keep per-queue reports proportional to the selected queue and window.
CREATE INDEX IF NOT EXISTS idx_queue_history_by_queue
    ON call_queue_entries(project_id, queue_id, entered_at);
