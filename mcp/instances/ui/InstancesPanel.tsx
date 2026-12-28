import { RuntimeStorage, storageWarning, useRuntimeStorage } from "./RuntimeStorage";
import {MonitoringHistory, type MonitoringStatus} from "./MonitoringHistory";
import { normalizeArchitecture } from "./catalog-state";
// InstancesPanel — install-settings admin view for the instances app.
//
// Shows the host fleet: local (always present, id=0) plus any
// provisioned VPS rows. Per-host card surfaces vitals (CPU / mem /
// disk / load / uptime), status, IP, and destroy / refresh actions.
//
// Apps that consume Instances (Live Link self-vps, Deploy SSHRuntime,
// future Containers / Backup) own their own surfaces — this panel
// just inventories the substrate.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
}

interface SetupOptions { baseline: boolean; docker: boolean; runtimes: boolean; apps?: boolean; }
interface PublicSSH { enabled: boolean; paused?: boolean; host?: string; port?: number; allowed_cidrs?: string[]; max_connections?: number; firewall?: string; error?: string; }
interface Instance {
  enrollment_peer?: string;
  connect_mode?: "direct" | "vpn" | "reverse_tunnel" | "local";
  connected?: boolean;
  last_seen_at?: string;
  public_ssh?: PublicSSH;
  setup?: { requested: SetupOptions; status: string; stage: string; completed: string[]; error?: string; facts?: { platform: string; architecture: string; os: string }; verified?: { docker: boolean; runtimes: boolean; metrics: boolean; apps?: boolean } };
  provider_connection_id?: number;
  id: number;
  name: string;
  provider: string;
  provider_id?: string;
  public_ipv4?: string;
  public_ipv6?: string;
  ssh_host?: string;
  ssh_port?: number;
  status: string;
  region?: string;
  size?: string;
  image?: string;
  platform?: string;
  resource_class?: string;
  deletable_at?: string;
  ssh_user?: string;
  ssh_public_key?: string;
  resources_json?: string;
  storage_json?: string;
  ports_json?: string;
  monthly_cost_cents: number;
  error?: string;
	lifecycle_stage?: string;
	primary_error?: string;
	cleanup_error?: string;
	provider_checked_at?: string;
  created_at?: string;
  ready_at?: string;
  capabilities?: {
    run: boolean;
    upload: boolean;
    download: boolean;
    metrics: boolean;
    tunnel: boolean;
    destroy: boolean;
    upgrade: boolean;
  };
}

interface InstanceVolumeWire {
  provider_connection_id?: number;
  id: number;
  instance_id?: number;
  provider: string;
  provider_volume_id: string;
  name: string;
  role: "boot" | "data";
  storage_class: "local" | "block" | "network" | "ephemeral";
  tier: string;
  provider_type?: string;
  size_gb: number;
  region?: string;
  status: string;
  filesystem?: string;
  mount_path?: string;
  device_path?: string;
  guest_ready?: boolean;
  delete_policy: "retain" | "with_instance";
  error?: string;
}

interface ObjectStorageWire {
 setup?: { stage: string; error?: string; cors_origins?: string[] };
  id: number;
  name: string;
  provider: string;
  provider_connection_id: number;
  provider_id: string;
  status: string;
  region?: string;
  plan?: string;
  endpoint?: string;
  bucket?: string;
  access_key_id?: string;
  error?: string;
  created_at?: string;
}

interface ObjectStorageCredentialsWire {
  endpoint: string;
  region?: string;
  bucket?: string;
  access_key_id: string;
  secret_access_key: string;
  expires_at?: string;
  scope?: string;
  shown_once: boolean;
}

interface ObjectStorageProviderWire {
  provider: string;
  connection_id: number;
  default: boolean;
}

interface StorageCapabilitiesWire {
  provider: string;
  boot_size_configurable: boolean;
  data_volumes: boolean;
  dynamic_attach: boolean;
  detach: boolean;
  resize: boolean;
  guest_prepare?: boolean;
  guest_filesystems?: string[];
  notes?: string;
  storage_classes?: Array<"local" | "block" | "network" | "ephemeral">;
  tiers: Array<{ name: string; storage_class?: string; provider_type?: string; description?: string }>;
}

interface MetricsWire {
  resource_timestamp?: string;
  resource_error?: string;
  net?: Array<{iface:string;rx_bps:number;tx_bps:number}>;
  io?: Array<{device:string;read_bps:number;write_bps:number}>;
  timestamp: string;
  cpu: { total_pct: number; cores?: number; peak_pct?: number; busiest_core_pct?: number; iowait_pct?: number; steal_pct?: number };
  mem: { used_bytes: number; total_bytes: number; available_bytes: number };
  disk: Array<{ mount: string; used_bytes: number; total_bytes: number; used_pct: number }>;
  load: { l1: number; l5: number; l15: number };
  uptime_s: number;
  process_count: number;
}

const API = "/api/apps/instances/api";

// Home widgets link to /apps/instances/page?instance_id=<id>.
export function panelFocusInstanceID(search: string): number | undefined {
  const raw = new URLSearchParams(search.startsWith("?") ? search.slice(1) : search).get("instance_id");
  if (raw === null || raw === "") return undefined;
  const id = Number(raw);
  return Number.isSafeInteger(id) && id >= 0 ? id : undefined;
}

export function presenceText(inst: Pick<Instance, "connected" | "last_seen_at">, now = Date.now()): string {
  if (inst.connected) return "online";
  if (!inst.last_seen_at) return "never reached";
  const seconds = Math.max(0, Math.floor((now - Date.parse(inst.last_seen_at)) / 1000));
  const age = seconds < 120 ? `${seconds}s` : seconds < 7200 ? `${Math.floor(seconds / 60)}m` : seconds < 172800 ? `${Math.floor(seconds / 3600)}h` : `${Math.floor(seconds / 86400)}d`;
  return `offline · seen ${age} ago`;
}

// The command a customer uses to reach a tunnel machine from the internet.
export function publicSSHCommand(inst: Pick<Instance, "public_ssh" | "ssh_user">): string {
  const p = inst.public_ssh;
  if (!p?.enabled || p.paused || !p.host || !p.port) return "";
  return `ssh -p ${p.port} ${inst.ssh_user || "USER"}@${p.host}`;
}

function PresenceLabel({ inst }: { inst: Instance }) {
  const text = presenceText(inst);
  return <span className={inst.connected ? "text-green" : "text-text-dim"} title={inst.last_seen_at ? `Last reached ${new Date(inst.last_seen_at).toLocaleString()}` : "Not reached yet"}>
    {text}
  </span>;
}

function statusColor(s: string): string {
  if (s === "ready") return "text-green";
  if (s === "provisioning" || s === "pending" || s === "upgrading" || s === "destroying") return "text-blue";
  if (s === "error") return "text-red";
  return "text-text-dim";
}

function formatBytes(n: number): string {
  if (!n) return "—";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} kB`;
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`;
  return `${(n / 1024 / 1024 / 1024).toFixed(1)} GB`;
}

function formatUptime(s: number): string {
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}

// Subtle border + divider colors used throughout the card. The
// dashboard's `--border` token reads as too bright in dark mode, so
// we lean on rgba inline-style borders that sit at ~5% opacity over
// the background. Same reason we colorize bars with explicit hex
// rather than `bg-…/N` opacity classes.
const SUBTLE_BORDER = "rgba(255,255,255,0.05)";
const FAINT_DIVIDER = "rgba(255,255,255,0.04)";
const SUB_CARD_BG = "rgba(255,255,255,0.015)";
const HEADER_STRIP_BG = "rgba(255,255,255,0.025)";

// Color ramps for utilization. Returns a CSS color literal so callers
// can stick it into inline style (Tailwind arbitrary classes like
// bg-[#…] don't ship to the panel CSS bundle — feedback_no_arbitrary_tailwind_in_panels).
function pctColor(pct: number): string {
  if (pct >= 90) return "#dc2626"; // red-600
  if (pct >= 75) return "#f59e0b"; // amber-500
  if (pct >= 50) return "#eab308"; // yellow-500
  return "#16a34a";                 // green-600
}

function loadColor(l1: number, cores?: number): string {
  if (cores && cores > 0) {
    const ratio = l1 / cores;
    if (ratio >= 1) return "#dc2626";
    if (ratio >= 0.7) return "#f59e0b";
    return "#16a34a";
  }
  if (l1 >= 4) return "#dc2626";
  if (l1 >= 2) return "#f59e0b";
  return "#16a34a";
}

function formatCPUDetail(cpu: MetricsWire["cpu"]): string {
  const pct = `${cpu.total_pct.toFixed(1)}%`;
  return cpu.cores && cpu.cores > 0 ? `${pct} · ${cpu.cores} vCPU` : pct;
}

function providerCurrencySymbol(provider?: string): string {
  return ["digitalocean", "runpod", "upcloud", "vultr", "aws-ec2", "huawei-cloud", "linode", "ovhcloud"].includes(provider || "") ? "$" : "€";
}

function formatProviderPrice(cents: number, provider?: string): string {
  if (!cents) return "";
  return `${providerCurrencySymbol(provider)}${(cents / 100).toFixed(2)}`;
}

function formatRemoteTotal(instances: Instance[]): string {
  const priced = instances.filter((i) => i.provider !== "local" && i.monthly_cost_cents > 0);
  if (priced.length === 0) return "";
  const totals = new Map<string, number>();
  for (const item of priced) { const currency = providerCurrencySymbol(item.provider); totals.set(currency, (totals.get(currency) || 0) + item.monthly_cost_cents); }
  return [...totals].map(([currency, cents]) => `${currency}${(cents / 100).toFixed(2)}`).join(" + ");
}

function deletionLockLabel(inst: Instance): string {
  if (!inst.deletable_at || inst.capabilities?.destroy) return "";
  const date = new Date(inst.deletable_at);
  if (!Number.isFinite(date.getTime()) || date.getTime() <= Date.now()) return "";
  return `Delete after ${date.toLocaleString()}`;
}

function resourceSummary(inst: Instance): string {
  if (!inst.resources_json) return "";
  try {
    const parsed = JSON.parse(inst.resources_json);
    const accelerators = Array.isArray(parsed?.accelerators) ? parsed.accelerators : [];
    const gpu = accelerators
      .filter((a: any) => a?.kind === "gpu")
      .map((a: any) => {
        const count = Number(a.count || 1);
        const model = String(a.model || "GPU").replace(/^NVIDIA\s+/i, "");
        return `${count}x ${model}`;
      });
    if (gpu.length) return gpu.join(", ");
    const cores = Number(parsed?.cpu?.cores || 0);
    const mem = Number(parsed?.memory_gb || 0);
    const parts = [];
    if (cores) parts.push(`${cores} vCPU`);
    if (mem) parts.push(`${mem} GB RAM`);
    return parts.join(" · ");
  } catch {
    return "";
  }
}

// ─── Visuals ──────────────────────────────────────────────────────

// ProgressBar — labeled percentage with a colored fill. Width via
// inline style; Tailwind arbitrary widths don't compile in the
// dashboard's CSS bundle.
//
// Default height is 10px (up from the original 6px which read as a
// thin colored line against the dark backgrounds). Disk bars use the
// smaller 6px form for compact stacks.
function ProgressBar({
  pct, label, sublabel, height,
}: {
  pct: number;
  label?: string;
  sublabel?: string;
  height?: number;
}) {
  const clamped = Math.max(0, Math.min(100, pct));
  const h = height ?? 10;
  return (
    <div className="space-y-1">
      {(label || sublabel) && (
        <div className="flex justify-between items-baseline text-[11px]">
          {label && <span className="text-text-dim uppercase tracking-wider font-medium">{label}</span>}
          {sublabel && <span className="text-text font-mono">{sublabel}</span>}
        </div>
      )}
      <div
        className="w-full rounded-full overflow-hidden"
        // Track sits at ~5% white on a dark bg — readable as a track
        // without the bright outlined-rectangle effect we had before.
        style={{ height: `${h}px`, backgroundColor: "rgba(255,255,255,0.06)" }}
        title={`${clamped.toFixed(1)}%`}
      >
        <div
          className="h-full rounded-full transition-all duration-500"
          style={{ width: `${clamped}%`, backgroundColor: pctColor(clamped) }}
        />
      </div>
    </div>
  );
}

export default function InstancesPanel({ projectId, installId }: NativePanelProps) {
  const [view, setView] = useState<"compute" | "object-storage" | "volumes" | "runtime">("compute");
  const [storageRefresh, setStorageRefresh] = useState(0);
  const [instances, setInstances] = useState<Instance[] | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [showCreate, setShowCreate] = useState(false);
  const [onboarding, setOnboarding] = useState<Instance | "new" | null>(null);
  const [pendingDestroy, setPendingDestroy] = useState<Instance | null>(null);
  const [cleanup, setCleanup] = useState<{ name: string; command: string; note?: string } | null>(null);
  const [publicSSHInstance, setPublicSSHInstance] = useState<Instance | null>(null);
  const [pendingUpgrade, setPendingUpgrade] = useState<Instance | null>(null);
  const [volumeInstance, setVolumeInstance] = useState<Instance | null>(null);
  const focusInstanceID = useMemo(() => panelFocusInstanceID(typeof window === "undefined" ? "" : window.location.search), []);

  const withParams = useCallback(
    () =>
      new URLSearchParams({
        project_id: projectId,
        install_id: String(installId),
      }).toString(),
    [projectId, installId],
  );

  const store = useRuntimeStorage(`${API}/instances-artifact-store?${withParams()}`, storageRefresh);
  const warning = storageWarning(store);
  const load = useCallback(async () => {
    try {
      const r = await fetch(`${API}/instances?${withParams()}`, { credentials: "same-origin" });
      if (!r.ok) throw new Error(`${r.status}: ${await r.text().catch(() => "")}`);
      const j = (await r.json()) as { instances: Instance[] };
      setInstances(j.instances || []);
    } catch (e) {
      setError((e as Error).message);
      setInstances((previous) => previous ?? []);
    }
  }, [withParams]);

  useEffect(() => { load(); }, [load]);

  // Refresh status cards every 10s — provisioning rows can flip
  // ready, ready rows can flip to error, etc.
  useEffect(() => {
    const t = setInterval(() => { if (!document.hidden) load(); }, 10000);
    return () => clearInterval(t);
  }, [load]);

  const destroy = async (inst: Instance, options?: { force: boolean; retainVolumes?: boolean; retainFlexibleIPs: boolean }) => {
    setBusy(true);
    try {
	  const params = new URLSearchParams(withParams());
	  if (options) { params.set("force", String(options.force)); if (options.retainVolumes !== undefined) params.set("retain_volumes", String(options.retainVolumes)); params.set("retain_flexible_ips", String(options.retainFlexibleIPs)); }
      const r = await fetch(`${API}/instances/${inst.id}?${params.toString()}`, {
        method: "DELETE",
        credentials: "same-origin",
      });
      if (!r.ok) throw new Error(`${r.status}: ${await r.text().catch(() => "")}`);
      const result = await r.json().catch(() => ({}));
      setPendingDestroy(null);
      if (result.cleanup_command) setCleanup({ name: inst.name, command: result.cleanup_command, note: result.cleanup_note });
      await load();
    } catch (e) {
      setError("Destroy failed: " + (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const upgrade = async (inst: Instance, size: string, upgradeDisk: boolean) => {
    setBusy(true);
    try {
      const r = await fetch(`${API}/instances/${inst.id}/upgrade?${withParams()}`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ size, upgrade_disk: upgradeDisk }),
      });
      if (!r.ok) throw new Error(`${r.status}: ${await r.text().catch(() => "")}`);
      setPendingUpgrade(null);
      await load();
    } catch (e) {
      setError("Upgrade failed: " + (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  // Cost rollup: sum of monthly cost across remote (non-local)
  // instances. Local is free by construction; including it would just
  // confuse the number.
  const remoteInstances = (instances || []).filter((i) => i.provider !== "local");
  const remoteCount = remoteInstances.length;
  const monthlyTotal = formatRemoteTotal(remoteInstances);

  return (
    <div className="h-full flex flex-col">
      <header className="px-4 py-3 border-b border-border flex flex-wrap items-baseline gap-3">
        <h1 className="text-text font-semibold">Instances</h1>
        <span className="hidden md:inline text-xs text-text-muted">
          Provision compute, block volumes, and object storage across bound cloud providers.
        </span>
        <div className="flex flex-wrap items-center gap-1 ml-2">
          <button type="button" onClick={() => setView("compute")}
            className={`px-2 py-1 text-xs rounded ${view === "compute" ? "bg-bg-input text-text" : "text-text-muted hover:text-text"}`}>
            Compute
          </button>
          <button type="button" onClick={() => setView("object-storage")}
            className={`px-2 py-1 text-xs rounded ${view === "object-storage" ? "bg-bg-input text-text" : "text-text-muted hover:text-text"}`}>
            Object storage
          </button>
          <button type="button" className="px-2 py-1 text-xs rounded" onClick={() => setView("volumes")}>Volumes</button>
          <button type="button" onClick={() => setView("runtime")}
            className={`px-2 py-1 text-xs rounded ${view === "runtime" ? "bg-bg-input text-text" : "text-text-muted hover:text-text"}`}>
            Runtime storage{warning && <span className={`ml-1 ${warning}`} aria-label="Storage warning">●</span>}
          </button>
        </div>
        <span className="flex-1" />
        {view === "compute" && remoteCount > 0 && (
          <span
            className="text-xs text-text-muted px-2 py-0.5 rounded bg-bg-input/40 border border-border/40"
            title="Compute estimate from catalog prices; excludes storage, IPs, taxes, and unpriced resources"
          >
            {monthlyTotal ? (
              <>
                <span className="font-mono text-text">{monthlyTotal}</span>
                <span className="text-text-dim">/mo compute estimate</span>
                <span className="text-text-dim mx-1">·</span>
              </>
            ) : null}
            <span className="text-text-dim">{remoteCount} remote</span>
          </span>
        )}
        {view === "compute" && <button
          type="button"
          onClick={() => setShowCreate(true)}
          className="px-2 py-0.5 text-xs border border-accent text-accent rounded hover:bg-accent hover:text-bg"
        >+ Provision</button>}
        {view === "compute" && <button type="button" onClick={() => setOnboarding("new")} className="px-2 py-0.5 text-xs border border-accent text-accent rounded">+ Add your server</button>}
        <button
          type="button"
          onClick={() => view !== "compute" ? setStorageRefresh((value) => value + 1) : load()}
          disabled={busy}
          className="px-2 py-0.5 text-xs border border-border rounded hover:bg-bg-input disabled:opacity-50"
        >Refresh</button>
      </header>

      {error && <div role="alert" className="relative z-50 px-4 py-2 bg-bg text-red text-xs border-b border-border">{error}<button className="ml-3" onClick={() => setError("")}>Dismiss</button></div>}

      <main className="flex-1 overflow-auto p-3 space-y-2">
        {view === "runtime" ? <RuntimeStorage store={store} /> : view === "volumes" ? (<GlobalVolumes withParams={withParams} instances={instances || []} refresh={storageRefresh} />) : view === "object-storage" ? (
          <ObjectStorageSection withParams={withParams} setError={setError} refresh={storageRefresh} />
        ) : instances === null ? (
          <div className="p-6 text-text-muted text-sm">Loading…</div>
        ) : instances.length === 0 ? (
          <div className="p-6 text-text-muted text-sm">No instances. Local should auto-seed at app boot.</div>
        ) : (
          instances.map((inst) => (
            <InstanceCard
              key={inst.id}
              inst={inst}
              focused={inst.id === focusInstanceID}
              withParams={withParams}
              busy={busy}
              onUpgrade={() => setPendingUpgrade(inst)}
              onVolumes={() => setVolumeInstance(inst)}
              onDestroy={() => setPendingDestroy(inst)}
              onSetup={() => setOnboarding(inst)}
              onPublicSSH={() => setPublicSSHInstance(inst)}
            />
          ))
        )}
      </main>

      {onboarding && <HostOnboardingDialog initial={onboarding === "new" ? undefined : onboarding} withParams={withParams} onClose={() => setOnboarding(null)} onChange={load} />}
      {pendingDestroy && (
        <DestroyConfirmDialog
          inst={pendingDestroy}
          busy={busy}
          onCancel={() => setPendingDestroy(null)}
		  onConfirm={(options) => destroy(pendingDestroy, options)}
        />
      )}

      {cleanup && <CleanupCommandDialog name={cleanup.name} command={cleanup.command} note={cleanup.note} onClose={() => setCleanup(null)} />}
      {publicSSHInstance && <PublicSSHDialog inst={publicSSHInstance} withParams={withParams} onClose={() => setPublicSSHInstance(null)} onChange={load} />}

      {volumeInstance && (
        <VolumesDialog
          inst={volumeInstance}
          withParams={withParams}
          onClose={() => setVolumeInstance(null)}
          setError={setError}
        />
      )}

      {pendingUpgrade && (
        <UpgradeDialog
          inst={pendingUpgrade}
          busy={busy}
          withParams={withParams}
          onCancel={() => setPendingUpgrade(null)}
          onConfirm={(size, upgradeDisk) => upgrade(pendingUpgrade, size, upgradeDisk)}
        />
      )}

      {showCreate && (
        <CreateDialog
          onClose={() => setShowCreate(false)}
          onCreated={() => { setShowCreate(false); load(); }}
          withParams={withParams}
          setError={setError}
        />
      )}
    </div>
  );
}

export function ObjectStorageSection({ withParams, setError, refresh }: {
  withParams: () => string;
  setError: (value: string) => void;
  refresh: number;
}) {
  const [items, setItems] = useState<ObjectStorageWire[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [showCreate, setShowCreate] = useState(false);
  const [credentialResult, setCredentialResult] = useState<{
    object_storage: ObjectStorageWire;
    credentials: ObjectStorageCredentialsWire | null;
    warning?: string;
    warnings?: string[];
  } | null>(null);

  const load = useCallback(async () => {
    try {
      const response = await fetch(`${API}/object-storage?${withParams()}`, { credentials: "same-origin" });
      if (!response.ok) throw new Error(`${response.status}: ${await response.text().catch(() => "")}`);
      const body = await response.json();
      setItems(body.object_storages || []);
    } catch (error) {
      setItems([]);
      setError("Object storage failed: " + (error as Error).message);
    }
  }, [setError, withParams]);

  useEffect(() => { load(); }, [load, refresh]);

  const rotate = async (item: ObjectStorageWire) => {
    if (!window.confirm(`Rotate credentials for ${item.name}? The previous key will stop working.`)) return;
    setBusy(true);
    try {
      const response = await fetch(`${API}/object-storage/${item.id}/rotate-credentials?${withParams()}`, {
        method: "POST", credentials: "same-origin",
      });
      if (!response.ok) throw new Error(`${response.status}: ${await response.text().catch(() => "")}`);
      setCredentialResult(await response.json());
      await load();
    } catch (error) {
      setError("Credential rotation failed: " + (error as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const [setupTarget, setSetupTarget] = useState<ObjectStorageWire | null>(null);
  const [setupAccess, setSetupAccess] = useState("");
  const [setupSecret, setSetupSecret] = useState("");
  const [setupRotate, setSetupRotate] = useState(false);
  const retrySetup = (item: ObjectStorageWire) => {setSetupAccess("");setSetupSecret("");setSetupRotate(false);setSetupTarget(item)};
  const submitSetup = async (event: React.FormEvent) => {
    event.preventDefault(); if(!setupTarget) return; setBusy(true);
    try {
      const body={id:setupTarget.id,setup:{cors_origins:setupTarget.setup?.cors_origins || []},...(setupRotate ? {rotate_credentials:true} : {credentials:{access_key_id:setupAccess,secret_access_key:setupSecret}})};
      const response=await fetch(`${API}/object-storage?${withParams()}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify(body)});
      if(!response.ok) throw new Error(await response.text());
      setCredentialResult(await response.json());setSetupSecret("");setSetupTarget(null);await load();
    }catch(error){setError((error as Error).message)}finally{setBusy(false)}
  };
  const destroy = async (item: ObjectStorageWire) => {
    const scope = item.bucket ? `bucket ${item.bucket}` : `subscription ${item.name}`;
    if (!window.confirm(`Permanently delete ${scope}? Scaleway buckets must be empty. This cannot be undone.`)) return;
	setCredentialResult(null);
    setBusy(true);
    try {
      const response = await fetch(`${API}/object-storage/${item.id}?confirm=true&${withParams()}`, {
        method: "DELETE", credentials: "same-origin",
      });
      if (!response.ok) throw new Error(`${response.status}: ${await response.text().catch(() => "")}`);
      await load();
    } catch (error) {
      setError("Object storage destroy failed: " + (error as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-center gap-2 px-1 pb-1">
        <div>
          <div className="text-sm text-text font-medium">Object storage</div>
          <div className="text-[11px] text-text-muted">Instances sets up a private bucket and browser access, then returns S3 credentials.</div>
        </div>
        <span className="flex-1" />
        <button type="button" onClick={() => setShowCreate(true)}
          className="px-2 py-1 text-xs border border-accent text-accent rounded hover:bg-accent hover:text-bg">
          + Provision object storage
        </button>
      </div>

      {items === null ? (
        <div className="p-6 text-sm text-text-muted">Loading object storage…</div>
      ) : items.length === 0 ? (
        <div className="rounded p-6 text-sm text-text-muted" style={{ border: `1px solid ${SUBTLE_BORDER}` }}>
          No object-storage resources are tracked yet.
        </div>
      ) : items.map((item) => (
        <article key={item.id} className="rounded overflow-hidden" style={{ border: `1px solid ${SUBTLE_BORDER}` }}>
          <div className="px-3 py-2 flex flex-wrap items-center gap-2" style={{ backgroundColor: HEADER_STRIP_BG }}>
            <span className={statusColor(item.status) + " text-sm"}>●</span>
            <div className="min-w-0">
              <div className="text-sm text-text font-semibold truncate">{item.name}</div>
              <div className="text-[10px] text-text-dim">{[item.provider, item.region, item.plan].filter(Boolean).join(" · ")}</div>
            </div>
            <span className="flex-1" />
            <span className={statusColor(item.status) + " text-[10px] uppercase tracking-wider"}>{item.status}</span>
            <><span className="text-xs">{item.setup ? `Setup: ${item.setup.stage}` : "Setup not configured"}</span><button disabled={busy} onClick={() => retrySetup(item)} className="text-xs border border-border rounded px-2">{item.setup ? "Retry setup" : "Configure storage"}</button></>
            <button type="button" disabled={busy} onClick={() => rotate(item)}
              className="px-2 py-0.5 text-[10px] border border-blue/60 text-blue rounded disabled:opacity-50">
              Rotate credentials
            </button>
            <button type="button" disabled={busy} onClick={() => destroy(item)}
              className="px-2 py-0.5 text-[10px] border border-red/60 text-red rounded disabled:opacity-50">
              Destroy
            </button>
          </div>
          <div className="p-3 grid grid-cols-1 md:grid-cols-3 gap-3 text-[11px]">
            <div><span className="text-text-dim block uppercase tracking-wider text-[9px]">Endpoint</span><span className="text-text font-mono break-all">{item.endpoint || "—"}</span></div>
            <div><span className="text-text-dim block uppercase tracking-wider text-[9px]">Bucket / resource</span><span className="text-text font-mono break-all">{item.bucket || item.provider_id}</span></div>
            <div><span className="text-text-dim block uppercase tracking-wider text-[9px]">Access key ID</span><span className="text-text font-mono break-all">{item.access_key_id || "—"}</span></div>
          </div>
          {item.error && <div className="px-3 pb-3 text-[11px] text-red">{item.error}</div>}
        </article>
      ))}

      {setupTarget && <div className="fixed inset-0 z-40 flex items-center justify-center bg-black/60"><form onSubmit={submitSetup} className="bg-bg border border-border rounded p-5 space-y-3">
        <h2>Configure {setupTarget.name}</h2><p className="text-xs">Use your saved S3 credentials to resume bucket setup.</p>
        <input aria-label="S3 access key" autoComplete="off" value={setupAccess} onChange={event=>setSetupAccess(event.target.value)} disabled={setupRotate} placeholder="Access key ID" className="block bg-bg-input border border-border rounded p-2" />
        <input aria-label="S3 secret key" type="password" autoComplete="new-password" value={setupSecret} onChange={event=>setSetupSecret(event.target.value)} disabled={setupRotate} placeholder="Secret access key" className="block bg-bg-input border border-border rounded p-2" />
        <label className="block text-xs"><input type="checkbox" checked={setupRotate} onChange={event=>setSetupRotate(event.target.checked)} /> Replace lost credentials (invalidates existing keys)</label>
        <button type="button" onClick={()=>{setSetupTarget(null);setSetupSecret("")}}>Cancel</button><button type="submit" disabled={busy||(!setupRotate&&(!setupAccess||!setupSecret))} className="ml-3">Run bucket setup</button>
      </form></div>}
      {showCreate && (
        <CreateObjectStorageDialog
          withParams={withParams}
          onClose={() => setShowCreate(false)}
          onCreated={(result) => { setShowCreate(false); setCredentialResult(result); load(); }}
          setError={setError}
        />
      )}
      {credentialResult && (
        <ObjectStorageCredentialsDialog result={credentialResult} onClose={() => setCredentialResult(null)} />
      )}
    </section>
  );
}

function CreateObjectStorageDialog({ withParams, onClose, onCreated, setError }: {
  withParams: () => string;
  onClose: () => void;
  onCreated: (result: { object_storage: ObjectStorageWire; credentials: ObjectStorageCredentialsWire | null; warning?: string }) => void;
  setError: (value: string) => void;
}) {
  const [providers, setProviders] = useState<ObjectStorageProviderWire[]>([]);
  const [connectionID, setConnectionID] = useState(0);
  const [locations, setLocations] = useState<any[]>([]);
  const [plans, setPlans] = useState<any[]>([]);
  const [name, setName] = useState("");
  const [region, setRegion] = useState("");
  const [plan, setPlan] = useState("");
  const [bucket, setBucket] = useState("");
  const [corsOrigins, setCorsOrigins] = useState("");
  const [requestKey] = useState(() => crypto.randomUUID());
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [localError, setLocalError] = useState("");

  const selectedProvider = providers.find((provider) => provider.connection_id === connectionID);

  useEffect(() => {
    (async () => {
      try {
        const response = await fetch(`${API}/object-storage-providers?${withParams()}`, { credentials: "same-origin" });
        if (!response.ok) throw new Error(`${response.status}: ${await response.text().catch(() => "")}`);
        const body = await response.json();
        const available = (body.providers || []) as ObjectStorageProviderWire[];
        setProviders(available);
        setConnectionID((available.find((provider) => provider.default) || available[0])?.connection_id || 0);
      } catch (error) {
        setLocalError((error as Error).message);
        setLoading(false);
      }
    })();
  }, [withParams]);

  useEffect(() => {
    if (!selectedProvider) {
      if (providers.length === 0) setLoading(false);
      return;
    }
    const controller = new AbortController();
    (async () => {
      setLoading(true); setLocations([]); setPlans([]); setRegion(""); setPlan("");
      setLocalError("");
      try {
        const params = new URLSearchParams(withParams());
        params.set("provider", selectedProvider.provider);
        params.set("provider_connection_id", String(selectedProvider.connection_id));
        const response = await fetch(`${API}/object-storage-plans?${params}`, { credentials: "same-origin", signal: controller.signal });
        if (!response.ok) throw new Error(`${response.status}: ${await response.text().catch(() => "")}`);
        const body = await response.json();
        if (controller.signal.aborted) return;
        const nextLocations = body.locations || [];
        const nextPlans = body.plans || [];
        setLocations(nextLocations);
        setPlans(nextPlans);
        setRegion(String(nextLocations[0]?.id ?? nextLocations[0]?.cluster_id ?? ""));
        setPlan(String(nextPlans[0]?.id ?? nextPlans[0]?.tier_id ?? ""));
      } catch (error) {
        if (!controller.signal.aborted) setLocalError((error as Error).message);
      } finally {
        if (!controller.signal.aborted) setLoading(false);
      }
    })();
    return () => controller.abort();
  }, [providers, selectedProvider, withParams]);

  const submit = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!selectedProvider) return;
    setBusy(true);
    setLocalError("");
    try {
      const response = await fetch(`${API}/object-storage?${withParams()}`, {
        method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          name: name.trim(), provider: selectedProvider.provider, provider_connection_id: selectedProvider.connection_id,
          region, plan, bucket: bucket.trim(), request_key: requestKey, setup: { private: true, cors_origins: corsOrigins.split(/[,\n]/).map(value => value.trim()).filter(Boolean) },
        }),
      });
      if (!response.ok) throw new Error(`${response.status}: ${await response.text().catch(() => "")}`);
      onCreated(await response.json());
    } catch (error) {
      const message = (error as Error).message;
      setLocalError(message);
      setError("Object storage provisioning failed: " + message);
    } finally {
      setBusy(false);
    }
  };

  const locationLabel = (location: any) => [location.name, location.location, location.region, location.country].filter(Boolean).join(" · ") || String(location.id);
  const planLabel = (candidate: any) => [candidate.name, candidate.label, candidate.description].filter(Boolean).join(" · ") || String(candidate.id);

  return (
    <div className="fixed inset-0 z-40 flex items-center justify-center bg-black/60" style={{ padding: 24 }} onClick={() => !busy && onClose()} role="presentation">
      <form onSubmit={submit} onClick={(event) => event.stopPropagation()} className="bg-bg border border-border rounded shadow-xl overflow-hidden" style={{ width: "min(560px, 100%)" }}>
        <div className="px-5 py-4 space-y-1" style={{ borderBottom: `1px solid ${SUBTLE_BORDER}` }}>
          <h2 className="text-text font-semibold">Provision object storage</h2>
          <p className="text-xs text-text-muted">Creates a private bucket and returns S3 credentials. Scaleway credentials grant Object Storage access across the selected project; use a dedicated project for isolation.</p>
        </div>
        <div className="p-5 space-y-4">
          {localError && <div className="text-xs text-red">{localError}</div>}
          <div>
            <label className="text-xs text-text-muted block mb-1">Provider account</label>
            <select value={connectionID} onChange={(event) => setConnectionID(Number(event.target.value))} disabled={busy || providers.length === 0}
              className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm disabled:opacity-50">
              {providers.length === 0 && <option value={0}>No compatible provider bound</option>}
              {providers.map((provider) => <option key={provider.connection_id} value={provider.connection_id}>{provider.provider} · connection {provider.connection_id}{provider.default ? " (default)" : ""}</option>)}
            </select>
          </div>
          <div>
            <label className="text-xs text-text-muted block mb-1">Name</label>
            <input value={name} onChange={(event) => setName(event.target.value)} required className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm" placeholder="media-production" />
          </div>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <div>
              <label className="text-xs text-text-muted block mb-1">Region / cluster</label>
              <select value={region} onChange={(event) => setRegion(event.target.value)} disabled={loading || !locations.length}
                className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm disabled:opacity-50">
                {locations.map((location) => {
                  const value = String(location.id ?? location.cluster_id ?? "");
                  return <option key={value} value={value}>{locationLabel(location)}</option>;
                })}
              </select>
            </div>
            <div>
              <label className="text-xs text-text-muted block mb-1">Plan / tier</label>
              <select value={plan} onChange={(event) => setPlan(event.target.value)} disabled={loading || !plans.length}
                className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm disabled:opacity-50">
                {plans.map((candidate) => {
                  const value = String(candidate.id ?? candidate.tier_id ?? "");
                  return <option key={value} value={value}>{planLabel(candidate)}</option>;
                })}
              </select>
            </div>
          </div>
          {(
            <div>
              <label className="text-xs text-text-muted block mb-1">Bucket name <span className="text-text-dim">(optional)</span></label>
              <input value={bucket} onChange={(event) => setBucket(event.target.value.toLowerCase())}
                className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm font-mono" placeholder="Generated automatically when blank" />
            </div>
          )}
          <div><label className="text-xs text-text-muted block mb-1">Allowed browser origins (optional, comma separated)</label><input value={corsOrigins} onChange={event => setCorsOrigins(event.target.value)} placeholder="https://app.example.com" className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm" /></div>
          <div className="rounded p-3 text-[11px] text-amber" style={{ backgroundColor: "rgba(245,158,11,0.06)", border: "1px solid rgba(245,158,11,0.18)" }}>
            Save the returned credentials after setup. Instances keeps no copy of the secret key.
          </div>
          <div className="flex justify-end gap-2">
            <button type="button" onClick={onClose} disabled={busy} className="px-3 py-1.5 text-sm border border-border rounded disabled:opacity-50">Cancel</button>
            <button type="submit" disabled={busy || loading || !name.trim() || !selectedProvider || !region || (selectedProvider?.provider === "vultr" && !plan)}
              className="px-3 py-1.5 text-sm bg-blue text-white rounded disabled:opacity-50">{busy ? "Provisioning…" : "Provision"}</button>
          </div>
        </div>
      </form>
    </div>
  );
}

function ObjectStorageCredentialsDialog({ result, onClose }: {
  result: { object_storage: ObjectStorageWire; credentials: ObjectStorageCredentialsWire | null; warning?: string; warnings?: string[] };
  onClose: () => void;
}) {
  const credentials = result.credentials;
 if (!credentials) return <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70"><div className="bg-bg border border-border rounded p-5 space-y-3"><h2>Storage setup: {result.object_storage.setup?.stage || result.object_storage.status}</h2><p>Credentials are not stored. Use your saved credentials to resume setup.</p>{result.object_storage.error && <p className="text-red">{result.object_storage.error}</p>}<button onClick={onClose}>Close</button></div></div>;
  const copy = (value: string) => navigator.clipboard.writeText(value);
  const copyAll = () => copy([
    `S3_ENDPOINT=${credentials.endpoint}`,
    credentials.region ? `S3_REGION=${credentials.region}` : "",
    credentials.bucket ? `S3_BUCKET=${credentials.bucket}` : "",
    `S3_ACCESS_KEY_ID=${credentials.access_key_id}`,
    `S3_SECRET_ACCESS_KEY=${credentials.secret_access_key}`,
    credentials.expires_at ? `S3_CREDENTIALS_EXPIRES_AT=${credentials.expires_at}` : "",
  ].filter(Boolean).join("\n"));
  const rows = [
    ["Endpoint", credentials.endpoint], ["Region", credentials.region || ""], ["Bucket", credentials.bucket || ""],
    ["Access key ID", credentials.access_key_id], ["Secret access key", credentials.secret_access_key],
    ["Credentials expire", credentials.expires_at || ""],
    ["Access scope", credentials.scope || "Provider resource"],
  ].filter((row) => row[1]);
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70" style={{ padding: 24 }} role="presentation">
      <div role="dialog" aria-modal="true" className="bg-bg border border-amber/40 rounded shadow-xl overflow-hidden" style={{ width: "min(680px, 100%)" }}>
        <div className="px-5 py-4 space-y-1" style={{ borderBottom: `1px solid ${SUBTLE_BORDER}` }}>
          <h2 className="text-text font-semibold">Save object-storage credentials</h2>
          <p className="text-xs text-amber">Shown once. Closing this dialog permanently removes the secret from the Instances UI.</p>
        </div>
        <div className="p-5 space-y-3">
          {rows.map(([label, value]) => (
            <div key={label}>
              <span className="text-[10px] text-text-dim uppercase tracking-wider block mb-1">{label}</span>
              <div className="flex items-center gap-2">
                <code className="flex-1 min-w-0 bg-bg-input border border-border rounded px-2 py-2 text-xs text-text break-all select-all">{value}</code>
                <button type="button" onClick={() => copy(value)} className="px-2 py-1 text-xs border border-border rounded">Copy</button>
              </div>
            </div>
          ))}
          {(result.warnings || []).map((warning) => <div key={warning} className="text-xs text-amber">{warning}</div>)}
          <div className="flex justify-between items-center pt-2">
            <button type="button" onClick={copyAll} className="px-3 py-1.5 text-sm border border-blue/60 text-blue rounded">Copy all as environment variables</button>
            <button type="button" onClick={onClose} className="px-3 py-1.5 text-sm bg-blue text-white rounded">I saved them</button>
          </div>
        </div>
      </div>
    </div>
  );
}

function DestroyConfirmDialog({
  inst, busy, onCancel, onConfirm,
}: {
  inst: Instance;
  busy: boolean;
  onCancel: () => void;
	 onConfirm: (options: { force: boolean; retainVolumes?: boolean; retainFlexibleIPs: boolean }) => void;
}) {
  const ip = inst.public_ipv4 || inst.public_ipv6 || "—";
	const [force, setForce] = useState(false);
	const [volumePolicy, setVolumePolicy] = useState<"existing" | "retain" | "delete">("existing");
	const [retainFlexibleIPs, setRetainFlexibleIPs] = useState(false);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !busy) onCancel();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [busy, onCancel]);

  return (
    <div
      className="fixed inset-0 z-40 flex items-center justify-center bg-black/60"
      style={{ padding: 24 }}
      onClick={() => { if (!busy) onCancel(); }}
      role="presentation"
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="destroy-instance-title"
        onClick={(e) => e.stopPropagation()}
        className="bg-bg border border-red/40 rounded shadow-xl overflow-hidden"
        style={{ width: "min(420px, 100%)" }}
      >
        <div
          className="px-5 py-4 space-y-1"
          style={{ borderBottom: `1px solid ${SUBTLE_BORDER}` }}
        >
          <h2 id="destroy-instance-title" className="text-text font-semibold">
            {inst.provider === "external" ? "Remove server" : "Destroy instance"}
          </h2>
          <p className="text-xs text-text-muted">
            {inst.provider === "external" ? "This forgets the registration. Your server and its workloads remain intact. Any enrollment VPN peer is revoked." : "This removes the host from Instances and terminates the upstream resource."}
          </p>
        </div>

        <div className="p-5 space-y-4">
          <div
            className="rounded p-3 space-y-2"
            style={{ backgroundColor: "rgba(220,38,38,0.08)", border: "1px solid rgba(220,38,38,0.22)" }}
          >
            <div className="flex items-baseline justify-between gap-3">
              <span className="text-sm text-text font-medium truncate">{inst.name}</span>
              <span className={statusColor(inst.status) + " text-[11px] uppercase tracking-wider font-medium"}>
                {inst.status}
              </span>
            </div>
            <div className="grid grid-cols-2 gap-2 text-[11px] text-text-dim">
              <span>Provider: <span className="text-text font-mono">{inst.provider}</span></span>
              <span>Host: <span className="text-text font-mono">{ip}</span></span>
              {inst.region && <span>Region: <span className="text-text font-mono">{inst.region}</span></span>}
              {inst.size && <span>Size: <span className="text-text font-mono">{inst.size}</span></span>}
            </div>
          </div>
		  <div className="space-y-2 text-xs text-text-muted">
			<label className="flex items-center gap-2">Managed volumes <select value={volumePolicy} onChange={(event) => setVolumePolicy(event.target.value as "existing" | "retain" | "delete")} className="bg-bg-input border border-border rounded px-2 py-1"><option value="existing">Use each volume policy</option><option value="retain">Retain all</option><option value="delete">Delete all managed volumes</option></select></label>
			{inst.size?.startsWith("elastic-metal/") && <label className="flex items-center gap-2"><input type="checkbox" checked={retainFlexibleIPs} onChange={(event) => setRetainFlexibleIPs(event.target.checked)} /> Retain Elastic Metal Flexible IPs</label>}
			<label className="flex items-center gap-2"><input type="checkbox" checked={force} onChange={(event) => setForce(event.target.checked)} /> Continue provider deletion if guest unmount over SSH fails</label>
		  </div>

          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={onCancel}
              disabled={busy}
              className="px-3 py-1.5 text-sm rounded border border-border text-text-muted hover:text-text disabled:opacity-50"
            >
              Cancel
            </button>
            <button
              type="button"
			  onClick={() => onConfirm({ force, retainVolumes: volumePolicy === "existing" ? undefined : volumePolicy === "retain", retainFlexibleIPs })}
              disabled={busy}
              className="px-3 py-1.5 text-sm rounded bg-red text-white hover:bg-red/90 disabled:opacity-50"
            >
              {busy ? "Destroying…" : "Destroy"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}

function UpgradeDialog({
  inst, busy, withParams, onCancel, onConfirm,
}: {
  inst: Instance;
  busy: boolean;
  withParams: () => string;
  onCancel: () => void;
  onConfirm: (size: string, upgradeDisk: boolean) => void;
}) {
  const [serverTypes, setServerTypes] = useState<ServerTypeWire[]>([]);
  const [size, setSize] = useState("");
  const [upgradeDisk, setUpgradeDisk] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !busy) onCancel();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [busy, onCancel]);

  useEffect(() => {
    (async () => {
      setLoading(true);
      setError(null);
      try {
        const qs = new URLSearchParams(withParams());
        qs.set("provider", inst.provider);
        const r = await fetch(`${API}/instances-server-types?${qs.toString()}`, { credentials: "same-origin" });
        if (!r.ok) throw new Error(`${r.status}: ${await r.text().catch(() => "")}`);
        const j = await r.json();
        const allTypes = ((j.server_types || []) as ServerTypeWire[])
          .filter((t) => !t.deprecated)
          .filter((t) => !inst.region || !t.available_in?.length || t.available_in.includes(inst.region))
          .sort((a, b) => catalogMonthlyPrice(a) - catalogMonthlyPrice(b));
        const current = allTypes.find((t) => t.name === inst.size);
        const types = allTypes.filter((t) => t.name !== inst.size);
        const upgrades = current
          ? types.filter((t) =>
              catalogMonthlyPrice(t) >= catalogMonthlyPrice(current) &&
              (t.cores > current.cores || t.memory_gb > current.memory_gb || t.disk_gb > current.disk_gb)
            )
          : types;
        setServerTypes(upgrades);
        if (upgrades.length) setSize(upgrades[0].name);
      } catch (e) {
        setError((e as Error).message);
      } finally {
        setLoading(false);
      }
    })();
  }, [inst.region, inst.size, withParams]);

  const selected = serverTypes.find((t) => t.name === size);
  const typeLabel = (t: ServerTypeWire) => {
    const specs = [
      (t.vcpus || t.cores) ? `${t.vcpus ?? t.cores} ${t.cpu_type === "dedicated" ? "dedicated vCPU" : "vCPU"}` : "",
      t.memory_gb ? `${t.memory_gb} GB RAM` : "",
      t.disk_gb ? `${t.disk_gb} GB disk` : "",
    ].filter(Boolean).join(", ");
    return `${t.name} · ${formatCatalogMonthlyPrice(t) || "—"}${specs ? ` · ${specs}` : ""}`;
  };

  return (
    <div
      className="fixed inset-0 z-40 flex items-center justify-center bg-black/60"
      style={{ padding: 24 }}
      onClick={() => { if (!busy) onCancel(); }}
      role="presentation"
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="upgrade-instance-title"
        onClick={(e) => e.stopPropagation()}
        className="bg-bg border border-blue/40 rounded shadow-xl overflow-hidden"
        style={{ width: "min(520px, 100%)" }}
      >
        <div
          className="px-5 py-4 space-y-1"
          style={{ borderBottom: `1px solid ${SUBTLE_BORDER}` }}
        >
          <h2 id="upgrade-instance-title" className="text-text font-semibold">
            Upgrade instance
          </h2>
          <p className="text-xs text-text-muted">
            In-place resize through the {inst.provider} adapter. The server is shut down, resized, powered on, then checked over SSH.
          </p>
        </div>

        <div className="p-5 space-y-4">
          <div className="grid grid-cols-2 gap-3 text-xs">
            <div
              className="rounded p-3"
              style={{ backgroundColor: SUB_CARD_BG, border: `1px solid ${SUBTLE_BORDER}` }}
            >
              <div className="text-text-dim uppercase text-[10px] tracking-wider mb-1">Current</div>
              <div className="text-text font-mono">{inst.size || "unknown"}</div>
              <div className="text-text-dim mt-1">{inst.region || "region unknown"}</div>
            </div>
            <div
              className="rounded p-3"
              style={{ backgroundColor: SUB_CARD_BG, border: `1px solid ${SUBTLE_BORDER}` }}
            >
              <div className="text-text-dim uppercase text-[10px] tracking-wider mb-1">Target</div>
              <div className="text-text font-mono">{selected?.name || "—"}</div>
              <div className="text-text-dim mt-1">{selected ? (formatCatalogMonthlyPrice(selected) || "—") : "—"}</div>
            </div>
          </div>

          {error ? (
            <div className="text-xs text-red">{error}</div>
          ) : loading ? (
            <div className="text-xs text-text-muted">Loading server types…</div>
          ) : serverTypes.length === 0 ? (
            <div className="text-xs text-text-muted">No upgrade target is available for this region.</div>
          ) : (
            <div className="space-y-3">
              <div>
                <label className="text-xs text-text-muted block mb-1">Target size</label>
                <select
                  value={size}
                  onChange={(e) => setSize(e.target.value)}
                  disabled={busy}
                  className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm disabled:opacity-50"
                >
                  {serverTypes.map((t) => (
                    <option key={t.name} value={t.name}>{typeLabel(t)}</option>
                  ))}
                </select>
              </div>

              <label className="flex items-start gap-2 text-xs text-text-muted">
                <input
                  type="checkbox"
                  checked={upgradeDisk}
                  onChange={(e) => setUpgradeDisk(e.target.checked)}
                  disabled={busy}
                  className="mt-0.5"
                />
                <span>
                  <span className="text-text">Expand disk</span>
                  <span className="block text-text-dim">Off by default. Disk expansion usually cannot be undone.</span>
                </span>
              </label>
            </div>
          )}

          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={onCancel}
              disabled={busy}
              className="px-3 py-1.5 text-sm rounded border border-border text-text-muted hover:text-text disabled:opacity-50"
            >
              Cancel
            </button>
            <button
              type="button"
              onClick={() => onConfirm(size, upgradeDisk)}
              disabled={busy || loading || !!error || !size}
              className="px-3 py-1.5 text-sm rounded bg-blue text-white hover:bg-blue/90 disabled:opacity-50"
            >
              {busy ? "Upgrading…" : "Upgrade"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}

const STALE_THRESHOLD_MS = 30000; // 30s without a successful poll → "stale"

export function InstanceCard({
  inst, withParams, busy, onUpgrade, onVolumes, onDestroy, onSetup, onPublicSSH, focused = false,
}: {
  inst: Instance;
  // Opened from a Home widget link (?instance_id=): start expanded, in view.
  focused?: boolean;
  withParams: () => string;
  busy: boolean;
  onUpgrade: () => void;
  onVolumes: () => void;
  onDestroy: () => void;
  onSetup?: () => void;
  onPublicSSH?: () => void;
}) {
  const [metrics, setMetrics] = useState<MetricsWire | null>(null);
  const [metricsError, setMetricsError] = useState("");
  const [monitoring, setMonitoring] = useState<MonitoringStatus | null>(null);
  const [lastPollAt, setLastPollAt] = useState(0);
  const [expanded, setExpanded] = useState(focused);
  const cardRef = useRef<HTMLElement | null>(null);
  useEffect(() => {
    if (focused) cardRef.current?.scrollIntoView?.({ block: "start" });
  }, [focused]);
	const [comparison, setComparison] = useState<{ complete?: boolean; warnings?: string[]; differences?: string[]; provider_state?: string; checked_at?: string } | null>(null);
	const [diagnosticBusy, setDiagnosticBusy] = useState(false);
	const [benchmark, setBenchmark] = useState<{ output?: string; elapsed_seconds?: number; measured_at?: string } | null>(null);
	const [benchmarkBusy, setBenchmarkBusy] = useState(false);
  const [, setNowTick] = useState(0);

  useEffect(() => {
    let cancelled = false;
    let inFlight = false;
    const controller = new AbortController();
    const fetchMetrics = async () => {
      if (inst.status !== "ready" || inFlight || document.hidden) return;
      inFlight = true;
      try {
        const response = await fetch(`${API}/instances/${inst.id}/metrics?${withParams()}`, {
          credentials: "same-origin",
          signal: controller.signal,
        });
        if (!response.ok) throw new Error(`${response.status}: ${await response.text().catch(() => "metrics unavailable")}`);
        const payload = await response.json();
        if (cancelled) return;
        if (payload.monitoring) setMonitoring(payload.monitoring);
        if (!payload.metrics) {setMetrics(null);setMetricsError(payload.monitoring?.error || "");return;}
        const next = payload.metrics as MetricsWire;
        setMetrics(next);
        setMetricsError("");
        setLastPollAt(next.timestamp ? Date.parse(next.timestamp) : Date.now());
      } catch (error) {
        if (!cancelled && (error as Error).name !== "AbortError") setMetricsError((error as Error).message);
      } finally {
        inFlight = false;
      }
    };
    fetchMetrics();
    const poll = setInterval(fetchMetrics, 2000);
    const clock = setInterval(() => setNowTick((value) => value + 1), 5000);
    return () => {
      cancelled = true;
      controller.abort();
      clearInterval(poll);
      clearInterval(clock);
    };
  }, [inst.id, inst.status, withParams]);

  const ip = inst.public_ipv4 || inst.public_ipv6 || "—";
  const sshHost = inst.ssh_host || ip;
  const endpoint = inst.connect_mode === "reverse_tunnel" ? (inst.public_ssh?.enabled && inst.public_ssh.host ? `${inst.public_ssh.host}:${inst.public_ssh.port} · ${inst.public_ssh.paused ? "paused" : "via tunnel"}` : `reverse tunnel · port ${inst.ssh_port}`) : inst.ssh_port && inst.ssh_port !== 22 && sshHost !== "—" ? `${sshHost}:${inst.ssh_port}` : sshHost;
  const isLocal = inst.provider === "local";
  const canUpgrade = inst.capabilities?.upgrade ?? inst.provider === "hetzner";
  const canDestroy = inst.capabilities?.destroy ?? ["hetzner", "digitalocean", "clouding", "upcloud", "vultr", "aws-ec2", "scaleway", "huawei-cloud", "linode", "ovhcloud", "runpod"].includes(inst.provider);
  const deleteLocked = deletionLockLabel(inst);
  const resources = resourceSummary(inst);
  const memPct = metrics?.mem?.total_bytes ? (metrics.mem.used_bytes / metrics.mem.total_bytes) * 100 : 0;
  const loadPct = metrics?.cpu?.cores ? (metrics.load.l1 / metrics.cpu.cores) * 100 : 0;
  const rootDisk = metrics?.disk?.find((disk) => disk.mount === "/") || metrics?.disk?.[0];
  const staleAge = lastPollAt ? Math.floor((Date.now() - lastPollAt) / 1000) : 0;
  const stale = staleAge > STALE_THRESHOLD_MS / 1000 || (!!monitoring && monitoring.state !== "running");
  const meta = [inst.provider, inst.size, inst.region, resources].filter(Boolean).join(" · ");
	const compare = async () => {
		setDiagnosticBusy(true);
		try {
			const response = await fetch(`${API}/instances/${inst.id}/compare?${withParams()}`, { method: "POST", credentials: "same-origin" });
			if (!response.ok) throw new Error(`${response.status}: ${await response.text()}`);
			setComparison((await response.json()).comparison);
		} catch (error) { setComparison({ differences: [(error as Error).message] }); }
		finally { setDiagnosticBusy(false); }
	};
	const runBenchmark = async () => {
		setBenchmarkBusy(true);
		try {
			const response = await fetch(`${API}/instances/${inst.id}/storage-benchmark?${withParams()}`, { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ target_path: "/tmp" }) });
			if (!response.ok) throw new Error(`${response.status}: ${await response.text()}`);
			setBenchmark((await response.json()).result);
		} catch (error) { setBenchmark({ output: (error as Error).message }); }
		finally { setBenchmarkBusy(false); }
	};

  return (
    <article
      ref={cardRef}
      className="overflow-hidden rounded"
      style={{ backgroundColor: "var(--bg-card, transparent)", border: `1px solid ${SUBTLE_BORDER}` }}
    >
      <div className="flex flex-wrap items-center gap-2 px-3 py-2 min-w-0" style={{ backgroundColor: HEADER_STRIP_BG }}>
        <span className={statusColor(inst.status) + " text-sm leading-none"}>●</span>
        <div className="min-w-0" style={{ minWidth: 180 }}>
          <div className="flex items-baseline gap-2 min-w-0">
            <span className="text-sm text-text font-semibold truncate">{inst.name}</span>
            <span className="text-[11px] text-text-dim truncate">{meta}</span>
          </div>
          <div className="flex items-center gap-2 text-[10px] text-text-dim min-w-0">
            <span className="font-mono truncate">{endpoint}</span>
            {!isLocal && inst.monthly_cost_cents > 0 && (
              <span className="font-mono">{formatProviderPrice(inst.monthly_cost_cents, inst.provider)}/mo</span>
            )}
            {stale && <span className="text-amber">stale {staleAge}s</span>}
            {!isLocal && <PresenceLabel inst={inst} />}
          </div>
        </div>
        <span className="flex-1" />
        <span className={statusColor(inst.status) + " text-[10px] uppercase tracking-wider font-medium"}>{inst.status}</span>
        {deleteLocked && <span className="text-[10px] text-amber" title={deleteLocked}>24h lock</span>}
        {canUpgrade && (
          <button type="button" onClick={onUpgrade} disabled={busy || inst.status !== "ready"}
            className="px-2 py-0.5 text-[10px] border border-blue/60 text-blue rounded hover:bg-blue hover:text-white disabled:opacity-50">
            Upgrade
          </button>
        )}
        {!isLocal && (
          <button type="button" onClick={onVolumes} disabled={busy}
            className="px-2 py-0.5 text-[10px] border border-border text-text-muted rounded hover:text-text disabled:opacity-50">
            Volumes
          </button>
        )}
		{!isLocal && inst.provider !== "external" && (
			<button type="button" onClick={compare} disabled={diagnosticBusy}
				className="px-2 py-0.5 text-[10px] border border-border text-text-muted rounded hover:text-text disabled:opacity-50">
				{diagnosticBusy ? "Comparing…" : "Compare provider"}
			</button>
		)}
        {!isLocal && onSetup && <button type="button" onClick={onSetup} className="px-2 py-0.5 text-[10px] border border-border rounded">Setup</button>}
        {inst.connect_mode === "reverse_tunnel" && onPublicSSH && <button type="button" onClick={onPublicSSH} disabled={busy} className={"px-2 py-0.5 text-[10px] border rounded disabled:opacity-50 " + (inst.public_ssh?.paused ? "border-amber/40 text-amber" : inst.public_ssh?.enabled ? "border-blue/60 text-blue" : "border-border text-text-muted hover:text-text")}>{inst.public_ssh?.paused ? "Public SSH paused" : inst.public_ssh?.enabled ? "Public SSH on" : "Public SSH"}</button>}
        {canDestroy && (
          <button type="button" onClick={onDestroy} disabled={busy}
            className="px-2 py-0.5 text-[10px] border border-red/60 text-red rounded hover:bg-red hover:text-white disabled:opacity-50">
            {inst.provider === "external" ? "Remove" : "Destroy"}
          </button>
        )}
        <button
          type="button"
          onClick={() => setExpanded((value) => !value)}
          className="w-7 h-7 shrink-0 text-text-muted hover:text-text"
          aria-label={expanded ? `Collapse ${inst.name}` : `Expand ${inst.name}`}
          title={expanded ? "Hide details" : "Show details"}
        >
          {expanded ? "▾" : "›"}
        </button>
      </div>

      {inst.provider === "ovhcloud" && inst.size?.startsWith("ovh/") && <OVHOrderStatus instance={inst} withParams={withParams}/> }
      {inst.setup && <div className="px-3 py-2 text-xs text-text-muted border-t border-border">Setup: {inst.setup.stage} · {inst.setup.status}{inst.setup.facts?.os ? ` · ${inst.setup.facts.os} / ${inst.setup.facts.architecture}` : ""}{inst.setup.verified?.docker ? " · Docker ✓" : ""}{inst.setup.verified?.runtimes ? " · Language tools ✓" : ""}{inst.setup.verified?.apps ? " · Apps ✓" : ""}</div>}
      {inst.error && <div className="px-3 py-1.5 text-[10px] text-red border-t border-red/20">{inst.lifecycle_stage ? `${inst.lifecycle_stage}: ` : ""}{inst.error}{inst.cleanup_error ? ` · cleanup: ${inst.cleanup_error}` : ""}</div>}
	  {comparison && <div className={`px-3 py-1.5 text-[10px] border-t ${(!comparison.complete || comparison.differences?.length) ? "text-amber border-amber/20" : "text-green border-green/20"}`}>Provider {comparison.provider_state || "state"}: {comparison.differences?.length ? comparison.differences.join(" · ") : comparison.complete ? "matches checked state" : "comparison incomplete"}</div>}

      {monitoring && <div className="px-3 py-1 text-[10px] text-text-dim border-t border-border">Monitoring: {monitoring.state}{monitoring.error ? ` · ${monitoring.error}` : ""}{monitoring.last_seen ? ` · last sample ${new Date(monitoring.last_seen).toLocaleTimeString()}` : ""}</div>}
      {metrics ? (
        <div
          className="grid grid-cols-2 md:grid-cols-5 px-3 py-2.5"
          style={{ borderTop: `1px solid ${FAINT_DIVIDER}`, opacity: stale ? 0.6 : 1, columnGap: 24, rowGap: 10 }}
        >
          <CompactMetric label="CPU" value={`${formatCPUDetail(metrics.cpu)}${metrics.cpu.busiest_core_pct !== undefined ? ` · core peak ${metrics.cpu.busiest_core_pct.toFixed(0)}%` : ""}`} pct={metrics.cpu.total_pct} />
          <CompactMetric label="Memory" value={`${formatBytes(metrics.mem.used_bytes)} / ${formatBytes(metrics.mem.total_bytes)} used (${memPct.toFixed(0)}%)`} pct={memPct} />
          <CompactMetric label="Root disk" value={rootDisk ? `${rootDisk.used_pct.toFixed(0)}% · ${formatBytes(rootDisk.used_bytes)}` : "—"} pct={rootDisk?.used_pct} />
          <CompactMetric label="Load" value={metrics.cpu.cores ? `${metrics.load.l1.toFixed(2)} · ${loadPct.toFixed(0)}% cap` : metrics.load.l1.toFixed(2)} pct={loadPct} />
          <CompactMetric label="Uptime" value={`${formatUptime(metrics.uptime_s)} · ${metrics.process_count} proc`} />
        </div>
      ) : inst.status === "ready" ? (
        <div className={`px-3 py-2 text-[10px] border-t ${metricsError ? "text-red border-red/20" : "text-text-dim"}`}>
          {metricsError ? `Monitoring unavailable: ${metricsError}` : monitoring?.enabled === false ? "Monitoring disabled" : "Waiting for collector…"}
        </div>
      ) : null}

      {expanded && (
        <div className="px-3 py-3 space-y-3" style={{ borderTop: `1px solid ${SUBTLE_BORDER}`, backgroundColor: SUB_CARD_BG }}>
          <MonitoringHistory id={inst.id} withParams={withParams} />
          {metrics?.resource_error && <p className="text-[10px] text-red">Resource observations unavailable: {metrics.resource_error}</p>}
          {metrics?.resource_timestamp && Date.now()-Date.parse(metrics.resource_timestamp)>5000 && <p className="text-[10px] text-red">Memory/network/disk observations are stale.</p>}
          {(!!metrics?.net?.length || !!metrics?.io?.length) && <div className="grid grid-cols-1 md:grid-cols-2 gap-2 text-[10px] text-text-dim">
            <div><span className="text-text">Live network RX / TX</span>{metrics?.net?.map(n=><p key={n.iface}>{n.iface} · {formatBytes(n.rx_bps)}/s / {formatBytes(n.tx_bps)}/s</p>)}</div>
            <div><span className="text-text">Live disk read / write</span>{metrics?.io?.map(d=><p key={d.device}>{d.device} · {formatBytes(d.read_bps)}/s / {formatBytes(d.write_bps)}/s</p>)}</div>
          </div>}
          {metricsError && metrics && <div className="text-[10px] text-red">Metrics refresh failed: {metricsError}</div>}
          {metrics?.disk?.length ? (
            <div className="grid grid-cols-1 md:grid-cols-2" style={{ columnGap: 24, rowGap: 10 }}>
              {metrics.disk.map((disk) => (
                <CompactMetric
                  key={disk.mount}
                  label={disk.mount}
                  value={`${formatBytes(disk.used_bytes)} / ${formatBytes(disk.total_bytes)} · ${disk.used_pct.toFixed(0)}%`}
                  pct={disk.used_pct}
                />
              ))}
            </div>
          ) : null}
          <div className="flex flex-wrap text-[10px] text-text-dim" style={{ columnGap: 20, rowGap: 4 }}>
            {inst.image && <span>Image <span className="text-text font-mono">{inst.image}</span></span>}
            {inst.provider_id && <span>Provider ID <span className="text-text font-mono">{inst.provider_id}</span></span>}
            {metrics && <span>Load 1/5/15 <span className="text-text font-mono">{metrics.load.l1.toFixed(2)} / {metrics.load.l5.toFixed(2)} / {metrics.load.l15.toFixed(2)}</span></span>}
          </div>
		  {inst.status === "ready" && (
			<div className="space-y-1">
			  <button type="button" onClick={runBenchmark} disabled={benchmarkBusy} className="px-2 py-0.5 text-[10px] border border-border text-text-muted rounded hover:text-text disabled:opacity-50">
				{benchmarkBusy ? "Benchmarking…" : "Benchmark root disk (256 MiB)"}
			  </button>
			  {benchmark?.output && <pre className="text-[10px] text-text-dim whitespace-pre-wrap break-all">{benchmark.output}</pre>}
			</div>
		  )}
        </div>
      )}
    </article>
  );
}

function CompactMetric({
  label, value, pct, children,
}: {
  label: string;
  value: string;
  pct?: number;
  children?: React.ReactNode;
}) {
  const clamped = pct === undefined ? undefined : Math.max(0, Math.min(100, pct));
  return (
    <div className="min-w-0" style={{ minHeight: 32 }}>
      <div className="flex items-center justify-between gap-2 text-[10px] leading-4">
        <span className="text-text-dim uppercase tracking-wider truncate">{label}</span>
        <span className="text-text font-mono whitespace-nowrap">{value}</span>
        {children}
      </div>
      {clamped !== undefined && (
        <div className="h-1 rounded-full overflow-hidden mt-1" style={{ backgroundColor: "rgba(255,255,255,0.06)" }}>
          <div className="h-full rounded-full transition-all duration-500" style={{ width: `${clamped}%`, backgroundColor: pctColor(clamped) }} />
        </div>
      )}
    </div>
  );
}

function VolumesDialog({ inst, withParams, onClose, setError }: {
  inst: Instance;
  withParams: () => string;
  onClose: () => void;
  setError: (message: string) => void;
}) {
  const [localError, setLocalError] = useState("");
  const [volumes, setVolumes] = useState<InstanceVolumeWire[]>([]);
  const [capabilities, setCapabilities] = useState<StorageCapabilitiesWire | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [name, setName] = useState(`${inst.name}-data`);
  const [sizeGB, setSizeGB] = useState(80);
  const [tier, setTier] = useState("");
  const [deletePolicy, setDeletePolicy] = useState<"retain" | "with_instance">("retain");
  const [prepareGuest, setPrepareGuest] = useState(true);
  const [filesystem, setFilesystem] = useState<"ext4" | "xfs">("ext4");
  const [mountPath, setMountPath] = useState(`/srv/${inst.name.replace(/[^A-Za-z0-9._-]+/g, "-")}-data`);
  const [mountOwner, setMountOwner] = useState("root:root");
  const params = useCallback(() => {
    const value = new URLSearchParams(withParams());
    value.set("instance_id", String(inst.id));
    return value.toString();
  }, [inst.id, withParams]);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const capParams = new URLSearchParams(withParams());
      capParams.set("provider", inst.provider);
      const [volumesResponse, capabilitiesResponse] = await Promise.all([
        fetch(`${API}/instance-volumes?${params()}`, { credentials: "same-origin" }),
        fetch(`${API}/instances-storage-capabilities?${capParams}`, { credentials: "same-origin" }),
      ]);
      if (!volumesResponse.ok) throw new Error(`${volumesResponse.status}: ${await volumesResponse.text()}`);
      if (!capabilitiesResponse.ok) throw new Error(`${capabilitiesResponse.status}: ${await capabilitiesResponse.text()}`);
      const volumeBody = await volumesResponse.json();
      const capabilitiesBody = await capabilitiesResponse.json();
      const nextCapabilities = capabilitiesBody.capabilities as StorageCapabilitiesWire;
      setVolumes(volumeBody.volumes || []);
      setCapabilities(nextCapabilities);
      if (!tier) setTier(nextCapabilities.tiers?.[0]?.name || "provider-default");
    } catch (error) {
      setLocalError("Volumes failed: " + (error as Error).message);
    } finally {
      setLoading(false);
    }
  }, [inst.provider, params, setError, tier, withParams]);

  useEffect(() => { load(); }, [load]);

  const mutate = async (path: string, method: string, body?: Record<string, unknown>) => {
    setBusy(true);
    try {
      const response = await fetch(`${API}${path}${path.includes("?") ? "&" : "?"}${withParams()}`, {
        method,
        credentials: "same-origin",
        headers: body ? { "Content-Type": "application/json" } : undefined,
        body: body ? JSON.stringify(body) : undefined,
      });
      if (!response.ok) throw new Error(`${response.status}: ${await response.text().catch(() => "")}`);
      await load();
    } catch (error) {
      setLocalError("Volume operation failed: " + (error as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const create = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!name.trim() || sizeGB <= 0) return;
    await mutate("/instance-volumes", "POST", {
      instance_id: inst.id,
      name: name.trim(),
      size_gb: sizeGB,
      tier,
      delete_policy: deletePolicy,
      prepare: prepareGuest && (capabilities?.guest_prepare && inst.platform !== "macos" && inst.status === "ready") ? {
        filesystem,
        mount_path: mountPath.trim(),
        owner: mountOwner.trim() || "root:root",
        mode: "0755",
        mount_options: "defaults,nofail",
        format_if_blank: true,
      } : undefined,
    });
  };

  let requestedBoot: { size_gb?: number; storage_class?: string; tier?: string; provider_type?: string } | null = null;
  try { requestedBoot = JSON.parse(inst.storage_json || "{}").boot || null; } catch { requestedBoot = null; }

  return (
    <div className="fixed inset-0 z-40 flex items-center justify-center bg-black/60" style={{ padding: 24 }} onClick={() => { if (!busy) onClose(); }}>
      <div className="bg-bg border border-border rounded shadow-xl overflow-hidden" style={{ width: "min(680px, 100%)" }} onClick={(event) => event.stopPropagation()}>
        <div className="px-5 py-4 flex items-start gap-3" style={{ borderBottom: `1px solid ${SUBTLE_BORDER}` }}>
          <div>
            <h2 className="text-text font-semibold">Volumes · {inst.name}</h2>
            {localError && <p role="alert" className="text-xs text-red">{localError}</p>}
            <p className="text-xs text-text-muted">Boot storage and attached data storage are tracked separately. New data volumes default to retain.</p>
          </div>
          <span className="flex-1" />
          <button type="button" onClick={() => { if (!busy) onClose(); }} className="text-text-muted hover:text-text">×</button>
        </div>
        <div className="p-5 space-y-4 max-h-[70vh] overflow-auto">
          <div className="rounded p-3 flex items-center gap-2" style={{ border: `1px solid ${SUBTLE_BORDER}`, backgroundColor: SUB_CARD_BG }}>
            <div>
              <div className="text-sm text-text font-medium">Boot volume</div>
              <div className="text-[10px] text-text-dim">
                boot · {requestedBoot?.size_gb ? `${requestedBoot.storage_class || "provider-default"} · ${requestedBoot.size_gb} GB · ${requestedBoot.provider_type || requestedBoot.tier || "provider-default"}` : "provider/image default"} · lifecycle tied to instance
              </div>
            </div>
            <span className="flex-1" />
            <span className="text-[10px] uppercase text-text-dim">boot</span>
          </div>
          {loading ? <div className="text-xs text-text-muted">Loading volumes…</div> : volumes.length === 0 ? (
            <div className="text-xs text-text-dim">No managed data volumes are attached.</div>
          ) : (
            <div className="space-y-2">
              {volumes.map((volume) => (
                <div key={volume.id} className="rounded p-3 flex flex-wrap items-center gap-2" style={{ border: `1px solid ${SUBTLE_BORDER}`, backgroundColor: SUB_CARD_BG }}>
                  <div className="min-w-0">
                    <div className="text-sm text-text font-medium">{volume.name}</div>
                    <div className="text-[10px] text-text-dim">{volume.role} · {volume.storage_class} · {volume.size_gb} GB · {volume.tier} · {volume.status} · {volume.delete_policy}</div>
                    {volume.mount_path && <div className="text-[10px] text-green font-mono">mounted {volume.mount_path} · {volume.filesystem} · {volume.device_path}</div>}
                    {!volume.mount_path && volume.role === "data" && <div className="text-[10px] text-amber">Attached block device is not mounted in the guest.</div>}
                  </div>
                  <span className="flex-1" />
                  {capabilities?.resize && <button type="button" disabled={busy} className="px-2 py-1 text-[10px] border border-border rounded" onClick={() => {
                    const value = window.prompt("New size in GB (must be larger)", String(volume.size_gb));
                    if (value) mutate(`/instance-volumes/${volume.id}/resize`, "POST", { size_gb: Number(value) });
                  }}>Resize</button>}
                  {volume.role === "data" && !volume.mount_path && (capabilities?.guest_prepare && inst.platform !== "macos" && inst.status === "ready") && <button type="button" disabled={busy} className="px-2 py-1 text-[10px] border border-blue/60 text-blue rounded" onClick={() => {
                    const value = window.prompt("Mount path. A blank device will be formatted ext4; existing signatures are never overwritten.", `/srv/${volume.name.replace(/[^A-Za-z0-9._-]+/g, "-")}`);
                    if (value) mutate(`/instance-volumes/${volume.id}/prepare`, "POST", { filesystem: "ext4", mount_path: value, owner: "root:root", mode: "0755", mount_options: "defaults,nofail", format_if_blank: true });
                  }}>Prepare & mount</button>}
                  {volume.role === "data" && capabilities?.detach && <button type="button" disabled={busy} className="px-2 py-1 text-[10px] border border-border rounded" onClick={() => mutate(`/instance-volumes/${volume.id}/detach`, "POST")}>Detach</button>}
                </div>
              ))}
            </div>
          )}

          {capabilities?.data_volumes ? (
            <form className="space-y-3 rounded p-3" style={{ border: `1px solid ${SUBTLE_BORDER}` }} onSubmit={create}>
              <div className="text-xs text-text font-medium">Add data volume</div>
              <div className="grid grid-cols-2 gap-2">
                <input value={name} onChange={(event) => setName(event.target.value)} className="bg-bg-input border border-border rounded px-2 py-1 text-sm font-mono" placeholder="volume name" />
                <input type="number" min={1} value={sizeGB} onChange={(event) => setSizeGB(Number(event.target.value))} className="bg-bg-input border border-border rounded px-2 py-1 text-sm" />
                <select value={tier} onChange={(event) => setTier(event.target.value)} className="bg-bg-input border border-border rounded px-2 py-1 text-sm">
                  {(capabilities.tiers || []).map((candidate) => <option key={candidate.name} value={candidate.name}>{candidate.name}{candidate.provider_type ? ` (${candidate.provider_type})` : ""}</option>)}
                </select>
                <select value={deletePolicy} onChange={(event) => setDeletePolicy(event.target.value as "retain" | "with_instance")} className="bg-bg-input border border-border rounded px-2 py-1 text-sm">
                  <option value="retain">Retain when instance is destroyed</option>
                  <option value="with_instance">Delete with instance</option>
                </select>
              </div>
              {capabilities.guest_prepare && <label className="flex items-center gap-2 text-xs text-text">
                <input type="checkbox" checked={prepareGuest} onChange={(event) => setPrepareGuest(event.target.checked)} />
                Format if blank and mount automatically over SSH
              </label>}
              {prepareGuest && capabilities.guest_prepare && <div className="grid grid-cols-2 gap-2">
                <input value={mountPath} onChange={(event) => setMountPath(event.target.value)} className="bg-bg-input border border-border rounded px-2 py-1 text-sm font-mono" placeholder="/srv/media" />
                <select value={filesystem} onChange={(event) => setFilesystem(event.target.value as "ext4" | "xfs")} className="bg-bg-input border border-border rounded px-2 py-1 text-sm">
                  <option value="ext4">ext4</option>
                  <option value="xfs">xfs</option>
                </select>
                <input value={mountOwner} onChange={(event) => setMountOwner(event.target.value)} className="bg-bg-input border border-border rounded px-2 py-1 text-sm font-mono" placeholder="owner, e.g. 1000:1000" />
                <span className="text-[10px] text-text-dim self-center">Persistent UUID mount · defaults,nofail · mode 0755</span>
              </div>}
              <div className="flex items-center gap-2">
                <span className="text-[10px] text-text-dim">Device discovery must be unambiguous. Existing filesystems are preserved; unknown signatures are refused.</span>
                <span className="flex-1" />
                <button type="submit" disabled={busy || !name.trim() || sizeGB <= 0 || (prepareGuest && !!capabilities.guest_prepare && !mountPath.trim())} className="px-3 py-1.5 text-xs rounded bg-blue text-white disabled:opacity-50">{busy ? "Working…" : prepareGuest && capabilities.guest_prepare ? "Create, attach & mount" : "Create & attach"}</button>
              </div>
            </form>
          ) : (
            <div className="text-xs text-amber">{capabilities?.notes || `${inst.provider} does not expose attachable data volumes.`}</div>
          )}
        </div>
      </div>
    </div>
  );
}

interface OVHOfferWire {
 product: string; plan_code: string;
 configurations: Array<{name:string;required:boolean;custom?:boolean;values?:string[]}>;
 addon_families: Array<{name:string;required:boolean;exclusive:boolean;default?:string;options:string[]}>;
 prices: Array<{mode:string;duration:string;amount:number;currency:string;commitment_months?:number}>;
 options?: Record<string,{code:string;description:string;configurations?:Array<{name:string;required:boolean;custom?:boolean;values?:string[]}>}>;
 images?: string[];
}
interface OVHMoney { value:number;currencyCode:string;text?:string }
interface OVHQuoteWire { quote_id:string; status:string; expires_at:string; error?:string; quote?: { prices?:{withTax?:OVHMoney;withoutTax?:OVHMoney;tax?:OVHMoney};details?:Array<{description:string;quantity?:number;totalPrice?:OVHMoney}>;contracts?:Array<{name:string;content?:string;url?:string}> } }
interface ServerTypeWire {
 ovh_offer?: OVHOfferWire;
 available?: boolean; unavailable_reason?: string; provider_family?: string; configurable_boot?: boolean; requires_boot_storage?: boolean; price_known?: boolean;
  name: string;
  description?: string;
  cores: number;
  vcpus?: number;
  memory_gb: number;
  disk_gb: number;
  cpu_type?: string;
  architecture?: string;
  platform?: string;
  resource_class?: string;
  accelerators?: Array<{ kind: string; vendor?: string; model?: string; count?: number; memory_gb?: number }>;
  deprecated?: boolean;
  monthly_price_eur?: number;
  hourly_price_eur?: number;
  monthly_price_usd?: number;
  hourly_price_usd?: number;
  available_in?: string[];
  boot_storage?: Array<{ allowed_tiers?: string[]; billing?: string; storage_class: "local" | "block" | "network" | "ephemeral"; provider_type?: string; min_size_gb?: number; max_size_gb?: number }>;
	incompatible_images?: string[];
}

interface LocationWire {
  name: string;
  city?: string;
  country?: string;
  description?: string;
  network_zone?: string;
}

interface ImageWire {
  name: string;
  description?: string;
  os_flavor?: string;
  os_version?: string;
  architecture?: string;
  platform?: string;
  resource_class?: string;
  available_in?: string[];
  compatible_types?: string[];
  provider_type?: string;
}

interface ProviderBindingWire {
  provider: string;
  connection_id: number;
  default: boolean;
}

function catalogMonthlyPrice(t?: ServerTypeWire): number {
  return t?.monthly_price_eur ?? t?.monthly_price_usd ?? 0;
}

function formatCatalogMonthlyPrice(t?: ServerTypeWire): string {
  if (!t) return "";
  if (t.monthly_price_eur) return `€${t.monthly_price_eur.toFixed(2)}/mo`;
  if (t.monthly_price_usd) return `$${t.monthly_price_usd.toFixed(2)}/mo`;
  if (t.price_known === true) return "$0.00/mo";
  return "";
}

export function CreateDialog({
  onClose, onCreated, withParams, setError,
}: {
  onClose: () => void;
  onCreated: () => void;
  withParams: () => string;
  setError: (s: string) => void;
}) {
  const [localError, setLocalError] = useState("");
  const [loadedCatalog, setLoadedCatalog] = useState("");
  const [name, setName] = useState("");
  const [size, setSize] = useState("");
  const [region, setRegion] = useState("");
  const [image, setImage] = useState("");
  const [busy, setBusy] = useState(false);
  const [providers, setProviders] = useState<ProviderBindingWire[]>([]);
  const [provider, setProvider] = useState("");
  const [providerConnectionID, setProviderConnectionID] = useState(0);
  const [providersLoading, setProvidersLoading] = useState(true);
  // Live catalog from the selected bound provider.
  // Empty arrays mean either still-loading or the provider isn't
  // bound; catalogError carries the failure message in the latter
  // case so the operator sees what to fix instead of an empty form.
  const [serverTypes, setServerTypes] = useState<ServerTypeWire[]>([]);
  const [locations, setLocations] = useState<LocationWire[]>([]);
  const [images, setImages] = useState<ImageWire[]>([]);
  const [catalogProvider, setCatalogProvider] = useState("");
  const [catalogLoading, setCatalogLoading] = useState(true);
  const [catalogError, setCatalogError] = useState<string | null>(null);
  const [storageCapabilities, setStorageCapabilities] = useState<StorageCapabilitiesWire | null>(null);
  const [hostSetup, setHostSetup] = useState<SetupOptions>({ baseline: false, docker: false, runtimes: false });
  const [customBootStorage, setCustomBootStorage] = useState(false);
  const [bootSizeGB, setBootSizeGB] = useState(80);
  const [bootStorageClass, setBootStorageClass] = useState("block");
  const [bootTier, setBootTier] = useState("balanced");
	const [elasticRAID, setElasticRAID] = useState("");

  const selectedType = serverTypes.find((candidate) => candidate.name === size);
  const ovhOffer = selectedType?.ovh_offer;
  const ovhContract = provider === "ovhcloud" && size.startsWith("ovh/");
  const [ovhConfigs, setOVHConfigs] = useState<Record<string,string>>({});
  const [ovhAddons, setOVHAddons] = useState<Record<string,string[]>>({});
  const [ovhAddonConfigs,setOVHAddonConfigs]=useState<Record<string,Record<string,string>>>({});
  const [ovhPrice, setOVHPrice] = useState("");
  const [ovhQuote, setOVHQuote] = useState<OVHQuoteWire | null>(null);
  const [ovhRequestKey, setOVHRequestKey] = useState(() => crypto.randomUUID());
  const [ovhSubmittedPayload, setOVHSubmittedPayload] = useState<any>(null);
  useEffect(() => {
    setOVHConfigs({}); setOVHAddons({}); setOVHAddonConfigs({}); setOVHPrice("");
  }, [size, providerConnectionID]);
  useEffect(() => {
    setOVHQuote(null); setOVHRequestKey(crypto.randomUUID()); setOVHSubmittedPayload(null);
  }, [providerConnectionID, name, size, region, image, ovhConfigs, ovhAddons, ovhAddonConfigs, ovhPrice, hostSetup]);

  const bootStorageOptions: Array<{storage_class: string; min_size_gb?: number; max_size_gb?: number; allowed_tiers?: string[]; billing?: string}> = selectedType?.boot_storage?.length
    ? selectedType.boot_storage
    : (storageCapabilities?.storage_classes || []).map((storageClass) => ({ storage_class: storageClass }));
  const selectedBootConstraint = bootStorageOptions.find((candidate) => candidate.storage_class === bootStorageClass);
  const compatibleBootTiers = (storageCapabilities?.tiers || []).filter((candidate) =>
    (!candidate.storage_class || candidate.storage_class === bootStorageClass) && (!selectedBootConstraint?.allowed_tiers?.length || selectedBootConstraint.allowed_tiers.includes(candidate.name))
  );
  const compatibleLocations = locations.filter((candidate) =>
    !selectedType?.available_in?.length || selectedType.available_in.includes(candidate.name)
  );
  const compatibleImages = images.filter((candidate) => {
    if (provider === "ovhcloud") {
      if (size.startsWith("ovh/vps/") && !candidate.name.startsWith("ovh-vps/")) return false;
      if (size.startsWith("ovh/") && !size.startsWith("ovh/vps/")) {
        if (!candidate.name.startsWith("ovh-dedicated/")) return false;
        if (ovhOffer?.images?.length && !ovhOffer.images.includes(candidate.name)) return false;
      }
      if (!size.startsWith("ovh/") && candidate.name.startsWith("ovh-")) return false;
    }
    if (selectedType?.architecture && candidate.architecture && normalizeArchitecture(selectedType.architecture) !== normalizeArchitecture(candidate.architecture)) return false;
    if (selectedType?.resource_class && candidate.resource_class && candidate.resource_class !== selectedType.resource_class) return false;
    if (selectedType?.platform && candidate.platform && candidate.platform !== selectedType.platform) return false;
    if (candidate.available_in?.length && region && !candidate.available_in.includes(region)) return false;
    if (candidate.compatible_types?.length && size && !candidate.compatible_types.includes(size)) return false;
	if (selectedType?.incompatible_images?.includes(candidate.name)) return false;
    if (provider === "scaleway" && customBootStorage && candidate.provider_type) {
      const expectedType = bootStorageClass === "local" ? "l_ssd" : "sbs_volume";
      if (candidate.provider_type !== expectedType) return false;
    }
    return true;
  });

  useEffect(() => {
    if (!customBootStorage || bootStorageOptions.length === 0) return;
    const nextClass = bootStorageOptions.some((candidate) => candidate.storage_class === bootStorageClass)
      ? bootStorageClass
      : bootStorageOptions[0].storage_class;
    if (nextClass !== bootStorageClass) {
      setBootStorageClass(nextClass);
      return;
    }
    const constraint = bootStorageOptions.find((candidate) => candidate.storage_class === nextClass);
    if (constraint?.max_size_gb && bootSizeGB > constraint.max_size_gb) setBootSizeGB(constraint.max_size_gb);
    if (constraint?.min_size_gb && bootSizeGB < constraint.min_size_gb) setBootSizeGB(constraint.min_size_gb);
    const tiers = (storageCapabilities?.tiers || []).filter((candidate) => (!candidate.storage_class || candidate.storage_class === nextClass) && (!constraint?.allowed_tiers?.length || constraint.allowed_tiers.includes(candidate.name)));
    if (tiers.length && !tiers.some((candidate) => candidate.name === bootTier)) setBootTier(tiers[0].name);
  }, [customBootStorage, size, bootStorageClass, bootSizeGB, bootTier, storageCapabilities]);

  useEffect(() => {
    if (selectedType?.configurable_boot === false) setCustomBootStorage(false);
    else if (selectedType?.requires_boot_storage) { setCustomBootStorage(true); setBootStorageClass("block"); }
  }, [size, selectedType?.configurable_boot, selectedType?.requires_boot_storage, customBootStorage]);

  useEffect(() => {
    if (!selectedType) return;
    const nextRegion = compatibleLocations.some((candidate) => candidate.name === region)
      ? region
      : compatibleLocations[0]?.name || "";
    if (nextRegion !== region) setRegion(nextRegion);
  }, [size, selectedType, compatibleLocations, region]);

  useEffect(() => {
    const preferred = compatibleImages.find((candidate) =>
      candidate.os_flavor === "ubuntu" && candidate.os_version?.endsWith(".04")
    );
    const nextImage = compatibleImages.some((candidate) => candidate.name === image)
      ? image
      : preferred?.name || compatibleImages[0]?.name || "";
    if (nextImage !== image) setImage(nextImage);
  }, [size, region, compatibleImages, image]);

  useEffect(() => {
    (async () => {
      try {
        const r = await fetch(`${API}/instances-providers?${withParams()}`, { credentials: "same-origin" });
        if (!r.ok) throw new Error(`${r.status}: ${await r.text().catch(() => "")}`);
        const body = await r.json();
        const available = ((body.providers || []) as ProviderBindingWire[]).sort((a, b) => a.provider.localeCompare(b.provider) || a.connection_id - b.connection_id);
        const selected = available.find((binding) => binding.default) || available[0];
        setProviders(available);
        setProvider(selected?.provider || body.default || "");
        setProviderConnectionID(selected?.connection_id || 0);
      } catch (e) {
        setCatalogError((e as Error).message);
        setCatalogLoading(false);
      } finally {
        setProvidersLoading(false);
      }
    })();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    if (!provider) {
      if (!providersLoading) {
        setCatalogError("No VPS provider is bound to this Instances install.");
        setCatalogLoading(false);
      }
      return;
    }
    const controller = new AbortController();
    (async () => {
      setCatalogLoading(true);
      setCatalogError(null);
      setServerTypes([]);
      setLocations([]);
      setImages([]);
      setStorageCapabilities(null);
      setCustomBootStorage(false);
      setLoadedCatalog("");
      const params = new URLSearchParams(withParams());
      params.set("provider", provider);
      if (providerConnectionID) params.set("provider_connection_id", String(providerConnectionID));
      if (region) params.set("region", region);
      const qs = params.toString();
      try {
        const [stRes, locRes, imgRes, storageRes] = await Promise.all([
          fetch(`${API}/instances-server-types?${qs}`, { credentials: "same-origin", signal: controller.signal }),
          fetch(`${API}/instances-locations?${qs}`, { credentials: "same-origin", signal: controller.signal }),
          fetch(`${API}/instances-images?${qs}`, { credentials: "same-origin", signal: controller.signal }),
          fetch(`${API}/instances-storage-capabilities?${qs}`, { credentials: "same-origin", signal: controller.signal }),
        ]);
        if (!stRes.ok) throw new Error(`server_types: ${stRes.status} ${await stRes.text().catch(() => "")}`);
        if (!locRes.ok) throw new Error(`locations: ${locRes.status} ${await locRes.text().catch(() => "")}`);
        if (!imgRes.ok) throw new Error(`images: ${imgRes.status} ${await imgRes.text().catch(() => "")}`);
        if (!storageRes.ok) throw new Error(`storage: ${storageRes.status} ${await storageRes.text().catch(() => "")}`);
        const stJson = await stRes.json();
        const locJson = await locRes.json();
        const imgJson = await imgRes.json();
        const storageJson = await storageRes.json();
        if (controller.signal.aborted) return;
        setLoadedCatalog(`${provider}:${providerConnectionID}:${region}`);
        const nextStorageCapabilities = storageJson.capabilities as StorageCapabilitiesWire;
        setStorageCapabilities(nextStorageCapabilities);
        const firstClass = nextStorageCapabilities.storage_classes?.[0] || "block";
        setBootStorageClass(firstClass);
        setBootTier(nextStorageCapabilities.tiers?.find((candidate) => !candidate.storage_class || candidate.storage_class === firstClass)?.name || "balanced");
        setCatalogProvider(stJson.provider || locJson.provider || imgJson.provider || "");
        // Hide deprecated server types from the default view —
        // they still come back in the API for completeness but
        // operators shouldn't pick them for a new server.
        const types: ServerTypeWire[] = (stJson.server_types || []).filter((t: ServerTypeWire) => !t.deprecated);
        const locs: LocationWire[] = locJson.locations || [];
        const imgs: ImageWire[] = [];
        const seenImages = new Set<string>();
        for (const img of (imgJson.images || []) as ImageWire[]) {
          if (!img.name || seenImages.has(img.name)) continue;
          seenImages.add(img.name);
          imgs.push(img);
        }
        // Stable, predictable orderings. Price for sizes (cheapest
        // first), alphabetical for locations + images.
        types.sort((a, b) => catalogMonthlyPrice(a) - catalogMonthlyPrice(b));
        locs.sort((a, b) => a.name.localeCompare(b.name));
        imgs.sort((a, b) => a.name.localeCompare(b.name));
        setServerTypes(types);
        setLocations(locs);
        setImages(imgs);
        // Sensible defaults: cheapest size, first location
        // alphabetically, ubuntu LTS if present otherwise first image.
        if (types.length) setSize((current) => types.some((t) => t.name === current && t.available !== false) ? current : types.find(t => t.available !== false)?.name || "");
        if (locs.length) setRegion((current) => locs.some((l) => l.name === current) ? current : locs[0].name);
      } catch (e) {
        if (!controller.signal.aborted) setCatalogError((e as Error).message);
      } finally {
        if (!controller.signal.aborted) setCatalogLoading(false);
      }
    })();
    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [provider, providerConnectionID, providersLoading, region]);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim() || busy || selectedType?.available === false) return;
    if (!catalogError && (catalogLoading || loadedCatalog !== `${provider}:${providerConnectionID}:${region}`)) return;
    setLocalError("");
    setBusy(true);
    try {
      const [pricingMode, duration] = (ovhPrice || (ovhOffer?.prices[0] ? `${ovhOffer.prices[0].mode}|${ovhOffer.prices[0].duration}` : "default|P1M")).split("|");
      const payload = {
        setup: hostSetup.baseline || hostSetup.docker || hostSetup.runtimes || hostSetup.apps ? hostSetup : undefined,
        name: name.trim(), provider, provider_connection_id: providerConnectionID, size, region, image,
        storage: customBootStorage ? {boot:{size_gb:bootSizeGB,storage_class:bootStorageClass,tier:bootTier,delete_policy:"with_instance"}} : undefined,
        elastic_metal: size.startsWith("elastic-metal/") && elasticRAID ? {raid_level:elasticRAID} : undefined,
        ovh: ovhContract ? {request_key:ovhRequestKey,pricing_mode:pricingMode,duration,configurations:ovhConfigs,addons:ovhAddons,addon_configurations:ovhAddonConfigs} : undefined,
      };
      if (ovhContract && (!ovhQuote || JSON.stringify(payload)!==JSON.stringify(ovhSubmittedPayload))) {
        const review = await fetch(`${API}/instances-quote?${withParams()}`, {method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify(payload)});
        if (!review.ok) throw new Error(`${review.status}: ${await review.text()}`);
        const quote = await review.json() as OVHQuoteWire;
        if (quote.status !== "quoted") throw new Error(quote.error || `Quote is ${quote.status}; no purchase was made. Change configuration to request another quote.`);
        setOVHQuote(quote); setOVHSubmittedPayload(payload); return;
      }
      const r = await fetch(`${API}/instances?${withParams()}`, {
        method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},
        body:JSON.stringify(ovhContract ? {...ovhSubmittedPayload,ovh:{...ovhSubmittedPayload.ovh,quote_id:ovhQuote!.quote_id}} : payload),
      });
      if (!r.ok) throw new Error(`${r.status}: ${await r.text().catch(() => "")}`);
      onCreated();
    } catch (e) {
      setLocalError("Provision failed: " + (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  // Compact spec/price suffix shown next to a server-type's name in
  // the dropdown. Falls through to whatever fields are present.
  const sizeLabel = (t: ServerTypeWire): string => {
    const parts: string[] = [];
    if (t.vcpus || t.cores) parts.push(`${t.vcpus ?? t.cores} ${t.resource_class === "bare_metal" ? "physical cores" : t.cpu_type === "dedicated" ? "vCPU dedicated" : "vCPU"}`);
    for (const accelerator of t.accelerators || []) parts.push(`${accelerator.count ? `${accelerator.count}× ` : ""}${accelerator.model || accelerator.kind}${accelerator.memory_gb ? ` ${accelerator.memory_gb} GB each` : ""}`);
    if (t.memory_gb) parts.push(`${t.memory_gb} GB`);
    if (t.disk_gb) parts.push(`${t.disk_gb} GB disk`);
    if (t.architecture && t.architecture !== "x86") parts.push(t.architecture.toUpperCase());
    const specs = parts.join(", ");
    const price = formatCatalogMonthlyPrice(t);
    const displayName = t.ovh_offer ? (t.description || t.ovh_offer.plan_code) : t.name.startsWith("dedibox/")
      ? (t.description?.split(" — ")[0] || t.name.replace(/^dedibox\//, "Dedibox "))
	  : t.name.startsWith("elastic-metal/")
		? (t.description?.split(" — ")[0] || t.name.replace(/^elastic-metal\//, "Elastic Metal "))
      : t.name.replace(/^apple-silicon\//, "");
    const hostKind = t.name.startsWith("elastic-metal/")
	  ? "on-demand dedicated server"
	  : t.name.startsWith("dedibox/")
      ? "dedicated physical server"
      : t.resource_class === "bare_metal" ? t.platform === "macos" ? "Mac mini bare metal" : "bare metal" : t.provider_family || "";
    return [displayName, hostKind && `· ${hostKind}`, price && `(${price}`, specs && (price ? `, ${specs})` : `(${specs})`)]
      .filter(Boolean)
      .join(" ");
  };

  const locLabel = (l: LocationWire): string => {
    const place = [l.city, l.country].filter(Boolean).join(", ");
    return place ? `${place} (${l.name})` : l.name;
  };

  const imageLabel = (i: ImageWire): string => {
    const label = i.description && i.description !== i.name
      ? `${i.description} (${i.name})`
      : i.name;
    const details = [i.architecture, i.os_flavor && i.os_version ? `${i.os_flavor} ${i.os_version}` : "", i.provider_type]
      .filter(Boolean)
      .join(", ");
    return details ? `${label} — ${details}` : label;
  };

  return (
    <div
      className="fixed inset-0 z-30 flex items-center justify-center bg-black/50"
      style={{ padding: 24 }}
      onClick={() => { if (!busy) onClose(); }}
    >
      <form
        onClick={(e) => e.stopPropagation()}
        onSubmit={submit}
        className="bg-bg border border-border rounded p-5 space-y-4"
        style={{ width: "min(640px, 100%)", maxHeight:"90vh", overflowY:"auto" }}
      >
        <fieldset disabled={busy} className="space-y-4">
        <h2 className="text-text font-semibold">Provision a new instance</h2>
        {localError && <p role="alert" className="text-xs text-red">{localError}</p>}
        {catalogError ? (
          <p className="text-xs text-amber">
            Couldn't load the selected provider catalog: {catalogError}. Enter provider-specific
            size, region, and image values manually.
          </p>
        ) : catalogLoading ? (
          <p className="text-xs text-text-muted">Loading server types, regions, and images from the selected provider…</p>
        ) : (
          <p className="text-xs text-text-muted">
            Live from {catalogProvider || provider}: {serverTypes.length} types · {locations.length} regions · {images.length} images.
          </p>
        )}
        <div>
          <label className="text-xs text-text-muted block mb-1">Provider</label>
          <select
            value={providerConnectionID || ""}
            onChange={(e) => {
              const connectionID = Number(e.target.value);
              const binding = providers.find((candidate) => candidate.connection_id === connectionID);
              setSize(""); setRegion(""); setImage(""); setLoadedCatalog("");
              setProviderConnectionID(connectionID);
              setProvider(binding?.provider || "");
            }}
            disabled={busy || providersLoading || providers.length === 0}
            className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm disabled:opacity-50"
          >
            {providers.length === 0 && <option value="">No provider bound</option>}
            {providers.map((binding) => (
              <option key={binding.connection_id} value={binding.connection_id}>
                {binding.provider} · connection {binding.connection_id}{binding.default ? " (default)" : ""}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label className="text-xs text-text-muted block mb-1">Name</label>
          <input
            autoFocus
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="tunnel-1"
            className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm font-mono"
          />
        </div>
        <div className="space-y-2">
          <div>
            <label className="text-xs text-text-muted block mb-1">Size</label>
            {catalogError ? (
              <input
                type="text"
                value={size}
                onChange={(e) => setSize(e.target.value)}
                placeholder="provider size"
                className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm font-mono"
              />
            ) : (
              <select
                value={size}
                onChange={(e) => setSize(e.target.value)}
                disabled={catalogLoading}
                className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm disabled:opacity-50"
              >
                {serverTypes.length === 0 && <option value="">—</option>}
                {serverTypes.map((t) => (
                  <option key={t.name} value={t.name} disabled={t.available === false}>{sizeLabel(t)}{t.available === false ? ` — ${t.unavailable_reason || "Unavailable"}` : ""}</option>
                ))}
              </select>
            )}
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="text-xs text-text-muted block mb-1">Region</label>
              {catalogError ? (
                <input
                  type="text"
                  value={region}
                  onChange={(e) => setRegion(e.target.value)}
                  placeholder="provider region"
                  className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm font-mono"
                />
              ) : (
                <select
                  value={region}
                  onChange={(e) => setRegion(e.target.value)}
                  disabled={catalogLoading}
                  className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm disabled:opacity-50"
                >
                  {locations.length === 0 && <option value="">—</option>}
                  {compatibleLocations.map((l) => (
                    <option key={l.name} value={l.name}>{locLabel(l)}</option>
                  ))}
                </select>
              )}
            </div>
            <div>
              <label className="text-xs text-text-muted block mb-1">Image</label>
              {catalogError ? (
                <input
                  type="text"
                  value={image}
                  onChange={(e) => setImage(e.target.value)}
                  placeholder="provider image"
                  className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm font-mono"
                />
              ) : (
                <select
                  value={image}
                  onChange={(e) => setImage(e.target.value)}
                  disabled={catalogLoading}
                  className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm disabled:opacity-50"
                >
                  {compatibleImages.length === 0 && <option value="">—</option>}
                  {compatibleImages.map((i) => (
                    <option key={i.name} value={i.name}>{imageLabel(i)}</option>
                  ))}
                </select>
              )}
            </div>
          </div>
        </div>
        {storageCapabilities?.boot_size_configurable && selectedType?.configurable_boot !== false && !size.startsWith("elastic-metal/") && (
          <div className="rounded p-3 space-y-2" style={{ border: `1px solid ${SUBTLE_BORDER}` }}>
            <label className="flex items-center gap-2 text-xs text-text-muted">
              <input type="checkbox" checked={customBootStorage} disabled={!!selectedType?.requires_boot_storage} onChange={(event) => setCustomBootStorage(event.target.checked)} />
              <span className="text-text">Custom boot volume</span>
              <span>{selectedType?.requires_boot_storage ? "— required for this diskless plan; billed separately" : "— otherwise the provider/image default is used"}</span>
            </label>
            {customBootStorage && (
              <div className="grid grid-cols-2 gap-2">
                <select value={bootStorageClass} onChange={(event) => setBootStorageClass(event.target.value)} className="bg-bg-input border border-border rounded px-2 py-1 text-sm" aria-label="Boot storage class">
                  {bootStorageOptions.map((candidate) => <option key={candidate.storage_class} value={candidate.storage_class}>{candidate.storage_class}{candidate.max_size_gb ? ` (up to ${candidate.max_size_gb} GB)` : ""}</option>)}
                </select>
                <input type="number" min={selectedBootConstraint?.min_size_gb || 1} max={selectedBootConstraint?.max_size_gb || undefined} value={bootSizeGB} onChange={(event) => setBootSizeGB(Number(event.target.value))} className="bg-bg-input border border-border rounded px-2 py-1 text-sm" aria-label="Boot volume size in GB" />
                <select value={bootTier} onChange={(event) => setBootTier(event.target.value)} className="bg-bg-input border border-border rounded px-2 py-1 text-sm">
                  {compatibleBootTiers.map((candidate) => <option key={candidate.name} value={candidate.name}>{candidate.name}{candidate.provider_type ? ` (${candidate.provider_type})` : ""}</option>)}
                </select>
                <span className="text-[10px] text-text-dim self-center">Boot · {bootStorageClass} · {bootSizeGB} GB · deleted with the instance</span>
              </div>
            )}
          </div>
        )}
		{size.startsWith("elastic-metal/") && (
		  <div className="rounded p-3 space-y-2" style={{ border: `1px solid ${SUBTLE_BORDER}` }}>
			<div className="text-xs text-text">Elastic Metal local disks</div>
			<p className="text-[10px] text-text-dim">The selected offer's disks are included. Optionally apply RAID to Scaleway's default partitioning schema; the provider validates it before creation.</p>
			<select value={elasticRAID} onChange={(event) => setElasticRAID(event.target.value)} className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm">
			  <option value="">Provider default partitioning</option>
			  <option value="raid_level_0">RAID 0</option><option value="raid_level_1">RAID 1</option><option value="raid_level_5">RAID 5</option><option value="raid_level_6">RAID 6</option><option value="raid_level_10">RAID 10</option>
			</select>
		  </div>
		)}
        {ovhContract && <fieldset disabled={busy} className="rounded border border-border p-3 space-y-3 text-xs">
          <legend>OVH contract order</legend>
          <p className="text-text-muted">OVH validates stock and compatibility at order time. Delivery can take hours. Cancellation may require the token emailed by OVH. Review the complete price and contract terms before purchase.</p>
          {ovhOffer && <>
            <label className="block">Billing period and commitment
              <select aria-label="OVH billing period" className="w-full bg-bg-input border border-border rounded p-1" value={ovhPrice || (ovhOffer.prices[0] ? `${ovhOffer.prices[0].mode}|${ovhOffer.prices[0].duration}` : "")} onChange={event=>setOVHPrice(event.target.value)}>
                {ovhOffer.prices.map((price,index)=><option key={index} value={`${price.mode}|${price.duration}`}>{price.mode} · {price.duration} · {price.amount.toFixed(2)} {price.currency}{price.commitment_months ? ` · ${price.commitment_months} month commitment` : ""} (base price)</option>)}
              </select>
            </label>
            {ovhOffer.configurations.filter(config=>!["vps_datacenter","vps_os","dedicated_datacenter","dedicated_os"].includes(config.name)).map(config=><label key={config.name} className="block">{config.name.replaceAll("_"," ")}{config.required ? " *" : ""}
              {config.custom ? <input aria-label={`OVH ${config.name}`} className="w-full bg-bg-input border border-border rounded p-1" value={ovhConfigs[config.name] || ""} onChange={event=>setOVHConfigs({...ovhConfigs,[config.name]:event.target.value})}/> : <select aria-label={`OVH ${config.name}`} className="w-full bg-bg-input border border-border rounded p-1" value={ovhConfigs[config.name] || (config.required && config.values?.length===1 ? config.values[0] : "")} onChange={event=>setOVHConfigs({...ovhConfigs,[config.name]:event.target.value})}>
                <option value="">{config.required ? "Select value" : "Provider default"}</option>{config.values?.map(value=><option key={value} value={value}>{value}</option>)}
              </select>}
            </label>)}
            {ovhOffer.addon_families.map(family=><label key={family.name} className="block">{family.name.replaceAll("_"," ")}{family.required ? " *" : ""}
              <select aria-label={`OVH option ${family.name}`} className="w-full bg-bg-input border border-border rounded p-1" multiple={!family.exclusive} value={family.exclusive ? ovhAddons[family.name]?.[0] ?? (family.required ? family.default || (family.options.length===1 ? family.options[0] : "") : "") : ovhAddons[family.name] || []} onChange={event=>setOVHAddons({...ovhAddons,[family.name]:family.exclusive ? event.target.value ? [event.target.value] : [] : Array.from(event.target.selectedOptions,option=>option.value)})}>
                {family.exclusive && <option value="">{family.required ? "Select option" : "No additional option"}</option>}{family.options.map(option=><option key={option} value={option}>{ovhOffer.options?.[option]?.description || option}</option>)}
              </select>
            </label>)}
          </>}
          {ovhOffer?.addon_families.flatMap(family => ovhAddons[family.name] || (family.required && family.default ? [family.default] : [])).flatMap(code => (ovhOffer.options?.[code]?.configurations || []).map(config => <label key={`${code}:${config.name}`} className="block">{ovhOffer.options?.[code]?.description || code}: {config.name.replaceAll("_"," ")}{config.required ? " *" : ""}
            {config.custom ? <input aria-label={`OVH addon ${code} ${config.name}`} className="w-full bg-bg-input border border-border rounded p-1" value={ovhAddonConfigs[code]?.[config.name] || ""} onChange={event=>setOVHAddonConfigs({...ovhAddonConfigs,[code]:{...ovhAddonConfigs[code],[config.name]:event.target.value}})}/> : <select aria-label={`OVH addon ${code} ${config.name}`} className="w-full bg-bg-input border border-border rounded p-1" value={ovhAddonConfigs[code]?.[config.name] || ""} onChange={event=>setOVHAddonConfigs({...ovhAddonConfigs,[code]:{...ovhAddonConfigs[code],[config.name]:event.target.value}})}><option value="">Inherit from main offer</option>{config.values?.map(value=><option key={value} value={value}>{value}</option>)}</select>}
          </label>))}
          {ovhQuote && <div role="status" className="space-y-2">
            <strong>OVH final order quote</strong>
            <p>Includes the selected options, setup fees and contract terms. Expires {new Date(ovhQuote.expires_at).toLocaleTimeString()}.</p>
            <OVHQuoteDetails quote={ovhQuote}/>

            <p>Place order charges the configured OVH payment method. The cooling-off period is not waived.</p>
            <button type="button" className="underline" onClick={()=>{setOVHQuote(null);setOVHRequestKey(crypto.randomUUID());}}>Request a fresh quote</button>
          </div>}
        </fieldset>}
        <HostSetupOptions value={hostSetup} onChange={setHostSetup} disabled={busy} />
        <div className="flex justify-end gap-2 pt-1">
          {selectedType?.resource_class === "bare_metal" && selectedType.platform === "macos" && (
            <span className="mr-auto text-[11px] text-amber">24-hour minimum allocation</span>
          )}
          <button
            type="button"
            onClick={() => { if (!busy) onClose(); }}
            disabled={busy}
            className="px-3 py-1.5 text-sm rounded border border-border text-text-muted hover:text-text disabled:opacity-50"
          >Cancel</button>
          <button
            type="submit"
            disabled={busy || !name.trim() || !provider || catalogLoading || !size || !region || !image || selectedType?.available === false}
            className="px-3 py-1.5 text-sm rounded bg-blue text-white hover:bg-blue/90 disabled:opacity-50"
          >{busy ? ovhContract && !ovhQuote ? "Fetching quote…" : "Provisioning…" : ovhContract ? ovhQuote ? "Place order" : "Review order" : "Provision"}</button>
        </div>
        </fieldset>
      </form>
    </div>
  );
}

function GlobalVolumes({withParams, instances, refresh}: {withParams: () => string; instances: Instance[]; refresh: number}) {
  const [volumes, setVolumes] = useState<InstanceVolumeWire[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [targets, setTargets] = useState<Record<number, string>>({});
  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      const response = await fetch(`${API}/instance-volumes?${withParams()}`, {credentials:"same-origin", signal});
      if (!response.ok) throw new Error(await response.text());
      const body = await response.json(); if (!signal?.aborted) setVolumes(body.volumes || []);
    } catch (e) { if (!signal?.aborted) setError((e as Error).message); }
  }, [withParams]);
  useEffect(() => { const controller = new AbortController(); load(controller.signal); return () => controller.abort(); }, [load, refresh]);
  const mutate = async (volume: InstanceVolumeWire, action: "attach" | "delete") => {
    if (action === "delete" && !window.confirm(`Permanently delete volume ${volume.name} and its contents?`)) return;
    setBusy(true); setError("");
    try {
      const response = await fetch(`${API}/instance-volumes/${volume.id}${action === "attach" ? "/attach?" : "?confirm=true&"}${withParams()}`, {
        method: action === "attach" ? "POST" : "DELETE", credentials:"same-origin", headers:{"Content-Type":"application/json"},
        body: action === "attach" ? JSON.stringify({instance_id:Number(targets[volume.id])}) : undefined,
      });
      if (!response.ok) throw new Error(await response.text());
      await load();
    } catch (e) { setError((e as Error).message); } finally { setBusy(false); }
  };
  return <section className="space-y-3">
    <h2 className="font-semibold">All volumes</h2>
    <p className="text-xs text-text-muted">Includes detached data disks and retained boot disks. Attaching an existing disk preserves its contents.</p>
    {error && <p role="alert" className="text-xs text-red">{error}</p>}
    {volumes.length === 0 && <p className="text-sm text-text-muted">No tracked volumes.</p>}
    {volumes.map((volume) => {
      const eligible = instances.filter((instance) => instance.status === "ready" && instance.provider === volume.provider && instance.provider_connection_id === volume.provider_connection_id && instance.region === volume.region);
      return <div key={volume.id} className="border border-border rounded p-3 space-y-2">
        <div>{volume.name} <span className="text-xs text-text-muted">{volume.size_gb} GB · {volume.provider} · {volume.region} · {volume.role} · {volume.status}</span></div>
        {volume.error && <p className="text-xs text-red">{volume.error}</p>}
        {!volume.instance_id && (volume.status === "available" || volume.status === "error") && <div className="flex gap-2">
          {volume.provider !== "runpod" && <><select value={targets[volume.id] || ""} disabled={busy} onChange={(e) => setTargets({...targets,[volume.id]:e.target.value})} className="bg-bg-input text-sm"><option value="">Select compatible instance</option>{eligible.map((instance) => <option key={instance.id} value={instance.id}>{instance.name}</option>)}</select><button disabled={busy || !targets[volume.id]} onClick={() => mutate(volume,"attach")}>Attach</button></>}
          <button disabled={busy} onClick={() => mutate(volume,"delete")} className="text-red">Delete permanently</button>
        </div>}
      </div>;
    })}
  </section>;
}

export function HostSetupOptions({ value, onChange, disabled, platform = "linux" }: { value: SetupOptions; onChange: (value: SetupOptions) => void; disabled?: boolean; platform?: "linux" | "macos" }) {
  const mac = platform === "macos";
  const options = mac
    ? ([['baseline', 'Keep awake, Command Line Tools and metrics'], ['runtimes', 'Node.js, npm, and Go (Homebrew)'], ['apps', 'Run Apteva apps on this Mac (Apple silicon)']] as const)
    : ([['baseline', 'Common utilities and metrics'], ['docker', 'Docker engine'], ['runtimes', 'Node.js, npm, and Go'], ['apps', 'Run Apteva apps on this machine']] as const);
  return <fieldset className="space-y-2 border border-border rounded p-3" disabled={disabled}>
    <legend className="text-sm font-medium px-1">Configure this server</legend>
    {options.map(([key, label]) =>
      <label key={key} className="flex items-center gap-2 text-sm"><input type="checkbox" checked={!!value[key]} onChange={event => onChange({ ...value, [key]: event.target.checked })} />{label}</label>)}
    <p className="text-xs text-text-dim">{mac
      ? "App hosting uses launchd on Apple silicon and checks for FFmpeg and FFprobe. Setup grants the SSH management account passwordless sudo. Apps run under separate service accounts. For an existing Mac without sudo, apply setup, then run the updated connection command and retry."
      : "Automatic installation supports Ubuntu/Debian on AMD64 or ARM64 and needs root or passwordless sudo. Instances installs the selected software directly over SSH. Language tools use distribution packages; existing installations are reused. Running Apteva apps needs systemd; apps then deploy to this machine from the app's placement settings."}</p>
  </fieldset>;
}

type ConnectMode = "direct" | "vpn" | "reverse_tunnel";

const CONNECT_HELP: Record<ConnectMode, string> = {
  direct: "This server can reach the machine's SSH address directly (public IP, or same network).",
  vpn: "Requires a bound, installed WireGuard VPN server reachable from the machine, and a route from Instances to its VPN subnet. No router port forwarding needed.",
  reverse_tunnel: "For machines behind a router: the machine keeps an outbound SSH tunnel open to this server, so it needs only internet access. Requires the reverse tunnel server address in the Instances settings.",
};

export function HostOnboardingDialog({ initial, withParams, onClose, onChange }: { initial?: Instance; withParams: () => string; onClose: () => void; onChange: () => void }) {
  const [instance, setInstance] = useState<Instance | undefined>(initial);
  const [name, setName] = useState("");
  const [host, setHost] = useState("");
  const [user, setUser] = useState("apteva");
  const [port, setPort] = useState(22);
  const [platform, setPlatform] = useState<"linux" | "macos">("linux");
  const [connect, setConnect] = useState<ConnectMode>("direct");
  const [publicSSH, setPublicSSH] = useState(false);
  const [hostKeys, setHostKeys] = useState("");
  const [setup, setSetup] = useState<SetupOptions>(initial?.setup?.requested || { baseline: true, docker: true, runtimes: false });
  const [command, setCommand] = useState("");
  const [publicKey, setPublicKey] = useState(initial?.ssh_public_key || "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!instance?.id) return;
    let stopped = false;
    const controller = new AbortController();
    const poll = async () => {
      try {
        const response = await fetch(`${API}/instances/${instance.id}?${withParams()}`, { credentials: "same-origin", signal: controller.signal });
        if (!response.ok) throw new Error(await response.text());
        const result = await response.json();
        if (!stopped) setInstance(result.instance);
      } catch (e) { if (!stopped) setError((e as Error).message); }
    };
    const timer = setInterval(poll, 3000);
    return () => { stopped = true; controller.abort(); clearInterval(timer); };
  }, [instance?.id, withParams]);
  const post = async (path: string, body: unknown) => {
    const response = await fetch(`${API}/${path}?${withParams()}`, { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
    const result = await response.json();
    if (!response.ok) throw new Error(result.error || `Request failed (${response.status})`);
    return result;
  };
  const register = async () => {
    setBusy(true); setError("");
    try {
      const requested = platform === "macos" ? { ...setup, docker: false } : setup;
      const result = await post('instances-register', instance ? { id: instance.id } : { name, ssh_host: connect === "direct" ? host : undefined, ssh_user: user, ssh_port: port, connect, platform, setup: requested, ...(connect === "reverse_tunnel" && publicSSH ? { public_ssh: true } : {}) });
      setInstance(result.instance); setCommand(result.authorization.command); setPublicKey(result.authorization.public_key); setCopied(false); onChange();
    } catch (e) { setError((e as Error).message); } finally { setBusy(false); }
  };
  const configure = async () => {
    if (!instance) return;
    setBusy(true); setError("");
    try {
      const retry = instance.status === "ready" || instance.status === "error";
      const result = await post(`instances/${instance.id}/wait-ready`, { async: true, ...(retry ? { retry: true, setup: instance.platform === "macos" ? { ...setup, docker: false } : setup } : {}), ...(hostKeys.trim() ? { expected_host_key: hostKeys.trim() } : {}) });
      setInstance(result.instance); onChange();
    } catch (e) { setError((e as Error).message); } finally { setBusy(false); }
  };
  return <div className="fixed inset-0 z-50 bg-black/50 flex items-center justify-center p-4" role="dialog" aria-modal="true" aria-labelledby="host-onboarding-title">
    <div className="bg-bg border border-border rounded-lg p-5 space-y-4 w-full overflow-y-auto" style={{ width: "min(640px, 100%)", maxHeight: "90vh" }}>
      <h2 id="host-onboarding-title" className="font-semibold text-text">{instance ? `Configure ${instance.name}` : 'Add your server'}</h2>
      {!instance && <div className="space-y-3">
        <label className="block text-sm">Name<input className="block w-full bg-bg-input border border-border rounded p-2" value={name} onChange={e => setName(e.target.value)} placeholder="Home server" /></label>
        <div className="flex gap-3">
          <label className="text-sm flex-1">Machine type<select className="block w-full bg-bg-input border border-border rounded p-2" value={platform} onChange={e => { const next = e.target.value as "linux" | "macos"; setPlatform(next); if (next === "macos" && connect === "vpn") setConnect("reverse_tunnel"); }}>
            <option value="linux">Linux (Ubuntu/Debian)</option>
            <option value="macos">macOS</option>
          </select></label>
          <label className="text-sm flex-1">How to connect<select className="block w-full bg-bg-input border border-border rounded p-2" value={connect} onChange={e => { const next = e.target.value as ConnectMode; setConnect(next); if (next === "vpn") setPort(22); }}>
            <option value="direct">Direct SSH</option>
            <option value="vpn" disabled={platform === "macos"}>VPN app (Linux only)</option>
            <option value="reverse_tunnel">Reverse tunnel (behind a router)</option>
          </select></label>
        </div>
        <p className="text-xs text-text-dim">{CONNECT_HELP[connect]}</p>
        {connect === "reverse_tunnel" && <label className="flex items-start gap-2 text-sm"><input type="checkbox" className="mt-1" checked={publicSSH} onChange={e => setPublicSSH(e.target.checked)} /><span>Public SSH port<span className="block text-xs text-text-dim">People can then SSH to this machine through a port on this server. The command makes the machine's SSH server accept keys only.</span></span></label>}
        {connect === "direct" && <label className="block text-sm">SSH address<input className="block w-full bg-bg-input border border-border rounded p-2" value={host} onChange={e => setHost(e.target.value)} placeholder="192.168.1.20 or server.example.com" /></label>}
        <div className="flex gap-3"><label className="text-sm flex-1">SSH user<input className="block w-full bg-bg-input border border-border rounded p-2" value={user} onChange={e => setUser(e.target.value)} /></label><label className="text-sm" style={{ width: 140 }}>{connect === "reverse_tunnel" ? "Machine SSH port" : "Port"}<input type="number" min="1" max="65535" disabled={connect === "vpn"} className="block w-full bg-bg-input border border-border rounded p-2" value={port} onChange={e => setPort(Number(e.target.value))} /></label></div>
      </div>}
      <HostSetupOptions value={setup} onChange={setSetup} platform={(instance?.platform === "macos" || (!instance && platform === "macos")) ? "macos" : "linux"} disabled={busy || instance?.status === "provisioning"} />
      {instance && <div className="text-sm space-y-1" aria-live="polite"><p>{instance.setup?.stage || instance.status} · {instance.setup?.status || instance.status}</p>{instance.setup?.completed?.map(stage => <p key={stage} className="text-green">✓ {stage}</p>)}{instance.setup?.error && <p className="text-red">{instance.setup.error}</p>}</div>}
      {command && <div className="space-y-2"><p className="text-sm">Run this command on your server. It authorizes SSH, creates the selected account if needed, and enables the selected connection. {instance?.setup?.requested && (instance.setup.requested.baseline || instance.setup.requested.docker || instance.setup.requested.runtimes || instance.setup.requested.apps) ? "Software setup and app hosting grant this account passwordless sudo." : ""}</p>{instance?.platform === "macos" && <p className="text-xs text-text-dim">On a Mac, run it in Terminal. If macOS refuses to turn on Remote Login, turn it on once in System Settings, General, Sharing (or give Terminal Full Disk Access), then run the command again.</p>}{(instance?.enrollment_peer || instance?.connect_mode === "reverse_tunnel") && <p className="text-xs text-amber">This command contains a {instance?.connect_mode === "reverse_tunnel" ? "tunnel key" : "VPN peer credential"}. Keep it private.</p>}<pre className="text-xs whitespace-pre-wrap break-all max-h-48 overflow-auto bg-bg-input p-3 rounded">{command}</pre><button type="button" className="text-sm text-blue" onClick={async () => { try { await navigator.clipboard.writeText(command); setCopied(true); } catch { setError('Clipboard unavailable; select and copy the command above.'); } }}>{copied ? 'Copied' : 'Copy command'}</button><label className="block text-sm">SSH host keys (optional)<input className="block w-full bg-bg-input border border-border rounded p-2 font-mono text-xs" value={hostKeys} onChange={e => setHostKeys(e.target.value)} placeholder="SHA256:…,SHA256:…" /><span className="block text-xs text-text-dim">Paste the "SSH host keys" line the command prints. Instances then accepts only those keys instead of trusting the first one it sees.</span></label></div>}
      {instance?.provider === 'external' && publicKey && <details className="text-xs"><summary>Authorize an existing SSH account manually</summary><p className="mt-2">Add this public key to the account’s ~/.ssh/authorized_keys. Configure VPN separately if selected. Package setup needs passwordless sudo; discovery-only registration supports macOS too.</p><pre className="whitespace-pre-wrap break-all mt-2">{publicKey}</pre></details>}
      {error && <p role="alert" className="text-sm text-red">{error}</p>}
      <div className="flex justify-end gap-3">
        <button type="button" onClick={onClose} className="px-3 py-2 text-sm border border-border rounded">Close</button>
        {!instance ? <button type="button" disabled={busy || !name.trim() || !user.trim() || (connect === "direct" && !host.trim())} onClick={register} className="px-3 py-2 text-sm bg-blue text-white rounded disabled:opacity-50">{busy ? 'Registering…' : 'Register server'}</button> : <>
          {instance.provider === 'external' && !command && <button type="button" disabled={busy} onClick={register} className="px-3 py-2 text-sm border border-border rounded">Show connection command</button>}
          <button type="button" disabled={busy || instance.setup?.status === 'running'} onClick={configure} className="px-3 py-2 text-sm bg-blue text-white rounded disabled:opacity-50">{instance.status === 'ready' ? 'Check / apply setup' : instance.status === 'error' ? 'Retry setup' : 'Verify connection'}</button>
        </>}
      </div>
    </div>
  </div>;
}

function OVHOrderStatus({instance,withParams}:{instance:Instance;withParams:()=>string}) {
  const [result,setResult]=useState<any>(null);
  const [token,setToken]=useState("");
  const [busy,setBusy]=useState(false);
  const check=async(action="")=>{
    setBusy(true);
    try {
      const response=await fetch(`${API}/instances-order?${withParams()}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify({id:instance.id,action,token:action==="confirm_termination" ? token : undefined})});
      if(!response.ok)throw new Error(await response.text());
      setResult(await response.json());
    }catch(error){setResult({message:(error as Error).message});}
    finally{setToken("");setBusy(false);}
  };
  return <div className="px-3 py-2 text-xs border-t border-border space-y-2">
    <button type="button" className="underline" disabled={busy} onClick={()=>check()}>OVH order status</button>
    {instance.status!=="ready" && <button type="button" className="underline ml-3" disabled={busy} onClick={()=>check("resume")}>Resume inspection</button>}
    {result && <p role="status">{result.destroyed ? "OVH service deletion confirmed" : [result.order?.status || result.status,result.order_id ? `Order ${result.order_id}` : "",result.service_name,result.message,result.error].filter(Boolean).join(" · ")}</p>}
    {instance.status==="destroying" && <div className="flex gap-2"><input type="password" autoComplete="off" aria-label="OVH termination email token" placeholder="Token from OVH email" value={token} onChange={event=>setToken(event.target.value)} className="bg-bg-input border border-border rounded p-1"/><button type="button" disabled={busy || !token} onClick={()=>check("confirm_termination")}>Confirm OVH cancellation</button></div>}
  </div>;
}

function OVHQuoteDetails({quote}:{quote:OVHQuoteWire}) {
  const money=(price?:OVHMoney)=>price ? `${price.value.toFixed(2)} ${price.currencyCode}` : "Not supplied";
  return <div className="space-y-2">
    <p>Total due now: <strong>{money(quote.quote?.prices?.withTax)}</strong> · Before tax: {money(quote.quote?.prices?.withoutTax)} · Tax: {money(quote.quote?.prices?.tax)}</p>
    <ul>{quote.quote?.details?.map((line,index)=><li key={index}>{line.description}{line.quantity ? ` ×${line.quantity}` : ""}{line.totalPrice ? ` — ${money(line.totalPrice)}` : ""}</li>)}</ul>
    {quote.quote?.contracts?.map((contract,index)=><details key={index}><summary>{contract.name}</summary>{contract.url?.startsWith("https://") && <a href={contract.url} target="_blank" rel="noopener noreferrer" className="underline">Read OVH contract</a>}{contract.content && <p className="whitespace-pre-wrap max-h-40 overflow-auto">{contract.content}</p>}</details>)}
  </div>;
}

function CopyableCommand({ command }: { command: string }) {
  const [copied, setCopied] = useState(false);
  return <div className="space-y-1">
    <pre className="text-xs whitespace-pre-wrap break-all max-h-48 overflow-auto bg-bg-input p-3 rounded">{command}</pre>
    <button type="button" className="text-sm text-blue" onClick={async () => { try { await navigator.clipboard.writeText(command); setCopied(true); } catch { /* select and copy by hand */ } }}>{copied ? "Copied" : "Copy command"}</button>
  </div>;
}

export function CleanupCommandDialog({ name, command, note, onClose }: { name: string; command: string; note?: string; onClose: () => void }) {
  return <div className="fixed inset-0 z-50 bg-black/50 flex items-center justify-center p-4" role="dialog" aria-modal="true" aria-labelledby="cleanup-title">
    <div className="bg-bg border border-border rounded-lg p-5 space-y-3 w-full overflow-y-auto" style={{ width: "min(640px, 100%)", maxHeight: "90vh" }}>
      <h2 id="cleanup-title" className="font-semibold text-text">{name} was removed</h2>
      <p className="text-sm">{note || "Run this command on the machine as an administrator to remove what Instances set up there."}</p>
      <CopyableCommand command={command} />
      <div className="flex justify-end"><button type="button" onClick={onClose} className="px-3 py-1 text-sm border border-border rounded">Done</button></div>
    </div>
  </div>;
}

export function PublicSSHDialog({ inst, withParams, onClose, onChange }: { inst: Instance; withParams: () => string; onClose: () => void; onChange: () => void }) {
  const [state, setState] = useState<PublicSSH>(inst.public_ssh || { enabled: false });
  const [sources, setSources] = useState((inst.public_ssh?.allowed_cidrs || []).join(", "));
  const [maxConnections, setMaxConnections] = useState(inst.public_ssh?.max_connections || 10);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const save = (enabled: boolean) => {
    const allowed = sources.split(/[\s,]+/).map(s => s.trim()).filter(Boolean);
    return send("public-ssh", enabled ? { enabled, allowed_cidrs: allowed, max_connections: maxConnections } : { enabled });
  };
  const send = async (path: string, body: object) => {
    setBusy(true); setError("");
    try {
      const response = await fetch(`${API}/instances/${inst.id}/${path}?${withParams()}`, { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
      // Errors are plain text.
      if (!response.ok) throw new Error((await response.text().catch(() => "")).trim() || `Request failed (${response.status})`);
      const result = await response.json().catch(() => ({}));
      setState(result.public_ssh || { enabled: false });
      onChange();
    } catch (e) { setError((e as Error).message); } finally { setBusy(false); }
  };
  const command = publicSSHCommand({ public_ssh: state, ssh_user: inst.ssh_user });
  return <div className="fixed inset-0 z-50 bg-black/50 flex items-center justify-center p-4" role="dialog" aria-modal="true" aria-labelledby="public-ssh-title">
    <div className="bg-bg border border-border rounded-lg p-5 space-y-3 w-full overflow-y-auto" style={{ width: "min(560px, 100%)", maxHeight: "90vh" }}>
      <h2 id="public-ssh-title" className="font-semibold text-text">Public SSH for {inst.name}</h2>
      <p className="text-sm text-text-muted">A port on this server forwards to the machine's tunnel, so people can SSH to it from the internet. The machine's SSH server must accept keys only; Instances checks this and sets it when the management account has sudo.</p>
      {state.enabled && <div className="space-y-1 text-sm">
        <p>{state.paused ? "Paused" : "On"}: <span className="font-mono">{state.host}:{state.port}</span>{state.firewall && state.firewall !== "none" ? ` · opened in ${state.firewall}` : ""}</p>
        {state.paused && <p className="text-xs text-text-dim">Nobody can connect. The port and its limits are kept, and Save does not resume it.</p>}
        {command && <CopyableCommand command={command} />}
        <p className="text-xs text-text-dim">If a cloud firewall sits in front of this server, allow TCP {state.port} there.</p>
      </div>}
      {state.error && <p className="text-sm text-red">{state.error}</p>}
      <label className="block text-sm">Allowed sources<input className="block w-full bg-bg-input border border-border rounded p-2 font-mono text-xs" value={sources} onChange={e => setSources(e.target.value)} placeholder="203.0.113.7, 198.51.100.0/24 (empty: anyone)" /></label>
      <label className="block text-sm" style={{ width: 200 }}>Connections at once<input type="number" min="1" max="100" className="block w-full bg-bg-input border border-border rounded p-2" value={maxConnections} onChange={e => setMaxConnections(Number(e.target.value))} /></label>
      {error && <p className="text-sm text-red whitespace-pre-wrap break-all">{error}</p>}
      <div className="flex justify-end gap-2">
        {state.enabled && <button type="button" disabled={busy} onClick={() => save(false)} className="px-3 py-1 text-sm border border-red/60 text-red rounded disabled:opacity-50">Turn off</button>}
        {state.paused && <button type="button" disabled={busy} onClick={() => send("public-ssh/pause", { paused: false })} className="px-3 py-1 text-sm border border-blue/60 text-blue rounded disabled:opacity-50">Resume</button>}
        <button type="button" disabled={busy} onClick={() => save(true)} className="px-3 py-1 text-sm border border-blue/60 text-blue rounded disabled:opacity-50">{busy ? "Working…" : state.enabled ? "Save" : "Turn on"}</button>
        <button type="button" onClick={onClose} className="px-3 py-1 text-sm border border-border rounded">Close</button>
      </div>
    </div>
  </div>;
}
