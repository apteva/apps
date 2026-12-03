// The Functions tab: every function with its last-24-hour numbers, so busy,
// failing and unused functions stand out. Numbers come from the performance
// report (one request) and /last-calls (one indexed lookup per function).

import { useEffect, useMemo, useState } from "react";
import { Badge, Chip, Dot, EmptyState, ago, exactTime, parseTime, percent, primaryButtonCls, type Tone } from "./common";
import { timingText } from "./PerformanceView";

type Api = <T,>(method: string, path: string, body?: unknown, extra?: Record<string, string>) => Promise<T>;

export interface ListFunction {
  id: number;
  name: string;
  description?: string;
  runtime: string;
  status: "active" | "disabled";
  timeout_ms: number;
  runtime_readiness?: { state?: string };
}

interface Metrics {
  function_id: number;
  calls: number;
  completed: number;
  errors: number;
  error_rate: number;
  p95_duration_ms: number | null;
}

interface PerformanceReport { functions: Metrics[]; has_more: boolean }

export type ListFilter = "all" | "active" | "disabled" | "failing" | "unused";
type SortKey = "name" | "calls" | "errors" | "p95" | "last";

const UNUSED_AFTER_MS = 30 * 86400 * 1000;

export function FunctionList({ api, functions, search, refreshToken, onSelect, onCreate, filter, onFilter }: {
  api: Api;
  functions: ListFunction[];
  search: string;
  refreshToken: number;
  onSelect: (id: number) => void;
  onCreate: () => void;
  filter: ListFilter;
  onFilter: (filter: ListFilter) => void;
}) {
  const [metrics, setMetrics] = useState<Map<number, Metrics>>(new Map());
  const [partial, setPartial] = useState(false);
  const [lastCalls, setLastCalls] = useState<Record<string, string>>({});
  const [metricsError, setMetricsError] = useState("");
  const [sort, setSort] = useState<{ key: SortKey; desc: boolean }>({ key: "last", desc: true });

  useEffect(() => {
    let live = true;
    const load = async () => {
      const [perf, last] = await Promise.allSettled([
        api<PerformanceReport>("GET", "/performance", undefined, { window: "24h", sort: "calls", limit: "200" }),
        api<{ last_calls?: Record<string, string> }>("GET", "/last-calls"),
      ]);
      if (!live) return;
      if (perf.status === "fulfilled") {
        setMetrics(new Map((perf.value.functions || []).map(m => [m.function_id, m])));
        setPartial(Boolean(perf.value.has_more));
      }
      if (last.status === "fulfilled") setLastCalls(last.value.last_calls || {});
      const failed = [perf, last].find(r => r.status === "rejected") as PromiseRejectedResult | undefined;
      setMetricsError(failed ? String(failed.reason?.message || failed.reason) : "");
    };
    void load();
    const timer = window.setInterval(() => { if (document.visibilityState !== "hidden") void load(); }, 60000);
    return () => { live = false; window.clearInterval(timer); };
  }, [api, refreshToken]);

  const now = Date.now();
  const unused = (f: ListFunction) => {
    const last = parseTime(lastCalls[String(f.id)]);
    return !last || now - last.getTime() > UNUSED_AFTER_MS;
  };
  const failing = (f: ListFunction) => (metrics.get(f.id)?.errors || 0) > 0;

  const counts = useMemo(() => ({
    all: functions.length,
    active: functions.filter(f => f.status === "active").length,
    disabled: functions.filter(f => f.status === "disabled").length,
    failing: functions.filter(failing).length,
    unused: functions.filter(unused).length,
  }), [functions, metrics, lastCalls]);

  const needle = search.trim().toLowerCase();
  const rows = functions
    .filter(f => !needle || f.name.toLowerCase().includes(needle) || (f.description || "").toLowerCase().includes(needle))
    .filter(f => filter === "all" || (filter === "active" && f.status === "active") || (filter === "disabled" && f.status === "disabled") || (filter === "failing" && failing(f)) || (filter === "unused" && unused(f)));

  const value = (f: ListFunction, key: SortKey): number | string => {
    const m = metrics.get(f.id);
    switch (key) {
      case "name": return f.name.toLowerCase();
      case "calls": return m?.calls ?? -1;
      case "errors": return m ? m.errors * 1e6 + m.error_rate : -1;
      case "p95": return m?.p95_duration_ms ?? -1;
      case "last": return parseTime(lastCalls[String(f.id)])?.getTime() ?? -1;
    }
  };
  rows.sort((a, b) => {
    const x = value(a, sort.key), y = value(b, sort.key);
    const c = x < y ? -1 : x > y ? 1 : a.name.localeCompare(b.name);
    return sort.desc ? -c : c;
  });

  const header = (key: SortKey, label: string, align = "text-left") => (
    <th className={`px-4 py-2 font-normal ${align}`} aria-sort={sort.key === key ? (sort.desc ? "descending" : "ascending") : "none"}>
      <button type="button" className={sort.key === key ? "text-text font-medium" : "hover:text-text"} onClick={() => setSort(s => ({ key, desc: s.key === key ? !s.desc : key !== "name" }))}>
        {label}{sort.key === key ? (sort.desc ? " ↓" : " ↑") : ""}
      </button>
    </th>
  );

  const filters: Array<[ListFilter, string]> = [["all", "All"], ["active", "Active"], ["disabled", "Disabled"], ["failing", "Failing (24 h)"], ["unused", "Unused (30 d)"]];

  if (functions.length === 0) {
    return <div className="py-12 text-center text-sm text-text-muted">
      <p className="mb-3">No functions yet.</p>
      <button type="button" className={primaryButtonCls} onClick={onCreate}>Create a function</button>
    </div>;
  }

  return (
    <div>
      <div className="flex flex-wrap items-center gap-2 px-6 py-3" role="group" aria-label="Function filters">
        {filters.map(([id, label]) => <Chip key={id} active={filter === id} onClick={() => onFilter(id)} count={counts[id]}>{label}</Chip>)}
        {metricsError && <span className="ml-auto text-xs text-text-muted" title={metricsError}>Call numbers unavailable</span>}
      </div>
      {rows.length === 0 ? <EmptyState>No functions match{needle ? ` “${search.trim()}”` : ""} in this view.</EmptyState> : (
        <div className="overflow-auto">
          <table className="w-full text-sm" aria-label="Functions">
            <thead className="text-text-dim text-xs bg-bg-input sticky top-0">
              <tr>
                {header("name", "Function")}
                {header("calls", "Calls 24 h", "text-right")}
                {header("errors", "Errors", "text-right")}
                {header("p95", "p95 time", "text-right")}
                {header("last", "Last call")}
              </tr>
            </thead>
            <tbody>
              {rows.map(f => {
                const m = metrics.get(f.id);
                const readiness = f.runtime_readiness?.state;
                const tone: Tone = f.status !== "active" ? "muted" : readiness === "failed" ? "red" : readiness === "preparing" ? "blue" : "green";
                const statusText = f.status !== "active" ? "Disabled" : readiness === "failed" ? "Runtime failed" : readiness === "preparing" ? "Preparing runtime" : "Active";
                const last = lastCalls[String(f.id)];
                const unknown = !m && partial;
                return (
                  <tr key={f.id} className="border-t border-border cursor-pointer hover:bg-bg-input/50" onClick={() => onSelect(f.id)}>
                    <td className="px-4 py-2 min-w-0">
                      <div className="flex items-center gap-2 min-w-0">
                        <Dot tone={tone} title={statusText} />
                        <button type="button" className="text-text font-medium truncate hover:text-accent" onClick={e => { e.stopPropagation(); onSelect(f.id); }}>{f.name}</button>
                        <span className="text-xs text-text-dim">{f.runtime}</span>
                        {f.status !== "active" && <Badge tone="muted">disabled</Badge>}
                        {readiness === "failed" && f.status === "active" && <Badge tone="red">runtime failed</Badge>}
                      </div>
                      {f.description && <div className="text-xs text-text-muted truncate max-w-xl">{f.description}</div>}
                    </td>
                    <td className={`px-4 py-2 text-right whitespace-nowrap ${m?.calls ? "text-text" : "text-text-dim"}`}>{m ? m.calls.toLocaleString() : unknown ? "—" : "0"}</td>
                    <td className={`px-4 py-2 text-right whitespace-nowrap ${m?.errors ? "text-red" : "text-text-dim"}`}>
                      {m?.errors ? <span title={`${m.errors.toLocaleString()} of ${m.completed.toLocaleString()} completed calls`}>{m.errors.toLocaleString()} <span className="text-xs">({percent(m.error_rate)})</span></span> : unknown ? "—" : "0"}
                    </td>
                    <td className="px-4 py-2 text-right whitespace-nowrap text-text-muted">{timingText(m?.p95_duration_ms)}</td>
                    <td className="px-4 py-2 whitespace-nowrap text-text-muted" title={exactTime(last)}>{last ? ago(last) : "Never"}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {partial && <p className="px-6 py-2 text-xs text-text-dim">Call numbers cover the 200 busiest functions; “—” means fewer calls than those.</p>}
    </div>
  );
}
