// FunctionsPanel — native React panel for the functions app.
//
// A function is a thin definition that points at an immutable, built
// version. The panel lists functions, creates them (which deploys
// v1), deploys new versions, rolls back, and runs an inline invoke
// console against the active version. Loaded by the dashboard via
// dynamic import; uses host React via importmap; talks to the
// functions sidecar through /api/apps/functions/* with same-origin
// cookies.

import { useCallback, useEffect, useRef, useState } from "react";
import { FunctionActivityView } from "./FunctionActivityView";
import { PerformanceView, timingText } from "./PerformanceView";
import { FunctionList, type ListFilter } from "./FunctionList";
import { Badge, Tabs, ago, exactTime, inputCls as searchCls, percent, primaryButtonCls, buttonCls } from "./common";

// Inlined SDK app-event subscription. Each app ships its own copy
// because panels are bundled standalone and apps install independently.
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

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}

type Status = "active" | "disabled";
type InvStatus = "ok" | "error" | "timeout" | "canceled" | "upstream_timeout" | "running";
type BuildStatus = "pending" | "building" | "ready" | "failed";

interface RuntimeReadiness {state:"preparing"|"prepared"|"ready"|"failed"|"inactive";error?:string;build_ms:number;worker_start_ms:number;boot_validated:boolean;warm_workers:number}
type WorkerIsolation = "function_version" | "invocation" | "authenticated_invocation";
type StoreResponses = "auto" | "never" | "errors_only" | "always";
type Capture = "full" | "metadata" | "none";
interface FunctionRow {
 worker_isolation?: WorkerIsolation;
 store_responses?: StoreResponses;
 capture?: Capture;
 limits?: Record<string,any>;
 runtime_readiness?:RuntimeReadiness;
  id: number;
  name: string;
  runtime: string;
  source_kind: "inline" | "repo";
  source?: string;
  repo_id?: number;
  repo_path?: string;
  timeout_ms: number;
  max_memory_mb: number;
  status: Status;
  env?: Record<string,string>;
  access?: {apps: string[]; integrations: string[]};
  function_url?: FunctionURLConfig;
  active_version_id?: number;
  stages?: Stage[];
}

// A named stage (staging, production, ...) pointing at one version with
// its own vars / access / limits overrides. Read-only in the panel; stages
// are managed through the functions_stage_* tools.
interface Stage {
  id: number;
  name: string;
  version_id: number;
  version: number;
  previous_version?: number;
  vars?: Record<string, string>;
  access?: { apps: string[]; integrations: string[] };
  limits?: Record<string, unknown>;
  status: "active" | "paused";
  rev: number;
  updated_at?: string;
}

interface FunctionURLConfig {
  enabled: boolean;
  token?: string;
  allowed_methods?: string[];
  cors?: boolean;
}

interface Version {
  id: number;
  function_id: number;
  version: number;
  source_kind: "inline" | "repo";
  source?: string;
  repo_id?: number;
  repo_path?: string;
  package_json?: string;
  build_status: BuildStatus;
  build_log?: string;
  created_at?: string;
}

interface Invocation {
 details_expired?: boolean;
 resources?: CallResources;
 build_ms?:number;queue_ms?:number;cold_start_ms?:number;execution_ms?:number;
  id: number;
  function_id: number;
  started_at: string;
  finished_at?: string;
  duration_ms: number;
  status: InvStatus;
  exit_code: number;
  trigger_kind: string;
  event_json?: string;
  response_body?: string;
  response_bytes?: number;
  response_omitted?: string;
  capture?: string;
  payload_note?: string;
  stderr?: string;
  error?: string;
}

interface Example {
  name: string;
  runtime: string;
  source: string;
  description?: string;
}

const API = "/api/apps/functions";

// Starter handlers shown in the create dialog.
const SAMPLE_HANDLER =
  `export default async function handler(event, context) {\n` +
  `  // event: the JSON payload.\n` +
  `  // context.call(app, tool, input) reaches sibling Apteva apps.\n` +
  `  // context.integration(slug|id, tool, input) reaches an integration\n` +
  `  // connection in this project, e.g.:\n` +
  `  //   await context.integration("pushover", "pushover_send_notification",\n` +
  `  //     { message: "hi" });\n` +
  `  // Return any JSON.\n` +
  `  return { hello: event?.name ?? "world" };\n` +
  `}`;

const SAMPLE_GO =
  "// Go: package main + a Handle func. The harness supplies main()\n" +
  "// and the Context type — don't write your own main().\n" +
  "package main\n\n" +
  "import \"encoding/json\"\n\n" +
  "func Handle(event json.RawMessage, ctx *Context) (any, error) {\n" +
  "\tvar e struct{ Name string `json:\"name\"` }\n" +
  "\t_ = json.Unmarshal(event, &e)\n" +
  "\tif e.Name == \"\" { e.Name = \"world\" }\n" +
  "\treturn map[string]any{\"hello\": e.Name}, nil\n" +
  "}";

function fnStatusTone(s: Status): string {
  return s === "active" ? "bg-green/15 text-green" : "bg-border text-text-muted";
}

function invStatusTone(s: InvStatus): string {
  switch (s) {
    case "ok":      return "bg-green/15 text-green";
    case "error":   return "bg-red/15 text-red";
    case "upstream_timeout":
    case "timeout": return "bg-blue/15 text-blue";
    default:        return "bg-border text-text-muted";
  }
}

function buildStatusTone(s: BuildStatus): string {
  switch (s) {
    case "ready":    return "bg-green/15 text-green";
    case "failed":   return "bg-red/15 text-red";
    case "building": return "bg-blue/15 text-blue";
    default:         return "bg-border text-text-muted";
  }
}

type ApiFn = <T,>(method: string, path: string, body?: unknown, extra?: Record<string, string>, signal?: AbortSignal) => Promise<T>;

const FUNCTION_URL_METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE"] as const;

interface ServerSettings {
  public_url?: {
    effective?: string;
  };
}

function functionURLMethods(cfg?: FunctionURLConfig): string[] {
  return cfg?.allowed_methods?.length ? cfg.allowed_methods : ["POST"];
}

function externalBaseURL(publicBaseURL: string): string {
  const base = publicBaseURL.trim() || window.location.origin;
  return base.replace(/\/+$/, "");
}

function functionURLPath(
  fn: FunctionRow,
  withParams: (extra?: Record<string, string>) => string,
  publicBaseURL: string,
): string {
  const token = fn.function_url?.token;
  if (!token) return "";
  return `${externalBaseURL(publicBaseURL)}${API}/url/${encodeURIComponent(fn.name)}/${encodeURIComponent(token)}?${withParams()}`;
}

// handleCodeTab makes Tab insert two spaces in a code textarea
// (instead of moving focus). Uses execCommand("insertText") when
// available so the textarea's native undo history survives the
// edit; falls back to a manual splice otherwise.
function handleCodeTab(
  e: { key: string; preventDefault: () => void; currentTarget: HTMLTextAreaElement },
  current: string,
  setValue: (v: string) => void,
) {
  if (e.key !== "Tab") return;
  e.preventDefault();
  let ok = false;
  try { ok = document.execCommand("insertText", false, "  "); } catch {}
  if (ok) return;
  const ta = e.currentTarget;
  const start = ta.selectionStart;
  const end = ta.selectionEnd;
  setValue(current.substring(0, start) + "  " + current.substring(end));
  requestAnimationFrame(() => {
    ta.selectionStart = ta.selectionEnd = start + 2;
  });
}

export default function FunctionsPanel({ projectId, installId }: NativePanelProps) {
  const [functions, setFunctions] = useState<FunctionRow[]>([]);
  const [listFilter, setListFilter] = useState<ListFilter>("all");
  const [tab, setTab] = useState<PanelTab>(() => initialTab());
  const [search, setSearch] = useState("");
  const [listRevision, setListRevision] = useState(0);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [detail, setDetail] = useState<FunctionRow | null>(null);
  const [versions, setVersions] = useState<Version[]>([]);
  const [invocations, setInvocations] = useState<Invocation[]>([]);
  const [error, setError] = useState("");
  const [creating, setCreating] = useState(false);
  const [publicBaseURL, setPublicBaseURL] = useState("");
  const [activityRevision, setActivityRevision] = useState(0);

  const withParams = useCallback(
    (extra: Record<string, string> = {}) => {
      const u = new URLSearchParams({
        project_id: projectId,
        install_id: String(installId),
        ...extra,
      });
      return u.toString();
    },
    [projectId, installId],
  );

  const api: ApiFn = useCallback(
    async <T,>(method: string, path: string, body?: unknown, extra: Record<string, string> = {}, signal?: AbortSignal): Promise<T> => {
      const res = await fetch(`${API}${path}?${withParams(extra)}`, {
        method,
        signal,
        credentials: "same-origin",
        headers: body ? { "Content-Type": "application/json" } : {},
        body: body ? JSON.stringify(body) : undefined,
      });
      if (!res.ok) throw new Error(`${res.status}: ${await res.text().catch(() => "")}`);
      return res.json();
    },
    [withParams],
  );

  const detailGeneration = useRef(0);
  const listGeneration = useRef(0);
  const [listLoaded, setListLoaded] = useState(false);
  const loadList = useCallback(async () => {
    const generation = ++listGeneration.current;
    try {
      const extra: Record<string, string> = {};
      const rows: FunctionRow[] = [];
      let cursor = "";
      do {
        const r = await api<{functions?: FunctionRow[]; next_cursor?: string}>("GET", "/functions", undefined, {...extra, cursor});
        if(generation !== listGeneration.current) return;
        rows.push(...(r.functions || [])); cursor = r.next_cursor || "";
      } while(cursor);
      setFunctions(rows);
      setError("");
      setListLoaded(true);
    } catch (e) {
      if(generation !== listGeneration.current) return;
      setError((e as Error).message);
      setListLoaded(true);
    }
  }, [api]);

  const loadDetail = useCallback(
    async (id: number) => {
      const generation = ++detailGeneration.current;
      try {
        const [f, v, r] = await Promise.all([
          api<{ function: FunctionRow }>("GET", `/functions/${id}`, undefined, {include_secrets:"1"}),
          (async () => { const versions: Version[]=[]; let cursor=""; do { const page=await api<{versions?:Version[]; next_cursor?:string}>("GET", `/functions/${id}/versions`, undefined, {cursor}); versions.push(...(page.versions||[]));cursor=page.next_cursor||""; } while(cursor && generation === detailGeneration.current); return {versions}; })(),
          api<{ invocations?: Invocation[] }>("GET", `/functions/${id}/invocations`),
        ]);
        if(generation !== detailGeneration.current) return;
        setDetail(f.function);
        setVersions(v.versions || []);
        setInvocations(r.invocations || []);
      } catch (e) {
        if(generation !== detailGeneration.current) return;
        setDetail(null);
        setError((e as Error).message);
      }
    },
    [api],
  );

  useEffect(() => { loadList(); }, [loadList]);
  const preparing = functions.some(f=>f.status==="active" && f.runtime_readiness?.state==="preparing");
  useEffect(()=>{if(!preparing)return;const timer=setInterval(()=>{if(document.visibilityState!=="hidden")loadList();},2000);return()=>clearInterval(timer);},[preparing,loadList]);
  useEffect(() => { ++detailGeneration.current; ++listGeneration.current; setListLoaded(false); setSelectedId(null);setDetail(null);setVersions([]);setInvocations([]);loadList();return()=>{++detailGeneration.current;++listGeneration.current;}; }, [projectId, installId]);

  useEffect(() => {
    let cancelled = false;
    fetch("/api/settings/server", { credentials: "same-origin" })
      .then((res) => (res.ok ? res.json() : null))
      .then((data: ServerSettings | null) => {
        if (!cancelled) setPublicBaseURL(data?.public_url?.effective || "");
      })
      .catch(() => {
        if (!cancelled) setPublicBaseURL("");
      });
    return () => { cancelled = true; };
  }, []);

  useAppEvents("functions", projectId, (ev) => {
    if (
      ev.topic === "function.created" ||
      ev.topic === "function.updated" ||
      ev.topic === "function.deployed" ||
      ev.topic === "function.deleted"
    ) {
      loadList();
      if (selectedId) loadDetail(selectedId);
    }
    if (ev.topic === "invocation.started" || ev.topic === "invocation.completed") {
      setActivityRevision((revision) => revision + 1);
    }
  });

  const select = (id: number) => {
    setDetail(null);
    setSelectedId(id);
    loadDetail(id);
  };

  const closeDetail = () => {
    ++detailGeneration.current;
    setSelectedId(null);
    setDetail(null);
    setVersions([]);
    setInvocations([]);
  };

  const refreshDetail = useCallback(async () => {
    if (selectedId) await loadDetail(selectedId);
    await loadList();
  }, [selectedId, loadDetail, loadList]);

  const activeVersionNo = (f: FunctionRow): string => {
    const v = versions.find((x) => x.id === f.active_version_id);
    return v ? `v${v.version}` : f.active_version_id ? "…" : "—";
  };

  const openTab = (next: PanelTab) => {
    closeDetail();
    setTab(next);
    try { window.localStorage.setItem(TAB_KEY, next); } catch {}
  };

  return (
    <div className="h-full flex flex-col">
      <header className="px-6 py-3 border-b border-border flex flex-wrap items-center gap-3">
        <h1 className="text-text font-medium">Functions</h1>
        <span className="text-text-dim text-xs">
          {functions.length} function{functions.length !== 1 ? "s" : ""}
        </span>
        <input
          type="search"
          aria-label="Search functions"
          placeholder="Search functions"
          value={search}
          onChange={(e) => { setSearch(e.target.value); if (tab !== "functions" || detail) openTab("functions"); }}
          className={`${searchCls} w-full sm:w-64`}
        />
        <button type="button" onClick={() => { void loadList(); setListRevision(n => n + 1); }} className={`${buttonCls} ml-auto`}>Refresh</button>
        <button type="button" onClick={() => setCreating(true)} className={primaryButtonCls}>+ New function</button>
      </header>
      <nav className="px-6 border-b border-border">
        <Tabs label="Functions sections" value={tab} onChange={openTab} tabs={[
          ["functions", "Functions"],
          ["activity", "Activity"],
          ["performance", "Performance"],
        ]} />
      </nav>

      <main className="flex-1 overflow-auto">
        {error && <div role="alert" className="px-6 py-3 text-red text-sm">{error}</div>}
        {detail ? (
          <FunctionPage
            key={`${projectId}:${installId}:${detail.id}`}
            onDeleted={loadList}
            fn={detail}
            versions={versions}
            invocations={invocations}
            api={api}
            activeVersionNo={activeVersionNo(detail)}
            onClose={closeDetail}
            onChanged={refreshDetail}
            withParams={withParams}
            publicBaseURL={publicBaseURL}
          />
        ) : selectedId ? (
          <p role="status" className="px-6 py-6 text-sm text-text-muted">Loading function…</p>
        ) : tab === "functions" && !listLoaded ? (
          <p role="status" className="px-6 py-6 text-sm text-text-muted">Loading functions…</p>
        ) : tab === "functions" ? (
          <FunctionList
            key={`list:${projectId}:${installId}`}
            api={api}
            functions={functions}
            search={search}
            refreshToken={listRevision}
            onSelect={select}
            onCreate={() => setCreating(true)}
            filter={listFilter}
            onFilter={setListFilter}
          />
        ) : tab === "activity" ? (
          <FunctionActivityView
            key={`activity:${projectId}:${installId}`}
            api={api}
            functions={functions}
            refreshToken={activityRevision}
            onSelectFunction={select}
            renderInvocation={id => <LoadedInvocation id={id} api={api} />}
          />
        ) : (
          <>
            <PerformanceView key={`performance:${projectId}:${installId}`} api={api} functions={functions} onSelect={select} renderInvocation={id => <LoadedInvocation id={id} api={api} />} />
            <CapacityView api={api} />
          </>
        )}
      </main>

      {creating && (
        <CreateFunctionDialog
          onClose={() => setCreating(false)}
          onCreated={async () => {
            setCreating(false);
            await loadList();
          }}
          api={api}
        />
      )}
    </div>
  );
}

type PanelTab = "functions" | "activity" | "performance";
const TAB_KEY = "apteva.functions.tab";
function initialTab(): PanelTab {
  try {
    const params = new URLSearchParams(window.location.search);
    if (params.get("invocation_id") || params.get("status")) return "activity";
    const saved = window.localStorage.getItem(TAB_KEY);
    if (saved === "functions" || saved === "activity" || saved === "performance") return saved;
  } catch {}
  return "functions";
}

// ─── Function page ────────────────────────────────────────────────────

type FunctionSection = "overview" | "code" | "stages" | "settings" | "test";

interface FunctionMetrics { calls: number; completed: number; errors: number; error_rate: number; p95_duration_ms: number | null; avg_duration_ms: number | null }

function CopyButton({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return <button type="button" aria-label={label} className="text-accent hover:underline" onClick={async () => {
    try { await navigator.clipboard.writeText(text); setCopied(true); window.setTimeout(() => setCopied(false), 1500); } catch {}
  }}>{copied ? "Copied" : "Copy"}</button>;
}

function FunctionPage({
  fn, versions, invocations, api, activeVersionNo, onClose, onChanged, onDeleted, withParams, publicBaseURL,
}: {
  fn: FunctionRow;
  versions: Version[];
  invocations: Invocation[];
  api: ApiFn;
  activeVersionNo: string;
  onDeleted: () => void | Promise<void>;
  onClose: () => void;
  onChanged: () => void | Promise<void>;
  withParams: (extra?: Record<string, string>) => string;
  publicBaseURL: string;
}) {
  const [section, setSection] = useState<FunctionSection>("overview");
  const [metrics, setMetrics] = useState<FunctionMetrics | null>(null);
  const [confirming, setConfirming] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [deploying, setDeploying] = useState(false);
  const [expanded, setExpanded] = useState<number | null>(null);
  const [busy, setBusy] = useState("");

  const handleToggleStatus = async () => {
    const next: Status = fn.status === "active" ? "disabled" : "active";
    try {
      await api("PATCH", `/functions/${fn.id}`, { status: next });
      await onChanged();
    } catch (e) {
      setBusy("status: " + (e as Error).message);
    }
  };

  const handleDelete = async () => {
    setDeleting(true);
    try {
      await api("DELETE", `/functions/${fn.id}`);
      onClose();
      await onDeleted();
    } catch (e) {
      setBusy("delete: " + (e as Error).message);
    } finally {
      setDeleting(false);
      setConfirming(false);
    }
  };

  const handleRollback = async (version: number) => {
    try {
      await api("POST", `/functions/${fn.id}/rollback`, { version });
      await onChanged();
    } catch (e) {
      setBusy(`rollback to v${version}: ` + (e as Error).message);
    }
  };

  useEffect(() => {
    let live = true;
    api<{ functions?: FunctionMetrics[] }>("GET", "/performance", undefined, { window: "24h", id: String(fn.id) })
      .then(r => { if (live) setMetrics(r.functions?.[0] || { calls: 0, completed: 0, errors: 0, error_rate: 0, p95_duration_ms: null, avg_duration_ms: null }); })
      .catch(() => { if (live) setMetrics(null); });
    return () => { live = false; };
  }, [api, fn.id, invocations.length]);

  const endpoint = `POST /api/apps/functions/fn/${fn.name}`;
  const activeVersion = versions.find(v => v.id === fn.active_version_id);
  const source = activeVersion?.source || fn.source || "";
  const lastCall = invocations[0]?.started_at;
  const failedBuilds = versions.filter(v => v.build_status === "failed");
  const stat = (label: string, value: string, note?: string, tone = "text-text") => (
    <div key={label} className="rounded border border-border p-3">
      <div className="text-xs text-text-muted">{label}</div>
      <div className={`mt-1 text-lg ${tone}`}>{value}</div>
      {note && <div className="text-xs text-text-dim">{note}</div>}
    </div>
  );

  return (
    <div className="px-6 py-4 space-y-4" aria-label={`Function ${fn.name}`}>
      <button type="button" onClick={onClose} className="text-sm text-text-muted hover:text-text">← All functions</button>
      <header className="flex flex-wrap items-start gap-3">
        <div className="flex-1 min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="text-lg text-text font-semibold truncate">{fn.name}</h2>
            <Badge tone={fn.status === "active" ? "green" : "muted"}>{fn.status}</Badge>
            <Badge tone="muted">{fn.runtime}</Badge>
            <Badge tone="accent">{activeVersionNo} live</Badge>
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-text-dim">
            <code className="font-mono">{endpoint}</code>
            <CopyButton text={endpoint} label="Copy endpoint" />
            <span>· timeout {(fn.timeout_ms / 1000).toFixed(0)} s · memory {fn.max_memory_mb} MB</span>
          </div>
          {fn.function_url?.enabled && fn.function_url.token && (
            <div className="mt-1 flex items-center gap-2 text-xs text-text-dim min-w-0">
              <code className="font-mono truncate">URL {functionURLPath(fn, withParams, publicBaseURL)}</code>
              <CopyButton text={functionURLPath(fn, withParams, publicBaseURL)} label="Copy function URL" />
            </div>
          )}
        </div>
        <div className="flex items-center gap-2">
          <button type="button" className={buttonCls} onClick={() => setSection("test")}>Invoke</button>
          <button type="button" className={primaryButtonCls} onClick={() => setDeploying(true)}>Deploy new version</button>
        </div>
      </header>

      {busy && <div role="alert" className="text-red text-xs">{busy}</div>}

      <div className="border-b border-border">
        <Tabs label="Function sections" value={section} onChange={setSection} tabs={[
          ["overview", "Overview"],
          ["code", "Code & versions"],
          ["stages", `Stages (${(fn.stages || []).length})`],
          ["settings", "Settings"],
          ["test", "Test"],
        ]} />
      </div>

      {section === "overview" && <div className="space-y-4">
        <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
          {stat("Calls, last 24 h", metrics ? metrics.calls.toLocaleString() : "—")}
          {stat("Errors", metrics ? metrics.errors.toLocaleString() : "—", metrics && metrics.completed ? `${percent(metrics.error_rate)} of completed calls` : undefined, metrics?.errors ? "text-red" : "text-text")}
          {stat("p95 time", timingText(metrics?.p95_duration_ms), metrics?.avg_duration_ms != null ? `average ${timingText(metrics.avg_duration_ms)}` : undefined)}
          {stat("Last call", lastCall ? ago(lastCall) : "Never", exactTime(lastCall) || undefined)}
        </div>
        <RuntimePreparation fn={fn} api={api} onChanged={onChanged}/>
        <section>
          <h3 className="text-sm text-text font-medium mb-2">Recent calls</h3>
          {invocations.length === 0 ? (
            <p className="text-text-muted text-sm">No invocations yet.</p>
          ) : (
            <table className="w-full text-sm">
              <thead className="text-text-dim text-xs bg-bg-input">
                <tr>
                  <th className="text-left px-3 py-2 font-normal">Started</th>
                  <th className="text-left px-3 py-2 font-normal w-24">Trigger</th>
                  <th className="text-left px-3 py-2 font-normal w-20">Duration</th>
                  <th className="text-left px-3 py-2 font-normal w-24">Status</th>
                  <th className="text-left px-3 py-2 font-normal w-16">Exit</th>
                </tr>
              </thead>
              <tbody>
                {invocations.flatMap((inv) => {
                  const rows = [
                    <tr
                      key={inv.id}
                      onClick={() => setExpanded(expanded === inv.id ? null : inv.id)}
                      className="border-t border-border cursor-pointer hover:bg-bg-input/50"
                    >
                      <td className="px-3 py-2 text-text-muted whitespace-nowrap" title={exactTime(inv.started_at)}>{ago(inv.started_at)}</td>
                      <td className="px-3 py-2 text-text-dim text-xs">{inv.trigger_kind}</td>
                      <td className="px-3 py-2 text-text-muted whitespace-nowrap">{timingText(inv.duration_ms)}<div className="text-xs text-text-dim">Execution {timingText(inv.execution_ms ?? 0)}</div></td>
                      <td className="px-3 py-2">
                        <span className={`text-xs px-2 py-0.5 rounded ${invStatusTone(inv.status)}`}>
                          {({ canceled: "Caller canceled", upstream_timeout: "Upstream timeout", timeout: "Function timeout" } as Partial<Record<InvStatus, string>>)[inv.status] || inv.status}
                        </span>
                      </td>
                      <td className="px-3 py-2 text-text-muted">{inv.exit_code}</td>
                    </tr>,
                  ];
                  if (expanded === inv.id) {
                    rows.push(
                      <tr key={inv.id + "-detail"} className="border-t border-border bg-bg-input/30">
                        <td colSpan={5} className="px-3 py-2">
                          <LoadedInvocation inv={inv} api={api} />
                        </td>
                      </tr>,
                    );
                  }
                  return rows;
                })}
              </tbody>
            </table>
          )}
        </section>
      </div>}

      {section === "code" && <div className="space-y-4">
        <section>
          <div className="flex items-center gap-2 mb-2">
            <h3 className="text-sm text-text font-medium">Live code {activeVersionNo !== "—" && <span className="text-text-dim font-normal">({activeVersionNo})</span>}</h3>
            <button type="button" onClick={() => setDeploying(true)} className={`${primaryButtonCls} ml-auto`}>Deploy new version</button>
          </div>
          {fn.source_kind === "repo"
            ? <p className="text-sm text-text-muted">Deployed from a repository{fn.repo_path ? `: ${fn.repo_path}` : ""}.</p>
            : source
              ? <pre className="overflow-auto rounded border border-border bg-bg-input p-3 text-xs font-mono text-text" style={{ maxHeight: "28rem" }}>{source}</pre>
              : <p className="text-sm text-text-muted">No source available.</p>}
        </section>
        {failedBuilds.map(v => <details key={v.id} className="rounded border border-border p-3 text-xs"><summary className="cursor-pointer text-red">v{v.version} build failed</summary><pre className="mt-2 whitespace-pre-wrap overflow-auto text-text-muted" style={{ maxHeight: "10rem" }}>{v.build_log || "No diagnostics available"}</pre></details>)}
        <section>
          <h3 className="text-sm text-text font-medium mb-2">Versions ({versions.length})</h3>
          {versions.length === 0 ? (
            <p className="text-text-muted text-sm">No versions.</p>
          ) : (
            <table className="w-full text-sm">
              <thead className="text-text-dim text-xs bg-bg-input">
                <tr>
                  <th className="text-left px-3 py-2 font-normal w-20">Version</th>
                  <th className="text-left px-3 py-2 font-normal w-24">Build</th>
                  <th className="text-left px-3 py-2 font-normal w-20">Deps</th>
                  <th className="text-left px-3 py-2 font-normal">Deployed</th>
                  <th className="text-left px-3 py-2 font-normal w-28"></th>
                </tr>
              </thead>
              <tbody>
                {versions.map((v) => {
                  const isActive = v.id === fn.active_version_id;
                  return (
                    <tr key={v.id} className="border-t border-border">
                      <td className="px-3 py-2 text-text font-mono">
                        v{v.version}
                        {isActive && <span className="ml-1 text-accent text-xs">● active</span>}
                      </td>
                      <td className="px-3 py-2">
                        <span className={`text-xs px-2 py-0.5 rounded ${buildStatusTone(v.build_status)}`}>
                          {v.build_status}
                        </span>
                      </td>
                      <td className="px-3 py-2 text-text-muted text-xs">
                        {v.package_json ? "package.json" : "—"}
                      </td>
                      <td className="px-3 py-2 text-text-muted whitespace-nowrap" title={exactTime(v.created_at)}>{ago(v.created_at)}</td>
                      <td className="px-3 py-2">
                        {!isActive && v.build_status === "ready" && (
                          <button
                            type="button"
                            onClick={() => handleRollback(v.version)}
                            className="px-2 py-0.5 text-xs border border-border text-text-muted rounded hover:bg-bg-input"
                          >Activate</button>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </section>
      </div>}

      {section === "stages" && <StagesSection stages={fn.stages || []} />}

      {section === "settings" && <div className="space-y-4">
        <FunctionURLSettings fn={fn} api={api} withParams={withParams} publicBaseURL={publicBaseURL} onChanged={onChanged} />
        <SettingsEditor fn={fn} api={api} onChanged={onChanged}/>
        <section className="rounded border border-border p-3 space-y-2">
          <h3 className="text-sm text-text font-medium">Status and removal</h3>
          <div className="flex flex-wrap items-center gap-2">
            <button type="button" onClick={handleToggleStatus} className={buttonCls}>{fn.status === "active" ? "Disable function" : "Enable function"}</button>
            {confirming ? (
              <div className="ml-auto flex flex-wrap items-center gap-2">
                <span className="text-text-muted text-xs">Delete this function, all its versions and invocations?</span>
                <button type="button" onClick={() => setConfirming(false)} disabled={deleting} className={buttonCls}>Keep</button>
                <button type="button" onClick={handleDelete} disabled={deleting} className="px-3 py-1 text-sm bg-red text-white rounded font-bold disabled:opacity-50">{deleting ? "Deleting…" : "Yes, delete"}</button>
              </div>
            ) : (
              <button type="button" onClick={() => setConfirming(true)} className="ml-auto px-3 py-1 text-sm text-red border border-red rounded">Delete function</button>
            )}
          </div>
        </section>
      </div>}

      {section === "test" && <InvokeConsole fn={fn} withParams={withParams} onInvoked={onChanged} />}

      {deploying && (
        <DeployDialog
          fn={fn}
          activeVersion={activeVersion}
          api={api}
          onClose={() => setDeploying(false)}
          onDeployed={async () => {
            setDeploying(false);
            await onChanged();
          }}
        />
      )}
    </div>
  );
}

function StagesIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M12 3 2 8l10 5 10-5-10-5z" />
      <path d="m2 16 10 5 10-5" />
      <path d="m2 12 10 5 10-5" />
    </svg>
  );
}

function StagesSection({ stages }: { stages: Stage[] }) {
  const small = { fontSize: 11 };
  return (
    <section>
      <div className="flex items-center gap-2 mb-2 text-text-dim">
        <StagesIcon />
        <h3 className="text-xs uppercase tracking-wide text-text-dim">Stages ({stages.length})</h3>
      </div>
      {stages.length === 0 ? (
        <p className="text-text-muted text-sm">
          No stages. Calls run the active version. Create stages with functions_stage_set.
        </p>
      ) : (
        <table className="w-full text-sm">
          <thead className="text-text-dim text-xs uppercase tracking-wide">
            <tr>
              <th className="text-left px-3 py-2 font-normal">Stage</th>
              <th className="text-left px-3 py-2 font-normal">Version</th>
              <th className="text-left px-3 py-2 font-normal">Previous</th>
              <th className="text-left px-3 py-2 font-normal">Status</th>
              <th className="text-left px-3 py-2 font-normal">Settings</th>
              <th className="text-left px-3 py-2 font-normal">Updated</th>
            </tr>
          </thead>
          <tbody>
            {stages.map((st) => {
              const varCount = Object.keys(st.vars || {}).length;
              const overrides = [
                varCount > 0 ? `${varCount} var${varCount === 1 ? "" : "s"}` : "",
                st.access ? "access" : "",
                st.limits ? "limits" : "",
              ].filter(Boolean);
              return (
                <tr key={st.id} className="border-t border-border">
                  <td className="px-3 py-2 text-text font-mono">{st.name}</td>
                  <td className="px-3 py-2 text-text font-mono">v{st.version}</td>
                  <td className="px-3 py-2 text-text-muted font-mono">
                    {st.previous_version ? `v${st.previous_version}` : "-"}
                  </td>
                  <td className="px-3 py-2">
                    <span
                      className={`px-1.5 py-0.5 rounded border border-border ${st.status === "active" ? "text-text" : "text-text-muted"}`}
                      style={small}
                    >{st.status}</span>
                  </td>
                  <td className="px-3 py-2 text-text-muted" style={small}>
                    {overrides.length ? overrides.join(", ") : "inherits function"}
                  </td>
                  <td className="px-3 py-2 text-text-muted">
                    <span title={exactTime(st.updated_at)}>{ago(st.updated_at)}</span> <span style={small}>rev {st.rev}</span>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
    </section>
  );
}

function InvocationDetail({ inv }: { inv: Invocation }) {
  return (
    <div className="flex flex-col gap-2">
 <InvocationTimings inv={inv}/>
 <CallMemory resources={inv.resources}/>
      {inv.event_json && (
        <div>
          <div className="text-xs uppercase tracking-wide text-text-dim mb-1">Event</div>
          <pre className="text-xs bg-bg border border-border rounded p-2 overflow-auto max-h-32 whitespace-pre-wrap font-mono">{inv.event_json}</pre>
        </div>
      )}
      {inv.details_expired && <p className="text-xs text-text-muted">Detailed logs and payloads expired under the storage retention policy. Execution summary is retained.</p>}
      {inv.payload_note && <p className="text-xs text-text-muted">{inv.payload_note}</p>}
      {inv.response_omitted && !inv.payload_note && <p className="text-xs text-text-muted">Return value not stored ({({authenticated:"authenticated call",policy_never:"function stores no responses",errors_only:"function stores failed calls only",success_details_disabled:"successful-call details are off"} as Record<string,string>)[inv.response_omitted] ?? inv.response_omitted}){inv.response_bytes ? `, ${inv.response_bytes} bytes` : ""}.</p>}
      {inv.response_body && (
        <div>
          <div className="text-xs uppercase tracking-wide text-text-dim mb-1">Return value</div>
          <pre className="text-xs bg-bg border border-border rounded p-2 overflow-auto max-h-32 whitespace-pre-wrap font-mono">{inv.response_body}</pre>
        </div>
      )}
      {inv.stderr && (
        <div>
          <div className="text-xs uppercase tracking-wide text-text-dim mb-1">Console output</div>
          <pre className="text-xs bg-bg border border-border rounded p-2 overflow-auto max-h-32 whitespace-pre-wrap font-mono text-text-muted">{inv.stderr}</pre>
        </div>
      )}
      {inv.error && <div className="text-red text-xs">error: {inv.error}</div>}
    </div>
  );
}

// ─── Function URL settings ────────────────────────────────────────────

function FunctionURLSettings({
  fn, api, withParams, publicBaseURL, onChanged,
}: {
  fn: FunctionRow;
  api: ApiFn;
  withParams: (extra?: Record<string, string>) => string;
  publicBaseURL: string;
  onChanged: () => void | Promise<void>;
}) {
  const cfg = fn.function_url;
  const enabled = !!cfg?.enabled;
  const methods = functionURLMethods(cfg);
  const [saving, setSaving] = useState(false);
  const [copyState, setCopyState] = useState("");
  const [err, setErr] = useState("");
  const url = functionURLPath(fn, withParams, publicBaseURL);

  const patch = async (function_url: Record<string, unknown>) => {
    setErr("");
    setSaving(true);
    try {
      await api("PATCH", `/functions/${fn.id}`, { function_url });
      await onChanged();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const toggleMethod = (method: string) => {
    const next = methods.includes(method)
      ? methods.filter((m) => m !== method)
      : [...methods, method];
    patch({ allowed_methods: next.length ? next : ["POST"] });
  };

  const copy = async () => {
    if (!url) return;
    try {
      await navigator.clipboard.writeText(url);
      setCopyState("Copied");
      window.setTimeout(() => setCopyState(""), 1500);
    } catch {
      setCopyState("Copy failed");
    }
  };

  return (
    <section className="border border-border rounded-lg p-3 bg-bg-input/20">
      <div className="flex items-start gap-3">
        <div className="flex-1 min-w-0">
          <div className="flex items-center gap-2 mb-1">
            <h3 className="text-xs uppercase tracking-wide text-text-dim">Function URL</h3>
            <span className={`text-xs px-1.5 py-0.5 rounded ${
              enabled ? "bg-green/15 text-green" : "bg-border text-text-muted"
            }`}>
              {enabled ? "enabled" : "disabled"}
            </span>
          </div>
          <p className="text-text-muted text-xs">
            Public token-gated HTTP endpoint for external callers.
          </p>
        </div>
        <button
          type="button"
          onClick={() => patch({ enabled: !enabled })}
          disabled={saving}
          className="px-3 py-1 text-sm border border-border text-text-muted rounded hover:bg-bg-input disabled:opacity-50"
        >{enabled ? "Disable URL" : "Enable URL"}</button>
      </div>

      {enabled && (
        <div className="mt-3 flex flex-col gap-3">
          <div className="flex flex-col gap-1">
            <label className={labelCls}>Endpoint</label>
            <div className="flex gap-2">
              <input
                value={url}
                readOnly
                className={inputCls + " font-mono text-xs"}
                onFocus={(e) => e.currentTarget.select()}
              />
              <button
                type="button"
                onClick={copy}
                className="px-3 py-1 text-sm border border-border text-text-muted rounded hover:bg-bg-input"
              >{copyState || "Copy"}</button>
              <button
                type="button"
                onClick={() => patch({ rotate_token: true })}
                disabled={saving}
                className="px-3 py-1 text-sm border border-border text-text-muted rounded hover:bg-bg-input disabled:opacity-50"
              >Rotate</button>
            </div>
          </div>

          <div className="flex flex-col md:flex-row gap-3">
            <div className="flex flex-col gap-1">
              <label className={labelCls}>Allowed methods</label>
              <div className="flex flex-wrap gap-1">
                {FUNCTION_URL_METHODS.map((m) => (
                  <button
                    key={m}
                    type="button"
                    onClick={() => toggleMethod(m)}
                    disabled={saving}
                    className={`px-2 py-1 text-xs border rounded font-mono disabled:opacity-50 ${
                      methods.includes(m)
                        ? "border-accent text-accent bg-accent/10"
                        : "border-border text-text-muted hover:bg-bg-input"
                    }`}
                  >{m}</button>
                ))}
              </div>
            </div>
            <label className="flex items-center gap-2 text-sm text-text-muted self-end">
              <input
                type="checkbox"
                checked={!!cfg?.cors}
                disabled={saving}
                onChange={(e) => patch({ cors: e.target.checked })}
              />
              CORS
            </label>
          </div>


        </div>
      )}
      {err && <div role="alert" className="text-red text-xs">{err}</div>}
    </section>
  );
}

// ─── Invoke console ───────────────────────────────────────────────────

function InvokeConsole({
  fn, withParams, onInvoked,
}: {
  fn: FunctionRow;
  withParams: (extra?: Record<string, string>) => string;
  onInvoked: () => void | Promise<void>;
}) {
  const [eventText, setEventText] = useState("{}");
  const [running, setRunning] = useState(false);
  const [result, setResult] = useState<{ status: string; body: string; invocationId: string } | null>(null);
  const [err, setErr] = useState("");

  const controller = useRef<AbortController|null>(null);
  useEffect(()=>()=>controller.current?.abort(), []);
  const run = async () => {
    const abort = new AbortController(); controller.current=abort;
    setErr("");
    let body: unknown;
    const trimmed = eventText.trim();
    if (trimmed === "") {
      body = null;
    } else {
      try {
        body = JSON.parse(trimmed);
      } catch {
        setErr("Event must be valid JSON (or leave blank).");
        return;
      }
    }
    setRunning(true);
    setResult(null);
    try {
      const res = await fetch(`${API}/functions/${fn.id}/invoke?${withParams()}`, {
        signal: abort.signal,
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      const invocationId=res.headers.get("X-Apteva-Function-Invocation") || "";
      const isSSE=res.headers.get("Content-Type")?.includes("text/event-stream");
      let text="", pending="", terminal="", clipped=false, lastPaint=0;
      const reader=res.body?.getReader(), decoder=new TextDecoder();
      if(reader) while(true) {
        const {value,done}=await reader.read();
        const chunk=decoder.decode(value,{stream:!done});
        if(text.length+chunk.length>65536) clipped=true;
        text=(text+chunk).slice(0,65536);
        if(isSSE) {
          pending=(pending+chunk).replace(/\r\n/g,"\n");
          let split;
          while((split=pending.indexOf("\n\n"))>=0) {
            const event=pending.slice(0,split); pending=pending.slice(split+2);
            if(/^event: apteva\.(complete|error)$/m.test(event)) {
              try { const data=event.split("\n").filter(l=>l.startsWith("data:")).map(l=>l.slice(5).trim()).join("\n"); terminal=JSON.parse(data).status || "error"; } catch {terminal="error";}
            }
          }
          if(pending.length>131072) pending=pending.slice(-65536);
        }
        if(done) break;
        if(performance.now()-lastPaint>50) {setResult({status:"running",body:text+(clipped?"\n[Display capped at 64 KiB]":""),invocationId});lastPaint=performance.now();}
      }
      setResult({status:isSSE?(terminal||"incomplete"):(res.headers.get("X-Apteva-Function-Status") || (res.ok?"ok":"error")),body:text+(clipped?"\n[Display capped at 64 KiB]":""),invocationId});
      await onInvoked();
    } catch (e) {
      setErr(abort.signal.aborted?"Invocation canceled":(e as Error).message);
      setResult(previous=>previous?{...previous,status:abort.signal.aborted?"canceled":"error"}:null);
    } finally {
      setRunning(false);
    }
  };

  return (
    <section className="border border-border rounded-lg p-3 bg-bg-input/30">
      <div className="flex items-center gap-2 mb-2">
        <h3 className="text-xs uppercase tracking-wide text-text-dim">Invoke</h3>
        {fn.status !== "active" && (
          <span className="text-xs text-text-muted">function is disabled — enable it to invoke</span>
        )}
      </div>
      <div className="flex flex-col gap-2">
        <textarea
          value={eventText}
          onChange={(e) => setEventText(e.target.value)}
          spellCheck={false}
          placeholder='Event JSON, e.g. {"name":"world"}'
          style={{ minHeight: 96 }}
          className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm font-mono"
        />
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={run}
            disabled={running || fn.status !== "active"}
            className="px-3 py-1 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50"
          >{running ? "Running…" : "Invoke"}</button>
          {running && <button type="button" onClick={()=>controller.current?.abort()} className="text-xs text-red">Cancel run</button>}
          {err && <span className="text-red text-xs">{err}</span>}
        </div>
        {result && (
          <div className="flex flex-col gap-1">
            <div className="flex items-center gap-2 text-xs">
              <span className={`text-xs px-1.5 py-0.5 rounded ${
                result.status === "ok" ? "bg-green/15 text-green" :
                result.status === "timeout" ? "bg-blue/15 text-blue" :
                "bg-red/15 text-red"
              }`}>{result.status}</span>
              {result.invocationId && (
                <span className="text-text-dim">invocation #{result.invocationId}</span>
              )}
            </div>
            <pre className="text-xs bg-bg border border-border rounded p-2 overflow-auto max-h-40 whitespace-pre-wrap font-mono">
              {result.body || "(empty response)"}
            </pre>
          </div>
        )}
      </div>
    </section>
  );
}

// ─── Create / Deploy dialogs ──────────────────────────────────────────

function envLinesToMap(envText: string): Record<string, string> | string {
  const env: Record<string, string> = {};
  for (const line of envText.split("\n")) {
    const t = line.trim();
    if (!t) continue;
    const eq = t.indexOf("=");
    if (eq < 1) return `Bad env line (want KEY=value): ${t}`;
    env[t.slice(0, eq).trim()] = t.slice(eq + 1);
  }
  return env;
}

const inputCls = "w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm";
const labelCls = "text-xs uppercase tracking-wide text-text-dim";

function CreateFunctionDialog({
  onClose, onCreated, api,
}: {
  onClose: () => void;
  onCreated: () => void;
  api: ApiFn;
}) {
  const [name, setName] = useState("");
  const [runtime, setRuntime] = useState<"node" | "go">("node");
  const [source, setSource] = useState(SAMPLE_HANDLER);
  const [touchedSource, setTouchedSource] = useState(false);
  const [packageJSON, setPackageJSON] = useState("");
  const [envText, setEnvText] = useState("");
  const [timeoutSec, setTimeoutSec] = useState("30");
  const [maxMemoryMb, setMaxMemoryMb] = useState("256");
  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState("");
  const [examples, setExamples] = useState<Example[]>([]);

  useEffect(() => {
    api<{ examples?: Example[] }>("GET", "/examples")
      .then((r) => setExamples(r.examples ?? []))
      .catch(() => { /* missing endpoint shouldn't break the dialog */ });
  }, [api]);

  const runtimeExamples = examples.filter((e) => e.runtime === runtime);

  // Swap the starter handler to match the runtime — but only while
  // the author hasn't typed their own.
  const pickRuntime = (r: "node" | "go") => {
    setRuntime(r);
    if (!touchedSource) setSource(r === "go" ? SAMPLE_GO : SAMPLE_HANDLER);
  };

  const loadExample = (ex: Example) => {
    setSource(ex.source);
    setTouchedSource(true);
  };

  const submit = async () => {
    setErr("");
    if (!name.trim()) { setErr("Name is required."); return; }
    if (!/^[a-z0-9][a-z0-9-]{0,62}$/.test(name.trim())) {
      setErr("Name must be a lowercase slug: [a-z0-9][a-z0-9-]{0,62}.");
      return;
    }
    if (!source.trim()) { setErr("Handler source is required."); return; }

    const body: Record<string, unknown> = {
      name: name.trim(),
      runtime,
      source_kind: "inline",
      source,
    };
    if (runtime === "node" && packageJSON.trim()) body.package_json = packageJSON;
    if (envText.trim()) {
      const env = envLinesToMap(envText);
      if (typeof env === "string") { setErr(env); return; }
      body.env = env;
    }
    const tSec = Number(timeoutSec);
    if (Number.isFinite(tSec) && tSec > 0) body.timeout_ms = Math.round(tSec * 1000);
    const mem = Number(maxMemoryMb);
    if (Number.isFinite(mem) && mem > 0) body.max_memory_mb = Math.round(mem);

    setSubmitting(true);
    try {
      await api("POST", "/functions", body);
      onCreated();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center" onClick={()=>{if(!submitting && window.confirm("Discard this new function?")) onClose();}}>
      <div className="absolute inset-0 bg-bg/80 backdrop-blur-sm" />
      <div
        className="relative bg-bg-card border border-border rounded-lg shadow-lg max-w-5xl w-full mx-4 overflow-auto flex flex-col p-4 gap-3"
        style={{ maxHeight: "90vh" }}
        role="dialog" aria-modal="true" tabIndex={-1}
        ref={el=>{if(el && !el.contains(document.activeElement)) el.focus();}}
        onKeyDown={e=>{if(e.key==="Escape"){e.stopPropagation();const close=e.currentTarget.querySelector<HTMLButtonElement>("button");close?.focus();}if(e.key==="Tab"){const nodes=Array.from(e.currentTarget.querySelectorAll<HTMLElement>("button:not(:disabled),input:not(:disabled),textarea,select,[tabindex='0']")).filter(el=>el.offsetParent!==null);const first=nodes[0],last=nodes[nodes.length-1];if(e.shiftKey&&(document.activeElement===first||document.activeElement===e.currentTarget)){e.preventDefault();last?.focus();}else if(!e.shiftKey&&document.activeElement===last){e.preventDefault();first?.focus();}}}}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between">
          <div className="text-text font-medium">New function</div>
          <button onClick={()=>{if(!submitting && window.confirm("Discard this new function?")) onClose();}} className="text-text-muted hover:text-text">×</button>
        </div>

        <div className="flex flex-col gap-1">
          <label className={labelCls}>Name</label>
          <input
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="e.g. hello-world"
            autoFocus
            className={inputCls + " font-mono"}
          />
        </div>

        <div className="flex flex-col gap-1">
          <label className={labelCls}>Runtime</label>
          <div className="flex gap-1">
            {(["node", "go"] as const).map((r) => (
              <button
                key={r}
                type="button"
                onClick={() => pickRuntime(r)}
                className={`flex-1 px-2 py-1 text-xs border rounded font-mono ${
                  runtime === r
                    ? "border-accent text-accent bg-accent/10"
                    : "border-border text-text-muted hover:bg-bg-input"
                }`}
              >{r}</button>
            ))}
          </div>
        </div>

        <div className="flex flex-col gap-1">
          <div className="flex items-center gap-2 flex-wrap">
            <label className={labelCls}>
              {runtime === "go"
                ? "Handler (go) — func Handle(event json.RawMessage, ctx *Context) (any, error)"
                : "Handler (node) — export default async (event, context) => result"}
            </label>
            {runtimeExamples.length > 0 && (
              <div className="ml-auto flex items-center gap-1 flex-wrap text-xs">
                <span className="text-text-dim">Load:</span>
                {runtimeExamples.map((ex) => (
                  <button
                    key={ex.name}
                    type="button"
                    onClick={() => loadExample(ex)}
                    title={ex.description || ex.name}
                    className="px-2 py-0.5 border border-border text-text-muted rounded hover:bg-bg-input hover:text-text font-mono"
                  >{ex.name}</button>
                ))}
              </div>
            )}
          </div>
          <textarea
            value={source}
            onChange={(e) => { setSource(e.target.value); setTouchedSource(true); }}
            onKeyDown={(e) => handleCodeTab(e, source, (v) => { setSource(v); setTouchedSource(true); })}
            spellCheck={false}
            wrap="off"
            style={{ tabSize: 2, minHeight: "60vh", fontSize: 13, lineHeight: 1.45 }}
            className={inputCls + " font-mono"}
          />
        </div>

        {runtime === "node" && (
          <div className="flex flex-col gap-1">
            <label className={labelCls}>package.json (optional — deps installed at deploy)</label>
            <textarea
              value={packageJSON}
              onChange={(e) => setPackageJSON(e.target.value)}
              spellCheck={false}
              placeholder='{"dependencies":{"ky":"^1.0.0"}}'
              style={{ minHeight: 80, fontSize: 13 }}
              className={inputCls + " font-mono"}
            />
          </div>
        )}

        <div className="flex flex-col gap-1">
          <label className={labelCls}>Environment (one KEY=value per line, optional)</label>
          <textarea
            value={envText}
            onChange={(e) => setEnvText(e.target.value)}
            spellCheck={false}
            placeholder="API_BASE=https://example.com"
            style={{ minHeight: 80, fontSize: 13 }}
            className={inputCls + " font-mono"}
          />
        </div>

        <div className="flex gap-2">
          <div className="flex flex-col gap-1 flex-1">
            <label className={labelCls}>Timeout (seconds)</label>
            <input type="number" min="1" max="300" value={timeoutSec}
              onChange={(e) => setTimeoutSec(e.target.value)} className={inputCls} />
          </div>
          <div className="flex flex-col gap-1 flex-1">
            <label className={labelCls}>Hard worker memory limit (MiB)</label>
            <input type="number" min="1" max="1024" value={maxMemoryMb}
              onChange={(e) => setMaxMemoryMb(e.target.value)} className={inputCls} />
          </div>
        </div>

        {err && <div className="text-red text-xs">{err}</div>}

        <div className="flex gap-2 justify-end mt-1">
          <button type="button" onClick={()=>{if(!submitting && window.confirm("Discard this new function?")) onClose();}} className="px-3 py-1.5 text-sm text-text-muted">Cancel</button>
          <button
            type="button"
            onClick={submit}
            disabled={submitting || !name.trim()}
            className="px-3 py-1.5 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50"
          >{submitting ? "Deploying…" : "Create + deploy v1"}</button>
        </div>
      </div>
    </div>
  );
}

function DeployDialog({
  fn, activeVersion, api, onClose, onDeployed,
}: {
  fn: FunctionRow;
  activeVersion?: Version;
  api: ApiFn;
  onClose: () => void;
  onDeployed: () => void;
}) {
  const [source, setSource] = useState(activeVersion?.source ?? fn.source ?? (fn.runtime==="go"?SAMPLE_GO:SAMPLE_HANDLER));
  const [packageJSON, setPackageJSON] = useState(activeVersion?.package_json ?? "");
  const [sourceKind,setSourceKind]=useState(activeVersion?.source_kind ?? fn.source_kind);
  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState("");
  const [examples, setExamples] = useState<Example[]>([]);

  useEffect(() => {
    api<{ examples?: Example[] }>("GET", "/examples", undefined, { runtime: fn.runtime })
      .then((r) => setExamples(r.examples ?? []))
      .catch(() => {});
  }, [api, fn.runtime]);

  const submit = async () => {
    setErr("");
    if (sourceKind === "inline" && !source.trim()) { setErr("Handler source is required."); return; }
    const body: Record<string, unknown> = {source_kind:sourceKind, package_json: packageJSON};
    if(sourceKind==="inline") body.source=source;
    else {body.repo_id=activeVersion?.repo_id ?? fn.repo_id;body.repo_path=activeVersion?.repo_path ?? fn.repo_path;}
    setSubmitting(true);
    try {
      await api("POST", `/functions/${fn.id}/deploy`, body);
      onDeployed();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="fixed inset-0 flex items-center justify-center" style={{ zIndex: 60 }} onClick={() => { if(!submitting && (source===(activeVersion?.source ?? fn.source ?? "") && packageJSON===(activeVersion?.package_json ?? "") || window.confirm("Discard deployment edits?"))) onClose(); }}>
      <div className="absolute inset-0 bg-bg/80 backdrop-blur-sm" />
      <div
        className="relative bg-bg-card border border-border rounded-lg shadow-lg max-w-5xl w-full mx-4 overflow-auto flex flex-col p-4 gap-3"
        style={{ maxHeight: "90vh" }}
        role="dialog" aria-modal="true" tabIndex={-1}
        ref={el=>{if(el && !el.contains(document.activeElement)) el.focus();}}
        onKeyDown={e=>{if(e.key==="Escape"){e.stopPropagation();const close=e.currentTarget.querySelector<HTMLButtonElement>("button");close?.focus();}if(e.key==="Tab"){const nodes=Array.from(e.currentTarget.querySelectorAll<HTMLElement>("button:not(:disabled),input:not(:disabled),textarea,select,[tabindex='0']")).filter(el=>el.offsetParent!==null);const first=nodes[0],last=nodes[nodes.length-1];if(e.shiftKey&&(document.activeElement===first||document.activeElement===e.currentTarget)){e.preventDefault();last?.focus();}else if(!e.shiftKey&&document.activeElement===last){e.preventDefault();first?.focus();}}}}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between">
          <div className="text-text font-medium">Deploy new version of {fn.name}</div>
          <button onClick={() => { if(!submitting && (source===(activeVersion?.source ?? fn.source ?? "") && packageJSON===(activeVersion?.package_json ?? "") || window.confirm("Discard deployment edits?"))) onClose(); }} className="text-text-muted hover:text-text">×</button>
        </div>

        {(activeVersion?.repo_id || fn.repo_id) && <label className={labelCls}>Source <select value={sourceKind} onChange={e=>setSourceKind(e.target.value as "repo"|"inline")} className={inputCls}><option value="repo">Redeploy current repository file</option><option value="inline">Edit immutable source snapshot</option></select></label>}
        {sourceKind==="repo" && <p className="text-xs text-text-muted">Repository {activeVersion?.repo_id ?? fn.repo_id}: {activeVersion?.repo_path ?? fn.repo_path}</p>}
        <div className="flex flex-col gap-1" hidden={sourceKind==="repo"}>
          <div className="flex items-center gap-2 flex-wrap">
            <label className={labelCls}>Handler source</label>
            {examples.length > 0 && (
              <div className="ml-auto flex items-center gap-1 flex-wrap text-xs">
                <span className="text-text-dim">Load:</span>
                {examples.map((ex) => (
                  <button
                    key={ex.name}
                    type="button"
                    onClick={() => setSource(ex.source)}
                    title={ex.description || ex.name}
                    className="px-2 py-0.5 border border-border text-text-muted rounded hover:bg-bg-input hover:text-text font-mono"
                  >{ex.name}</button>
                ))}
              </div>
            )}
          </div>
          <textarea
            value={source}
            onChange={(e) => setSource(e.target.value)}
            onKeyDown={(e) => handleCodeTab(e, source, setSource)}
            spellCheck={false}
            wrap="off"
            style={{ tabSize: 2, minHeight: "65vh", fontSize: 13, lineHeight: 1.45 }}
            className={inputCls + " font-mono"}
          />
        </div>

        <div className="flex flex-col gap-1" hidden={fn.runtime!=="node"}>
          <label className={labelCls}>package.json (blank clears dependencies)</label>
          <textarea
            value={packageJSON}
            onChange={(e) => setPackageJSON(e.target.value)}
            spellCheck={false}
            placeholder='{"dependencies":{}}'
            style={{ minHeight: 80, fontSize: 13 }}
            className={inputCls + " font-mono"}
          />
        </div>

        {err && <div className="text-red text-xs">{err}</div>}

        <div className="flex gap-2 justify-end mt-1">
          <button type="button" onClick={() => { if(!submitting && (source===(activeVersion?.source ?? fn.source ?? "") && packageJSON===(activeVersion?.package_json ?? "") || window.confirm("Discard deployment edits?"))) onClose(); }} className="px-3 py-1.5 text-sm text-text-muted">Cancel</button>
          <button
            type="button"
            onClick={submit}
            disabled={submitting}
            className="px-3 py-1.5 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50"
          >{submitting ? "Building…" : "Build + activate"}</button>
        </div>
      </div>
    </div>
  );
}

function SettingsEditor({fn,api,onChanged}:{fn:FunctionRow;api:ApiFn;onChanged:()=>void|Promise<void>}) {
 const [env,setEnv]=useState(Object.entries(fn.env||{}).map(([k,v])=>`${k}=${v}`).join("\n"));
 const [timeout,setTimeoutValue]=useState(fn.timeout_ms),[memory,setMemory]=useState(fn.max_memory_mb);
 const [limits,setLimits]=useState<Record<string,any>>(fn.limits||{});
 const [access,setAccess]=useState(JSON.stringify(fn.access??null,null,2));
 const [workerIsolation,setWorkerIsolation]=useState(fn.worker_isolation);
 const [storeResponses,setStoreResponses]=useState(fn.store_responses);
 const [capture,setCapture]=useState(fn.capture);
 const [error,setError]=useState(""),[saving,setSaving]=useState(false);
 const save=async()=>{setSaving(true);try { const parsed=envLinesToMap(env);if(typeof parsed==="string") throw Error(parsed);await api("PATCH",`/functions/${fn.id}`,{env:parsed,timeout_ms:timeout,max_memory_mb:memory,limits,access:JSON.parse(access),worker_isolation:workerIsolation,...(storeResponses?{store_responses:storeResponses}:{}),...(capture?{capture}:{})});await onChanged();setError("");}catch(e){setError((e as Error).message);}finally{setSaving(false);}};
 return <details open className="text-sm border border-border rounded p-3"><summary className="cursor-pointer text-text font-medium">Environment, limits and access</summary><div className="grid gap-2 mt-2"><label>Environment (KEY=value)<textarea value={env} onChange={e=>setEnv(e.target.value)} className={inputCls}/></label><label>Timeout (ms)<input type="number" min={1} max={300000} value={timeout} onChange={e=>setTimeoutValue(Number(e.target.value))} className={inputCls}/></label><label>Hard worker memory limit (MiB)<input type="number" min={16} max={65536} value={memory} onChange={e=>setMemory(Number(e.target.value))} className={inputCls}/></label><label>Capacity class<select value={limits.class||"interactive"} onChange={e=>setLimits({...limits,class:e.target.value})} className={inputCls}><option value="interactive">Interactive</option><option value="background">Background</option></select></label>
 {fn.worker_isolation && <label>
   Worker isolation
   <select value={workerIsolation ?? fn.worker_isolation} onChange={e=>setWorkerIsolation(e.target.value as WorkerIsolation)} className={inputCls}>
     <option value="function_version">Reuse within function version</option>
     <option value="invocation">Fresh worker per invocation</option>
     <option value="authenticated_invocation">Fresh worker for authenticated calls</option>
   </select>
   <span className="block text-text-muted">Reused workers keep process state. Keep caller data in the request handler.</span>
 </label>}
 {fn.store_responses && <label>
   Stored responses
   <select value={storeResponses ?? fn.store_responses} onChange={e=>setStoreResponses(e.target.value as StoreResponses)} className={inputCls}>
     <option value="auto">Unauthenticated calls only</option>
     <option value="never">Never</option>
     <option value="errors_only">Failed calls only</option>
     <option value="always">Always</option>
   </select>
   <span className="block text-text-muted">What invocation history keeps of each response. Status, size and timing are always kept. Authenticated and failed-call bodies are stored with keys and tokens replaced.</span>
 </label>}
 {fn.capture && <label>
   Captured call data
   <select value={capture ?? fn.capture} onChange={e=>setCapture(e.target.value as Capture)} className={inputCls}>
     <option value="full">Full (follows stored responses)</option>
     <option value="metadata">Metadata: no input or response</option>
     <option value="none">None: status and timing only</option>
   </select>
   <span className="block text-text-muted">What call history keeps of each call's data. Use None for functions that receive personal data: no input, response, console output, error message or caller identity is stored. Earlier calls keep what they captured; clear them with functions_invocations_purge.</span>
 </label>}
 {[["concurrency","Concurrent workers",1024],["max_idle_workers","Maximum idle workers",1024],["warm_workers","Proactive warm workers (default 0)",1024],["idle_timeout_ms","Idle lifetime (ms)",600000],["queue_timeout_ms","Capacity wait (ms)",600000],["app_timeout_ms","App call timeout (ms)",600000],["integration_timeout_ms","Integration timeout (ms)",600000]].map(([key,label,max])=><label key={String(key)}>{label}<input type="number" min={0} max={Number(max)} placeholder="Default" value={limits[String(key)]??""} onChange={e=>setLimits({...limits,[String(key)]:e.target.value===""?undefined:Number(e.target.value)})} className={inputCls}/></label>)}<label>Access policy (null inherits installation grants)<textarea value={access} onChange={e=>setAccess(e.target.value)} placeholder='{"apps":["tables.*"],"integrations":[]}' className={inputCls}/></label><button disabled={saving} onClick={save}>Save settings</button>{error&&<p role="alert" className="text-red">{error}</p>}</div></details>;
}

function LoadedInvocation({inv,id,api}:{inv?:Invocation;id?:number;api:ApiFn}) {
 const invocationId = id ?? inv!.id;
 const [detail,setDetail]=useState<Invocation|null>(inv ?? null),[error,setError]=useState("");
 useEffect(()=>{let active=true;setError("");setDetail(inv ?? null);api<{invocation:Invocation}>("GET",`/invocations/${invocationId}`).then(r=>{if(active)setDetail(r.invocation)}).catch(e=>{if(active)setError(e.message)});return()=>{active=false};},[invocationId,api]);
 return error?<p role="alert" className="text-red">{error}</p>:detail?<InvocationDetail inv={detail}/>:<p role="status" className="text-text-muted">Loading invocation details…</p>;
}

function InvocationTimings({inv}:{inv:Invocation}) {
 return <div className="grid grid-cols-2 md:grid-cols-4 gap-2 text-xs" aria-label="Invocation timing breakdown">{[["Preparation wait",inv.build_ms],["Worker queue",inv.queue_ms],["Worker start",inv.cold_start_ms],["Execution (includes app calls)",inv.execution_ms]].map(([label,value])=><div key={String(label)} className="rounded border border-border p-2"><div className="text-text-muted">{label}</div><strong>{value ?? 0} ms</strong></div>)}</div>;
}
function RuntimePreparation({fn,api,onChanged}:{fn:FunctionRow;api:ApiFn;onChanged:()=>void|Promise<void>}) {
 const [busy,setBusy]=useState(false),[error,setError]=useState("");
 const state=fn.runtime_readiness;
 useEffect(()=>{if(state?.state!=="preparing")return;const timer=setInterval(()=>onChanged(),2000);return()=>clearInterval(timer);},[state?.state,onChanged]);
 const prepare=async(warm:boolean)=>{setBusy(true);setError("");try{await api("POST",`/functions/${fn.id}/prepare`,undefined,{warm:String(warm)});await onChanged();}catch(e){setError((e as Error).message);}finally{setBusy(false);}};
 return <section className="border border-border rounded-lg p-3 text-sm" aria-label="Runtime preparation"><div className="flex flex-wrap items-center gap-3"><strong>Runtime: {state?.state || "preparing"}</strong><span className="text-text-muted">{state?.warm_workers ?? 0} warm workers</span><button disabled={busy||fn.status!=="active"} className="text-accent" onClick={()=>prepare(false)}>Prepare artifacts</button><button disabled={busy||fn.status!=="active"} className="text-accent" onClick={()=>prepare(true)}>Prepare and start worker</button></div><p className="text-xs text-text-muted mt-2">Preparation does not invoke the handler. Dependency scripts and module initialization may run when building or starting workers.</p>{(state?.state==="ready"||state?.state==="prepared")&&<p className="text-xs mt-2">Build {state.build_ms} ms · worker start {state.worker_start_ms} ms · {state.boot_validated?"Boot validated":"Artifacts prepared; worker not validated"}</p>}{(error||state?.error)&&<p role="alert" className="text-red mt-2">{error||state?.error}</p>}</section>;
}

interface CallResources {
  invocation_id: number;
  parent_invocation_id?: number;
  function_id: number;
  function_name: string;
  class: string;
  state: string;
  worker_allowance_mb: number;
  worker_memory_start_bytes: number | null;
  worker_memory_current_bytes: number | null;
  worker_memory_sampled_peak_bytes: number | null;
  memory_source: string;
  error_code?: string;
  capacity_wait_ms: number;
  automatic_wait_ms?: number;
  worker_cpu_seconds?: number | null;
  downstream_buffer_reserved_bytes?: number;
  downstream_buffer_peak_reserved_bytes?: number;
  downstream_calls: { id: number; target: string; state: string; duration_ms: number; admission_wait_ms?: number; service_ms?: number; error_code?: string }[];
}

const memoryText = (bytes: number | null | undefined) =>
  bytes == null ? "Unavailable" : `${(bytes / 1048576).toFixed(1)} MiB`;

function CallMemory({ resources: r }: { resources?: CallResources }) {
  if (!r) return <p className="text-xs text-text-muted">Memory measurements unavailable for this historical invocation.</p>;
  return (
    <section className="p-3 border border-border rounded text-xs" aria-label="Call resource usage">
      <strong>Worker memory during this call</strong>
      <div className="flex gap-4 flex-wrap mt-2">
        <span>Allowance {r.worker_allowance_mb} MiB</span>
        <span>Start {memoryText(r.worker_memory_start_bytes)}</span>
        <span>Sampled peak {memoryText(r.worker_memory_sampled_peak_bytes)}</span>
        <span>Latest {memoryText(r.worker_memory_current_bytes)}</span>
      </div>
      <p className="mt-2 text-text-muted">Includes the runtime and retained allocations. This is sampled worker usage, not memory allocated exclusively by this call. Source: {r.memory_source}.</p>
      <p className="mt-2">Automatic wait {r.automatic_wait_ms ?? 0} ms · Capacity wait {r.capacity_wait_ms} ms · Worker CPU {r.worker_cpu_seconds == null ? "unavailable" : `${r.worker_cpu_seconds.toFixed(3)} s`} · {r.class}
        {r.parent_invocation_id ? ` · Parent #${r.parent_invocation_id}` : ""}
        {r.error_code ? ` · ${r.error_code}` : ""}
      </p>
      {r.downstream_buffer_peak_reserved_bytes != null && <p>
        Downstream buffer reservation: {memoryText(r.downstream_buffer_reserved_bytes)} current · {memoryText(r.downstream_buffer_peak_reserved_bytes)} peak
      </p>}
      {r.downstream_calls?.map((d, i) => (
        <div key={i} className="mt-1">{d.target} · {d.state} · {d.duration_ms} ms total · Admission {d.admission_wait_ms ?? 0} ms · Service {d.service_ms ?? 0} ms {d.error_code}</div>
      ))}
    </section>
  );
}

const capacityLabels: Record<string, string> = {
  protocol_memory_mode: "Protocol buffer admission",
  protocol_target_mb: "Protocol soft target (MiB)",
  protocol_hard_limit_mb: "Protocol hard ceiling (MiB)",
  protocol_wait_timeout_ms: "Protocol wait timeout (ms)",
  interactive_reserved_queue: "Protected interactive queue slots",
  nested_reserved_queue: "Reserved child queue slots",
  app_timeout_ms: "Default app call timeout (ms)",
  integration_timeout_ms: "Default integration timeout (ms)",
  total_memory_mb: "Worker memory target (MiB)",
  max_workers: "Maximum workers",
  max_worker_memory_mb: "Maximum hard limit per worker (MiB)",
  interactive_reserved_memory_mb: "Protected interactive memory (MiB)",
  interactive_reserved_workers: "Protected interactive workers",
  nested_reserved_memory_mb: "Reserved child memory (MiB)",
  nested_reserved_workers: "Reserved child workers",
  max_downstream_calls: "Maximum downstream calls",
  interactive_reserved_downstream: "Protected interactive downstream slots",
  nested_reserved_downstream: "Reserved child downstream slots",
  max_queue: "Global waiting queue",
  max_queue_per_function: "Waiting queue per function",
  max_prepared_idle_workers: "Background preparation warm workers",
  host_headroom_mb: "Host headroom (MiB)",
  max_nested_depth: "Maximum nested call depth",
};

type CapacitySettings = Record<string, number | string>;
interface CapacitySnapshot {
  automatic_admission?: {
    mode: string; active: number; queued: number; last_decision: string;
    pressure: { effective_cpus: number; cpu_busy_fraction: number; cpu_throttled: boolean; memory_pressure: boolean };
    operations: { key: string; limit: number; active: number; queued: number; estimated_cpu_cores: number }[];
  };
  settings: CapacitySettings;
  memory_admission: {
    mode: string;
    accounted_memory_mb: number;
    starting_allowance_mb: number;
    fallback_workers: number;
    accounted_by_class_mb: Record<string, number>;
    host_available_memory_mb: number | null;
  };
  effective_host_memory_mb: number;
  validation_warning?: string;
  protocol_reserved_bytes: number;
  protocol_capacity?: {
    mode: string;
    target_bytes: number;
    over_target_bytes: number;
    waiting_calls: number;
    burst_admissions: number;
    hard_limit_bytes: number;
    nested_protected_bytes: number;
    nested_reserved_bytes: number;
    nested_borrowed_bytes: number;
    available_bytes: number;
  };
  global: {
    reserved_memory_mb: number;
    live_workers: number;
    starting_workers: number;
    actual_worker_memory_bytes: number;
    measured_workers: number;
    queue_depth: number;
    reserved_by_class: Record<string, { reserved_memory_mb: number; workers_including_starting: number }>;
    rejections: Record<string, number>;
  };
  queue_depth: number;
  functions: {
    function_id: number;
    function_name: string;
    active_workers: number;
    idle_workers: number;
    queued_calls: number;
    reserved_memory_mb: number;
    admission_memory_mb: number;
    actual_memory_bytes: number | null;
    measured_workers: number;
    workers: number;
  }[];
  calls: CallResources[];
}

function CapacityView({ api, defaultOpen = false }: { api: ApiFn; defaultOpen?: boolean }) {
  const [open, setOpen] = useState(defaultOpen);
  const [data, setData] = useState<CapacitySnapshot | null>(null);
  const [settings, setSettings] = useState<CapacitySettings | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const refresh = useCallback(async () => {
    try {
      setData(await api<CapacitySnapshot>("GET", "/capacity"));
      setError("");
    } catch (e) {
      setError((e as Error).message);
    }
  }, [api]);
  useEffect(() => {
    if (!open) return;
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      await refresh();
      if (active) timer = setTimeout(poll, 2000);
    };
    void poll();
    return () => { active = false; clearTimeout(timer); };
  }, [open, refresh]);
  const save = async () => {
    setBusy(true);
    try {
      await api("PUT", "/capacity/settings", settings);
      setSettings(null);
      await refresh();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <details className="mx-6 my-4 p-3 border border-border rounded-lg text-sm" open={open} onToggle={e => setOpen(e.currentTarget.open)}>
      <summary className="cursor-pointer font-medium">Capacity and memory usage</summary>
      {error && <p role="alert" className="text-red mt-2">{error}</p>}
      {data && <div className="mt-3 space-y-3">
        <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
          <div className="border border-border rounded p-2">
            <div className="text-xs text-text-muted">Memory admission · {data.memory_admission.mode}</div>
            <strong>{data.memory_admission.accounted_memory_mb} / {data.settings.total_memory_mb} MiB</strong>
            <div className="text-xs text-text-muted">Combined hard worker limits: {data.global.reserved_memory_mb} MiB</div>
          </div>
          <div className="border border-border rounded p-2">
            <div className="text-xs text-text-muted">Actual measured worker memory</div>
            <strong>{memoryText(data.global.measured_workers ? data.global.actual_worker_memory_bytes : null)}</strong>
            <div className="text-xs text-text-muted">{data.global.measured_workers} / {data.global.live_workers} workers measured</div>
          </div>
          <div className="border border-border rounded p-2">
            <div className="text-xs text-text-muted">Workers and waiting calls</div>
            <strong>{data.global.live_workers} live · {data.global.starting_workers} starting</strong>
            <div className="text-xs text-text-muted">{data.queue_depth} queued in this project · {data.global.queue_depth} across installation</div>
          </div>
        </div>
        <p className="text-xs text-text-muted">
          Host/container limit: {data.effective_host_memory_mb ? `${data.effective_host_memory_mb} MiB` : "Unavailable"} · Downstream buffer reservations: {memoryText(data.protocol_reserved_bytes)}
        </p>
        {data.protocol_capacity && <p className="text-xs text-text-muted">
          Protocol buffers: {data.protocol_capacity.mode} · Target: {memoryText(data.protocol_capacity.target_bytes)} · Hard ceiling: {memoryText(data.protocol_capacity.hard_limit_bytes)} · Available: {memoryText(data.protocol_capacity.available_bytes)}.
          {" "}Over target: {memoryText(data.protocol_capacity.over_target_bytes)} · Waiting calls: {data.protocol_capacity.waiting_calls}.
          {" "}Soft bursts require measured host headroom. The hard ceiling and frame limits remain enforced.
          {" "}Nested reservations: {memoryText(data.protocol_capacity.nested_reserved_bytes)} · Protected: {memoryText(data.protocol_capacity.nested_protected_bytes)} · Borrowed shared capacity: {memoryText(data.protocol_capacity.nested_borrowed_bytes)}.
          {" "}Nested calls can borrow unused shared capacity within the hard total limit.
        </p>}
        <p className="text-xs text-text-muted">{data.memory_admission.mode === "soft"
          ? "Soft mode uses measured memory plus a safety margin. Combined worker limits may exceed the target; each worker still has a hard limit. Starting and unmeasured workers count at their full allowance."
          : "Strict mode counts every worker’s full allowance against the target."}
          {" "}{data.memory_admission.fallback_workers} workers use conservative fallback accounting.
          {" "}Available host/container memory: {data.memory_admission.host_available_memory_mb == null ? "Unavailable" : `${data.memory_admission.host_available_memory_mb} MiB`}.
        </p>
        {data.automatic_admission?.mode === "parallel" && <div className="space-y-2 text-xs">
          <p className="font-medium">Parallel execution · {data.automatic_admission.active} active</p>
          <p className="text-text-muted">Independent calls start concurrently. Worker memory, protocol buffers and explicitly configured capacity policies govern resource usage.</p>
        </div>}
        {data.validation_warning && <p className="text-red">{data.validation_warning}</p>}
        <div className="flex flex-wrap gap-3 text-xs">
          {Object.entries(data.global.reserved_by_class || {}).map(([name, c]) => (
            <span key={name}>{name}: {data.memory_admission.accounted_by_class_mb[name] ?? 0} MiB admission · {c.reserved_memory_mb} MiB combined limits · {c.workers_including_starting} workers</span>
          ))}
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="text-text-muted"><tr>
              <th className="p-2">Function</th><th className="p-2">Execution mode</th><th className="p-2">Active / idle</th><th className="p-2">Queued</th><th className="p-2">Admission / hard limits</th><th className="p-2">Actual measured</th>
            </tr></thead>
            <tbody>{[...(data.functions || [])].sort((a, b) => b.reserved_memory_mb - a.reserved_memory_mb).map(g => (
              <tr key={g.function_id} className="border-t border-border">
                <td className="p-2">{g.function_name}</td>
                <td className="p-2">{data.automatic_admission?.mode === "parallel" ? "Parallel" : "—"}</td>
                <td className="p-2">{g.active_workers} / {g.idle_workers}</td>
                <td className="p-2">{g.queued_calls}</td>
                <td className="p-2">{g.admission_memory_mb} / {g.reserved_memory_mb} MiB</td>
                <td className="p-2">{memoryText(g.actual_memory_bytes)} <span className="text-text-muted">({g.measured_workers}/{g.workers})</span></td>
              </tr>
            ))}</tbody>
          </table>
        </div>
        <div className="text-xs">{Object.entries(data.global.rejections || {}).map(([reason, count]) => (
          <span key={reason} style={{ marginRight: 12 }}>{reason}: {count}</span>
        ))}</div>
        {data.calls?.map(c => (
          <details key={c.invocation_id}>
            <summary className="cursor-pointer">#{c.invocation_id} {c.function_name} · {c.state} · {c.class}</summary>
            <CallMemory resources={c} />
          </details>
        ))}
        <button className="text-accent" onClick={() => setSettings({ ...data.settings })}>Edit capacity settings</button>
        {settings && <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          {Object.entries(settings).map(([key, value]) => (
            <label key={key} className="text-xs">{key === "memory_mode" ? "Memory admission mode" : capacityLabels[key] || key}
              {key === "memory_mode" ? <select value={value} className={inputCls} onChange={e => setSettings({ ...settings, memory_mode: e.target.value })}>
                <option value="soft">Soft (default): measured usage with headroom</option>
                <option value="strict">Strict: full worker allowances</option>
              </select> : key === "protocol_memory_mode" ? <select value={value} className={inputCls} onChange={e => setSettings({ ...settings, protocol_memory_mode: e.target.value })}>
                <option value="soft">Soft: burst with host headroom</option>
                <option value="strict">Strict: enforce the target</option>
              </select> : <input type="number" min={0} value={value} className={inputCls} onChange={e => setSettings({ ...settings, [key]: Number(e.target.value) })} />}
            </label>
          ))}
          <div className="flex items-center gap-3">
            <button className="bg-accent text-white rounded px-3 py-1.5 disabled:opacity-50" disabled={busy} onClick={save}>Save validated settings</button>
            <button className="text-text-muted" onClick={() => setSettings(null)}>Cancel</button>
          </div>
        </div>}
        <p className="text-xs text-text-muted">API: GET /capacity and GET /invocations/:id. Calls include resource measurements and downstream timings.</p>
      </div>}
    </details>
  );
}
