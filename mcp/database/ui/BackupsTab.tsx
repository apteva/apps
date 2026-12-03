// Backups tab: online copies of the project's databases, with progress while
// one runs, the schedule, and deleting old copies.

import { useEffect, useState } from "react";
import { fmtAgo, fmtBytes, fmtTime, useApi, useLoad } from "./lib";
import type { Backup, BackupList } from "./lib";
import { AUTO_METRICS, Bar, Button, Card, CONTROL_INLINE, Empty, Metric, Notice, Tag } from "./parts";

function progress(b: Backup): number | null {
  if (b.state !== "running" || !b.bytesEstimate) return null;
  return Math.min(0.99, (b.bytesDone || 0) / b.bytesEstimate);
}

export function BackupsTab({ onChanged }: { onChanged: () => void }) {
  const api = useApi();
  const list = useLoad(() => api.call<BackupList>("backups_list"), [api]);
  const [label, setLabel] = useState("");
  const [confirming, setConfirming] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const backups = list.data?.backups || [];
  const running = backups.some((b) => b.state === "running");
  const done = backups.filter((b) => b.state === "done");
  const last = done[0];
  const failed = backups.filter((b) => b.state === "failed").length;

  useEffect(() => {
    if (!running) return;
    const timer = setInterval(() => list.reload(), 2000);
    return () => clearInterval(timer);
  }, [running, list.reload]);

  async function act(fn: () => Promise<unknown>) {
    setBusy(true); setError("");
    try { await fn(); list.reload(); onChanged(); } catch (e) { setError((e as Error).message); } finally { setBusy(false); }
  }

  return (
    <div className="p-5 space-y-4">
      <div style={AUTO_METRICS}>
        <Metric label="Last backup" value={last ? fmtAgo(last.finished || last.started) : "never"} sub={last ? fmtTime(last.finished || last.started) : "Back up now to make the first copy"} warn={!last} />
        <Metric label="Backups kept" value={done.length} sub={list.data ? `keeps the last ${list.data.keep}` : ""} />
        <Metric label="Space used" value={fmtBytes(done.reduce((n, b) => n + (b.bytes || 0), 0))} sub={list.data?.dir} />
        <Metric label="Schedule" value={list.data?.schedule ? list.data.schedule : "off"} sub={list.data?.schedule ? "daily, UTC" : "set backup_schedule in the app config"} />
      </div>

      {failed > 0 && <Notice kind="warn">{failed === 1 ? "One backup failed." : `${failed} backups failed.`} The error is on its row.</Notice>}
      {error && <Notice kind="error" onClose={() => setError("")}>{error}</Notice>}
      {list.error && <Notice kind="error">{list.error}</Notice>}

      <Card
        title="Backups"
        padded={false}
        actions={
          <span className="inline-flex items-center gap-2">
            <input className={CONTROL_INLINE} placeholder="Label (optional)" aria-label="Backup label" value={label} maxLength={120} onChange={(e) => setLabel(e.target.value)} />
            <Button kind="primary" busy={running} disabled={busy || running} onClick={() => void act(async () => { await api.call("backup", label ? { label } : {}); setLabel(""); })}>
              {running ? "Backing up..." : "Back up now"}
            </Button>
          </span>
        }
      >
        {list.loading && !list.data ? <Empty>Loading...</Empty> : backups.length === 0 ? <Empty>No backups yet. A backup copies every database while reads and writes continue.</Empty> : (
          <table className="w-full text-sm">
            <thead className="border-b border-border">
              <tr className="text-text-dim text-xs">
                <th className="px-4 py-2 text-left font-medium">Started</th>
                <th className="px-4 py-2 text-left font-medium">State</th>
                <th className="px-4 py-2 text-left font-medium">Databases</th>
                <th className="px-4 py-2 text-right font-medium">Size</th>
                <th className="px-4 py-2 text-left font-medium">Label</th>
                <th className="px-4 py-2" />
              </tr>
            </thead>
            <tbody>
              {backups.map((b) => {
                const p = progress(b);
                return (
                  <tr key={b.id} className="border-b border-border align-top">
                    <td className="px-4 py-2.5 whitespace-nowrap" title={b.id}>
                      <div>{fmtTime(b.started)}</div>
                      <div className="text-xs text-text-dim">{fmtAgo(b.started)}</div>
                    </td>
                    <td className="px-4 py-2.5">
                      <span className="inline-flex gap-1.5">
                        <Tag kind={b.state}>{b.state}</Tag>
                        {b.kind === "full" && b.state === "done" && <Tag>full</Tag>}
                      </span>
                      {p !== null && <div className="mt-2 w-32"><Bar value={p} /><div className="text-xs text-text-dim mt-1">{Math.round(p * 100)}% · {fmtBytes(b.bytesDone)} of ≈{fmtBytes(b.bytesEstimate)}</div></div>}
                      {b.error && <div className="text-xs text-red mt-1">{b.error}</div>}
                    </td>
                    <td className="px-4 py-2.5">
                      <span className="font-mono text-xs">{b.databases.map((d) => d.name).join(", ") || "none"}</span>
                      {b.skipped.length > 0 && <div className="text-xs text-text-dim mt-1">Skipped: {b.skipped.map((x) => `${x.name} (${x.reason})`).join(", ")}</div>}
                    </td>
                    <td className="px-4 py-2.5 text-right tabular-nums whitespace-nowrap">{b.state === "done" ? fmtBytes(b.bytes) : ""}</td>
                    <td className="px-4 py-2.5 text-text-dim">{b.label || ""}</td>
                    <td className="px-4 py-2.5 text-right whitespace-nowrap">
                      {b.state === "done" && (confirming === b.id ? (
                        <span className="inline-flex gap-2">
                          <Button kind="danger" busy={busy} onClick={() => void act(async () => { await api.call("backup_delete", { id: b.id, confirm: true }); setConfirming(""); })}>Delete for good</Button>
                          <Button kind="ghost" onClick={() => setConfirming("")}>Keep</Button>
                        </span>
                      ) : <Button kind="ghost" onClick={() => setConfirming(b.id)}>Delete</Button>)}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </Card>
      <p className="text-xs text-text-dim">Each backup is a folder of database copies in {list.data?.dir || "the backup directory"}. Restoring is done by an operator from that folder; there is no restore button yet.</p>
    </div>
  );
}
