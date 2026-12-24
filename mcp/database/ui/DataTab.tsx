// Data tab: a rail of databases and their collections, and for the chosen
// collection four views: Records, Query, Indexes and Schema.

import { useMemo, useState } from "react";
import type { DataView, Nav } from "./DatabasePanel";
import { CreateCollectionDialog } from "./CreateDialogs";
import { IndexesView } from "./IndexesView";
import { DatabaseBar } from "./DatabaseBar";
import { fmtCount, plural, useApi, useLoad } from "./lib";
import type { Collection, Database, DatabaseStats } from "./lib";
import { Button, CONTROL_INLINE, Empty, Notice, Segmented, Tag } from "./parts";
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
  const [creating, setCreating] = useState(false);

  const collections = useLoad(
    () => (database ? api.call<Collection[]>("collections_list", { database }) : Promise.resolve([] as Collection[])),
    [api, database],
  );
  const stats = useLoad(
    (again) => (database ? api.call<DatabaseStats>("collection_stats", { database, ...(again ? { refresh: true } : {}) }) : Promise.resolve(null)),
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

  const sorted = useMemo(() => [...list].sort((a, b) => a.name.localeCompare(b.name)), [list]);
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
    <div className="flex-1 min-h-0 flex flex-col">
      <DatabaseBar databases={databases} value={database} onChange={(name) => go({ ...nav, tab: "data", database: name, collection: undefined })} bytes={stats.data?.bytes}>
        <label className="inline-flex items-center gap-2 text-sm">
          <span className="text-text-dim">Collection</span>
          <select
            className={`${CONTROL_INLINE} font-mono text-sm`}
            value={collection}
            onChange={(e) => go({ ...nav, tab: "data", database, collection: e.target.value })}
            aria-label="Collection"
            disabled={list.length === 0}
            style={{ minWidth: 240 }}
          >
            {list.length === 0 && <option value="">{collections.loading ? "Loading..." : "No collections"}</option>}
            {sorted.map((c) => (
              <option key={c.name} value={c.name}>{c.name}{counts[c.name] !== undefined ? `  (${counts[c.name]})` : ""}{c.computedCollection ? "  · computed" : ""}</option>
            ))}
          </select>
        </label>
        <span className="text-xs text-text-dim">{list.length ? plural(list.length, "collection") : ""}</span>
        <div className="ml-auto"><Button onClick={() => setCreating(true)} disabled={!database}>New collection</Button></div>
      </DatabaseBar>
      {collections.error && <div className="px-5 pt-3"><Notice kind="error">{collections.error}</Notice></div>}

      <section className="flex-1 min-w-0 min-h-0 flex flex-col">
        {!selected ? (
          <div className="p-5">
            <Empty>
              {collections.loading && !collections.data ? "Loading..." : database ? (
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
