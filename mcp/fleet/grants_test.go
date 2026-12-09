package main

import (
	"context"
	"regexp"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

// gateAllows mirrors the SDK's pre-handler check: substitute the tool's
// resource_from template, then ask the caller's grants. It lets the test
// prove Fleet's manifest templates and the platform's matcher agree.
func gateAllows(t *testing.T, m *sdk.Manifest, c *sdk.Caller, tool string, args map[string]any) bool {
	t.Helper()
	for _, spec := range m.Provides.MCPTools {
		if spec.Name != tool {
			continue
		}
		if spec.Requires == "" {
			return true
		}
		missing := false
		resource := regexp.MustCompile(`\{arg\.([a-z_]+)(\??)\}`).ReplaceAllStringFunc(spec.ResourceFrom, func(expr string) string {
			sub := regexp.MustCompile(`\{arg\.([a-z_]+)(\??)\}`).FindStringSubmatch(expr)
			v, ok := args[sub[1]]
			if !ok {
				if sub[2] != "?" {
					missing = true
				}
				return ""
			}
			return v.(string)
		})
		if missing {
			return false
		}
		return c.Allows(spec.Requires, resource)
	}
	t.Fatalf("tool %s not in manifest", tool)
	return false
}

func fleetManifest(t *testing.T) *sdk.Manifest {
	t.Helper()
	m, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestEveryAgentToolNamesAPermission(t *testing.T) {
	m := fleetManifest(t)
	code := map[string]bool{}
	for _, tool := range (&App{}).mcpTools() {
		code[tool.Name] = true
	}
	for _, spec := range m.Provides.MCPTools {
		delete(code, spec.Name)
		if spec.Name == "tenant_list" {
			if spec.Requires != "" {
				t.Fatal("tenant_list filters by grant itself and must not be gated on a single resource")
			}
			continue
		}
		if spec.Requires == "" {
			t.Errorf("%s has no requires: agents could call it whatever their grants say", spec.Name)
		}
	}
	for name := range code {
		t.Errorf("%s is registered in code but missing from the manifest, so the SDK cannot gate it", name)
	}
}

func TestFleetGrantsScopeAnAgentToOneProject(t *testing.T) {
	m := fleetManifest(t)
	agent := &sdk.Caller{
		AgentID:       42,
		DefaultEffect: "deny",
		Resources:     m.Provides.Resources,
		Grants: []sdk.Grant{
			{Effect: "allow", Permission: permTenantAppsCall, Resource: "tenant_app/tnt_flexy/proj_staging/*"},
			{Effect: "allow", Permission: permTenantAppsRead, Resource: "tenant_app/tnt_flexy/proj_staging/*"},
		},
	}
	call := func(args map[string]any) bool { return gateAllows(t, m, agent, "tenant_app_call", args) }
	if !call(map[string]any{"tenant_id": "tnt_flexy", "project_id": "proj_staging", "app": "code", "tool": "repos_list"}) {
		t.Fatal("granted project refused")
	}
	for name, args := range map[string]map[string]any{
		"other project":      {"tenant_id": "tnt_flexy", "project_id": "proj_prod", "app": "code"},
		"default project":    {"tenant_id": "tnt_flexy", "app": "code"},
		"other tenant":       {"tenant_id": "tnt_other", "project_id": "proj_staging", "app": "code"},
		"project in app arg": {"tenant_id": "tnt_flexy", "project_id": "proj_staging/x", "app": "code"},
	} {
		if call(args) {
			t.Errorf("%s: allowed", name)
		}
	}
	if !gateAllows(t, m, agent, "tenant_app_tools", map[string]any{"tenant_id": "tnt_flexy", "project_id": "proj_staging", "app": "code"}) {
		t.Fatal("tenant_app_tools refused in the granted project")
	}
	if gateAllows(t, m, agent, "tenant_app_tools", map[string]any{"tenant_id": "tnt_flexy", "project_id": "proj_staging"}) {
		t.Fatal("listing every app's tools must name an app")
	}
	if gateAllows(t, m, agent, "tenant_run_remote", map[string]any{"tenant_id": "tnt_flexy", "app": "code"}) {
		t.Fatal("tenant_run_remote has no project, so a project grant must not reach it")
	}
	for _, tool := range []string{"tenant_delete", "tenant_platform_call", "tenant_get", "tenant_reveal_api_key", "tenant_ssh_rotate_key", "tenant_set_management"} {
		if gateAllows(t, m, agent, tool, map[string]any{"tenant_id": "tnt_flexy"}) {
			t.Errorf("%s allowed with only an app-call grant", tool)
		}
	}
	for _, tool := range []string{"tenant_connect", "tenant_ssh_prepare", "tenant_contain_all", "fleet_incident_report"} {
		if gateAllows(t, m, agent, tool, map[string]any{}) {
			t.Errorf("%s allowed for an agent without fleet.admin", tool)
		}
	}
	// Operators (no caller) are never gated.
	if !gateAllows(t, m, nil, "tenant_delete", map[string]any{"tenant_id": "tnt_flexy"}) {
		t.Fatal("operator call gated")
	}
}

func TestTenantListShowsAgentsOnlyGrantedTenants(t *testing.T) {
	app, ctx := newTestApp(t)
	a := seedTenant(t, app, "alpha", StatusActive)
	b := seedTenant(t, app, "beta", StatusActive)
	_ = b
	agent := &sdk.Caller{AgentID: 7, DefaultEffect: "deny", Grants: []sdk.Grant{
		{Effect: "allow", Permission: permTenantAppsCall, Resource: "tenant_app/" + a + "/proj_x/*"},
	}}
	res, err := app.toolListCtx(sdk.WithCaller(context.Background(), agent), ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	list := res.(map[string]any)["tenants"].([]*Tenant)
	if len(list) != 1 || list[0].ID != a {
		t.Fatalf("agent sees %d tenants", len(list))
	}
	res, _ = app.toolListCtx(context.Background(), ctx, map[string]any{})
	if n := res.(map[string]any)["count"].(int); n != 2 {
		t.Fatalf("operator sees %d tenants", n)
	}
	// An install still on the default "allow" leaves agents unrestricted.
	open := &sdk.Caller{AgentID: 7, DefaultEffect: "allow"}
	res, _ = app.toolListCtx(sdk.WithCaller(context.Background(), open), ctx, map[string]any{})
	if n := res.(map[string]any)["count"].(int); n != 2 {
		t.Fatalf("allow-by-default agent sees %d tenants", n)
	}
	for pattern, want := range map[string]bool{
		"tenant_app/" + a + "/p/*": true, "tenant/" + a: true, "tenant_app/*/p/*": true, "**": true,
		"tenant_app/tnt_zzz/p/*": false, "folder/x": false,
	} {
		if got := grantReachesTenant(pattern, a); got != want {
			t.Errorf("grantReachesTenant(%q) = %v", pattern, got)
		}
	}
	if !strings.HasPrefix(a, "tnt_") {
		t.Fatalf("unexpected id %s", a)
	}
}
