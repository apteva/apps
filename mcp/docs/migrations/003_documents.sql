-- docs v0.5 - documents: the readable record of every PDF Docs knows.
--
-- A document is either a render of a template (kind 'rendered', one per
-- render) or an existing Storage PDF registered with docs_import_pdf
-- (kind 'imported'). Either way it keeps the PDF's text per page, so an
-- agent can read or search an agreement without opening the PDF.
CREATE TABLE documents (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  kind            TEXT    NOT NULL CHECK(kind IN ('rendered', 'imported')),
  title           TEXT    NOT NULL DEFAULT '',
  -- rendered documents point back at their render + template; 0 for imports.
  render_id       INTEGER NOT NULL DEFAULT 0,
  template_id     INTEGER NOT NULL DEFAULT 0,
  template_slug   TEXT    NOT NULL DEFAULT '',
  file_id         INTEGER NOT NULL,
  file_name       TEXT    NOT NULL DEFAULT '',
  folder          TEXT    NOT NULL DEFAULT '',
  sha256          TEXT    NOT NULL DEFAULT '',
  -- source_format + content: the merged template source (markdown or
  -- HTML) a rendered document was printed from. Empty for imports.
  source_format   TEXT    NOT NULL DEFAULT '',
  content         TEXT    NOT NULL DEFAULT '',
  page_count      INTEGER NOT NULL DEFAULT 0,
  -- pages_json: JSON array of page texts, page 1 first.
  pages_json      TEXT    NOT NULL DEFAULT '[]',
  -- text_status: 'ok', 'empty' (no text layer, e.g. a scan) or 'failed'.
  text_status     TEXT    NOT NULL DEFAULT 'ok',
  text_error      TEXT    NOT NULL DEFAULT '',
  -- fields_json: signature markers found in an HTML template
  -- ([{role, field_type, label, page, x, y, width, height, required}]),
  -- normalized page coordinates with a top-left origin.
  fields_json     TEXT    NOT NULL DEFAULT '[]',
  created_by      TEXT    NOT NULL DEFAULT '',
  created_at      DATETIME DEFAULT CURRENT_TIMESTAMP,
  updated_at      DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX idx_documents_file ON documents(file_id);
CREATE INDEX idx_documents_render ON documents(render_id);
CREATE INDEX idx_documents_recent ON documents(created_at);
