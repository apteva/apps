ALTER TABLE workspaces ADD COLUMN source_path_count INTEGER NOT NULL DEFAULT 0;
UPDATE workspaces SET source_path_count = json_array_length(source_manifest_json)
 WHERE json_valid(source_manifest_json) AND json_type(source_manifest_json) = 'array';
