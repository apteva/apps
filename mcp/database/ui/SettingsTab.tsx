// Settings tab: how this Database is configured, where each database lives
// (with moves between engine components), realtime capture, and dropping a
// database.

import { useEffect, useState } from "react";
import type { Nav } from "./DatabasePanel";
import { fmtBytes, fmtMs, fmtAgo, plural, useApi, useLoad } from "./lib";
import type { Database, EngineList, Settings } from "./lib";
import { DatabaseBar } from "./DatabaseBar";
import { Bar, Button, Card, ConfirmDialog, CONTROL, Dialog, Empty, Field, Notice, Rows, Tag } from "./parts";

export function SettingsTab({ databases, nav, go, onDatabasesChanged }: {
  databases: Database[];
  nav: Nav;
  go: (n: Nav) => void;
  onDatabasesChanged: () => void;
}) {
  const api = useApi();
  const settings = useLoad(() => api.call<Settings>("settings_describe"), [api]);
  const engines = useLoad(() => api.call<EngineList>("engines_list"), [api]);
  const database = nav.database && databases.some((d) => d.name === nav.database) ? nav.database : databases[0]?.name || "";
  const db = databases.find((d) => d.name === database);
  const s = settings.data;
  const moving = (engines.data?.moves || []).some((m) => m.state === "moving");

  useEffect(() => {
    if (!moving) return;
    const timer = setInterval(() => { engines.reload(); onDatabasesChanged(); }, 2000);
    return () => clearInterval(timer);
  }, [moving, engines.reload, onDatabasesChanged]);

  return (
    <div>
    {databases.length > 0 && <DatabaseBar databases={databases} value={database} onChange={(name) => go({ ...nav, tab: "settings", database: name })} />}
    <div className="p-5 space-y-4">
      <div className="flex flex-wrap gap-4 items-start">
        <div className="flex-1 min-w-0 space-y-4" style={{ minWidth: 320 }}>
          <Card title={db ? <span>Settings for <span className="font-mono">{db.name}</span></span> : "Database settings"}>
            {settings.error && <Notice kind="error">{settings.error}</Notice>}
            {!db ? <Empty>No databases yet.</Empty> : (
              <DatabaseSettings key={db.name} db={db} engines={engines.data} onChanged={() => { engines.reload(); onDatabasesChanged(); }} onDropped={() => { onDatabasesChanged(); go({ tab: "settings" }); }} />
            )}
          </Card>
          <EnginesCard data={engines.data} error={engines.error} loading={engines.loading} />
        </div>
        <div className="shrink-0 space-y-4" style={{ width: 340 }}>
          <Card title="This app">
            {!s ? <Empty>Loading...</Empty> : (
              <Rows rows={[
                ["Slow query threshold", fmtMs(s.slowQueryMs)],
                ["Slow queries kept", `last ${s.slowQueriesKept} per project`],
                ["SQLite durability", s.durabilityProfile],
                ["Aggregate reuse", s.aggregateReuse],
                ["Backup folder", <span className="font-mono text-xs">{s.backup.dir}</span>],
                ["Backups kept", String(s.backup.keep)],
                ["Backup schedule", s.backup.schedule ? `daily at ${s.backup.schedule} UTC` : "off"],
                ["Backup rate", s.backup.maxBytesPerSecond ? `${fmtBytes(s.backup.maxBytesPerSecond)}/s` : "unlimited"],
                ["Engine components", s.engines.length ? s.engines.join(", ") : "none"],
              ]} />
            )}
            <p className="text-xs text-text-dim mt-3">These come from the app's configuration on its install page.</p>
          </Card>
          {s?.aptevadb && (
            <Card title="AptevaDB">
              <Rows rows={Object.entries(s.aptevadb).filter(([, v]) => v !== 0 && v !== "").map(([k, v]) => [
                k.replace(/([A-Z])/g, " $1").toLowerCase(),
                typeof v === "number" && /bytes/i.test(k) ? fmtBytes(v) : String(v),
              ])} />
            </Card>
          )}
        </div>
      </div>
    </div>
    </div>
  );
}

function DatabaseSettings({ db, engines, onChanged, onDropped }: {
  db: Database;
  engines: EngineList | null;
  onChanged: () => void;
  onDropped: () => void;
}) {
  const api = useApi();
  const [live, setLive] = useState<boolean | null>(null);
  const [target, setTarget] = useState("");
  const [dropping, setDropping] = useState(false);
  const [endingCapture, setEndingCapture] = useState(false);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const here = db.engine || "local";
  const choices = (engines?.engines || []).filter((e) => e.name !== here && e.available);
  const move = (engines?.moves || []).find((m) => m.database === db.name && m.state === "moving");

  useEffect(() => {
    if (db.adapter !== "aptevadb") return;
    let cancelled = false;
    api.call<{ enabled: boolean }>("realtime_describe", { database: db.name })
      .then((v) => { if (!cancelled) setLive(!!v.enabled); })
      .catch(() => { if (!cancelled) setLive(null); });
    return () => { cancelled = true; };
  }, [api, db.name, db.adapter]);

  async function act(name: string, fn: () => Promise<void>) {
    setBusy(name); setError("");
    // Close any dialog on failure: the error shows on the page behind it.
    try { await fn(); } catch (e) { setError((e as Error).message); setDropping(false); setEndingCapture(false); } finally { setBusy(""); }
  }
  const setCapture = (enabled: boolean) => act("live", async () => {
    await api.call("realtime_configure", { database: db.name, enabled });
    setLive(enabled); setEndingCapture(false);
  });

  return (
    <div className="space-y-5">
      <Rows rows={[
        ["Adapter", <Tag kind={db.adapter === "aptevadb" ? "aptevadb" : undefined}>{db.adapter}</Tag>],
        ["Lives in", <span className="inline-flex gap-1.5">{here === "local" ? "this app" : <Tag>{here}</Tag>}{db.moving && <Tag kind="moving">moving</Tag>}</span>],
      ]} />

      {db.adapter === "aptevadb" && (
        <section>
          <h4 className="text-sm font-semibold mb-1">Realtime capture</h4>
          <p className="text-xs text-text-dim mb-2">Keeps a change history so watchers and the Live view can follow writes and resume after a disconnect. Turning it off ends that history.</p>
          <div className="flex items-center gap-3">
            <Tag kind={live ? "live" : undefined}>{live === null ? "unknown" : live ? "on" : "off"}</Tag>
            <Button busy={busy === "live"} disabled={live === null} onClick={() => { if (live) setEndingCapture(true); else void setCapture(true); }}>{live ? "Turn off" : "Turn on"}</Button>
          </div>
        </section>
      )}

      <section>
        <h4 className="text-sm font-semibold mb-1">Move database</h4>
        <p className="text-xs text-text-dim mb-2">Copies the files to another engine component. The database is unavailable while it moves; names, grants and realtime cursors are kept.</p>
        {move ? (
          <div className="space-y-1">
            <div className="text-sm">Moving to <span className="font-mono">{move.to}</span> · started {fmtAgo(move.started)}</div>
            <Bar value={move.bytesTotal ? move.bytesDone / move.bytesTotal : 0} />
            <div className="text-xs text-text-dim">{fmtBytes(move.bytesDone)} of {fmtBytes(move.bytesTotal)}</div>
          </div>
        ) : choices.length === 0 ? (
          <p className="text-xs text-text-dim">No other engine component is available. Declare one in the app's components to move databases out of this app.</p>
        ) : (
          <div className="flex items-end gap-2">
            <div className="flex-1"><Field label="Move to">
              <select className={CONTROL} value={target} onChange={(e) => setTarget(e.target.value)} aria-label="Target engine">
                <option value="">Choose...</option>
                {choices.map((e) => <option key={e.name} value={e.name}>{e.name === "local" ? "this app" : e.name}</option>)}
              </select>
            </Field></div>
            <Button kind="primary" busy={busy === "move"} disabled={!target} onClick={() => void act("move", async () => {
              await api.call("database_move", { database: db.name, engine: target });
              setTarget(""); onChanged();
            })}>Move</Button>
          </div>
        )}
      </section>

      {error && <Notice kind="error" onClose={() => setError("")}>{error}</Notice>}

      <section className="border border-red/30 rounded-lg p-4">
        <h4 className="text-sm font-semibold text-red mb-1">Drop database</h4>
        <p className="text-xs text-text-dim mb-3">Deletes {db.name}, every collection and every record. Backups keep their copies.</p>
        <Button kind="danger" onClick={() => setDropping(true)}>Drop {db.name}</Button>
      </section>

      {endingCapture && (
        <Dialog
          title={`Turn off realtime capture on ${db.name}`}
          onClose={() => setEndingCapture(false)}
          footer={<>
            <Button onClick={() => setEndingCapture(false)}>Cancel</Button>
            <Button kind="danger" busy={busy === "live"} onClick={() => void setCapture(false)}>Turn off</Button>
          </>}
        >
          <p className="text-sm text-text-dim">Every app, agent and page watching this database stops getting changes, and the saved change history is deleted. The records stay.</p>
        </Dialog>
      )}
      {dropping && (
        <ConfirmDialog
          title={`Drop ${db.name}`}
          name={db.name}
          action="Drop database"
          busy={busy === "drop"}
          onClose={() => setDropping(false)}
          onConfirm={() => void act("drop", async () => {
            await api.call("database_drop", { database: db.name, confirm: true });
            setDropping(false); onDropped();
          })}
        >
          <p>This permanently deletes the database <span className="font-mono text-text">{db.name}</span> with all its collections and records. It cannot be undone except from a backup.</p>
        </ConfirmDialog>
      )}
    </div>
  );
}

function EnginesCard({ data, error, loading }: { data: EngineList | null; error: string; loading: boolean }) {
  const engines = data?.engines || [];
  const total = engines.reduce((n, e) => n + e.bytes, 0) || 1;
  const recent = (data?.moves || []).slice(0, 5);
  return (
    <Card title="Where data lives" padded={false}>
      {error && <div className="p-4"><Notice kind="error">{error}</Notice></div>}
      {loading && !data ? <Empty>Loading...</Empty> : (
        <ul className="divide-y divide-border">
          {engines.map((e) => (
            <li key={e.name} className="px-4 py-3">
              <div className="flex items-center gap-2 text-sm">
                <span className="font-medium">{e.name === "local" ? "This app" : e.name}</span>
                {e.version && <span className="text-xs text-text-dim">{e.version}</span>}
                {!e.available && <Tag title={e.error}>not running</Tag>}
                <span className="ml-auto text-xs text-text-dim tabular-nums">{e.available ? `${plural(e.databases.length, "database")} · ${fmtBytes(e.bytes)}` : "declared, not running"}</span>
              </div>
              {e.available && <div className="mt-2"><Bar value={e.bytes / total} /></div>}
            </li>
          ))}
        </ul>
      )}
      {recent.length > 0 && (
        <div className="border-t border-border px-4 py-3">
          <h4 className="text-xs text-text-dim mb-2">Recent moves</h4>
          <ul className="space-y-1 text-xs">
            {recent.map((m) => (
              <li key={m.id} className="flex gap-2">
                <span className="font-mono">{m.database}</span>
                <span className="text-text-dim">{m.from} to {m.to}</span>
                <Tag kind={m.state}>{m.state}</Tag>
                <span className="ml-auto text-text-dim">{fmtAgo(m.finished || m.started)}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </Card>
  );
}
