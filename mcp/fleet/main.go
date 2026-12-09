// Apteva Fleet — control plane for a fleet of client apteva instances.
// v0.1 spawns each tenant as a local apteva process on the parent host
// with its own --data-dir + --port. Zero cross-app deps.
package main

import (
	"context"
	_ "embed"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

//go:embed apteva.yaml
var manifestYAML string

type App struct {
	store *store
	keys  *keyring

	// procs tracks PIDs of locally-spawned tenants in memory. Lost on
	// fleet restart — the OnMount reconciler reattaches by probing
	// each local tenant's port instead of trying to recover PIDs.
	procMu            sync.Mutex
	procs             map[string]*tenantProc
	opMu              sync.Mutex
	operations        map[string]string
	connectedUpdateMu sync.Mutex

	// publicHost is the host name shown to operators in API responses
	// and the panel. Determined once at OnMount via detectPublicHost
	// (UDP-dial trick to 8.8.8.8 reads back the outbound interface IP),
	// then frozen for the process lifetime — we don't expect the host's
	// outbound interface to change at runtime. Falls back to "localhost"
	// when network detection fails (offline dev box, locked-down VPS).
	publicHost string

	transferMu         sync.Mutex
	transfers          map[string]*tenantTransfer
	transferSecret     []byte
	metaMu             sync.Mutex
	metaCache          map[string]metaCacheEntry
	hostedTunnelMu     sync.Mutex
	hostedTunnels      map[hostedTunnelKey]int
	dirtyTunnels       map[hostedTunnelKey]bool
	sshTunnelOnce      sync.Once
	sshTunnelSet       *sshTunnels
	startupRetryDelays []time.Duration
	runtimeMu          sync.Mutex
	runtimeReady       map[int64]time.Time
	a2aMu              sync.Mutex
	a2aReconciled      map[string]string
	a2aLocks           map[string]*sync.Mutex
	a2aLastSweep       time.Time
}

// globalCtx captures the platform context at OnMount so HTTP handlers
// (which don't get a ctx parameter from the SDK) can issue cross-app
// calls. Same pattern deploy uses.
var globalCtx *sdk.AppCtx

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("fleet requires a db block")
	}
	k, err := loadKeyring(ctx)
	if err != nil {
		return err
	}
	a.keys = k
	a.store = &store{db: ctx.AppDB()}
	a.procs = map[string]*tenantProc{}
	a.operations = map[string]string{}
	a.metaCache = map[string]metaCacheEntry{}
	a.hostedTunnels = map[hostedTunnelKey]int{}
	a.dirtyTunnels = map[hostedTunnelKey]bool{}
	a.runtimeReady = map[int64]time.Time{}
	a.a2aReconciled = map[string]string{}
	a.a2aLocks = map[string]*sync.Mutex{}
	if err := a.initTransferState(); err != nil {
		return err
	}
	a.publicHost = detectPublicHost()
	globalCtx = ctx
	ctx.Logger().Info("fleet mounted", "data_root", localDataRoot(), "public_host", a.publicHost)
	return nil
}

// OnUnmount is the platform's graceful-shutdown hook. We do NOT kill
// tenant children on fleet shutdown — children are spawned with their
// own process group so they survive a fleet restart. Operators stop
// tenants explicitly via tenant_stop.
func (a *App) OnUnmount(ctx *sdk.AppCtx) error {
	a.hostedTunnelMu.Lock()
	keys := make([]hostedTunnelKey, 0, len(a.hostedTunnels))
	for key := range a.hostedTunnels {
		keys = append(keys, key)
	}
	a.hostedTunnels = map[hostedTunnelKey]int{}
	a.dirtyTunnels = map[hostedTunnelKey]bool{}
	a.hostedTunnelMu.Unlock()
	for _, key := range keys {
		a.closeHostedTunnel(ctx, key.InstanceID, key.TargetPort)
	}
	a.tunnels().closeAll()
	return nil
}

func (a *App) HTTPRoutes() []sdk.Route {
	// /health is registered by the SDK framework itself (see app-sdk
	// run.go); declaring another here panics on duplicate ServeMux
	// pattern registration.
	//
	// /tenants/ is a tail-prefix route; we dispatch on the sub-path
	// inside httpTenantItem so /tenants/<id>, /tenants/<id>/attach-domain,
	// and /tenants/<id>/update can all share one ServeMux pattern.
	return []sdk.Route{
		{Method: http.MethodGet, Pattern: "/tenants", Handler: fleetAuthenticated(a.httpList)},
		{Method: http.MethodGet, Pattern: "/grant-resources/tenants", Handler: fleetAuthenticated(a.httpGrantTenants)},
		{Pattern: "/tenants/", Handler: fleetAuthenticated(a.httpTenantItem)},
		{Pattern: "/maintenance", Handler: fleetAuthenticated(a.httpMaintenance)},
		{Pattern: "/dns/", Handler: a.httpDelegatedDNS, NoAuth: true},
		{Pattern: "/transfers/", Handler: a.httpTransfer, NoAuth: true},
		{Method: http.MethodPost, Pattern: "/provider-grants/", Handler: a.httpProviderGrantExecute, NoAuth: true},
		{Method: http.MethodGet, Pattern: "/_meta", Handler: fleetAuthenticated(a.httpMeta)},
	}
}

// httpTenantItem dispatches /tenants/<id>[/sub] to the right handler.
// Putting sub-routes under one ServeMux entry avoids the SDK's "one
// pattern per route" friction without giving up clean URLs.
func (a *App) httpTenantItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/tenants/")
	id, sub, _ := strings.Cut(rest, "/")
	if id == "" {
		writeJSONErr(w, http.StatusBadRequest, errors.New("tenant id required"))
		return
	}
	switch sub {
	case "":
		a.httpGet(w, r)
	case "attach-domain":
		a.httpAttachDomain(w, r)
	case "detach-domain":
		a.httpDetachDomain(w, r)
	case "update":
		a.httpUpdate(w, r)
	case "connected-update":
		a.httpConnectedUpdate(w, r, id)
	case "migrate":
		a.httpMigrate(w, r)
	case "reveal-api-key":
		a.httpRevealAPIKey(w, r)
	case "recover-operation":
		fleetAuthenticated(a.httpRecoverOperation)(w, r)
	case "resume-setup":
		fleetAuthenticated(a.httpSetupRecovery)(w, r)
	case "reset-admin-password":
		a.httpResetAdminPassword(w, r)
	default:
		writeJSONErr(w, http.StatusNotFound, errors.New("no such sub-resource: "+sub))
	}
}

func (a *App) MCPTools() []sdk.Tool {
	return stampCallerActors(a.guardConnectedServers(a.mcpTools()))
}

func (a *App) mcpTools() []sdk.Tool {
	return []sdk.Tool{
		{
			Name:        "tenant_create",
			Description: "Spawn a new apteva tenant and optionally import/apply a parent project template. Default behavior (instance_id=0): local process on the parent host; pass instance_id>0 for an Instances VPS. Auto-setup returns one-shot admin credentials. Args: slug, owner_email, template_id?, project_description?, source_project_id?, instance_id?, port?, apteva_version?, apteva_bin?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"slug":                map[string]any{"type": "string"},
					"owner_email":         map[string]any{"type": "string"},
					"instance_id":         map[string]any{"type": "integer"},
					"port":                map[string]any{"type": "integer"},
					"apteva_version":      map[string]any{"type": "string"},
					"apteva_bin":          map[string]any{"type": "string"},
					"template_id":         map[string]any{"type": "string"},
					"project_description": map[string]any{"type": "string"},
					"source_project_id":   map[string]any{"type": "string"},
				},
				"required": []string{"slug", "owner_email"},
			},
			Handler: a.toolCreate,
		},
		{
			Name:        "tenant_template_list",
			Description: "List parent-project setup templates Fleet may copy into tenants. Built-ins are included by default. Args: source_project_id?, include_system?",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"source_project_id": map[string]any{"type": "string"},
					"include_system":    map[string]any{"type": "boolean"},
				},
			},
			Handler: a.toolTenantTemplateList,
		},
		{
			Name:        "tenant_apply_template",
			Description: "Read a parent-project template, import an exact snapshot into an active tenant project, and apply its apps, agents, and dashboard. Args: tenant_id, template_id, project_description?, source_project_id?, target_project_id?",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":           map[string]any{"type": "string"},
					"template_id":         map[string]any{"type": "string"},
					"project_description": map[string]any{"type": "string"},
					"source_project_id":   map[string]any{"type": "string"},
					"target_project_id":   map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id", "template_id"},
			},
			Handler: a.toolTenantApplyTemplate,
		},
		{
			Name:        "tenant_clone",
			Description: "Clone a Fleet-managed tenant without stopping or modifying the source. Hosted-to-hosted copies stream directly with resumable rsync and sqlite3_rsync; no full source-side staging directory is created. The clone has no domains and is stopped by default. Its first tenant_start is a quarantine-only rehearsal; call tenant_start again to activate after validation. Args: source_tenant_id (required), slug (required), owner_email? (defaults to source), instance_id? (default source host; 0 = local parent, >0 = Instances VPS), port?, start? (default false; true performs the quarantine rehearsal now and leaves it stopped).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"source_tenant_id": map[string]any{"type": "string"},
					"slug":             map[string]any{"type": "string"},
					"owner_email":      map[string]any{"type": "string"},
					"instance_id":      map[string]any{"type": "integer"},
					"port":             map[string]any{"type": "integer"},
					"start":            map[string]any{"type": "boolean"},
				},
				"required": []string{"source_tenant_id", "slug"},
			},
			Handler: a.toolClone,
		},
		{
			Name:        "tenant_attach_key",
			Description: "Finish admin-driven setup. After tenant_create returns status=setup_pending and the operator has (1) opened the setup URL, (2) registered an admin email + password using the setup_token, and (3) generated an api_key on the tenant dashboard — call this with the api_key to flip the tenant to active. Validates by GETing /api/auth/status with the key. Args: tenant_id, api_key.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"api_key":   map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id", "api_key"},
			},
			Handler: a.toolAttachKey,
		},
		{
			Name:        "tenant_connect",
			Description: "Register an existing apteva-server as a tenant. Either base_url (reached over the network) or ssh_registration_id + expected_host_key (reached only through Fleet's SSH tunnel; run tenant_ssh_prepare first). Verifies api_key against /api/health before persisting. Args: base_url? | ssh_registration_id + expected_host_key, api_key, owner_email, slug?, management? (client_server_managed_by_us|client_managed), client_ref?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"base_url":            map[string]any{"type": "string"},
					"ssh_registration_id": map[string]any{"type": "string", "description": "From tenant_ssh_prepare."},
					"expected_host_key":   map[string]any{"type": "string", "description": "The server's SHA256 host key fingerprint(s), as printed by ssh-keygen -lf."},
					"api_key":             map[string]any{"type": "string"},
					"owner_email":         map[string]any{"type": "string"},
					"slug":                map[string]any{"type": "string"},
					"management":          map[string]any{"type": "string", "enum": []string{ManagementClientServerUs, ManagementClient}},
					"client_ref":          map[string]any{"type": "string"},
				},
				"required": []string{"api_key", "owner_email"},
			},
			Handler: a.toolConnect,
		},
		{
			Name:        "tenant_ssh_prepare",
			Description: "Start connecting a server whose API is private. Fleet generates an SSH key and returns the restricted authorized_keys line (port forwarding to 127.0.0.1:remote_port only, no shell) plus setup commands for a nologin account. Args: ssh_host, ssh_port? (22), ssh_user? (apteva-tunnel), remote_port? (5280).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ssh_host":    map[string]any{"type": "string"},
					"ssh_port":    map[string]any{"type": "integer"},
					"ssh_user":    map[string]any{"type": "string"},
					"remote_port": map[string]any{"type": "integer"},
				},
				"required": []string{"ssh_host"},
			},
			Handler: a.toolSSHPrepare,
		},
		{
			Name:        "tenant_ssh_update",
			Description: "Change an SSH tenant's pinned host key or SSH address after checking the new settings work. The only way to clear a host key mismatch. Args: tenant_id, expected_host_key?, ssh_host?, ssh_port?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":         map[string]any{"type": "string"},
					"expected_host_key": map[string]any{"type": "string"},
					"ssh_host":          map[string]any{"type": "string"},
					"ssh_port":          map[string]any{"type": "integer"},
				},
				"required": []string{"tenant_id"},
			},
			Handler: a.toolSSHUpdate,
		},
		{
			Name:        "tenant_ssh_rotate_key",
			Description: "Replace Fleet's SSH key for a tenant. First call returns the new authorized_keys line; after installing it, call again with confirm=true to switch and get the command that removes the old line. Args: tenant_id, confirm?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"confirm":   map[string]any{"type": "boolean"},
				},
				"required": []string{"tenant_id"},
			},
			Handler: a.toolSSHRotateKey,
		},
		{
			Name:        "tenant_set_management",
			Description: "Label who manages a tenant's server. client_managed tenants refuse updates and platform calls; app calls stay allowed. Args: tenant_id, management (fleet_managed|client_server_managed_by_us|client_managed), client_ref?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":  map[string]any{"type": "string"},
					"management": map[string]any{"type": "string", "enum": []string{ManagementFleet, ManagementClientServerUs, ManagementClient}},
					"client_ref": map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id", "management"},
			},
			Handler: a.toolSetManagement,
		},
		{
			Name:        "tenant_list",
			Description: "List tenants. Agents see only tenants their grants cover. Args: status?, owner_email?, version?, kind?, transport? (url|ssh_tunnel), management?, client_ref?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status":      map[string]any{"type": "string"},
					"owner_email": map[string]any{"type": "string"},
					"version":     map[string]any{"type": "string"},
					"kind":        map[string]any{"type": "string"},
					"transport":   map[string]any{"type": "string"},
					"management":  map[string]any{"type": "string"},
					"client_ref":  map[string]any{"type": "string"},
				},
			},
			HandlerCtx: a.toolListCtx,
		},
		{
			Name:        "tenant_get",
			Description: "Fetch one tenant + last 20 events. Args: tenant_id.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"tenant_id": map[string]any{"type": "string"}},
				"required":   []string{"tenant_id"},
			},
			Handler: a.toolGet,
		},
		{
			Name:        "tenant_start",
			Description: "Start a stopped local tenant. For an unvalidated clone, the first call runs a quarantine-only rehearsal and leaves it stopped; call again to activate after validation. Other tenants re-spawn normally at the existing port and data dir. Returns an error for remote-connected tenants. Args: tenant_id.",
			InputSchema: idOnlySchema(),
			Handler:     a.toolStart,
		},
		{
			Name:        "tenant_stop",
			Description: "Stop a running local tenant: SIGTERM → wait 10s → SIGKILL. For remote tenants this is registry-only (marks suspended). Args: tenant_id.",
			InputSchema: idOnlySchema(),
			Handler:     a.toolStop,
		},
		{
			Name:        "tenant_delete",
			Description: "Stop and remove a tenant. For local tenants, also wipes the data dir — only when confirm=true. Args: tenant_id, confirm? (required to wipe data dir).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"confirm":   map[string]any{"type": "boolean"},
				},
				"required": []string{"tenant_id"},
			},
			Handler: a.toolDelete,
		},
		{
			Name:        "tenant_run_remote",
			Description: "Proxy an MCP tool call to a tenant. Args: tenant_id, app (tenant-side app name), tool, input.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"app":       map[string]any{"type": "string"},
					"tool":      map[string]any{"type": "string"},
					"input":     map[string]any{"type": "object"},
				},
				"required": []string{"tenant_id", "app", "tool"},
			},
			Handler: a.toolRunRemote,
		},
		{
			Name:        "tenant_inventory",
			Description: "Read tenant-local platform inventory through the tenant API. Returns tenant metadata, Fleet domain/provider grants, and best-effort tenant projects/apps/agents/connections/MCP servers. Args: tenant_id, project_id?, include_users?, include_catalog?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":       map[string]any{"type": "string"},
					"project_id":      map[string]any{"type": "string"},
					"include_users":   map[string]any{"type": "boolean"},
					"include_catalog": map[string]any{"type": "boolean"},
				},
				"required": []string{"tenant_id"},
			},
			Handler: a.toolTenantInventory,
		},
		{
			Name:        "tenant_platform_call",
			Description: "Generic allowlisted tenant platform operation. Resources: apps, agents, projects, users, integrations, connections, mcp_servers. Args: tenant_id, resource, action, arguments?. Destructive actions require confirm=true inside arguments.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"resource":  map[string]any{"type": "string"},
					"action":    map[string]any{"type": "string"},
					"arguments": map[string]any{"type": "object"},
				},
				"required": []string{"tenant_id", "resource", "action"},
			},
			Handler: a.toolTenantPlatformCall,
		},
		{
			Name:        "tenant_app_tools",
			Description: "List MCP tools exposed by an installed tenant app. Use install_id to disambiguate multiple installs of the same app. Args: tenant_id, app?, install_id?, project_id?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":  map[string]any{"type": "string"},
					"app":        map[string]any{"type": "string"},
					"install_id": map[string]any{"type": "integer"},
					"project_id": map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id"},
			},
			Handler: a.toolTenantAppTools,
		},
		{
			Name:        "tenant_app_call",
			Description: "Call an MCP tool exposed by an installed tenant app. Use install_id or project_id to disambiguate multiple installs. Args: tenant_id, app, tool, arguments?, input?, install_id?, project_id?, timeout_ms? (1–300000). Functions deployments default to 150 seconds; other calls to 10 seconds. Parent cancellation always applies.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":  map[string]any{"type": "string"},
					"app":        map[string]any{"type": "string"},
					"tool":       map[string]any{"type": "string"},
					"arguments":  map[string]any{"type": "object"},
					"input":      map[string]any{"type": "object"},
					"install_id": map[string]any{"type": "integer"},
					"project_id": map[string]any{"type": "string"},
					"timeout_ms": map[string]any{"type": "integer", "minimum": 1, "maximum": 300000},
				},
				"required": []string{"tenant_id", "app", "tool"},
			},
			HandlerCtx: a.toolTenantAppCallContext,
		},
		{
			Name:        "tenant_attach_domain",
			Description: "Attach a public hostname to a tenant. Two modes: (1) manage_dns=true (default) — Domains app writes the DNS record, then Fleet registers server-native ingress/cert intent; needs the apex registered in the Domains catalog. (2) manage_dns=false — client already pointed DNS at this machine; Fleet skips registrar writes and only registers ingress. Idempotent; partial-failure tolerant. Args: tenant_id, fqdn, manage_dns? (default true), target? (DNS-mode only; defaults to fleet's public_host), type? (DNS-mode only; A or CNAME; inferred from target), ttl?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":  map[string]any{"type": "string"},
					"fqdn":       map[string]any{"type": "string"},
					"manage_dns": map[string]any{"type": "boolean"},
					"target":     map[string]any{"type": "string"},
					"type":       map[string]any{"type": "string"},
					"ttl":        map[string]any{"type": "integer"},
				},
				"required": []string{"tenant_id", "fqdn"},
			},
			Handler: a.toolAttachDomain,
		},
		{
			Name:        "tenant_domain_grant",
			Description: "Delegate a base domain to a tenant for tenant-local apps. Fleet writes the base + wildcard DNS records; application hostnames are registered individually with tenant_host_attach. Args: tenant_id, domain, target?, type? (A|CNAME), ttl?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"domain":    map[string]any{"type": "string"},
					"target":    map[string]any{"type": "string"},
					"type":      map[string]any{"type": "string"},
					"ttl":       map[string]any{"type": "integer"},
				},
				"required": []string{"tenant_id", "domain"},
			},
			Handler: a.toolDomainGrant,
		},
		{
			Name:        "tenant_domain_list",
			Description: "List Fleet domain grants. Args: tenant_id? (optional filter).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
				},
			},
			Handler: a.toolDomainGrantList,
		},
		{
			Name:        "tenant_domain_revoke",
			Description: "Revoke a Fleet domain grant: remove linked exact-host ingress, delete DNS records, and remove the grant. Args: tenant_id, domain.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"domain":    map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id", "domain"},
			},
			Handler: a.toolDomainGrantRevoke,
		},
		{
			Name:        "tenant_host_attach",
			Description: "Register one exact application hostname against a tenant's current ingress target. Fleet persists the mapping and refreshes it whenever a hosted tunnel changes. DNS is not modified. An active covering domain grant is linked automatically; domain_grant_id can select one explicitly. Existing manual exact routes can be adopted by calling this tool. Args: tenant_id, hostname, domain_grant_id?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":       map[string]any{"type": "string"},
					"hostname":        map[string]any{"type": "string"},
					"domain_grant_id": map[string]any{"type": "integer"},
				},
				"required": []string{"tenant_id", "hostname"},
			},
			Handler: a.toolTenantHostAttach,
		},
		{
			Name:        "tenant_host_list",
			Description: "List exact tenant host mappings and their ingress reconciliation status. Args: tenant_id? (optional filter).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
				},
			},
			Handler: a.toolTenantHostList,
		},
		{
			Name:        "tenant_host_remove",
			Description: "Remove one exact tenant hostname from parent ingress and Fleet persistence without changing DNS or tenant data. Args: tenant_id, hostname.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"hostname":  map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id", "hostname"},
			},
			Handler: a.toolTenantHostRemove,
		},
		{
			Name:        "tenant_ingress_prepare_direct",
			Description: "Prepare a hosted tenant for direct ingress on its Instances host. Opens host HTTP/HTTPS firewall services, restarts the tenant with native ingress, and repoints Fleet-managed DNS while retaining parent routes. Client-managed DNS must be pointed to the returned target_ip. Args: tenant_id.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id"},
			},
			Handler: a.toolIngressPrepareDirect,
		},
		{
			Name:        "tenant_ingress_verify",
			Description: "Verify a prepared hosted tenant's DNS targets, public HTTPS, native listeners, and recorded tenant-local application routes. Args: tenant_id.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"tenant_id": map[string]any{"type": "string"}},
				"required":   []string{"tenant_id"},
			},
			Handler: a.toolIngressVerify,
		},
		{
			Name:        "tenant_ingress_finalize",
			Description: "Re-run direct-ingress verification and remove parent ingress routes only after every check passes. Args: tenant_id.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"tenant_id": map[string]any{"type": "string"}},
				"required":   []string{"tenant_id"},
			},
			Handler: a.toolIngressFinalize,
		},
		{
			Name:        "tenant_ingress_rollback",
			Description: "Restore parent routes and Fleet-managed DNS for a hosted direct-ingress tenant. The first call preserves native ingress during DNS TTL; call again with confirm_disable=true after the TTL to restart in parent mode. Args: tenant_id, confirm_disable?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":       map[string]any{"type": "string"},
					"confirm_disable": map[string]any{"type": "boolean"},
				},
				"required": []string{"tenant_id"},
			},
			Handler: a.toolIngressRollback,
		},
		{
			Name:        "tenant_domain_record_set",
			Description: "Proxy a DNS upsert for a tenant-owned inherited domain. Intended for the tenant Domains facade. Validates the record is under a Fleet grant, then writes through the parent Domains app. Args: tenant_id, domain, name, type, value, ttl?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"domain":    map[string]any{"type": "string"},
					"name":      map[string]any{"type": "string"},
					"type":      map[string]any{"type": "string"},
					"value":     map[string]any{"type": "string"},
					"ttl":       map[string]any{"type": "integer"},
				},
				"required": []string{"tenant_id", "domain", "name", "type", "value"},
			},
			Handler: a.toolDomainRecordSet,
		},
		{
			Name:        "tenant_domain_record_delete",
			Description: "Proxy a DNS delete for a tenant-owned inherited domain. Intended for the tenant Domains facade. Validates the record is under a Fleet grant, then deletes through the parent Domains app. Args: tenant_id, domain, name, type.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"domain":    map[string]any{"type": "string"},
					"name":      map[string]any{"type": "string"},
					"type":      map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id", "domain", "name", "type"},
			},
			Handler: a.toolDomainRecordDelete,
		},
		{
			Name:        "tenant_provider_grant",
			Description: "Expose a parent integration connection inside a tenant as a tenant-local virtual connection. Generic provider delegation with optional tenant app binding and constraints. Args: tenant_id, project_id, app_slug, parent_connection_id, grant_id?, name?, tenant_install_id?, tenant_role?, allowed_tools?, allowed_domains?, allowed_from?, metadata?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":            map[string]any{"type": "string"},
					"project_id":           map[string]any{"type": "string"},
					"app_slug":             map[string]any{"type": "string"},
					"parent_connection_id": map[string]any{"type": "integer"},
					"grant_id":             map[string]any{"type": "string"},
					"name":                 map[string]any{"type": "string"},
					"tenant_install_id":    map[string]any{"type": "integer"},
					"tenant_role":          map[string]any{"type": "string"},
					"allowed_tools":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"allowed_domains":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"allowed_from":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"metadata":             map[string]any{"type": "object"},
				},
				"required": []string{"tenant_id", "project_id", "app_slug", "parent_connection_id"},
			},
			Handler: a.toolProviderGrant,
		},
		{
			Name:        "tenant_provider_grant_list",
			Description: "List delegated provider/integration grants. Args: tenant_id? (optional filter).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
				},
			},
			Handler: a.toolProviderGrantList,
		},
		{
			Name:        "tenant_provider_grant_revoke",
			Description: "Revoke a delegated provider/integration grant, unbind the tenant app role when known, and delete the tenant virtual connection. Args: tenant_id, grant_id.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"grant_id":  map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id", "grant_id"},
			},
			Handler: a.toolProviderGrantRevoke,
		},
		{
			Name:        "tenant_migrate",
			Description: "Move a Fleet-managed tenant between the local parent host and Instances VPS hosts. Cold migration: stops the source apteva-server, transfers the data dir, boots and health-checks the target, then re-points the route. Set retain_source=true to leave the stopped source data intact until tenant_migrate_finalize. On failure before commit, the source is restarted and the row remains unchanged. Args: tenant_id, instance_id (0 = local parent, >0 = Instances row id), port?, retain_source?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":     map[string]any{"type": "string"},
					"instance_id":   map[string]any{"type": "integer"},
					"port":          map[string]any{"type": "integer"},
					"retain_source": map[string]any{"type": "boolean"},
				},
				"required": []string{"tenant_id", "instance_id"},
			},
			Handler: a.toolMigrate,
		},
		{
			Name:        "tenant_migrate_finalize",
			Description: "Inspect or permanently remove the stopped source retained by tenant_migrate. Omit confirm for a read-only preview; confirm=true permanently deletes only the recorded old host/path after verifying it is not the tenant's current location. Args: tenant_id, confirm?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"confirm":   map[string]any{"type": "boolean"},
				},
				"required": []string{"tenant_id"},
			},
			Handler: a.toolMigrateFinalize,
		},
		{
			Name:        "tenant_detach_domain",
			Description: "Clear a tenant's domain link: best-effort DNS record delete when Fleet owns the record, server-native ingress unregister, and local clear. Local clear runs even on remote failure. Args: tenant_id.",
			InputSchema: idOnlySchema(),
			Handler:     a.toolDetachDomain,
		},
		{
			Name:        "tenant_update",
			Description: "Update a tenant's Apteva version. Stable-host tenants deploy through the private host protocol, retaining progress and verifying the serving version and active slot; retry the same version to reconcile an interrupted deployment. Legacy tenants restart with exact binaries and compatibility-gated rollback. Stopped tenants only prepare the target until tenant_start. Args: tenant_id, version?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"version":   map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id"},
			},
			Handler: a.toolUpdate,
		},
		{
			Name:        "tenant_check_updates",
			Description: "Read-only: return npm's apteva@latest plus every local tenant whose current_version is behind. Args: (none).",
			InputSchema: map[string]any{"type": "object"},
			Handler:     a.toolCheckUpdates,
		},
		{
			Name:        "tenant_set_target_version",
			Description: "Pin a tenant's desired apteva version without applying — the panel surfaces drift between current and target. Pass empty version to clear. Args: tenant_id, version.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"version":   map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id", "version"},
			},
			Handler: a.toolSetTargetVersion,
		},
		{
			Name:        "tenant_reveal_api_key",
			Description: "Return the tenant's control api_key. Disabled unless Fleet config allow_api_key_reveal=true; prefer tenant_rotate_control_key. Sensitive — records an api_key_revealed event with the caller. Args: tenant_id.",
			InputSchema: idOnlySchema(),
			Handler:     a.toolRevealAPIKey,
		},
		{
			Name:        "tenant_reset_admin_password",
			Description: "Rotate the tenant admin user's password to a fresh random value via PATCH /api/users/<id>/password on the tenant (auth'd with the stored api_key). Revokes every existing session for that user. Returns admin_email + admin_password. Use this when the operator needs admin credentials again — fleet does not persist the original password. Args: tenant_id.",
			InputSchema: idOnlySchema(),
			Handler:     a.toolResetAdminPassword,
		},
		{
			Name:        "tenant_rotate_control_key",
			Description: "Replace Fleet's admin api_key on a tenant: mint a new key, verify it, store it with its key ID, then revoke the old key by prefix. Voids any previously revealed key. Safe to re-run after an interruption: it resumes instead of minting again. Args: tenant_id, reason?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id": map[string]any{"type": "string"},
					"reason":    map[string]any{"type": "string"},
				},
				"required": []string{"tenant_id"},
			},
			Handler: a.toolRotateControlKey,
		},
		{
			Name:        "tenant_security_overview",
			Description: "Read-only: the tenant's security overview (GET /api/security/overview). Returns status=unsupported with the tenant version when its server has no security API. Args: tenant_id.",
			InputSchema: idOnlySchema(),
			Annotations: map[string]any{"readOnlyHint": true},
			Handler:     a.toolTenantSecurityOverview,
		},
		{
			Name:        "tenant_security_events",
			Description: "Read-only: the tenant's security event timeline (GET /api/security/events). Returns status=unsupported with the tenant version on older servers. Args: tenant_id, category?, action?, principal_type?, principal_id?, source_ip?, result?, since?, before_seq?, limit?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":      map[string]any{"type": "string"},
					"category":       map[string]any{"type": "string"},
					"action":         map[string]any{"type": "string"},
					"principal_type": map[string]any{"type": "string"},
					"principal_id":   map[string]any{"type": "string"},
					"source_ip":      map[string]any{"type": "string"},
					"result":         map[string]any{"type": "string"},
					"since":          map[string]any{"type": "string"},
					"before_seq":     map[string]any{"type": "integer"},
					"limit":          map[string]any{"type": "integer"},
				},
				"required": []string{"tenant_id"},
			},
			Annotations: map[string]any{"readOnlyHint": true},
			Handler:     a.toolTenantSecurityEvents,
		},
		{
			Name:        "tenant_contain",
			Description: "Incident containment on one tenant: rotate Fleet's control key, then revoke sessions and API keys on the tenant (POST /api/security/containment/revoke), keeping only the new control key. Targets the tenant admin by default, or user_ids, or all_users. Reports confirmed, partial (key rotated, tenant containment incomplete or refused), unsupported (key rotated; tenant server too old) or failed. Args: tenant_id, reason, user_ids?, all_users?, sessions? (default true), api_keys? (default true), disable_users?.",
			InputSchema: containSchema(true),
			Annotations: map[string]any{"destructiveHint": true},
			Handler:     a.toolTenantContain,
		},
		{
			Name:        "tenant_contain_all",
			Description: "Run tenant_contain on every Fleet tenant (4 at a time). complete=true only when every tenant is confirmed; re-run to retry the rest. Args: reason, all_users?, sessions? (default true), api_keys? (default true).",
			InputSchema: containSchema(false),
			Annotations: map[string]any{"destructiveHint": true},
			Handler:     a.toolTenantContainAll,
		},
		{
			Name:        "fleet_incident_report",
			Description: "Read-only: Fleet's record of sensitive actions per tenant in a time window — key reveals, admin password resets, remote runs, user/key/connection changes through tenant_platform_call, key attaches, rotations and containment — with the caller (user, agent/thread or app) on each. Args: since? (RFC3339, YYYY-MM-DD, or 24h/7d; default 7d), until?, tenant_id?, actor? (substring), include_reads?.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"since":         map[string]any{"type": "string"},
					"until":         map[string]any{"type": "string"},
					"tenant_id":     map[string]any{"type": "string"},
					"actor":         map[string]any{"type": "string"},
					"include_reads": map[string]any{"type": "boolean"},
				},
			},
			Annotations: map[string]any{"readOnlyHint": true},
			Handler:     a.toolIncidentReport,
		},
		{
			Name:        "fleet_tenant_backup_plan",
			Description: "Report backup coverage and Backup-app scope arguments for one tenant. Args: tenant_id.",
			InputSchema: idOnlySchema(),
			Handler:     a.toolTenantBackupPlan,
		},
		{
			Name:        "fleet_tenant_snapshot",
			Description: "Provider hook used by Backup. Stops a local tenant if needed and returns a signed streaming snapshot URL. Args: tenant_id or scope_id, supports_streaming.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":          map[string]any{"type": "string"},
					"scope_id":           map[string]any{"type": "string"},
					"scope_kind":         map[string]any{"type": "string"},
					"supports_streaming": map[string]any{"type": "boolean"},
				},
			},
			Handler: a.toolFleetTenantSnapshot,
		},
		{
			Name:        "fleet_tenant_restore",
			Description: "Provider hook used by Backup. Prepares a signed streaming upload that validates and restores one local tenant. Args: tenant_id or scope_id, prepare_stream.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tenant_id":      map[string]any{"type": "string"},
					"scope_id":       map[string]any{"type": "string"},
					"scope_kind":     map[string]any{"type": "string"},
					"archive_b64":    map[string]any{"type": "string"},
					"prepare_stream": map[string]any{"type": "boolean"},
				},
			},
			Handler: a.toolFleetTenantRestore,
		},
	}
}

func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }

func (a *App) Workers() []sdk.Worker {
	return []sdk.Worker{
		{Name: "startup_reconcile", Run: func(_ context.Context, ctx *sdk.AppCtx) error { return a.reconcileOnBoot(ctx) }},
		{Name: "log_retention", Schedule: "@every 60s", Run: a.runLogRetention},
		{Name: "health_poller", Schedule: "@every 60s", Run: a.runHealthPoller},
		{Name: "connected_updates", Schedule: "@every 10s", Run: a.runConnectedUpdates},
		{Name: "a2a_reconcile_on_mount", Run: a.runA2AReconciler},
		{Name: "a2a_reconcile", Schedule: a2aReconcileEvery, Run: a.runA2AReconciler},
	}
}

func containSchema(perTenant bool) map[string]any {
	props := map[string]any{
		"reason":    map[string]any{"type": "string"},
		"all_users": map[string]any{"type": "boolean"},
		"sessions":  map[string]any{"type": "boolean"},
		"api_keys":  map[string]any{"type": "boolean"},
	}
	required := []string{"reason"}
	if perTenant {
		props["tenant_id"] = map[string]any{"type": "string"}
		props["user_ids"] = map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}
		props["disable_users"] = map[string]any{"type": "boolean"}
		required = []string{"tenant_id", "reason"}
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

func idOnlySchema() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{"tenant_id": map[string]any{"type": "string"}},
		"required":   []string{"tenant_id"},
	}
}

// localDataRoot returns where fleet keeps each local tenant's data dir.
// Override with FLEET_DATA_ROOT; default ~/.apteva-fleet.
func localDataRoot() string {
	if v := os.Getenv("FLEET_DATA_ROOT"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return home + "/.apteva-fleet"
}

func main() {
	sdk.Run(&App{})
}
