-- Retain the recovery obligation across disconnects, lease expiry and runner restarts.
CREATE TABLE IF NOT EXISTS mobile_test_seeds (
 device_id TEXT PRIMARY KEY,
 seed_id TEXT NOT NULL,
 complete INTEGER NOT NULL DEFAULT 0
);
