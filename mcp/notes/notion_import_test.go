package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// fakeNotion answers the connector tools the importer uses.
type fakeNotion struct {
	pages     []map[string]any
	blocks    map[string][]map[string]any
	databases map[string]string
	calls     map[string]int
}

func richText(text string) []map[string]any {
	return []map[string]any{{"plain_text": text}}
}

func notionTestPage(id, title, edited string, parent map[string]any) map[string]any {
	return map[string]any{
		"id": id, "url": "https://notion.so/" + id, "last_edited_time": edited, "parent": parent,
		"properties": map[string]any{"Name": map[string]any{"type": "title", "title": richText(title)}},
	}
}

func block(id, kind string, body map[string]any, hasChildren bool) map[string]any {
	return map[string]any{"id": id, "type": kind, "has_children": hasChildren, kind: body}
}

func (f *fakeNotion) call(_ context.Context, _ *sdk.AppCtx, role, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	if role != notionRole {
		return nil, fmt.Errorf("unexpected role %q", role)
	}
	f.calls[tool]++
	var answer any
	switch tool {
	case "search":
		answer = map[string]any{"results": f.pages, "has_more": false}
	case "list_blocks":
		id, _ := input["block_id"].(string)
		answer = map[string]any{"results": f.blocks[id], "has_more": false}
	case "get_database":
		id, _ := input["database_id"].(string)
		answer = map[string]any{"title": richText(f.databases[id])}
	default:
		return nil, fmt.Errorf("unexpected tool %q", tool)
	}
	data, _ := json.Marshal(answer)
	return &sdk.ExecuteResult{Success: true, Status: 200, Data: data}, nil
}

func newNotionFixture(t *testing.T) (*App, *sdk.AppCtx, *fakeNotion) {
	t.Helper()
	app := newApp()
	manifest := app.Manifest()
	if err := sdk.ValidateManifest(&manifest); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	db := testDB(t)
	// The test database has no busy timeout. One connection keeps the
	// import's writes and the test's status polls from colliding.
	db.SetMaxOpenConns(1)
	ctx := sdk.NewAppCtxForTest(&manifest, db, nil, nil, nil).WithProject("proj")
	row := notionTestPage("row-1", "Acme renewal", "2026-11-03T10:00:00Z", map[string]any{"type": "database_id", "database_id": "db-1"})
	properties := row["properties"].(map[string]any)
	properties["Stage"] = map[string]any{"type": "select", "select": map[string]any{"name": "Negotiation"}}
	properties["Amount"] = map[string]any{"type": "number", "number": 12500}
	properties["Tags"] = map[string]any{"type": "multi_select", "multi_select": []map[string]any{{"name": "priority"}, {"name": "q4"}}}
	trashed := notionTestPage("page-trash", "Old draft", "2026-10-01T10:00:00Z", map[string]any{"type": "workspace"})
	trashed["in_trash"] = true
	notion := &fakeNotion{
		calls:     map[string]int{},
		databases: map[string]string{"db-1": "Deals"},
		pages: []map[string]any{
			notionTestPage("page-plan", "Launch plan", "2026-11-01T10:00:00Z", map[string]any{"type": "workspace"}),
			notionTestPage("page-child", "Press list", "2026-11-02T10:00:00Z", map[string]any{"type": "page_id", "page_id": "page-plan"}),
			row,
			trashed,
		},
		blocks: map[string][]map[string]any{
			"page-plan": {
				block("b1", "heading_1", map[string]any{"rich_text": richText("Goals")}, false),
				block("b2", "paragraph", map[string]any{"rich_text": richText("Ship in December.")}, false),
				block("b3", "to_do", map[string]any{"rich_text": richText("Book the venue"), "checked": true}, false),
				block("b4", "bulleted_list_item", map[string]any{"rich_text": richText("Channels")}, true),
				block("b5", "numbered_list_item", map[string]any{"rich_text": richText("First")}, false),
				block("b6", "numbered_list_item", map[string]any{"rich_text": richText("Second")}, false),
				block("b7", "image", map[string]any{"caption": richText("Stage layout")}, false),
				block("b8", "child_page", map[string]any{"title": "Press list"}, true),
				block("b9", "table", map[string]any{}, true),
				block("b10", "unsupported", map[string]any{}, false),
			},
			"b4": {block("b4a", "bulleted_list_item", map[string]any{"rich_text": richText("Email")}, false)},
			"b9": {block("r1", "table_row", map[string]any{"cells": []any{richText("Task"), richText("Owner")}}, false)},
			"page-child": {block("c1", "code", map[string]any{"rich_text": richText("curl example.com"), "language": "shell"}, false)},
			"row-1":      {block("d1", "quote", map[string]any{"rich_text": richText("Wants a 2-year term.")}, false)},
		},
	}
	app.imports.SetCaller(notion.call)
	return app, ctx, notion
}

func runImport(t *testing.T, app *App, ctx *sdk.AppCtx, preview bool) sdk.ImportStatus {
	t.Helper()
	started, err := app.imports.Start(ctx, notionSource, preview)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		status, err := app.imports.Status(ctx, started.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status.Status != sdk.ImportRunning {
			if status.Status != sdk.ImportSucceeded {
				t.Fatalf("import failed: %+v", status)
			}
			return status
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("import did not finish")
	return sdk.ImportStatus{}
}

func noteByTitle(t *testing.T, ctx *sdk.AppCtx, title string) *Note {
	t.Helper()
	notes, err := listNotes(ctx.AppDB(), "proj", noteFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, note := range notes {
		if note.Title == title {
			return note
		}
	}
	t.Fatalf("no note titled %q among %d notes", title, len(notes))
	return nil
}

func folderName(t *testing.T, ctx *sdk.AppCtx, id int64) string {
	t.Helper()
	folder, err := getFolder(ctx.AppDB(), "proj", id)
	if err != nil || folder == nil {
		t.Fatalf("folder %d: %v", id, err)
	}
	return folder.Name
}

func TestNotionImportMakesNotesFromPages(t *testing.T) {
	app, ctx, _ := newNotionFixture(t)

	// A preview counts and writes nothing.
	preview := runImport(t, app, ctx, true)
	if preview.Created != 3 || preview.Skipped != 1 {
		t.Fatalf("preview: %+v", preview)
	}
	if notes, _ := listNotes(ctx.AppDB(), "proj", noteFilter{Limit: 100}); len(notes) != 0 {
		t.Fatalf("a preview wrote %d notes", len(notes))
	}

	result := runImport(t, app, ctx, false)
	if result.Created != 3 || result.Skipped != 1 || result.Failed != 0 || result.Total != 4 {
		t.Fatalf("import: %+v", result)
	}
	if len(result.SkippedItems) != 1 || result.SkippedItems[0].Title != "Old draft" || !strings.Contains(result.SkippedItems[0].Reason, "trash") {
		t.Fatalf("skipped: %+v", result.SkippedItems)
	}

	plan := noteByTitle(t, ctx, "Launch plan")
	want := strings.Join([]string{
		"# Goals",
		"Ship in December.",
		"- [x] Book the venue",
		"- Channels",
		"  - Email",
		"1. First",
		"2. Second",
		"[Image not imported: Stage layout]",
		"[Sub-page: Press list]",
		"| Task | Owner |",
		"[unsupported not imported]",
	}, "\n")
	if plan.Body != want {
		t.Fatalf("page text:\n%s\n--- want ---\n%s", plan.Body, want)
	}
	if plan.Source != "import" || folderName(t, ctx, plan.FolderID) != "Notion" {
		t.Fatalf("top-level page: source=%q folder=%q", plan.Source, folderName(t, ctx, plan.FolderID))
	}
	if !strings.Contains(string(plan.MetadataJSON), `"notion_id":"page-plan"`) || !strings.Contains(string(plan.MetadataJSON), "https://notion.so/page-plan") {
		t.Fatalf("metadata: %s", plan.MetadataJSON)
	}

	// A sub-page goes in a folder named after its parent.
	child := noteByTitle(t, ctx, "Press list")
	if folderName(t, ctx, child.FolderID) != "Launch plan" || child.Body != "```shell\ncurl example.com\n```" {
		t.Fatalf("sub-page: folder=%q body=%q", folderName(t, ctx, child.FolderID), child.Body)
	}

	// A database row: folder is the database, properties lead the text.
	row := noteByTitle(t, ctx, "Acme renewal")
	if folderName(t, ctx, row.FolderID) != "Deals" {
		t.Fatalf("row folder = %q", folderName(t, ctx, row.FolderID))
	}
	if row.Body != "Amount: 12500\nStage: Negotiation\nTags: priority, q4\n\n> Wants a 2-year term." {
		t.Fatalf("row text: %q", row.Body)
	}
	if tags := string(row.TagsJSON); !strings.Contains(tags, "notion") || !strings.Contains(tags, "priority") || !strings.Contains(tags, "q4") {
		t.Fatalf("row tags: %s", tags)
	}
}

func TestNotionImportAgainUpdatesOnlyWhatChanged(t *testing.T) {
	app, ctx, notion := newNotionFixture(t)
	if first := runImport(t, app, ctx, false); first.Created != 3 || first.Failed != 0 {
		t.Fatalf("first import: %+v", first)
	}
	blockCalls := notion.calls["list_blocks"]

	// Nothing changed in Notion: nothing is written and no page is re-read.
	again := runImport(t, app, ctx, false)
	if again.Created != 0 || again.Updated != 0 || again.Unchanged != 3 {
		t.Fatalf("second import: %+v", again)
	}
	if notion.calls["list_blocks"] != blockCalls {
		t.Fatal("unchanged pages were read again")
	}

	// One page edited in Notion; one imported note deleted in Notes.
	notion.pages[1]["last_edited_time"] = "2026-11-09T09:00:00Z"
	notion.blocks["page-child"] = []map[string]any{block("c2", "paragraph", map[string]any{"rich_text": richText("Updated list.")}, false)}
	child := noteByTitle(t, ctx, "Press list")
	third := runImport(t, app, ctx, false)
	if third.Created != 0 || third.Updated != 1 || third.Unchanged != 2 {
		t.Fatalf("third import: %+v", third)
	}
	updated := noteByTitle(t, ctx, "Press list")
	if updated.ID != child.ID || updated.Body != "Updated list." {
		t.Fatalf("the edited page was not updated in place: id %d -> %d, body %q", child.ID, updated.ID, updated.Body)
	}
	if notes, _ := listNotes(ctx.AppDB(), "proj", noteFilter{Limit: 100}); len(notes) != 3 {
		t.Fatalf("%d notes after three imports, want 3", len(notes))
	}
}

func TestNotionImportIsOfferedByToolsAndManifest(t *testing.T) {
	app, ctx, _ := newNotionFixture(t)
	names := map[string]bool{}
	for _, tool := range app.MCPTools() {
		names[tool.Name] = true
	}
	manifest := app.Manifest()
	for _, name := range []string{sdk.ImportsListTool, sdk.ImportStartTool, sdk.ImportStatusTool} {
		declared := false
		for _, spec := range manifest.Provides.MCPTools {
			declared = declared || spec.Name == name
		}
		if !names[name] || !declared {
			t.Fatalf("%s: served=%v declared=%v", name, names[name], declared)
		}
	}
	sources, err := app.imports.List(ctx)
	if err != nil || len(sources) != 1 || sources[0].Source != "notion" || sources[0].Label != "Import pages from Notion" {
		t.Fatalf("sources: %+v err=%v", sources, err)
	}
	// The SDK's reserved routes and the import routes must not collide with
	// the app's own (a clash panics at boot, not at build).
	seen := map[string]bool{}
	for _, route := range app.HTTPRoutes() {
		key := route.Method + " " + route.Pattern
		if seen[key] {
			t.Fatalf("route %q registered twice", key)
		}
		seen[key] = true
	}
}
