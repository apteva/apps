// Overview tab: the project's databases at a glance, what needs attention,
// and one card per database with its size and largest collections.

import type { Nav } from "./DatabasePanel";
import { countNumber, fmtAgo, fmtBytes, fmtCount, fmtMs, plural, useApi, useLoad } from "./lib";
import type { BackupList, Database, SlowList } from "./lib";
import { AUTO_CARDS, AUTO_METRICS, Bar, Button, Card, Empty, Metric, Tag } from "./parts";
import { useAllStats } from "./stats";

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
  for (const s of all) {
    const failed = s.collections.filter((c) => c.records === null).length;
    if (failed) attention.push({ kind: "info", text: `${s.database}: ${plural(failed, "collection")} took too long to count.`, action: { label: "Open data", nav: { tab: "data", database: s.database } } });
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

      <div style={AUTO_CARDS}>
        {databases.map((d) => {
          const s = stats.byName[d.name];
          const top = s ? [...s.collections].sort((a, b) => countNumber(b.records) - countNumber(a.records)).slice(0, 4) : [];
          const recs = s ? s.collections.reduce((n, c) => n + countNumber(c.records), 0) : 0;
          return (
            <button key={d.id} type="button" onClick={() => go({ tab: "data", database: d.name })} className="flex flex-col justify-start text-left bg-bg-card border border-border rounded-lg p-4 hover:bg-bg-hover min-w-0">
              <div className="flex items-center gap-2">
                <span className="font-mono text-sm font-semibold truncate flex-1 min-w-0">{d.name}</span>
                <Tag kind={d.adapter === "aptevadb" ? "aptevadb" : undefined}>{d.adapter}</Tag>
                {d.engine && d.engine !== "local" && <Tag>{d.engine}</Tag>}
                {d.moving && <Tag kind="moving">moving</Tag>}
              </div>
              <div className="flex items-baseline gap-3 mt-3 text-xs text-text-dim">
                <span className="text-lg font-semibold text-text tabular-nums">{s ? fmtBytes(s.bytes) : "…"}</span>
                {s && <span>{plural(s.collections.length, "collection")} · {fmtCount(recs)} records</span>}
              </div>
              <div className="mt-2"><Bar value={s?.bytes ? s.bytes / maxBytes : 0} /></div>
              {stats.errors[d.name] && <div className="text-xs text-red mt-2">{stats.errors[d.name]}</div>}
              {top.length > 0 && (
                <ul className="mt-3 space-y-1">
                  {top.map((c) => (
                    <li key={c.name} className="flex text-xs gap-2">
                      <span className="font-mono truncate flex-1 min-w-0 text-text-dim">{c.name}</span>
                      <span className="tabular-nums">{c.records === null ? "?" : fmtCount(c.records)}</span>
                    </li>
                  ))}
                </ul>
              )}
              {s && s.collections.length === 0 && <div className="text-xs text-text-dim mt-3">No collections yet.</div>}
            </button>
          );
        })}
      </div>
    </div>
  );
}
