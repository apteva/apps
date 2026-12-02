-- SaaS v0.17.0 -- add-ons an account buys on top of its plan.
--
-- saas_addons defines what an add-on sells: a monthly fee (Catalog price,
-- per unit of quantity), an included allowance, features and limits. Its
-- meters and actions live in saas_plan_meters / saas_plan_actions under
-- plan_key 'addon:<key>' (':' never appears in a plan key).
CREATE TABLE IF NOT EXISTS saas_addons (
    project_id            TEXT NOT NULL,
    key                   TEXT NOT NULL,
    name                  TEXT NOT NULL,
    description           TEXT NOT NULL DEFAULT '',
    category              TEXT NOT NULL DEFAULT '',
    catalog_price_id      INTEGER,
    credits_unit          TEXT NOT NULL DEFAULT 'usd',
    quantity_min          INTEGER NOT NULL DEFAULT 1,
    quantity_max          INTEGER NOT NULL DEFAULT 1,
    included_usage_json   TEXT NOT NULL DEFAULT '[]',
    features_json         TEXT NOT NULL DEFAULT '[]',
    limits_json           TEXT NOT NULL DEFAULT '{}',
    plans_json            TEXT NOT NULL DEFAULT '[]',
    overage_default_json  TEXT NOT NULL DEFAULT '{}',
    metadata_json         TEXT NOT NULL DEFAULT '{}',
    status                TEXT NOT NULL DEFAULT 'active',
    created_at            TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at            TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (project_id, key)
);

-- One row per add-on per account; buying it again after removal reuses the
-- row (and its metadata). status: provisioning, awaiting_payment, active,
-- failed, cancelling, grace, removed.
CREATE TABLE IF NOT EXISTS saas_account_addons (
    project_id              TEXT NOT NULL,
    id                      TEXT NOT NULL,
    account_id              TEXT NOT NULL,
    addon_key               TEXT NOT NULL,
    quantity                INTEGER NOT NULL DEFAULT 1,
    status                  TEXT NOT NULL,
    source                  TEXT NOT NULL DEFAULT 'purchase',
    payment                 TEXT NOT NULL DEFAULT 'free',
    unit_amount_cents       INTEGER NOT NULL DEFAULT 0,
    currency                TEXT NOT NULL DEFAULT '',
    args_json               TEXT NOT NULL DEFAULT '{}',
    settings_json           TEXT NOT NULL DEFAULT '{}',
    metadata_json           TEXT NOT NULL DEFAULT '{}',
    idempotency_key         TEXT NOT NULL DEFAULT '',
    activation_seq          INTEGER NOT NULL DEFAULT 0,
    -- charge_attempts makes each wallet hold reference new: Credits returns
    -- the same (released) hold for a reused reference.
    charge_attempts         INTEGER NOT NULL DEFAULT 0,
    period_start            TEXT NOT NULL DEFAULT '',
    period_end              TEXT NOT NULL DEFAULT '',
    cancel_at               TEXT NOT NULL DEFAULT '',
    grace_until             TEXT NOT NULL DEFAULT '',
    subscription_change_id  INTEGER,
    invoice_id              INTEGER,
    payment_link_json       TEXT NOT NULL DEFAULT '{}',
    last_error              TEXT NOT NULL DEFAULT '',
    activated_at            TEXT NOT NULL DEFAULT '',
    cancelled_at            TEXT NOT NULL DEFAULT '',
    removed_at              TEXT NOT NULL DEFAULT '',
    created_at              TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at              TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (project_id, id),
    UNIQUE (project_id, account_id, addon_key)
);
CREATE INDEX IF NOT EXISTS idx_saas_account_addons_status
    ON saas_account_addons (project_id, status);
CREATE INDEX IF NOT EXISTS idx_saas_account_addons_invoice
    ON saas_account_addons (project_id, invoice_id);
