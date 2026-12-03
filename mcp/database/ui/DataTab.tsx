// Data tab: a rail of databases and their collections, and for the chosen
// collection four views: Records, Query, Indexes and Schema.

import { useEffect, useMemo, useState } from "react";
import type { DataView, Nav } from "./DatabasePanel";
import { CreateCollectionDialog } from "./CreateDialogs";
import { IndexesView } from "./IndexesView";
import { fmtBytes, fmtCount, plural, useApi, useLoad } from "./lib";
import type { Collection, Database, DatabaseStats } from "./lib";
import { Button, CONTROL, Empty, Notice, Segmented, Tag } from "./parts";
import { QueryView } from "./QueryView";
import { RecordsView } from "./RecordsView";
import { SchemaView } from "./SchemaView";

const VIEWS: Array<{ id: DataView; label: string }> = [
  { id: "records", label: "Records" },
  { id: "query", label: "Query" },
  { id: "indexes", label: "Indexes" },
  { id: "schema", label: "Schema" },
];

export function DataTab({ databases, loading, nav, go, onCreateDatabase, onDatabasesChanged }: {
  databases: Database[];
  loading: boolean;
  nav: Nav;
  go: (n: Nav) => void;
  onCreateDatabase: () => void;
  onDatabasesChanged: () => void;
}) {
  const api = useApi();
  const database = nav.database && databases.some((d) => d.name === nav.database) ? nav.database : databases[0]?.name || "";
  const db = databases.find((d) => d.name === database);
  const [filter, setFilter] = useState("");
  const [creating, setCreating] = useState(false);

  const collections = useLoad(
    () => (database ? api.call<Collection[]>("collections_list", { database }) : Promise.resolve([] as Collection[])),
    [api, database],
  );
  const stats = useLoad(
    () => (database ? api.call<DatabaseStats>("collection_stats", { database }) : Promise.resolve(null)),
    [api, database],
  );
  const list = collections.data || [];
  const collection = nav.collection && list.some((c) => c.name === nav.collection) ? nav.collection : list[0]?.name || "";
  const selected = list.find((c) => c.name === collection);
  const view: DataView = nav.view || "records";
  const counts = useMemo(() => {
    const out: Record<string, string> = {};
    for (const c of stats.data?.collections || []) out[c.name] = c.records === null ? "?" : fmtCount(c.records);
    return out;
  }, [stats.data]);

  useEffect(() => { setFilter(""); }, [database]);

  const visible = list.filter((c) => !filter || c.name.includes(filter.toLowerCase()));
  const reloadSchema = () => { collections.reload(); stats.reload(); };

  if (!loading && databases.length === 0) {
    return (
      <div className="p-5">
        <Empty>
          <div className="space-y-3">
            <p>No databases in this project yet.</p>
            <Button kind="primary" onClick={onCreateDatabase}>New database</Button>
          </div>
        </Empty>
      </div>
    );
  }

  return (
    <div className="flex-1 min-h-0 flex">
      <aside className="w-64 shrink-0 border-r border-border flex flex-col min-h-0 bg-bg-card">
        <div className="p-3 border-b border-border space-y-2">
          <select className={CONTROL} value={database} onChange={(e) => go({ ...nav, tab: "data", database: e.target.value, collection: undefined })} aria-label="Database">
            {databases.map((d) => <option key={d.id} value={d.name}>{d.name}</option>)}
          </select>
          {db && (
            <div className="flex items-center gap-1.5 flex-wrap text-xs text-text-dim">
              <Tag kind={db.adapter === "aptevadb" ? "aptevadb" : undefined}>{db.adapter}</Tag>
              {db.engine && <Tag>{db.engine}</Tag>}
              {db.moving && <Tag kind="moving">moving</Tag>}
              <span className="ml-auto tabular-nums">{fmtBytes(stats.data?.bytes)}</span>
            </div>
          )}
          <input className={CONTROL} value={filter} onChange={(e) => setFilter(e.target.value)} placeholder={`Filter ${list.length} collections`} aria-label="Filter collections" />
        </div>
        <div className="flex-1 min-h-0 overflow-y-auto p-2">
          {collections.loading && !collections.data && <Empty>Loading...</Empty>}
          {collections.error && <Notice kind="error">{collections.error}</Notice>}
          {visible.map((c) => (
            <button
              key={c.name}
              type="button"
              onClick={() => go({ ...nav, tab: "data", database, collection: c.name })}
              className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded text-left text-sm ${c.name === collection ? "bg-bg-hover text-text" : "text-text-dim hover:bg-bg-hover hover:text-text"}`}
              title={c.name}
            >
              <span className="flex-1 min-w-0 truncate font-mono text-xs">{c.name}</span>
              {c.computedCollection ? <Tag>computed</Tag> : null}
              <span className="text-xs tabular-nums text-text-dim">{counts[c.name] ?? ""}</span>
            </button>
          ))}
          {!collections.loading && list.length > 0 && visible.length === 0 && <Empty>No collection matches.</Empty>}
          {!collections.loading && list.length === 0 && database && <Empty>No collections yet.</Empty>}
        </div>
        <div className="p-3 border-t border-border">
          <Button onClick={() => setCreating(true)} disabled={!database}>New collection</Button>
        </div>
      </aside>

      <section className="flex-1 min-w-0 min-h-0 flex flex-col">
        {!selected ? (
          <div className="p-5">
            <Empty>
              {database ? (
                <div className="space-y-3">
                  <p>{database} has no collections yet.</p>
                  <Button kind="primary" onClick={() => setCreating(true)}>New collection</Button>
                </div>
              ) : "Choose a database."}
            </Empty>
          </div>
        ) : (
          <>
            <div className="flex flex-wrap items-center gap-2 px-5 py-3 border-b border-border">
              <h2 className="text-base font-semibold font-mono mr-1 min-w-0 truncate">{selected.name}</h2>
              <span className="text-xs text-text-dim">
                {counts[selected.name] !== undefined ? `${counts[selected.name]} records · ` : ""}
                {plural(selected.fields.length, "field")} · {plural(selected.indexes.length, "index", "indexes")}
              </span>
              {selected.computedCollection ? <Tag title="Maintained from its source; read-only">computed</Tag> : null}
              {selected.computedBuild && (selected.computedBuild.state || selected.computedBuild.status) && (selected.computedBuild.state || selected.computedBuild.status) !== "ready"
                ? <Tag kind="building">{selected.computedBuild.state || selected.computedBuild.status}</Tag> : null}
              <div className="ml-auto">
                <Segmented label="Collection views" value={view} onChange={(v) => go({ ...nav, tab: "data", database, collection: selected.name, view: v })} options={VIEWS} />
              </div>
            </div>
            <div className="flex-1 min-h-0 flex flex-col">
              {view === "records" && <RecordsView key={`${database}/${selected.name}`} database={database} db={db} collection={selected} onChanged={stats.reload} />}
              {view === "query" && <QueryView key={`${database}/${selected.name}`} database={database} collection={selected} />}
              {view === "indexes" && <IndexesView database={database} collection={selected} onChanged={reloadSchema} />}
              {view === "schema" && <SchemaView database={database} collection={selected} stats={stats.data?.collections.find((c) => c.name === selected.name)} onDropped={() => { reloadSchema(); go({ ...nav, collection: undefined }); }} />}
            </div>
          </>
        )}
      </section>

      {creating && database && (
        <CreateCollectionDialog
          database={database}
          onClose={() => setCreating(false)}
          onCreated={(name) => { setCreating(false); reloadSchema(); onDatabasesChanged(); go({ ...nav, tab: "data", database, collection: name, view: "records" }); }}
        />
      )}
    </div>
  );
}
