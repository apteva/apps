ALTER TABLE recordings ADD COLUMN level_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE recordings ADD COLUMN balanced_file_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE recordings ADD COLUMN level_retry_at INTEGER NOT NULL DEFAULT 0;

CREATE INDEX idx_recordings_level_queue ON recordings(project_id,level_retry_at,id)
 WHERE deleted_at='' AND storage_status='stored' AND storage_file_id>0
 AND format='wav' AND storage_format='mp3' AND channels=2 AND level_version=0;

CREATE TRIGGER recordings_remove_balanced AFTER UPDATE OF deleted_at ON recordings
 WHEN OLD.deleted_at='' AND NEW.deleted_at<>'' AND OLD.balanced_file_id>0 AND OLD.balanced_file_id<>OLD.storage_file_id
BEGIN
 INSERT OR IGNORE INTO recording_orphan_files(project_id,file_id) VALUES(OLD.project_id,OLD.balanced_file_id);
END;
