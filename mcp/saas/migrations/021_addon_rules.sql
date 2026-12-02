-- SaaS v0.18.0 -- rules past an add-on's allowance, quantity changes and
-- card add-ons billed by invoice.

-- Overage charged per add-on, for its monthly spending limit.
ALTER TABLE saas_overage_usage ADD COLUMN addon_key TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_saas_overage_usage_addon
    ON saas_overage_usage (project_id, account_id, addon_key, period_start);

-- One saas.usage.exhausted event per account, meter and period.
CREATE TABLE IF NOT EXISTS saas_usage_exhausted (
    project_id   TEXT NOT NULL,
    account_id   TEXT NOT NULL,
    meter_key    TEXT NOT NULL,
    period_start TEXT NOT NULL,
    created_at   TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (project_id, account_id, meter_key, period_start)
);

-- card_mode: subscription (an item on the account's subscription) or
-- invoice (no subscription: SaaS invoices each period and charges the saved
-- card). pending_json: a payment in flight for a quantity change or an
-- invoice-mode renewal ({kind, invoice_id, quantity, period_start, ...}).
ALTER TABLE saas_account_addons ADD COLUMN card_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE saas_account_addons ADD COLUMN pending_json TEXT NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS idx_saas_account_addons_account
    ON saas_account_addons (project_id, account_id, status);
