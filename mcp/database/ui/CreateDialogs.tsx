// Dialogs that create databases, collections, indexes and records from forms.
// Each also offers its JSON body, so nothing the tools accept is out of reach.

import { useState } from "react";
import { FIELD_TYPES, NAME_PATTERN, columnsOf, keyOf, savedValue, useApi, useLoad } from "./lib";
import type { ApiError, Collection, Database, Field as FieldDef, Index, Row } from "./lib";
import { Button, CONTROL, Dialog, Field, Notice, Segmented, grid } from "./parts";

function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const run = async (fn: () => Promise<void>) => {
    setBusy(true); setError("");
    try { await fn(); } catch (e) { setError((e as Error).message); } finally { setBusy(false); }
  };
  return { busy, error, run, setError };
}

export function CreateDatabaseDialog({ onClose, onCreated }: { onClose: () => void; onCreated: (name: string) => void }) {
  const api = useApi();
  const [name, setName] = useState("");
  const [adapter, setAdapter] = useState("sqlite");
  const [engine, setEngine] = useState("local");
  const engines = useLoad(() => api.call<{ engines: Array<{ name: string; available: boolean }> }>("engines_list"), [api]);
  const { busy, error, run } = useAction();
  const remote = (engines.data?.engines || []).filter((e) => e.name !== "local");
  return (
    <Dialog
      title="New database"
      onClose={onClose}
      footer={<>
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" busy={busy} disabled={!new RegExp(`^${NAME_PATTERN}$`).test(name)} onClick={() => void run(async () => {
          const d = await api.call<Database>("database_create", { database: name, adapter, ...(engine !== "local" ? { engine } : {}) });
          onCreated(d.name);
        })}>Create database</Button>
      </>}
    >
      <Field label="Name" hint="Lowercase letters, digits and underscores, starting with a letter.">
        <input className={CONTROL} value={name} onChange={(e) => setName(e.target.value.toLowerCase())} placeholder="orders" autoFocus aria-label="Database name" />
      </Field>
      <Field label="Storage engine">
        <select className={CONTROL} value={adapter} onChange={(e) => setAdapter(e.target.value)} aria-label="Adapter">
          <option value="sqlite">SQLite: general purpose, the default</option>
          <option value="pebble">Pebble: fast writes, key ranges</option>
          <option value="aptevadb">AptevaDB: large analytics and realtime</option>
        </select>
      </Field>
      {remote.length > 0 && (
        <Field label="Runs in" hint="An engine component is a separate process that holds the database.">
          <select className={CONTROL} value={engine} onChange={(e) => setEngine(e.target.value)} aria-label="Engine">
            <option value="local">This app</option>
            {remote.map((e) => <option key={e.name} value={e.name} disabled={!e.available}>{e.name}{e.available ? "" : " (unavailable)"}</option>)}
          </select>
        </Field>
      )}
      {error && <Notice kind="error">{error}</Notice>}
    </Dialog>
  );
}

interface FieldRow { name: string; type: string; nullable: boolean }

export function CreateCollectionDialog({ database, onClose, onCreated }: { database: string; onClose: () => void; onCreated: (name: string) => void }) {
  const api = useApi();
  const [name, setName] = useState("");
  const [rows, setRows] = useState<FieldRow[]>([{ name: "name", type: "text", nullable: false }, { name: "created_at", type: "datetime", nullable: true }]);
  const [key, setKey] = useState("");
  const [mode, setMode] = useState<"form" | "json">("form");
  const [json, setJson] = useState("");
  const { busy, error, run, setError } = useAction();
  const body = () => {
    const fields = rows.filter((r) => r.name.trim()).map((r) => ({ name: r.name.trim(), type: r.type, ...(r.nullable ? { nullable: true } : {}) }));
    return { collection: name, fields, ...(key ? { primaryKey: [key] } : {}) };
  };
  const update = (i: number, patch: Partial<FieldRow>) => setRows(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  return (
    <Dialog
      title={`New collection in ${database}`}
      onClose={onClose}
      wide
      footer={<>
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" busy={busy} onClick={() => void run(async () => {
          let args: Row;
          if (mode === "json") {
            try { args = JSON.parse(json); } catch { setError("The JSON body does not parse."); return; }
          } else {
            args = body();
          }
          await api.call("collection_create", { ...args, database });
          onCreated(String(args.collection));
        })}>Create collection</Button>
      </>}
    >
      <div className="flex items-center gap-2">
        <div className="flex-1 min-w-0">
          <Field label="Name">
            <input className={CONTROL} value={name} onChange={(e) => setName(e.target.value.toLowerCase())} placeholder="customers" autoFocus aria-label="Collection name" />
          </Field>
        </div>
        <div className="self-end">
          <Segmented label="Editor" value={mode} onChange={(m) => { if (m === "json") setJson(JSON.stringify(body(), null, 2)); setMode(m); }} options={[{ id: "form", label: "Fields" }, { id: "json", label: "JSON" }]} />
        </div>
      </div>
      {mode === "form" ? (
        <>
          <div className="space-y-2">
            <div style={grid("minmax(0, 2fr) minmax(0, 1.2fr) auto auto", 8)} className="text-xs text-text-dim">
              <span>Field</span><span>Type</span><span>Nullable</span><span />
            </div>
            {rows.map((r, i) => (
              <div key={i} style={grid("minmax(0, 2fr) minmax(0, 1.2fr) auto auto", 8)} className="items-center">
                <input className={CONTROL} value={r.name} onChange={(e) => update(i, { name: e.target.value })} aria-label={`Field ${i + 1} name`} />
                <select className={CONTROL} value={r.type} onChange={(e) => update(i, { type: e.target.value })} aria-label={`Field ${i + 1} type`}>
                  {FIELD_TYPES.map((t) => <option key={t} value={t}>{t}</option>)}
                </select>
                <input type="checkbox" checked={r.nullable} onChange={(e) => update(i, { nullable: e.target.checked })} aria-label={`Field ${i + 1} nullable`} />
                <Button kind="ghost" onClick={() => setRows(rows.filter((_, j) => j !== i))}>Remove</Button>
              </div>
            ))}
            <Button onClick={() => setRows([...rows, { name: "", type: "text", nullable: true }])}>Add field</Button>
          </div>
          <Field label="Primary key" hint="Leave it generated unless records already carry a unique id.">
            <select className={CONTROL} value={key} onChange={(e) => setKey(e.target.value)} aria-label="Primary key">
              <option value="">Generated id</option>
              {rows.filter((r) => r.name.trim() && !r.nullable).map((r) => <option key={r.name} value={r.name.trim()}>{r.name.trim()}</option>)}
            </select>
          </Field>
        </>
      ) : (
        <textarea className={`${CONTROL} font-mono`} style={{ height: 256 }} value={json} onChange={(e) => setJson(e.target.value)} spellCheck={false} aria-label="Collection JSON" />
      )}
      {error && <Notice kind="error">{error}</Notice>}
    </Dialog>
  );
}

export function CreateIndexDialog({ database, collection, onClose, onCreated }: { database: string; collection: Collection; onClose: () => void; onCreated: () => void }) {
  const api = useApi();
  const [name, setName] = useState("");
  const [fields, setFields] = useState<Array<{ field: string; direction: "asc" | "desc" }>>([{ field: collection.fields[0]?.name || "", direction: "asc" }]);
  const [unique, setUnique] = useState(false);
  const { busy, error, run } = useAction();
  const suggested = `by_${fields.map((f) => f.field).filter(Boolean).join("_")}`;
  const index: Index = { name: name || suggested, fields, unique };
  return (
    <Dialog
      title={`New index on ${collection.name}`}
      onClose={onClose}
      footer={<>
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" busy={busy} disabled={!fields.every((f) => f.field)} onClick={() => void run(async () => {
          await api.call("index_create", { database, collection: collection.name, index });
          onCreated();
        })}>Create index</Button>
      </>}
    >
      <Field label="Fields, in order" hint="Put equality filters first and the sort field last; a compound index serves every leading prefix.">
        <div className="space-y-2">
          {fields.map((f, i) => (
            <div key={i} style={grid("minmax(0, 1fr) auto auto", 8)} className="items-center">
              <select className={CONTROL} value={f.field} onChange={(e) => setFields(fields.map((x, j) => (j === i ? { ...x, field: e.target.value } : x)))} aria-label={`Index field ${i + 1}`}>
                {collection.fields.map((c) => <option key={c.name} value={c.name}>{c.name} · {c.type}</option>)}
              </select>
              <Segmented label="Direction" value={f.direction} onChange={(d) => setFields(fields.map((x, j) => (j === i ? { ...x, direction: d } : x)))} options={[{ id: "asc", label: "Asc" }, { id: "desc", label: "Desc" }]} />
              <Button kind="ghost" disabled={fields.length === 1} onClick={() => setFields(fields.filter((_, j) => j !== i))}>Remove</Button>
            </div>
          ))}
          <Button onClick={() => setFields([...fields, { field: collection.fields[0]?.name || "", direction: "asc" }])}>Add field</Button>
        </div>
      </Field>
      <Field label="Name">
        <input className={CONTROL} value={name} placeholder={suggested} onChange={(e) => setName(e.target.value)} aria-label="Index name" />
      </Field>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={unique} onChange={(e) => setUnique(e.target.checked)} />
        Unique: refuse two records with the same values
      </label>
      <Notice>Building reads the whole collection once. On a large collection, create indexes outside busy hours.</Notice>
      {error && <Notice kind="error">{error}</Notice>}
    </Dialog>
  );
}

/** Adds one record from a form generated from the schema, or many from JSON. */
export function RecordDialog({ database, collection, initial, onClose, onSaved }: {
  database: string;
  collection: Collection;
  initial?: Row;
  onClose: () => void;
  onSaved: () => void;
}) {
  const api = useApi();
  const editing = !!initial;
  const columns = columnsOf(collection).filter((f) => !(editing && collection.primaryKey.includes(f.name)));
  const [original] = useState(() => {
    const values: Record<string, string> = {};
    const nulls: Record<string, boolean> = {};
    for (const f of columns) {
      const v = initial?.[f.name];
      const empty = v === null || v === undefined;
      values[f.name] = empty ? "" : f.type === "json" ? JSON.stringify(v) : String(v);
      nulls[f.name] = editing && empty;
    }
    return { values, nulls };
  });
  const [values, setValues] = useState(original.values);
  const [nulls, setNulls] = useState(original.nulls);
  const [mode, setMode] = useState<"form" | "json">("form");
  const [json, setJson] = useState("[\n  {}\n]");
  const { busy, error, run, setError } = useAction();

  // When editing, only what was changed: the other fields may have been
  // written by someone else since this record was loaded.
  const record = (): Row => {
    const out: Row = {};
    for (const f of columns) {
      const raw = values[f.name];
      if (editing && nulls[f.name] === original.nulls[f.name] && (nulls[f.name] || raw === original.values[f.name])) continue;
      if (nulls[f.name]) { out[f.name] = null; continue; }
      if (raw === "" && !editing) continue;
      out[f.name] = savedValue(raw, f);
    }
    return out;
  };

  return (
    <Dialog
      title={editing ? `Edit record in ${collection.name}` : `Add to ${collection.name}`}
      onClose={onClose}
      wide
      footer={<>
        <Button onClick={onClose}>Cancel</Button>
        <Button kind="primary" busy={busy} onClick={() => void run(async () => {
          if (editing) {
            const set = record();
            if (Object.keys(set).length) {
              const version = initial!._version;
              try {
                await api.call("update", { database, collection: collection.name, key: keyOf(collection, initial!), set, ...(version !== undefined ? { ifVersion: Number(version) } : {}) });
              } catch (e) {
                if ((e as ApiError).code !== "version_conflict") throw e;
                throw new Error("Someone else changed or deleted this record after you opened it. Nothing was saved. Close this form, refresh and edit the record again.");
              }
            }
          } else if (mode === "json") {
            let records: unknown;
            try { records = JSON.parse(json); } catch { setError("The JSON does not parse."); return; }
            if (!Array.isArray(records)) records = [records];
            await api.call("insert", { database, collection: collection.name, records });
          } else {
            await api.call("insert", { database, collection: collection.name, records: [record()] });
          }
          onSaved();
        })}>{editing ? "Save changes" : "Add record"}</Button>
      </>}
    >
      {!editing && (
        <Segmented label="Editor" value={mode} onChange={setMode} options={[{ id: "form", label: "Form" }, { id: "json", label: "Import JSON" }]} />
      )}
      {mode === "form" || editing ? (
        <div className="space-y-3">
          {columns.map((f: FieldDef) => (
            <div key={f.name} style={grid("minmax(0, 1fr) auto", 8)} className="items-end">
              <Field label={`${f.name} · ${f.type}${f.nullable ? "" : " · required"}`}>
                {f.type === "boolean" ? (
                  <select className={CONTROL} value={values[f.name]} disabled={nulls[f.name]} onChange={(e) => setValues({ ...values, [f.name]: e.target.value })} aria-label={f.name}>
                    <option value="">—</option><option value="true">true</option><option value="false">false</option>
                  </select>
                ) : f.type === "json" ? (
                  <textarea className={`${CONTROL} font-mono h-20`} value={values[f.name]} disabled={nulls[f.name]} onChange={(e) => setValues({ ...values, [f.name]: e.target.value })} aria-label={f.name} spellCheck={false} />
                ) : (
                  <input
                    className={CONTROL}
                    value={values[f.name]}
                    disabled={nulls[f.name]}
                    placeholder={f.type === "datetime" ? "2026-12-03T09:00:00Z" : f.type === "integer" ? "42" : ""}
                    inputMode={f.type === "integer" || f.type === "number" ? "decimal" : undefined}
                    onChange={(e) => setValues({ ...values, [f.name]: e.target.value })}
                    aria-label={f.name}
                  />
                )}
              </Field>
              {f.nullable ? (
                <label className="flex items-center gap-1 text-xs text-text-dim pb-2">
                  <input type="checkbox" checked={!!nulls[f.name]} onChange={(e) => setNulls({ ...nulls, [f.name]: e.target.checked })} /> null
                </label>
              ) : <span />}
            </div>
          ))}
          {!editing && collection.primaryKey.length === 1 && collection.primaryKey[0] === "id" && collection.fields.find((f) => f.name === "id")?.type === "text" && <p className="text-xs text-text-dim">Leave id empty and Database fills it with a new UUID.</p>}
        </div>
      ) : (
        <Field label="Records: a JSON array, up to 1,000">
          <textarea className={`${CONTROL} font-mono`} style={{ height: 256 }} value={json} onChange={(e) => setJson(e.target.value)} spellCheck={false} aria-label="Records JSON" />
        </Field>
      )}
      {error && <Notice kind="error">{error}</Notice>}
    </Dialog>
  );
}
