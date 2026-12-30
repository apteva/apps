ALTER TABLE inbound_routes ADD COLUMN ivr_paused INTEGER NOT NULL DEFAULT 0;
ALTER TABLE inbound_routes ADD COLUMN ivr_fallback_version TEXT NOT NULL DEFAULT '';
