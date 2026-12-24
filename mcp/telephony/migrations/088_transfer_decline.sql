-- Who declined a ringing transfer. Adding a column with a constant default
-- rewrites no rows, so this is immediate whatever the size of the database.
ALTER TABLE call_transfers ADD COLUMN declined_json TEXT NOT NULL DEFAULT '[]';
-- Call lists are cached per read version, and a decline changes what a call
-- offers to advisers.
CREATE TRIGGER IF NOT EXISTS telephony_read_call_transfers_declined AFTER UPDATE OF declined_json ON call_transfers WHEN NEW.declined_json IS NOT OLD.declined_json BEGIN
 INSERT INTO telephony_read_versions(project_id,revision) SELECT NEW.project_id,1 ON CONFLICT(project_id) DO UPDATE SET revision=revision+1;
END;
