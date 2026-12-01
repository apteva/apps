-- SaaS v0.16.0 -- units charged to the wallet past a plan's included
-- allowance, one row per settled request (the reference makes a retried
-- settle count once). saas_account_included_usage sums them per period.
CREATE TABLE IF NOT EXISTS saas_overage_usage (
    project_id   TEXT NOT NULL,
    reference    TEXT NOT NULL,
    account_id   TEXT NOT NULL,
    meter_key    TEXT NOT NULL,
    period_start TEXT NOT NULL,
    quantity     INTEGER NOT NULL,
    amount       INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (project_id, reference)
);
CREATE INDEX IF NOT EXISTS idx_saas_overage_usage_period
    ON saas_overage_usage (project_id, account_id, meter_key, period_start);
