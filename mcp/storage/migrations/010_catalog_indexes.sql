-- Deleting a file first checks that no other row still references its
-- object. Without this index that check scanned the whole files table.
-- The expression must stay identical to objectKeySQL in persistence.go.
CREATE INDEX ix_files_object_key ON files(
  COALESCE(NULLIF(object_key,''),(CASE WHEN length(sha256)>=2 THEN substr(sha256,1,2) ELSE '00' END)||'/'||storage_key)
);

-- Folder summaries read every descendant. Covering the summary columns keeps
-- them inside the index; the leading columns still serve ordered listings.
CREATE INDEX ix_files_folder_summary ON files(project_id, folder, name, id, size_bytes, created_at, updated_at) WHERE deleted_at IS NULL;
DROP INDEX ix_files_listing;

-- The checksum scan looks for a handful of rows among all files.
CREATE INDEX ix_files_unverified ON files(id)
  WHERE deleted_at IS NULL AND (sha256 IS NULL OR sha256='' OR checksum_status IN ('pending','failed'));
