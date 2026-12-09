package main

// Agent access to Fleet uses the platform's generic grants. The manifest
// declares two resource types and six permissions, and every tool names the
// permission it needs (provides.mcp_tools[].requires); the SDK checks the
// calling agent's grants before the handler runs. Operators set the Fleet
// install's default effect to deny and grant an agent, for example:
//
//	tenant_apps.call  tenant_app/tnt_abc/proj_staging/*   call any app in one project
//	tenant_apps.read  tenant_app/tnt_abc/*/code           list Code's tools in any project
//	tenants.view      tenant/tnt_abc                      read that tenant
//
// Operators (no caller), sibling apps and delegated users are not gated here.
// The only Fleet-side rule is tenant_list, which has no single resource to
// check: an agent sees just the tenants one of its grants reaches.

import (
	"context"
	"net/http"
	"path"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

const (
	permTenantsView    = "tenants.view"
	permTenantAppsRead = "tenant_apps.read"
	permTenantAppsCall = "tenant_apps.call"
	permTenantsPlat    = "tenants.platform"
	permTenantsManage  = "tenants.manage"
)

func agentCaller(c *sdk.Caller) bool { return c != nil && c.AgentID > 0 }

// callerSeesTenant reports whether an agent's grants reach the tenant at
// all. Non-agent callers see every tenant.
func callerSeesTenant(c *sdk.Caller, tenantID string) bool {
	if !agentCaller(c) {
		return true
	}
	if c.Allows(permTenantsView, "tenant/"+tenantID) {
		return true
	}
	for _, g := range c.Grants {
		if g.Effect != "allow" {
			continue
		}
		switch g.Permission {
		case "*", permTenantAppsRead, permTenantAppsCall, permTenantsPlat, permTenantsManage:
		default:
			continue
		}
		if grantReachesTenant(g.Resource, tenantID) {
			return true
		}
	}
	return false
}

// grantReachesTenant matches the tenant segment of a tenant/ or tenant_app/
// grant pattern. Deny rules still apply per call; this only decides listing.
func grantReachesTenant(pattern, tenantID string) bool {
	if pattern == "*" || strings.HasPrefix(pattern, "**") {
		return true
	}
	var rest string
	switch {
	case strings.HasPrefix(pattern, "tenant_app/"):
		rest = strings.TrimPrefix(pattern, "tenant_app/")
	case strings.HasPrefix(pattern, "tenant/"):
		rest = strings.TrimPrefix(pattern, "tenant/")
	default:
		return false
	}
	seg, _, _ := strings.Cut(rest, "/")
	if strings.HasPrefix(seg, "**") {
		return true
	}
	ok, err := path.Match(seg, tenantID)
	return err == nil && ok
}

func (a *App) toolListCtx(ctx context.Context, appCtx *sdk.AppCtx, args map[string]any) (any, error) {
	res, err := a.toolList(appCtx, args)
	if err != nil {
		return nil, err
	}
	caller := sdk.CallerFrom(ctx)
	if !agentCaller(caller) {
		return res, nil
	}
	m := res.(map[string]any)
	all := m["tenants"].([]*Tenant)
	visible := make([]*Tenant, 0, len(all))
	for _, t := range all {
		if callerSeesTenant(caller, t.ID) {
			visible = append(visible, t)
		}
	}
	return map[string]any{"tenants": visible, "count": len(visible)}, nil
}

// httpGrantTenants feeds the dashboard's grant picker for the tenant
// resource type.
func (a *App) httpGrantTenants(w http.ResponseWriter, _ *http.Request) {
	list, err := a.store.list(map[string]string{})
	if err != nil {
		writeJSONErr(w, http.StatusInternalServerError, err)
		return
	}
	items := make([]map[string]any, 0, len(list))
	for _, t := range list {
		label := t.Slug
		if t.ClientRef != "" {
			label += " (" + t.ClientRef + ")"
		}
		items = append(items, map[string]any{"id": "tenant/" + t.ID, "label": label})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
