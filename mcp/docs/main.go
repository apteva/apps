// Docs - generated client documents stored in storage.
//
// Templates live in this app's DB; agents call docs_render(template,
// data) to produce a PDF that lands in storage as a real file. All
// the URL/visibility/sharing machinery flows through storage's
// surface — docs is purely the renderer + audit log.
//
// Files in this package:
//
//	main.go         — App, manifest, OnMount, route + tool wiring
//	store.go        — DB queries (templates + renders tables)
//	render.go       — markdown + Go-template + maroto → PDF bytes
//	storageclient.go — CallApp wrapper for uploading PDFs to storage
//	handlers.go     — HTTP handlers (panel-facing)
//	tools.go        — MCP tool handlers
package main

import (
	"context"
	_ "embed"
	"errors"
	"strings"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

// Embed the install manifest as the runtime manifest too. One source of
// truth prevents the sidecar /manifest response from drifting away from
// the marketplace/install contract.
//
//go:embed apteva.yaml
var manifestYAML string

// globalCtx — set in OnMount so HTTP handlers can read AppDB() +
// logger without threading the ctx through every call site.
var globalCtx *sdk.AppCtx

type App struct{}

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("docs requires a db block")
	}
	if strings.TrimSpace(ctx.CurrentProject()) == "" {
		return errors.New("docs requires a project-scoped install; reinstall global Docs installs per project")
	}
	globalCtx = ctx
	version := a.Manifest().Version
	ctx.Logger().Info("docs mounted",
		"version", version,
		"default_folder", ctx.Config().Get("default_output_folder"),
	)
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error    { return nil }
func (a *App) Channels() []sdk.ChannelFactory { return nil }
func (a *App) Workers() []sdk.Worker {
	return []sdk.Worker{
		{Name: "retry-failed-documents", Schedule: "@every 1m", Run: retryFailedDocuments},
		// Optional retention sweep: prune renders older than the
		// install's prune_renders_older_than_days. The bytes in
		// storage stay; only the audit row + data_snapshot expire.
		// 0 in config = no pruning.
		{
			Name:     "audit-prune",
			Schedule: "@every 24h",
			Run:      runAuditPrune,
		},
	}
}
func (a *App) EventHandlers() []sdk.EventHandler { return nil }

// ─── HTTP routes ──────────────────────────────────────────────────────

func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		{Pattern: "/templates", Handler: a.handleTemplatesCollection},
		{Pattern: "/templates/", Handler: a.handleTemplatesItem},
		{Pattern: "/renders", Handler: a.handleRendersCollection},
		{Pattern: "/renders/", Handler: a.handleRendersItem},
	}
}

// ─── MCP tools ────────────────────────────────────────────────────────

func (a *App) MCPTools() []sdk.Tool {
	return []sdk.Tool{
		{
			Name:        "docs_list_templates",
			Description: "List templates in this install.",
			InputSchema: schemaObject(nil, nil),
			HandlerCtx:  a.toolListTemplatesCtx,
		},
		{
			Name:        "docs_get_template",
			Description: "Fetch one template by id or slug.",
			InputSchema: schemaObject(map[string]any{
				"id":   map[string]any{"type": "integer"},
				"slug": map[string]any{"type": "string"},
			}, nil),
			HandlerCtx: a.toolGetTemplateCtx,
		},
		{
			Name:        "docs_create_template",
			Description: "Create a Markdown or HTML/CSS template.",
			InputSchema: schemaObject(map[string]any{
				"slug":           map[string]any{"type": "string"},
				"name":           map[string]any{"type": "string"},
				"body":           map[string]any{"type": "string"},
				"stylesheet":     map[string]any{"type": "string"},
				"source_format":  map[string]any{"type": "string", "enum": []string{"markdown", "html"}},
				"settings":       documentSettingsSchema(),
				"description":    map[string]any{"type": "string"},
				"default_folder": map[string]any{"type": "string"},
			}, []string{"slug", "name", "body"}),
			HandlerCtx: a.toolCreateTemplateCtx,
		},
		{
			Name:        "docs_update_template",
			Description: "Partial template update, including HTML/CSS and document settings.",
			InputSchema: schemaObject(map[string]any{
				"id":             map[string]any{"type": "integer"},
				"name":           map[string]any{"type": "string"},
				"description":    map[string]any{"type": "string"},
				"body":           map[string]any{"type": "string"},
				"stylesheet":     map[string]any{"type": "string"},
				"source_format":  map[string]any{"type": "string", "enum": []string{"markdown", "html"}},
				"settings":       documentSettingsSchema(),
				"default_folder": map[string]any{"type": "string"},
			}, []string{"id"}),
			HandlerCtx: a.toolUpdateTemplateCtx,
		},
		{
			Name:        "docs_delete_template",
			Description: "Remove a template.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}),
			HandlerCtx:  a.toolDeleteTemplateCtx,
		},
		{
			Name:        "docs_render",
			Description: "Render a Markdown or HTML/CSS template into a PDF in Storage. Also records a readable document (document_id) with the PDF's text, and returns the signature fields placed by data-sign-field markers in HTML templates.",
			InputSchema: schemaObject(map[string]any{
				"template_id":   map[string]any{"type": "integer"},
				"template_slug": map[string]any{"type": "string"},
				"data":          map[string]any{"type": "object"},
				"output_name":   map[string]any{"type": "string"},
				"output_folder": map[string]any{"type": "string"},
				"page_size":     map[string]any{"type": "string", "enum": []string{"A4", "letter", "legal"}},
			}, []string{"data"}),
			HandlerCtx: a.toolRenderCtx,
		},
		{
			Name:        "docs_preview",
			Description: "Render but don't persist. Returns base64 PDF bytes.",
			InputSchema: schemaObject(map[string]any{
				"template_id":   map[string]any{"type": "integer"},
				"template_slug": map[string]any{"type": "string"},
				"body":          map[string]any{"type": "string"},
				"stylesheet":    map[string]any{"type": "string"},
				"source_format": map[string]any{"type": "string", "enum": []string{"markdown", "html"}},
				"settings":      documentSettingsSchema(),
				"data":          map[string]any{"type": "object"},
				"page_size":     map[string]any{"type": "string", "enum": []string{"A4", "letter", "legal"}},
			}, []string{"data"}),
			HandlerCtx: a.toolPreviewCtx,
		},
		{
			Name:        "docs_list_renders",
			Description: "Audit trail. Args: template_id?, since?, limit?, offset?.",
			InputSchema: schemaObject(map[string]any{
				"template_id": map[string]any{"type": "integer"},
				"since":       map[string]any{"type": "string"},
				"limit":       map[string]any{"type": "integer"},
				"offset":      map[string]any{"type": "integer"},
			}, nil),
			HandlerCtx: a.toolListRendersCtx,
		},
		{
			Name:        "docs_get_render",
			Description: "Replay one render. Args: render_id.",
			InputSchema: schemaObject(map[string]any{"render_id": map[string]any{"type": "integer"}}, []string{"render_id"}),
			HandlerCtx:  a.toolGetRenderCtx,
		},
		{
			Name:        "docs_get_document",
			Description: "Read a document's text, page by page. Use this to answer what a contract, agreement or other PDF says; never open the PDF in a browser. Pass document_id, render_id or the Storage file_id of the PDF. Optional page (one page only) and include_content (the merged template source for rendered documents).",
			InputSchema: schemaObject(map[string]any{
				"document_id":     map[string]any{"type": "integer"},
				"render_id":       map[string]any{"type": "integer"},
				"file_id":         map[string]any{"type": "integer"},
				"page":            map[string]any{"type": "integer"},
				"include_content": map[string]any{"type": "boolean"},
			}, nil),
			HandlerCtx: a.toolGetDocumentCtx,
		},
		{
			Name:        "docs_import_pdf",
			Description: "Register an existing Storage PDF (one Docs did not render, such as an uploaded agreement) as a readable document: extracts its text per page. Idempotent per file. Args: file_id, title?.",
			InputSchema: schemaObject(map[string]any{
				"file_id": map[string]any{"type": "integer"},
				"title":   map[string]any{"type": "string"},
			}, []string{"file_id"}),
			HandlerCtx: a.toolImportPDFCtx,
		},
		{
			Name:        "docs_reindex_document",
			Description: "Retry text extraction from the original Storage PDF without uploading or changing it. Requires docs.read and docs.write.",
			InputSchema: schemaObject(map[string]any{"document_id": map[string]any{"type": "integer"}}, []string{"document_id"}),
			HandlerCtx:  a.toolReindexDocumentCtx,
		},
		{
			Name:        "docs_list_documents",
			Description: "List or search documents (rendered and imported). q searches titles, file names and the full text, and returns the first matching page with a snippet. Args: q?, kind? (rendered|imported), limit?, offset?.",
			InputSchema: schemaObject(map[string]any{
				"q":      map[string]any{"type": "string"},
				"kind":   map[string]any{"type": "string", "enum": []string{"rendered", "imported"}},
				"limit":  map[string]any{"type": "integer"},
				"offset": map[string]any{"type": "integer"},
			}, nil),
			HandlerCtx: a.toolListDocumentsCtx,
		},
	}
}

// ─── Helpers ──────────────────────────────────────────────────────────

func runAuditPrune(ctx context.Context, app *sdk.AppCtx) error {
	days := configIntDefault(app.Config().Get("prune_renders_older_than_days"), 365)
	if days <= 0 {
		return nil
	}
	res, err := app.AppDB().Exec(
		`DELETE FROM renders WHERE rendered_at < datetime('now', '-' || ? || ' days')`,
		days,
	)
	if err != nil {
		app.Logger().Warn("audit prune failed", "err", err)
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		app.Logger().Info("pruned old render audit rows", "count", n, "older_than_days", days)
	}
	return nil
}

func main() {
	sdk.Run(&App{})
}

// schemaObject is the same helper every other app uses — wraps a
// JSON-Schema object descriptor for InputSchema.
func schemaObject(props map[string]any, required []string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	o := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		o["required"] = required
	}
	return o
}

func documentSettingsSchema() map[string]any {
	return schemaObject(map[string]any{
		"layout_mode":      map[string]any{"type": "string", "enum": []string{"flow", "fixed"}, "description": "Fixed layouts lock page-size overrides and can use --document-page-width/height CSS variables."},
		"page_size":        map[string]any{"type": "string", "enum": []string{"A4", "letter", "legal"}},
		"landscape":        map[string]any{"type": "boolean"},
		"margin_top_mm":    map[string]any{"type": "number", "minimum": 0, "maximum": 50},
		"margin_right_mm":  map[string]any{"type": "number", "minimum": 0, "maximum": 50},
		"margin_bottom_mm": map[string]any{"type": "number", "minimum": 0, "maximum": 50},
		"margin_left_mm":   map[string]any{"type": "number", "minimum": 0, "maximum": 50},
		"print_background": map[string]any{"type": "boolean"},
	}, nil)
}
