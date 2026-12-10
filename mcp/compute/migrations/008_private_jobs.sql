ALTER TABLE compute_jobs ADD COLUMN private INTEGER NOT NULL DEFAULT 0;
-- Reject private text even when an older Compute release opens this database after a rollback.
CREATE TRIGGER compute_private_insert BEFORE INSERT ON compute_invocations
WHEN (NEW.input_json!='' OR NEW.result_json!='') AND (SELECT private FROM compute_jobs WHERE id=NEW.job_id)=1
BEGIN
  SELECT RAISE(ABORT, 'private job text cannot be stored');
END;
CREATE TRIGGER compute_private_update BEFORE UPDATE OF input_json, result_json ON compute_invocations
WHEN (NEW.input_json!='' OR NEW.result_json!='') AND (SELECT private FROM compute_jobs WHERE id=NEW.job_id)=1
BEGIN
  SELECT RAISE(ABORT, 'private job text cannot be stored');
END;
