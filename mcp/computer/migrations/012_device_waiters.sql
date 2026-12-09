-- Waiting list for busy Mobile phones: oldest live waiter gets the phone first.
CREATE TABLE IF NOT EXISTS computer_device_waiters (
 ticket TEXT PRIMARY KEY,
 device_id TEXT NOT NULL,
 project_id TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL,
 last_seen_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS computer_device_waiters_line ON computer_device_waiters(device_id, created_at, ticket);
