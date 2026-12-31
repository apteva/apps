-- Snapshot failures once at upgrade. New imports already use the new reader.
CREATE TABLE document_retries (
    document_id INTEGER PRIMARY KEY,
    attempts INTEGER NOT NULL DEFAULT 0
);
INSERT INTO document_retries(document_id)
SELECT id FROM documents WHERE text_status = 'failed';
