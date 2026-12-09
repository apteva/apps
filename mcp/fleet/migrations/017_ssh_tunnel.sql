-- fleet 017: connect an existing Apteva server through Fleet's own SSH
-- tunnel, and label who manages each tenant.
--
--   transport            url (default: base_url over the network) or
--                        ssh_tunnel (base_url empty; reached through SSH)
--   ssh_host/port/user   the tunnel-only account on the client server
--   ssh_key_enc          Fleet's private key for that account (sealed)
--   ssh_pending_key_enc  a replacement key during tenant_ssh_rotate_key
--   ssh_host_key         pinned SHA256 host key fingerprints, comma-separated
--   remote_port          the server's loopback API port (default 5280)
--   management           fleet_managed | client_server_managed_by_us |
--                        client_managed | '' (connected before 0.13.0)
--   client_ref           free text, e.g. a CRM or Billing customer reference

ALTER TABLE fleet_tenants ADD COLUMN transport TEXT NOT NULL DEFAULT 'url';
ALTER TABLE fleet_tenants ADD COLUMN ssh_host TEXT NOT NULL DEFAULT '';
ALTER TABLE fleet_tenants ADD COLUMN ssh_port INTEGER NOT NULL DEFAULT 0;
ALTER TABLE fleet_tenants ADD COLUMN ssh_user TEXT NOT NULL DEFAULT '';
ALTER TABLE fleet_tenants ADD COLUMN ssh_key_enc BLOB;
ALTER TABLE fleet_tenants ADD COLUMN ssh_pending_key_enc BLOB;
ALTER TABLE fleet_tenants ADD COLUMN ssh_host_key TEXT NOT NULL DEFAULT '';
ALTER TABLE fleet_tenants ADD COLUMN remote_port INTEGER NOT NULL DEFAULT 0;
ALTER TABLE fleet_tenants ADD COLUMN management TEXT NOT NULL DEFAULT '';
ALTER TABLE fleet_tenants ADD COLUMN client_ref TEXT NOT NULL DEFAULT '';

UPDATE fleet_tenants SET management='fleet_managed' WHERE kind='local';

-- One-use SSH registrations created by tenant_ssh_prepare and consumed by
-- tenant_connect. The private key never leaves Fleet.
CREATE TABLE IF NOT EXISTS fleet_ssh_registrations (
    id           TEXT PRIMARY KEY,
    ssh_host     TEXT NOT NULL,
    ssh_port     INTEGER NOT NULL,
    ssh_user     TEXT NOT NULL,
    remote_port  INTEGER NOT NULL,
    key_enc      BLOB NOT NULL,
    public_key   TEXT NOT NULL,
    created_by   TEXT NOT NULL DEFAULT '',
    created_at   DATETIME NOT NULL
);
