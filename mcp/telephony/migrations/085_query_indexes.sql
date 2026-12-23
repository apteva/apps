-- Work that is waiting is a handful of rows among all past calls. These let the
-- once-a-second checks read only that work.
CREATE INDEX IF NOT EXISTS idx_routing_outcome_marks_due ON routing_outcome_marks(id) WHERE published=0;
CREATE INDEX IF NOT EXISTS idx_routing_decisions_delivery ON routing_decisions(project_id,created_at,id)
 WHERE applied=0 AND status NOT IN ('pending','running');

-- Deleting a call cascades here; both older indexes start with project_id.
CREATE INDEX IF NOT EXISTS idx_hangup_audit_call ON telephony_hangup_audit(call_id);
CREATE INDEX IF NOT EXISTS idx_ai_context_lookups_call_id ON ai_context_lookups(call_id);

-- The call log and its search read this instead of the calls themselves.
CREATE INDEX IF NOT EXISTS idx_calls_log ON calls(project_id,placed_at DESC,id DESC,direction,status,answered_at,media_connected_at,ingress_path,from_number,to_number,routing_destination_id);

-- Housekeeping leaves a call alone while it has a recording. When the last one
-- goes, the call is due again as if it never had one.
CREATE TRIGGER recordings_release_call_removed AFTER UPDATE OF deleted_at ON recordings WHEN NEW.deleted_at<>'' AND OLD.deleted_at='' BEGIN
 UPDATE calls SET housekeeping_after=COALESCE(CAST(strftime('%s',ended_at) AS INTEGER)+2592000,0) WHERE id=NEW.call_id AND ended_at<>''
  AND NOT EXISTS(SELECT 1 FROM recordings r WHERE r.call_id=NEW.call_id AND r.deleted_at='');
END;
CREATE TRIGGER recordings_release_call_deleted AFTER DELETE ON recordings WHEN OLD.deleted_at='' BEGIN
 UPDATE calls SET housekeeping_after=COALESCE(CAST(strftime('%s',ended_at) AS INTEGER)+2592000,0) WHERE id=OLD.call_id AND ended_at<>''
  AND NOT EXISTS(SELECT 1 FROM recordings r WHERE r.call_id=OLD.call_id AND r.deleted_at='');
END;
