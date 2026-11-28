-- Lead sync: submissions pulled from provider lead forms (Meta instant
-- forms, Google lead-form assets), stored once per project with ad
-- attribution, and optionally pushed into CRM.

-- One row per lead form a project syncs. A provider form is synced by at
-- most one project at a time, so a shared ad account never shows one
-- project's leads in another.
CREATE TABLE IF NOT EXISTS lead_sync_forms (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id TEXT NOT NULL,
    ad_account_id INTEGER NOT NULL,
    platform TEXT NOT NULL,
    native_form_id TEXT NOT NULL,
    form_resource_id INTEGER NOT NULL DEFAULT 0,
    form_name TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 1,
    cursor_at TEXT NOT NULL,
    last_poll_at TEXT,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, ad_account_id, native_form_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_lead_sync_forms_owner
    ON lead_sync_forms(platform, native_form_id) WHERE enabled = 1;

CREATE TABLE IF NOT EXISTS leads (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id TEXT NOT NULL,
    ad_account_id INTEGER NOT NULL,
    platform TEXT NOT NULL,
    provider_lead_id TEXT NOT NULL,
    native_form_id TEXT NOT NULL,
    form_resource_id INTEGER NOT NULL DEFAULT 0,
    form_name TEXT NOT NULL DEFAULT '',
    campaign_id TEXT NOT NULL DEFAULT '',
    campaign_name TEXT NOT NULL DEFAULT '',
    adset_id TEXT NOT NULL DEFAULT '',
    adset_name TEXT NOT NULL DEFAULT '',
    ad_id TEXT NOT NULL DEFAULT '',
    ad_name TEXT NOT NULL DEFAULT '',
    submitted_at TEXT NOT NULL,
    answers_json TEXT NOT NULL DEFAULT '[]',
    consent_json TEXT NOT NULL DEFAULT '[]',
    full_name TEXT NOT NULL DEFAULT '',
    email TEXT NOT NULL DEFAULT '',
    phone TEXT NOT NULL DEFAULT '',
    click_id TEXT NOT NULL DEFAULT '',
    is_test INTEGER NOT NULL DEFAULT 0,
    -- new: stored, no CRM push; synced: in CRM; sync_failed: retried later
    status TEXT NOT NULL DEFAULT 'new',
    crm_contact_id INTEGER,
    crm_opportunity_id INTEGER,
    crm_note_logged INTEGER NOT NULL DEFAULT 0,
    crm_attempts INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(project_id, platform, provider_lead_id)
);
CREATE INDEX IF NOT EXISTS idx_leads_account ON leads(project_id, ad_account_id, submitted_at);
CREATE INDEX IF NOT EXISTS idx_leads_status ON leads(project_id, status);
