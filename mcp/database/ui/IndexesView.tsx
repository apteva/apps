// Indexes view: the collection's indexes as a table, with create and drop,
// and the slow queries on this collection that read every record.

import { useState } from "react";
import { CreateIndexDialog } from "./CreateDialogs";
import { fmtAgo, fmtMs, useApi, useLoad } from "./lib";
import type { Collection, SlowList } from "./lib";
import { Button, Card, Empty, Notice, Tag } from "./parts";

export function IndexesView({ database, collection, onChanged }: { database: string; collection: Collection; onChanged: () => void }) {
  const api = useApi();
  const [creating, setCreating] = useState(false);
  const [dropping, setDropping] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const slow = useLoad(() => api.call<SlowList>("slow_queries_list", { database, collection: collection.name, limit: 300 }), [api, database, collection.name]);
  const scans = (slow.data?.entries || []).filter((e) => e.plan && !e.plan.indexed && e.where?.length);
  // Filter shapes that scanned, most frequent first: candidates for an index.
  const shapes = new Map<string, { count: number; worst: number; last: string }>();
  for (const e of scans) {
    const k = (e.where || []).join(" and ") + (e.orderBy?.length ? ` · order ${e.orderBy.join(", ")}` : "");
    const s = shapes.get(k) || { count: 0, worst: 0, last: e.at };
    s.count++; s.worst = Math.max(s.worst, e.totalMs); if (e.at > s.last) s.last = e.at;
    shapes.set(k, s);
  }
  const candidates = [...shapes.entries()].sort((a, b) => b[1].count - a[1].count).slice(0, 5);

  async function drop(name: string) {
    setBusy(true); setError("");
    try {
      await api.call("index_drop", { database, collection: collection.name, name, confirm: true });
      setDropping(""); onChanged();
    } catch (e) { setError((e as Error).message); } finally { setBusy(false); }
  }

  return (
    <div className="flex-1 min-h-0 overflow-y-auto p-5 space-y-4">
      <Card
        title={`Indexes on ${collection.name}`}
        padded={false}
        actions={!collection.computedCollection && <Button kind="primary" onClick={() => setCreating(true)}>New index</Button>}
      >
        <table className="w-full text-sm">
          <thead className="border-b border-border">
            <tr className="text-text-dim text-xs">
              <th className="px-4 py-2 text-left font-medium">Name</th>
              <th className="px-4 py-2 text-left font-medium">Fields</th>
              <th className="px-4 py-2 text-left font-medium">Kind</th>
              <th className="px-4 py-2" />
            </tr>
          </thead>
          <tbody>
            <tr className="border-b border-border">
              <td className="px-4 py-2 font-mono text-xs">primary key</td>
              <td className="px-4 py-2 font-mono text-xs">{collection.primaryKey.join(", ")}</td>
              <td className="px-4 py-2"><Tag kind="ok">unique</Tag></td>
              <td />
            </tr>
            {collection.indexes.map((ix) => (
              <tr key={ix.name} className="border-b border-border">
                <td className="px-4 py-2 font-mono text-xs">{ix.name}</td>
                <td className="px-4 py-2">
                  <span className="inline-flex flex-wrap gap-1">
                    {ix.fields.map((f, i) => (
                      <span key={i} className="px-1.5 py-0.5 rounded bg-bg-hover font-mono text-xs">{f.field} {f.direction === "desc" ? "↓" : "↑"}</span>
                    ))}
                  </span>
                </td>
                <td className="px-4 py-2">{ix.unique ? <Tag kind="ok">unique</Tag> : <Tag>ordered</Tag>}</td>
                <td className="px-4 py-2 text-right whitespace-nowrap">
                  {dropping === ix.name ? (
                    <span className="inline-flex gap-2">
                      <Button kind="danger" busy={busy} onClick={() => void drop(ix.name)}>Drop for good</Button>
                      <Button kind="ghost" onClick={() => setDropping("")}>Keep</Button>
                    </span>
                  ) : !collection.computedCollection && <Button kind="ghost" onClick={() => setDropping(ix.name)}>Drop</Button>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {collection.indexes.length === 0 && <Empty>Only the primary key. Filters on other fields read every record.</Empty>}
      </Card>

      {error && <Notice kind="error">{error}</Notice>}

      <Card title="Slow filters without an index" padded={false}>
        {slow.loading && !slow.data ? <Empty>Loading...</Empty> : candidates.length === 0 ? (
          <Empty>No slow query on {collection.name} read every record{slow.data ? ` (threshold ${fmtMs(slow.data.thresholdMs)})` : ""}.</Empty>
        ) : (
          <ul className="divide-y divide-border">
            {candidates.map(([shape, s]) => (
              <li key={shape} className="flex items-center gap-3 px-4 py-2.5 text-sm">
                <Tag kind="scan">full scan</Tag>
                <span className="font-mono text-xs flex-1 min-w-0 truncate">{shape}</span>
                <span className="text-xs text-text-dim whitespace-nowrap">{s.count}× · worst {fmtMs(s.worst)} · {fmtAgo(s.last)}</span>
              </li>
            ))}
          </ul>
        )}
      </Card>
      <p className="text-xs text-text-dim">An index on the filtered fields, equality fields first and the sorted field last, lets these reads skip the scan.</p>

      {creating && (
        <CreateIndexDialog database={database} collection={collection} onClose={() => setCreating(false)} onCreated={() => { setCreating(false); onChanged(); }} />
      )}
    </div>
  );
}
