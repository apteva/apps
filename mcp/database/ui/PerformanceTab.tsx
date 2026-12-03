// Performance tab: the slow-query log, every collection compared by size, and
// the split of disk space between databases.

import { useMemo, useState } from "react";
import type { Nav } from "./DatabasePanel";
import { countNumber, fmtAgo, fmtBytes, fmtCount, fmtMs, fmtTime, plural, useApi, useLoad } from "./lib";
import type { Database, SlowEntry, SlowList } from "./lib";
import { AUTO_METRICS, Bar, Button, Card, CONTROL_INLINE, Empty, Metric, Notice, Segmented, SortHead, Tag } from "./parts";
import { useAllStats } from "./stats";

type Order = "newest" | "slowest";
type CompareKey = "name" | "records" | "bytes" | "avg" | "indexes" | "fields" | "slow";

function shape(e: SlowEntry): string {
  const parts: string[] = [];
  if (e.where?.length) parts.push(`where ${e.where.join(" and ")}`);
  if (e.groupBy?.length) parts.push(`group by ${e.groupBy.join(", ")}`);
  if (e.orderBy?.length) parts.push(`order by ${e.orderBy.join(", ")}`);
  if (e.joins) parts.push(plural(e.joins, "join"));
  if (e.pipeline) parts.push("pipeline");
  if (e.limit) parts.push(`limit ${e.limit}`);
  return parts.join(" · ") || "all records";
}

function PlanTag({ e }: { e: SlowEntry }) {
  if (e.failed) return <Tag kind="error">failed</Tag>;
  if (e.forwarded) return <Tag>engine</Tag>;
  if (!e.plan) return <Tag>no plan</Tag>;
  if (!e.where?.length && !e.plan.indexed) return <Tag title="No filter: every record is read by design">all records</Tag>;
  if (e.plan.indexed) return <Tag kind="indexed" title={e.plan.steps?.join("\n")}>{e.plan.index ? `index ${e.plan.index}` : "indexed"}</Tag>;
  return <Tag kind="scan" title={e.plan.steps?.join("\n")}>full scan</Tag>;
}

export function PerformanceTab({ databases, database, go }: { databases: Database[]; database?: string; go: (n: Nav) => void }) {
  const api = useApi();
  const slow = useLoad(() => api.call<SlowList>("slow_queries_list", { limit: 300 }), [api]);
  const [tick, setTick] = useState(0);
  const stats = useAllStats(api, databases, tick);
  const [order, setOrder] = useState<Order>("newest");
  const [dbFilter, setDbFilter] = useState(database || "");
  const [scansOnly, setScansOnly] = useState(false);
  const [confirmClear, setConfirmClear] = useState(false);
  const [error, setError] = useState("");
  const [sort, setSort] = useState<{ key: CompareKey; dir: "asc" | "desc" }>({ key: "bytes", dir: "desc" });

  // The database filter applies to the whole tab: slow queries, the numbers
  // above them and the collections compared.
  const entries = (slow.data?.entries || []).filter((e) => !dbFilter || e.database === dbFilter);
  const shown = useMemo(() => {
    const list = entries.filter((e) => !scansOnly || (e.plan && !e.plan.indexed && !!e.where?.length));
    return order === "slowest" ? [...list].sort((a, b) => b.totalMs - a.totalMs) : list;
  }, [entries, scansOnly, order]);
  const scans = entries.filter((e) => e.plan && !e.plan.indexed && e.where?.length).length;
  const slowest = entries.reduce((m, e) => Math.max(m, e.totalMs), 0);
  const waited = entries.filter((e) => e.waitMs > e.totalMs / 2).length;

  const slowByCollection = useMemo(() => {
    const out: Record<string, number> = {};
    for (const e of entries) if (e.collection) out[`${e.database}.${e.collection}`] = (out[`${e.database}.${e.collection}`] || 0) + 1;
    return out;
  }, [entries]);

  const rows = useMemo(() => {
    const list = Object.values(stats.byName).filter((s) => !dbFilter || s.database === dbFilter).flatMap((s) => s.collections.map((c) => ({
      database: s.database,
      name: c.name,
      records: countNumber(c.records),
      counted: c.records !== null,
      bytes: c.estimatedBytes || 0,
      avg: c.avgRecordBytes || 0,
      indexes: c.indexes,
      fields: c.fields,
      computed: !!c.computed,
      slow: slowByCollection[`${s.database}.${c.name}`] || 0,
    })));
    const dir = sort.dir === "asc" ? 1 : -1;
    return list.sort((a, b) => {
      if (sort.key === "name") return dir * `${a.database}.${a.name}`.localeCompare(`${b.database}.${b.name}`);
      return dir * ((a[sort.key] as number) - (b[sort.key] as number));
    });
  }, [stats.byName, slowByCollection, sort, dbFilter]);
  const maxCollection = Math.max(1, ...rows.map((r) => r.bytes));
  const dbSizes = Object.values(stats.byName).map((s) => ({ name: s.database, bytes: s.bytes || 0, collections: s.collections.length })).sort((a, b) => b.bytes - a.bytes);
  const totalBytes = dbSizes.reduce((n, d) => n + d.bytes, 0);
  const shownBytes = dbFilter ? (dbSizes.find((d) => d.name === dbFilter)?.bytes || 0) : totalBytes;

  function head(key: CompareKey, label: string, right = true) {
    return <SortHead label={label} right={right} active={sort.key === key} direction={sort.dir} onClick={() => setSort((s) => ({ key, dir: s.key === key && s.dir === "desc" ? "asc" : "desc" }))} />;
  }

  async function clear() {
    setError("");
    try { await api.call("slow_queries_clear"); setConfirmClear(false); slow.reload(); } catch (e) { setError((e as Error).message); }
  }

  return (
    <div>
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-5 py-3 border-b border-border">
      <label className="inline-flex items-center gap-2 text-sm">
        <span className="text-text-dim">Database</span>
        <select className={`${CONTROL_INLINE} font-mono text-sm`} value={dbFilter} onChange={(e) => setDbFilter(e.target.value)} aria-label="Filter by database" style={{ minWidth: 260 }}>
          <option value="">All databases</option>
          {databases.map((d) => <option key={d.id} value={d.name}>{d.name}</option>)}
        </select>
      </label>
      <span className="text-xs text-text-dim">{dbFilter ? "Slow queries and collections of this database only" : "Every database in the project"}</span>
    </div>
    <div className="p-5 space-y-5">
      <div style={AUTO_METRICS}>
        <Metric label="Slow queries kept" value={slow.data ? fmtCount(dbFilter ? entries.length : slow.data.total) : "…"} sub={slow.data ? `over ${fmtMs(slow.data.thresholdMs)}, last ${slow.data.kept}` : undefined} />
        <Metric label="Slowest" value={entries.length ? fmtMs(slowest) : "—"} />
        <Metric label="Full scans" value={slow.data ? scans : "…"} warn={scans > 0} sub="read every record" />
        <Metric label="Mostly waiting" value={slow.data ? waited : "…"} sub="queued behind other work" />
        <Metric label="Data on disk" value={stats.pending && !dbSizes.length ? "…" : fmtBytes(shownBytes)} sub={dbFilter ? `of ${fmtBytes(totalBytes)} in ${plural(databases.length, "database")}` : plural(databases.length, "database")} />
      </div>

      {error && <Notice kind="error" onClose={() => setError("")}>{error}</Notice>}

      <Card
        title="Slow queries"
        padded={false}
        actions={
          <span className="inline-flex items-center gap-2 flex-wrap">
            <label className="inline-flex items-center gap-1.5 text-xs text-text-dim">
              <input type="checkbox" checked={scansOnly} onChange={(e) => setScansOnly(e.target.checked)} /> Full scans only
            </label>
            <Segmented label="Order" value={order} onChange={setOrder} options={[{ id: "newest", label: "Newest" }, { id: "slowest", label: "Slowest" }]} />
            <Button onClick={slow.reload}>Refresh</Button>
            {confirmClear
              ? <><Button kind="danger" onClick={() => void clear()}>Clear log</Button><Button kind="ghost" onClick={() => setConfirmClear(false)}>Keep</Button></>
              : <Button kind="ghost" disabled={!entries.length} onClick={() => setConfirmClear(true)}>Clear</Button>}
          </span>
        }
      >
        {slow.error && <div className="p-4"><Notice kind="error">{slow.error}</Notice></div>}
        {slow.loading && !slow.data ? <Empty>Loading...</Empty> : shown.length === 0 ? (
          <Empty>{entries.length ? "No slow query matches." : `No query took longer than ${fmtMs(slow.data?.thresholdMs || 500)} since the app started.`}</Empty>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-border">
                <tr className="text-text-dim text-xs">
                  <th className="px-4 py-2 text-left font-medium">When</th>
                  <th className="px-4 py-2 text-left font-medium">Query</th>
                  <th className="px-4 py-2 text-left font-medium">Plan</th>
                  <th className="px-4 py-2 text-right font-medium">Rows</th>
                  <th className="px-4 py-2 text-right font-medium">Time</th>
                  <th className="px-4 py-2 text-left font-medium">Caller</th>
                  <th className="px-4 py-2" />
                </tr>
              </thead>
              <tbody>
                {shown.map((e) => (
                  <tr key={e.id} className="border-b border-border align-top">
                    <td className="px-4 py-2.5 whitespace-nowrap text-xs" title={fmtTime(e.at)}>{fmtAgo(e.at)}</td>
                    <td className="px-4 py-2.5 min-w-0">
                      <div className="flex items-center gap-1.5">
                        <Tag>{e.op}</Tag>
                        <span className="font-mono text-xs">{e.database}{e.collection ? `.${e.collection}` : ""}</span>
                      </div>
                      <div className="font-mono text-xs text-text-dim mt-1 break-words">{shape(e)}</div>
                      {e.error && <div className="text-xs text-red mt-1">{e.error}</div>}
                    </td>
                    <td className="px-4 py-2.5"><PlanTag e={e} />{e.plan?.sort && <span className="ml-1"><Tag kind="sort">sorted in memory</Tag></span>}</td>
                    <td className="px-4 py-2.5 text-right tabular-nums">{e.rows !== undefined ? fmtCount(e.rows) : ""}</td>
                    <td className="px-4 py-2.5 text-right whitespace-nowrap tabular-nums">
                      <div className={e.totalMs >= 2000 ? "text-red" : "text-warn"}>{fmtMs(e.totalMs)}</div>
                      {e.waitMs > 0 && <div className="text-xs text-text-dim">waited {fmtMs(e.waitMs)}</div>}
                    </td>
                    <td className="px-4 py-2.5 text-xs text-text-dim whitespace-nowrap">{e.caller}</td>
                    <td className="px-4 py-2.5 text-right">
                      {e.collection && <Button kind="ghost" onClick={() => go({ tab: "data", database: e.database, collection: e.collection, view: "indexes" })}>Indexes</Button>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
      <p className="text-xs text-text-dim">The log keeps each filter's fields and operators, never the values. It lives in memory and empties when the app restarts. Change the threshold with slow_query_ms in the app config.</p>

      <Card title={dbFilter ? <span>Collections in <span className="font-mono">{dbFilter}</span></span> : "Collections compared"} padded={false} actions={<Button onClick={() => setTick((t) => t + 1)}>Recount</Button>}>
        {rows.length === 0 ? <Empty>{stats.pending ? "Counting..." : "No collections yet."}</Empty> : (
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="border-b border-border">
                <tr className="text-xs">
                  {head("name", "Collection", false)}
                  {head("records", "Records")}
                  {head("bytes", "Size, est.")}
                  <th className="px-3 py-2" style={{ width: "18%" }} />
                  {head("avg", "Avg record")}
                  {head("indexes", "Indexes")}
                  {head("fields", "Fields")}
                  {head("slow", "Slow")}
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => (
                  <tr key={`${r.database}.${r.name}`} className="border-b border-border hover:bg-bg-hover cursor-pointer" onClick={() => go({ tab: "data", database: r.database, collection: r.name, view: "records" })}>
                    <td className="px-3 py-2 font-mono text-xs"><span className="text-text-dim">{r.database}.</span>{r.name} {r.computed && <Tag>computed</Tag>}</td>
                    <td className="px-3 py-2 text-right tabular-nums">{r.counted ? fmtCount(r.records) : "?"}</td>
                    <td className="px-3 py-2 text-right tabular-nums whitespace-nowrap">{r.bytes ? `≈${fmtBytes(r.bytes)}` : "—"}</td>
                    <td className="px-3 py-2"><Bar value={r.bytes / maxCollection} /></td>
                    <td className="px-3 py-2 text-right tabular-nums">{r.avg ? fmtBytes(r.avg) : "—"}</td>
                    <td className="px-3 py-2 text-right tabular-nums">{r.indexes}</td>
                    <td className="px-3 py-2 text-right tabular-nums">{r.fields}</td>
                    <td className={`px-3 py-2 text-right tabular-nums ${r.slow ? "text-warn" : "text-text-dim"}`}>{r.slow || ""}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {stats.pending > 0 && rows.length > 0 && <div className="px-4 py-2 text-xs text-text-dim">Counting {plural(stats.pending, "more database")}...</div>}
      </Card>
      <p className="text-xs text-text-dim">Collection size is estimated from a sample of 50 records times the count. It leaves out indexes and storage overhead, so it reads lower than the database's size on disk.</p>

      <Card title="Size by database">
        {dbSizes.length === 0 ? <Empty>{stats.pending ? "Measuring..." : "No databases yet."}</Empty> : (
          <ul className="space-y-3">
            {dbSizes.map((d) => (
              <li key={d.name}>
                <div className="flex text-sm gap-2 mb-1">
                  <button type="button" className={`font-mono text-xs hover:text-accent ${d.name === dbFilter ? "text-accent" : ""}`} onClick={() => setDbFilter(d.name === dbFilter ? "" : d.name)} title="Filter this tab on this database">{d.name}</button>
                  <span className="text-xs text-text-dim">{plural(d.collections, "collection")}</span>
                  <span className="ml-auto tabular-nums text-xs">{fmtBytes(d.bytes)}{totalBytes ? ` · ${Math.round((d.bytes / totalBytes) * 100)}%` : ""}</span>
                </div>
                <Bar value={totalBytes ? d.bytes / totalBytes : 0} />
              </li>
            ))}
          </ul>
        )}
      </Card>
    </div>
    </div>
  );
}
