// WorkflowsPanel — native React panel for the workflows app.
// Two-pane: list of workflows on the left, detail + recent runs on
// the right. Loaded by the dashboard via dynamic import; uses host
// React via importmap; talks to the workflows sidecar through
// /api/apps/workflows/* with same-origin cookies.
//
// Authoring is via the "+ New" button: it generates a minimal
// starter YAML from a name + trigger picker, POSTs to
// /workflows, and drops the user straight into the graph editor.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { parse as parseYAML, stringify as stringifyYAML } from "yaml";

import { WorkflowGraph, StepStatus } from "./WorkflowGraph";
import { StepEditor } from "./StepEditor";
import { StepDef, WorkflowDef } from "./graph";

// ─── Inlined SSE subscriber (same shape as JobsPanel) ──────────────

interface AppEventEnvelope<T = unknown> {
  topic: string;
  app: string;
  project_id: string;
  install_id: number;
  seq: number;
  time: string;
  data: T;
}
function useAppEvents<T = unknown>(
  app: string,
  projectId: string | undefined | null,
  onEvent: (ev: AppEventEnvelope<T>) => void,
) {
  const handlerRef = useRef(onEvent);
  handlerRef.current = onEvent;
  useEffect(() => {
    if (!app || !projectId) return;
    const handler = (ev: AppEventEnvelope<T>) => handlerRef.current(ev);
    const bridge = (window as unknown as {
      __aptevaAppEvents?: {
        subscribe(
          app: string,
          projectId: string,
          fn: (ev: AppEventEnvelope<T>) => void,
        ): () => void;
      };
    }).__aptevaAppEvents;
    if (bridge) {
      return bridge.subscribe(app, projectId, handler);
    }
    let lastSeq = 0;
    let es: EventSource | null = null;
    let cancelled = false;
    let reconnectTimer: number | null = null;
    const connect = () => {
      if (cancelled) return;
      const url =
        `/api/app-events/${encodeURIComponent(app)}` +
        `?project_id=${encodeURIComponent(projectId)}` +
        (lastSeq > 0 ? `&since=${lastSeq}` : "");
      es = new EventSource(url, { withCredentials: true });
      es.onmessage = (e) => {
        try {
          const ev = JSON.parse(e.data) as AppEventEnvelope<T>;
          if (ev.seq <= lastSeq) return;
          lastSeq = ev.seq;
          handlerRef.current(ev);
        } catch {}
      };
      es.onerror = () => {
        if (es && es.readyState === EventSource.CLOSED) {
          if (reconnectTimer) window.clearTimeout(reconnectTimer);
          reconnectTimer = window.setTimeout(connect, 2000);
        }
      };
    };
    connect();
    return () => {
      cancelled = true;
      if (reconnectTimer) window.clearTimeout(reconnectTimer);
      if (es) es.close();
    };
  }, [app, projectId]);
}

// ─── Domain types (mirror Go shapes) ───────────────────────────────

interface Workflow {
  id: number;
  name: string;
  version: number;
  source_kind: string;
  source: string;
  source_hash: string;
  trigger_kind: string;
  status: string;
  created_at?: string;
  updated_at?: string;
}

interface StepExecution {
  id: number;
  step_id: string;
  step_kind: string;
  attempt: number;
  started_at: string;
  finished_at?: string;
  duration_ms: number;
  status: string;
  input_json?: string;
  output_json?: string;
  error?: string;
}

interface Run {
  id: number;
  workflow_id: number;
  workflow_name: string;
  workflow_version: number;
  trigger_kind: string;
  input_json?: string;
  status: string;
  current_step_id?: string;
  error?: string;
  started_at: string;
  finished_at?: string;
  duration_ms: number;
  stage?: string;
  steps?: StepExecution[];
}

// Stage = named pointer (staging, production, ...) at a frozen
// workflow version. Workflows with no stages run their live head.
interface Stage {
  id: number;
  workflow_id: number;
  workflow_name?: string;
  name: string;
  version: number;
  previous_version?: number;
  vars: Record<string, unknown>;
  filter?: { when?: string; source_install_id?: number };
  status: "active" | "paused" | string;
  rev: number;
  updated_at?: string;
}

interface SubscriberLaneStatus {
  source: string;
  project_id: string;
  workflow_count: number;
  state: string;
  connected_at?: string;
  last_event_at?: string;
  last_event_seq?: number;
  last_error?: string;
  last_error_at?: string;
  reconnect_count: number;
}

interface SubscriberStatus {
  healthy: boolean;
  state: string;
  configured: boolean;
  missing_configuration?: string[];
  last_reconcile_at?: string;
  last_reconcile_error?: string;
  lane_count: number;
  workflow_count: number;
  lanes: SubscriberLaneStatus[];
}

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}

const API = "/api/apps/workflows";

// ─── Status / formatting helpers ───────────────────────────────────

function fmtTime(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  const diff = (d.getTime() - Date.now()) / 1000;
  const abs = Math.abs(diff);
  const prefix = diff >= 0 ? "in " : "";
  const suffix = diff < 0 ? " ago" : "";
  if (abs < 60) return `${prefix}${Math.round(abs)}s${suffix}`;
  if (abs < 3600) return `${prefix}${Math.round(abs / 60)}m${suffix}`;
  if (abs < 86400) return `${prefix}${Math.round(abs / 3600)}h${suffix}`;
  return d.toLocaleString();
}

function fmtDuration(ms: number): string {
  if (!ms || ms < 0) return "—";
  if (ms < 1000) return `${ms} ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)} s`;
  return `${(ms / 60_000).toFixed(1)} m`;
}

function statusClass(s: string): string {
  switch (s) {
    case "cancelling":
    case "running":
      return "bg-accent/15 text-accent";
    case "completed":
    case "ok":
      return "bg-green/15 text-green";
    case "failed":
    case "error":
    case "timeout":
      return "bg-red/15 text-red";
    case "cancelled":
    case "skipped":
      return "bg-border text-text-muted";
    case "pending":
      return "bg-blue/15 text-blue";
    case "disabled":
      return "bg-border text-text-dim";
    default:
      return "bg-border text-text-muted";
  }
}

// ─── Panel root ────────────────────────────────────────────────────

export default function WorkflowsPanel(props: NativePanelProps) {
  return <ProjectPanel key={JSON.stringify([props.projectId, props.installId])} {...props} />;
}

function ProjectPanel({ projectId, installId }: NativePanelProps) {
  const [workflows, setWorkflows] = useState<Workflow[]>([]);
  const [filter, setFilter] = useState<string>("");
  const [selectedID, setSelectedID] = useState<number | null>(null);
  const [selectedWf, setSelectedWf] = useState<Workflow | null>(null);
  const [runs, setRuns] = useState<Run[]>([]);
  const [stages, setStages] = useState<Stage[]>([]);
  const [runStageFilter, setRunStageFilter] = useState<string>("");
  const [actionError, setActionError] = useState("");
  const [activeRun, setActiveRun] = useState<Run | null>(null);
  const [err, setErr] = useState<string>("");
  const [showRunModal, setShowRunModal] = useState(false);
  const [showNewModal, setShowNewModal] = useState(false);
  const [subscriber, setSubscriber] = useState<SubscriberStatus | null>(null);
  const [showSubscriber, setShowSubscriber] = useState(false);

  const qs = useCallback(
    (extra: Record<string, string> = {}) =>
      new URLSearchParams({
        project_id: projectId,
        install_id: String(installId),
        ...extra,
      }).toString(),
    [projectId, installId],
  );

  const apiCall = useCallback(
    async <T,>(method: string, path: string, body?: unknown, extra: Record<string, string> = {}): Promise<T> => {
      const res = await fetch(`${API}${path}?${qs(extra)}`, {
        method,
        credentials: "same-origin",
        headers: body !== undefined ? { "Content-Type": "application/json" } : {},
        body: body !== undefined ? JSON.stringify(body) : undefined,
      });
      if (!res.ok) {
        const text = await res.text().catch(() => "");
        let error = text;
        try {
          const value = JSON.parse(text);
          if (value.run?.id && ["failed", "cancelled"].includes(value.run.status)) return value as T;
          error = value.error || text;
        } catch { /* Non-JSON gateway error. */ }
        throw new Error(String(res.status) + ": " + error);
      }
      return res.json() as Promise<T>;
    },
    [qs],
  );

  // ─── Data loaders ────────────────────────────────────────────────

  const loadWorkflows = useCallback(async () => {
    try {
      const extra: Record<string, string> = {};
      if (filter) extra.status = filter;
      const r = await apiCall<{ workflows: Workflow[] }>("GET", "/workflows", undefined, extra);
      setWorkflows(r.workflows || []);
      const st = await apiCall<{ stages: Stage[] }>("GET", "/stages");
      setStages(st.stages || []);
      setErr("");
    } catch (e) {
      setErr((e as Error).message);
    }
  }, [apiCall, filter]);

  const detailRequest = useRef(0);
  const openID = useRef<number | null>(null);
  const loadDetail = useCallback(
    async (id: number) => {
      if (openID.current !== id) return;
      const request = ++detailRequest.current;
      try {
        const [wf, rs] = await Promise.all([
          apiCall<{ workflow: Workflow }>("GET", `/workflows/${id}`),
          apiCall<{ runs: Run[] }>("GET", `/workflows/${id}/runs`, undefined,
            runStageFilter ? { stage: runStageFilter } : {}),
        ]);
        if (request !== detailRequest.current) return;
        setSelectedWf(prev => prev?.id === id && prev.version > wf.workflow.version ? prev : wf.workflow);
        setRuns(rs.runs || []);
      } catch (e) {
        // Keep the editor mounted during a transient refresh failure.
        if (request === detailRequest.current) setErr((e as Error).message);
      }
    },
    [apiCall, runStageFilter],
  );

  const stagesByWorkflow = useMemo(() => {
    const m: Record<number, Stage[]> = {};
    for (const s of stages) (m[s.workflow_id] ||= []).push(s);
    return m;
  }, [stages]);

  // Re-query runs when the stage filter changes.
  useEffect(() => {
    if (selectedID) loadDetail(selectedID);
  }, [runStageFilter]); // eslint-disable-line react-hooks/exhaustive-deps

  const loadRunSteps = useCallback(
    async (runID: number) => {
      try {
        const r = await apiCall<{ run: Run }>("GET", `/runs/${runID}`);
        setActiveRun(r.run);
      } catch (e) {
        setErr((e as Error).message);
      }
    },
    [apiCall],
  );

  const loadSubscriber = useCallback(async () => {
    try {
      const status = await apiCall<SubscriberStatus>("GET", "/subscriber/status");
      setSubscriber(status);
    } catch (e) {
      setSubscriber({
        healthy: false,
        state: "unavailable",
        configured: false,
        last_reconcile_error: (e as Error).message,
        lane_count: 0,
        workflow_count: 0,
        lanes: [],
      });
    }
  }, [apiCall]);

  // Live app events provide immediate updates. Poll at a lower rate as a
  // recovery path, and do no background work while the tab is hidden.
  useEffect(() => {
    loadWorkflows();
    loadSubscriber();
  }, [loadWorkflows, loadSubscriber]);
  useEffect(() => {
    const refresh = () => {
      if (document.hidden) return;
      loadWorkflows();
      loadSubscriber();
      if (selectedID) loadDetail(selectedID);
    };
    const t = window.setInterval(refresh, 15_000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      window.clearInterval(t);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [loadWorkflows, loadSubscriber, loadDetail, selectedID]);

  // Live step status overlay for the graph. Keys are step ids;
  // populated by workflow.step.started / workflow.step.completed
  // events for the currently-open workflow's runs only.
  const [liveStatuses, setLiveStatuses] = useState<Record<string, StepStatus>>({});

  // Live updates: lifecycle events refresh the list + the open
  // detail view. Step events update the graph overlay in place.
  useAppEvents<Record<string, unknown>>("workflows", projectId, (ev) => {
    if (ev.topic === "workflow.run.finished" && Number(ev.data.workflow_id) !== selectedID) return;
    if (
      ev.topic === "workflow.created" ||
      ev.topic === "workflow.updated" ||
      ev.topic === "workflow.deleted" ||
      ev.topic === "workflow.run.finished" ||
      ev.topic === "workflow.run.cancelled" ||
      ev.topic === "workflow.stage.changed"
    ) {
      if (!ev.topic.startsWith("workflow.run.")) loadWorkflows();
      if (selectedID) loadDetail(selectedID);
      // A finished run clears the live overlay (final per-step
      // statuses come back via the run row).
      if (ev.topic === "workflow.run.finished") {
        setLiveStatuses({});
      }
      return;
    }
    if (ev.topic === "workflow.step.started" || ev.topic === "workflow.step.completed") {
      const data = ev.data;
      const wfID = Number(data.workflow_id);
      if (selectedID !== wfID) return;
      const stepID = String(data.step_id || "");
      if (!stepID) return;
      const status = ev.topic === "workflow.step.started" ? "running" : String(data.status || "ok");
      const attempt = Number(data.attempt) || 1;
      const error = String(data.error || "");
      setLiveStatuses((prev) => ({
        ...prev,
        [stepID]: { status, attempt, error: error || undefined },
      }));
    }
  });

  // ─── Actions ─────────────────────────────────────────────────────

  const select = (id: number) => {
    openID.current = id;
    setSelectedID(id);
    if (runStageFilter) setRunStageFilter("");
    else loadDetail(id);
  };
  // Home links are scoped to the same project and installation.
  useEffect(() => {
    const q = new URLSearchParams(window.location.search);
    const id = Number(q.get("workflow_id"));
    if (q.get("project_id") !== projectId || !Number.isSafeInteger(id) || id < 1) return;
    if (q.has("install_id") && q.get("install_id") !== String(installId)) return;
    select(id);
  }, []); // ProjectPanel remounts on project or installation change.

  const closeDetail = () => {
    openID.current = null;
    detailRequest.current++;
    setLiveStatuses({});
    setActionError("");
    setSelectedID(null);
    setSelectedWf(null);
    setRuns([]);
    setRunStageFilter("");
  };

  const cancelRun = async (id: number) => {
    setActionError("");
    try {
      await apiCall("POST", `/runs/${id}/cancel`);
      if (selectedID) await loadDetail(selectedID);
    } catch (e) {
      setActionError((e as Error).message);
    }
  };

  const replayRun = async (runID: number) => {
    setActionError("");
    try {
      const { run } = await apiCall<{ run: Run }>("POST", `/runs/${runID}/replay`, {});
      if (run.status !== "completed" && openID.current === selectedID) setActiveRun(run);
      if (selectedID) await loadDetail(selectedID);
    } catch (e) {
      setActionError((e as Error).message);
    }
  };

  const runWith = async (input: unknown) => {
    if (!selectedWf) return;
    const { run } = await apiCall<{ run: Run }>("POST", `/workflows/${selectedWf.id}/run`, input);
    if (run.status !== "completed" && openID.current === selectedID) setActiveRun(run);
    if (openID.current === selectedID) setShowRunModal(false);
    await loadDetail(selectedWf.id);
  };

  const createWorkflow = async (name: string, source: string) => {
    const res = await apiCall<{ workflow: Workflow }>("POST", "/workflows", {
      name,
      source,
    });
    setShowNewModal(false);
    await loadWorkflows();
    if (res?.workflow?.id) select(res.workflow.id);
  };

  // ─── Render ──────────────────────────────────────────────────────

  return (
    <div className="h-full flex flex-col">
      <header className="px-6 py-3 border-b border-border flex items-center gap-3">
        <h1 className="text-text font-medium">Workflows</h1>
        <span className="text-text-dim text-xs">
          {workflows.length} workflow{workflows.length !== 1 ? "s" : ""}
        </span>
        <select
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          className="bg-bg-input border border-border rounded px-2 py-1 text-sm ml-4"
        >
          <option value="">all</option>
          <option value="active">active</option>
          <option value="disabled">disabled</option>
        </select>
        <button
          type="button"
          onClick={loadWorkflows}
          className="px-2 py-1 text-xs border border-border rounded hover:bg-bg-input"
        >
          Refresh
        </button>
        <button
          type="button"
          onClick={() => setShowSubscriber((v) => !v)}
          className={`px-2 py-1 text-xs border rounded ${
            subscriber?.healthy
              ? "border-green/40 text-green"
              : "border-red/40 text-red"
          }`}
          title="Event-trigger subscriber diagnostics"
        >
          Events: {subscriber?.state || "loading"}
        </button>
        <button
          type="button"
          onClick={() => setShowNewModal(true)}
          className="ml-auto px-3 py-1 text-sm bg-accent text-bg rounded font-bold"
        >
          + New workflow
        </button>
      </header>

      {showSubscriber && subscriber && (
        <section className="border-b border-border bg-bg-input/35 px-6 py-3 text-xs">
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-text-muted">
            <span>
              <strong className="text-text">{subscriber.workflow_count}</strong> event workflow
              {subscriber.workflow_count === 1 ? "" : "s"} across{" "}
              <strong className="text-text">{subscriber.lane_count}</strong> source
              {subscriber.lane_count === 1 ? "" : "s"}
            </span>
            <span>Last reconcile: {fmtTime(subscriber.last_reconcile_at)}</span>
            {!subscriber.configured && (
              <span className="text-red">
                Missing: {(subscriber.missing_configuration || []).join(", ") || "platform configuration"}
              </span>
            )}
            {subscriber.last_reconcile_error && (
              <span className="text-red">{subscriber.last_reconcile_error}</span>
            )}
          </div>
          {subscriber.lanes.length > 0 && (
            <div className="mt-2 grid gap-2 md:grid-cols-2 xl:grid-cols-3">
              {subscriber.lanes.map((lane) => (
                <div
                  key={`${lane.source}:${lane.project_id}`}
                  className="border border-border rounded px-3 py-2 bg-bg-card"
                >
                  <div className="flex items-center gap-2">
                    <code className="text-text">{lane.source}</code>
                    <span className={lane.state === "connected" ? "text-green" : "text-red"}>
                      {lane.state}
                    </span>
                    <span className="ml-auto text-text-dim">
                      {lane.workflow_count} workflow{lane.workflow_count === 1 ? "" : "s"}
                    </span>
                  </div>
                  <div className="mt-1 text-text-dim">
                    Project {lane.project_id || "global"} · last event {fmtTime(lane.last_event_at)}
                    {lane.reconnect_count > 0 ? ` · ${lane.reconnect_count} reconnects` : ""}
                  </div>
                  {lane.last_error && <div className="mt-1 text-red truncate" title={lane.last_error}>{lane.last_error}</div>}
                </div>
              ))}
            </div>
          )}
        </section>
      )}

      <main className="flex-1 overflow-auto">
        {err ? (
          <div className="p-6 text-red text-sm">{err}</div>
        ) : workflows.length === 0 ? (
          <div className="py-12 px-6 text-center text-text-muted text-sm flex flex-col items-center gap-3">
            <p>No workflows yet.</p>
            <button
              type="button"
              onClick={() => setShowNewModal(true)}
              className="px-3 py-1.5 text-sm bg-accent text-bg rounded font-bold"
            >
              + New workflow
            </button>
            <p className="text-text-dim text-xs">
              Or ask the agent to create one via{" "}
              <code className="text-accent text-xs">workflows_create</code>.
            </p>
          </div>
        ) : (
          <table className="w-full text-sm">
            <thead className="text-text-dim text-xs uppercase tracking-wide bg-bg-input/50 sticky top-0">
              <tr>
                <th className="text-left px-4 py-2 font-normal">Name</th>
                <th className="text-left px-4 py-2 font-normal w-24">Version</th>
                <th className="text-left px-4 py-2 font-normal w-32">Trigger</th>
                <th className="text-left px-4 py-2 font-normal">Stages</th>
                <th className="text-left px-4 py-2 font-normal w-32">Status</th>
                <th className="text-left px-4 py-2 font-normal w-40">Updated</th>
              </tr>
            </thead>
            <tbody>
              {workflows.map((w) => (
                <tr
                  key={w.id}
                  onClick={() => select(w.id)}
                  className="border-t border-border cursor-pointer hover:bg-bg-input/50"
                >
                  <td className="px-4 py-2 text-text font-medium truncate max-w-md">{w.name}</td>
                  <td className="px-4 py-2 text-text-muted">v{w.version}</td>
                  <td className="px-4 py-2 text-text-muted">{w.trigger_kind}</td>
                  <td className="px-4 py-2">
                    <StageBadges stages={stagesByWorkflow[w.id] || []} />
                  </td>
                  <td className="px-4 py-2">
                    <span className={`text-[10px] px-1.5 py-0.5 rounded ${statusClass(w.status)}`}>
                      {w.status}
                    </span>
                  </td>
                  <td className="px-4 py-2 text-text-muted">{fmtTime(w.updated_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </main>

      {selectedWf && (
        <WorkflowDetail
          key={selectedWf.id}
          wf={selectedWf}
          runs={runs}
          stages={stagesByWorkflow[selectedWf.id] || []}
          runStageFilter={runStageFilter}
          onRunStageFilter={setRunStageFilter}
          liveStatuses={liveStatuses}
          projectId={projectId}
          onClose={closeDetail}
          onRun={() => setShowRunModal(true)}
          onOpenRun={loadRunSteps}
          onReplay={replayRun}
          actionError={actionError}
          onCancel={cancelRun}
          onSave={async (source, expected_version) => {
            const id = selectedWf.id;
            try {
              const { workflow } = await apiCall<{ workflow: Workflow }>("PATCH", `/workflows/${id}`, {
                source, expected_version,
              });
              setSelectedWf(prev => prev?.id === id && prev.version <= workflow.version ? workflow : prev);
              return workflow;
            } catch (error) {
              if ((error as Error).message.startsWith("409:")) await loadDetail(id);
              throw error;
            }
          }}
        />
      )}

      {activeRun && <RunTrace run={activeRun} onClose={() => setActiveRun(null)} />}

      {showRunModal && selectedWf && (
        <RunInputModal
          wf={selectedWf}
          onClose={() => setShowRunModal(false)}
          onRun={runWith}
        />
      )}

      {showNewModal && (
        <NewWorkflowModal
          onClose={() => setShowNewModal(false)}
          onCreate={createWorkflow}
        />
      )}
    </div>
  );
}

// ─── New workflow modal ────────────────────────────────────────────
//
// Asks for a name + trigger kind, generates a minimal starter YAML,
// then POSTs and drops the user into the graph editor. The starter
// is intentionally a one-step "emit" so the workflow is valid as soon
// as it lands — the user fills it in from there.

type TriggerKind = "manual" | "http" | "event";

function NewWorkflowModal({
  onClose,
  onCreate,
}: {
  onClose: () => void;
  onCreate: (name: string, source: string) => Promise<void>;
}) {
  const [name, setName] = useState("");
  const [kind, setKind] = useState<TriggerKind>("manual");
  const [source, setSource] = useState("");
  const [topic, setTopic] = useState("");
  const [when, setWhen] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  const slug = slugify(name);
  const yaml = useMemo(
    () => starterYAML(slug || "new-workflow", kind, source, topic, when),
    [slug, kind, source, topic, when],
  );

  const submit = async () => {
    setErr("");
    if (!slug) {
      setErr("Name required.");
      return;
    }
    if (kind === "event" && (!source.trim() || !topic.trim())) {
      setErr("Event triggers need a source app + topic.");
      return;
    }
    setBusy(true);
    try {
      await onCreate(slug, yaml);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center"
      onClick={onClose}
    >
      <div className="absolute inset-0 bg-bg/80 backdrop-blur-sm" />
      <div
        className="relative bg-bg-card border border-border rounded-lg shadow-lg w-[min(720px,95vw)] max-h-[90vh] overflow-auto flex flex-col gap-3 p-5"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between">
          <h2 className="text-text font-semibold">New workflow</h2>
          <button onClick={onClose} className="text-text-muted hover:text-text text-xl leading-none">
            ×
          </button>
        </div>

        <div>
          <label className="block text-xs uppercase tracking-wide text-text-dim mb-1">
            Name
          </label>
          <input
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="lead-capture"
            className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm font-mono focus:outline-none focus:border-accent"
            autoFocus
          />
          {name && slug !== name && (
            <p className="text-text-dim text-xs mt-1">
              Slug: <code className="text-accent">{slug}</code>
            </p>
          )}
        </div>

        <div>
          <label className="block text-xs uppercase tracking-wide text-text-dim mb-1">
            Trigger
          </label>
          <div className="grid grid-cols-3 gap-1">
            {(["manual", "http", "event"] as const).map((k) => (
              <button
                key={k}
                type="button"
                onClick={() => setKind(k)}
                className={
                  "px-2 py-1.5 text-xs border rounded " +
                  (kind === k
                    ? "border-accent text-accent bg-accent/10"
                    : "border-border text-text-muted hover:bg-bg-input")
                }
              >
                {k}
              </button>
            ))}
          </div>
          <p className="text-text-dim text-xs mt-1">{triggerHint(kind)}</p>
          <p className="text-text-dim text-xs mt-1">
            Need a schedule? Use Jobs to call this workflow's HTTP trigger on a cron.
          </p>
        </div>

        {kind === "event" && (
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="block text-xs uppercase tracking-wide text-text-dim mb-1">
                Source app
              </label>
              <input
                type="text"
                value={source}
                onChange={(e) => setSource(e.target.value)}
                placeholder="tables"
                className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm font-mono focus:outline-none focus:border-accent"
              />
            </div>
            <div>
              <label className="block text-xs uppercase tracking-wide text-text-dim mb-1">
                Topic
              </label>
              <input
                type="text"
                value={topic}
                onChange={(e) => setTopic(e.target.value)}
                placeholder="row.inserted"
                className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm font-mono focus:outline-none focus:border-accent"
              />
            </div>
            <div className="col-span-2">
              <label className="block text-xs uppercase tracking-wide text-text-dim mb-1">
                Filter before run <span className="normal-case">(optional)</span>
              </label>
              <input
                type="text"
                value={when}
                onChange={(e) => setWhen(e.target.value)}
                placeholder="input.data.table == 'ventes'"
                className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm font-mono focus:outline-none focus:border-accent"
              />
              <p className="text-text-dim text-xs mt-1">
                Non-matching events are ignored before a run or step is created.
              </p>
            </div>
          </div>
        )}

        <div>
          <div className="flex items-center justify-between mb-1">
            <label className="text-xs uppercase tracking-wide text-text-dim">
              Starter YAML
            </label>
            <span className="text-text-dim text-[10px]">
              edits land here after Create — tweak now or in the editor
            </span>
          </div>
          <textarea
            value={yaml}
            readOnly
            className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-xs font-mono min-h-[180px] focus:outline-none"
            spellCheck={false}
          />
        </div>

        {err && <div className="text-red text-xs">{err}</div>}

        <div className="flex gap-2 justify-end">
          <button
            type="button"
            onClick={onClose}
            className="px-3 py-1.5 text-sm text-text-muted"
          >
            Cancel
          </button>
          <button
            type="button"
            onClick={submit}
            disabled={busy || !slug}
            className="px-3 py-1.5 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50"
          >
            {busy ? "Creating…" : "Create + edit"}
          </button>
        </div>
      </div>
    </div>
  );
}

function triggerHint(k: TriggerKind): string {
  switch (k) {
    case "manual":
      return "Run from the panel or via workflows_run.";
    case "http":
      return "POST /api/apps/workflows/wf/<name> from anywhere.";
    case "event":
      return "Fires on every matching app-event in this project.";
  }
}

function starterYAML(
  name: string,
  kind: TriggerKind,
  source: string,
  topic: string,
  when: string,
): string {
  const trigger =
    kind === "manual"
      ? "  kind: manual\n"
      : kind === "http"
      ? "  kind: http\n"
      : kind === "event"
      ? `  kind: event\n  source: ${JSON.stringify(source || "tables")}\n  topic: ${JSON.stringify(topic || "row.inserted")}\n` +
        (when.trim() ? `  when: ${JSON.stringify(when.trim())}\n` : "")
      : "  kind: manual\n";
  return (
    `name: ${name}\n\n` +
    `trigger:\n${trigger}\n` +
    `steps:\n` +
    `  - id: log\n` +
    `    kind: emit\n` +
    `    topic: ${name}.started\n` +
    `    input:\n` +
    `      received: "{{ input }}"\n`
  );
}

function slugify(s: string): string {
  return s
    .toLowerCase()
    .trim()
    .replace(/[^a-z0-9_-]+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^-|-$/g, "")
    .slice(0, 63);
}

// ─── Workflow detail (overlay): graph + editor + runs panel ────────
//
// Architecture: parse the workflow's YAML source into a typed
// WorkflowDef once, treat that as the source of truth. The graph
// renders from it, the side-panel editor mutates it in-place, and
// the YAML tab is a derived view. Save serializes back to YAML
// and PATCHes the workflow row.

function WorkflowDetail({
  wf,
  runs,
  stages,
  runStageFilter,
  onRunStageFilter,
  liveStatuses,
  projectId,
  onClose,
  onRun,
  onOpenRun,
  onReplay,
  onCancel,
  onSave,
  actionError,
}: {
  actionError: string;
  wf: Workflow;
  runs: Run[];
  stages: Stage[];
  runStageFilter: string;
  onRunStageFilter: (stage: string) => void;
  liveStatuses: Record<string, StepStatus>;
  projectId: string;
  onClose: () => void;
  onRun: () => void;
  onOpenRun: (runID: number) => void;
  onReplay: (runID: number) => void;
  onCancel: (runID: number) => void;
  onSave: (yaml: string, version: number) => Promise<Workflow>;
}) {
  // Keep the latest remote version separate from the editable draft.
  const initial = useMemo(() => safeParseYAML(wf.source), [wf.source, wf.id, wf.version]);
  const [def, setDef] = useState<WorkflowDef | null>(initial.def);
  const [parseErr, setParseErr] = useState<string | null>(initial.err);
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveErr, setSaveErr] = useState<string>("");
  const [tab, setTab] = useState<"graph" | "yaml">("graph");
  const [selectedStepID, setSelectedStepID] = useState<string | null>(null);
  const [yamlText, setYamlText] = useState(wf.source);
  const [invalidJSON, setInvalidJSON] = useState(false);
  const [baseVersion, setBaseVersion] = useState(wf.version);
  const [comparing, setComparing] = useState(false);
  const conflict = dirty && wf.version !== baseVersion && !saving;
  const close = () => {
    if (!saving && (!dirty || window.confirm("Discard your unsaved workflow changes?"))) onClose();
  };

  useEffect(() => {
    if (dirty || saving) return;
    setInvalidJSON(false);
    setDef(initial.def);
    setParseErr(initial.err);
    setYamlText(wf.source);
    setBaseVersion(wf.version);
    setSelectedStepID(null);
    setComparing(false);
    setSaveErr("");
  }, [dirty, saving, initial, wf.source, wf.version]);

  useEffect(() => {
    if (!dirty) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  // ─── State mutators ──────────────────────────────────────────────

  const patchStep = (next: StepDef) => {
    if (!def) return;
    const idx = def.steps.findIndex((s) => s.id === selectedStepID);
    if (idx < 0) return;
    const steps = def.steps.slice();
    if (steps[idx].kind !== next.kind) setInvalidJSON(false);
    steps[idx] = next;
    const newDef = { ...def, steps };
    setDef(newDef);
    setDirty(true);
    // If the user renamed the step, follow the rename so the form
    // stays attached to the same row.
    if (next.id !== selectedStepID) setSelectedStepID(next.id);
    setYamlText(stringifyYAML(newDef));
  };

  const deleteStep = () => {
    if (invalidJSON && !window.confirm("Delete the step and discard its invalid JSON?")) return;
    setInvalidJSON(false);
    if (!def || !selectedStepID) return;
    const newDef = { ...def, steps: def.steps.filter((s) => s.id !== selectedStepID) };
    setDef(newDef);
    setSelectedStepID(null);
    setDirty(true);
    setYamlText(stringifyYAML(newDef));
  };

  const addStep = () => {
    if (!def) return;
    const id = uniqueStepID(def, "new_step");
    const newStep: StepDef = { id, kind: "emit", topic: "todo" };
    const newDef = { ...def, steps: [...def.steps, newStep] };
    setDef(newDef);
    setSelectedStepID(id);
    setDirty(true);
    setYamlText(stringifyYAML(newDef));
  };

  // YAML tab edits flow back through the parser so the graph stays
  // in sync (when the YAML is valid).
  const onYamlChange = (text: string) => {
    setYamlText(text);
    setDirty(true);
    const r = safeParseYAML(text);
    if (r.def) {
      setDef(r.def);
      setParseErr(null);
    } else {
      setParseErr(r.err);
    }
  };

  const save = async () => {
    if (!def || invalidJSON || conflict || saving) return;
    setSaving(true);
    setSaveErr("");
    try {
      const saved = await onSave(yamlText, baseVersion);
      setBaseVersion(saved.version);
      setDirty(false);
    } catch (e) {
      setSaveErr((e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const selectedStep = def && selectedStepID
    ? def.steps.find((s) => s.id === selectedStepID) || null
    : null;

  return (
    <div className="fixed inset-0 z-40 flex items-center justify-center" onClick={close}>
      <div className="absolute inset-0 bg-bg/80 backdrop-blur-sm" />
      <div
        className="relative bg-bg-card border border-border rounded-lg shadow-lg w-[95vw] h-[92vh] flex flex-col"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Toolbar */}
        <header className="px-4 py-3 border-b border-border flex items-center gap-3 shrink-0">
          <h2 className="text-text font-semibold truncate">{wf.name}</h2>
          <span className="text-text-dim text-xs">v{wf.version}</span>
          <span className={`text-[11px] px-2 py-0.5 rounded ${statusClass(wf.status)}`}>{wf.status}</span>
          <span className="text-text-dim text-xs">trigger: {wf.trigger_kind}</span>

          <div className="ml-auto flex items-center gap-1 border border-border rounded">
            <TabButton active={tab === "graph"} onClick={() => { if (!parseErr) setTab("graph"); }}>Edit</TabButton>
            <TabButton active={tab === "yaml"} onClick={() => { if (!invalidJSON) setTab("yaml"); }}>YAML</TabButton>
          </div>

          <button
            type="button"
            onClick={addStep}
            disabled={!def || !!parseErr || invalidJSON || saving}
            className="px-2 py-1 text-xs border border-border rounded text-text-muted hover:bg-bg-input disabled:opacity-50"
          >
            + Step
          </button>
          <button
            type="button"
            onClick={onRun}
            disabled={wf.status !== "active" || dirty}
            title={dirty ? "Save changes before running" : ""}
            className="px-3 py-1 text-sm border border-accent text-accent rounded disabled:opacity-50"
          >
            Run…
          </button>
          <button
            type="button"
            onClick={save}
            disabled={!dirty || !!parseErr || invalidJSON || conflict || saving}
            className="px-3 py-1 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50"
          >
            {saving ? "Saving…" : dirty ? "Save" : "Saved"}
          </button>
          <button onClick={close} disabled={saving} aria-label="Close workflow" className="text-text-muted hover:text-text text-xl leading-none ml-2">×</button>
        </header>

        {conflict && (
          <section role="alert" className="border-b border-border bg-bg-input px-4 py-3 text-sm">
            <div className="flex items-center gap-3 flex-wrap">
              <strong>Version {wf.version} was saved while you edited v{baseVersion}. Your draft is intact.</strong>
              <button className="text-accent" onClick={() => setComparing(!comparing)}>
                {comparing ? "Hide comparison" : "Compare versions"}
              </button>
            </div>
            {comparing && (
              <>
                <div className="grid grid-cols-2 gap-3 my-2">
                  {[["Your draft", yamlText], [`Latest saved v${wf.version}`, wf.source]].map(([label, text]) => (
                    <div className="min-w-0" key={label}>
                      <div className="mb-1 text-text-muted">{label}</div>
                      <pre className="max-h-40 overflow-auto bg-bg-card p-2 text-xs">{text}</pre>
                    </div>
                  ))}
                </div>
                <div className="flex gap-4">
                  <button className="text-accent" onClick={() => {
                    setBaseVersion(wf.version);
                    setSaveErr("");
                    setComparing(false);
                  }}>Keep draft for next save</button>
                  <button onClick={() => {
                    if (window.confirm("Discard your draft and load the saved version?")) setDirty(false);
                  }}>Discard draft and reload</button>
                </div>
              </>
            )}
          </section>
        )}

        {actionError && <p role="alert" className="text-red text-xs px-4 py-2">{actionError}</p>}
        {!conflict && (parseErr || saveErr) && (
          <div className="px-4 py-1.5 bg-red/10 border-b border-red/30 text-red text-xs">
            {parseErr ? `YAML parse: ${parseErr}` : saveErr}
          </div>
        )}

        {/* Body: graph (left) + side panel (right). YAML tab takes the full width. */}
        {invalidJSON && <div role="alert" className="px-4 py-2 text-red text-xs">Correct the invalid JSON before saving or switching steps.</div>}
        <fieldset disabled={saving} className="flex-1 flex min-w-0 min-h-0"
          onChange={event => {
            if (tab !== "graph") return;
            if (event.target instanceof HTMLTextAreaElement) setDirty(true);
            setInvalidJSON(!!event.currentTarget.querySelector("textarea:invalid"));
          }}>
          {tab === "graph" ? (
            <>
              <div className="flex-1 min-w-0 border-r border-border">
                {def ? (
                  <WorkflowGraph
                    def={def}
                    statuses={liveStatuses}
                    selectedID={selectedStepID}
                    onSelect={(id) => { if (!invalidJSON) setSelectedStepID(id); }}
                  />
                ) : (
                  <div className="p-6 text-text-muted text-sm">
                    Workflow source can't be parsed. Switch to the YAML tab to fix it.
                  </div>
                )}
              </div>
              <aside className="w-96 shrink-0 overflow-auto">
                {selectedStep ? (
                  <StepEditor
                    step={selectedStep}
                    targets={def?.steps.filter(s => s.id !== selectedStep.id).map(s => s.id) || []}
                    projectId={projectId}
                    onPatch={patchStep}
                    onDelete={deleteStep}
                  />
                ) : (
                  <RunsList
                    runs={runs}
                    headVersion={wf.version}
                    stages={stages}
                    stageFilter={runStageFilter}
                    onStageFilter={onRunStageFilter}
                    onOpenRun={onOpenRun}
                    onReplay={onReplay}
                    onCancel={onCancel}
                  />
                )}
              </aside>
            </>
          ) : (
            <textarea
              value={yamlText}
              onChange={(e) => onYamlChange(e.target.value)}
              className="flex-1 bg-bg-input border-0 p-4 text-text font-mono text-sm focus:outline-none resize-none"
              spellCheck={false}
            />
          )}
        </fieldset>
      </div>
    </div>
  );
}

function TabButton({ active, onClick, children }: { active: boolean; onClick: () => void; children: React.ReactNode }) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={
        "px-3 py-1 text-xs " +
        (active ? "bg-accent text-bg" : "text-text-muted hover:text-text")
      }
    >
      {children}
    </button>
  );
}

// StageBadges renders compact "name vN" pills; paused stages are
// muted and marked with a pause glyph (SVG, no emoji).
function StageBadges({ stages }: { stages: Stage[] }) {
  if (stages.length === 0) return <span className="text-text-dim text-xs">none</span>;
  return (
    <span className="flex flex-wrap gap-1">
      {stages.map((s) => (
        <span
          key={s.id}
          title={`${s.name}: version ${s.version}${s.previous_version ? ` (previous ${s.previous_version})` : ""} · ${s.status} · rev ${s.rev}`}
          className={
            "inline-flex items-center gap-1 text-xs px-1.5 rounded border border-border " +
            (s.status === "active" ? "text-text" : "text-text-dim")
          }
        >
          {s.status !== "active" && <PauseIcon />}
          {s.name}
          <span className="text-text-muted">v{s.version}</span>
        </span>
      ))}
    </span>
  );
}

function PauseIcon() {
  return (
    <svg width="10" height="10" viewBox="0 0 10 10" aria-label="paused" role="img">
      <rect x="2" y="1.5" width="2" height="7" rx="0.5" fill="currentColor" />
      <rect x="6" y="1.5" width="2" height="7" rx="0.5" fill="currentColor" />
    </svg>
  );
}

function StagesSummary({ stages, headVersion }: { stages: Stage[]; headVersion: number }) {
  if (stages.length === 0) {
    return (
      <p className="text-text-dim text-xs mb-4">
        No stages: events run the live definition (v{headVersion}).
      </p>
    );
  }
  return (
    <div className="mb-4">
      <h3 className="text-xs uppercase tracking-wide text-text-dim mb-2">Stages</h3>
      <ul className="flex flex-col gap-1">
        {stages.map((s) => (
          <li key={s.id} className="flex items-center gap-2 text-xs border border-border rounded px-2 py-1">
            <span className={s.status === "active" ? "text-text font-medium" : "text-text-dim font-medium"}>
              {s.name}
            </span>
            <span className="text-text-muted">v{s.version}</span>
            {s.version !== headVersion && (
              <span className="text-text-dim" title="Head (latest edit) is not live for this stage">
                head v{headVersion}
              </span>
            )}
            {s.status !== "active" && (
              <span className="inline-flex items-center gap-1 text-text-dim">
                <PauseIcon /> paused
              </span>
            )}
            {Object.keys(s.vars || {}).length > 0 && (
              <span className="text-text-dim ml-auto truncate" title={JSON.stringify(s.vars)}>
                {Object.keys(s.vars).length} var{Object.keys(s.vars).length === 1 ? "" : "s"}
              </span>
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}

function RunsList({
  runs,
  headVersion,
  stages,
  stageFilter,
  onStageFilter,
  onOpenRun,
  onReplay,
  onCancel,
}: {
  runs: Run[];
  headVersion: number;
  stages: Stage[];
  stageFilter: string;
  onStageFilter: (stage: string) => void;
  onOpenRun: (runID: number) => void;
  onReplay: (runID: number) => void;
  onCancel: (runID: number) => void;
}) {
  return (
    <div className="p-4">
      <StagesSummary stages={stages} headVersion={headVersion} />
      <div className="flex items-center gap-2 mb-3">
        <h3 className="text-xs uppercase tracking-wide text-text-dim">
          Recent runs ({runs.length})
        </h3>
        {stages.length > 0 && (
          <select
            value={stageFilter}
            onChange={(e) => onStageFilter(e.target.value)}
            className="ml-auto bg-bg-input border border-border rounded px-1 py-0.5 text-xs"
            title="Filter runs by stage"
          >
            <option value="">all stages</option>
            {stages.map((s) => (
              <option key={s.id} value={s.name}>
                {s.name}
              </option>
            ))}
          </select>
        )}
      </div>
      {runs.length === 0 ? (
        <p className="text-text-muted text-sm">No runs yet. Click Run… in the toolbar to fire one.</p>
      ) : (
        <ul className="flex flex-col gap-2">
          {runs.map((r) => (
            <li key={r.id} className="border border-border rounded p-2 flex flex-col gap-1">
              <div className="flex items-center gap-2">
                <span className={`text-[10px] px-1.5 py-0.5 rounded ${statusClass(r.status)}`}>
                  {r.status}
                </span>
                <span className="text-text-muted text-xs">{fmtTime(r.started_at)}</span>
                {r.stage && (
                  <span className="text-xs px-1 rounded border border-border text-text-muted" title={`stage ${r.stage}, version ${r.workflow_version}`}>
                    {r.stage} v{r.workflow_version}
                  </span>
                )}
                <span className="text-text-dim text-xs ml-auto">{fmtDuration(r.duration_ms)}</span>
              </div>
              {r.error && (
                <p className="text-red text-xs truncate" title={r.error}>{r.error}</p>
              )}
              <div className="flex gap-2 mt-1">
                <button
                  type="button"
                  onClick={() => onOpenRun(r.id)}
                  className="text-accent text-xs hover:underline"
                >
                  Trace
                </button>
                {["running", "pending", "cancelling"].includes(r.status) ? (
                  <button type="button" className="text-red text-xs" disabled={r.status === "cancelling"}
                    onClick={() => onCancel(r.id)}>{r.status === "cancelling" ? "Cancelling…" : "Cancel run"}</button>
                ) : <button
                  type="button"
                  onClick={() => onReplay(r.id)}
                  className="text-text-muted text-xs hover:text-text"
                >
                  Replay
                </button>}
              </div>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

// ─── YAML helpers ──────────────────────────────────────────────────

function safeParseYAML(src: string): { def: WorkflowDef | null; err: string | null } {
  if (!src || src.trim() === "") return { def: null, err: "empty source" };
  try {
    const parsed = parseYAML(src);
    if (!parsed || typeof parsed !== "object") return { def: null, err: "source must be an object" };
    const def = parsed as WorkflowDef;
    if (!Array.isArray(def.steps)) return { def: null, err: "missing steps array" };
    if (def.steps.some(step => !step || typeof step !== "object" ||
        typeof step.id !== "string" || typeof step.kind !== "string")) {
      return { def: null, err: "Each step needs a text id and kind." };
    }
    return { def, err: null };
  } catch (e) {
    return { def: null, err: (e as Error).message };
  }
}

function uniqueStepID(def: WorkflowDef, base: string): string {
  const existing = new Set(def.steps.map((s) => s.id));
  if (!existing.has(base)) return base;
  for (let i = 2; i < 1000; i++) {
    const candidate = `${base}_${i}`;
    if (!existing.has(candidate)) return candidate;
  }
  return base + "_" + Date.now();
}

// ─── Run trace modal ───────────────────────────────────────────────

function RunTrace({ run, onClose }: { run: Run; onClose: () => void }) {
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center" onClick={onClose}>
      <div className="absolute inset-0 bg-bg/80 backdrop-blur-sm" />
      <div
        className="relative bg-bg-card border border-border rounded-lg shadow-lg max-w-3xl w-full mx-4 overflow-auto flex flex-col max-h-[90vh] p-5 gap-3"
        onClick={(e) => e.stopPropagation()}
      >
        <header className="flex items-start gap-3">
          <div className="flex-1 min-w-0">
            <div className="flex items-center gap-2 mb-1">
              <h2 className="text-lg text-text font-semibold truncate">
                {run.workflow_name} run #{run.id}
              </h2>
              <span className={`text-[11px] px-2 py-0.5 rounded ${statusClass(run.status)}`}>
                {run.status}
              </span>
            </div>
            <p className="text-text-muted text-sm">
              {fmtTime(run.started_at)} · {fmtDuration(run.duration_ms)} · trigger {run.trigger_kind}
            </p>
          </div>
          <button onClick={onClose} className="text-text-muted hover:text-text text-xl leading-none">
            ×
          </button>
        </header>

        {run.error && (
          <div className="text-red text-sm bg-red/10 border border-red/30 rounded p-2">
            {run.error}
          </div>
        )}

        <section>
          <h3 className="text-xs uppercase tracking-wide text-text-dim mb-2">Step trace</h3>
          {!run.steps || run.steps.length === 0 ? (
            <p className="text-text-muted text-sm">No steps recorded.</p>
          ) : (
            <ol className="flex flex-col gap-2">
              {run.steps.map((s, i) => (
                <StepRow key={s.id} step={s} index={i + 1} />
              ))}
            </ol>
          )}
        </section>

        {run.input_json && (
          <section>
            <h3 className="text-xs uppercase tracking-wide text-text-dim mb-2">Input</h3>
            <pre className="text-[11px] bg-bg-input border border-border rounded p-3 overflow-auto whitespace-pre-wrap max-h-32">
              {prettyJSON(run.input_json)}
            </pre>
          </section>
        )}
      </div>
    </div>
  );
}

function StepRow({ step, index }: { step: StepExecution; index: number }) {
  const [expanded, setExpanded] = useState(false);
  return (
    <li className="border border-border rounded">
      <button
        type="button"
        onClick={() => setExpanded(!expanded)}
        className="w-full flex items-center gap-3 px-3 py-2 text-left hover:bg-bg-input/50"
      >
        <span className="text-text-dim text-xs w-6">{index}.</span>
        <span className="text-text font-medium flex-1 truncate">{step.step_id}</span>
        <span className="text-text-dim text-xs w-16">{step.step_kind}</span>
        <span className={`text-[10px] px-1.5 py-0.5 rounded ${statusClass(step.status)}`}>
          {step.status}
        </span>
        <span className="text-text-muted text-xs w-16 text-right">{fmtDuration(step.duration_ms)}</span>
        {step.attempt > 1 && (
          <span className="text-text-dim text-xs">attempt {step.attempt}</span>
        )}
      </button>
      {expanded && (
        <div className="border-t border-border p-3 flex flex-col gap-2 bg-bg/40">
          {step.error && (
            <div>
              <div className="text-text-dim text-[10px] uppercase tracking-wide mb-1">Error</div>
              <pre className="text-[11px] text-red whitespace-pre-wrap">{step.error}</pre>
            </div>
          )}
          {step.input_json && (
            <div>
              <div className="text-text-dim text-[10px] uppercase tracking-wide mb-1">Input</div>
              <pre className="text-[11px] bg-bg-input border border-border rounded p-2 overflow-auto whitespace-pre-wrap max-h-32">
                {prettyJSON(step.input_json)}
              </pre>
            </div>
          )}
          {step.output_json && (
            <div>
              <div className="text-text-dim text-[10px] uppercase tracking-wide mb-1">Output</div>
              <pre className="text-[11px] bg-bg-input border border-border rounded p-2 overflow-auto whitespace-pre-wrap max-h-32">
                {prettyJSON(step.output_json)}
              </pre>
            </div>
          )}
        </div>
      )}
    </li>
  );
}

function prettyJSON(s?: string): string {
  if (!s) return "";
  try {
    return JSON.stringify(JSON.parse(s), null, 2);
  } catch {
    return s;
  }
}

// ─── Run-with-input modal ──────────────────────────────────────────

function RunInputModal({
  wf,
  onClose,
  onRun,
}: {
  wf: Workflow;
  onClose: () => void;
  onRun: (input: unknown) => Promise<void>;
}) {
  const [text, setText] = useState("{}");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const fire = async () => {
    setErr("");
    let parsed: unknown;
    try {
      parsed = text.trim() === "" ? null : JSON.parse(text);
    } catch (e) {
      setErr("Input must be valid JSON: " + (e as Error).message);
      return;
    }
    setBusy(true);
    try {
      await onRun(parsed);
    } catch (error) {
      setErr((error as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center" onClick={onClose}>
      <div className="absolute inset-0 bg-bg/80 backdrop-blur-sm" />
      <div
        className="relative bg-bg-card border border-border rounded-lg shadow-lg max-w-xl w-full mx-4 overflow-auto flex flex-col max-h-[80vh] p-4 gap-3"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between">
          <div className="text-text font-medium">Run {wf.name} · Head v{wf.version}</div>
          <button onClick={onClose} className="text-text-muted hover:text-text">
            ×
          </button>
        </div>
        <label className="text-xs uppercase tracking-wide text-text-dim">Input (JSON)</label>
        <textarea
          value={text}
          onChange={(e) => setText(e.target.value)}
          className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm font-mono min-h-[160px]"
          placeholder='{"customer_id": 123}'
        />
        <p className="text-text-dim text-xs">
          Available in steps as <code className="text-accent">{"{{ input.* }}"}</code>.
        </p>
        {err && <div className="text-red text-xs">{err}</div>}
        <div className="flex gap-2 justify-end mt-1">
          <button type="button" onClick={onClose} className="px-3 py-1.5 text-sm text-text-muted">
            {busy ? "Hide while running" : "Cancel"}
          </button>
          <button
            type="button"
            onClick={fire}
            disabled={busy}
            className="px-3 py-1.5 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50"
          >
            {busy ? "Running…" : "Run"}
          </button>
        </div>
      </div>
    </div>
  );
}
