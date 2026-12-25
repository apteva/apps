-- 0.9.0: history is pruned after record_retention_days.
CREATE INDEX IF NOT EXISTS idx_containers_events_created ON containers_events(created_at);
CREATE INDEX IF NOT EXISTS idx_containers_executions_finished ON containers_executions(finished_at);
