package main

// Documents: the readable record of every PDF Docs knows about — each
// render of a template, plus existing Storage PDFs registered with
// docs_import_pdf. A document keeps the PDF's text per page (and, for
// renders, the merged template source and signature-marker positions),
// so agents and other apps (Signatures) can read and search agreements
// without opening a PDF.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	sdk "github.com/apteva/app-sdk"
)

type Document struct {
	ID           int64       `json:"id"`
	Kind         string      `json:"kind"`
	Title        string      `json:"title"`
	RenderID     int64       `json:"render_id,omitempty"`
	TemplateID   int64       `json:"template_id,omitempty"`
	TemplateSlug string      `json:"template_slug,omitempty"`
	FileID       int64       `json:"file_id"`
	FileName     string      `json:"file_name"`
	Folder       string      `json:"folder,omitempty"`
	SHA256       string      `json:"sha256"`
	SourceFormat string      `json:"source_format,omitempty"`
	Content      string      `json:"content,omitempty"`
	PageCount    int         `json:"page_count"`
	Pages        []string    `json:"-"`
	TextStatus   string      `json:"text_status"`
	TextError    string      `json:"text_error,omitempty"`
	Fields       []SignField `json:"fields"`
	CreatedBy    string      `json:"created_by,omitempty"`
	CreatedAt    string      `json:"created_at"`
	UpdatedAt    string      `json:"updated_at"`
}

// DocumentPage is one page of a document's text as returned to callers.
type DocumentPage struct {
	Page int    `json:"page"`
	Text string `json:"text"`
}

const documentColumns = `id, kind, title, render_id, template_id, template_slug, file_id,
	file_name, folder, sha256, source_format, content, page_count, pages_json,
	text_status, text_error, fields_json, created_by, created_at, updated_at`

func scanDocument(s scanner) (*Document, error) {
	var d Document
	var pages, fields string
	if err := s.Scan(&d.ID, &d.Kind, &d.Title, &d.RenderID, &d.TemplateID, &d.TemplateSlug, &d.FileID,
		&d.FileName, &d.Folder, &d.SHA256, &d.SourceFormat, &d.Content, &d.PageCount, &pages,
		&d.TextStatus, &d.TextError, &fields, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(pages), &d.Pages)
	_ = json.Unmarshal([]byte(fields), &d.Fields)
	if d.Fields == nil {
		d.Fields = []SignField{}
	}
	return &d, nil
}

func getDocumentWhere(db *sql.DB, where string, arg any) (*Document, error) {
	d, err := scanDocument(db.QueryRow(`SELECT `+documentColumns+` FROM documents WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return d, err
}

func insertDocument(db *sql.DB, d *Document) (int64, error) {
	if d.FileID <= 0 {
		return 0, errors.New("document file_id required")
	}
	if d.Kind != "rendered" && d.Kind != "imported" {
		return 0, fmt.Errorf("unknown document kind %q", d.Kind)
	}
	pages, _ := json.Marshal(nonNilPages(d.Pages))
	if d.Fields == nil {
		d.Fields = []SignField{}
	}
	fields, _ := json.Marshal(d.Fields)
	res, err := db.Exec(`INSERT INTO documents (kind, title, render_id, template_id, template_slug,
		file_id, file_name, folder, sha256, source_format, content, page_count, pages_json,
		text_status, text_error, fields_json, created_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.Kind, d.Title, d.RenderID, d.TemplateID, d.TemplateSlug, d.FileID, d.FileName, d.Folder,
		d.SHA256, d.SourceFormat, d.Content, d.PageCount, string(pages), d.TextStatus, d.TextError,
		string(fields), d.CreatedBy)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func nonNilPages(p []string) []string {
	if p == nil {
		return []string{}
	}
	return p
}

// applyPDFText fills a document's page text from the PDF bytes.
func applyPDFText(d *Document, body []byte) {
	pages, count, err := readPDFText(body)
	switch {
	case err != nil:
		d.Pages, d.TextStatus, d.TextError = nil, "failed", err.Error()
	case strings.TrimSpace(strings.Join(pages, "")) == "":
		d.Pages, d.TextStatus = pages, "empty"
		d.TextError = "the PDF has no text layer (for example a scan)"
	default:
		d.Pages, d.TextStatus, d.TextError = pages, "ok", ""
	}
	d.PageCount = count
}

func sha256Hex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// ─── storage ─────────────────────────────────────────────────────────

type storageFile struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Folder        string `json:"folder"`
	ContentType   string `json:"content_type"`
	ContentBase64 string `json:"content_base64"`
}

func downloadStoragePDF(app *sdk.AppCtx, fileID int64) (*storageFile, []byte, error) {
	if app == nil || app.PlatformAPI() == nil {
		return nil, nil, errors.New("docs: no platform client; cannot reach storage")
	}
	var out storageFile
	if err := app.PlatformAPI().CallAppResult("storage", "files_get_content", map[string]any{"id": fileID}, &out); err != nil {
		return nil, nil, fmt.Errorf("storage.files_get_content: %w", err)
	}
	body, err := base64.StdEncoding.DecodeString(out.ContentBase64)
	if err != nil {
		return nil, nil, fmt.Errorf("decode storage content: %w", err)
	}
	if len(body) < 5 || string(body[:5]) != "%PDF-" {
		return nil, nil, fmt.Errorf("storage file %d is not a PDF", fileID)
	}
	if out.Folder == "" {
		// files_get_content omits the folder; files_get has it.
		var meta struct {
			File struct {
				Folder string `json:"folder"`
			} `json:"file"`
		}
		if err := app.PlatformAPI().CallAppResult("storage", "files_get", map[string]any{"id": fileID}, &meta); err == nil {
			out.Folder = meta.File.Folder
		}
	}
	return &out, body, nil
}

// ─── document builders ───────────────────────────────────────────────

// recordRenderedDocument stores the document for a fresh render. The
// PDF bytes are in hand, so no Storage round trip is needed.
func recordRenderedDocument(db *sql.DB, t *Template, r *Render, data map[string]any, merged string, body []byte, sha string, fields []SignField) (*Document, error) {
	d := &Document{
		Kind: "rendered", Title: documentTitleFor(data, t.Name), RenderID: r.ID,
		TemplateID: t.ID, TemplateSlug: t.Slug, FileName: r.OutputName, Folder: r.OutputFolder,
		SHA256: sha, SourceFormat: t.SourceFormat, Content: merged, Fields: fields, CreatedBy: r.RenderedBy,
	}
	d.FileID, _ = strconv.ParseInt(r.OutputFileID, 10, 64)
	if d.SHA256 == "" {
		d.SHA256 = sha256Hex(body)
	}
	applyPDFText(d, body)
	id, err := insertDocument(db, d)
	if err != nil {
		return nil, err
	}
	return getDocumentWhere(db, "id = ?", id)
}

// materializeRenderDocument builds the document for a render made
// before documents existed: it fetches the stored PDF and re-merges the
// template revision with the render's data snapshot.
func materializeRenderDocument(app *sdk.AppCtx, r *Render) (*Document, error) {
	db := app.AppDB()
	if d, err := getDocumentWhere(db, "render_id = ?", r.ID); err != nil || d != nil {
		return d, err
	}
	fileID, err := strconv.ParseInt(r.OutputFileID, 10, 64)
	if err != nil || fileID <= 0 {
		return nil, fmt.Errorf("render %d has no storage file", r.ID)
	}
	file, body, err := downloadStoragePDF(app, fileID)
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	_ = json.Unmarshal(r.DataSnapshot, &data)
	d := &Document{
		Kind: "rendered", RenderID: r.ID, TemplateID: r.TemplateID, TemplateSlug: r.TemplateSlug,
		FileID: fileID, FileName: firstNonEmpty(r.OutputName, file.Name), Folder: firstNonEmpty(r.OutputFolder, file.Folder),
		SHA256: sha256Hex(body), CreatedBy: r.RenderedBy,
	}
	name := r.TemplateSlug
	if t, _ := getTemplate(db, r.TemplateID, ""); t != nil {
		name = t.Name
	}
	d.Title = documentTitleFor(data, name)
	if r.TemplateRevision == nil && r.TemplateRevisionID > 0 {
		r.TemplateRevision, _ = getTemplateRevision(db, r.TemplateRevisionID)
	}
	if rev := r.TemplateRevision; rev != nil {
		d.SourceFormat = rev.SourceFormat
		if rev.SourceFormat == "html" {
			d.Content, _ = mergeHTMLTemplate(rev.Body, data)
		} else {
			d.Content, _ = mergeTemplate(rev.Body, data)
		}
	}
	applyPDFText(d, body)
	if _, err := insertDocument(db, d); err != nil {
		// A concurrent call may have materialized it first.
		if existing, getErr := getDocumentWhere(db, "render_id = ?", r.ID); getErr == nil && existing != nil {
			return existing, nil
		}
		return nil, err
	}
	return getDocumentWhere(db, "render_id = ?", r.ID)
}

func renderForFile(db *sql.DB, fileID int64) (*Render, error) {
	var id int64
	err := db.QueryRow(`SELECT id FROM renders WHERE output_file_id = ? ORDER BY id DESC LIMIT 1`, strconv.FormatInt(fileID, 10)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return getRender(db, id)
}

func importStorageDocument(app *sdk.AppCtx, fileID int64, title, actor string) (*Document, bool, error) {
	db := app.AppDB()
	if d, err := getDocumentWhere(db, "file_id = ?", fileID); err != nil || d != nil {
		return d, false, err
	}
	if r, err := renderForFile(db, fileID); err != nil {
		return nil, false, err
	} else if r != nil {
		d, err := materializeRenderDocument(app, r)
		return d, err == nil, err
	}
	file, body, err := downloadStoragePDF(app, fileID)
	if err != nil {
		return nil, false, err
	}
	if title == "" {
		title = strings.TrimSuffix(strings.TrimSuffix(file.Name, ".pdf"), ".PDF")
	}
	d := &Document{
		Kind: "imported", Title: title, FileID: fileID, FileName: file.Name, Folder: file.Folder,
		SHA256: sha256Hex(body), CreatedBy: actor,
	}
	applyPDFText(d, body)
	if _, err := insertDocument(db, d); err != nil {
		if existing, getErr := getDocumentWhere(db, "file_id = ?", fileID); getErr == nil && existing != nil {
			return existing, false, nil
		}
		return nil, false, err
	}
	d, err = getDocumentWhere(db, "file_id = ?", fileID)
	return d, true, err
}

func documentTitleFor(data map[string]any, fallback string) string {
	if title, ok := data["title"].(string); ok && strings.TrimSpace(title) != "" {
		return strings.TrimSpace(title)
	}
	return fallback
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// ─── authorization ───────────────────────────────────────────────────

func authorizeDocument(callCtx context.Context, permission string, d *Document) error {
	if d.Kind == "rendered" && d.TemplateID > 0 {
		return authorizeTemplate(callCtx, permission, d.TemplateID)
	}
	return authorizeBroad(callCtx, permission)
}

// ─── tools ───────────────────────────────────────────────────────────

func documentPages(d *Document, page int) []DocumentPage {
	out := []DocumentPage{}
	for i, text := range d.Pages {
		if page > 0 && i+1 != page {
			continue
		}
		out = append(out, DocumentPage{Page: i + 1, Text: text})
	}
	return out
}

func documentResult(d *Document, page int, includeContent bool) map[string]any {
	view := *d
	if !includeContent {
		view.Content = ""
	}
	result := map[string]any{"found": true, "document": view, "pages": documentPages(d, page)}
	switch d.TextStatus {
	case "empty":
		result["note"] = "This PDF has no text layer, so its words cannot be read here."
	case "failed":
		result["note"] = "Text could not be read from this PDF: " + d.TextError
	}
	return result
}

func (a *App) toolGetDocumentCtx(callCtx context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	db := ctx.AppDB()
	var d *Document
	var err error
	documentID, _ := int64Arg(args, "document_id")
	renderID, _ := int64Arg(args, "render_id")
	fileID, _ := int64Arg(args, "file_id")
	switch {
	case documentID > 0:
		d, err = getDocumentWhere(db, "id = ?", documentID)
	case renderID > 0:
		r, rErr := getRender(db, renderID)
		if rErr != nil || r == nil {
			return map[string]any{"found": false}, rErr
		}
		if err := authorizeTemplate(callCtx, "docs.read", r.TemplateID); err != nil {
			return nil, err
		}
		d, err = materializeRenderDocument(ctx, r)
	case fileID > 0:
		d, err = getDocumentWhere(db, "file_id = ?", fileID)
		if err == nil && d == nil {
			r, rErr := renderForFile(db, fileID)
			if rErr != nil {
				return nil, rErr
			}
			if r != nil {
				if err := authorizeTemplate(callCtx, "docs.read", r.TemplateID); err != nil {
					return nil, err
				}
				d, err = materializeRenderDocument(ctx, r)
			}
		}
	default:
		return nil, errors.New("document_id, render_id or file_id required")
	}
	if err != nil {
		return nil, err
	}
	if d == nil {
		return map[string]any{"found": false, "hint": "No document for that id. Register an existing Storage PDF with docs_import_pdf {file_id}."}, nil
	}
	if err := authorizeDocument(callCtx, "docs.read", d); err != nil {
		return nil, err
	}
	page, _ := int64Arg(args, "page")
	include, _ := args["include_content"].(bool)
	return documentResult(d, int(page), include), nil
}

func (a *App) toolImportPDFCtx(callCtx context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	fileID, _ := int64Arg(args, "file_id")
	if fileID <= 0 {
		return nil, errors.New("file_id required")
	}
	if err := authorizeBroad(callCtx, "docs.write"); err != nil {
		return nil, err
	}
	d, created, err := importStorageDocument(ctx, fileID, strArg(args, "title"), renderedBy(callCtx))
	if err != nil {
		return nil, err
	}
	result := documentResult(d, 0, false)
	result["created"] = created
	return result, nil
}

type DocumentMatch struct {
	Document
	MatchPage    int    `json:"match_page,omitempty"`
	MatchSnippet string `json:"match_snippet,omitempty"`
}

func (a *App) toolListDocumentsCtx(callCtx context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return listDocuments(callCtx, ctx.AppDB(), args)
}

func listDocuments(callCtx context.Context, db *sql.DB, args map[string]any) (map[string]any, error) {
	limit := 50
	if v, ok := int64Arg(args, "limit"); ok && v > 0 && v <= 200 {
		limit = int(v)
	}
	offset := 0
	if v, ok := int64Arg(args, "offset"); ok && v > 0 {
		offset = int(v)
	}
	clauses := []string{"1 = 1"}
	params := []any{}
	if kind := strArg(args, "kind"); kind != "" {
		clauses = append(clauses, "kind = ?")
		params = append(params, kind)
	}
	q := strArg(args, "q")
	if q != "" {
		like := "%" + strings.ToLower(q) + "%"
		clauses = append(clauses, "(lower(title) LIKE ? OR lower(file_name) LIKE ? OR lower(pages_json) LIKE ?)")
		params = append(params, like, like, like)
	}
	rows, err := db.Query(`SELECT `+documentColumns+` FROM documents WHERE `+strings.Join(clauses, " AND ")+` ORDER BY id DESC`, params...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DocumentMatch{}
	skipped := 0
	for rows.Next() {
		d, err := scanDocument(rows)
		if err != nil {
			return nil, err
		}
		if authorizeDocument(callCtx, "docs.read", d) != nil {
			continue
		}
		m := DocumentMatch{Document: *d}
		if q != "" {
			m.MatchPage, m.MatchSnippet = findSnippet(d.Pages, q)
		}
		if skipped < offset {
			skipped++
			continue
		}
		m.Content = ""
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	return map[string]any{"documents": out, "count": len(out)}, rows.Err()
}

// findSnippet returns the first page mentioning q and ~160 characters
// of text around the match.
func findSnippet(pages []string, q string) (int, string) {
	needle := strings.ToLower(q)
	for i, text := range pages {
		lower := strings.ToLower(text)
		at := strings.Index(lower, needle)
		if at < 0 {
			continue
		}
		if len(lower) != len(text) {
			// Lower-casing changed byte lengths; cut around the
			// lower-case match instead of mis-slicing the original.
			text = lower
		}
		start, end := at-80, at+len(needle)+80
		if start < 0 {
			start = 0
		}
		if end > len(text) {
			end = len(text)
		}
		for start > 0 && !utf8.RuneStart(text[start]) {
			start--
		}
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end++
		}
		return i + 1, strings.Join(strings.Fields(text[start:end]), " ")
	}
	return 0, ""
}
