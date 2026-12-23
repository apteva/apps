// Data access, types and formatting shared by the Database panel's tabs.
//
// Styling rule for every file in this folder: only Tailwind classes the
// dashboard's own CSS already ships (no bracket values such as min-h-[500px]),
// using the dashboard's tokens (bg-bg, bg-bg-card, text-text-dim, border-border,
// text-accent ...). Grid templates and computed sizes go through inline style.
// DatabasePanel.test.tsx enforces the bracket rule.

import { createContext, useCallback, useContext, useEffect, useRef, useState } from "react";

export type Row = Record<string, unknown>;
export type FieldType = "text" | "integer" | "number" | "boolean" | "datetime" | "json";
export interface Field { name: string; type: FieldType | string; nullable?: boolean }
export interface IndexField { field: string; direction?: "asc" | "desc" }
export interface Index { name: string; fields: IndexField[]; unique?: boolean }
export interface Collection {
  name: string;
  fields: Field[];
  primaryKey: string[];
  indexes: Index[];
  version?: number;
  computedCollection?: unknown;
  computedBuild?: { state?: string; status?: string; processed?: number; total?: number } | null;
}
export interface Database { id: string; name: string; adapter: string; engine?: string; moving?: boolean }
export interface FindResult { records: Row[]; hasMore?: boolean; nextCursor?: string; total?: string | number }

export interface CollectionStats {
  name: string;
  records: string | null;
  countError?: string;
  fields: number;
  indexes: number;
  computed?: boolean;
  avgRecordBytes?: number;
  estimatedBytes?: number;
}
export interface DatabaseStats {
  database: string;
  adapter: string;
  engine?: string;
  bytes: number | null;
  collections: CollectionStats[];
  measuredAt: string;
  tookMs: number;
}
export interface SlowPlan { index?: string; indexed: boolean; sort?: boolean; steps?: string[] }
export interface SlowEntry {
  id: number;
  at: string;
  op: string;
  database: string;
  collection?: string;
  caller: string;
  totalMs: number;
  waitMs: number;
  forwarded?: boolean;
  failed?: boolean;
  error?: string;
  where?: string[];
  orderBy?: string[];
  groupBy?: string[];
  limit?: number;
  joins?: number;
  pipeline?: boolean;
  rows?: number;
  plan?: SlowPlan;
}
export interface SlowList { entries: SlowEntry[]; total: number; thresholdMs: number; kept: number }

export interface Backup {
  id: string;
  label?: string;
  kind: string;
  state: string;
  started: string;
  finished?: string;
  bytes: number;
  bytesDone?: number;
  bytesEstimate?: number;
  error?: string;
  databases: { name: string }[];
  skipped: { name: string; reason: string }[];
  /** Also covers other projects, so it cannot be deleted from this one. */
  installWide?: boolean;
}
export interface BackupList { backups: Backup[]; dir: string; keep: number; schedule: string }

export interface Api {
  call: <T>(op: string, args?: Row, signal?: AbortSignal) => Promise<T>;
  watchURL: string;
}

export class ApiError extends Error {
  code: string;
  status: number;
  constructor(message: string, code: string, status: number) {
    super(message);
    this.code = code;
    this.status = status;
  }
}

export function makeApi(projectId: string, installId: number): Api {
  const query = new URLSearchParams({ project_id: projectId, install_id: String(installId) });
  return {
    watchURL: `/api/apps/database/realtime/watch?${query}`,
    call: async <T,>(op: string, args: Row = {}, signal?: AbortSignal): Promise<T> => {
      const response = await fetch(`/api/apps/database/operations/${op}?${query}`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(args),
        signal,
      });
      const text = await response.text();
      let body: any = null;
      try { body = text ? JSON.parse(text) : null; } catch { /* not JSON */ }
      if (!response.ok) {
        const detail = body?.error?.message || (typeof body?.error === "string" ? body.error : "") || (body ? "" : text.trim().slice(0, 200));
        throw new ApiError(detail ? `${detail} (${response.status})` : `Request failed (${response.status})`, body?.error?.code || "", response.status);
      }
      return body as T;
    },
  };
}

export const ApiContext = createContext<Api | null>(null);
export function useApi(): Api {
  const api = useContext(ApiContext);
  if (!api) throw new Error("Database API is not available");
  return api;
}

export interface Loaded<T> { data: T | null; error: string; loading: boolean; reload: () => void }

/** Counts presses of the page's Refresh button; every useLoad reloads with it. */
export const RefreshContext = createContext(0);

function sameDeps(a: unknown[], b: unknown[]): boolean {
  return a.length === b.length && a.every((v, i) => Object.is(v, b[i]));
}

/**
 * Loads data when its dependencies change; keeps the last result while
 * reloading the same thing, and drops it when the dependencies change so one
 * database's data never shows under another's name. `load` is told whether
 * this is a reload, so it can skip the app's own caches.
 */
export function useLoad<T>(load: (again: boolean) => Promise<T>, deps: unknown[]): Loaded<T> {
  const [state, setState] = useState<{ deps: unknown[]; data: T | null; error: string; loading: boolean }>({ deps, data: null, error: "", loading: true });
  const [tick, setTick] = useState(0);
  const refresh = useContext(RefreshContext);
  const generation = useRef(0);
  const loaded = useRef<unknown[] | null>(null);
  useEffect(() => {
    const mine = ++generation.current;
    const again = !!loaded.current && sameDeps(loaded.current, deps);
    loaded.current = deps;
    setState((s) => (again ? { ...s, loading: true } : { deps, data: null, error: "", loading: true }));
    load(again).then(
      (data) => { if (mine === generation.current) setState({ deps, data, error: "", loading: false }); },
      (e) => { if (mine === generation.current) setState((s) => ({ ...s, error: (e as Error).message, loading: false })); },
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, tick, refresh]);
  useEffect(() => () => { generation.current++; }, []);
  const reload = useCallback(() => setTick((t) => t + 1), []);
  const current = sameDeps(state.deps, deps) ? state : { data: null, error: "", loading: true };
  return { data: current.data, error: current.error, loading: current.loading, reload };
}

// ---- formatting ---------------------------------------------------------

export function fmtBytes(n: number | null | undefined): string {
  if (n === null || n === undefined || !Number.isFinite(n)) return "—";
  if (n < 1024) return `${n} B`;
  const units = ["KiB", "MiB", "GiB", "TiB"];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(2)} ${units[i]}`;
}

export function fmtCount(v: string | number | null | undefined): string {
  if (v === null || v === undefined || v === "") return "—";
  const s = String(v);
  if (!/^-?\d+$/.test(s)) return s;
  const neg = s.startsWith("-");
  const digits = neg ? s.slice(1) : s;
  return (neg ? "-" : "") + digits.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

export function countNumber(v: string | number | null | undefined): number {
  if (v === null || v === undefined) return 0;
  const n = Number(v);
  return Number.isFinite(n) ? n : 0;
}

export function fmtMs(ms: number): string {
  if (ms < 1000) return `${ms} ms`;
  if (ms < 60000) return `${(ms / 1000).toFixed(ms < 10000 ? 2 : 1)} s`;
  return `${Math.floor(ms / 60000)} min ${Math.round((ms % 60000) / 1000)} s`;
}

export function fmtAgo(iso?: string): string {
  if (!iso) return "—";
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return "—";
  const s = Math.max(0, Math.round((Date.now() - t) / 1000));
  if (s < 60) return `${s} s ago`;
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  return `${Math.floor(s / 86400)} d ago`;
}

export function fmtTime(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString(undefined, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

export function plural(n: number, word: string, many = `${word}s`): string {
  return `${fmtCount(n)} ${n === 1 ? word : many}`;
}

/** Columns in display order: primary key first, then declared fields. */
export function columnsOf(c: Collection | undefined): Field[] {
  if (!c) return [];
  const key = c.primaryKey.map((k) => c.fields.find((f) => f.name === k) || { name: k, type: "text" });
  return [...key, ...c.fields.filter((f) => !c.primaryKey.includes(f.name))];
}

export function keyOf(c: Collection, row: Row): Row {
  const key: Row = {};
  for (const k of c.primaryKey) key[k] = row[k];
  return key;
}

export function rowId(c: Collection | undefined, row: Row, i: number): string {
  if (!c || !c.primaryKey.length) return String(i);
  return c.primaryKey.map((k) => String(row[k])).join("\u0000");
}

/** Short text for one cell. */
export function cellText(v: unknown, type?: string): string {
  if (v === null || v === undefined) return "null";
  if (type === "datetime" && typeof v === "string") {
    const d = new Date(v);
    if (!Number.isNaN(d.getTime())) return d.toLocaleString(undefined, { year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
  }
  if (typeof v === "object") {
    if (Array.isArray(v)) return `[${v.length} item${v.length === 1 ? "" : "s"}]`;
    const n = Object.keys(v as object).length;
    return `{${n} key${n === 1 ? "" : "s"}}`;
  }
  return String(v);
}

export const OPERATORS: Array<{ op: string; label: string; needsValue: boolean }> = [
  { op: "eq", label: "=", needsValue: true },
  { op: "ne", label: "≠", needsValue: true },
  { op: "gt", label: ">", needsValue: true },
  { op: "gte", label: "≥", needsValue: true },
  { op: "lt", label: "<", needsValue: true },
  { op: "lte", label: "≤", needsValue: true },
  { op: "starts_with", label: "starts with", needsValue: true },
  { op: "contains_ascii", label: "contains", needsValue: true },
  { op: "in", label: "in list", needsValue: true },
  { op: "is_null", label: "is null", needsValue: false },
  { op: "is_not_null", label: "is not null", needsValue: false },
];

export function opLabel(op: string): string {
  return OPERATORS.find((o) => o.op === op)?.label || op;
}

export interface Condition { field: string; op: string; value: string }

/** Converts a typed text value into what the API expects for the field type. */
export function typedValue(raw: string, type?: string): unknown {
  const s = raw.trim();
  if (type === "integer") return s; // integers travel as decimal strings
  if (type === "number" && s) { const n = Number(s); return Number.isFinite(n) ? n : s; }
  if (type === "boolean") return s === "true" || s === "1" || s === "yes";
  if (type === "json") { try { return JSON.parse(s); } catch { return s; } }
  return raw;
}

/** Converts a form value for saving; throws when it does not fit the type. */
export function savedValue(raw: string, field: Field): unknown {
  const s = raw.trim();
  const bad = (what: string) => new Error(`${field.name} needs ${what}${field.nullable ? ", or tick null to clear it" : ""}.`);
  switch (field.type) {
    case "integer":
      if (!/^-?\d+$/.test(s)) throw bad("a whole number");
      return s;
    case "number":
      if (!s || !Number.isFinite(Number(s))) throw bad("a number");
      return Number(s);
    case "boolean":
      if (s !== "true" && s !== "false") throw bad("true or false");
      return s === "true";
    case "datetime":
      if (!s || Number.isNaN(Date.parse(s))) throw bad("a date and time such as 2026-12-03T09:00:00Z");
      return s;
    case "json":
      try { return JSON.parse(s); } catch { throw bad("valid JSON"); }
  }
  return raw;
}

export function buildWhere(conditions: Condition[], fields: Field[]): Row | undefined {
  const terms = conditions.filter((c) => c.field && c.op).map((c) => {
    const type = fields.find((f) => f.name === c.field)?.type;
    const meta = OPERATORS.find((o) => o.op === c.op);
    if (!meta?.needsValue) return { field: c.field, op: c.op };
    if (c.op === "in") return { field: c.field, op: "in", value: c.value.split(",").map((x) => x.trim()).filter(Boolean).map((x) => typedValue(x, type)) };
    return { field: c.field, op: c.op, value: typedValue(c.value, type) };
  });
  if (!terms.length) return undefined;
  return terms.length === 1 ? terms[0] : { and: terms };
}

/** A where filter as plain words, for one-line summaries. */
export function describeWhere(where: unknown): string {
  if (!where || typeof where !== "object") return "";
  const w = where as Row;
  if (Array.isArray(w.and)) return (w.and as unknown[]).map(describeWhere).join(" and ");
  if (Array.isArray(w.or)) return `(${(w.or as unknown[]).map(describeWhere).join(" or ")})`;
  if (typeof w.field === "string") {
    const op = String(w.op || "eq");
    const meta = OPERATORS.find((o) => o.op === op);
    return meta && !meta.needsValue ? `${w.field} ${meta.label}` : `${w.field} ${opLabel(op)} ${JSON.stringify(w.value)}`;
  }
  return JSON.stringify(w);
}

export const NAME_PATTERN = "[a-z][a-z0-9_]{0,63}";
export const FIELD_TYPES: FieldType[] = ["text", "integer", "number", "boolean", "datetime", "json"];

export interface StoredDatabase { id: string; name: string; adapter: string; engine?: string; moving?: boolean; open: boolean; bytes: number }
export interface EngineInfo { name: string; available: boolean; error?: string; version?: string; databases: StoredDatabase[]; bytes: number }
export interface MoveStatus { database: string; id: string; from: string; to: string; state: string; bytesDone: number; bytesTotal: number; started: string; finished?: string; error?: string }
export interface EngineList { engines: EngineInfo[]; moves: MoveStatus[] }
export interface Settings {
  durabilityProfile?: string;
  aggregateReuse?: string;
  slowQueryMs: number;
  slowQueriesKept: number;
  backup: { dir: string; keep: number; schedule: string; maxBytesPerSecond: number };
  aptevadb?: Record<string, number | string>;
  engines: string[];
}
