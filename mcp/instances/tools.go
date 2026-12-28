package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func (a *App) MCPTools() []sdk.Tool {
	return append(monitoringTools(), []sdk.Tool{
		{Name: "instance_network_evidence", Description: "Read-only bounded TCP probes from one registered instance to another. Reports timestamps, failures, host-wide TCP counters and a route observation. Requires Python 3 on source. Repeat from an independent instance for comparison; does not identify provider fault.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "target_id": map[string]any{"type": "integer"}, "port": map[string]any{"type": "integer", "minimum": 1, "maximum": 65535}, "samples": map[string]any{"type": "integer", "minimum": 1, "maximum": 5}}, []string{"id", "target_id"}), Handler: a.toolNetworkEvidence},
		{Name: "instance_firewall_capabilities", Description: "Discover opt-in provider/product firewall support, IPv6 and limits. Does not modify hosts.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "provider": map[string]any{"type": "string"}, "provider_connection_id": map[string]any{"type": "integer"}}, nil), Handler: a.toolFirewallCapabilities},
		{Name: "instance_firewall_get", Description: "Read owned policies and effective rules. refresh=true verifies provider rules/attachments without changing them. Host OS firewall is externally managed.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "refresh": map[string]any{"type": "boolean"}}, []string{"id"}), Handler: a.toolFirewallGet},
		{Name: "instance_firewall_apply", Description: "Set an owner's inbound allow rules and reconcile the union of all owners. Always retain SSH. Requires explicit replace_existing for initial takeover of existing firewall attachments. Does not modify shared rules or the guest firewall.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "owner": map[string]any{"type": "string"}, "firewall": firewallPolicySchema()}, []string{"id", "owner", "firewall"}), Handler: a.toolFirewallApply},
		{Name: "instance_firewall_release", Description: "Remove only one owner's rules and reconcile the remaining owners plus SSH. Keeps a dedicated baseline firewall even when no workloads remain.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "owner": map[string]any{"type": "string"}}, []string{"id", "owner"}), Handler: a.toolFirewallRelease},
		{Name: "instance_quote", Description: "Prepare and review a priced OVH VPS/dedicated/Eco order without purchasing. Use a unique ovh.request_key; pass the returned quote_id to instance_create only after reviewing prices and contracts.", InputSchema: ovhQuoteSchema(), Handler: a.toolInstanceQuote},
		{Name: "instance_order_status", Description: "Inspect or resume an owned OVH order. confirm_termination consumes the provider email token without storing it. Never repeats checkout or an unknown installation.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "action": map[string]any{"type": "string", "enum": []string{"inspect", "resume", "confirm_termination"}}, "token": map[string]any{"type": "string"}}, []string{"id"}), Handler: a.toolOrderStatus},
		{
			Name:        "instance_list_providers",
			Description: "List all VPS provider connections bound to this Instances install and identify the configured default. Read-only and does not call a provider API.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler:     a.toolListProviders,
		},
		{
			Name: "instance_create",
			Description: "Provision a new instance via a bound VPS provider. Compatible provider bindings: hetzner, digitalocean, clouding, upcloud, contabo, vultr, aws-ec2, scaleway, huawei-cloud, linode, ovhcloud, runpod. " +
				"Args: name (req), provider? (defaults to the configured default binding), region?, size?, image?, tags_json?. " +
				"Local instance (id 0) is auto-seeded; passing provider=local is refused.",
			InputSchema: schemaObject(map[string]any{
				"name":                   map[string]any{"type": "string"},
				"provider":               map[string]any{"type": "string"},
				"provider_connection_id": map[string]any{"type": "integer", "description": "Choose a specific bound account when more than one connection exists for the provider"},
				"region":                 map[string]any{"type": "string"},
				"size":                   map[string]any{"type": "string"},
				"image":                  map[string]any{"type": "string"},
				"tags_json":              map[string]any{"type": "string"},
				"retain_for_diagnosis":   map[string]any{"type": "boolean", "description": "Keep a failed provider resource for diagnostics instead of automatic rollback; defaults to true"},
				"firewall":               firewallPolicySchema(),
				"setup":                  setupSchema(),
				"ovh":                    ovhOrderOptionsSchema(),
				"elastic_metal": map[string]any{"type": "object", "description": "Optional Scaleway Elastic Metal install settings", "properties": map[string]any{
					"raid_level":          map[string]any{"type": "string", "enum": []string{"raid0", "raid1", "raid5", "raid6", "raid10"}},
					"partitioning_schema": map[string]any{"type": "object", "description": "Explicit Scaleway partitioning schema; validated before server creation"},
					"retain_flexible_ips": map[string]any{"type": "boolean"},
				}},
				"storage": map[string]any{
					"type":        "object",
					"description": "Optional provider-neutral boot storage. Omit to preserve the provider/image default.",
					"properties": map[string]any{
						"boot": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"size_gb":       map[string]any{"type": "integer", "minimum": 1},
								"storage_class": map[string]any{"type": "string", "enum": []string{"local", "block", "network", "ephemeral"}},
								"tier":          map[string]any{"type": "string", "enum": []string{"provider-default", "local", "balanced", "performance"}},
								"provider_type": map[string]any{"type": "string"},
								"delete_policy": map[string]any{"type": "string", "enum": []string{"with_instance", "retain"}},
							},
							"required": []string{"size_gb"},
						},
					},
				},
			}, []string{"name"}),
			Handler: a.toolCreate,
		},
		{
			Name:        "instance_storage_capabilities",
			Description: "Describe boot/data storage support for a bound provider. Returns separate boot_size_configurable, data_volumes, dynamic_attach, detach, resize, snapshots, storage_classes, and provider tier mappings.",
			InputSchema: schemaObject(map[string]any{"provider": map[string]any{"type": "string"}, "provider_connection_id": map[string]any{"type": "integer"}}, nil),
			Handler:     a.toolStorageCapabilities,
		},
		{
			Name:        "instance_list_storage_types",
			Description: "List provider-neutral storage classes and tiers with their native provider type mappings.",
			InputSchema: schemaObject(map[string]any{"provider": map[string]any{"type": "string"}, "provider_connection_id": map[string]any{"type": "integer"}}, nil),
			Handler:     a.toolListStorageTypes,
		},
		{
			Name:        "instance_volume_create",
			Description: "Create a managed data volume and optionally attach it to an existing instance. Pass prepare to safely format a newly created blank volume, persist it by filesystem UUID, and mount it for immediate use. Data volumes default to delete_policy=retain.",
			InputSchema: schemaObject(map[string]any{
				"instance_id": map[string]any{"type": "integer"}, "provider": map[string]any{"type": "string"}, "provider_connection_id": map[string]any{"type": "integer"},
				"name": map[string]any{"type": "string"}, "size_gb": map[string]any{"type": "integer", "minimum": 1}, "region": map[string]any{"type": "string"},
				"tier": map[string]any{"type": "string", "enum": []string{"provider-default", "balanced", "performance"}}, "provider_type": map[string]any{"type": "string"},
				"delete_policy": map[string]any{"type": "string", "enum": []string{"retain", "with_instance"}},
				"prepare":       volumePrepareObjectSchema("Optional guest activation after attachment. For a newly created volume format_if_blank defaults to true."),
			}, []string{"name", "size_gb"}),
			Handler: a.toolVolumeCreate,
		},
		{Name: "instance_volume_get", Description: "Get one managed volume by Instances volume id.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}), Handler: a.toolVolumeGet},
		{Name: "instance_volume_list", Description: "List volumes tracked by Instances. Optional filters: instance_id, provider.", InputSchema: schemaObject(map[string]any{"instance_id": map[string]any{"type": "integer"}, "provider": map[string]any{"type": "string"}}, nil), Handler: a.toolVolumeList},
		{Name: "instance_volume_attach", Description: "Attach an available managed volume to an existing instance in the same provider and region. Pass prepare to mount it automatically; formatting an existing blank volume requires format_if_blank=true.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "instance_id": map[string]any{"type": "integer"}, "prepare": volumePrepareObjectSchema("Optional guest activation after attachment. format_if_blank defaults to false for an existing volume.")}, []string{"id", "instance_id"}), Handler: a.toolVolumeAttach},
		{Name: "instance_volume_prepare", Description: "Make an attached Linux data block volume usable inside the guest over SSH. Discovers the stable device, refuses ambiguous devices and unknown signatures, optionally formats only when blank, writes a UUID-based fstab entry, mounts it, and verifies the result.", InputSchema: schemaObject(map[string]any{
			"id":              map[string]any{"type": "integer"},
			"filesystem":      map[string]any{"type": "string", "enum": []string{"ext4", "xfs"}},
			"mount_path":      map[string]any{"type": "string", "description": "Dedicated absolute path such as /srv/media"},
			"owner":           map[string]any{"type": "string", "description": "user:group or uid:gid; defaults to root:root"},
			"mode":            map[string]any{"type": "string", "description": "Octal mode; defaults to 0755"},
			"mount_options":   map[string]any{"type": "string", "description": "Comma-separated fstab options; defaults to defaults,nofail"},
			"format_if_blank": map[string]any{"type": "boolean", "description": "Required to create a filesystem on a blank existing volume; never overwrites a signature"},
		}, []string{"id", "mount_path"}), Handler: a.toolVolumePrepare},
		{Name: "instance_volume_detach", Description: "Detach a data volume without deleting it. Boot volumes are refused.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}), Handler: a.toolVolumeDetach},
		{Name: "instance_volume_resize", Description: "Increase a managed volume size. Shrinking is refused. Filesystem growth remains a separate guest operation.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "size_gb": map[string]any{"type": "integer", "minimum": 1}}, []string{"id", "size_gb"}), Handler: a.toolVolumeResize},
		{Name: "instance_volume_delete", Description: "Permanently delete a detached, app-managed data volume. Requires confirm=true; external and boot volumes are refused.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "confirm": map[string]any{"type": "boolean"}}, []string{"id", "confirm"}), Handler: a.toolVolumeDelete},
		{
			Name:        "object_storage_list_providers",
			Description: "List bound provider accounts that can provision object storage through Instances.",
			InputSchema: schemaObject(map[string]any{}, nil), Handler: a.toolObjectStorageListProviders,
		},
		{
			Name:        "object_storage_list_plans",
			Description: "List object-storage regions/clusters and plans/tiers for a bound provider.",
			InputSchema: schemaObject(map[string]any{"provider": map[string]any{"type": "string"}, "provider_connection_id": map[string]any{"type": "integer"}}, nil), Handler: a.toolObjectStorageListPlans,
		},
		{Name: "object_storage_preflight", Description: "Read-only preflight for object storage. Scaleway verifies the default project, IAM settings, normalized region, and optional bucket-name availability without creating credentials or resources.", InputSchema: schemaObject(map[string]any{"provider": map[string]any{"type": "string"}, "provider_connection_id": map[string]any{"type": "integer"}, "region": map[string]any{"type": "string"}, "bucket": map[string]any{"type": "string"}}, nil), Handler: a.toolObjectStoragePreflight},
		{
			Name:        "object_storage_create",
			Description: "Provision a private bucket directly over S3 with optional CORS and return credentials once. Resume with id and credentials; provision_only skips setup.",
			InputSchema: schemaObject(map[string]any{
				"name": map[string]any{"type": "string"}, "provider": map[string]any{"type": "string"}, "provider_connection_id": map[string]any{"type": "integer"},
				"region": map[string]any{"type": "string", "description": "Scaleway region or Vultr cluster ID"}, "plan": map[string]any{"type": "string", "description": "Provider tier ID; optional where supported"},
				"bucket":             map[string]any{"type": "string", "description": "Provider-neutral bucket name; generated when omitted"},
				"id":                 map[string]any{"type": "integer", "description": "Resume setup for an existing storage resource without purchasing another"},
				"request_key":        map[string]any{"type": "string", "description": "Unique durable creation key; reuse to retry the same request"},
				"setup":              objectStorageSetupSchema(),
				"credentials":        schemaObject(map[string]any{"access_key_id": map[string]any{"type": "string"}, "secret_access_key": map[string]any{"type": "string"}}, []string{"access_key_id", "secret_access_key"}),
				"rotate_credentials": map[string]any{"type": "boolean", "description": "Explicitly replace provider keys to resume when credentials were lost; invalidates previous keys"},
				"provision_only":     map[string]any{"type": "boolean", "description": "Skip bucket setup and return credentials once (legacy flow)"},
			}, nil), Handler: a.toolObjectStorageCreate,
		},
		{Name: "object_storage_get", Description: "Get one provisioned object-storage resource. Secrets are never persisted and are not returned here.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}), Handler: a.toolObjectStorageGet},
		{Name: "object_storage_list", Description: "List object-storage resources tracked by Instances. Optional provider filter.", InputSchema: schemaObject(map[string]any{"provider": map[string]any{"type": "string"}}, nil), Handler: a.toolObjectStorageList},
		{Name: "object_storage_rotate_credentials", Description: "Rotate credentials and return the new secret once. The previous provider key is invalidated where supported.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}), Handler: a.toolObjectStorageRotateCredentials},
		{Name: "object_storage_destroy", Description: "Delete a managed object-storage resource. Requires confirm=true. Scaleway buckets must be empty.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "confirm": map[string]any{"type": "boolean"}}, []string{"id", "confirm"}), Handler: a.toolObjectStorageDestroy},
		{
			Name:        "instance_register",
			Description: "Register an existing Linux (Ubuntu/Debian) or macOS machine. Returns one authorization command that detects the OS. connect: direct (default; needs ssh_host), vpn (bound WireGuard VPN app; Linux only), or reverse_tunnel (machine behind a router keeps an SSH tunnel open to this server; needs reverse_tunnel_host configured, no ssh_host; ssh_port is the machine's own SSH port). Optional setup prepares baseline utilities, Docker (Linux), and language tools before ready. Resume with id alone to recover the same enrollment. Args: name, ssh_user, ssh_host?, ssh_port?, connect?, platform? (linux|macos, adjusts instructions), public_ssh? (reverse_tunnel), setup?, tags_json?; or id. The command prints the machine's SSH host key fingerprints: pass them to instance_wait_ready as expected_host_key.",
			InputSchema: schemaObject(map[string]any{
				"id":                         map[string]any{"type": "integer", "description": "Resume enrollment for an existing external registration; returns its existing authorization command without generating a new key."},
				"setup":                      setupSchema(),
				"vpn":                        map[string]any{"type": "boolean", "description": "Same as connect=vpn."},
				"connect":                    map[string]any{"type": "string", "enum": []string{"direct", "vpn", "reverse_tunnel"}, "description": "How Instances reaches the machine. direct: ssh_host is reachable from this server. vpn: WireGuard peer from the bound VPN app (Ubuntu/Debian). reverse_tunnel: the machine opens an outbound SSH tunnel to this server, for machines behind a router; Linux or macOS."},
				"platform":                   map[string]any{"type": "string", "enum": []string{"linux", "macos"}, "description": "Optional hint for instructions and early checks; the command detects the OS itself."},
				"public_ssh":                 map[string]any{"type": "boolean", "description": "reverse_tunnel only: also give the machine a public SSH port on this server (see instance_public_ssh_set). The command then makes the machine's SSH server accept keys only."},
				"public_ssh_allowed_cidrs":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "With public_ssh: source addresses or CIDRs allowed to connect. Empty: any source."},
				"public_ssh_max_connections": map[string]any{"type": "integer", "description": "With public_ssh: concurrent connections (1-100, default 10)."},
				"name":                       map[string]any{"type": "string"},
				"ssh_host":                   map[string]any{"type": "string"},
				"ssh_user":                   map[string]any{"type": "string"},
				"ssh_port":                   map[string]any{"type": "integer"},
				"tags_json":                  map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolRegister,
		},
		{
			Name:        "instance_get",
			Description: "Fetch one instance by id (0 for local). Includes connect_mode (direct, vpn, reverse_tunnel, local), connected and last_seen_at.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}),
			Handler:     a.toolGet,
		},
		{
			Name:        "instance_list",
			Description: "List instances with connect_mode, connected and last_seen_at. Optional filters: provider, status, connected.",
			InputSchema: schemaObject(map[string]any{
				"provider":  map[string]any{"type": "string"},
				"status":    map[string]any{"type": "string"},
				"connected": map[string]any{"type": "boolean", "description": "true: only machines that answered the latest reachability check (about every 45 s); false: only unreachable ones."},
			}, nil),
			Handler: a.toolList,
		},
		{
			Name: "instance_public_ssh_set",
			Description: "Turn public SSH on or off for a reverse-tunnel machine. On: checks that the machine's SSH server accepts keys only (and sets it when the management account has sudo), picks a port from reverse_tunnel_public_ports, opens it in the server's own firewall (ufw/firewalld when active) and forwards it to the tunnel. " +
				"The tunnel key stays limited to its loopback port. Calling it again while on updates allowed_cidrs and max_connections (omitted values return to any source and 10); on a paused machine it saves them without resuming. Off: closes the port and its live sessions. Emits instance.public_ssh_changed.",
			InputSchema: schemaObject(map[string]any{
				"id":              map[string]any{"type": "integer"},
				"enabled":         map[string]any{"type": "boolean"},
				"allowed_cidrs":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Source addresses or CIDRs allowed to connect (up to 16). Empty: any source."},
				"max_connections": map[string]any{"type": "integer", "description": "Concurrent connections allowed through the port (1-100, default 10). New connections are also limited to 20 per minute per source."},
			}, []string{"id", "enabled"}),
			Handler: a.toolPublicSSHSet,
		},
		{
			Name: "instance_public_ssh_pause",
			Description: "Pause or resume public SSH for a reverse-tunnel machine without contacting it. Pause closes the public port and its live sessions but keeps the port number, limits and firewall rule; the management tunnel keeps running and a restart stays paused. " +
				"Resume reopens the same port; if it cannot be opened, public SSH stays paused. Safe to repeat. Fails when public SSH is off. Emits instance.public_ssh_changed on a change.",
			InputSchema: schemaObject(map[string]any{
				"id":     map[string]any{"type": "integer"},
				"paused": map[string]any{"type": "boolean", "description": "true pauses, false resumes."},
			}, []string{"id", "paused"}),
			Handler: a.toolPublicSSHPause,
		},
		{
			Name:        "instance_destroy",
			Description: "Terminate the upstream resource and remove the row. Provider deletion does not depend on SSH. For registered machines it returns cleanup_command: run it on the machine to remove the tunnel job, the management key and the sudo rule (otherwise a tunnel job keeps retrying with its revoked key). Set force=true to continue provider-side volume cleanup when a guest unmount cannot run. Refused for local (id 0).",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "force": map[string]any{"type": "boolean"}, "retain_volumes": map[string]any{"type": "boolean", "description": "Override all managed volume policies: true retains, false deletes"}, "retain_flexible_ips": map[string]any{"type": "boolean", "description": "Keep Elastic Metal Flexible IPs; defaults to false"}}, []string{"id"}),
			Handler:     a.toolDestroy,
		},
		{Name: "instance_compare_provider", Description: "Read provider state and compare it with tracked server, IP, status, and volumes. This action never changes provider resources.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}), Handler: a.toolCompareProvider},
		{Name: "instance_provider_inventory", Description: "Read provider resources for orphan detection. Scaleway includes virtual Instances, Elastic Metal servers, and Elastic Metal Flexible IPs across supported zones.", InputSchema: schemaObject(map[string]any{"provider": map[string]any{"type": "string"}, "provider_connection_id": map[string]any{"type": "integer"}}, nil), Handler: a.toolProviderInventory},
		{Name: "instance_storage_benchmark", Description: "Run a bounded 256 MiB sequential write benchmark against target_path and save the result. The temporary file is always removed.", InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}, "target_path": map[string]any{"type": "string"}}, []string{"id"}), Handler: a.toolStorageBenchmark},
		{
			Name: "instance_upgrade",
			Description: "Change a remote instance to another server type in-place where the provider adapter supports it. Hetzner is implemented today. This shuts the server down, " +
				"changes server_type, powers it back on, and waits for SSH. Args: id, size, upgrade_disk? (default false).",
			InputSchema: schemaObject(map[string]any{
				"id":           map[string]any{"type": "integer"},
				"size":         map[string]any{"type": "string"},
				"upgrade_disk": map[string]any{"type": "boolean"},
			}, []string{"id", "size"}),
			Handler: a.toolUpgrade,
		},
		{
			Name: "instance_run_command",
			Description: "Execute a shell command on the instance. Local: in-process exec. Remote: SSH. " +
				"Output is stdout+stderr combined, capped at 1 MB. Args: id, cmd, timeout_s? (default 30). stdin is for calls from other apps only: agent calls that set it are refused, because the platform records agents' tool inputs.",
			InputSchema: schemaObject(map[string]any{
				"id":        map[string]any{"type": "integer"},
				"cmd":       map[string]any{"type": "string"},
				"timeout_s": map[string]any{"type": "integer"},
				"stdin":     map[string]any{"type": "string", "writeOnly": true, "description": "Apps only; never set this as an agent. Text sent to the command's standard input exactly as given (UTF-8, up to 64 KiB, no newline added), then closed. The command's output is returned as is, so it must not print a secret."},
			}, []string{"id", "cmd"}),
			HandlerCtx: a.toolRunCommand,
		},
		{
			Name: "instance_upload_file",
			Description: "Write file content to the instance. Local: filesystem write under ctx.DataDir/local-files (path-allowlisted). " +
				"Remote: SCP-equivalent over SSH. Args: id, path, content_b64 (base64-encoded body).",
			InputSchema: schemaObject(map[string]any{
				"id":          map[string]any{"type": "integer"},
				"path":        map[string]any{"type": "string"},
				"content_b64": map[string]any{"type": "string"},
			}, []string{"id", "path", "content_b64"}),
			Handler: a.toolUploadFile,
		},
		{
			Name: "instance_download_file",
			Description: "Read file content from the instance. Local: filesystem read under ctx.DataDir/local-files (path-allowlisted). " +
				"Remote: SSH read. Returns content_b64 and byte count. Args: id, path.",
			InputSchema: schemaObject(map[string]any{
				"id":   map[string]any{"type": "integer"},
				"path": map[string]any{"type": "string"},
			}, []string{"id", "path"}),
			Handler: a.toolDownloadFile,
		},
		{
			Name: "instance_open_tunnel",
			Description: "Open or reuse a loopback-only TCP tunnel through a remote instance's SSH connection. " +
				"Returns local_host and local_port. Args: id, target_port.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"}, "target_port": map[string]any{"type": "integer"},
			}, []string{"id", "target_port"}),
			Handler: a.toolOpenTunnel,
		},
		{
			Name:        "instance_close_tunnel",
			Description: "Close a loopback TCP tunnel for an instance target port. Args: id, target_port.",
			InputSchema: schemaObject(map[string]any{
				"id": map[string]any{"type": "integer"}, "target_port": map[string]any{"type": "integer"},
			}, []string{"id", "target_port"}),
			Handler: a.toolCloseTunnel,
		},
		{
			Name: "instance_wait_ready",
			Description: "Poll the instance until SSH accepts the key and can run a non-interactive command. Already 'ready' instances return immediately. " +
				"Args: id, timeout_s? (default 300), retry? (recheck/repair host setup), setup? (desired capabilities), async? (return progress immediately), expected_host_key? (fingerprint printed by the registration command).",
			InputSchema: schemaObject(map[string]any{
				"retry":             map[string]any{"type": "boolean", "description": "Retry failed setup or recheck a configured host. Does not recreate provider resources."},
				"setup":             setupSchema(),
				"async":             map[string]any{"type": "boolean", "description": "Return current setup progress immediately."},
				"expected_host_key": map[string]any{"type": "string", "description": "SHA256 fingerprints of the machine's SSH host keys, comma-separated, as printed by the instance_register command. Instances accepts only those keys instead of trusting the first key it sees, and refuses a machine whose pinned key differs."},
				"id":                map[string]any{"type": "integer"},
				"timeout_s":         map[string]any{"type": "integer"},
			}, []string{"id"}),
			Handler: a.toolWaitReady,
		},
		{
			Name:        "instance_metrics",
			Description: "Latest continuous CPU, memory, disk, network/I/O, load and uptime. Includes monitoring installation state and sample timestamp. Null metrics means no sample yet; stale or disabled snapshots retain their original timestamp.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}),
			Handler:     a.toolMetrics,
		},
		{
			Name: "instance_list_server_types",
			Description: "List the VPS server types (sizes) available from the bound provider, live from the upstream API. " +
				"Returns active, non-deprecated types only: name + cores + memory_gb + disk_gb + monthly/hourly price + available_in (locations). " +
				"Use this to discover valid `size` values for instance_create instead of hardcoding. " +
				"Args: provider? (default: bound provider).",
			InputSchema: schemaObject(map[string]any{"provider": map[string]any{"type": "string"}, "provider_connection_id": map[string]any{"type": "integer", "minimum": 1}, "region": map[string]any{"type": "string"}, "resource_class": map[string]any{"type": "string"}}, nil),
			Handler:     a.toolListServerTypes,
		},
		{
			Name: "instance_list_locations",
			Description: "List the VPS regions available from the bound provider, live from upstream. " +
				"Returns name + city + country + network_zone for each. " +
				"Use to discover valid `region` values for instance_create. Args: provider? (default: bound provider).",
			InputSchema: schemaObject(map[string]any{"provider": map[string]any{"type": "string"}, "provider_connection_id": map[string]any{"type": "integer", "minimum": 1}, "region": map[string]any{"type": "string"}, "resource_class": map[string]any{"type": "string"}}, nil),
			Handler:     a.toolListLocations,
		},
		{
			Name: "instance_list_images",
			Description: "List OS images available from the bound provider, live from upstream (system images only — snapshots/backups/apps excluded). " +
				"Returns name + os_flavor + os_version + architecture. " +
				"Use to discover valid `image` values for instance_create. Args: provider? (default: bound provider).",
			InputSchema: schemaObject(map[string]any{"provider": map[string]any{"type": "string"}, "provider_connection_id": map[string]any{"type": "integer", "minimum": 1}, "region": map[string]any{"type": "string"}, "resource_class": map[string]any{"type": "string"}}, nil),
			Handler:     a.toolListImages,
		},
	}...)
}

func volumePrepareObjectSchema(description string) map[string]any {
	return map[string]any{
		"type":        "object",
		"description": description,
		"properties": map[string]any{
			"filesystem":      map[string]any{"type": "string", "enum": []string{"ext4", "xfs"}},
			"mount_path":      map[string]any{"type": "string"},
			"owner":           map[string]any{"type": "string"},
			"mode":            map[string]any{"type": "string"},
			"mount_options":   map[string]any{"type": "string"},
			"format_if_blank": map[string]any{"type": "boolean"},
		},
		"required": []string{"mount_path"},
	}
}

// ─── Handlers ─────────────────────────────────────────────────────

func (a *App) toolListProviders(ctx *sdk.AppCtx, _ map[string]any) (any, error) {
	providers := boundInstanceProviders(ctx)
	defaultProvider := ""
	for _, provider := range providers {
		if provider.Default {
			defaultProvider = provider.Provider
			break
		}
	}
	return map[string]any{"providers": providers, "default": defaultProvider, "count": len(providers)}, nil
}

func (a *App) toolCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	name := strArg(args, "name")
	if name == "" {
		return nil, errors.New("name required")
	}
	provider := strArg(args, "provider")
	firewall, err := firewallPolicyArg(args)
	if err != nil {
		return nil, err
	}
	setup, err := parseSetup(args)
	if err != nil {
		return nil, err
	}
	in := CreateInstanceInput{
		Firewall: firewall, Setup: setup,
		Name: name, Provider: provider, ProviderConnectionID: int64Arg(args, "provider_connection_id"),
		Region: strArg(args, "region"), Size: strArg(args, "size"), Image: strArg(args, "image"), TagsJSON: strArg(args, "tags_json"),
		Storage:      storageRequestArg(args),
		ElasticMetal: elasticMetalConfigArg(args), OVH: ovhOrderArg(args),
	}
	if value, present := args["retain_for_diagnosis"]; present {
		in.RetainOnFailureSet = true
		in.RetainOnFailure, _ = value.(bool)
	}
	inst, err := provisionInstance(ctx, in)
	if err != nil {
		return nil, err
	}
	return map[string]any{"instance": inst.stripSecrets()}, nil
}

func elasticMetalConfigArg(args map[string]any) *ElasticMetalConfig {
	raw, _ := args["elastic_metal"].(map[string]any)
	if len(raw) == 0 {
		return nil
	}
	schema, _ := raw["partitioning_schema"].(map[string]any)
	return &ElasticMetalConfig{RAIDLevel: strArg(raw, "raid_level"), PartitioningSchema: schema, RetainFlexibleIPs: boolArg(raw, "retain_flexible_ips", false)}
}

func storageRequestArg(args map[string]any) InstanceStorageRequest {
	storage, _ := args["storage"].(map[string]any)
	boot, _ := storage["boot"].(map[string]any)
	if len(boot) == 0 {
		return InstanceStorageRequest{}
	}
	return InstanceStorageRequest{Boot: &BootStorageRequest{
		SizeGB: intArg(boot, "size_gb", 0), StorageClass: strArg(boot, "storage_class"), Tier: strArg(boot, "tier"), ProviderType: strArg(boot, "provider_type"), DeletePolicy: strArg(boot, "delete_policy"),
	}}
}

func (a *App) toolRegister(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return registerHost(ctx, args)
}

func (a *App) toolGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := int64Arg(args, "id")
	inst, err := dbGetInstance(ctx.AppDB(), id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"instance": inst.stripSecrets()}, nil
}

func (a *App) toolList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	provider := strArg(args, "provider")
	status := strArg(args, "status")
	rows, err := dbListInstances(ctx.AppDB(), provider, status)
	if err != nil {
		return nil, err
	}
	stripped := make([]*Instance, 0, len(rows))
	for _, r := range rows {
		stripped = append(stripped, r.stripSecrets())
	}
	if stripped, err = filterConnected(stripped, args["connected"]); err != nil {
		return nil, err
	}
	return map[string]any{"instances": stripped, "count": len(stripped)}, nil
}

func (a *App) toolDestroy(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, ErrLocalInstanceImmutable
	}
	inst, err := dbGetInstance(ctx.AppDB(), id)
	if err != nil {
		return nil, err
	}
	options := DestroyOptions{Force: boolArg(args, "force", false), RetainFlexibleIPs: boolArg(args, "retain_flexible_ips", false)}
	if value, present := args["retain_volumes"]; present {
		parsed, ok := value.(bool)
		if !ok {
			return nil, errors.New("retain_volumes must be a boolean")
		}
		options.RetainVolumes = &parsed
	}
	cleanup := machineCleanupFor(ctx.AppDB(), inst)
	if err := destroyManagedInstanceWithOptions(ctx, inst, options); err != nil {
		return nil, err
	}
	return destroyResult(ctx.AppDB(), id, cleanup), nil
}

func (a *App) toolUpgrade(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := int64Arg(args, "id")
	size := strArg(args, "size")
	inst, err := dbGetInstance(ctx.AppDB(), id)
	if err != nil {
		return nil, err
	}
	res, err := upgradeProviderInstance(ctx, inst, UpgradeInstanceInput{
		Size:        size,
		UpgradeDisk: boolArg(args, "upgrade_disk", false),
		Wait:        true,
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (a *App) toolRunCommand(callCtx context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := int64Arg(args, "id")
	cmd := strArg(args, "cmd")
	if cmd == "" {
		return nil, errors.New("cmd required")
	}
	stdin := ""
	if raw := args["stdin"]; raw != nil {
		// Agent tool inputs are kept in the platform's telemetry, so a secret
		// must not come this way. Calls from other apps are not recorded.
		if c := sdk.CallerFrom(callCtx); c != nil && c.AgentID > 0 && c.AppInstallID == 0 {
			return nil, errors.New("stdin is only accepted from other apps: agent tool inputs are recorded by the platform. If you sent a secret, replace it")
		}
		var ok bool
		if stdin, ok = raw.(string); !ok {
			return nil, errors.New("stdin must be a string")
		}
		if len(stdin) > maxCommandStdinBytes {
			return nil, errCommandStdinTooLarge
		}
	}
	timeout := time.Duration(intArg(args, "timeout_s", 30)) * time.Second
	inst, err := dbGetInstance(ctx.AppDB(), id)
	if err != nil {
		return nil, err
	}
	var output string
	var exit int
	if inst.IsLocal() {
		output, exit, err = runLocalWithStdin(cmd, stdin, timeout)
	} else {
		if inst.Status != "ready" {
			return nil, fmt.Errorf("instance not ready (status=%s)", inst.Status)
		}
		output, exit, err = runSSHWithStdin(inst, cmd, stdin, timeout)
	}
	res := map[string]any{
		"id":        id,
		"output":    output,
		"exit_code": exit,
	}
	if err != nil {
		res["error"] = err.Error()
	}
	return res, nil
}

func (a *App) toolUploadFile(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := int64Arg(args, "id")
	path := strArg(args, "path")
	contentB64 := strArg(args, "content_b64")
	if path == "" || contentB64 == "" {
		return nil, errors.New("path and content_b64 required")
	}
	inst, err := dbGetInstance(ctx.AppDB(), id)
	if err != nil {
		return nil, err
	}
	var n int
	if inst.IsLocal() {
		n, err = uploadLocal(ctx, path, contentB64)
	} else {
		if inst.Status != "ready" {
			return nil, fmt.Errorf("instance not ready (status=%s)", inst.Status)
		}
		n, err = uploadSSH(inst, path, contentB64)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "path": path, "bytes_written": n}, nil
}

func (a *App) toolDownloadFile(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := int64Arg(args, "id")
	path := strArg(args, "path")
	if path == "" {
		return nil, errors.New("path required")
	}
	inst, err := dbGetInstance(ctx.AppDB(), id)
	if err != nil {
		return nil, err
	}
	var contentB64 string
	var n int
	if inst.IsLocal() {
		contentB64, n, err = downloadLocal(ctx, path)
	} else {
		if inst.Status != "ready" {
			return nil, fmt.Errorf("instance not ready (status=%s)", inst.Status)
		}
		contentB64, n, err = downloadSSH(inst, path)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "path": path, "content_b64": contentB64, "bytes": n}, nil
}

func (a *App) toolWaitReady(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return waitReadyWithOptions(context.Background(), ctx, args)
}

func (a *App) toolMetrics(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return liveMonitoring(ctx, int64Arg(args, "id"))
}

func (a *App) toolListServerTypes(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	ctx, release := scopedCatalog(ctx, catalogOptions{ConnectionID: int64Arg(args, "provider_connection_id"), Zone: strArg(args, "region"), ResourceClass: strArg(args, "resource_class")})
	defer release()
	provider, err := resolveInstanceProvider(ctx, strArg(args, "provider"))
	if err != nil {
		return nil, err
	}
	types, err := listServerTypes(ctx, provider)
	if err != nil {
		return nil, err
	}
	return map[string]any{"provider": provider, "server_types": types, "count": len(types)}, nil
}

func (a *App) toolListLocations(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	ctx, release := scopedCatalog(ctx, catalogOptions{ConnectionID: int64Arg(args, "provider_connection_id"), Zone: strArg(args, "region"), ResourceClass: strArg(args, "resource_class")})
	defer release()
	provider, err := resolveInstanceProvider(ctx, strArg(args, "provider"))
	if err != nil {
		return nil, err
	}
	locs, err := listLocations(ctx, provider)
	if err != nil {
		return nil, err
	}
	return map[string]any{"provider": provider, "locations": locs, "count": len(locs)}, nil
}

func (a *App) toolListImages(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	ctx, release := scopedCatalog(ctx, catalogOptions{ConnectionID: int64Arg(args, "provider_connection_id"), Zone: strArg(args, "region"), ResourceClass: strArg(args, "resource_class")})
	defer release()
	provider, err := resolveInstanceProvider(ctx, strArg(args, "provider"))
	if err != nil {
		return nil, err
	}
	imgs, err := listImages(ctx, provider)
	if err != nil {
		return nil, err
	}
	return map[string]any{"provider": provider, "images": imgs, "count": len(imgs)}, nil
}

// ─── arg helpers ──────────────────────────────────────────────────

func strArg(args map[string]any, key string) string {
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func intArg(args map[string]any, key string, def int) int {
	if v, ok := args[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		case int64:
			return int(n)
		}
	}
	return def
}

func int64Arg(args map[string]any, key string) int64 {
	if v, ok := args[key]; ok {
		switch n := v.(type) {
		case float64:
			return int64(n)
		case int:
			return int64(n)
		case int64:
			return n
		}
	}
	return 0
}

func boolArg(args map[string]any, key string, def bool) bool {
	if v, ok := args[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return def
}

func schemaObject(props map[string]any, required []string) map[string]any {
	out := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}
