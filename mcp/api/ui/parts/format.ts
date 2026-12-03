import { parseJSON } from "../policy";
import type { APIKey, APIRecord, APIRoute, KeyLimits, RequestLog } from "./types";
import { parseTime } from "./ui";

export const AUTH_LABELS: Record<string, string> = {
  default: "API default",
  public: "Public",
  api_key: "API key",
  auth_jwt: "Signed-in user (Auth)",
  authorizer: "Custom authorizer",
  any_of: "Signed-in user or API key",
};

export function authKind(json?: string): string {
  const k = parseJSON(json).kind;
  return typeof k === "string" && k ? k : "";
}

export function authLabel(json?: string, fallback = "default"): string {
  const k = authKind(json) || fallback;
  return AUTH_LABELS[k] || k;
}

export function requiredScopes(json?: string): string[] {
  const p = parseJSON(json);
  const pick = (o: Record<string, unknown>) => Array.isArray(o.required_scopes) ? o.required_scopes.filter((s): s is string => typeof s === "string") : [];
  if (p.kind === "any_of" && Array.isArray(p.methods)) {
    const key = p.methods.find((m) => m && typeof m === "object" && (m as Record<string, unknown>).kind === "api_key") as Record<string, unknown> | undefined;
    return key ? pick(key) : [];
  }
  return pick(p);
}

export const TARGET_LABELS: Record<string, string> = {
  function: "Function",
  app: "App",
  http: "HTTP origin",
  app_events: "Live events",
  ws_ticket: "WebSocket tickets",
};

export function isWebSocket(r: APIRoute): boolean {
  return parseJSON(r.websocket_json).enabled === true;
}

export function eventTopics(r: APIRoute): string[] {
  const t = parseJSON(r.events_json).topics;
  return Array.isArray(t) ? t.filter((x): x is string => typeof x === "string") : [];
}

export function targetText(r: APIRoute): string {
  if (r.target_kind === "ws_ticket") return "issues tickets";
  if (r.target_kind === "app_events") return `${r.target_ref} events`;
  let s = r.target_ref;
  if (r.target_path) s += r.target_path;
  if (r.target_stage) s += ` @${r.target_stage}`;
  return s;
}

export function gatewayBaseURL(api: APIRecord, projectId: string, installId: number): string {
  if (api.hostname) return `${api.allow_http ? "http" : "https"}://${api.hostname}`;
  const origin = typeof window !== "undefined" ? window.location.origin : "";
  return `${origin}/api/apps/api/gw/${api.slug}`;
}

export function gatewayQuery(api: APIRecord, projectId: string, installId: number): string {
  if (api.hostname) return "";
  return `?project_id=${encodeURIComponent(projectId)}&install_id=${installId}`;
}

export function limitBadges(l?: KeyLimits): string[] {
  if (!l) return [];
  const out: string[] = [];
  if (l.read_only) out.push("read-only");
  if (l.allowed_methods?.length) out.push(l.allowed_methods.join(", "));
  if (l.allowed_routes?.length) out.push(`${l.allowed_routes.length} route${l.allowed_routes.length > 1 ? "s" : ""}`);
  if (l.allowed_cidrs?.length) out.push(`${l.allowed_cidrs.length} IP range${l.allowed_cidrs.length > 1 ? "s" : ""}`);
  if (l.allowed_stages?.length) out.push(`${l.allowed_stages.join(", ")} only`);
  return out;
}

export function keyState(k: APIKey): { label: string; tone: "ok" | "warn" | "error" | "muted" } {
  if (k.status !== "active") return { label: k.status, tone: "muted" };
  if (k.expires_at) {
    const t = parseTime(k.expires_at);
    if (!Number.isNaN(t) && t < Date.now()) return { label: "expired", tone: "error" };
    if (!Number.isNaN(t) && t - Date.now() < 7 * 86_400_000) return { label: "expires soon", tone: "warn" };
  }
  return { label: "active", tone: "ok" };
}

/** Refusal code as written by the gateway: "[code] message". */
export function refusalCode(l: RequestLog): string {
  const m = (l.error || "").match(/^\[([a-z_]+)\]/);
  if (m) return m[1];
  if (l.status_code === 401) return "unauthenticated";
  if (l.status_code === 403) return "forbidden";
  if (l.status_code === 429) return "rate_limited";
  return "";
}

export function statusTone(code: number): "ok" | "warn" | "error" | "info" | "muted" {
  if (code === 101) return "info";
  if (code < 300) return "ok";
  if (code < 400) return "muted";
  if (code < 500) return "warn";
  return "error";
}

export interface LogStats {
  windowLabel: string;
  total: number;
  errorRate: number;
  p95: number;
  refusals: number;
  busiest: { routeId: number; count: number; errors: number }[];
  recentRefusals: RequestLog[];
  sampled: boolean;
}

export function logStats(logs: RequestLog[]): LogStats {
  const since = Date.now() - 86_400_000;
  const recent = logs.filter((l) => { const t = parseTime(l.created_at || ""); return Number.isNaN(t) || t >= since; });
  const sampled = logs.length >= 500 && recent.length === logs.length;
  const durations = recent.filter((l) => l.status_code !== 101).map((l) => l.duration_ms).sort((a, b) => a - b);
  const p95 = durations.length ? durations[Math.min(durations.length - 1, Math.floor(durations.length * 0.95))] : 0;
  const errors = recent.filter((l) => l.status_code >= 500).length;
  const refused = recent.filter((l) => l.status_code === 401 || l.status_code === 403 || l.status_code === 429);
  const byRoute = new Map<number, { count: number; errors: number }>();
  for (const l of recent) {
    if (!l.route_id) continue;
    const row = byRoute.get(l.route_id) || { count: 0, errors: 0 };
    row.count++;
    if (l.status_code >= 400) row.errors++;
    byRoute.set(l.route_id, row);
  }
  return {
    windowLabel: sampled ? "last 500 requests" : "last 24h",
    total: recent.length,
    errorRate: recent.length ? errors / recent.length : 0,
    p95,
    refusals: refused.length,
    busiest: Array.from(byRoute.entries()).map(([routeId, v]) => ({ routeId, ...v })).sort((a, b) => b.count - a.count).slice(0, 6),
    recentRefusals: refused.slice(0, 6),
    sampled,
  };
}

export function compactNumber(n: number): string {
  if (n >= 10_000) return `${(n / 1000).toFixed(0)}k`;
  if (n >= 1000) return `${(n / 1000).toFixed(1)}k`;
  return String(n);
}

export function splitList(s: string): string[] {
  return s.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean);
}
