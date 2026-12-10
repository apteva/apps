PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS missions (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id       TEXT NOT NULL,
    title            TEXT NOT NULL,
    outcome          TEXT NOT NULL,
    status           TEXT NOT NULL DEFAULT 'running'
                     CHECK (status IN ('running','paused','waiting','done','failed','cancelled')),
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
    finished_at      TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS missions_idempotency
    ON missions(project_id, idempotency_key) WHERE idempotency_key != '';
CREATE INDEX IF NOT EXISTS missions_project_status ON missions(project_id, status, updated_at DESC);

CREATE TABLE IF NOT EXISTS mission_checks (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    mission_id    INTEGER NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    position      INTEGER NOT NULL,
    statement     TEXT NOT NULL,
    weight        REAL NOT NULL DEFAULT 1,
    percent       INTEGER NOT NULL DEFAULT 0 CHECK (percent BETWEEN 0 AND 100),
    reason        TEXT NOT NULL DEFAULT '',
    judged_by     INTEGER NOT NULL DEFAULT 0,
    judged_by_operator INTEGER NOT NULL DEFAULT 0,
    judged_at     TEXT NOT NULL DEFAULT '',
    UNIQUE (mission_id, position)
);

CREATE TABLE IF NOT EXISTS mission_evidence (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    mission_id  INTEGER NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    check_id    INTEGER NOT NULL REFERENCES mission_checks(id) ON DELETE CASCADE,
    agent_id    INTEGER NOT NULL DEFAULT 0,
    body        TEXT NOT NULL,
    created_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS mission_evidence_check ON mission_evidence(check_id, id);

CREATE TABLE IF NOT EXISTS mission_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    mission_id  INTEGER NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL,
    agent_id    INTEGER NOT NULL DEFAULT 0,
    body        TEXT NOT NULL DEFAULT '',
    percent     INTEGER NOT NULL DEFAULT 0,
    spent_usd   REAL NOT NULL DEFAULT 0,
    open        INTEGER NOT NULL DEFAULT 0,
    created_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS mission_events_mission ON mission_events(mission_id, id);
