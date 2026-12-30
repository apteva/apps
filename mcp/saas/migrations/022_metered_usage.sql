-- SaaS v0.22.0 -- metered usage sources: charge the growth of a running
-- total to the account's allowance and wallet.
ALTER TABLE saas_usage_sources ADD COLUMN metered INTEGER NOT NULL DEFAULT 0;
ALTER TABLE saas_usage_sources ADD COLUMN count_only INTEGER NOT NULL DEFAULT 0;
ALTER TABLE saas_usage_sources ADD COLUMN meter_source_app TEXT NOT NULL DEFAULT '';
ALTER TABLE saas_usage_sources ADD COLUMN meter TEXT NOT NULL DEFAULT '';

-- One row per account and metered source. It is keyed by the source's app,
-- tool and meter rather than its id, so a plan change to another plan with
-- the same source goes on from the same total.
CREATE TABLE saas_metered_state (
  id               TEXT PRIMARY KEY,
  project_id       TEXT NOT NULL,
  account_id       TEXT NOT NULL,
  app_name         TEXT NOT NULL,
  tool_name        TEXT NOT NULL,
  meter_source_app TEXT NOT NULL,
  meter            TEXT NOT NULL,
  config_sig       TEXT NOT NULL DEFAULT '',
  last_total       INTEGER,                    -- last charged (or counted) total; NULL before the first reading
  observed_total   INTEGER,                    -- last total the source reported
  observed_at      TEXT NOT NULL DEFAULT '',
  needs_baseline   INTEGER NOT NULL DEFAULT 0, -- the next reading is a new starting point
  seq              INTEGER NOT NULL DEFAULT 0,
  count_period     TEXT NOT NULL DEFAULT '',   -- count-only: allowance period being simulated
  count_left       INTEGER NOT NULL DEFAULT 0, -- count-only: allowance left in it
  error_code       TEXT NOT NULL DEFAULT '',
  error            TEXT NOT NULL DEFAULT '',
  failure_count    INTEGER NOT NULL DEFAULT 0,
  inactive_since   TEXT NOT NULL DEFAULT '',
  closed_at        TEXT NOT NULL DEFAULT '',
  lease_owner      TEXT NOT NULL DEFAULT '',
  lease_until      TEXT NOT NULL DEFAULT '',
  created_at       TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  updated_at       TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  UNIQUE(project_id, account_id, app_name, tool_name, meter_source_app, meter)
);

-- The charge log. A row is written as pending before Credits is called and
-- becomes charged in the transaction that saves the new total, so a crash in
-- between is finished with the same request id.
CREATE TABLE saas_metered_charges (
  id                INTEGER PRIMARY KEY,
  project_id        TEXT NOT NULL,
  account_id        TEXT NOT NULL,
  state_id          TEXT NOT NULL,
  seq               INTEGER NOT NULL,
  status            TEXT NOT NULL,             -- pending, charged or counted
  plan_key          TEXT NOT NULL,
  meter_source_app  TEXT NOT NULL,
  meter             TEXT NOT NULL,
  from_total        INTEGER NOT NULL,
  to_total          INTEGER NOT NULL,
  quantity          INTEGER NOT NULL,
  included_quantity INTEGER NOT NULL DEFAULT 0,
  amount            INTEGER NOT NULL DEFAULT 0, -- price in wallet micro-units
  committed         INTEGER NOT NULL DEFAULT 0, -- taken from the wallet
  shortfall         INTEGER NOT NULL DEFAULT 0,
  admission_ref     TEXT NOT NULL DEFAULT '',
  created_at        TEXT NOT NULL,
  settled_at        TEXT NOT NULL DEFAULT '',
  UNIQUE(state_id, seq)
);
CREATE UNIQUE INDEX ux_saas_metered_pending ON saas_metered_charges(state_id) WHERE status='pending';
CREATE INDEX ix_saas_metered_charges_account ON saas_metered_charges(project_id, account_id, created_at);

-- One open row per account whose credit ran out: its plan actions and the
-- delayed ones (plan metadata credit_grace_minutes).
CREATE TABLE saas_credit_episodes (
  id                TEXT PRIMARY KEY,
  project_id        TEXT NOT NULL,
  account_id        TEXT NOT NULL,
  meter_source_app  TEXT NOT NULL,
  meter             TEXT NOT NULL,
  status            TEXT NOT NULL DEFAULT 'open',  -- open, restored or closed
  started_at        TEXT NOT NULL,
  exhausted_done_at TEXT NOT NULL DEFAULT '',
  grace_status      TEXT NOT NULL DEFAULT 'none',  -- none, waiting, running, done or cancelled
  grace_due_at      TEXT NOT NULL DEFAULT '',
  grace_claimed_at  TEXT NOT NULL DEFAULT '',
  restored_at       TEXT NOT NULL DEFAULT '',
  restored_done_at  TEXT NOT NULL DEFAULT '',
  attempts          INTEGER NOT NULL DEFAULT 0,
  next_attempt_at   TEXT NOT NULL DEFAULT '',
  last_error        TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX ux_saas_credit_open ON saas_credit_episodes(project_id, account_id) WHERE status='open';
CREATE INDEX ix_saas_credit_status ON saas_credit_episodes(project_id, status);
