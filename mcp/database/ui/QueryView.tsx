// Query view: build a find or a grouped aggregate with forms, or write the
// JSON body directly. Every run shows its timing and whether an index served it.

import { useMemo, useState } from "react";
import type { ReactNode } from "react";
import { OPERATORS, buildWhere, cellText, columnsOf, fmtCount, fmtMs, useApi } from "./lib";
import type { Collection, Condition, Row } from "./lib";
import { Button, CONTROL_INLINE, CopyButton, Empty, Notice, Segmented, Tag } from "./parts";

type Mode = "find" | "group" | "json";
interface Metric { name: string; op: string; field: string }
interface Outcome { rows: Row[]; filtered: boolean; counts: string[]; pipeline: boolean; total?: string; truncated?: boolean; ms: number; plan?: { indexed: boolean; index?: string; sort?: boolean } | null; op: string }

const METRIC_OPS = ["count", "count_distinct", "sum", "avg", "min", "max"];

export function QueryView({ database, collection }: { database: string; collection: Collection }) {
  const api = useApi();
  const columns = useMemo(() => columnsOf(collection), [collection]);
  const [mode, setMode] = useState<Mode>("find");
  const [conditions, setConditions] = useState<Condition[]>([]);
  const [orderField, setOrderField] = useState("");
  const [direction, setDirection] = useState<"asc" | "desc">("desc");
  const [limit, setLimit] = useState(50);
  const [groupBy, setGroupBy] = useState<string[]>([]);
  const [metrics, setMetrics] = useState<Metric[]>([{ name: "records", op: "count", field: "" }]);
  const [jsonOp, setJsonOp] = useState<"find" | "aggregate" | "count">("find");
  const [json, setJson] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [outcome, setOutcome] = useState<Outcome | null>(null);

  const where = buildWhere(conditions, collection.fields);
  const built = (): { op: "find" | "aggregate"; args: Row } => {
    if (mode === "group") {
      const m = metrics.filter((x) => x.name && x.op).map((x) => ({ name: x.name, op: x.op, ...(x.op !== "count" && x.field ? { field: x.field } : {}) }));
      return {
        op: "aggregate",
        args: {
          collection: collection.name,
          ...(where ? { where } : {}),
          groupBy,
          metrics: m,
          ...(orderField ? { orderBy: [{ field: orderField, direction }] } : {}),
          limit,
        },
      };
    }
    return {
      op: "find",
      args: {
        collection: collection.name,
        ...(where ? { where } : {}),
        ...(orderField ? { orderBy: [{ field: orderField, direction }] } : {}),
        limit,
        count: true,
      },
    };
  };

  const switchMode = (next: Mode) => {
    if (next === "json") {
      const b = built();
      setJsonOp(b.op);
      setJson(JSON.stringify(b.args, null, 2));
    }
    setMode(next);
    setOutcome(null);
    setError("");
  };

  async function run() {
    setBusy(true); setError("");
    try {
      let op: string; let args: Row;
      if (mode === "json") {
        op = jsonOp;
        try { args = JSON.parse(json || "{}"); } catch { throw new Error("The JSON body does not parse."); }
      } else {
        ({ op, args } = built());
      }
      const started = performance.now();
      const value = await api.call<any>(op, { ...(args.pipeline ? {} : { collection: collection.name }), ...args, database });
      const ms = Math.round(performance.now() - started);
      let plan: Outcome["plan"] = null;
      if ((op === "find" || op === "count" || op === "aggregate") && !args.joins && !args.pipeline) {
        try {
          const raw = await api.call<any>("explain", { database, collection: (args.collection as string) || collection.name, ...(args.where ? { where: args.where } : {}), ...(op === "find" && args.orderBy ? { orderBy: args.orderBy } : {}) });
          if (Array.isArray(raw?.steps)) plan = { indexed: !!raw.indexedLookup, sort: raw.steps.some((s: string) => s.includes("TEMP B-TREE")) };
          else if (raw?.plan) plan = { indexed: !!raw.plan.indexedLookup, index: raw.plan.index || undefined, sort: !!raw.plan.sort };
        } catch { /* a plan is optional */ }
      }
      const wanted = Array.isArray(args.metrics) ? (args.metrics as Array<{ name?: string; op?: string }>) : [];
      const about = { filtered: !!args.where, pipeline: !!args.pipeline, counts: op === "count" ? ["count"] : wanted.filter((m) => m.op === "count" || m.op === "count_distinct").map((m) => String(m.name)) };
      if (op === "count") setOutcome({ ...about, rows: [{ count: value?.count }], ms, plan, op });
      else if (op === "aggregate") setOutcome({ ...about, rows: value?.rows || [], truncated: !!value?.truncated, ms, plan, op });
      else setOutcome({ ...about, rows: value?.records || [], total: value?.total, truncated: !!value?.hasMore, ms, plan, op });
    } catch (e) {
      setError((e as Error).message);
      setOutcome(null);
    } finally {
      setBusy(false);
    }
  }

  const toolCall = () => {
    if (mode === "json") {
      let args: unknown = {};
      try { args = JSON.parse(json || "{}"); } catch { /* shown as typed */ }
      return JSON.stringify({ tool: `db_${jsonOp}`, arguments: { database, ...(args as object) } }, null, 2);
    }
    const b = built();
    return JSON.stringify({ tool: `db_${b.op}`, arguments: { database, ...b.args } }, null, 2);
  };

  const resultColumns = outcome?.rows.length ? Object.keys(outcome.rows.reduce((a, r) => ({ ...a, ...r }), {})) : [];
  // Numbers are shown as stored: only counts get thousands separators, since
  // digits in a record can be a phone number, a year or an id.
  const numeric = (c: string, v: unknown) => typeof v === "number" || !!outcome?.counts.includes(c)
    || (outcome?.op === "aggregate" && metricNames.includes(c) && /^-?\d+(\.\d+)?$/.test(String(v)))
    || ["integer", "number"].includes(columns.find((f) => f.name === c)?.type || "");
  const metricNames = metrics.map((m) => m.name).filter(Boolean);

  return (
    <div className="flex-1 min-h-0 overflow-y-auto p-5 space-y-4">
      <div className="flex items-center gap-2">
        <Segmented label="Query mode" value={mode} onChange={switchMode} options={[{ id: "find", label: "Find" }, { id: "group", label: "Group by" }, { id: "json", label: "JSON" }]} />
        <span className="text-xs text-text-dim">
          {mode === "find" ? "Records matching filters, in order." : mode === "group" ? "Counts, sums and averages per group." : "Any find, count or aggregate body the tools accept."}
        </span>
      </div>

      <section className="bg-bg-card border border-border rounded-lg p-4 space-y-3">
        {mode !== "json" ? (
          <>
            <Line label="Where">
              {conditions.map((c, i) => (
                <span key={i} className="inline-flex items-center gap-1.5">
                  {i > 0 && <span className="text-xs text-text-dim">and</span>}
                  <select className={CONTROL_INLINE} value={c.field} onChange={(e) => setConditions(conditions.map((x, j) => (j === i ? { ...x, field: e.target.value } : x)))} aria-label={`Condition ${i + 1} field`}>
                    {columns.map((f) => <option key={f.name} value={f.name}>{f.name}</option>)}
                  </select>
                  <select className={CONTROL_INLINE} value={c.op} onChange={(e) => setConditions(conditions.map((x, j) => (j === i ? { ...x, op: e.target.value } : x)))} aria-label={`Condition ${i + 1} operator`}>
                    {OPERATORS.map((o) => <option key={o.op} value={o.op}>{o.label}</option>)}
                  </select>
                  {OPERATORS.find((o) => o.op === c.op)?.needsValue && (
                    <input className={CONTROL_INLINE} value={c.value} onChange={(e) => setConditions(conditions.map((x, j) => (j === i ? { ...x, value: e.target.value } : x)))} placeholder={c.op === "in" ? "a, b, c" : "value"} aria-label={`Condition ${i + 1} value`} />
                  )}
                  <Button kind="ghost" onClick={() => setConditions(conditions.filter((_, j) => j !== i))}>Remove</Button>
                </span>
              ))}
              <button type="button" className="px-2 py-1 rounded border border-dashed border-border text-xs text-text-dim hover:text-text" onClick={() => setConditions([...conditions, { field: columns[0]?.name || "", op: "eq", value: "" }])}>
                {conditions.length ? "+ and" : "+ Condition"}
              </button>
            </Line>
            {mode === "group" && (
              <>
                <Line label="Group by">
                  {columns.map((f) => (
                    <label key={f.name} className={`inline-flex items-center gap-1 px-2 py-1 rounded border text-xs cursor-pointer ${groupBy.includes(f.name) ? "border-accent text-text" : "border-border text-text-dim"}`}>
                      <input type="checkbox" checked={groupBy.includes(f.name)} onChange={(e) => setGroupBy(e.target.checked ? [...groupBy, f.name] : groupBy.filter((g) => g !== f.name))} />
                      {f.name}
                    </label>
                  ))}
                </Line>
                <Line label="Metrics">
                  {metrics.map((m, i) => (
                    <span key={i} className="inline-flex items-center gap-1.5">
                      <select className={CONTROL_INLINE} value={m.op} onChange={(e) => setMetrics(metrics.map((x, j) => (j === i ? { ...x, op: e.target.value, name: x.name === x.op || !x.name ? e.target.value : x.name } : x)))} aria-label={`Metric ${i + 1} operation`}>
                        {METRIC_OPS.map((o) => <option key={o} value={o}>{o}</option>)}
                      </select>
                      {m.op !== "count" && (
                        <select className={CONTROL_INLINE} value={m.field} onChange={(e) => setMetrics(metrics.map((x, j) => (j === i ? { ...x, field: e.target.value } : x)))} aria-label={`Metric ${i + 1} field`}>
                          <option value="">field…</option>
                          {columns.map((f) => <option key={f.name} value={f.name}>{f.name}</option>)}
                        </select>
                      )}
                      <span className="text-xs text-text-dim">as</span>
                      <input className={CONTROL_INLINE} value={m.name} onChange={(e) => setMetrics(metrics.map((x, j) => (j === i ? { ...x, name: e.target.value } : x)))} aria-label={`Metric ${i + 1} name`} style={{ width: 110 }} />
                      {metrics.length > 1 && <Button kind="ghost" onClick={() => setMetrics(metrics.filter((_, j) => j !== i))}>Remove</Button>}
                    </span>
                  ))}
                  <button type="button" className="px-2 py-1 rounded border border-dashed border-border text-xs text-text-dim hover:text-text" onClick={() => setMetrics([...metrics, { name: "total", op: "sum", field: "" }])}>+ Metric</button>
                </Line>
              </>
            )}
            <Line label="Order by">
              <select className={CONTROL_INLINE} value={orderField} onChange={(e) => setOrderField(e.target.value)} aria-label="Order by">
                <option value="">{mode === "group" ? "group keys" : "primary key"}</option>
                {(mode === "group" ? [...groupBy, ...metricNames] : columns.map((f) => f.name)).map((f) => <option key={f} value={f}>{f}</option>)}
              </select>
              {orderField && <Segmented label="Direction" value={direction} onChange={setDirection} options={[{ id: "asc", label: "Asc" }, { id: "desc", label: "Desc" }]} />}
              <span className="text-xs text-text-dim ml-3">Limit</span>
              <select className={CONTROL_INLINE} value={limit} onChange={(e) => setLimit(Number(e.target.value))} aria-label="Limit">
                {[10, 50, 100, 500, 1000].map((n) => <option key={n} value={n}>{n}</option>)}
              </select>
            </Line>
          </>
        ) : (
          <>
            <div className="flex items-center gap-2">
              <span className="text-xs text-text-dim">Operation</span>
              <Segmented label="Operation" value={jsonOp} onChange={setJsonOp} options={[{ id: "find", label: "find" }, { id: "count", label: "count" }, { id: "aggregate", label: "aggregate" }]} />
              <span className="text-xs text-text-dim">database is added for you, and collection when the body has no pipeline</span>
            </div>
            <textarea className="w-full bg-bg-input border border-border rounded px-3 py-2 text-xs text-text font-mono" style={{ height: 256 }} value={json} onChange={(e) => setJson(e.target.value)} spellCheck={false} aria-label="Query JSON" placeholder={`{ "collection": "${collection.name}", "where": { "field": "status", "op": "eq", "value": "paid" } }`} />
          </>
        )}
        <div className="flex items-center gap-2 pt-1">
          <Button kind="primary" busy={busy} onClick={() => void run()}>Run</Button>
          <CopyButton text={toolCall()} label="Copy as tool call" />
        </div>
      </section>

      {error && <Notice kind="error">{error}</Notice>}

      {outcome && (
        <section className="bg-bg-card border border-border rounded-lg min-w-0 overflow-hidden">
          <header className="flex flex-wrap items-center gap-2 px-4 py-2.5 border-b border-border text-xs">
            <span className="text-sm font-semibold">Result</span>
            <span className="text-text-dim tabular-nums">
              {fmtCount(outcome.rows.length)} {outcome.op === "aggregate" ? "groups" : "rows"}
              {outcome.total !== undefined ? ` of ${fmtCount(outcome.total)}` : ""}
              {outcome.truncated ? " (more not shown)" : ""} · {fmtMs(outcome.ms)}
            </span>
            {outcome.plan && (outcome.plan.indexed
              ? <Tag kind="indexed">index {outcome.plan.index || ""}</Tag>
              : outcome.filtered
                ? <Tag kind="scan" title="No index serves this filter; every record is read. Add one from the Indexes view.">full scan</Tag>
                : <Tag title="No filter: records are read in primary key order">no filter</Tag>)}
            {outcome.plan?.sort && <Tag kind="sort">sorted in memory</Tag>}
          </header>
          {outcome.rows.length === 0 ? <Empty>No rows.</Empty> : (
            <div className="overflow-auto" style={{ maxHeight: 480 }}>
              <table className="w-full text-sm">
                <thead className="sticky top-0 bg-bg-card border-b border-border">
                  <tr>{resultColumns.map((c) => <th key={c} className="px-3 py-2 text-left font-medium text-text-dim whitespace-nowrap">{c}</th>)}</tr>
                </thead>
                <tbody>
                  {outcome.rows.map((r, i) => (
                    <tr key={i} className="border-b border-border">
                      {resultColumns.map((c) => {
                        const v = r[c];
                        return (
                          <td key={c} className={`px-3 py-1.5 whitespace-nowrap truncate ${numeric(c, v) ? "text-right tabular-nums" : ""} ${v === null ? "text-text-dim italic text-xs" : ""}`} style={{ maxWidth: 280 }} title={typeof v === "object" ? JSON.stringify(v) : String(v)}>
                            {outcome.counts.includes(c) ? fmtCount(v as string) : cellText(v)}
                          </td>
                        );
                      })}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}
    </div>
  );
}

function Line({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <span className="text-xs text-text-dim w-20 shrink-0">{label}</span>
      {children}
    </div>
  );
}
