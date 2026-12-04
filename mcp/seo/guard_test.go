package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func TestGlobalInstallRequiresProject(t *testing.T) {
	t.Setenv("APTEVA_PROJECT_ID", "")
	db := newSEOTestDB(t)
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, nil, nil, nil)
	previous := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = previous })

	tools := map[string]sdk.Tool{}
	for _, tool := range (&App{}).MCPTools() {
		tools[tool.Name] = tool
	}
	if _, err := tools["keywords_list"].Handler(ctx, map[string]any{}); err == nil || !strings.Contains(err.Error(), "global") {
		t.Fatalf("keywords_list without a project: err = %v, want the global-install error", err)
	}
	if _, err := tools["keywords_list"].Handler(ctx, map[string]any{"_project_id": "p1"}); err != nil {
		t.Fatalf("keywords_list with a project: %v", err)
	}
	if _, err := tools["search_engines_list"].Handler(ctx, map[string]any{}); err != nil {
		t.Fatalf("catalog tool without a project: %v", err)
	}

	var spend http.HandlerFunc
	for _, route := range (&App{}).HTTPRoutes() {
		if route.Pattern == "/spend" {
			spend = route.Handler
		}
	}
	rec := httptest.NewRecorder()
	spend(rec, httptest.NewRequest(http.MethodGet, "/spend", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("/spend without a project: status %d, want 400", rec.Code)
	}
}

func TestProjectInstallNeedsNoExplicitProject(t *testing.T) {
	t.Setenv("APTEVA_PROJECT_ID", "p1")
	db := newSEOTestDB(t)
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, nil, nil, nil)
	for _, tool := range (&App{}).MCPTools() {
		if tool.Name == "keywords_list" {
			if _, err := tool.Handler(ctx, map[string]any{}); err != nil {
				t.Fatalf("project install: %v", err)
			}
		}
	}
}
