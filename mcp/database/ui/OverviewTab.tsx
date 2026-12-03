// Overview tab: the project's databases at a glance, what needs attention,
// and one card per database with its size and largest collections.

import { useState } from "react";
import type { Nav } from "./DatabasePanel";
import { countNumber, fmtAgo, fmtBytes, fmtCount, fmtMs, plural, useApi, useLoad } from "./lib";
import type { BackupList, Database, SlowList } from "./lib";
import { AUTO_METRICS, Bar, Button, Card, Empty, Metric, SortHead, Tag } from "./parts";
import { useAllStats } from "./stats";

type SortKey = "name" | "collections" | "records" | "bytes";

interface Attention { kind: "warn" | "error" | "info"; text: string; action?: { label: string; nav: Nav } }

export function OverviewTab({ databases, loading, backups, go, onCreate }: {
  databases: Database[];
  loading: boolean;
  backups: BackupList | null;
  go: (n: Nav) => void;
  onCreate: () => void;
}) {
  const api = useApi();
  const stats = useAllStats(api, databases);
  const [sort, setSort] = useState<{ key: SortKey; dir: "asc" | "desc" }>({ key: "bytes", dir: "desc" });
  const slow = useLoad(() => api.call<SlowList>("slow_queries_list", { limit: 300 }), [api]);

  if (!loading && databases.length === 0) {
    return (
      <div className="p-5">
        <Empty>
          <div className="space-y-3">
            <p>No databases in this project yet. Apps and agents create them as they need, or you can make one here.</p>
            <Button kind="primary" onClick={onCreate}>New database</Button>
          </div>
        </Empty>
      </div>
    );
  }

  const all = Object.values(stats.byName);
  const collections = all.reduce((n, s) => n + s.collections.length, 0);
  const records = all.reduce((n, s) => n + s.collections.reduce((m, c) => m + countNumber(c.records), 0), 0);
  const bytes = all.reduce((n, s) => n + (s.bytes || 0), 0);
  const counting = stats.pending > 0;
  const lastBackup = backups?.backups.find((b) => b.state === "done");
  const latest = backups?.backups[0];
  const dayAgo = Date.now() - 24 * 3600 * 1000;
  const recentSlow = (slow.data?.entries || []).filter((e) => Date.parse(e.at) >= dayAgo);
  const scans = recentSlow.filter((e) => e.plan && !e.plan.indexed && e.where?.length);
  const maxBytes = Math.max(1, ...all.map((s) => s.bytes || 0));

  const attention: Attention[] = [];
  for (const d of databases) if (d.moving) attention.push({ kind: "info", text: `${d.name} is moving to another engine and is unavailable until it finishes.`, action: { label: "Open settings", nav: { tab: "settings", database: d.name } } });
  if (latest?.state === "failed") attention.push({ kind: "error", text: `The last backup failed: ${latest.error || "no reason given"}.`, action: { label: "Open backups", nav: { tab: "backups" } } });
  if (!lastBackup && databases.length) attention.push({ kind: "warn", text: "No backup yet.", action: { label: "Open backups", nav: { tab: "backups" } } });
  else if (lastBackup && Date.parse(lastBackup.finished || lastBackup.started) < Date.now() - 7 * 24 * 3600 * 1000) attention.push({ kind: "warn", text: `The last backup is ${fmtAgo(lastBackup.finished || lastBackup.started)}.`, action: { label: "Open backups", nav: { tab: "backups" } } });
  if (scans.length) attention.push({ kind: "warn", text: `${plural(scans.length, "slow query", "slow queries")} in the last day read every record of a collection.`, action: { label: "Open performance", nav: { tab: "performance" } } });
  for (const [name, err] of Object.entries(stats.errors)) attention.push({ kind: "error", text: `${name}: ${err}` });

  const rows = databases.map((d) => {
    const st = stats.byName[d.name];
    const largest = st ? [...st.collections].sort((a, b) => countNumber(b.records) - countNumber(a.records))[0] : undefined;
    return {
      id: d.id, name: d.name, adapter: d.adapter, engine: d.engine, moving: !!d.moving, error: stats.errors[d.name] || "",
      measured: !!st,
      collections: st?.collections.length || 0,
      records: st ? st.collections.reduce((n, c) => n + countNumber(c.records), 0) : 0,
      uncounted: st ? st.collections.filter((c) => c.records === null).length : 0,
      bytes: st?.bytes || 0,
      largest: largest && countNumber(largest.records) > 0 ? { name: largest.name, records: countNumber(largest.records) } : null,
    };
  });
  const dir = sort.dir === "asc" ? 1 : -1;
  rows.sort((a, b) => sort.key === "name" ? dir * a.name.localeCompare(b.name) : dir * (a[sort.key] - b[sort.key]));
  function head(key: SortKey, label: string, right = true) {
    return <SortHead label={label} right={right} active={sort.key === key} direction={sort.dir} onClick={() => setSort((x) => ({ key, dir: x.key === key && x.dir === "desc" ? "asc" : "desc" }))} />;
  }

  return (
    <div className="p-5 space-y-5">
      <div style={AUTO_METRICS}>
        <Metric label="Databases" value={databases.length} sub={`${databases.filter((d) => d.adapter === "aptevadb").length} AptevaDB`} />
        <Metric label="Collections" value={counting && !all.length ? "…" : fmtCount(collections)} />
        <Metric label="Records" value={counting && !all.length ? "…" : fmtCount(records)} sub={counting ? "counting..." : undefined} />
        <Metric label="Size on disk" value={counting && !all.length ? "…" : fmtBytes(bytes)} />
        <Metric label="Last backup" value={lastBackup ? fmtAgo(lastBackup.finished || lastBackup.started) : "never"} warn={!lastBackup} onClick={() => go({ tab: "backups" })} />
        <Metric label="Slow queries, 24 h" value={slow.data ? recentSlow.length : "…"} sub={slow.data ? `over ${fmtMs(slow.data.thresholdMs)}` : undefined} warn={scans.length > 0} onClick={() => go({ tab: "performance" })} />
      </div>

      {attention.length > 0 && (
        <Card title="Needs attention" padded={false}>
          <ul className="divide-y divide-border">
            {attention.map((a, i) => (
              <li key={i} className="flex items-center gap-3 px-4 py-2.5 text-sm">
                <Tag kind={a.kind === "info" ? "accent" : a.kind}>{a.kind === "error" ? "error" : a.kind === "warn" ? "check" : "note"}</Tag>
                <span className="flex-1 min-w-0">{a.text}</span>
                {a.action && <Button kind="ghost" onClick={() => go(a.action!.nav)}>{a.action.label}</Button>}
              </li>
            ))}
          </ul>
        </Card>
      )}

      <Card title={`Databases · ${databases.length}`} padded={false}>
        <div className="overflow-x-auto">
          <table className="w-full text-sm">
            <thead className="border-b border-border">
              <tr className="text-xs">
                {head("name", "Database", false)}
                <th className="px-3 py-2 text-left font-medium text-text-dim">Adapter</th>
                {head("collections", "Collections")}
                {head("records", "Records")}
                {head("bytes", "Size")}
                <th className="px-3 py-2" style={{ width: "16%" }} />
                <th className="px-3 py-2 text-left font-medium text-text-dim">Largest collection</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.id} className="border-b border-border hover:bg-bg-hover cursor-pointer" onClick={() => go({ tab: "data", database: r.name })}>
                  <td className="px-3 py-2 font-mono text-xs">
                    {r.name}
                    {r.moving && <span className="ml-2"><Tag kind="moving">moving</Tag></span>}
                    {r.error && <div className="text-xs text-red mt-1 font-sans">{r.error}</div>}
                  </td>
                  <td className="px-3 py-2 whitespace-nowrap">
                    <span className="inline-flex gap-1"><Tag kind={r.adapter === "aptevadb" ? "aptevadb" : undefined}>{r.adapter}</Tag>{r.engine && r.engine !== "local" && <Tag>{r.engine}</Tag>}</span>
                  </td>
                  <td className="px-3 py-2 text-right tabular-nums">{r.measured ? fmtCount(r.collections) : "…"}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{r.measured ? fmtCount(r.records) : "…"}{r.uncounted > 0 && <span className="text-warn" title={`${plural(r.uncounted, "collection")} took too long to count`}> +?</span>}</td>
                  <td className="px-3 py-2 text-right tabular-nums whitespace-nowrap">{r.measured ? fmtBytes(r.bytes) : "…"}</td>
                  <td className="px-3 py-2"><Bar value={r.bytes / maxBytes} /></td>
                  <td className="px-3 py-2 font-mono text-xs text-text-dim whitespace-nowrap">{r.largest ? <>{r.largest.name} <span className="tabular-nums">{fmtCount(r.largest.records)}</span></> : r.measured ? "—" : ""}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </Card>
    </div>
  );
}
