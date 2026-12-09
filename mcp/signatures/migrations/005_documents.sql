-- signatures v0.6 - envelopes know their document's text.
--
-- docs_document_id / docs_render_id link an envelope to the Docs app's
-- readable document for its source PDF (0 when Docs is not installed
-- or the link has not been made yet).
ALTER TABLE envelopes ADD COLUMN docs_document_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE envelopes ADD COLUMN docs_render_id INTEGER NOT NULL DEFAULT 0;

-- envelope_texts caches the text of a PDF read without Docs: one row
-- per envelope and file (original or signed copy).
CREATE TABLE IF NOT EXISTS envelope_texts (
    envelope_id  INTEGER NOT NULL REFERENCES envelopes(id) ON DELETE CASCADE,
    project_id   TEXT    NOT NULL,
    file_id      INTEGER NOT NULL,
    sha256       TEXT    NOT NULL DEFAULT '',
    page_count   INTEGER NOT NULL DEFAULT 0,
    pages_json   TEXT    NOT NULL DEFAULT '[]',
    text_status  TEXT    NOT NULL DEFAULT 'ok',
    text_error   TEXT    NOT NULL DEFAULT '',
    created_at   TEXT    NOT NULL,
    PRIMARY KEY (envelope_id, file_id)
);
