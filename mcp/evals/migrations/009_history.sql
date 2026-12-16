UPDATE eval_cases SET timeout_seconds=300 WHERE mode='voice' AND (timeout_seconds<=0 OR timeout_seconds>300);
CREATE INDEX IF NOT EXISTS idx_eval_history ON eval_experiments(created_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS idx_eval_suite_history ON eval_experiments(suite_id,created_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS idx_eval_suggestions_run ON eval_suggestions(run_id,created_at);
CREATE INDEX IF NOT EXISTS idx_eval_progress ON eval_runs(experiment_id,status);

-- Keep large traces out of repeated history aggregation.
ALTER TABLE eval_runs ADD COLUMN cost_usd REAL NOT NULL DEFAULT 0;
ALTER TABLE eval_runs ADD COLUMN tokens INTEGER NOT NULL DEFAULT 0;
UPDATE eval_runs
SET cost_usd=coalesce(json_extract(execution_json,'$.metrics.cost_usd'),0),
    tokens=coalesce(json_extract(execution_json,'$.metrics.tokens_in'),0)
          +coalesce(json_extract(execution_json,'$.metrics.tokens_out'),0)
WHERE execution_json IS NOT NULL AND json_valid(execution_json);
