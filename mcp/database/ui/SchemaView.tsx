// Schema view: the collection's fields as a table, its size, and dropping it.

import { useState } from "react";
import { columnsOf, fmtBytes, fmtCount, useApi } from "./lib";
import type { Collection, CollectionStats } from "./lib";
import { Button, Card, ConfirmDialog, CopyButton, Notice, Rows, Tag } from "./parts";

const TYPE_KIND: Record<string, string> = { integer: "accent", number: "accent", datetime: "warn", boolean: "ok", json: "" };

export function SchemaView({ database, collection, stats, onDropped }: {
  database: string;
  collection: Collection;
  stats?: CollectionStats;
  onDropped: () => void;
}) {
  const api = useApi();
  const [dropping, setDropping] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const fields = columnsOf(collection);

  return (
    <div className="flex-1 min-h-0 overflow-y-auto p-5 space-y-4">
      <div className="flex flex-wrap gap-4 items-start">
        <div className="flex-1 min-w-0">
          <Card title={`${fields.length} fields`} padded={false} actions={<CopyButton text={JSON.stringify({ collection: collection.name, fields: collection.fields, primaryKey: collection.primaryKey }, null, 2)} label="Copy as JSON" />}>
            <table className="w-full text-sm">
              <thead className="border-b border-border">
                <tr className="text-text-dim text-xs">
                  <th className="px-4 py-2 text-left font-medium">Field</th>
                  <th className="px-4 py-2 text-left font-medium">Type</th>
                  <th className="px-4 py-2 text-left font-medium">Nullable</th>
                  <th className="px-4 py-2 text-left font-medium">Indexed by</th>
                </tr>
              </thead>
              <tbody>
                {fields.map((f) => {
                  const by = collection.indexes.filter((ix) => ix.fields.some((x) => x.field === f.name)).map((ix) => ix.name);
                  const key = collection.primaryKey.includes(f.name);
                  return (
                    <tr key={f.name} className="border-b border-border">
                      <td className="px-4 py-2 font-mono text-xs">{f.name} {key && <Tag kind="accent">key</Tag>}</td>
                      <td className="px-4 py-2"><Tag kind={TYPE_KIND[f.type]}>{f.type}</Tag></td>
                      <td className="px-4 py-2 text-xs text-text-dim">{f.nullable ? "yes" : "no"}</td>
                      <td className="px-4 py-2 font-mono text-xs text-text-dim">{key ? "primary key" : by.join(", ") || "—"}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </Card>
        </div>
        <div className="w-72 shrink-0 space-y-4">
          <Card title="Size">
            <Rows rows={[
              ["Records", stats ? (stats.records === null ? stats.countError || "not counted" : fmtCount(stats.records)) : "…"],
              ["Average record", stats?.avgRecordBytes ? fmtBytes(stats.avgRecordBytes) : "—"],
              ["Data, estimated", stats?.estimatedBytes ? fmtBytes(stats.estimatedBytes) : "—"],
              ["Indexes", String(collection.indexes.length)],
              ["Schema version", collection.version !== undefined ? String(collection.version) : undefined],
            ]} />
            <p className="text-xs text-text-dim mt-3">Data size is estimated from a sample of 50 records times the count; it leaves out index and storage overhead.</p>
          </Card>
          {collection.computedCollection ? (
            <Card title="Computed collection">
              <p className="text-xs text-text-dim">Maintained by Database from its source. Records are read-only.</p>
              <pre className="mt-2 text-xs font-mono whitespace-pre-wrap break-words text-text-dim">{JSON.stringify(collection.computedCollection, null, 2)}</pre>
            </Card>
          ) : null}
          <Card title="Danger zone">
            <p className="text-xs text-text-dim mb-3">Dropping deletes the collection, its records and its indexes. Backups keep their copies.</p>
            <Button kind="danger" onClick={() => setDropping(true)}>Drop collection</Button>
          </Card>
        </div>
      </div>
      {error && <Notice kind="error">{error}</Notice>}
      {dropping && (
        <ConfirmDialog
          title={`Drop ${collection.name}`}
          name={collection.name}
          action="Drop collection"
          busy={busy}
          onClose={() => setDropping(false)}
          onConfirm={() => void (async () => {
            setBusy(true); setError("");
            try {
              await api.call("collection_drop", { database, collection: collection.name, confirm: true });
              setDropping(false); onDropped();
            } catch (e) { setError((e as Error).message); setDropping(false); } finally { setBusy(false); }
          })()}
        >
          <p>This permanently deletes <span className="font-mono text-text">{database}.{collection.name}</span>{stats?.records ? ` and its ${fmtCount(stats.records)} records` : ""}. It cannot be undone except from a backup.</p>
        </ConfirmDialog>
      )}
    </div>
  );
}
