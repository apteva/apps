-- Delivery events look recipients up by messaging_id; without this every
-- event scanned the whole table.
CREATE INDEX IF NOT EXISTS ix_camp_recip_messaging
  ON campaign_recipients(messaging_id) WHERE messaging_id IS NOT NULL;

-- Rows claimed by a tick. Used to recover them after a restart and to decide
-- whether an unmatched delivery event may belong to a send in progress.
CREATE INDEX IF NOT EXISTS ix_camp_recip_sending
  ON campaign_recipients(project_id) WHERE status = 'sending';

-- Delivery events that arrived before their send was recorded.
CREATE TABLE IF NOT EXISTS campaign_early_events (
  id           INTEGER PRIMARY KEY,
  project_id   TEXT    NOT NULL,
  messaging_id INTEGER NOT NULL,
  kind         TEXT    NOT NULL,
  occurred_at  TEXT,
  reason       TEXT,
  created_at   TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS ix_camp_early_events
  ON campaign_early_events(project_id, messaging_id);

-- Set when an operator resumes a campaign the bounce guard paused, so the
-- guard does not pause it again on the next tick.
ALTER TABLE campaigns ADD COLUMN bounce_guard_off INTEGER NOT NULL DEFAULT 0;
