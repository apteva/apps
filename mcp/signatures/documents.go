package main

// Reading what an envelope's document says.
//
// The Docs app (optional) is the document store: it keeps every PDF's
// text per page, the template source of rendered documents and the
// positions of signature markers. An envelope links to its Docs
// document (docs_document_id). Without Docs, Signatures extracts the
// PDF's text itself and caches it in envelope_texts, so an agent can
// always read an agreement with signatures_envelopes_read.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// docsDocument mirrors the fields Signatures uses from Docs'
// docs_get_document / docs_import_pdf / docs_render results.
type docsDocument struct {
	ID         int64        `json:"id"`
	Kind       string       `json:"kind"`
	Title      string       `json:"title"`
	RenderID   int64        `json:"render_id"`
	FileID     int64        `json:"file_id"`
	SHA256     string       `json:"sha256"`
	PageCount  int          `json:"page_count"`
	TextStatus string       `json:"text_status"`
	TextError  string       `json:"text_error"`
	Fields     []docsMarker `json:"fields"`
}

type docsMarker struct {
	Role      int     `json:"role"`
	FieldType string  `json:"field_type"`
	Label     string  `json:"label"`
	Required  bool    `json:"required"`
	Page      int     `json:"page"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Width     float64 `json:"width"`
	Height    float64 `json:"height"`
}

type docsDocumentResult struct {
	Found    *bool        `json:"found"`
	Document docsDocument `json:"document"`
	Pages    []PageText   `json:"pages"`
	Note     string       `json:"note"`
	Created  bool         `json:"created"`
}

// PageText is one page of an envelope document's text.
type PageText struct {
	Page int    `json:"page"`
	Text string `json:"text"`
}

func callDocs(ctx *sdk.AppCtx, projectID, tool string, args map[string]any, out any) error {
	if ctx == nil || ctx.PlatformAPI() == nil {
		return errors.New("platform unavailable")
	}
	api := ctx.PlatformAPI()
	if projectID != "" {
		api = ctx.WithProject(projectID).PlatformAPI()
	}
	if err := api.CallAppResult("docs", tool, args, out); err != nil {
		return fmt.Errorf("docs.%s: %w", tool, err)
	}
	return nil
}

func setEnvelopeDocument(db *sql.DB, projectID string, envelopeID, documentID, renderID int64) error {
	_, err := db.Exec(`UPDATE envelopes SET docs_document_id = ?, docs_render_id = CASE WHEN ? > 0 THEN ? ELSE docs_render_id END
		WHERE id = ? AND project_id = ?`, documentID, renderID, renderID, envelopeID, projectID)
	return err
}

// linkEnvelopeDocument registers the envelope's source PDF with Docs
// (idempotent: Docs returns the existing document for a file it
// rendered or imported before) and stores the link. The document must
// describe the exact bytes the envelope was created from.
func linkEnvelopeDocument(ctx *sdk.AppCtx, env *Envelope, documentID int64) (*docsDocumentResult, error) {
	var res docsDocumentResult
	var err error
	if documentID > 0 {
		err = callDocs(ctx, env.ProjectID, "docs_get_document", map[string]any{"document_id": documentID}, &res)
	} else {
		err = callDocs(ctx, env.ProjectID, "docs_import_pdf", map[string]any{"file_id": env.SourceFileID, "title": env.Title}, &res)
	}
	if err != nil {
		return nil, err
	}
	if res.Found != nil && !*res.Found {
		return nil, fmt.Errorf("docs document %d not found", documentID)
	}
	if res.Document.ID == 0 {
		return nil, errors.New("docs returned no document")
	}
	if res.Document.FileID != env.SourceFileID || !strings.EqualFold(res.Document.SHA256, env.SourceSHA256) {
		return nil, fmt.Errorf("docs document %d is for file %d (sha256 %s), not this envelope's source PDF (file %d, sha256 %s)",
			res.Document.ID, res.Document.FileID, shortHash(res.Document.SHA256), env.SourceFileID, shortHash(env.SourceSHA256))
	}
	if err := setEnvelopeDocument(ctx.AppDB(), env.ProjectID, env.ID, res.Document.ID, res.Document.RenderID); err != nil {
		return nil, err
	}
	if env.DocsDocumentID != res.Document.ID {
		_ = addAudit(ctx.AppDB(), env.ID, env.ProjectID, 0, "document.linked", map[string]any{"docs_document_id": res.Document.ID, "kind": res.Document.Kind})
	}
	env.DocsDocumentID = res.Document.ID
	if res.Document.RenderID > 0 {
		env.DocsRenderID = res.Document.RenderID
	}
	return &res, nil
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// localEnvelopeText extracts (and caches) the text of one of the
// envelope's PDFs without Docs.
func localEnvelopeText(ctx *sdk.AppCtx, env *Envelope, fileID int64) ([]string, string, string, error) {
	db := ctx.AppDB()
	var pagesJSON, status, textErr string
	err := db.QueryRow(`SELECT pages_json, text_status, text_error FROM envelope_texts WHERE envelope_id = ? AND file_id = ? AND project_id = ?`,
		env.ID, fileID, env.ProjectID).Scan(&pagesJSON, &status, &textErr)
	if err == nil {
		var pages []string
		_ = json.Unmarshal([]byte(pagesJSON), &pages)
		return pages, status, textErr, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, "", "", err
	}
	_, body, err := storageDownload(ctx, fileID)
	if err != nil {
		return nil, "", "", err
	}
	pages, extractErr := extractPDFText(body)
	status = "ok"
	switch {
	case extractErr != nil:
		status, textErr, pages = "failed", extractErr.Error(), nil
	case strings.TrimSpace(strings.Join(pages, "")) == "":
		status, textErr = "empty", "the PDF has no text layer (for example a scan)"
	}
	if pages == nil {
		pages = []string{}
	}
	encoded, _ := json.Marshal(pages)
	_, err = db.Exec(`INSERT OR REPLACE INTO envelope_texts (envelope_id, project_id, file_id, sha256, page_count, pages_json, text_status, text_error, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, env.ID, env.ProjectID, fileID, bytesHash(body), len(pages), string(encoded), status, textErr, nowUTC())
	return pages, status, textErr, err
}

func pageTexts(pages []string, page int) []PageText {
	out := []PageText{}
	for i, text := range pages {
		if page > 0 && i+1 != page {
			continue
		}
		out = append(out, PageText{Page: i + 1, Text: text})
	}
	return out
}

func textNote(status, textErr string) string {
	switch status {
	case "empty":
		return "This PDF has no text layer (for example a scan), so its words cannot be read here."
	case "failed":
		return "Text could not be read from this PDF: " + textErr
	}
	return ""
}

func (a *App) toolEnvelopeRead(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	env, err := getEnvelopeRequired(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "envelope_id"))
	if err != nil {
		return nil, err
	}
	page := intArg(args, "page", 0)
	copyName := strings.ToLower(stringArg(args, "copy"))
	if copyName == "" {
		copyName = "original"
	}
	summary := map[string]any{
		"id": env.ID, "title": env.Title, "status": env.Status, "source_file_id": env.SourceFileID,
		"source_name": env.SourceName, "sent_at": env.SentAt, "completed_at": env.CompletedAt, "expires_at": env.ExpiresAt,
	}
	result := map[string]any{"envelope": summary, "copy": copyName}
	fileID := env.SourceFileID
	switch copyName {
	case "original":
	case "signed":
		if env.CompletedFileID == 0 {
			return nil, errors.New("this envelope has no signed copy yet; read copy=original")
		}
		fileID = env.CompletedFileID
	default:
		return nil, errors.New("copy must be original or signed")
	}

	if copyName == "original" {
		var res *docsDocumentResult
		var docsErr error
		if env.DocsDocumentID > 0 {
			res = &docsDocumentResult{}
			docsErr = callDocs(ctx, env.ProjectID, "docs_get_document", map[string]any{"document_id": env.DocsDocumentID, "page": page}, res)
			if docsErr == nil && res.Found != nil && !*res.Found {
				docsErr = fmt.Errorf("docs document %d not found", env.DocsDocumentID)
			}
		} else {
			res, docsErr = linkEnvelopeDocument(ctx, env, 0)
			if docsErr == nil && page > 0 {
				res.Pages = filterPages(res.Pages, page)
			}
		}
		if docsErr == nil {
			result["source"] = "docs"
			result["docs_document_id"] = res.Document.ID
			if res.Document.RenderID > 0 {
				result["docs_render_id"] = res.Document.RenderID
			}
			result["page_count"] = res.Document.PageCount
			result["pages"] = nonNilPageTexts(res.Pages)
			if res.Note != "" {
				result["note"] = res.Note
			}
			return result, nil
		}
		result["docs_unavailable"] = docsErr.Error()
	}

	pages, status, textErr, err := localEnvelopeText(ctx, env, fileID)
	if err != nil {
		return nil, err
	}
	result["source"] = "signatures"
	result["page_count"] = len(pages)
	result["pages"] = pageTexts(pages, page)
	if note := textNote(status, textErr); note != "" {
		result["note"] = note
	}
	return result, nil
}

func filterPages(pages []PageText, page int) []PageText {
	out := []PageText{}
	for _, p := range pages {
		if p.Page == page {
			out = append(out, p)
		}
	}
	return out
}

func nonNilPageTexts(p []PageText) []PageText {
	if p == nil {
		return []PageText{}
	}
	return p
}

func (a *App) toolEnvelopeLinkDocument(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	env, err := getEnvelopeRequired(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "envelope_id"))
	if err != nil {
		return nil, err
	}
	res, err := linkEnvelopeDocument(ctx, env, int64Arg(args, "document_id"))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"envelope_id": env.ID, "docs_document_id": res.Document.ID, "docs_render_id": env.DocsRenderID,
		"kind": res.Document.Kind, "page_count": res.Document.PageCount, "text_status": res.Document.TextStatus,
	}, nil
}
