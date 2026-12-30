-- A rented phone is degraded (not billable) from the first failed check; the
-- alert follows after degraded_after_minutes. Both are stored, so a Hosting
-- restart neither restarts the delay nor sends an alert twice.
ALTER TABLE hosting_tenants ADD COLUMN degraded_since TEXT NOT NULL DEFAULT '';
ALTER TABLE hosting_tenants ADD COLUMN degraded_alerted INTEGER NOT NULL DEFAULT 0;
-- Tenants degraded before this version already had their alert.
UPDATE hosting_tenants SET degraded_since=updated_at, degraded_alerted=1 WHERE status='degraded';
