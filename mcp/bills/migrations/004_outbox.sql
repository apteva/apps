-- Money events (bill.payment_recorded, bill.adjusted, bill.paid) are written
-- here in the same transaction that records the money, then delivered by the
-- bills-outbox worker with acknowledgment. id is the stable event_id, so a
-- retried write or a republish never creates a second event.
CREATE TABLE bills_outbox (
  id           TEXT PRIMARY KEY,
  project_id   TEXT NOT NULL,
  topic        TEXT NOT NULL,
  payload      TEXT NOT NULL,
  attempts     INTEGER NOT NULL DEFAULT 0,
  last_error   TEXT,
  delivered_at TEXT,
  created_at   TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX ix_bills_outbox_pending ON bills_outbox(delivered_at, created_at);
