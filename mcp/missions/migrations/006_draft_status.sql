-- The SDK disables FK actions for the rebuild and checks all references
-- before committing this migration and its receipt together.
PRAGMA foreign_keys = OFF;
CREATE TABLE missions_next (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id       TEXT NOT NULL,
    title            TEXT NOT NULL,
    outcome          TEXT NOT NULL,
    status           TEXT NOT NULL DEFAULT 'running'
                     CHECK (status IN ('draft','running','paused','waiting','done','failed','cancelled')),
    waiting_reason   TEXT NOT NULL DEFAULT '',
    lead_agent_id    INTEGER NOT NULL,
    judge_agent_id   INTEGER NOT NULL,
    created_by_agent INTEGER NOT NULL DEFAULT 0,
    budget_usd       REAL NOT NULL DEFAULT 0,
    deadline_at      TEXT NOT NULL DEFAULT '',
    max_agents       INTEGER NOT NULL DEFAULT 0,
    approvals_json   TEXT NOT NULL DEFAULT '[]',
    keep_team        INTEGER NOT NULL DEFAULT 1,
    stall_minutes    INTEGER NOT NULL DEFAULT 20,
    spent_usd        REAL NOT NULL DEFAULT 0,
    spend_known      INTEGER NOT NULL DEFAULT 0,
    spend_scanned_at TEXT NOT NULL DEFAULT '',
    last_activity_at TEXT NOT NULL DEFAULT '',
    stall_nudges     INTEGER NOT NULL DEFAULT 0,
    report           TEXT NOT NULL DEFAULT '',
    idempotency_key  TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL,
    finished_at      TEXT NOT NULL DEFAULT '',
    spend_unpriced   INTEGER NOT NULL DEFAULT 0,
    activity_revision INTEGER NOT NULL DEFAULT 0,
    draft_revision   TEXT NOT NULL DEFAULT '',
    hours            REAL NOT NULL DEFAULT 0,
    lead_name        TEXT NOT NULL DEFAULT '',
    judge_name       TEXT NOT NULL DEFAULT ''
);

INSERT INTO missions_next (id,project_id,title,outcome,status,waiting_reason,lead_agent_id,judge_agent_id,created_by_agent,budget_usd,deadline_at,max_agents,approvals_json,keep_team,stall_minutes,spent_usd,spend_known,spend_scanned_at,last_activity_at,stall_nudges,report,idempotency_key,created_at,updated_at,finished_at,spend_unpriced,activity_revision)
SELECT id,project_id,title,outcome,status,waiting_reason,lead_agent_id,judge_agent_id,created_by_agent,budget_usd,deadline_at,max_agents,approvals_json,keep_team,stall_minutes,spent_usd,spend_known,spend_scanned_at,last_activity_at,stall_nudges,report,idempotency_key,created_at,updated_at,finished_at,spend_unpriced,activity_revision FROM missions;
DROP TABLE missions;
ALTER TABLE missions_next RENAME TO missions;
CREATE UNIQUE INDEX IF NOT EXISTS missions_idempotency
    ON missions(project_id, idempotency_key) WHERE idempotency_key != '';
CREATE INDEX IF NOT EXISTS missions_project_status ON missions(project_id, status, updated_at DESC);

CREATE UNIQUE INDEX missions_draft_revision ON missions(draft_revision) WHERE draft_revision != '';

-- Preserve every unconsumed plan, including its original creation time.
INSERT INTO missions(project_id,title,outcome,status,lead_agent_id,judge_agent_id,created_by_agent,
    budget_usd,max_agents,approvals_json,keep_team,created_at,updated_at,draft_revision,hours,lead_name,judge_name)
SELECT project_id,coalesce(nullif(trim(plan->>'$.plan.Title'),''),substr(plan->>'$.plan.Outcome',1,80)),
    plan->>'$.plan.Outcome','draft',plan->>'$.plan.LeadAgentID',plan->>'$.plan.JudgeAgentID',author,
    plan->>'$.plan.BudgetUSD',plan->>'$.plan.MaxAgents',coalesce(plan->>'$.plan.Approvals','[]'),plan->>'$.plan.KeepTeam',
    strftime('%Y-%m-%dT%H:%M:%SZ',created_at,'unixepoch'),strftime('%Y-%m-%dT%H:%M:%SZ',created_at,'unixepoch'),
    revision,plan->>'$.plan.Hours',plan->>'$.lead',plan->>'$.judge'
FROM mission_proposals;

INSERT INTO mission_checks(mission_id,position,statement,weight)
SELECT m.id,c.key+1,c.value->>'$.statement',coalesce(nullif(c.value->>'$.weight',0),1)
FROM mission_proposals p JOIN missions m ON m.draft_revision=p.revision,
     json_each(p.plan,'$.plan.Checks') c;

INSERT INTO mission_budgets(mission_id,budget_tokens,pace_amount,pace_unit,pace_window,hard_stop)
SELECT m.id,p.plan->>'$.plan.Budget.BudgetTokens',p.plan->>'$.plan.Budget.PaceAmount',
    coalesce(nullif(p.plan->>'$.plan.Budget.PaceUnit',''),'tokens'),
    coalesce(nullif(p.plan->>'$.plan.Budget.PaceWindow',''),'hour'),p.plan->>'$.plan.Budget.HardStop'
FROM mission_proposals p JOIN missions m ON m.draft_revision=p.revision;

DROP TABLE mission_proposals;
PRAGMA foreign_keys = ON;
