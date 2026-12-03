package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const limitAppToken = "gateway-internal"

type limitFixture struct {
	app *App
	ctx *sdk.AppCtx
	api *API
}

// newLimitFixture builds an api_key API "shop" whose routes call Functions
// through a stubbed platform, so only the gateway's own checks decide.
func newLimitFixture(t *testing.T) *limitFixture {
	t.Helper()
	t.Setenv("APTEVA_GATEWAY_URL", "http://platform.invalid")
	t.Setenv("APTEVA_OUTBOUND_TOKEN", "test-outbound")
	t.Setenv("APTEVA_APP_TOKEN", limitAppToken)
	app, ctx := mountTestApp(t)
	app.httpClient = &http.Client{Transport: incidentRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"status":"ok","response":"ok"}`))}, nil
	})}
	out, err := app.toolAPICreate(ctx, map[string]any{"slug": "shop", "auth": map[string]any{"kind": "api_key", "function_ids": []any{12}}})
	if err != nil {
		t.Fatal(err)
	}
	api := out.(map[string]any)["api"].(*API)
	for _, r := range [][2]string{{"GET", "/orders/:id"}, {"POST", "/orders"}, {"GET", "/admin/users"}, {"DELETE", "/orders/:id"}} {
		if _, err := app.toolRouteAdd(ctx, map[string]any{"api_id": api.ID, "method": r[0], "path_pattern": r[1], "target_kind": "function", "target_ref": "handler"}); err != nil {
			t.Fatalf("route %v: %v", r, err)
		}
	}
	return &limitFixture{app: app, ctx: ctx, api: api}
}

func (f *limitFixture) key(t *testing.T, args map[string]any) (int64, string) {
	t.Helper()
	in := map[string]any{"api_id": f.api.ID, "name": "partner"}
	for k, v := range args {
		in[k] = v
	}
	out, err := f.app.toolKeyCreate(f.ctx, in)
	if err != nil {
		t.Fatalf("key create: %v", err)
	}
	m := out.(map[string]any)
	return m["key"].(*APIKey).ID, m["secret"].(string)
}

func (f *limitFixture) call(method, path, secret, ip string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/gw/shop"+path+"?project_id="+testProject, strings.NewReader(`{}`))
	if secret != "" {
		req.Header.Set("X-API-Key", secret)
	}
	if ip != "" {
		sdk.SetClientIPHeaders(req, ip, limitAppToken)
	}
	rec := httptest.NewRecorder()
	f.app.handleGateway(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body.Code
}

func expectDenied(t *testing.T, rec *httptest.ResponseRecorder, code string) {
	t.Helper()
	if rec.Code != http.StatusForbidden || errorCode(t, rec) != code {
		t.Fatalf("status=%d body=%s, want 403 %s", rec.Code, rec.Body.String(), code)
	}
}

func TestKeyLimitsReadOnlyMethodsAndRoutes(t *testing.T) {
	f := newLimitFixture(t)
	_, open := f.key(t, nil)
	for _, c := range [][2]string{{"GET", "/orders/1"}, {"POST", "/orders"}, {"GET", "/admin/users"}} {
		if rec := f.call(c[0], c[1], open, ""); rec.Code != 200 {
			t.Fatalf("unrestricted %v = %d %s", c, rec.Code, rec.Body.String())
		}
	}

	_, ro := f.key(t, map[string]any{"read_only": true})
	if rec := f.call("GET", "/orders/1", ro, ""); rec.Code != 200 {
		t.Fatalf("read-only GET = %d", rec.Code)
	}
	expectDenied(t, f.call("POST", "/orders", ro, ""), "method_not_allowed")

	_, methods := f.key(t, map[string]any{"allowed_methods": []any{"get"}})
	expectDenied(t, f.call("DELETE", "/orders/1", methods, ""), "method_not_allowed")

	_, routes := f.key(t, map[string]any{"limits": map[string]any{"allowed_routes": []any{"GET /orders/:id", "/orders"}}})
	if rec := f.call("GET", "/orders/7", routes, ""); rec.Code != 200 {
		t.Fatalf("allowed route = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.call("POST", "/orders", routes, ""); rec.Code != 200 {
		t.Fatalf("method-less allowed route = %d %s", rec.Code, rec.Body.String())
	}
	rec := f.call("GET", "/admin/users", routes, "")
	expectDenied(t, rec, "route_not_allowed")
	logs, err := dbListLogs(f.ctx.AppDB(), testProject, f.api.ID, 1)
	if err != nil || len(logs) == 0 || !strings.Contains(logs[0].Error, "[route_not_allowed]") {
		t.Fatalf("log = %+v err=%v", logs, err)
	}
	expectDenied(t, f.call("DELETE", "/orders/7", routes, ""), "route_not_allowed")
}

func TestKeyLimitsValidation(t *testing.T) {
	f := newLimitFixture(t)
	for name, args := range map[string]map[string]any{
		"any method":    {"allowed_methods": []any{"ANY"}},
		"bad route":     {"allowed_routes": []any{"GET orders"}},
		"bad cidr":      {"allowed_cidrs": []any{"300.1.1.1"}},
		"bad read_only": {"read_only": "yes"},
	} {
		in := map[string]any{"api_id": f.api.ID, "name": "x"}
		for k, v := range args {
			in[k] = v
		}
		if _, err := f.app.toolKeyCreate(f.ctx, in); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	_, err := f.app.toolKeyCreate(f.ctx, map[string]any{"api_id": f.api.ID, "name": "x", "allowed_cidrs": []any{"203.0.113.9", "10.1.2.3/8"}})
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := dbListAPIKeys(f.ctx.AppDB(), testProject, f.api.ID)
	got := keys[len(keys)-1].Limits.AllowedCIDRs
	if len(got) != 2 || got[0] != "10.0.0.0/8" || got[1] != "203.0.113.9/32" {
		t.Fatalf("normalized cidrs = %v", got)
	}
}

func TestKeyLimitsClientIPUsesSignedAddressOnly(t *testing.T) {
	f := newLimitFixture(t)
	_, secret := f.key(t, map[string]any{"allowed_cidrs": []any{"203.0.113.0/24"}})
	if rec := f.call("GET", "/orders/1", secret, "203.0.113.40"); rec.Code != 200 {
		t.Fatalf("allowed ip = %d %s", rec.Code, rec.Body.String())
	}
	expectDenied(t, f.call("GET", "/orders/1", secret, "198.51.100.1"), "ip_not_allowed")
	// No signed address: refused, never trusted from forwarded headers.
	req := httptest.NewRequest("GET", "/gw/shop/orders/1?project_id="+testProject, nil)
	req.Header.Set("X-API-Key", secret)
	req.Header.Set("X-Forwarded-For", "203.0.113.40")
	req.Header.Set("X-Apteva-Client-IP", "203.0.113.40")
	rec := httptest.NewRecorder()
	f.app.handleGateway(rec, req)
	expectDenied(t, rec, "ip_not_allowed")
	// A signature made with another token is refused too.
	req = httptest.NewRequest("GET", "/gw/shop/orders/1?project_id="+testProject, nil)
	req.Header.Set("X-API-Key", secret)
	sdk.SetClientIPHeaders(req, "203.0.113.40", "forged-token")
	rec = httptest.NewRecorder()
	f.app.handleGateway(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("forged signature = %d %s", rec.Code, rec.Body.String())
	}
}

func TestKeyLimitsBearerKeyObeysLimits(t *testing.T) {
	f := newLimitFixture(t)
	_, secret := f.key(t, map[string]any{"read_only": true})
	if _, err := f.app.toolAPIUpdate(f.ctx, map[string]any{"slug": "shop", "auth": map[string]any{"kind": "any_of", "function_ids": []any{12}, "methods": []any{map[string]any{"kind": "api_key"}, map[string]any{"kind": "auth_jwt"}}}}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/gw/shop/orders?project_id="+testProject, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	f.app.handleGateway(rec, req)
	expectDenied(t, rec, "method_not_allowed")
}

func TestKeyLimitsAllowedStages(t *testing.T) {
	f := newLimitFixture(t)
	out, err := f.app.toolConfigCreate(f.ctx, map[string]any{"api_id": f.api.ID})
	if err != nil {
		t.Fatal(err)
	}
	cfg := out.(map[string]any)["configuration"].(*APIConfiguration)
	for _, s := range [][2]string{{"staging", "staging.shop.example"}, {"prod", "prod.shop.example"}} {
		if _, err := f.app.toolStageCreate(f.ctx, map[string]any{"api_id": f.api.ID, "name": s[0], "configuration_id": cfg.ID, "hostname": s[1]}); err != nil {
			t.Fatal(err)
		}
	}
	_, secret := f.key(t, map[string]any{"allowed_stages": []any{"staging"}})
	get := func(host string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "http://"+host+"/gw/orders/1?project_id="+testProject, nil)
		req.Host = host
		req.Header.Set("X-API-Key", secret)
		rec := httptest.NewRecorder()
		f.app.handleGateway(rec, req)
		return rec
	}
	if rec := get("staging.shop.example"); rec.Code != 200 {
		t.Fatalf("staging = %d %s", rec.Code, rec.Body.String())
	}
	expectDenied(t, get("prod.shop.example"), "stage_not_allowed")
	expectDenied(t, f.call("GET", "/orders/1", secret, ""), "stage_not_allowed")
}

func TestKeyTemplatesCopyValuesTTLAndPlan(t *testing.T) {
	f := newLimitFixture(t)
	planOut, err := f.app.toolUsagePlanCreate(f.ctx, map[string]any{"api_id": f.api.ID, "name": "partner", "rate_limit": 100, "interval_seconds": 60})
	if err != nil {
		t.Fatal(err)
	}
	plan := planOut.(map[string]any)["usage_plan"].(*APIUsagePlan)
	if _, err := f.app.toolKeyTemplateSave(f.ctx, map[string]any{"api_id": f.api.ID, "name": "Bad Name"}); err == nil {
		t.Fatal("accepted bad template name")
	}
	saved, err := f.app.toolKeyTemplateSave(f.ctx, map[string]any{
		"api_id": f.api.ID, "name": "crm-reader", "scopes": []any{"orders:read"},
		"read_only": true, "ttl_seconds": 3600, "usage_plan_id": plan.ID,
	})
	if err != nil || saved.(map[string]any)["action"] != "created" {
		t.Fatalf("save = %v %v", saved, err)
	}
	id, secret := f.key(t, map[string]any{"template": "crm-reader"})
	key, _ := dbGetAPIKey(f.ctx.AppDB(), testProject, id)
	if key.TemplateID == 0 || !key.Limits.ReadOnly || len(key.Scopes) != 1 || key.Scopes[0] != "orders:read" {
		t.Fatalf("key = %+v", key)
	}
	exp, err := time.Parse(time.RFC3339, key.ExpiresAt)
	if err != nil || time.Until(exp) < 59*time.Minute || time.Until(exp) > 61*time.Minute {
		t.Fatalf("expires_at = %q", key.ExpiresAt)
	}
	var planID int64
	_ = f.ctx.AppDB().QueryRow(`SELECT usage_plan_id FROM api_key_usage_plans WHERE api_key_id=?`, id).Scan(&planID)
	if planID != plan.ID {
		t.Fatalf("plan = %d want %d", planID, plan.ID)
	}
	expectDenied(t, f.call("POST", "/orders", secret, ""), "method_not_allowed")

	// Explicit fields override the template.
	id2, _ := f.key(t, map[string]any{"template": "crm-reader", "read_only": false, "scopes": []any{"orders:write"}})
	key2, _ := dbGetAPIKey(f.ctx.AppDB(), testProject, id2)
	if key2.Limits.ReadOnly || key2.Scopes[0] != "orders:write" {
		t.Fatalf("override key = %+v", key2)
	}
	if _, err := f.app.toolKeyCreate(f.ctx, map[string]any{"api_id": f.api.ID, "name": "x", "template": "missing"}); err == nil {
		t.Fatal("unknown template accepted")
	}
	// Changing or deleting a template never touches existing keys.
	if _, err := f.app.toolKeyTemplateSave(f.ctx, map[string]any{"api_id": f.api.ID, "name": "crm-reader"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.toolKeyTemplateDelete(f.ctx, map[string]any{"api_id": f.api.ID, "template": "crm-reader"}); err != nil {
		t.Fatal(err)
	}
	key, _ = dbGetAPIKey(f.ctx.AppDB(), testProject, id)
	if !key.Limits.ReadOnly {
		t.Fatal("template change altered existing key")
	}
	list, _ := f.app.toolKeyTemplateList(f.ctx, map[string]any{"api_id": f.api.ID})
	if list.(map[string]any)["count"] != 0 {
		t.Fatalf("templates = %v", list)
	}
}

func TestKeyUpdateChangesLimitsAndClearsExpiry(t *testing.T) {
	f := newLimitFixture(t)
	id, secret := f.key(t, map[string]any{"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	if rec := f.call("POST", "/orders", secret, ""); rec.Code != 200 {
		t.Fatalf("before = %d", rec.Code)
	}
	out, err := f.app.toolKeyUpdate(f.ctx, map[string]any{"id": id, "read_only": true, "expires_at": "", "name": "renamed", "actor": "test"})
	if err != nil {
		t.Fatal(err)
	}
	key := out.(map[string]any)["key"].(*APIKey)
	if !key.Limits.ReadOnly || key.ExpiresAt != "" || key.Name != "renamed" || key.UpdatedAt == "" {
		t.Fatalf("updated key = %+v", key)
	}
	expectDenied(t, f.call("POST", "/orders", secret, ""), "method_not_allowed")
	// A present limit field replaces only itself; null clears it.
	if _, err := f.app.toolKeyUpdate(f.ctx, map[string]any{"id": id, "allowed_methods": []any{"GET"}}); err != nil {
		t.Fatal(err)
	}
	key, _ = dbGetAPIKey(f.ctx.AppDB(), testProject, id)
	if !key.Limits.ReadOnly || len(key.Limits.AllowedMethods) != 1 {
		t.Fatalf("merged limits = %+v", key.Limits)
	}
	if _, err := f.app.toolKeyUpdate(f.ctx, map[string]any{"id": id, "read_only": nil, "allowed_methods": nil}); err != nil {
		t.Fatal(err)
	}
	if rec := f.call("POST", "/orders", secret, ""); rec.Code != 200 {
		t.Fatalf("after clear = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := f.app.toolKeyUpdate(f.ctx, map[string]any{"id": id}); err == nil {
		t.Fatal("empty update accepted")
	}
	if _, err := f.app.toolKeyRevoke(f.ctx, map[string]any{"id": float64(id)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.toolKeyUpdate(f.ctx, map[string]any{"id": id, "name": "again"}); err == nil {
		t.Fatal("revoked key updated")
	}
}

func TestKeyUpdateClosesWebSocketAndDropsTickets(t *testing.T) {
	f := newWSFixture(t, nil)
	keyID, secret := f.key(t)
	conn, resp, err := f.dial(t, "/api/stream/s1", "", keyHeader(secret))
	if err != nil {
		t.Fatalf("dial err=%v resp=%v", err, resp)
	}
	spare := f.ticket(t, secret)
	if _, err := f.app.toolKeyUpdate(f.ctx, map[string]any{"id": keyID, "name": "renamed"}); err != nil {
		t.Fatal(err)
	}
	expectClose(t, conn, wsCloseCredentialChanged, "credential changed")
	if _, resp, err := f.dial(t, "/api/stream/s1", "ticket="+spare, nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old ticket err=%v resp=%v", err, resp)
	}
	// The key itself still works, and its new limits apply to tickets.
	if _, _, err := f.dial(t, "/api/stream/s1", "", keyHeader(secret)); err != nil {
		t.Fatalf("redial: %v", err)
	}
	ticket := f.ticket(t, secret)
	if _, err := f.app.toolKeyUpdate(f.ctx, map[string]any{"id": keyID, "allowed_routes": []any{"GET /other/*"}}); err != nil {
		t.Fatal(err)
	}
	_ = ticket // dropped by the update
	if _, resp, err := f.dial(t, "/api/stream/s1", "", keyHeader(secret)); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("limited key err=%v resp=%v", err, resp)
	}
}

func TestWebSocketTicketRespectsKeyLimits(t *testing.T) {
	f := newWSFixture(t, nil)
	keyID, secret := f.key(t)
	if _, err := f.app.toolKeyUpdate(f.ctx, map[string]any{"id": keyID, "allowed_routes": []any{"POST /ws-ticket", "GET /api/stream/allowed"}}); err != nil {
		t.Fatal(err)
	}
	ticket := f.ticket(t, secret)
	if _, resp, err := f.dial(t, "/api/stream/other", "ticket="+ticket, nil); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("ticket to other route err=%v resp=%v", err, resp)
	}
	ticket = f.ticket(t, secret)
	if _, _, err := f.dial(t, "/api/stream/allowed", "ticket="+ticket, nil); err != nil {
		t.Fatalf("ticket to allowed route: %v", err)
	}
}
