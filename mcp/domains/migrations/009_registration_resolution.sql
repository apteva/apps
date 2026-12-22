-- Keep the provider's rejection visible, and record who closed an unresolved purchase.
ALTER TABLE registration_intents ADD COLUMN provider_status INTEGER NOT NULL DEFAULT 0;
ALTER TABLE registration_intents ADD COLUMN provider_detail TEXT NOT NULL DEFAULT '';
ALTER TABLE registration_intents ADD COLUMN resolved_by TEXT NOT NULL DEFAULT '';
ALTER TABLE registration_intents ADD COLUMN resolved_at TEXT NOT NULL DEFAULT '';
ALTER TABLE registration_intents ADD COLUMN resolution_reference TEXT NOT NULL DEFAULT '';
ALTER TABLE registration_intents ADD COLUMN resolution_note TEXT NOT NULL DEFAULT '';
