# Documents v0.5.1

The built-in PDF reader supports ASCII85, including ASCII85 followed by Flate. It counts pages before decoding text. When the reader fails or finds no text, Documents tries Poppler’s `pdftotext` if available on the sidecar’s PATH. The fallback uses stdin and stdout, with a 15-second timeout and a 16 MiB text limit. Both readers enforce the 300-page limit. Neither performs OCR.

## Recovery

Upgrading to v0.5.1 queues documents whose text status was `failed`. Each minute the worker processes up to five documents per install. Storage or checksum errors get up to three attempts. A PDF that still fails extraction keeps its error for inspection.

To retry one document, call `docs_reindex_document` with `{"document_id": 1}`. The caller needs both `docs.read` and `docs.write` for that document. The tool checks the original SHA-256 digest and updates only the page count, page text, extraction status and error. The original PDF, signature markers and render history stay intact. Successful extraction returns `text_status: ok`.

Use `docs_get_document` to read the pages and `docs_list_documents` with a query to verify the matching page.
