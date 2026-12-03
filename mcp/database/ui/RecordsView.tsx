// Records view: a typed grid with sorting, filter chips, the matching total,
// pages, a record drawer with edit and delete, and live updates on AptevaDB.

import { useEffect, useMemo, useRef, useState } from "react";
import { RecordDialog } from "./CreateDialogs";
import { OPERATORS, buildWhere, cellText, columnsOf, fmtCount, keyOf, opLabel, rowId, useApi } from "./lib";
import type { Collection, Condition, Database, FindResult, Row } from "./lib";
import { Button, CONTROL_INLINE, CopyButton, Empty, Notice, Rows, SortHead, Tag } from "./parts";
import { watchCollection } from "./realtime-client";

const PAGE = 50;

interface Plan { index?: string; indexed: boolean; sort?: boolean }

function planOf(raw: any): Plan | null {
  if (!raw || typeof raw !== "object") return null;
  if (Array.isArray(raw.steps)) {
    const step = raw.steps.find((s: string) => s.includes(" INDEX "));
    const name = step ? step.slice(step.indexOf(" INDEX ") + 7).split(" ")[0] : "";
    return { indexed: !!raw.indexedLookup, index: name || undefined, sort: raw.steps.some((s: string) => s.includes("TEMP B-TREE")) };
  }
  if (raw.plan) return { index: raw.plan.index || undefined, indexed: !!raw.plan.indexedLookup, sort: !!raw.plan.sort };
  return null;
}

export function RecordsView({ database, db, collection, onChanged }: {
  database: string;
  db?: Database;
  collection: Collection;
  onChanged: () => void;
}) {
  const api = useApi();
  const columns = useMemo(() => columnsOf(collection), [collection]);
  const [conditions, setConditions] = useState<Condition[]>([]);
  const [draft, setDraft] = useState<Condition | null>(null);
  const [order, setOrder] = useState<{ field: string; direction: "asc" | "desc" } | null>(null);
  const [cursors, setCursors] = useState<string[]>([""]);
  const [page, setPage] = useState<FindResult | null>(null);
  const [total, setTotal] = useState<string | null>(null);
  const [plan, setPlan] = useState<Plan | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<Row | null>(null);
  const [editing, setEditing] = useState<Row | null | "new">(null);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [tick, setTick] = useState(0);
  const [live, setLive] = useState<{ enabled: boolean; status: string }>({ enabled: false, status: "" });
  const [flash, setFlash] = useState<Set<string>>(new Set());
  const generation = useRef(0);
  const previousIds = useRef<Set<string>>(new Set());

  const where = useMemo(() => buildWhere(conditions, collection.fields), [conditions, collection.fields]);
  const orderBy = order ? [{ field: order.field, direction: order.direction }] : undefined;
  const cursor = cursors[cursors.length - 1];
  const query = JSON.stringify({ where, orderBy });

  // The page itself.
  useEffect(() => {
    const mine = ++generation.current;
    setLoading(true);
    api.call<FindResult>("find", { database, collection: collection.name, limit: PAGE, ...(where ? { where } : {}), ...(orderBy ? { orderBy } : {}), ...(cursor ? { cursor } : {}) })
      .then((v) => {
        if (mine !== generation.current) return;
        const ids = new Set(v.records.map((r, i) => rowId(collection, r, i)));
        if (previousIds.current.size && live.enabled) {
          const fresh = new Set([...ids].filter((id) => !previousIds.current.has(id)));
          if (fresh.size) { setFlash(fresh); setTimeout(() => setFlash(new Set()), 1200); }
        }
        previousIds.current = ids;
        setPage(v); setError(""); setLoading(false);
      })
      .catch((e) => { if (mine === generation.current) { setError((e as Error).message); setLoading(false); } });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, database, collection.name, query, cursor, tick]);

  // The matching total and the plan, once per filter and order.
  useEffect(() => {
    let cancelled = false;
    setTotal(null); setPlan(null);
    api.call<unknown>("count", { database, collection: collection.name, ...(where ? { where } : {}), timeoutMs: 10000 })
      .then((v) => { if (!cancelled) setTotal(typeof v === "string" ? v : String((v as any)?.count ?? "")); })
      .catch(() => { if (!cancelled) setTotal("?"); });
    api.call<unknown>("explain", { database, collection: collection.name, ...(where ? { where } : {}), ...(orderBy ? { orderBy } : {}) })
      .then((v) => { if (!cancelled) setPlan(planOf(v)); })
      .catch(() => {});
    return () => { cancelled = true; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, database, collection.name, query, tick]);

  // Live updates: AptevaDB databases with realtime capture on.
  useEffect(() => {
    let cancelled = false;
    setLive({ enabled: false, status: "" });
    if (db?.adapter !== "aptevadb") return;
    api.call<{ enabled: boolean }>("realtime_describe", { database })
      .then((v) => { if (!cancelled) setLive({ enabled: !!v.enabled, status: v.enabled ? "Connecting" : "" }); })
      .catch(() => {});
    return () => { cancelled = true; };
  }, [api, database, db?.adapter]);

  useEffect(() => {
    if (!live.enabled) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const changed = () => { clearTimeout(timer); timer = setTimeout(() => { setTick((t) => t + 1); onChanged(); }, 250); };
    void watchCollection({
      url: api.watchURL, database, collection: collection.name, signal: controller.signal,
      // The watch's own snapshot is unfiltered; the page reloads with the
      // current filter and order instead.
      snapshot: () => changed(),
      changed,
      status: (status) => { if (!controller.signal.aborted) setLive((l) => ({ ...l, status })); },
    });
    return () => { controller.abort(); clearTimeout(timer); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [api, database, collection.name, live.enabled]);

  const reset = () => { setCursors([""]); setSelected(null); };
  const sortBy = (field: string) => {
    reset();
    setOrder((o) => (!o || o.field !== field ? { field, direction: "asc" } : o.direction === "asc" ? { field, direction: "desc" } : null));
  };
  const records = page?.records || [];
  const start = (cursors.length - 1) * PAGE;

  async function toggleLive() {
    try {
      await api.call("realtime_configure", { database, enabled: !live.enabled });
      setLive({ enabled: !live.enabled, status: !live.enabled ? "Connecting" : "" });
    } catch (e) { setError((e as Error).message); }
  }

  async function remove(row: Row) {
    try {
      await api.call("delete", { database, collection: collection.name, key: keyOf(collection, row) });
      setSelected(null); setConfirmDelete(false); setTick((t) => t + 1); onChanged();
    } catch (e) { setError((e as Error).message); }
  }

  const readOnly = !!collection.computedCollection;

  return (
    <div className="flex-1 min-h-0 flex">
      <div className="flex-1 min-w-0 min-h-0 flex flex-col">
        <div className="flex flex-wrap items-center gap-2 px-5 py-2.5 border-b border-border">
          {conditions.map((c, i) => (
            <span key={i} className="inline-flex items-center gap-1.5 px-2 py-1 rounded border border-border bg-bg-input text-xs">
              <span className="font-mono">{c.field}</span>
              <span className="text-accent">{opLabel(c.op)}</span>
              {OPERATORS.find((o) => o.op === c.op)?.needsValue && <span className="font-mono">{c.value}</span>}
              <button type="button" className="text-text-dim hover:text-text" aria-label="Remove filter" onClick={() => { reset(); setConditions(conditions.filter((_, j) => j !== i)); }}>×</button>
            </span>
          ))}
          {draft ? (
            <form
              className="inline-flex items-center gap-1.5"
              onSubmit={(e) => { e.preventDefault(); if (!draft.field) return; reset(); setConditions([...conditions, draft]); setDraft(null); }}
            >
              <select className={CONTROL_INLINE} value={draft.field} onChange={(e) => setDraft({ ...draft, field: e.target.value })} aria-label="Filter field">
                {columns.map((f) => <option key={f.name} value={f.name}>{f.name}</option>)}
              </select>
              <select className={CONTROL_INLINE} value={draft.op} onChange={(e) => setDraft({ ...draft, op: e.target.value })} aria-label="Filter operator">
                {OPERATORS.map((o) => <option key={o.op} value={o.op}>{o.label}</option>)}
              </select>
              {OPERATORS.find((o) => o.op === draft.op)?.needsValue && (
                <input className={CONTROL_INLINE} value={draft.value} onChange={(e) => setDraft({ ...draft, value: e.target.value })} placeholder={draft.op === "in" ? "a, b, c" : "value"} aria-label="Filter value" autoFocus />
              )}
              <Button type="submit" kind="primary">Apply</Button>
              <Button kind="ghost" onClick={() => setDraft(null)}>Cancel</Button>
            </form>
          ) : (
            <button type="button" className="px-2 py-1 rounded border border-dashed border-border text-xs text-text-dim hover:text-text" onClick={() => setDraft({ field: columns[0]?.name || "", op: "eq", value: "" })}>+ Filter</button>
          )}
          {order && <span className="text-xs text-text-dim">Sorted by <span className="font-mono text-text">{order.field}</span> {order.direction === "asc" ? "↑" : "↓"}</span>}
          <div className="ml-auto flex items-center gap-2">
            {db?.adapter === "aptevadb" && (
              <button type="button" onClick={() => void toggleLive()} className={`inline-flex items-center gap-1.5 px-2 py-1 rounded text-xs ${live.enabled ? "text-green" : "text-text-dim hover:text-text"}`} title={live.enabled ? "Turn live updates off for this database" : "Turn on realtime capture for this database"}>
                <span className={`inline-block w-2 h-2 rounded-full ${live.enabled && live.status === "Live" ? "bg-green" : live.enabled ? "bg-warn" : "bg-bg-hover"}`} />
                {live.enabled ? live.status || "Live" : "Live off"}
              </button>
            )}
            <Button onClick={() => setTick((t) => t + 1)}>Refresh</Button>
            {!readOnly && <Button kind="primary" onClick={() => setEditing("new")}>Add record</Button>}
          </div>
        </div>

        {error && <div className="px-5 pt-3"><Notice kind="error" onClose={() => setError("")}>{error}</Notice></div>}

        <div className="flex-1 min-h-0 overflow-auto">
          <table className="w-full text-sm">
            <thead className="sticky top-0 bg-bg-card border-b border-border z-10">
              <tr>
                {columns.map((f) => (
                  <SortHead
                    key={f.name}
                    label={f.name}
                    active={order?.field === f.name}
                    direction={order?.direction || "asc"}
                    onClick={() => sortBy(f.name)}
                    right={f.type === "integer" || f.type === "number"}
                    sub={`${f.type}${collection.primaryKey.includes(f.name) ? " · key" : ""}`}
                  />
                ))}
              </tr>
            </thead>
            <tbody>
              {records.map((r, i) => {
                const id = rowId(collection, r, i);
                const isSelected = selected && rowId(collection, selected, -1) === id;
                return (
                  <tr
                    key={id}
                    onClick={() => { setSelected(r); setConfirmDelete(false); }}
                    className={`border-b border-border cursor-pointer ${isSelected ? "bg-accent/10" : flash.has(id) ? "bg-green/10" : "hover:bg-bg-hover"}`}
                  >
                    {columns.map((f) => {
                      const v = r[f.name];
                      const numeric = f.type === "integer" || f.type === "number";
                      if (v === null || v === undefined) return <td key={f.name} className="px-3 py-1.5 text-text-dim italic text-xs">null</td>;
                      if (f.type === "boolean") return <td key={f.name} className="px-3 py-1.5"><Tag kind={v ? "ok" : undefined}>{String(v)}</Tag></td>;
                      return (
                        <td key={f.name} title={typeof v === "object" ? JSON.stringify(v) : String(v)} className={`px-3 py-1.5 whitespace-nowrap truncate ${numeric ? "text-right tabular-nums" : ""} ${f.type === "json" ? "text-text-dim font-mono text-xs" : ""} ${collection.primaryKey.includes(f.name) ? "font-mono text-xs" : ""}`} style={{ maxWidth: 260 }}>
                          {numeric && typeof v !== "object" ? fmtCount(v as string) : cellText(v, f.type)}
                        </td>
                      );
                    })}
                  </tr>
                );
              })}
            </tbody>
          </table>
          {!loading && records.length === 0 && <Empty>{conditions.length ? "No record matches these filters." : "No records yet."}</Empty>}
          {loading && !page && <Empty>Loading...</Empty>}
        </div>

        <div className="flex flex-wrap items-center gap-3 px-5 py-2 border-t border-border text-xs text-text-dim">
          <span className="tabular-nums">
            {records.length ? `${fmtCount(start + 1)}–${fmtCount(start + records.length)}` : "0"} of {total === null ? "…" : fmtCount(total)}{conditions.length ? " matching" : ""}
          </span>
          {plan && (
            plan.indexed
              ? <Tag kind="indexed" title="The filter or order is served by an index">index {plan.index || ""}</Tag>
              : where ? <Tag kind="scan" title="No index serves this filter; every record is read">full scan</Tag>
                : order && !plan.sort && plan.index ? <Tag kind="indexed" title="Records are read in this index's order">ordered by {plan.index}</Tag> : null
          )}
          {plan?.sort && order && <Tag kind="sort" title="Results are sorted in memory">sorted in memory</Tag>}
          <div className="ml-auto flex items-center gap-2">
            <Button disabled={cursors.length <= 1} onClick={() => { setCursors(cursors.slice(0, -1)); setSelected(null); }}>Previous</Button>
            <Button disabled={!page?.hasMore || !page?.nextCursor} onClick={() => { setCursors([...cursors, page!.nextCursor!]); setSelected(null); }}>Next</Button>
          </div>
        </div>
      </div>

      {selected && (
        <aside className="w-80 shrink-0 border-l border-border bg-bg-card flex flex-col min-h-0" aria-label="Record">
          <header className="flex items-center gap-2 px-4 py-3 border-b border-border">
            <h3 className="text-sm font-semibold font-mono flex-1 min-w-0 truncate">{collection.primaryKey.map((k) => String(selected[k])).join(" · ") || "Record"}</h3>
            <Button kind="ghost" onClick={() => setSelected(null)}>Close</Button>
          </header>
          <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-4">
            <Rows rows={columns.map((f) => [
              f.name,
              selected[f.name] === null || selected[f.name] === undefined
                ? <span className="text-text-dim italic">null</span>
                : typeof selected[f.name] === "object"
                  ? <pre className="font-mono text-xs whitespace-pre-wrap break-words">{JSON.stringify(selected[f.name], null, 2)}</pre>
                  : <span className={f.type === "text" ? "" : "font-mono text-xs"}>{String(selected[f.name])}</span>,
            ])} />
          </div>
          <footer className="px-4 py-3 border-t border-border flex flex-wrap items-center gap-2">
            {!readOnly && <Button onClick={() => setEditing(selected)}>Edit</Button>}
            <CopyButton text={JSON.stringify(selected, null, 2)} label="Copy JSON" />
            {!readOnly && (confirmDelete
              ? <><Button kind="danger" onClick={() => void remove(selected)}>Delete for good</Button><Button kind="ghost" onClick={() => setConfirmDelete(false)}>Keep</Button></>
              : <Button kind="danger" onClick={() => setConfirmDelete(true)}>Delete</Button>)}
          </footer>
        </aside>
      )}

      {editing && (
        <RecordDialog
          database={database}
          collection={collection}
          initial={editing === "new" ? undefined : editing}
          onClose={() => setEditing(null)}
          onSaved={() => { setEditing(null); setSelected(null); setTick((t) => t + 1); onChanged(); }}
        />
      )}
    </div>
  );
}
