// Apteva Instances — compute-host inventory + lifecycle.
//
// Provisions and manages the machines that workloads run on. The
// local Apteva machine is always available as a built-in instance
// (id 0); remote machines come from the bound VPS provider.
//
// The MCP surface is uniform across local and remote: instance_create,
// instance_destroy, instance_run_command, instance_upload_file,
// instance_download_file,
// instance_metrics — same shape, the implementation switches on
// provider='local' vs the SSH-based remote path.
//
// This is the foundation layer for several future apps (Live Link's
// self-vps tunnel, Deploy's SSHRuntime, Backup off-host targets,
// Containers, Database). Each consumer binds Instances as a
// kind=app integration and calls these tools instead of binding a
// VPS provider directly. Single source of truth for the host runtimes.
//
// Naming: "instance" here = compute machine (AWS-style). Apteva-
// core's existing "instance" concept (a thinking loop per project)
// is a separate, internal-only model. Same word, different scope —
// the renames in apteva-server side will eventually rename core's
// concept to "agent" and remove the collision.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

// ─── Embedded manifest ─────────────────────────────────────────────

const manifestYAML = `schema: apteva-app/v1
name: instances
display_name: Instances
version: 0.24.1
description: |
  Compute-host inventory for Apteva. Manages local machine + VPS
  instances through a generic provider binding. Compatible provider
  integrations: Hetzner Cloud, DigitalOcean, Contabo, Vultr, AWS EC2,
  Scaleway (virtual instances, Elastic Metal, Dedibox, and Apple silicon Mac minis), Huawei Cloud,
  Clouding.io, UpCloud, Linode, OVHcloud, and RunPod. Foundation layer
  consumed by Live Link, Deploy, Backup, Containers via cross-app
  calls.
author: Apteva
icon: /ui/icon.svg
icon_style: monochrome
scopes: [global]
min_apteva_version: "0.87.4"
requires:
  permissions:
    - db.write.app
    - net.egress
    - platform.apps.call
    - platform.connections.execute
    - platform.connections.read_public_config
  integrations:
    - role: vpn
      kind: app
      required: false
      compatible_app_names: [vpn]
      label: Home server connectivity
    - role: provider
      kind: integration
      mode: multiple
      required: false
      compatible_slugs: [hetzner, digitalocean, clouding, upcloud, contabo, vultr, aws-ec2, scaleway, huawei-cloud, linode, ovhcloud, runpod]
      label: VPS providers
      hint: |
        Optional — local instance always available. Bind one or more VPS integrations
        to provision remote instances through the generic Instances interface.
        Every compatible provider has catalog, provisioning, readiness, and
        recovery adapters. Immediate destroy is available except on Contabo,
        whose API only schedules contract cancellation. Scaleway Dedibox orders
        physical hardware and installs Linux after delivery; macOS hosts have a
        mandatory 24-hour minimum allocation before Destroy is enabled.
config_schema:
  - name: native_artifact_store_max_bytes
    label: Native package storage limit (bytes)
    type: text
    default: "2147483648"
    description: "Shared by all native deployments. Default 2 GiB, maximum 64 GiB. Lowering this limit preserves existing packages. Applies after restart."
  - name: native_artifact_store_reserve_bytes
    label: Free disk space to keep for other uses (bytes)
    type: text
    default: "268435456"
    description: "Space to leave free on the Instances package disk. Default 256 MiB. Applies after restart."
  - name: native_snapshot_max_archive_bytes
    label: Native snapshot archive limit (bytes)
    type: text
    default: "8589934592"
    description: "Maximum compressed archive size. Default 8 GiB; hard maximum 1 TiB (1099511627776 bytes). Raise native_snapshot_max_state_bytes too. Applies after app restart."
  - name: native_snapshot_max_state_bytes
    label: Native snapshot expanded-state limit (bytes)
    type: text
    default: "8589934592"
    description: "Maximum cumulative file content and individual file size. Default 8 GiB; hard maximum 1 TiB. Raise native_snapshot_max_archive_bytes too. Tar metadata has a separate bounded allowance."
  - name: native_snapshot_max_entries
    label: Native snapshot file limit
    type: text
    default: "100000"
    description: "Maximum files and directories in a moved app's data. Default 100000; maximum 1000000. Applies after app restart."
  - name: native_snapshot_timeout_seconds
    label: Native snapshot operation timeout (seconds)
    type: text
    default: "7200"
    description: "Complete snapshot or restore deadline, from 60 to 21600 seconds. Default 2 hours. Server must use a compatible deadline."
  - name: reverse_tunnel_host
    label: Reverse tunnel server address
    type: text
    default: ""
    description: "Public hostname or IP of this server that machines behind a router connect to over SSH (connect=reverse_tunnel). Leave empty to disable reverse tunnels. Instances must run directly on the server (not in a container) with root or passwordless sudo; it creates a forward-only apteva-tunnel account. Env override: APTEVA_INSTANCES_TUNNEL_HOST."
  - name: reverse_tunnel_ssh_port
    label: Reverse tunnel server SSH port
    type: text
    default: "22"
    description: "SSH port machines use to reach reverse_tunnel_host. Env override: APTEVA_INSTANCES_TUNNEL_SSH_PORT."
  - name: reverse_tunnel_ports
    label: Reverse tunnel port range
    type: text
    default: "22000-22999"
    description: "Loopback ports on this server assigned one per tunnel machine. Public SSH, when turned on, reaches them only through Instances. Env override: APTEVA_INSTANCES_TUNNEL_PORTS."
  - name: reverse_tunnel_public_ports
    label: Public SSH port range
    type: text
    default: "23000-23999"
    description: "Public ports on this server, one per tunnel machine with public SSH turned on (instance_public_ssh_set). Instances forwards each to the machine's tunnel. Allow this range in any cloud firewall in front of the server. Env override: APTEVA_INSTANCES_TUNNEL_PUBLIC_PORTS."
  - name: reverse_tunnel_public_host
    label: Public SSH address
    type: text
    default: ""
    description: "Hostname or IP customers use for public SSH. Defaults to reverse_tunnel_host. Env override: APTEVA_INSTANCES_TUNNEL_PUBLIC_HOST."

provides:
  http_routes:
    - prefix: /
    - prefix: /_apteva/runtime/backends/native
    - prefix: /_apteva/ingress/providers/caddy
  mcp_tools:
    - name: instance_firewall_capabilities
      description: Discover managed firewall capabilities for a provider or instance.
    - name: instance_firewall_get
      description: Read owned policies and optionally verify provider rules and attachments.
    - name: instance_firewall_apply
      description: Apply an owner-scoped inbound policy while retaining SSH and other owners.
    - name: instance_firewall_release
      description: Release one owner's rules while retaining other owners and SSH.
    - name: instance_quote
      description: Review an OVH contract-product order and its prices before purchase.
    - name: instance_order_status
      description: Inspect or resume OVH delivery and confirm service cancellation with a provider email token.
    - { name: instance_list_providers, description: "List bound VPS provider connections and identify the configured default provider." }
    - { name: instance_create,       description: "Provision a new instance via a bound VPS provider. Args: name, provider? (configured default when omitted), region?, size?, image?, tags?." }
    - { name: instance_storage_capabilities, description: "Describe boot and data-volume capabilities for a bound provider." }
    - { name: instance_list_storage_types, description: "List provider-neutral storage classes and tiers with native mappings." }
    - { name: instance_volume_create, description: "Create a managed data volume and optionally attach and prepare it inside the guest." }
    - { name: instance_volume_get, description: "Fetch one managed volume." }
    - { name: instance_volume_list, description: "List managed volumes." }
    - { name: instance_volume_attach, description: "Attach an available managed volume to an instance and optionally prepare it inside the guest." }
    - { name: instance_volume_prepare, description: "Safely format-if-blank, persist, mount, and verify an attached Linux data volume over SSH." }
    - { name: instance_volume_detach, description: "Detach a managed data volume without deleting it." }
    - { name: instance_volume_resize, description: "Increase the size of a managed volume." }
    - { name: instance_volume_delete, description: "Permanently delete a detached managed data volume with explicit confirmation." }
    - { name: object_storage_list_providers, description: "List bound providers capable of provisioning object storage." }
    - { name: object_storage_list_plans, description: "List object-storage regions/clusters and plans/tiers." }
    - { name: object_storage_preflight, description: "Read-only credential, project, IAM, region, and optional bucket-name availability checks before object-storage creation." }
    - { name: object_storage_create, description: "Provision and configure private S3 storage directly; return credentials. Resume with id and credentials." }
    - { name: object_storage_get, description: "Fetch one object-storage resource without its secret." }
    - { name: object_storage_list, description: "List object-storage resources tracked by Instances." }
    - { name: object_storage_rotate_credentials, description: "Rotate credentials and return the new secret once." }
    - { name: object_storage_destroy, description: "Permanently delete an object-storage resource with explicit confirmation." }
    - { name: instance_register,     description: "Register an existing Linux (Ubuntu/Debian) or macOS machine; optionally configure baseline utilities, Docker (Linux), language tools and app hosting (Linux or Apple silicon). Returns one enrollment command that detects the OS. Args: name, ssh_user, ssh_host? (direct), ssh_port?, connect? (direct|vpn|reverse_tunnel), platform?, public_ssh? (reverse_tunnel), setup?, tags_json?; or id to resume enrollment." }
    - { name: instance_get,          description: "Fetch one instance by id, including connect_mode, connected, last_seen_at and public_ssh (tunnel machines)." }
    - { name: instance_list,         description: "List instances with online status. Args: provider?, status?, connected? (filters)." }
    - { name: instance_destroy,      description: "Terminate a managed instance and remove its row, or forget an external host without modifying it (refused for local id 0 and Contabo); registered machines get a cleanup_command to run on them. Args: id." }
    - { name: instance_public_ssh_set, description: "Turn public SSH on or off for a reverse-tunnel machine (key-only check, public port, server firewall, proxy to the tunnel). Args: id, enabled, allowed_cidrs?, max_connections?." }
    - { name: instance_public_ssh_pause, description: "Pause or resume public SSH for a reverse-tunnel machine without contacting it; keeps the port, limits and firewall rule. Args: id, paused." }
    - { name: instance_compare_provider, description: "Read provider state and compare it with the tracked server, IP, and volume inventory without making changes." }
    - { name: instance_provider_inventory, description: "Read full provider resource inventory, including Scaleway Instances, Elastic Metal servers, Flexible IPs, and tracked storage." }
    - { name: instance_storage_benchmark, description: "Run an optional bounded 256 MiB post-provision write benchmark and save its result. Args: id, target_path?." }
    - { name: instance_upgrade,      description: "In-place resize of a remote instance where the provider adapter supports it. Hetzner is implemented today. Args: id, size, upgrade_disk?. Always waits for SSH readiness." }
    - { name: instance_run_command,  description: "Execute a shell command. Local: exec; remote: SSH. Args: id, cmd, timeout_s?, stdin? (calls from other apps only)." }
    - { name: instance_upload_file,  description: "Write a file. Local: filesystem (path-allowlisted); remote: SCP. Args: id, path, content_b64." }
    - { name: instance_download_file, description: "Read a file. Local: filesystem (path-allowlisted); remote: SSH cat. Args: id, path." }
    - { name: instance_open_tunnel,  description: "Open or reuse a loopback-only TCP tunnel through remote SSH. Args: id, target_port." }
    - { name: instance_close_tunnel, description: "Close a loopback TCP tunnel. Args: id, target_port." }
    - { name: instance_wait_ready,   description: "Poll the instance until SSH accepts the key and can run a non-interactive command. Args: id, timeout_s?." }
    - { name: instance_metrics_history, description: "Bounded CPU/memory/I/O history with preserved 250ms peaks, threshold durations and coverage. Args: id, from?, to?, resolution?, max_points?." }
    - { name: instance_metrics_incidents, description: "List spike incidents or retrieve a bounded recording and best-effort process attribution. Args: id, incident_id?, limit?." }
    - { name: instance_network_evidence, description: "Bounded timestamped TCP probes, host counters and route evidence between registered instances. Args: id, target_id, port?, samples?." }
    - { name: instance_monitoring, description: "Read collector health/version or enable/disable automatic background monitoring. Args: id, enabled?." }
    - { name: instance_metrics,      description: "Latest continuous CPU/memory/I/O snapshot and collector freshness for local and remote Linux/macOS hosts. Args: id." }
    - { name: instance_list_server_types, description: "Live list of active, non-deprecated compute types from the bound provider — name, cores, memory_gb, disk_gb, platform, resource_class, price, available_in. Includes virtual and bare-metal types where supported. Args: provider? (default: bound provider)." }
    - { name: instance_list_locations,    description: "Live list of VPS regions from the bound provider — name, city, country, network_zone. Args: provider? (default: bound provider)." }
    - { name: instance_list_images,       description: "Live list of bootable OS images from the bound provider, with platform, resource class, location, and server-type compatibility. Args: provider? (default: bound provider)." }
  publishes:
    - name: instance.created
      description: A new instance row was created in Instances.
      payload:
        id: integer
        name: string
        provider: string
        status: string
    - name: instance.provisioning
      description: A remote instance entered provisioning.
      payload:
        id: integer
        name: string
        provider: string
        status: string
        region: string
        size: string
        image: string
    - name: instance.ready
      description: An instance became ready for SSH-backed operations.
      payload:
        id: integer
        name: string
        provider: string
        status: string
        public_ipv4: string
        public_ipv6: string
        ready_at: string
    - name: instance.upgrading
      description: An instance entered an in-place server type upgrade.
      payload:
        id: integer
        name: string
        provider: string
        status: string
        size: string
    - name: instance.upgraded
      description: An instance completed an in-place server type upgrade.
      payload:
        id: integer
        name: string
        provider: string
        status: string
        old_size: string
        new_size: string
        upgrade_disk: boolean
    - name: instance.connected
      description: A registered machine answered the reachability check (about every 45 seconds) after being unreachable.
      payload:
        id: integer
        name: string
        provider: string
        status: string
        connected: boolean
        last_seen_at: string
        connect_mode: string
    - name: instance.disconnected
      description: A registered machine stopped answering the reachability check.
      payload:
        id: integer
        name: string
        provider: string
        status: string
        connected: boolean
        last_seen_at: string
        connect_mode: string
    - name: instance.public_ssh_changed
      description: Public SSH was turned on, changed, paused, resumed or turned off for a reverse-tunnel machine.
      payload:
        id: integer
        name: string
        provider: string
        status: string
        public_ssh: object
    - name: instance.error
      description: An instance entered an error state.
      payload:
        id: integer
        name: string
        provider: string
        status: string
        error: string
    - name: instance.destroyed
      description: An instance was destroyed and removed from Instances.
      payload:
        id: integer
        name: string
        provider: string
        status: string
        provider_id: string
        destroyed_at: string
  ui_panels:
    - { slot: project.page, label: "Instances", icon: server, entry: /ui/InstancesPanel.mjs }
  ui_components:
    - name: machines
      label: Machines
      description: Every registered machine with its health, CPU, memory and disk at a glance, problems first. Offline, failing and overloaded machines are flagged; a row opens that machine on the Instances page.
      entry: /ui/InstancesMachinesWidget.mjs
      slots: [dashboard.home]
      dashboard_scopes: [project, global]
      suggested: true
      visibility: project
      supported_sizes: [half, full]
      default_size: half
      refresh_topics: [instance.created, instance.ready, instance.connected, instance.disconnected, instance.error, instance.destroyed]
      settings_schema:
        type: object
        properties:
          problems_only:
            type: boolean
            title: Only machines that need attention
            default: false
          max_machines:
            type: integer
            title: Machines shown at half size
            minimum: 1
            maximum: 50
            default: 6
    - name: incidents
      label: Machine incidents
      description: CPU spikes recorded on any machine, with peak, duration and top process, plus machines that are offline, in error or not reporting metrics.
      entry: /ui/InstancesIncidentsWidget.mjs
      slots: [dashboard.home]
      dashboard_scopes: [project, global]
      visibility: project
      supported_sizes: [half, full]
      default_size: half
      refresh_topics: [instance.connected, instance.disconnected, instance.error, instance.destroyed]
      settings_schema:
        type: object
        properties:
          hours:
            type: integer
            title: Hours of history
            minimum: 1
            maximum: 720
            default: 24
          max_incidents:
            type: integer
            title: Incidents shown at half size
            minimum: 1
            maximum: 50
            default: 6
    - name: machine-trend
      label: Machine trend
      description: CPU and memory over 1 hour, 24 hours or 7 days for one machine, with average, peak and time spent over 80% CPU.
      entry: /ui/InstancesTrendWidget.mjs
      slots: [dashboard.home]
      dashboard_scopes: [project, global]
      visibility: project
      supported_sizes: [half, full]
      default_size: half
      refresh_topics: [instance.destroyed]
      settings_schema:
        type: object
        properties:
          instance_id:
            type: integer
            title: Machine ID
            description: Shows this server (ID 0) or the first machine when unset or removed; the widget also has a machine picker.
            minimum: 0
          range:
            type: string
            title: Default range
            enum: [1h, 24h, 7d]
            default: 24h
runtime:
  kind: source
  source:
    repo: github.com/apteva/apps
    ref: instances/v0.24.1
    entry: mcp/instances
  port: 8080
  health_check: /health
db:
  driver: sqlite
  path: /data/instances.db
  migrations: migrations/
upgrade_policy: auto-patch
`

// ─── App ───────────────────────────────────────────────────────────

type App struct{}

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
		return errors.New("instances requires a db block")
	}
	// Migrate and authenticate every persisted credential before starting any
	// reconcilers, monitoring, SSH sessions or runtime workers.
	if err := initializeSSHCredentials(ctx.AppDB(), ctx.DataDir(), os.Getenv(sshCredentialKeyEnv)); err != nil {
		return fmt.Errorf("initialize SSH credentials: %w", err)
	}
	workerMutex.Lock()
	delete(stoppedWorkers, ctx.AppDB())
	workerMutex.Unlock()
	globalCtx = ctx

	// Seed the local instance (id=0) on first boot. Idempotent —
	// uses INSERT OR IGNORE so re-running OnMount on every restart
	// is safe. localhost is always 'ready' from the moment the app
	// mounts; nothing to provision.
	if err := ensureLocalInstance(ctx.AppDB()); err != nil {
		return fmt.Errorf("seed local instance: %w", err)
	}
	ctx.Logger().Info("instances mounted",
		"data_dir", ctx.DataDir())

	// Recover any rows left in 'provisioning' by a previous sidecar
	// instance. Rows with a recorded provider_id get a fresh readiness
	// probe; rows without provider_id are marked error and left for
	// manual cloud cleanup. We never infer a provider_id by name,
	// because destroy must only target an upstream id recorded from
	// the original create response.
	startInstanceWorker(ctx, -1, func(work context.Context) {
		for _, reconcile := range []func(*sdk.AppCtx){reconcilePendingFirewalls, reconcileHetznerProvisioning, reconcileDigitalOceanProvisioning, reconcileRunPodProvisioning, reconcileAPIProviderProvisioning, reconcileHetznerUpgrading, reconcileVolumeOperations, reconcileObjectStorage, reconcileRollbacks, reconcileDestroying, reconcileTrackedProviderState, reconcileExternalHosts} {
			if work.Err() != nil {
				return
			}
			reconcile(ctx)
		}
		for {
			if err := sleepContext(work, 30*time.Second); err != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			default:
			}
			for _, reconcile := range []func(*sdk.AppCtx){reconcileVolumeOperations, reconcileObjectStorage, reconcileRollbacks, reconcileDestroying, reconcileExternalHosts} {
				if work.Err() != nil {
					return
				}
				reconcile(ctx)
			}
		}
	})

	if os.Getenv("APTEVA_INSTALL_ID") != "" {
		if err := startNativeRuntime(ctx); err != nil {
			return err
		}
	}
	restorePublicSSH(ctx)
	startPresence(ctx)
	return startMonitoring(ctx)
}

func (a *App) OnUnmount(ctx *sdk.AppCtx) error {
	stopNativeRuntime(ctx)
	stopMonitoring(ctx)
	stopInstanceWorkers(ctx)
	globalTunnelRegistry.closeAll()
	globalSSHPool.closeAll()
	sshCredentialVaults.Delete(ctx.AppDB())
	return nil
}
func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) Workers() []sdk.Worker             { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }

func main() { sdk.Run(&App{}) }

// ─── HTTP routes ───────────────────────────────────────────────────

func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		{Pattern: nativePrefix + "/", Handler: a.handleNativeRuntime},
		{Pattern: artifactStorePath, Handler: a.handleArtifactStore},
		{Pattern: proxyPrefix + "/", Handler: a.handleProxyAdapter},
		{Pattern: "/api/instances-register", Handler: a.httpRegister},
		{Pattern: "/api/instances-summary", Handler: a.handleWidgetSummary},
		{Pattern: "/api/instances-incidents", Handler: a.handleWidgetIncidents},
		{Pattern: "/api/instances", Handler: a.handleInstancesCollection},
		{Pattern: "/api/instances/", Handler: a.handleInstanceItem},
		{Pattern: "/api/instances-quote", Handler: a.handleInstanceQuote},
		{Pattern: "/api/instances-order", Handler: a.handleOrderStatus},
		{Pattern: "/api/instances-providers", Handler: a.handleListProviders},
		// Live provider catalog. Sister surface to the MCP tools so the
		// panel doesn't need an MCP client; ?provider= defaults to
		// the bound provider. Returns the same shape as the MCP tools wrap.
		{Pattern: "/api/instances-server-types", Handler: a.handleListServerTypes},
		{Pattern: "/api/instances-locations", Handler: a.handleListLocations},
		{Pattern: "/api/instances-images", Handler: a.handleListImages},
		{Pattern: "/api/instances-firewall-capabilities", Handler: a.handleFirewallCapabilities},
		{Pattern: "/api/instances-storage-capabilities", Handler: a.handleStorageCapabilities},
		{Pattern: "/api/instance-volumes", Handler: a.handleVolumesCollection},
		{Pattern: "/api/instance-volumes/", Handler: a.handleVolumeItem},
		{Pattern: "/api/object-storage-providers", Handler: a.handleObjectStorageProviders},
		{Pattern: "/api/object-storage-plans", Handler: a.handleObjectStoragePlans},
		{Pattern: "/api/object-storage", Handler: a.handleObjectStoragesCollection},
		{Pattern: "/api/object-storage/", Handler: a.handleObjectStorageItem},
	}
}

// ─── HTTP helpers (shared) ─────────────────────────────────────────

func httpJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "encode: %v\n", err)
	}
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(msg))
}

func parseID(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}
