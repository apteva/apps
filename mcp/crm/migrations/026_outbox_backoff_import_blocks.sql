-- One undeliverable event must not hold back every other project. A row the
-- gateway permanently rejects is parked; a transient failure delays only its
-- own project until next_attempt_at.
ALTER TABLE crm_event_outbox ADD COLUMN next_attempt_at TEXT;
ALTER TABLE crm_event_outbox ADD COLUMN parked_at TEXT;
DROP INDEX ix_crm_outbox_pending;
CREATE INDEX ix_crm_outbox_pending ON crm_event_outbox(id,project_id) WHERE delivered_at IS NULL AND parked_at IS NULL;
CREATE INDEX ix_crm_outbox_waiting ON crm_event_outbox(next_attempt_at,project_id) WHERE delivered_at IS NULL AND parked_at IS NULL AND next_attempt_at IS NOT NULL;
CREATE INDEX ix_crm_outbox_delivered ON crm_event_outbox(delivered_at) WHERE delivered_at IS NOT NULL;
CREATE INDEX ix_crm_outbox_parked ON crm_event_outbox(parked_at) WHERE parked_at IS NOT NULL;

-- An unsubscribe or bounce that came from an import is CRM's own fact until
-- Messaging holds it too. import_block_synced_at says when Messaging accepted
-- it; from then on Messaging's suppression list decides.
ALTER TABLE contact_channel_delivery_state ADD COLUMN import_block TEXT;
ALTER TABLE contact_channel_delivery_state ADD COLUMN import_block_synced_at TEXT;
UPDATE contact_channel_delivery_state
 SET import_block=status,
     import_block_synced_at=CASE WHEN suppressed=1 THEN COALESCE(suppression_checked_at,CURRENT_TIMESTAMP) END
 WHERE delivery_evidence IS NULL AND status IN ('unsubscribed','hard_bounced')
   AND status_reason IN ('unsubscribe (Mailchimp import)','hard-bounce (cleaned in Mailchimp)');
CREATE INDEX ix_channel_delivery_import_block ON contact_channel_delivery_state(project_id)
 WHERE import_block IS NOT NULL AND import_block_synced_at IS NULL;

-- Merges used to leave the imported-record links on the merged contact.
UPDATE OR IGNORE crm_external_refs
 SET local_id=(SELECT m.winner_id FROM contact_merges m WHERE m.project_id=crm_external_refs.project_id AND m.loser_id=crm_external_refs.local_id ORDER BY m.id DESC LIMIT 1)
 WHERE entity='contact' AND EXISTS(SELECT 1 FROM contact_merges m JOIN contacts c ON c.id=m.loser_id AND c.status='merged'
   WHERE m.project_id=crm_external_refs.project_id AND m.loser_id=crm_external_refs.local_id);

-- Retention scans for the duplicate-protection tables.
CREATE INDEX ix_crm_processed_events_at ON crm_processed_messaging_events(processed_at);

-- One-off repairs that need Go code: where each one got to.
CREATE TABLE crm_cleanups (
  name       TEXT PRIMARY KEY,
  last_id    INTEGER NOT NULL DEFAULT 0,
  done       INTEGER NOT NULL DEFAULT 0,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
