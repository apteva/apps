import { useEffect, useState } from "react";
import { Badge, bytes, exactTime } from "./common";

type Api = <T,>(method: string, path: string, body?: unknown, extra?: Record<string, string>) => Promise<T>;
export interface StorageReport {
  database_bytes: number;
  wal_bytes: number;
  reusable_bytes: number;
  auto_vacuum: string;
  oldest_retained?: string;
  cleanup_backlog: number;
  backlog_capped: boolean;
  cleanup_lag_seconds?: number;
  retention: { summary_days: number; success_details_days: number; failure_details_days: number; warn_gib?: number };
  alerts: { code: string; message: string }[];
  last_maintenance?: { details_expired?: number; summaries_deleted?: number; pages_reclaimed?: number; batches?: number; backlog?: boolean };
  last_maintenance_error?: string;
  conversion?: { state: string; reason?: string; live_bytes?: number; last_attempt?: string; retry_after?: string };
}

// Loads the storage report now and every `everyMs` (default one minute).
export function useStorageReport(api: Api, everyMs = 60000) {
  const [report, setReport] = useState<StorageReport | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    let live = true;
    const load = async () => {
      try {
        const next = await api<StorageReport>("GET", "/storage");
        if (live) { setReport(next); setError(""); }
      } catch (e) { if (live) setError(e instanceof Error ? e.message : String(e)); }
    };
    void load();
    const timer = window.setInterval(() => { if (document.visibilityState !== "hidden") void load(); }, everyMs);
    return () => { live = false; window.clearInterval(timer); };
  }, [api, everyMs]);
  return { report, error };
}

const alertTitles: Record<string, string> = {
  large_storage: "Database is large",
  cleanup_behind: "Cleanup is behind",
  cleanup_backlog: "Cleanup backlog",
  cleanup_failing: "Cleanup is failing",
  conversion_required: "Automatic conversion cannot run",
  reclamation_disabled: "Space reclamation is off",
  reusable_space: "Reusable space waiting",
  large_wal: "Large WAL",
};

// One line at the top of every tab when storage needs attention.
export function StorageAlertBanner({ api, onOpen }: { api: Api; onOpen: () => void }) {
  const { report } = useStorageReport(api, 5 * 60000);
  const alerts = report?.alerts || [];
  if (!alerts.length) return null;
  const first = alerts[0];
  return (
    <div role="status" className="mx-6 mt-3 flex flex-wrap items-center gap-3 rounded border border-border bg-bg-input px-4 py-2 text-sm">
      <Badge tone="red">Storage</Badge>
      <span className="text-text">{alertTitles[first.code] || first.code}</span>
      <span className="text-text-muted min-w-0 truncate">{first.message}{alerts.length > 1 ? ` (+${alerts.length - 1} more)` : ""}</span>
      <button type="button" className="ml-auto text-accent hover:underline" onClick={onOpen}>Open storage</button>
    </div>
  );
}

function duration(seconds: number): string {
  if (seconds < 3600) return `${Math.round(seconds / 60)} min`;
  if (seconds < 86400) return `${Math.round(seconds / 3600)} h`;
  return `${Math.round(seconds / 86400)} d`;
}

export function StorageView({ api }: { api: Api }) {
  const { report, error } = useStorageReport(api);
  const card = (label: string, value: string, note?: string) => (
    <div key={label} className="rounded border border-border p-3">
      <div className="text-xs text-text-muted">{label}</div>
      <div className="mt-1 text-lg text-text">{value}</div>
      {note && <div className="text-xs text-text-dim">{note}</div>}
    </div>
  );
  const lag = report?.cleanup_lag_seconds || 0;
  const work = report?.last_maintenance;
  return (
    <section className="px-6 py-4 space-y-4 text-sm" aria-label="Storage and retention">
      <div>
        <h2 className="font-medium text-text">Storage and retention</h2>
        <p className="text-xs text-text-muted">File sizes cover this Functions installation. Invocation age and cleanup backlog cover this project. Refreshes every minute.</p>
      </div>
      {error && <p role="alert" className="text-red">{error}</p>}
      {!error && !report && <p className="text-text-muted">Loading storage health…</p>}
      {report && <>
        {report.alerts.length > 0 && <div className="space-y-2">
          {report.alerts.map(alert => <div role="status" key={alert.code} className="flex flex-wrap items-center gap-2 rounded border border-border p-3">
            <Badge tone="red">{alertTitles[alert.code] || alert.code}</Badge><span className="text-text-muted">{alert.message}</span>
          </div>)}
        </div>}
        <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
          {card("Database", bytes(report.database_bytes))}
          {card("WAL", bytes(report.wal_bytes))}
          {card("Reusable space", bytes(report.reusable_bytes))}
          {card("Reclamation", report.auto_vacuum === "none" ? "Not yet converted" : report.auto_vacuum,
            report.auto_vacuum === "incremental" ? "Freed space returns to disk"
              : report.conversion?.state === "converting" ? "Converting now"
              : report.conversion?.state === "pending" ? `Converts automatically: ${report.conversion.reason || "on the next quiet moment"}`
              : report.auto_vacuum === "none" ? "Freed space is reused, the file does not shrink" : "Freed space returns to disk")}
        </div>
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          <div className="rounded border border-border p-3 space-y-1">
            <div className="flex items-center gap-2"><h3 className="text-text font-medium">Cleanup</h3>
              {lag >= 86400 ? <Badge tone="red">Behind by {duration(lag)}</Badge> : report.cleanup_backlog > 0 ? <Badge tone="blue">Catching up</Badge> : <Badge tone="green">Up to date</Badge>}
            </div>
            <p className="text-text-muted">Oldest invocation: {exactTime(report.oldest_retained) || "none"}. Cleanup backlog: {report.backlog_capped ? "1000+" : report.cleanup_backlog.toLocaleString()}.</p>
            {work && <p className="text-xs text-text-dim">Last run: {(work.details_expired || 0).toLocaleString()} details cleared, {(work.summaries_deleted || 0).toLocaleString()} records deleted{work.batches ? ` in ${work.batches} batches` : ""}.</p>}
            {report.last_maintenance_error && <p role="status" className="text-text-muted">Maintenance deferred: {report.last_maintenance_error}</p>}
          </div>
          <div className="rounded border border-border p-3 space-y-1">
            <h3 className="text-text font-medium">Retention</h3>
            <p className="text-text-muted">Summaries: {report.retention.summary_days} days. Successful call details: {report.retention.success_details_days} days. Failure details: {report.retention.failure_details_days} days.</p>
            <p className="text-xs text-text-dim">Change these in the app's install settings: invocation history, successful and failed call details, and the storage warning size.</p>
          </div>
        </div>
      </>}
    </section>
  );
}
