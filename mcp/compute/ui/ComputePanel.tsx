import { useEffect, useState } from "react";

type Props = { projectId?: string; installId?: number; appName?: string };
type Status = "queued" | "running" | "cancelling" | "ok" | "failed" | "cancelled" | "submission_unknown" | "outcome_unknown";
type View = "queue" | "active" | "history";
type Job = {
  id: number;
  target?: string;
  executor?: string;
  phase?: string;
  result?: unknown;
  private?: boolean;
  owner_app?: string;
  owner_ref?: string;
  resource_class: string;
  priority: number;
  status: Status;
  can_cancel: boolean;
  attempt: number;
  timeout_s: number;
  queued_at: string;
  started_at?: string;
  completed_at?: string;
  exit_code?: number;
  error?: string;
  output?: string;
  output_truncated?: boolean;
};
type Summary = {
  counts: Partial<Record<Status, number>>;
  pending: Job[];
  running: Job[];
  recent: Job[];
  enabled: boolean;
};

const statusLabel: Record<Status, string> = {
  queued: "Queued", running: "Running", cancelling: "Cancelling", ok: "Completed", failed: "Failed", cancelled: "Cancelled",
  submission_unknown: "Submission unknown", outcome_unknown: "Outcome unknown",
};
const views: { id: View; label: string; empty: string }[] = [
  { id: "queue", label: "Queue", empty: "No jobs are waiting to run." },
  { id: "active", label: "Active", empty: "No jobs are running." },
  { id: "history", label: "Recent runs", empty: "Finished jobs will appear here." },
];

export function computeURL({ projectId, installId, appName }: Props, path: string) {
  const query = new URLSearchParams();
  if (projectId) query.set("project_id", projectId);
  if (installId) query.set("install_id", String(installId));
  return `/api/apps/${encodeURIComponent(appName || "compute")}${path}?${query}`;
}

async function request<T>(props: Props, path: string, signal?: AbortSignal, method = "GET"): Promise<T> {
  const response = await fetch(computeURL(props, path), { credentials: "same-origin", method, signal });
  if (!response.ok) {
    const data = await response.json().catch(() => null);
    throw new Error(data?.error || `Compute request failed (${response.status}).`);
  }
  return response.json();
}

function formatDate(value?: string) {
  if (!value) return "—";
  const date = new Date(value.includes(" ") ? value.replace(" ", "T") + "Z" : value);
  return Number.isNaN(date.valueOf()) ? "—" : date.toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
}

function executorLabel(executor: Job["executor"]) {
  switch (executor) {
    case "runpod": return "RunPod Serverless";
    case "instances": return "Instances";
    case "http": return "HTTP worker";
    default: return "Containers";
  }
}

function JobStatus({ status, phase }: { status: Status; phase?: string }) {
  const label = status === "running" && phase === "provider_queued" ? "RunPod queue"
    : status === "running" && phase === "submitting" ? "Submitting"
    : status === "running" && phase === "waiting_to_retry" ? "Rate limited"
    : statusLabel[status];
  return <span className={`compute-status ${status}`}><span aria-hidden="true" />{label}</span>;
}

function RefreshIcon() {
  return <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d="M20 6v5h-5M4 18v-5h5" /><path d="M5.5 9a7 7 0 0 1 11.6-3l2.9 5M4 13l2.9 5a7 7 0 0 0 11.6-3" />
  </svg>;
}

export default function ComputePanel(props: Props) {
  return <Panel key={`${props.appName}:${props.projectId}:${props.installId}`} {...props} />;
}

function Panel(props: Props) {
  const { projectId, installId, appName } = props;
  const [summary, setSummary] = useState<Summary>();
  const [view, setView] = useState<View>("queue");
  const [selection, setSelection] = useState<number>();
  const [revision, setRevision] = useState(0);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!projectId) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function refresh() {
      try {
        const data = await request<Summary>({ projectId, installId, appName }, "/summary", controller.signal);
        if (!controller.signal.aborted) { setSummary(data); setError(""); }
      } catch (cause) {
        if (!controller.signal.aborted) setError((cause as Error).message);
      } finally {
        if (!controller.signal.aborted) timer = setTimeout(refresh, 3000);
      }
    }
    void refresh();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [projectId, installId, appName, revision]);

  const counts = summary?.counts;
  const active = (counts?.running ?? 0) + (counts?.cancelling ?? 0);
  const runCounts = [counts?.queued ?? 0, active, (counts?.ok ?? 0) + (counts?.failed ?? 0) + (counts?.cancelled ?? 0) + (counts?.submission_unknown ?? 0) + (counts?.outcome_unknown ?? 0)];
  const rows = view === "queue" ? summary?.pending : view === "active" ? summary?.running : summary?.recent;
  const currentView = views.find(item => item.id === view)!;
  const refresh = () => setRevision(value => value + 1);
  const listedSelection = [...summary?.pending ?? [], ...summary?.running ?? [], ...summary?.recent ?? []].find(job => job.id === selection);

  return <div className="compute-panel">
    <style>{styles}</style>
    <div className="compute-inner">
      <header className="compute-head">
        <div>
          <h1>Compute</h1>
          <p>Monitor jobs submitted by apps in this project.</p>
        </div>
        {projectId && <button className="compute-button" type="button" onClick={refresh}><RefreshIcon /> Refresh</button>}
      </header>
      {!projectId ? <div className="compute-empty">Select a project to view Compute jobs.</div> : <>
        {error && <div role="alert" className="compute-notice danger">{error}</div>}
        {!summary && !error && <div role="status" className="compute-empty">Loading jobs…</div>}
        {summary && <>
          {!summary.enabled && <div role="status" className="compute-notice">The local Containers executor is paused. Invocation targets can still run jobs.</div>}
          <dl className="compute-stats" aria-label="Job totals">
            {[["Queued", counts?.queued], ["Active", active], ["Completed", counts?.ok], ["Failed", counts?.failed]].map(([label, count]) =>
              <div key={label} className="compute-stat"><dt>{label}</dt><dd>{count ?? 0}</dd></div>)}
          </dl>
          <div className={`compute-layout${selection ? " has-detail" : ""}`}>
            <section className="compute-card" aria-label="Jobs">
              <nav className="compute-tabs" aria-label="Job views">
                {views.map((item, index) => <button key={item.id} type="button" aria-pressed={view === item.id}
                  onClick={() => setView(item.id)}>{item.label}<span>{runCounts[index]}</span></button>)}
              </nav>
              {rows?.length ? <div className="compute-table-wrap">
                <table>
                  <thead><tr><th>Job</th><th>Status</th><th>Priority</th><th className="compute-date">Submitted</th></tr></thead>
                  <tbody>{rows.map(job => <tr key={job.id} className={selection === job.id ? "selected" : undefined}>
                    <td><button className="compute-link" type="button" aria-pressed={selection === job.id} onClick={() => setSelection(job.id)}>#{job.id}</button>
                      <div className="compute-meta" title={job.owner_ref || job.owner_app}>{job.owner_app || "Legacy job"}{job.target ? ` · ${job.target}` : job.owner_ref ? ` · ${job.owner_ref}` : ""}</div></td>
                    <td><JobStatus status={job.status} phase={job.phase} /></td>
                    <td className="compute-num">{job.priority}</td>
                    <td className="compute-date">{formatDate(job.queued_at)}</td>
                  </tr>)}</tbody>
                </table>
                {runCounts[views.indexOf(currentView)] > rows.length && <div className="compute-table-note">Showing {rows.length} of {runCounts[views.indexOf(currentView)]} jobs</div>}
              </div> : <div className="compute-empty">{currentView.empty}</div>}
            </section>
            {selection !== undefined && <Detail key={selection} {...props} id={selection} knownStatus={listedSelection?.status}
              revision={revision} close={() => setSelection(undefined)} refresh={refresh} />}
          </div>
        </>}
      </>}
    </div>
  </div>;
}

function Detail({ projectId, installId, appName, id, knownStatus, revision, close, refresh }: Props & {
  id: number; knownStatus?: Status; revision: number; close: () => void; refresh: () => void;
}) {
  const [job, setJob] = useState<Job>();
  const [error, setError] = useState("");
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function load() {
      try {
        const result = await request<{ job: Job }>({ projectId, installId, appName }, `/jobs/${id}`, controller.signal);
        if (controller.signal.aborted) return;
        setJob(result.job);
        setError("");
        if (["queued", "running", "cancelling"].includes(result.job.status)) timer = setTimeout(load, 3000);
      } catch (cause) {
        if (!controller.signal.aborted) setError((cause as Error).message);
      }
    }
    void load();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [projectId, installId, appName, id, knownStatus, revision]);

  async function cancel() {
    setBusy(true);
    setActionError("");
    try {
      const result = await request<{ job: Job }>({ projectId, installId, appName }, `/jobs/${id}/cancel`, undefined, "POST");
      setJob(result.job);
    } catch (cause) {
      setActionError((cause as Error).message);
    } finally {
      setBusy(false);
      setConfirm(false);
      refresh();
    }
  }

  return <aside aria-label={`Job ${id} details`} className="compute-card compute-detail">
    <header className="compute-detail-head"><h2>Job #{id}</h2><button className="compute-button" type="button" onClick={close}>Close</button></header>
    {error && <div role="alert" className="compute-notice danger">{error}</div>}
    {!job && !error && <p role="status" className="compute-meta">Loading job…</p>}
    {job && <>
      <JobStatus status={job.status} phase={job.phase} />
      <dl className="compute-facts">
        <div><dt>App</dt><dd>{job.owner_app || "—"}</dd></div>
        {job.target && <><div><dt>Target</dt><dd>{job.target}</dd></div><div><dt>Executor</dt><dd>{executorLabel(job.executor)}</dd></div></>}
        <div><dt>Resource class</dt><dd>{job.resource_class}</dd></div>
        <div><dt>{job.target ? "Execution timeout" : "Command timeout"}</dt><dd>{job.timeout_s}s</dd></div>
        {!job.target && <div><dt>Exit code</dt><dd>{job.exit_code ?? "—"}</dd></div>}
        <div><dt>Started</dt><dd>{formatDate(job.started_at)}</dd></div>
        <div><dt>Finished</dt><dd>{formatDate(job.completed_at)}</dd></div>
      </dl>
      {job.error && <div className="compute-notice danger">{job.error}</div>}
      {job.can_cancel && <div className="compute-cancel">
        {confirm ? <>
          <p>Cancel this job?</p>
          <button type="button" className="compute-button danger" disabled={busy} onClick={cancel}>{busy ? "Requesting…" : "Confirm cancellation"}</button>
          <button type="button" className="compute-button" disabled={busy} onClick={() => setConfirm(false)}>Keep job</button>
        </> : <button type="button" className="compute-button danger" onClick={() => setConfirm(true)}>Cancel job</button>}
      </div>}
      {actionError && <p role="alert" className="compute-notice danger">{actionError}</p>}
      {job.status === "cancelling" && <p role="status" className="compute-meta">{job.executor === "runpod" ? "Waiting for RunPod to confirm cancellation." : job.target ? "Cancelling before the worker request starts." : "Waiting for the sandbox to stop."}</p>}
      {job.status === "running" && job.phase === "http_request_sent" && <p className="compute-meta">This worker has no cancellation operation.</p>}
      <h3>{job.target ? "Result" : "Output"}</h3>
      {job.output_truncated && <p className="compute-meta">{job.output ? "Captured output was truncated." : "Captured output is unavailable."}</p>}
      {job.private ? <p className="compute-meta">This job is private. Its result is available only to the app that submitted it.</p> : job.result !== undefined ? <pre tabIndex={0}>{JSON.stringify(job.result, null, 2)}</pre> : job.output ? <pre tabIndex={0}>{job.output}</pre> : !job.output_truncated && <p className="compute-meta">{["queued", "running", "cancelling"].includes(job.status) ? "Results appear after the job finishes." : "No result captured."}</p>}
    </>}
  </aside>;
}

const styles = `
.compute-panel{--cp-bg:var(--color-bg,#101216);--cp-card:var(--color-bg-card,#181b21);--cp-line:var(--color-border,#303540);--cp-text:var(--color-text,#eceff3);--cp-muted:var(--color-text-muted,#9ba4b4);--cp-accent:var(--color-accent,#ffa560);background:var(--cp-bg);color:var(--cp-text);height:100%;min-height:100%;overflow:auto;padding:28px;font-size:14px;line-height:1.5}
.compute-panel *{box-sizing:border-box}.compute-panel :is(button,pre):focus-visible{outline:2px solid var(--cp-accent);outline-offset:2px}.compute-inner{margin:0 auto;max-width:1260px}.compute-head,.compute-detail-head{display:flex;align-items:center;justify-content:space-between;gap:12px}.compute-head{margin-bottom:20px}.compute-panel :is(h1,h2,h3,p,dl,dd){margin:0}.compute-head h1{font-size:27px;font-weight:650;letter-spacing:-.025em}.compute-head p,.compute-meta{color:var(--cp-muted)}.compute-head p{margin-top:4px}
.compute-button{display:inline-flex;align-items:center;gap:7px;min-height:34px;padding:6px 12px;border:1px solid var(--cp-line);border-radius:8px;background:var(--cp-card);color:var(--cp-text);font:inherit;font-size:13px;cursor:pointer;white-space:nowrap}.compute-button:hover:not(:disabled){border-color:var(--cp-accent)}.compute-button.danger,.compute-notice.danger{color:var(--color-error,#e78582)}.compute-button:disabled{opacity:.55;cursor:default}
.compute-stats{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px;margin:0 0 18px!important}.compute-stat,.compute-card{border:1px solid var(--cp-line);border-radius:12px;background:var(--cp-card);min-width:0}.compute-stat{padding:14px 16px}.compute-stat dt,.compute-facts dt{color:var(--cp-muted);font-size:12px}.compute-stat dd{font-size:25px;font-weight:650;font-variant-numeric:tabular-nums;margin-top:3px}.compute-layout{display:grid;grid-template-columns:minmax(0,1fr);gap:14px;align-items:start}.compute-layout.has-detail{grid-template-columns:minmax(0,1.65fr) minmax(270px,1fr)}
.compute-tabs{display:flex;gap:16px;flex-wrap:wrap;border-bottom:1px solid var(--cp-line);padding:0 15px}.compute-tabs button{font:inherit;font-weight:550;color:var(--cp-muted);border:0;border-bottom:2px solid transparent;background:none;padding:11px 2px 9px;white-space:nowrap;cursor:pointer}.compute-tabs button[aria-pressed=true]{color:var(--cp-text);border-color:var(--cp-accent)}.compute-tabs button span{font-size:11px;color:var(--cp-muted);margin-left:7px;font-variant-numeric:tabular-nums}
.compute-table-wrap{overflow:auto}.compute-panel table{width:100%;border-collapse:collapse;text-align:left;font-size:13px}.compute-panel :is(th,td){padding:11px 14px;border-bottom:1px solid var(--cp-line);vertical-align:middle}.compute-panel th{font-weight:550;font-size:12px;color:var(--cp-muted);white-space:nowrap}.compute-panel tr:last-child td{border-bottom:0}.compute-panel tr.selected td{background:color-mix(in srgb,var(--cp-accent) 9%,transparent)}.compute-link{border:0;padding:0;background:none;color:var(--cp-text);font:inherit;font-weight:650;cursor:pointer}.compute-link:hover{text-decoration:underline;color:var(--cp-accent)}.compute-meta{font-size:12px;overflow-wrap:anywhere}.compute-panel td .compute-meta{max-width:290px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}.compute-num{font-variant-numeric:tabular-nums}.compute-date{white-space:nowrap}.compute-empty{padding:37px 20px;text-align:center;color:var(--cp-muted)}.compute-table-note{padding:9px 14px;border-top:1px solid var(--cp-line);font-size:12px;color:var(--cp-muted)}
.compute-status{display:inline-flex;align-items:center;gap:6px;border:1px solid var(--cp-line);border-radius:99px;color:var(--cp-muted);padding:3px 8px;white-space:nowrap;font-size:11px;font-weight:600}.compute-status span{width:5px;height:5px;background:currentColor;border-radius:50%}.compute-status.ok{color:var(--color-success,#76cfae)}.compute-status.running{color:var(--cp-accent)}.compute-status.failed{color:var(--color-error,#e78582)}.compute-status.cancelling,.compute-status.submission_unknown,.compute-status.outcome_unknown{color:var(--color-warning,#e5b970)}
.compute-detail{padding:15px 16px}.compute-detail-head{margin-bottom:12px}.compute-detail h2{font-size:17px;font-weight:650}.compute-detail h3{margin:16px 0 6px;font-size:13px;font-weight:650}.compute-facts{display:grid;grid-template-columns:1fr 1fr;gap:10px 12px;margin:12px 0!important}.compute-facts dd{font-size:13px;overflow-wrap:anywhere}.compute-notice{margin:0 0 14px;padding:9px 12px;border:1px solid var(--cp-line);border-radius:8px;color:var(--cp-muted);background:var(--cp-card);overflow-wrap:anywhere}.compute-cancel{display:flex;align-items:center;gap:8px;flex-wrap:wrap;margin:10px 0}.compute-cancel p{width:100%}.compute-panel pre{margin:6px 0 0;overflow:auto;max-height:300px;white-space:pre-wrap;overflow-wrap:anywhere;padding:10px;border-radius:8px;border:1px solid var(--cp-line);background:var(--cp-bg);font-size:12px}
@media(max-width:930px){.compute-layout.has-detail{grid-template-columns:minmax(0,1fr)}.compute-detail{grid-row:1}}@media(max-width:620px){.compute-panel{padding:16px}.compute-stats{grid-template-columns:repeat(2,minmax(0,1fr));gap:8px}.compute-panel .compute-date{display:none}.compute-panel :is(th,td){padding:9px 10px}.compute-panel td .compute-meta{max-width:130px}}
`;
