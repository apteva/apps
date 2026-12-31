ALTER TABLE envelopes ADD COLUMN append_certificate INTEGER NOT NULL DEFAULT 0;
ALTER TABLE envelopes ADD COLUMN separate_certificate INTEGER NOT NULL DEFAULT 1;
ALTER TABLE envelopes ADD COLUMN certificate_file_id INTEGER NOT NULL DEFAULT 0;
-- Preserve the delivery policy agreed to by recipients of earlier requests.
UPDATE envelopes SET append_certificate=1, separate_certificate=0 WHERE status IN ('sent','completed');
CREATE INDEX IF NOT EXISTS envelope_documents ON envelopes(project_id, docs_document_id);
