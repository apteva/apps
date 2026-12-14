-- Keep outbound provisioning separate from the carrier state used to restore SIP.
ALTER TABLE inbound_routes ADD COLUMN outbound_application_id TEXT NOT NULL DEFAULT '';

-- Claim creation before crossing the network. A lost create response must
-- be reconciled by application name before another create is allowed.
CREATE TABLE telnyx_forward_provisioning (
    route_id TEXT PRIMARY KEY REFERENCES inbound_routes(id) ON DELETE CASCADE,
    application_name TEXT NOT NULL,
    profile_id TEXT NOT NULL
);
