PRAGMA foreign_keys = ON;

-- Held-out cases are never shown to the change proposer. They decide whether a
-- candidate generalises beyond the failures it was written from.
ALTER TABLE eval_cases ADD COLUMN held_out INTEGER NOT NULL DEFAULT 0;

-- Which cases an experiment ran: '' (all), 'training', 'held_out' or
-- 'improvement' (candidate on every case, baseline on held-out cases only).
ALTER TABLE eval_experiments ADD COLUMN case_filter TEXT NOT NULL DEFAULT '';

-- Latency and effort live beside cost so summaries never parse stored traces.
ALTER TABLE eval_runs ADD COLUMN duration_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE eval_runs ADD COLUMN turns INTEGER NOT NULL DEFAULT 0;
ALTER TABLE eval_runs ADD COLUMN tool_calls INTEGER NOT NULL DEFAULT 0;
UPDATE eval_runs
SET duration_ms=max(0,coalesce(cast(round((julianday(json_extract(execution_json,'$.finished_at'))
                                          -julianday(json_extract(execution_json,'$.started_at')))*86400000) AS INTEGER),0)),
    turns=coalesce(json_extract(execution_json,'$.turns'),0),
    tool_calls=coalesce(json_extract(execution_json,'$.metrics.tool_calls'),0)
WHERE execution_json IS NOT NULL AND json_valid(execution_json);

-- One improvement is one candidate directive for one agent, measured against
-- that agent's current directive and held until a person decides.
CREATE TABLE IF NOT EXISTS eval_improvements (
  id TEXT PRIMARY KEY,
  suite_id TEXT NOT NULL,
  agent_id INTEGER NOT NULL,
  agent_name TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  base_directive TEXT NOT NULL DEFAULT '',
  base_etag TEXT NOT NULL DEFAULT '',
  candidate_directive TEXT NOT NULL DEFAULT '',
  candidate_source TEXT NOT NULL DEFAULT '',
  hypothesis TEXT NOT NULL DEFAULT '',
  changes_json TEXT NOT NULL DEFAULT '[]',
  proposer_model TEXT NOT NULL DEFAULT '',
  judge_model TEXT NOT NULL DEFAULT '',
  provider TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  repetitions INTEGER NOT NULL DEFAULT 3,
  thresholds_json TEXT NOT NULL DEFAULT '{}',
  baseline_experiment_id TEXT NOT NULL DEFAULT '',
  comparison_experiment_id TEXT NOT NULL DEFAULT '',
  failures_json TEXT NOT NULL DEFAULT '[]',
  scorecard_json TEXT,
  gate_json TEXT,
  applied_etag TEXT NOT NULL DEFAULT '',
  decision_note TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  decided_at TEXT,
  rolled_back_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_eval_improvements_created ON eval_improvements(created_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS idx_eval_improvements_active ON eval_improvements(status);
CREATE INDEX IF NOT EXISTS idx_eval_improvements_agent ON eval_improvements(suite_id,agent_id,created_at DESC);
