-- Admin access and Screen Sharing on dedicated Macs, and health alerts for
-- rented machines. Everything is off by default: existing pools, profiles and
-- tenants keep working as before.

-- Only pools marked admin_access may rent machines with administrator rights.
ALTER TABLE hosting_pools ADD COLUMN admin_access INTEGER NOT NULL DEFAULT 0;

-- Copied from the profile when the tenant is created. A later profile change
-- never changes what a running tenant has.
ALTER TABLE hosting_tenants ADD COLUMN customer_role TEXT NOT NULL DEFAULT 'standard';
ALTER TABLE hosting_tenants ADD COLUMN screen_sharing INTEGER NOT NULL DEFAULT 0;
-- A password was set through Hosting. The password itself is never stored.
ALTER TABLE hosting_tenants ADD COLUMN password_set INTEGER NOT NULL DEFAULT 0;
ALTER TABLE hosting_tenants ADD COLUMN reinstall_requested_at TEXT NOT NULL DEFAULT '';

-- Instances' public SSH as last seen: open, paused, off, or empty (none).
ALTER TABLE hosting_machines ADD COLUMN public_ssh TEXT NOT NULL DEFAULT '';
-- Set when the machine goes to a tenant with administrator rights, cleared
-- only by hosting_machine_wipe_confirm.
ALTER TABLE hosting_machines ADD COLUMN wipe_required INTEGER NOT NULL DEFAULT 0;
ALTER TABLE hosting_machines ADD COLUMN wipe_tenant_id TEXT NOT NULL DEFAULT '';
-- When that tenant was cut off: the reinstalled machine must be newer.
ALTER TABLE hosting_machines ADD COLUMN wipe_after TEXT NOT NULL DEFAULT '';
ALTER TABLE hosting_machines ADD COLUMN wipe_log_json TEXT NOT NULL DEFAULT '[]';

-- How long a rented machine has been offline, counting only the time
-- Instances could be asked.
ALTER TABLE hosting_machines ADD COLUMN offline_since TEXT NOT NULL DEFAULT '';
ALTER TABLE hosting_machines ADD COLUMN offline_checked_at TEXT NOT NULL DEFAULT '';
ALTER TABLE hosting_machines ADD COLUMN offline_seconds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE hosting_machines ADD COLUMN offline_alerted INTEGER NOT NULL DEFAULT 0;
-- Hosting's own login and sudo on a machine whose renter is an administrator.
ALTER TABLE hosting_machines ADD COLUMN mgmt_checked_at TEXT NOT NULL DEFAULT '';
ALTER TABLE hosting_machines ADD COLUMN mgmt_failures INTEGER NOT NULL DEFAULT 0;
ALTER TABLE hosting_machines ADD COLUMN mgmt_since TEXT NOT NULL DEFAULT '';
ALTER TABLE hosting_machines ADD COLUMN mgmt_alerted INTEGER NOT NULL DEFAULT 0;
