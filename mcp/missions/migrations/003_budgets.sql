-- Budgets as targets the team works with: a total in tokens, a pace per hour
-- or day, and what the team has used, per agent and per hour.
CREATE TABLE mission_budgets (
    mission_id     INTEGER PRIMARY KEY REFERENCES missions(id) ON DELETE CASCADE,
    budget_tokens  INTEGER NOT NULL DEFAULT 0,
    pace_amount    REAL    NOT NULL DEFAULT 0,
    pace_unit      TEXT    NOT NULL DEFAULT 'tokens',
    pace_window    TEXT    NOT NULL DEFAULT 'hour',
    hard_stop      INTEGER NOT NULL DEFAULT 0,
    tokens_used    INTEGER NOT NULL DEFAULT 0,
    tokens_cached  INTEGER NOT NULL DEFAULT 0,
    marks          INTEGER NOT NULL DEFAULT 0,
    pace_notified  TEXT    NOT NULL DEFAULT ''
);

CREATE TABLE mission_usage (
    mission_id INTEGER NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    agent_id   INTEGER NOT NULL,
    tokens     INTEGER NOT NULL DEFAULT 0,
    cached     INTEGER NOT NULL DEFAULT 0,
    cost_usd   REAL    NOT NULL DEFAULT 0,
    calls      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (mission_id, agent_id)
);

CREATE TABLE mission_usage_hours (
    mission_id INTEGER NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    hour       TEXT    NOT NULL,
    tokens     INTEGER NOT NULL DEFAULT 0,
    cost_usd   REAL    NOT NULL DEFAULT 0,
    PRIMARY KEY (mission_id, hour)
);
