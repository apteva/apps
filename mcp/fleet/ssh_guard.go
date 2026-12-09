package main

import (
	"context"

	sdk "github.com/apteva/app-sdk"
)

// connectedServerRefusals lists tools that manage a server's processes,
// data, binaries or domains. A tenant reached over Fleet's SSH tunnel is a
// server Fleet does not run, so these are refused for it up front with a
// clear message. Most already refuse kind=remote further down; this keeps
// the answer explicit for SSH tenants and survives refactors.
var connectedServerRefusals = map[string]string{
	"tenant_start":                  "start",
	"tenant_stop":                   "stop",
	"tenant_clone":                  "clone",
	"tenant_migrate":                "migrate",
	"tenant_migrate_finalize":       "migrate",
	"tenant_update":                 "replace the binaries of",
	"tenant_attach_domain":          "attach domains to",
	"tenant_domain_grant":           "delegate domains to",
	"tenant_domain_record_set":      "write DNS records for",
	"tenant_host_attach":            "route hostnames to",
	"tenant_ingress_prepare_direct": "manage ingress for",
	"tenant_ingress_verify":         "manage ingress for",
	"tenant_ingress_finalize":       "manage ingress for",
	"fleet_tenant_snapshot":         "snapshot",
	"fleet_tenant_restore":          "restore",
}

func (a *App) guardConnectedServers(tools []sdk.Tool) []sdk.Tool {
	for i := range tools {
		action, ok := connectedServerRefusals[tools[i].Name]
		if !ok {
			continue
		}
		t := &tools[i]
		check := func(args map[string]any) error {
			id := getStr(args, "tenant_id")
			if id == "" {
				id = getStr(args, "source_tenant_id")
			}
			if id == "" {
				return nil
			}
			tenant, _, err := a.store.get(id)
			if err != nil {
				return nil // let the tool report its own lookup error
			}
			return refuseForSSHTenant(tenant, action)
		}
		switch {
		case t.HandlerCtx != nil:
			inner := t.HandlerCtx
			t.HandlerCtx = func(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
				if err := check(args); err != nil {
					return nil, err
				}
				return inner(ctx, app, args)
			}
		case t.Handler != nil:
			inner := t.Handler
			t.Handler = func(app *sdk.AppCtx, args map[string]any) (any, error) {
				if err := check(args); err != nil {
					return nil, err
				}
				return inner(app, args)
			}
		}
	}
	return tools
}

// withCallAudit adds how Fleet reached the tenant to a remote_call or
// platform_call event. The caller (agent, app or user) is the event's actor.
func withCallAudit(t *Tenant, payload map[string]any) map[string]any {
	if t == nil {
		return payload
	}
	transport := t.Transport
	if transport == "" {
		transport = TransportURL
	}
	payload["transport"] = transport
	if t.UsesSSHTunnel() {
		payload["ssh_host"] = t.SSHHost
	}
	return payload
}
