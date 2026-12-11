-- Forwarding to outside numbers.

-- Project rules every forward passes before a paid call is placed.
CREATE TABLE IF NOT EXISTS forwarding_rules (
    project_id TEXT PRIMARY KEY,
    allowed_country_codes TEXT NOT NULL DEFAULT '[]',  -- calling codes, e.g. ["33","32"]; empty: the countries of the project's own numbers
    block_premium INTEGER NOT NULL DEFAULT 1,
    updated_at TEXT NOT NULL
);

-- Projects that already forward to outside numbers keep forwarding to any
-- country; new projects start with the countries of their own numbers.
INSERT OR IGNORE INTO forwarding_rules(project_id,allowed_country_codes,block_premium,updated_at)
SELECT DISTINCT project_id,'["*"]',1,strftime('%Y-%m-%dT%H:%M:%fZ','now') FROM routing_destinations WHERE kind='pstn';

-- An outside leg belongs to a ring offer or to a transfer.
ALTER TABLE call_legs ADD COLUMN transfer_id TEXT NOT NULL DEFAULT '';
-- The number the outside phone was shown, and when the person there pressed
-- the accept key (only set when the destination asks for one).
ALTER TABLE call_legs ADD COLUMN shown_number TEXT NOT NULL DEFAULT '';
ALTER TABLE call_legs ADD COLUMN accepted_at TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_call_legs_destination ON call_legs(project_id, destination_id) WHERE status IN ('placing','ringing','connected');
CREATE INDEX IF NOT EXISTS idx_call_legs_transfer ON call_legs(transfer_id) WHERE transfer_id<>'';
-- Usage per outside number over a period.
CREATE INDEX IF NOT EXISTS idx_call_legs_started ON call_legs(project_id, started_at);

-- A queue step can ring an outside number once after a set wait. forwarded_at
-- is when that number rang; forward_attempts counts the rounds that tried.
ALTER TABLE call_queue_entries ADD COLUMN forwarded_at TEXT NOT NULL DEFAULT '';
ALTER TABLE call_queue_entries ADD COLUMN forward_attempts INTEGER NOT NULL DEFAULT 0;

-- An outside number can be the target of a transfer.
ALTER TABLE call_transfers ADD COLUMN leg_id TEXT NOT NULL DEFAULT '';
