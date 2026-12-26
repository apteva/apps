-- Analytics v0.22 — capture that cannot be blocked, bounded bookkeeping.

-- Why an accepted bus event could not be recorded. Such a row is set aside
-- (processed_at is set) so the events behind it keep flowing; saving the
-- topic's spec again retries it while the inbox still holds it.
ALTER TABLE capture_inbox ADD COLUMN error TEXT NOT NULL DEFAULT '';
CREATE INDEX ix_capture_failed ON capture_inbox(received_at) WHERE error!='';

-- Events an operator brought back from the archive stay out of it.
CREATE TABLE restored_events (event_id INTEGER PRIMARY KEY, restored_at INTEGER NOT NULL);

-- Website and bus receipts only guard short retry windows and can expire.
-- Receipts from analytics_track and history loads are kept: callers rely on
-- them to repeat a delivery at any time.
ALTER TABLE ingest_receipts ADD COLUMN source TEXT NOT NULL DEFAULT '';
UPDATE ingest_receipts SET source=COALESCE((SELECT e.source FROM events e WHERE e.id=ingest_receipts.event_id),'')
 WHERE delivery_id NOT LIKE 'history:%';
CREATE INDEX ix_receipts_expiring ON ingest_receipts(created_at,event_id) WHERE source IN ('web','bus');

-- Captured-event count on the Capture tab, and latest revision per FX rate.
CREATE INDEX ix_events_bus_project ON events(project_id) WHERE source='bus';
CREATE INDEX ix_fx_revisions_rate ON fx_rate_revisions(rate_id,id);
