import { useCallback, useEffect, useRef, useState } from "react";

// Shared by the Instances Home widgets (Machines, Incidents, Machine trend).

export interface WidgetHostProps {
  appName?: string;
  installId?: number;
  projectId?: string;
  eventRevision?: number;
  dashboardScope?: "project" | "global";
  widgetSize?: "half" | "full";
  widgetSettings?: Record<string, unknown>;
}

export type Health = "ok" | "warning" | "critical" | "offline" | "error" | "pending";

export interface WidgetMetrics {
  timestamp?: string;
  cpu_pct: number;
  cores?: number;
  mem_used_bytes: number;
  mem_total_bytes: number;
  mem_pct: number;
  disk_used_bytes: number;
  disk_total_bytes: number;
  disk_pct: number;
  disk_mount?: string;
  load_1: number;
  uptime_s: number;
  rx_bps: number;
  tx_bps: number;
  sample_age_ms?: number;
}

export interface WidgetInstance {
  id: number;
  name: string;
  provider: string;
  platform?: string;
  region?: string;
  size?: string;
  status: string;
  connect_mode?: string;
  local: boolean;
  connected: boolean;
  last_seen_at?: string;
  error?: string;
  monitoring: string;
  metrics?: WidgetMetrics;
  open_spike: boolean;
  health: Health;
  reasons?: string[];
}

export interface SummaryResponse {
  instances: WidgetInstance[];
  counts: { total: number; online: number; offline: number; problems: number; removing?: number };
  generated_at: string;
  warn_pct: number;
  critical_pct: number;
}

export interface WidgetIncident {
  instance_id: number;
  instance_name: string;
  id: string;
  start: number;
  end?: number;
  updated: number;
  peak: number;
  peak_at: number;
  core_peak: number;
  reason: string;
  open: boolean;
  duration_ms: number;
  top_process?: string;
  top_process_cpu?: number;
}

export interface IncidentsResponse {
  incidents: WidgetIncident[];
  count: number;
  total?: number;
  open: number;
  hours: number;
}

export const WARN_PCT = 80;
// Older samples are not shown as current (matches the server).
export const STALE_SAMPLE_MS = 2 * 60 * 1000;

export function sampleIsCurrent(m: WidgetMetrics | undefined): boolean {
  return !!m && (m.sample_age_ms === undefined || m.sample_age_ms <= STALE_SAMPLE_MS);
}
export const CRITICAL_PCT = 95;

export function apiURL(props: WidgetHostProps, path: string, query: Record<string, string> = {}): string {
  const params = new URLSearchParams(query);
  if (props.installId) params.set("install_id", String(props.installId));
  if (props.projectId) params.set("project_id", props.projectId);
  const qs = params.toString();
  return `/api/apps/${encodeURIComponent(props.appName || "instances")}/api/${path}${qs ? `?${qs}` : ""}`;
}

// The Instances page, optionally opened on one machine.
export function pageLink(props: WidgetHostProps, instanceID?: number): string {
  const params = new URLSearchParams();
  if (props.installId) params.set("install_id", String(props.installId));
  if (props.projectId) params.set("project_id", props.projectId);
  if (instanceID !== undefined) params.set("instance_id", String(instanceID));
  const qs = params.toString();
  return `/apps/${encodeURIComponent(props.appName || "instances")}/page${qs ? `?${qs}` : ""}`;
}

export async function readJSON<T>(url: string, signal?: AbortSignal): Promise<T> {
  const response = await fetch(url, { credentials: "same-origin", signal });
  if (!response.ok) {
    const body = (await response.text().catch(() => "")).trim();
    let detail = body;
    try {
      const parsed = JSON.parse(body) as { error?: string };
      if (parsed.error) detail = parsed.error;
    } catch {}
    throw new Error(detail || `Request failed (${response.status})`);
  }
  return response.json() as Promise<T>;
}

// Loads on mount, on every host event revision and every intervalMs; keeps
// the last good data on a failed refresh.
export function usePolled<T>(url: string | null, intervalMs: number, revision?: number) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const controller = useRef<AbortController | null>(null);
  const load = useCallback(async () => {
    if (!url) return;
    controller.current?.abort();
    const current = new AbortController();
    controller.current = current;
    try {
      const next = await readJSON<T>(url, current.signal);
      if (!current.signal.aborted) {
        setData(next);
        setError("");
      }
    } catch (e) {
      if (!current.signal.aborted) setError((e as Error).message);
    } finally {
      if (!current.signal.aborted) setLoading(false);
    }
  }, [url]);
  useEffect(() => {
    setLoading(true);
    void load();
    const timer = setInterval(() => void load(), intervalMs);
    return () => {
      clearInterval(timer);
      controller.current?.abort();
    };
  }, [load, intervalMs]);
  useEffect(() => {
    if (revision) void load();
  }, [revision, load]);
  return { data, error, loading, reload: load };
}

export const healthColor: Record<Health, string> = {
  ok: "#22c55e",
  warning: "#f59e0b",
  critical: "#ef4444",
  error: "#ef4444",
  offline: "#9ca3af",
  pending: "#60a5fa",
};

export const healthLabel: Record<Health, string> = {
  ok: "Healthy",
  warning: "Warning",
  critical: "Critical",
  error: "Error",
  offline: "Offline",
  pending: "Starting",
};

export function pctColor(pct: number): string {
  if (pct >= CRITICAL_PCT) return healthColor.critical;
  if (pct >= WARN_PCT) return healthColor.warning;
  return "#60a5fa";
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB", "PB"];
  const i = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
  const value = bytes / 1024 ** i;
  return `${value >= 100 || i === 0 ? Math.round(value) : value.toFixed(1)} ${units[i]}`;
}

export function formatRate(bps: number): string {
  return `${formatBytes(bps)}/s`;
}

export function formatUptime(seconds: number): string {
  if (!seconds) return "—";
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  if (days > 0) return `${days}d ${hours}h`;
  const minutes = Math.floor((seconds % 3600) / 60);
  return hours > 0 ? `${hours}h ${minutes}m` : `${minutes}m`;
}

export function formatDuration(ms: number): string {
  const seconds = Math.max(0, Math.round(ms / 1000));
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ${seconds % 60}s`;
  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

export function relativeTime(at: number | string | undefined, now = Date.now()): string {
  if (at === undefined || at === "") return "never";
  const t = typeof at === "number" ? at : Date.parse(at);
  if (!Number.isFinite(t)) return "never";
  const diff = Math.max(0, now - t);
  if (diff < 60000) return "just now";
  if (diff < 3600000) return `${Math.floor(diff / 60000)} min ago`;
  if (diff < 86400000) return `${Math.floor(diff / 3600000)} h ago`;
  return `${Math.floor(diff / 86400000)} d ago`;
}

export function machineKind(inst: Pick<WidgetInstance, "local" | "provider" | "platform" | "connect_mode">): string {
  if (inst.local) return "This server";
  if (inst.platform === "macos") return "Mac";
  if (inst.provider && inst.provider !== "external") return inst.provider.charAt(0).toUpperCase() + inst.provider.slice(1);
  if (inst.connect_mode === "reverse_tunnel") return "Tunnel";
  if (inst.connect_mode === "vpn") return "VPN";
  return "Registered";
}

export function settingNumber(settings: Record<string, unknown> | undefined, key: string, fallback: number, min: number, max: number): number {
  const raw = Number(settings?.[key]);
  return Number.isFinite(raw) && raw >= min && raw <= max ? Math.round(raw) : fallback;
}

export function settingBool(settings: Record<string, unknown> | undefined, key: string, fallback: boolean): boolean {
  const raw = settings?.[key];
  return typeof raw === "boolean" ? raw : fallback;
}

export function StatusDot({ health, title }: { health: Health; title?: string }) {
  return (
    <span
      aria-hidden={title ? undefined : true}
      title={title}
      className="inline-block rounded-full flex-shrink-0"
      style={{ width: 8, height: 8, backgroundColor: healthColor[health] }}
    />
  );
}

export function MeterBar({ label, pct, detail }: { label: string; pct: number; detail?: string }) {
  const value = Math.max(0, Math.min(100, pct || 0));
  return (
    <div className="min-w-0" title={detail ? `${label}: ${detail}` : `${label}: ${Math.round(value)}%`}>
      <div className="flex items-center justify-between gap-1 text-xs text-text-dim">
        <span>{label}</span>
        <span className="text-text-muted" style={{ fontVariantNumeric: "tabular-nums" }}>{Math.round(value)}%</span>
      </div>
      <div className="rounded-full overflow-hidden" style={{ height: 4, marginTop: 2, backgroundColor: "var(--border, rgba(127,127,127,0.25))" }}>
        <div style={{ width: `${value}%`, height: "100%", backgroundColor: pctColor(value) }} />
      </div>
    </div>
  );
}

export function WidgetFrame({ title, link, linkLabel, aside, children }: { title: string; link?: string; linkLabel?: string; aside?: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="flex flex-col h-full min-h-0 bg-bg-card text-text">
      <div className="flex items-center justify-between gap-2 px-4 py-3 border-b border-border">
        <div className="text-sm font-medium truncate">{title}</div>
        <div className="flex items-center gap-3 flex-shrink-0">
          {aside}
          {link && <a href={link} className="text-xs text-text-muted hover:text-text">{linkLabel || "Open"}</a>}
        </div>
      </div>
      <div className="flex-1 min-h-0 overflow-auto">{children}</div>
    </div>
  );
}

export function WidgetMessage({ children, error = false }: { children: React.ReactNode; error?: boolean }) {
  return <div className={`px-4 py-6 text-sm text-center ${error ? "text-error" : "text-text-muted"}`}>{children}</div>;
}
