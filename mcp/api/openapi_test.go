package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func (f *limitFixture) spec(t *testing.T, method, host, path string, header http.Header) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	target := "/gw/shop" + path
	if host != "" {
		target = "http://" + host + "/gw" + path
	}
	req := httptest.NewRequest(method, target+"?project_id="+testProject, nil)
	if host != "" {
		req.Host = host
	}
	for k, v := range header {
		req.Header[k] = v
	}
	rec := httptest.NewRecorder()
	f.app.handleGateway(rec, req)
	var doc map[string]any
	if rec.Code == 200 && method == "GET" {
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("spec body: %v %s", err, rec.Body.String())
		}
	}
	return rec, doc
}

func (f *limitFixture) setOpenAPI(t *testing.T, settings map[string]any, document any) {
	t.Helper()
	args := map[string]any{"slug": "shop", "openapi": settings}
	if document != nil {
		args["openapi_document"] = document
	}
	if _, err := f.app.toolAPIUpdate(f.ctx, args); err != nil {
		t.Fatalf("api update: %v", err)
	}
	api, _ := dbGetAPIBySlug(f.ctx.AppDB(), testProject, "shop")
	f.api = api
}

func pathOp(doc map[string]any, path, method string) map[string]any {
	paths, _ := doc["paths"].(map[string]any)
	item, _ := paths[path].(map[string]any)
	op, _ := item[method].(map[string]any)
	return op
}

func TestOpenAPIOffKeepsRoutingUnchanged(t *testing.T) {
	f := newLimitFixture(t)
	if rec, _ := f.spec(t, "GET", "", "/openapi.json", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("spec while off = %d %s", rec.Code, rec.Body.String())
	}
	out, err := f.app.toolOpenAPIGet(f.ctx, map[string]any{"api_id": f.api.ID})
	if err != nil || out.(map[string]any)["enabled"] != false {
		t.Fatalf("get while off = %v %v", out, err)
	}
}

func TestOpenAPIGeneratedDocument(t *testing.T) {
	f := newLimitFixture(t)
	if _, err := f.app.toolRouteAdd(f.ctx, map[string]any{
		"api_id": f.api.ID, "method": "GET", "path_pattern": "/orders/:id", "target_kind": "function", "target_ref": "handler",
		"summary": "Read an order", "tags": []any{"orders"}, "auth": map[string]any{"kind": "api_key", "required_scopes": []any{"orders:read"}, "function_ids": []any{12}},
		"response_schema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}},
	}); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]map[string]any{
		"mode":       {"mode": "yaml"},
		"path":       {"mode": "generated", "path": "/docs/:id"},
		"unknown":    {"mode": "generated", "colour": "red"},
		"visibility": {"mode": "generated", "visibility": "secret"},
	} {
		if _, err := f.app.toolAPIUpdate(f.ctx, map[string]any{"slug": "shop", "openapi": bad}); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	f.setOpenAPI(t, map[string]any{"mode": "generated", "title": "Shop API", "version": "2.1"}, nil)
	rec, doc := f.spec(t, "GET", "", "/openapi.json", nil)
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "public, max-age=60" || rec.Header().Get("ETag") == "" {
		t.Fatalf("spec = %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}
	info := doc["info"].(map[string]any)
	if doc["openapi"] != "3.1.0" || info["title"] != "Shop API" || info["version"] != "2.1" {
		t.Fatalf("info = %v", doc)
	}
	if servers := doc["servers"].([]any); servers[0].(map[string]any)["url"] != "/api/apps/api/gw/shop" {
		t.Fatalf("servers = %v", servers)
	}
	op := pathOp(doc, "/orders/{id}", "get")
	if op == nil || op["summary"] != "Read an order" || op["x-required-scopes"] == nil || op["security"] == nil {
		t.Fatalf("GET /orders/{id} = %v", op)
	}
	if params, _ := op["parameters"].([]any); len(params) != 1 || params[0].(map[string]any)["name"] != "id" {
		t.Fatalf("parameters = %v", op["parameters"])
	}
	if pathOp(doc, "/orders", "post") == nil || pathOp(doc, "/orders/{id}", "delete") == nil {
		t.Fatalf("paths = %v", doc["paths"])
	}
	schemes := doc["components"].(map[string]any)["securitySchemes"].(map[string]any)
	if _, ok := schemes[schemeAPIKey]; !ok {
		t.Fatalf("schemes = %v", schemes)
	}
	// Conditional GET and method checks.
	etag := rec.Header().Get("ETag")
	if again, _ := f.spec(t, "GET", "", "/openapi.json", http.Header{"If-None-Match": {etag}}); again.Code != http.StatusNotModified {
		t.Fatalf("conditional = %d", again.Code)
	}
	if head, _ := f.spec(t, "HEAD", "", "/openapi.json", nil); head.Code != 200 || head.Body.Len() != 0 {
		t.Fatalf("head = %d len=%d", head.Code, head.Body.Len())
	}
	if post, _ := f.spec(t, "POST", "", "/openapi.json", nil); post.Code != http.StatusMethodNotAllowed {
		t.Fatalf("post = %d", post.Code)
	}
	logs, _ := dbListLogs(f.ctx.AppDB(), testProject, f.api.ID, 1)
	if len(logs) == 0 || logs[0].TargetKind != "openapi" {
		t.Fatalf("log = %+v", logs)
	}
	// Ordinary routes still need their key.
	if r := f.call("GET", "/orders/1", "", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("route without key = %d", r.Code)
	}
}

func TestOpenAPIAuthenticatedVisibility(t *testing.T) {
	f := newLimitFixture(t)
	f.setOpenAPI(t, map[string]any{"mode": "generated", "visibility": "authenticated", "path": "/spec.json"}, nil)
	if rec, _ := f.spec(t, "GET", "", "/spec.json", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", rec.Code)
	}
	if rec, _ := f.spec(t, "GET", "", "/spec.json", http.Header{"X-Api-Key": {"aptv_api_0000000000000000"}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad key = %d", rec.Code)
	}
	// Any key of the API may read the spec, route limits aside.
	_, secret := f.key(t, map[string]any{"allowed_routes": []any{"GET /orders/:id"}})
	rec, _ := f.spec(t, "GET", "", "/spec.json", http.Header{"X-Api-Key": {secret}})
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "private, max-age=60" {
		t.Fatalf("key = %d %v", rec.Code, rec.Header())
	}
	if rec, _ := f.spec(t, "GET", "", "/spec.json", http.Header{"Authorization": {"Bearer " + secret}}); rec.Code != 200 {
		t.Fatalf("bearer key = %d %s", rec.Code, rec.Body.String())
	}
}

func TestOpenAPIDocumentModeKeepsOwnerContent(t *testing.T) {
	f := newLimitFixture(t)
	if _, err := f.app.toolAPIUpdate(f.ctx, map[string]any{"slug": "shop", "openapi": map[string]any{"mode": "document"}}); err == nil {
		t.Fatal("document mode without a document accepted")
	}
	for name, bad := range map[string]any{
		"version 3.0": map[string]any{"openapi": "3.0.3", "info": map[string]any{"title": "x", "version": "1"}, "paths": map[string]any{}},
		"no title":    map[string]any{"openapi": "3.1.0", "info": map[string]any{"version": "1"}, "paths": map[string]any{}},
		"bad path":    map[string]any{"openapi": "3.1.0", "info": map[string]any{"title": "x", "version": "1"}, "paths": map[string]any{"orders": map[string]any{}}},
		"not json":    "{nope",
	} {
		if _, err := f.app.toolAPIUpdate(f.ctx, map[string]any{"slug": "shop", "openapi": map[string]any{"mode": "document"}, "openapi_document": bad}); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	document := map[string]any{
		"openapi": "3.1.0",
		"info":    map[string]any{"title": "Partner API", "version": "2024-06"},
		"paths": map[string]any{
			"/orders/{id}": map[string]any{
				"get":    map[string]any{"summary": "Owner text", "security": []any{map[string]any{"PartnerKey": []any{}}}},
				"delete": map[string]any{"summary": "Remove"},
			},
			"/ghost": map[string]any{"get": map[string]any{}},
		},
	}
	f.setOpenAPI(t, map[string]any{"mode": "document"}, document)
	_, doc := f.spec(t, "GET", "", "/openapi.json", nil)
	info := doc["info"].(map[string]any)
	if info["title"] != "Partner API" || info["version"] != "2024-06" {
		t.Fatalf("info = %v", info)
	}
	get := pathOp(doc, "/orders/{id}", "get")
	if sec := get["security"].([]any); len(sec) != 1 || sec[0].(map[string]any)["PartnerKey"] == nil {
		t.Fatalf("owner security replaced: %v", get["security"])
	}
	if del := pathOp(doc, "/orders/{id}", "delete"); del["security"] == nil {
		t.Fatalf("missing security not filled: %v", del)
	}
	out, err := f.app.toolOpenAPIGet(f.ctx, map[string]any{"api_id": f.api.ID})
	if err != nil {
		t.Fatal(err)
	}
	warnings := strings.Join(out.(map[string]any)["warnings"].([]string), "\n")
	for _, want := range []string{"spec operation GET /ghost has no route", "route POST /orders has no spec operation", "route GET /admin/users has no spec operation"} {
		if !strings.Contains(warnings, want) {
			t.Fatalf("warnings %q missing %q", warnings, want)
		}
	}
}

func TestOpenAPIFollowsStageConfiguration(t *testing.T) {
	f := newLimitFixture(t)
	f.setOpenAPI(t, map[string]any{"mode": "generated", "title": "First"}, nil)
	out, err := f.app.toolConfigCreate(f.ctx, map[string]any{"api_id": f.api.ID, "name": "first"})
	if err != nil {
		t.Fatal(err)
	}
	first := out.(map[string]any)["configuration"].(*APIConfiguration)
	stageOut, err := f.app.toolStageCreate(f.ctx, map[string]any{"api_id": f.api.ID, "name": "prod", "configuration_id": first.ID, "hostname": "api.shop.example"})
	if err != nil {
		t.Fatal(err)
	}
	stage := stageOut.(map[string]any)["stage"].(*APIStage)
	// Editing the live API does not change what the stage serves.
	f.setOpenAPI(t, map[string]any{"mode": "generated", "title": "Second"}, nil)
	title := func() string {
		t.Helper()
		rec, doc := f.spec(t, "GET", "api.shop.example", "/openapi.json", nil)
		if rec.Code != 200 {
			t.Fatalf("stage spec = %d %s", rec.Code, rec.Body.String())
		}
		info := doc["info"].(map[string]any)
		if info["x-apteva-stage"] != "prod" {
			t.Fatalf("info = %v", info)
		}
		if url := doc["servers"].([]any)[0].(map[string]any)["url"]; url != "https://api.shop.example" {
			t.Fatalf("server = %v", url)
		}
		return info["title"].(string)
	}
	if got := title(); got != "First" {
		t.Fatalf("stage title = %q", got)
	}
	out, err = f.app.toolConfigCreate(f.ctx, map[string]any{"api_id": f.api.ID, "name": "second"})
	if err != nil {
		t.Fatal(err)
	}
	second := out.(map[string]any)["configuration"].(*APIConfiguration)
	if _, err := f.app.toolStagePromote(f.ctx, map[string]any{"stage_id": stage.ID, "configuration_id": second.ID}); err != nil {
		t.Fatal(err)
	}
	if got := title(); got != "Second" {
		t.Fatalf("after promote = %q", got)
	}
	if _, err := f.app.toolStageRollback(f.ctx, map[string]any{"stage_id": stage.ID}); err != nil {
		t.Fatal(err)
	}
	if got := title(); got != "First" {
		t.Fatalf("after rollback = %q", got)
	}
	got, err := f.app.toolOpenAPIGet(f.ctx, map[string]any{"api_id": f.api.ID, "stage_id": stage.ID})
	if err != nil {
		t.Fatal(err)
	}
	m := got.(map[string]any)
	if m["url"] != "https://api.shop.example/openapi.json" || m["configuration_id"] != first.ID {
		t.Fatalf("get = %v", m)
	}
	// A configuration can switch the spec off on its own.
	out, err = f.app.toolConfigCreate(f.ctx, map[string]any{"api_id": f.api.ID, "openapi": map[string]any{"mode": "off"}})
	if err != nil {
		t.Fatal(err)
	}
	off := out.(map[string]any)["configuration"].(*APIConfiguration)
	if _, err := f.app.toolStagePromote(f.ctx, map[string]any{"stage_id": stage.ID, "configuration_id": off.ID}); err != nil {
		t.Fatal(err)
	}
	if rec, _ := f.spec(t, "GET", "api.shop.example", "/openapi.json", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("spec after off = %d", rec.Code)
	}
}

func TestOpenAPISettingsOnCreate(t *testing.T) {
	app, ctx := mountTestApp(t)
	if _, err := app.toolAPICreate(ctx, map[string]any{"slug": "doc-less", "openapi": map[string]any{"mode": "document"}}); err == nil {
		t.Fatal("document mode without document accepted on create")
	}
	if _, err := app.toolAPICreate(ctx, map[string]any{"slug": "spec", "openapi": map[string]any{"mode": "generated", "title": "Made"}}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/gw/spec/openapi.json?project_id="+testProject, nil)
	rec := httptest.NewRecorder()
	app.handleGateway(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"title":"Made"`) {
		t.Fatalf("spec after create = %d %s", rec.Code, rec.Body.String())
	}
}
