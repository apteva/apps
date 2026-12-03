import { useEffect, useState, type ReactNode } from "react";
import { activityRoute, activityStatusLabel as statusLabel, activityStatusTone as statusTone, useInvocationFeed, type ActivityAPI as Api, type ActivityFilter, type FunctionInvocationSummary } from "./activity";
import { Badge, EmptyState, ago, buttonCls, exactTime, inputCls } from "./common";
import { timingText } from "./PerformanceView";

interface FunctionRef { id: number; name: string; }

const filters: Array<[ActivityFilter, string]> = [
  ["all", "All"],
  ["errors", "Errors"],
  ["running", "Running"],
  ["ok", "Successful"],
];

const failed = (status: string) => ["error", "timeout", "upstream_timeout"].includes(status);

export function FunctionActivityView({
  api,
  functions,
  refreshToken,
  renderInvocation,
  onSelectFunction,
}: {
  api: Api;
  functions: FunctionRef[];
  refreshToken: number;
  renderInvocation: (id: number) => ReactNode;
  onSelectFunction?: (id: number) => void;
}) {
  const [initial] = useState(() => activityRoute(window.location.search));
  const [filter, setFilter] = useState<ActivityFilter>(initial.status);
  const [functionId, setFunctionId] = useState("");
  const [live, setLive] = useState(true);
  const [selected, setSelected] = useState<number | null>(initial.invocationId || null);
  const { page, loading, paging, error, refresh, loadMore } = useInvocationFeed(api, filter, functionId, 100, live, refreshToken);
  useEffect(() => { if (filter !== initial.status || functionId) setSelected(null); }, [filter, functionId]);
  useEffect(() => {
    if (!selected) return;
    const close = (e: KeyboardEvent) => { if (e.key === "Escape") setSelected(null); };
    window.addEventListener("keydown", close);
    return () => window.removeEventListener("keydown", close);
  }, [selected]);
  const functionName = (inv: FunctionInvocationSummary) =>
    inv.function_name || functions.find((fn) => fn.id === inv.function_id)?.name || `Function #${inv.function_id}`;
  const newest = page?.invocations[0]?.started_at;
  const selectedRow = page?.invocations.find(row => row.id === selected);

  return (
    <section className="py-4" aria-label="Function logs">
      <div className="px-6 space-y-3">
        <div className="flex flex-wrap items-center gap-3">
          <h2 className="font-medium text-text">Activity</h2>
          {live && !error
            ? <Badge tone={newest && Date.now() - new Date(newest).getTime() < 3600000 ? "green" : "muted"} title={exactTime(newest)}>Live{newest ? ` · last call ${ago(newest)}` : ""}</Badge>
            : <Badge tone="muted">{live ? "Reconnecting" : "Paused"}</Badge>}
          <div className="ml-auto flex items-center gap-2">
            <button type="button" aria-pressed={live} className={buttonCls} onClick={() => setLive(value => !value)}>{live ? "Pause live" : "Resume live"}</button>
            <button type="button" className={buttonCls} disabled={loading || paging} onClick={() => void refresh()}>Refresh</button>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2" role="group" aria-label="Function log filters">
          {filters.map(([value, label]) => (
            <button key={value} type="button" aria-pressed={filter === value} onClick={() => setFilter(value)} className={`rounded-full border px-3 py-1 text-xs ${filter === value ? "border-accent bg-accent/10 text-accent" : "border-border text-text-muted hover:bg-bg-input"}`}>{label}</button>
          ))}
          <select aria-label="Filter by function" className={`${inputCls} ml-auto`} value={functionId} onChange={(event) => setFunctionId(event.target.value)}>
            <option value="">All functions</option>
            {functions.map((fn) => <option key={fn.id} value={String(fn.id)}>{fn.name}</option>)}
          </select>
        </div>
      </div>
      {error && <p role="alert" className="px-6 pt-3 text-sm text-red">{error}</p>}
      <div className="mt-3 border-t border-border">
        {loading && !page ? <p role="status" className="px-6 py-4 text-sm text-text-muted">Loading invocations…</p>
          : page && page.invocations.length === 0 ? <EmptyState>No calls match these filters.</EmptyState>
          : page && (
            <table className="w-full text-sm text-left" aria-live="polite">
              <thead className="sticky top-0 bg-bg-input text-xs text-text-dim"><tr>
                <th className="px-6 py-2 font-normal">Function</th>
                <th className="px-3 py-2 font-normal">When</th>
                <th className="px-3 py-2 font-normal">Trigger</th>
                <th className="px-3 py-2 font-normal text-right">Duration</th>
                <th className="px-3 py-2 font-normal">Status</th>
              </tr></thead>
              <tbody>{page.invocations.map((inv) => (
                <tr key={inv.id} className={`border-t border-border cursor-pointer ${selected === inv.id ? "bg-bg-input" : "hover:bg-bg-input/50"}`} onClick={() => setSelected(selected === inv.id ? null : inv.id)}>
                  <td className="px-6 py-2 min-w-0">
                    <button type="button" className="text-text font-medium hover:text-accent truncate" aria-expanded={selected === inv.id} aria-label={`Inspect invocation ${inv.id}`} onClick={(e) => { e.stopPropagation(); setSelected(selected === inv.id ? null : inv.id); }}>{functionName(inv)}</button>
                    <span className="ml-2 text-xs text-text-dim">#{inv.id}</span>
                    {inv.error && <div className="mt-1 max-w-xl truncate text-xs text-red" title={inv.error}>{inv.error}</div>}
                  </td>
                  <td className="whitespace-nowrap px-3 py-2 text-text-muted" title={exactTime(inv.started_at)}>{ago(inv.started_at)}</td>
                  <td className="px-3 py-2 text-text-dim">{inv.trigger_kind}</td>
                  <td className="whitespace-nowrap px-3 py-2 text-right text-text-muted">{inv.status === "running" ? "—" : timingText(inv.duration_ms)}</td>
                  <td className="px-3 py-2"><span className={`rounded px-2 py-0.5 text-xs ${statusTone(inv.status)} ${failed(inv.status) ? "font-medium" : ""}`}>{statusLabel(inv.status)}</span></td>
                </tr>
              ))}</tbody>
            </table>
          )}
        {page?.next_cursor && <div className="p-3 text-center"><button type="button" className="text-sm text-accent" disabled={paging} onClick={() => void loadMore()}>{paging ? "Loading…" : "Load more"}</button></div>}
      </div>

      {selected && (
        <div className="fixed inset-0 z-50 flex justify-end" onClick={() => setSelected(null)}>
          <div className="absolute inset-0 bg-bg/80" />
          <aside role="dialog" aria-modal="true" aria-label={`Invocation ${selected}`} className="relative h-full w-full max-w-2xl overflow-auto border-l border-border bg-bg-card p-5 shadow-lg space-y-3" onClick={e => e.stopPropagation()}>
            <div className="flex items-start gap-3">
              <div className="min-w-0 flex-1">
                <h3 className="text-text font-medium truncate">{selectedRow ? functionName(selectedRow) : "Invocation"} <span className="text-text-dim font-normal">#{selected}</span></h3>
                {selectedRow && <p className="text-xs text-text-muted">{exactTime(selectedRow.started_at)} · {selectedRow.trigger_kind} · {statusLabel(selectedRow.status)}</p>}
              </div>
              {selectedRow && onSelectFunction && <button type="button" className={buttonCls} onClick={() => onSelectFunction(selectedRow.function_id)}>Open function</button>}
              <button type="button" className={buttonCls} onClick={() => setSelected(null)} aria-label="Close details">Close</button>
            </div>
            {renderInvocation(selected)}
          </aside>
        </div>
      )}
    </section>
  );
}
