import { LiveContext, useProcessEvents, useScopedRevision, type AppEvent } from "./live-events";
import { useCallback, useEffect, useState, type ReactNode } from "react";
import { ProcessFlow } from "./ProcessFlow";
import ProjectMap from "./ProjectMap";
import ResultContent, { ResultModal } from "./ResultContent";
import resultStyles from "./result-content.css" with { type: "text" };
import { stepProblem } from "./flow-model";
import { resumeAt } from "./Timing";
import { StepEditor, RunSteps, type Step, type StepRun } from "./Workflow";
import Assignments, {
  ParameterEditor,
  ParameterValues,
  assignmentAgentIDs,
  stepAssigneeStyles,
  type Parameter,
  type Assignment,
} from "./Assignments";
import Triggers from "./Triggers";
import ProjectAssignments, { projectAssignmentStyles, type ProjectAssignment } from "./ProjectAssignments";
import { RunNotes } from "./Notes";
import ExecutionTools, { type ToolSource } from "./ExecutionTools";
import { QualityTab, RatingBadge, RunRating, qualityStyles, type RunRatingSummary } from "./Quality";
type Props = {
  appName?: string;
  projectId?: string;
  installId?: number;
  eventRevision?: number;
  appEvents?: AppEvent[];
  eventStreamManaged?: boolean;
};
type Schedule = {
  kind: string;
  every?: string;
  cron?: string;
  timezone?: string;
};
type Definition = {
  summary_fields?: {key: string; label: string}[];
  steps?: Step[];
  parameters?: Parameter[];
  name: string;
  description: string;
  instructions: string;
  required_inputs: string;
  default_inputs: string;
  completion_criteria: string;
  approval_requirements: string;
  category?: string;
  tags?: string[];
  owner_agent_id?: number;
  schedule?: Schedule;
};
type Process = Definition & {
  assignments?: Assignment[];
  next_run_at?: string;
  last_schedule_note?: string;
  id: string;
  status: string;
  version: number;
  sync_pending: boolean;
  sync_error: string;
  updated_at: string;
};
type Version = { version: number; definition: Definition };
type Entry = {
  process_id?: string;
  process_name?: string;
  assignment_id?: string;
  assignment?: Partial<Assignment>;
  backend: "agent";
  version: number;
  record: {
    id: string;
    metadata_only?: boolean;
    rating?: RunRatingSummary;
    summary?: {revision: number; author: string; created_at: string; attempted?: string; completed?: string; findings?: string; outcome?: string; blocker?: string; next_actions?: string; references?: string[]; fields?: Record<string, unknown>};
    trigger_event_id?: string;
    executor_agent_ids?: number[];
    workflow?: boolean;
    control_mode?: "automatic" | "step_by_step";
    waiting_for_advance?: boolean;
    eligible_steps?: {id: string; key: string}[];
    steps?: StepRun[];
    title: string;
    state: string;
    schedule_kind?: string;
    schedule_enabled?: boolean;
    next_run_at?: string;
    scheduled_for?: string;
    delivery_warning?: string;
    delivery_attention?: boolean;
    delivery_suspended?: boolean;
    progress?: number;
    current_step?: string;
    result?: string;
    error?: string;
    execution_id?: string;
    target_thread_id?: string;
    created_at: string;
  };
};
function procedureOnly(d: Definition) {
  const { owner_agent_id, schedule, ...definition } = d;
  return {
    ...definition,
    steps: definition.steps?.map(({ position: _position, ...step }) => step),
  };
}

function EditableProcedureFlow({ definition, version, published, editable, save }: {
  definition: Definition;
  version: number;
  published: boolean;
  editable: boolean;
  save: (definition: Definition, expectedVersion: number) => Promise<void>;
}) {
  const [draft, setDraft] = useState<{definition: Definition; version: number} | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const invalid = draft?.definition.steps?.find(step => stepProblem(step));
  const controls = editable ? (
    <div className="pf-save-controls">
      <div className="pf-save-heading">
        <strong>Procedure changes</strong>
        <span className="pf-hint">{draft ? "Unsaved changes" : "No unsaved changes"}</span>
      </div>
      <p className="pf-hint">{published
        ? "Saving creates a new draft version. Publish it when ready. Existing runs keep their current instructions."
        : "Saving creates a new draft version. Existing runs keep their current instructions."}</p>
      {draft && version !== draft.version && <p role="alert">The procedure changed while you were editing. Cancel to reload the latest version.</p>}
      {invalid && <p role="alert">{invalid.name || "Untitled step"}: {stepProblem(invalid)}.</p>}
      {error && <p role="alert">{error}</p>}
      {saved && <p role="status">Changes saved as a new draft version.</p>}
      <div className="pf-actions">
        <button type="button" className="primary" disabled={!draft || saving || !!invalid || version !== draft.version} onClick={async () => {
          if (!draft) return;
          setSaving(true);
          setError("");
          try {
            await save(draft.definition, draft.version);
            setDraft(null);
            setSaved(true);
          } catch (e) {
            setError(e instanceof Error ? e.message : String(e));
          } finally {
            setSaving(false);
          }
        }}>{saving ? "Saving…" : "Save changes"}</button>
        <button type="button" disabled={!draft || saving} onClick={() => {
          setDraft(null);
          setError("");
          setSaved(false);
        }}>Cancel</button>
      </div>
    </div>
  ) : undefined;
  return <ProcessFlow
    steps={(draft?.definition || definition).steps || []}
    onChange={editable ? steps => {
      if (saving) return;
      setDraft(previous => ({
        definition: {...(previous?.definition || structuredClone(definition)), steps},
        version: previous?.version ?? version,
      }));
      setError("");
      setSaved(false);
    } : undefined}
    saveControls={controls}
    sharedContext={<details className="pf-shared-context">
      <summary>Process-wide rules also apply</summary>
      <p className="pf-hint">These rules apply to every step. Edit them in General instructions & settings in the procedure editor.</p>
      {([["General instructions",definition.instructions],["Approval policy",definition.approval_requirements],["Completion criteria",definition.completion_criteria]] as const).filter(([,text])=>text).map(([label,text])=><div key={label}><h4>{label}</h4><p className="prose">{text}</p></div>)}
    </details>}
  />;
}

function ReadinessCard({
  definition,
  assignments = [],
  status,
}: {
  definition: Definition;
  assignments?: Assignment[];
  status?: string;
}) {
  const steps = definition.steps || [];
  const required = (definition.parameters || []).filter((p) => p.required).length;
  return (
    <section className="card readiness" aria-label="Process readiness">
      <div className="row between">
        <h2>Readiness</h2>
        <span className="pill active">Definition ready</span>
      </div>
      <div className="readiness-counts">
        <span><strong>{steps.length}</strong> steps</span>
        <span><strong>{required}</strong> required parameters</span>
        <span><strong>{assignments.length}</strong> assignments</span>
      </div>
      {status && !assignments.length && (
        <p className="small muted">
          Next: create a paused assignment to choose the executor and parameter values.
        </p>
      )}
      {status && status !== "active" && (
        <p className="small muted">
          Publish the reviewed process before enabling assignments or starting runs.
        </p>
      )}
    </section>
  );
}
const empty: Definition = {
  name: "",
  description: "",
  instructions: "",
  required_inputs: "",
  default_inputs: "",
  completion_criteria: "",
  approval_requirements: "",
  category: "",
  tags: [],
};
type History = {
  runs?: NonNullable<History["direct_runs"]>;
  next_cursor?: string;
  direct_runs?: (Entry["record"] & {
    version: number;
    assignment_id?: string;
    assignment?: Assignment;
  })[];
};
const historyEntries = (r: History): Entry[] =>
  (r.direct_runs ?? r.runs ?? []).map((e) => ({
      backend: "agent" as const,
      version: e.version,
      process_id: (e as typeof e & { process_id?: string }).process_id,
      assignment_id: e.assignment_id,
      assignment: e.assignment,
      record: {
        ...e,
        title: e.workflow ? "Team workflow run" : "Direct agent run",
      },
    })).sort(
    (a, b) => Date.parse(b.record.created_at) - Date.parse(a.record.created_at),
  );
type ProjectHistory = {
  runs?: (Entry["record"] & {
    process_id: string;
    process_name: string;
    version: number;
    assignment_id?: string;
    assignment?: Assignment;
  })[];
};
const projectHistoryEntries = (history: ProjectHistory): Entry[] =>
  (history.runs || []).map((run) => ({
    backend: "agent" as const,
    version: run.version,
    process_id: run.process_id,
    process_name: run.process_name,
    assignment_id: run.assignment_id,
    assignment: run.assignment,
    record: {
      ...run,
      title: run.workflow ? "Team workflow run" : "Direct agent run",
    },
  }));
const cadence = (s?: Schedule) =>
  !s
    ? "On demand"
    : s.kind === "interval"
      ? `Every ${s.every}`
      : `${s.cron} · ${s.timezone || "UTC"}`;
const date = (s?: string) =>
  s
    ? new Date(s).toLocaleString(undefined, {
        dateStyle: "medium",
        timeStyle: "short",
      })
    : "—";
const shortDate = (s?: string) => {
  if (!s) return "—";
  const d = new Date(s);
  const now = new Date();
  if (d.toDateString() === now.toDateString())
    return d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  return d.toLocaleDateString(undefined, d.getFullYear() === now.getFullYear()
    ? { day: "numeric", month: "short" }
    : { day: "numeric", month: "short", year: "numeric" });
};
const terminalRunStates = new Set(["completed", "failed", "cancelled"]);
const activeStepStates = new Set(["running", "ready", "waiting", "blocked"]);
function currentStep(steps: StepRun[]) {
  return steps.find((step) => step.state === "running") ||
    steps.find((step) => activeStepStates.has(step.state)) ||
    steps.find((step) => step.state !== "completed" && step.state !== "cancelled") ||
    null;
}
const matchesProjectRunFilter = (run: Entry, filter: string) => {
  const state = run.record.state;
  if (!filter) return true;
  if (filter === "ongoing") return !terminalRunStates.has(state);
  if (filter === "attention")
    return ["waiting", "blocked", "failed"].includes(state) ||
      !!run.record.delivery_warning || !!run.record.delivery_attention;
  return state === filter;
};
const fields = [
  ["instructions", "General instructions"],
  ["required_inputs", "Required inputs / sources"],
  ["default_inputs", "Standing context"],
  ["approval_requirements", "Approval policy"],
  ["completion_criteria", "Completion criteria & evidence"],
] as const;
const css = `
.ap-processes{--pc-bg:var(--color-bg,#101216);--pc-panel:var(--color-bg-card,#181b21);--pc-line:var(--color-border,#30343e);--pc-text:var(--color-text,#eceef2);--pc-muted:var(--color-text-muted,#969eac);--pc-accent:var(--color-accent,#ff6b00);color:var(--pc-text);background:var(--pc-bg);font-size:14px;line-height:1.55;min-height:100%;height:100%;overflow:auto;padding:28px;box-sizing:border-box}

.ap-processes .procedure-save-bar{display:flex;align-items:center;justify-content:space-between;gap:16px;flex-wrap:wrap;margin-bottom:20px;padding:16px 20px;border:1px solid var(--pc-line);border-radius:12px;background:var(--pc-panel)}
.ap-processes .procedure-save-copy{flex:1;min-width:200px}.ap-processes .procedure-save-copy strong{font-size:13px}.ap-processes .procedure-save-bar .row{flex:none;align-items:center}.ap-processes .procedure-save-bar button{align-items:center;justify-content:center;white-space:nowrap;flex:none}
.ap-processes .pf-basics{display:grid;grid-template-columns:1fr 1fr;gap:20px}.ap-processes .pf-settings{margin:18px 0}.ap-processes .pf-settings>summary{cursor:pointer;color:var(--pc-muted);padding:10px 0 18px}.ap-processes .pf-basics .field{margin-bottom:0}@media(max-width:760px){.ap-processes .pf-basics{grid-template-columns:1fr}}.ap-processes *{box-sizing:border-box}.ap-processes h1{font-size:24px;line-height:1.25;margin:0;font-weight:650;letter-spacing:-.5px}.ap-processes h2{font-size:16px;margin:0 0 14px;font-weight:600}.ap-processes p{margin:6px 0}.ap-processes .muted{color:var(--pc-muted)}.ap-processes .row{display:flex;gap:12px;align-items:center;flex-wrap:wrap}.ap-processes .between{justify-content:space-between}.ap-processes .head{margin-bottom:24px}.ap-processes button,.ap-processes .button{font:inherit;font-size:13px;border:1px solid var(--pc-line);background:var(--pc-panel);color:var(--pc-text);border-radius:8px;padding:9px 14px;cursor:pointer;text-decoration:none;display:inline-flex;gap:6px}.ap-processes button:hover{border-color:var(--pc-accent)}.ap-processes button:disabled{opacity:.45;cursor:default}.ap-processes .primary{background:var(--pc-accent);border-color:transparent;color:var(--pc-bg);font-weight:650}.ap-processes input,.ap-processes select,.ap-processes textarea{width:100%;border:1px solid var(--pc-line);border-radius:8px;background:var(--pc-bg);color:var(--pc-text);font:inherit;font-size:13px;padding:10px 12px}.ap-processes textarea{resize:vertical}.ap-processes :is(button,a,input,select,textarea):focus-visible{outline:2px solid var(--pc-accent);outline-offset:3px}.ap-processes label{display:block;font-size:12px;font-weight:600;margin-bottom:7px}.ap-processes .field{margin-bottom:19px}.ap-processes .card{background:var(--pc-panel);border:1px solid var(--pc-line);border-radius:12px;padding:22px}.ap-processes .process-item{cursor:pointer;transition:background-color .15s ease}.ap-processes .process-item:is(:hover,:focus-within){background:var(--color-bg-hover,#202020)}.ap-processes .process-item:focus-within{outline:2px solid var(--pc-accent);outline-offset:-2px}.ap-processes .grid{display:grid;grid-template-columns:minmax(0,1.7fr) minmax(250px,1fr);gap:20px}.ap-processes .stats{display:grid;grid-template-columns:repeat(3,1fr);gap:12px;margin:22px 0}.ap-processes .stat{border:1px solid var(--pc-line);border-radius:10px;padding:16px}.ap-processes .stat strong{display:block;font-size:25px}.ap-processes .stat span{font-size:12px;color:var(--pc-muted)}.ap-processes .pill{font-size:11px;padding:3px 9px;border-radius:999px;border:1px solid var(--pc-line);text-transform:capitalize;white-space:nowrap}.ap-processes .pill.active,.ap-processes .pill.completed{color:#62ccaa;background:#62ccaa14;border-color:#62ccaa40}.ap-processes .pill.running,.ap-processes .pill.ready{color:#78b9ff;background:#78b9ff14;border-color:#78b9ff40}.ap-processes .pill.waiting,.ap-processes .pill.scheduled{color:#c5a1ff;background:#c5a1ff14;border-color:#c5a1ff40}.ap-processes .pill.queued{color:#a8b8d0;background:#a8b8d014;border-color:#a8b8d040}.ap-processes .pill.cancelled{color:#d49ab2;background:#d49ab214;border-color:#d49ab240}.ap-processes .pill.blocked,.ap-processes .pill.failed,.ap-processes .pill.paused{color:#e3b86d;background:#e3b86d14;border-color:#e3b86d40}.ap-processes .notice{border:1px solid #e3b86d66;background:#e3b86d10;border-radius:9px;padding:12px 15px;margin:15px 0;overflow-wrap:anywhere}.ap-processes .filters{margin-bottom:16px}.ap-processes .filters input{flex:1;min-width:180px}.ap-processes .filters select{width:auto;max-width:240px}.ap-processes table{color:var(--pc-text);border-collapse:collapse;width:100%;text-align:left;font-size:13px}.ap-processes th{color:var(--pc-muted);font-size:11px;text-transform:uppercase;letter-spacing:.07em;font-weight:500;padding:13px 16px;border-bottom:1px solid var(--pc-line)}.ap-processes td{padding:16px;border-bottom:1px solid var(--pc-line);vertical-align:top}.ap-processes tbody tr:last-child td{border-bottom:0}.ap-processes .table-wrap{overflow:auto;border:1px solid var(--pc-line);border-radius:10px}.ap-processes td button{border:0;padding:0;background:none;text-align:left;font-weight:600}.ap-processes .sub{font-size:12px;color:var(--pc-muted);margin-top:4px;max-width:390px}.ap-processes .tabs{display:flex;gap:20px;border-bottom:1px solid var(--pc-line);margin-bottom:23px}.ap-processes .tabs button{background:none;border:0;border-radius:0;padding:10px 0 13px;color:var(--pc-muted)}.ap-processes .tabs button.on{color:var(--pc-accent);border-bottom:2px solid var(--pc-accent)}.ap-processes .prose{white-space:pre-wrap;overflow-wrap:anywhere;line-height:1.8}.ap-processes .block+.block{margin-top:26px}.ap-processes .empty{text-align:center;padding:60px 24px;border:1px dashed var(--pc-line);border-radius:12px}.ap-processes .empty p{margin:10px auto 20px;max-width:430px;color:var(--pc-muted)}.ap-processes .crumb{background:none;border:0;padding:0;color:var(--pc-muted);margin-bottom:18px}.ap-processes .small{font-size:12px}.ap-processes .toolbar{position:sticky;bottom:0;background:var(--pc-panel);padding:15px;border:1px solid var(--pc-line);border-radius:10px;margin-top:20px}.ap-processes .run{margin-bottom:12px}.ap-processes a{color:var(--pc-accent)}.ap-processes .run .prose{margin-top:12px}.ap-processes .overlay{position:fixed;inset:0;z-index:100;background:#0008;display:grid;place-items:center;padding:20px}.ap-processes .dialog{width:min(560px,100%);max-height:85vh;overflow:auto}@media(max-width:760px){.ap-processes{padding:18px}.ap-processes .grid{grid-template-columns:1fr}.ap-processes h1{font-size:21px}.ap-processes .stats{gap:7px}.ap-processes .stat{padding:12px}.ap-processes .hide-small{display:none}}
.ap-processes .run-browser{display:grid;grid-template-columns:minmax(280px,.72fr) minmax(0,1.45fr);gap:16px;align-items:start}.ap-processes .run-list{display:flex;flex-direction:column;gap:8px}.ap-processes .run-list>button{display:block;width:100%;padding:14px;text-align:left;transition:border-color .15s ease,background-color .15s ease}.ap-processes .run-list>button.on{border-color:var(--pc-accent);background:color-mix(in srgb,var(--pc-accent) 8%,var(--pc-panel))}.ap-processes .run-list>button .sub{display:block;max-width:none}.ap-processes .run-list>button.load-more{display:flex;justify-content:center;padding:12px 14px;color:var(--pc-muted);margin-top:4px}.ap-processes .run-list>button.load-more:hover{color:var(--pc-text)}.ap-processes .filter-chip{display:inline-flex;align-items:center;gap:6px;font-size:12px;padding:4px 6px 4px 11px;border:1px solid var(--pc-accent);border-radius:999px;color:var(--pc-accent)}.ap-processes .filter-chip button{border:0;background:none;padding:0 5px;color:inherit;font-size:15px;line-height:1}.ap-processes .run-list-title{display:flex;align-items:center;justify-content:space-between;gap:10px}.ap-processes .run-detail{min-width:0}.ap-processes .tool-activity{margin-top:14px;border-top:1px solid var(--pc-line);padding-top:11px}.ap-processes .tool-activity>summary{cursor:pointer;color:var(--pc-muted);font-size:12px;font-weight:600}.ap-processes .tool-calls{list-style:none;margin:12px 0 0;padding:0}.ap-processes .tool-calls li{display:grid;grid-template-columns:34px minmax(0,1fr);gap:10px;padding:10px 0;border-top:1px solid var(--pc-line)}.ap-processes .tool-icon{width:30px;height:30px;border-radius:7px;object-fit:contain;background:var(--pc-bg);padding:5px}.ap-processes .tool-icon.mono{display:grid;place-items:center;color:var(--pc-accent);background:transparent}.ap-processes .tool-icon-mask{width:22px;height:22px;background:currentColor;mask-size:contain;mask-repeat:no-repeat;mask-position:center;-webkit-mask-size:contain;-webkit-mask-repeat:no-repeat;-webkit-mask-position:center}.ap-processes .tool-icon-probe{position:absolute;width:1px;height:1px;opacity:0}.ap-processes .tool-icon.fallback{display:grid;place-items:center;color:var(--pc-accent);font-size:20px}.ap-processes .tool-call-copy{min-width:0}.ap-processes .tool-call-copy strong,.ap-processes .tool-name{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.ap-processes .tool-reason{display:block;margin-top:5px;font-size:12px;overflow-wrap:anywhere}.ap-processes .tool-reason code{color:var(--pc-accent)}.ap-processes .tool-unavailable{margin-top:12px}@media(max-width:900px){.ap-processes .run-browser{grid-template-columns:1fr}}
.ap-processes .run-detail-page{width:100%;min-width:0}.ap-processes .run-detail-page .run-detail{padding:26px}.ap-processes .run-live{display:inline-flex;align-items:center;gap:6px;color:#62ccaa;font-size:12px;font-weight:600}.ap-processes .run-live.attention{color:#e3b86d}.ap-processes .run-live::before{content:"";width:7px;height:7px;border-radius:999px;background:#62ccaa;box-shadow:0 0 0 0 #62ccaa66;animation:pc-live-pulse 1.7s ease-out infinite}.ap-processes .run-live.attention::before{background:#e3b86d}.ap-processes .run-steps{margin-top:18px}.ap-processes .run-detail-grid .run-steps,.ap-processes .run-detail-grid .pf-shell{margin-top:0}.ap-processes .run-detail-grid{display:grid;grid-template-columns:minmax(0,1.45fr) minmax(280px,.75fr);gap:20px;margin-top:20px}.ap-processes .run-current-step{align-self:start;position:sticky;top:18px}.ap-processes .run-current-step h2{margin-bottom:6px}.ap-processes .run-current-step .state-line{display:flex;align-items:center;justify-content:space-between;gap:10px;margin-bottom:14px}.ap-processes .run-current-step .step-copy{border-top:1px solid var(--pc-line);padding-top:14px;margin-top:14px}.ap-processes .run-current-step .step-copy p{white-space:pre-wrap;overflow-wrap:anywhere}.ap-processes .run-activity-status{display:flex;align-items:center;gap:9px;color:var(--pc-muted);font-size:12px}.ap-processes .run-activity-status::before{content:"";width:8px;height:8px;border-radius:50%;background:var(--pc-accent)}.ap-processes .run-activity-status.active::before{animation:pc-live-pulse 1.7s ease-out infinite}.ap-processes .run-detail-header{align-items:flex-start}.ap-processes .run-detail-header>div:first-child{min-width:0}.ap-processes .activity-filters{display:flex;gap:6px;flex-wrap:wrap;margin-top:12px}.ap-processes .activity-filters button{font-size:11px;padding:5px 8px}.ap-processes .activity-filters button[aria-pressed="true"]{border-color:var(--pc-accent);color:var(--pc-accent)}.ap-processes .thought-detail{min-width:0}.ap-processes .activity-preview{display:block;max-width:100%;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:var(--pc-muted);font-size:12px;font-weight:400;margin-top:6px}.ap-processes .thought-detail summary{cursor:pointer;font-size:12px}.ap-processes .thought-detail .prose{max-height:280px;overflow:auto}.ap-processes .run-activity-status[data-state="ready"]{color:#78b9ff}.ap-processes .run-activity-status[data-state="waiting"]{color:#c5a1ff}.ap-processes .run-activity-status[data-state="waiting"]::before{background:#c5a1ff}.ap-processes .run-activity-status[data-state="ready"]::before{background:#78b9ff}@media(prefers-reduced-motion:reduce){.ap-processes .run-live::before,.ap-processes .run-activity-status.active::before{animation:none}}@keyframes pc-live-pulse{0%{box-shadow:0 0 0 0 #62ccaa66;opacity:1}70%{box-shadow:0 0 0 7px #62ccaa00;opacity:.75}100%{box-shadow:0 0 0 0 #62ccaa00;opacity:1}}@media(max-width:900px){.ap-processes .run-detail-grid{grid-template-columns:1fr}.ap-processes .run-current-step{position:static}}
.ap-processes .process-publishing{max-width:520px}.ap-processes .process-publishing .row{justify-content:flex-end}.ap-processes .process-publishing p{text-align:right}@media(max-width:760px){.ap-processes .process-publishing .row{justify-content:flex-start}.ap-processes .process-publishing p{text-align:left}}
.ap-processes .proc-table{table-layout:auto}.ap-processes .proc-table th,.ap-processes .proc-table td{padding:12px 14px}.ap-processes .proc-table td{vertical-align:middle}.ap-processes .proc-table .num{text-align:right;width:1%;white-space:nowrap;font-variant-numeric:tabular-nums}.ap-processes .proc-table th:not(:first-child),.ap-processes .proc-table td:not(.proc-main){white-space:nowrap;width:1%}.ap-processes .proc-main{max-width:0;width:100%}.ap-processes .proc-line{display:flex;align-items:center;gap:10px;min-width:0}.ap-processes .proc-name{flex:0 1 auto;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.ap-processes .proc-labels{display:flex;gap:5px;margin-top:6px;min-width:0;overflow:hidden;mask-image:linear-gradient(90deg,#000 calc(100% - 24px),transparent);-webkit-mask-image:linear-gradient(90deg,#000 calc(100% - 24px),transparent)}.ap-processes .proc-labels .pill{font-size:10.5px;padding:1px 7px;color:var(--pc-muted);flex:none}.ap-processes .proc-desc{font-size:12px;color:var(--pc-muted);margin-top:6px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.ap-processes .proc-agents{max-width:220px;overflow:hidden;text-overflow:ellipsis}.ap-processes .proc-status .sub{margin-top:2px}.ap-processes .proc-date{font-variant-numeric:tabular-nums}
.ap-processes .readiness{margin:0 0 20px}.ap-processes .readiness h2{margin:0}.ap-processes .readiness-counts{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:8px;margin-top:16px}.ap-processes .readiness-counts span{padding:10px;border:1px solid var(--pc-line);border-radius:8px;color:var(--pc-muted);font-size:11px}.ap-processes .readiness-counts strong{display:block;color:var(--pc-text);font-size:18px}@media(max-width:700px){.ap-processes .readiness-counts{grid-template-columns:repeat(2,minmax(0,1fr))}}

.ap-processes .run-current-step{max-height:calc(100dvh - 36px);overflow:auto}.ap-processes .run-current-step .run-step-details{border:0;border-radius:0;background:none;padding:0;margin-top:16px}.ap-processes .run-current-step .run-step-details .step-copy h3{font-size:12px;margin:12px 0 6px}.ap-processes .run-current-step .state-line button{font-size:11px;padding:5px 8px}.ap-processes .run-step-picker{margin:14px 0}.ap-processes .run-flow-panel{min-width:0}.ap-processes .run-current-step .run-progress{margin-top:0}.ap-processes .run-current-step .run-step-details .run-progress{margin-top:14px}
@media(max-width:900px){.ap-processes .run-current-step{max-height:none;overflow:visible}}

.ap-processes .run-current-step .state-line{margin-bottom:8px}.ap-processes .run-step-picker{margin:8px 0}.ap-processes .run-step-picker label{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%);white-space:nowrap}.ap-processes .run-current-step .run-step-details{margin-top:12px}.ap-processes .step-summary{display:flex;align-items:center;gap:12px}.ap-processes .step-summary-preview{flex:1;min-width:0;display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;overflow:hidden;line-height:1.5;font-size:12px;color:var(--pc-muted)}.ap-processes .step-details-button{flex:none;font-size:12px!important;padding:6px 10px!important}.ap-processes .run-worker-feed>h3{font-size:13px;margin:0}.ap-processes .run-current-step>.run-progress{margin:16px 0 0;padding-top:14px;border-top:1px solid var(--pc-line)}.ap-processes .run-step-full-details .step-copy h3,.ap-processes .run-step-full-details .step-output h3{font-size:13px;margin:18px 0 8px}.ap-processes .run-step-full-details .run-progress{margin-top:16px}
`;
const Pill = ({ state }: { state: string }) => (
  <span className={`pill ${state}`}>{state}</span>
);

function RunDetailCard({
  entry,
  ownerName,
  agents,
  projectId,
  api,
  onChanged,
  onProcedure,
  onOpenProcess,
  onBack,
  toolSources,
}: {
  entry: Entry;
  ownerName: (id: number) => string;
  agents: { id: number; name: string }[];
  projectId: string;
  api: (path: string, method?: string, body?: unknown) => Promise<any>;
  onChanged: () => Promise<void>;
  onProcedure: () => void;
  onOpenProcess?: () => void;
  onBack?: () => void;
  toolSources: ToolSource[];
}) {
  const [loaded, setLoaded] = useState<Entry | null>(null);
  const [detailError, setDetailError] = useState("");
  const [memoryOpen, setMemoryOpen] = useState(false);
  const [memoryScope, setMemoryScope] = useState("");
  const [memoryEntries, setMemoryEntries] = useState<any[]>([]);
  const [memoryCursor, setMemoryCursor] = useState("");
  const [summaryLabels, setSummaryLabels] = useState<{key: string; label: string}[]>([]);
  useEffect(() => {
    if (!entry.record.metadata_only) {setLoaded(null);return;}
    let alive=true;
    const refresh=async () => {
      try {
        const result=await api(`/runs/${encodeURIComponent(entry.record.id)}`);
        const checkpoint=await api(`/runs/${encodeURIComponent(entry.record.id)}/summary`);
        if(alive){setLoaded({...entry, assignment:result.run.assignment, record:{...result.run,steps:result.steps || result.run.steps,title:entry.record.title,summary:checkpoint.summary}});setSummaryLabels(result.definition?.summary_fields || []);setDetailError("");}
      } catch(error) {if(alive)setDetailError((error as Error).message);}
    };
    setLoaded(null);refresh();
    const timer=terminalRunStates.has(entry.record.state)?undefined:window.setInterval(refresh,2000);
    return () => {alive=false;window.clearInterval(timer);};
  },[entry.record.id,entry.record.metadata_only,entry.record.state,entry.record.summary?.revision]);
  const fullEntry=loaded?.record.id===entry.record.id?loaded:entry;
  const run = fullEntry.record;
  const loadMemory=async (append=false) => {
    try {const query=new URLSearchParams({assignment_id:entry.assignment_id || "",scope:memoryScope,limit:"10"});if(append&&memoryCursor)query.set("cursor",memoryCursor);const response=await api(`/memory?${query}`);setMemoryEntries(previous=>append?[...previous,...response.entries]:response.entries);setMemoryCursor(response.next_cursor || "");setDetailError("");}catch(error){setDetailError((error as Error).message);}
  };
  const [workerActivity, setWorkerActivity] = useState({stepID: "", status: ""});
  const [resultOpen, setResultOpen] = useState(false);
  const [selectedStepID, setSelectedStepID] = useState<string | null>(null);
  const steps = run.steps || [];
  const current = currentStep(steps);
  const active = steps.find(step => step.id === selectedStepID) || current || steps.at(-1) || null;
  const live = !terminalRunStates.has(run.state);
  const workerActivityStatus = active && live && !terminalRunStates.has(active.state) && workerActivity.stepID === active.id ? workerActivity.status : "";
  const recordActivityStatus = useCallback((status: string) => {
    const stepID = active?.id || "";
    setWorkerActivity(previous => previous.stepID === stepID && previous.status === status ? previous : {stepID, status});
  }, [active?.id]);
  useEffect(() => { setSelectedStepID(null); setResultOpen(false); }, [run.id]);
  const sidePanel = (details?: ReactNode) => (
    <aside className="card run-current-step" aria-label="Run step details" aria-live="polite">
      <div className="state-line">
        <h2>Step activity</h2>
        {live && selectedStepID && <button type="button" onClick={() => setSelectedStepID(null)}>Follow current step</button>}
      </div>
      {steps.length > 0 && <div className="field run-step-picker">
        <label htmlFor={`run-step-${run.id}`}>Select step</label>
        <select id={`run-step-${run.id}`} value={active?.id || ""} onChange={event => setSelectedStepID(event.target.value)}>
          {steps.map((step, index) => <option key={step.id} value={step.id}>{index + 1}. {step.definition.name || step.key} · {step.state}</option>)}
        </select>
      </div>}
      {active ? <>
        <div data-state={workerActivityStatus ? "waiting" : active.state} className={`run-activity-status ${live && ["running","ready","waiting"].includes(active.state) ? "active" : ""}`}>
          {workerActivityStatus || (active.state === "running" ? "Worker is working" : active.state === "ready" ? "Ready to start" : active.state === "waiting" ? (resumeAt(active) ? `Waiting · resumes ${shortDate(resumeAt(active))}` : "Waiting for input, approval or timing") : active.state === "blocked" ? "Blocked — needs attention" : active.state === "completed" ? "Step completed" : active.state)}
        </div>
        {details}
      </> : <>
        <div className={`run-activity-status ${live ? "active" : ""}`}>{live ? "Waiting for worker activity" : run.state === "completed" ? "All steps completed" : "No active step"}</div>
        <p className="small muted">{run.result ? "The saved process result is available from View result." : run.error || (live ? "The run has not exposed a current step." : "No result was recorded.")}</p>
        {!run.workflow && <ExecutionTools agentID={entry.assignment?.owner_agent_id} threadID={run.target_thread_id} executionID={run.execution_id} live={live} sources={toolSources} inline />}
      </>}
      {run.progress !== undefined && <div className="run-progress">
        <div className="run-progress-label"><strong>Run progress</strong><span>{run.progress}%</span></div>
        <progress aria-label="Run progress" max={100} value={run.progress} />
      </div>}
    </aside>
  );
  return (
    <article id={`run-${run.id}`} className="card run run-detail">
      <style>{resultStyles}</style>
      {resultOpen && run.result && <ResultModal content={run.result} onClose={() => setResultOpen(false)} />}
      <div className="row between run-detail-header">
        <div>
          <div className="row">
          <Pill state={run.state} />
          <strong>{entry.process_name || run.title}</strong>
          {live && <span className={`run-live ${run.state === "blocked" ? "attention" : ""}`}>
            {run.state === "blocked" ? "Needs attention" : "Live · updating"}
          </span>}
          </div>
          {entry.process_name && <p className="small muted">{run.title}</p>}
        </div>
        <div className="row">
          {run.result && <button type="button" className="primary" onClick={() => setResultOpen(true)}>View result</button>}
          {onBack && <button onClick={onBack}>← Back to runs</button>}
          {onOpenProcess && <button onClick={onOpenProcess}>Open process</button>}
        </div>
      </div>
      {entry.assignment && (
        <p className="small muted">
          {entry.assignment.name} ·{" "}
          {ownerName(entry.assignment.owner_agent_id || 0)}
        </p>
      )}
      <p className="muted small">
        {run.trigger_event_id && <span>App event · </span>}
        {date(run.created_at)} ·{" "}
        <button className="crumb" style={{ margin: 0 }} onClick={onProcedure}>
          Procedure v{entry.version}
        </button>{" "}
        · {run.scheduled_for ? "Scheduled" : "Manual"}
      </p>
      {run.delivery_warning && <p className="notice">{run.delivery_suspended ? "Delivery suspended—repair required" : "Delivery retry pending"}: {run.delivery_warning}</p>}
      {detailError && <p className="notice" role="alert">{detailError}</p>}
      {entry.record.metadata_only && !loaded && !detailError && <p role="status">Loading run details…</p>}
      <details className="block"><summary>Run checkpoint {run.summary ? `· revision ${run.summary.revision}` : "· unavailable"}</summary>
        {run.summary ? <><p className="small muted">Agent-authored · {run.summary.author} · {date(run.summary.created_at)}. Verify exact evidence before relying on findings.</p>{["attempted","completed","findings","outcome","blocker","next_actions"].map(key=>{const value=run.summary?.[key as keyof typeof run.summary];return typeof value==="string"&&value?<div key={key}><strong>{key.replaceAll("_"," ")}</strong><ResultContent content={value}/></div>:null;})}{Object.entries(run.summary.fields || {}).map(([key,value])=><p key={key}><strong>{summaryLabels.find(f=>f.key===key)?.label || key}:</strong> {String(value)}</p>)}{run.summary.references?.map(reference=><p className="small" key={reference}>{reference}</p>)}</> : <p className="small muted">No checkpoint was saved for this run. Its original results and step receipts remain available.</p>}
      </details>
      {entry.assignment_id && <RunNotes runId={run.id} api={api} />}
      <details className="block" onToggle={event=>setMemoryOpen(event.currentTarget.open)}><summary>Cross-run knowledge</summary>{memoryOpen&&<><div className="row"><input style={{flex:1,minWidth:160,maxWidth:360}} aria-label="Knowledge scope" placeholder="Campaign / scope" value={memoryScope} onChange={event=>{setMemoryScope(event.target.value);setMemoryEntries([]);setMemoryCursor("");}}/><button disabled={!memoryScope.trim()} onClick={()=>loadMemory()}>Search knowledge</button></div>{memoryEntries.map(item=><div className="block" key={item.key}><strong>{item.kind} · {item.key}</strong><ResultContent content={item.content}/><p className="small muted">Source run {item.run_id}{item.step_id?` · step ${item.step_id}`:""} · revision {item.revision}</p>{item.references?.map((ref:string)=><p className="small" key={ref}>{ref}</p>)}</div>)}{memoryCursor&&<button onClick={()=>loadMemory(true)}>Load more knowledge</button>}</>}</details>
      {run.error && <div className="notice"><ResultContent content={run.error} /></div>}
      <RunRating api={api} runID={run.id} runState={run.state} steps={steps} agentName={ownerName} />
      {run.workflow ? <RunSteps
        steps={steps}
        runID={run.id}
        runState={run.state}
        controlMode={run.control_mode}
        waitingForAdvance={run.waiting_for_advance}
        eligibleSteps={run.eligible_steps || []}
        agents={agents}
        projectId={projectId}
        api={api}
        onChanged={onChanged}
        toolSources={toolSources}
        selectedStepID={active?.id}
        onSelectStep={setSelectedStepID}
        renderSidePanel={sidePanel}
        onActivityStatus={recordActivityStatus}
      /> : <div className="run-detail-grid"><div className="card"><h2>Run activity</h2><p className="small muted">The owner worker receives the run and records its result here.</p></div>{sidePanel()}</div>}

    </article>
  );
}
export default function ProcessesPanel(props: Props) {
  return <Panel key={`${props.projectId}:${props.installId}`} {...props} />;
}
function Panel(props: Props) {
  const [items, setItems] = useState<Process[]>([]),
    [projectRuns, setProjectRuns] = useState<Entry[]>([]),
    [agents, setAgents] = useState<{ id: number; name: string }[]>([]),
    [toolSources, setToolSources] = useState<ToolSource[]>([]),
    [selected, setSelected] = useState<string | null>(() =>
      new URLSearchParams(window.location.search).get("process_id"),
    ),
    [detail, setDetail] = useState<{
      process: Process;
      versions: Version[];
    } | null>(null);
  const [tab, setTab] = useState(
      new URLSearchParams(window.location.search).has("version")
        ? "procedure"
        : new URLSearchParams(window.location.search).has("run_id") ? "runs" : new URLSearchParams(window.location.search).has("assignment_id") ? "assignments" : "overview",
    ),
    [version, setVersion] = useState(
      Number(new URLSearchParams(window.location.search).get("version")) || 0,
    ),
    [editing, setEditing] = useState(false),
    [creating, setCreating] = useState(false),
    [draft, setDraft] = useState<Definition>(empty);
  const [area, setArea] = useState("processes");
  const [runs, setRuns] = useState<Entry[]>([]),
    [selectedRunID, setSelectedRunID] = useState(
      new URLSearchParams(window.location.search).get("run_id") || "",
    ),
    [selectedProjectRunID, setSelectedProjectRunID] = useState(""),
    [search, setSearch] = useState(""),
    [filter, setFilter] = useState(""),
    [category, setCategory] = useState(""),
    [owner, setOwner] = useState(0),
    [loading, setLoading] = useState(true),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [notice, setNotice] = useState("");
  const [runsPage,setRunsPage]=useState({cursor:"",expanded:false});
  const [projectRunsPage,setProjectRunsPage]=useState({cursor:"",expanded:false});
  const runsCursor=runsPage.cursor, projectRunsCursor=projectRunsPage.cursor;
  const setRunsCursor=(cursor:string,append=false,reset=false)=>setRunsPage(previous=>reset||append||!previous.expanded?{cursor,expanded:append}:previous);
  const setProjectRunsCursor=(cursor:string,append=false,reset=false)=>setProjectRunsPage(previous=>reset||append||!previous.expanded?{cursor,expanded:append}:previous);
  const [runAssignment, setRunAssignment] = useState<Assignment | null>(null),
    [runParameters, setRunParameters] = useState<Record<string, unknown>>({}),
    [assignmentFilter, setAssignmentFilter] = useState(""),
    [runStateFilter, setRunStateFilter] = useState(""),
    [runOwnerFilter, setRunOwnerFilter] = useState(0),
    [runRatingFilter, setRunRatingFilter] = useState(""),
    [projectRunStateFilter, setProjectRunStateFilter] = useState(""),
    [projectProcessFilter, setProjectProcessFilter] = useState(""),
    [projectAssignmentFilter, setProjectAssignmentFilter] = useState<{ id: string; name: string } | null>(null);
  useEffect(()=>{if(selected&&props.projectId){setRuns(previous=>previous.filter(run=>run.record.id===selectedRunID));setRunsCursor("",false,true);loadRuns(selected).catch(e=>setError(e.message));}},[assignmentFilter,runStateFilter,runOwnerFilter]);
  useEffect(()=>{if(props.projectId){setProjectRuns(previous=>previous.filter(run=>run.record.id===selectedProjectRunID));setProjectRunsCursor("",false,true);loadProjectRuns().catch(e=>setError(e.message));}},[projectRunStateFilter,projectProcessFilter,projectAssignmentFilter?.id]);
  const categories = Array.from(new Set(items.map((p) => p.category).filter(Boolean) as string[])).sort();
  useEffect(() => {
    const id = new URLSearchParams(window.location.search).get("run_id");
    if (id && tab === "runs") document.getElementById(`run-${id}`)?.scrollIntoView?.({ block: "start" });
  }, [tab, runs.length]);
  const [runModal, setRunModal] = useState(false),
    [runInput, setRunInput] = useState(""),
    [runKey, setRunKey] = useState(""),
    [runControlMode, setRunControlMode] = useState<"automatic" | "step_by_step">("automatic");
  const api = async (path = "", method = "GET", body?: unknown) => {
    const [route, searchParams] = path.split("?");
    const q = new URLSearchParams(searchParams);
    if (props.projectId) q.set("project_id", props.projectId);
    if (props.installId) q.set("install_id", String(props.installId));
    const r = await fetch(
      `/api/apps/${encodeURIComponent(props.appName || "processes")}/processes${route}?${q}`,
      {
        method,
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: body === undefined ? undefined : JSON.stringify(body),
      },
    );
    if (!r.ok)
      throw new Error((await r.text()) || `Request failed (${r.status})`);
    return r.json();
  };
  const liveEvents = useProcessEvents(props);
  const listRevision = useScopedRevision(e => /^(process|assignment)\./.test(e.topic), liveEvents);
  const detailRevision = useScopedRevision(e => e.data?.process_id === selected, liveEvents);
  const runsRevision = useScopedRevision(e => /^(run|step|delivery)\./.test(e.topic), liveEvents);
  useEffect(() => {
    if (!props.projectId) return;
    let active = true;
    api().then(r => { if (active) setItems(r.processes || []); }).catch(e => { if (active) setError(e.message); });
    return () => { active = false; };
  }, [listRevision, props.projectId, props.installId]);
  useEffect(() => {
    if (!props.projectId || !runsRevision) return;
    loadProjectRuns().catch((e) => setError(e.message));
  }, [runsRevision, props.projectId, props.installId]);
  const load = async () => {
    const r = await api();
    setItems(r.processes || []);
  };
  const loadDetail = async (id: string) => {
    const r = await api(`/${encodeURIComponent(id)}`);
    setDetail(r);
  };
  const loadRuns = async (id: string, append=false) => {
    const query=new URLSearchParams({view:"compact",limit:"10"});if(assignmentFilter)query.set("assignment_id",assignmentFilter);if(runStateFilter)query.set("status",runStateFilter);if(runOwnerFilter)query.set("owner_agent_id",String(runOwnerFilter));if(append&&runsCursor)query.set("cursor",runsCursor);
    const r = await api(`/${encodeURIComponent(id)}/runs?${query}`);
    setRuns(previous=>{const next=historyEntries(r);return append?[...previous,...next.filter(run=>!previous.some(item=>item.record.id===run.record.id))]:[...next,...previous.filter(run=>!next.some(item=>item.record.id===run.record.id))];});setRunsCursor(r.next_cursor || "",append);
  };
  const loadProjectRuns = async (append=false) => {
    const query=new URLSearchParams({view:"compact",limit:"10"});if(projectRunStateFilter)query.set("status",projectRunStateFilter);if(projectProcessFilter)query.set("process_id",projectProcessFilter);if(projectAssignmentFilter)query.set("assignment_id",projectAssignmentFilter.id);if(append&&projectRunsCursor)query.set("cursor",projectRunsCursor);
    const history = await api(`/runs?${query}`);
    setProjectRuns(previous=>{const next=projectHistoryEntries(history);return append?[...previous,...next.filter(run=>!previous.some(item=>item.record.id===run.record.id))]:[...next,...previous.filter(run=>!next.some(item=>item.record.id===run.record.id))];});setProjectRunsCursor(history.next_cursor || "",append);
  };
  useEffect(() => {
    let live = true;
    setItems([]);
    setDetail(null);
    setRuns([]);
    setProjectRuns([]);
    setLoading(true);
    setError("");
    if (!props.projectId) {
      setLoading(false);
      return;
    }
    Promise.all([
      api(),
      api("/runs?view=compact&limit=10"),
      fetch(`/api/agents?project_id=${encodeURIComponent(props.projectId)}`, {
        credentials: "same-origin",
      }).then(async (r) => {
        if (!r.ok) throw new Error("Could not load owner agents");
        return r.json();
      }),
    ])
      .then(([data, history, owners]) => {
        if (live) {
          setItems(data.processes || []);
          setProjectRuns(projectHistoryEntries(history));setProjectRunsCursor(history.next_cursor || "");
          setAgents(owners);
        }
      })
      .catch((e) => live && setError(e.message))
      .finally(() => live && setLoading(false));
    return () => {
      live = false;
    };
  }, [props.projectId, props.installId]);
  useEffect(() => {
    if (!props.projectId) return;
    let live = true;
    const query = new URLSearchParams({ project_id: props.projectId });
    Promise.all([
      fetch(`/api/apps?${query}`, { credentials: "same-origin" })
        .then((response) => response.ok ? response.json() : []),
      fetch(`/api/connections?${query}&include_app_owned=1`, {
        credentials: "same-origin",
      }).then((response) => response.ok ? response.json() : []),
    ]).then(([apps, connections]) => {
      if (!live) return;
      const appSources: ToolSource[] = (Array.isArray(apps) ? apps : []).map((app: any) => ({
        key: `app:${app.install_id || app.name}`,
        label: app.display_name || app.name,
        icon: app.icon,
        iconStyle: app.icon_style,
        aliases: [app.name, app.display_name].filter(Boolean),
        tools: app.surfaces?.mcp_tool_names || [],
      }));
      const integrationSources: ToolSource[] = (Array.isArray(connections) ? connections : []).map((connection: any) => ({
        key: `integration:${connection.id}`,
        label: connection.app_name || connection.name || connection.app_slug,
        icon: connection.logo,
        iconStyle: "image" as const,
        aliases: [connection.app_slug, connection.app_name, connection.name].filter(Boolean),
      }));
      setToolSources([...appSources, ...integrationSources]);
    }).catch(() => live && setToolSources([]));
    return () => { live = false; };
  }, [props.projectId]);
  useEffect(() => {
    let live = true;
    setDetail(null);
    setRuns([]);setRunsCursor("",false,true);
    if (!selected || !props.projectId) return;
    api(`/${encodeURIComponent(selected)}`)
      .then((r) => live && setDetail(r))
      .catch((e) => live && setError(e.message));
    return () => {
      live = false;
    };
  }, [selected, props.projectId, props.installId]);
  useEffect(() => {
    let live = true;
    if (!selected || !detail) return;
    const refresh = () =>
      Promise.all([
        api(`/${encodeURIComponent(selected)}/runs?view=compact&limit=10`),
        api(`/${encodeURIComponent(selected)}`),
      ])
        .then(([r, current]) => {
          if (live) {
            setDetail(current);
            setRuns(historyEntries(r));setRunsCursor(r.next_cursor || "");
          }
        })
        .catch((e) => live && setError(e.message));
    refresh();
    return () => {
      live = false;
    };
  }, [selected, detail?.process.version, props.projectId, props.installId, detailRevision]);
  useEffect(() => {
    if (!detail?.process.sync_pending || !selected) return;
    let live = true;
    const timer = setTimeout(
      () =>
        api(`/${selected}`)
          .then((r) => live && setDetail(r))
          .catch((e) => live && setError(e.message)),
      4000,
    );
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [detail, selected]);
  const work = async (fn: () => Promise<void>) => {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await fn();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  const open = (p: Process) => {
    setSelected(p.id);
    setSelectedRunID("");
    setTab("overview");
    setVersion(0);
    setEditing(false);
    setCreating(false);
    setError("");
    setNotice("");
  };
  const back = () => {
    setSelected(null);
    setSelectedRunID("");
    setEditing(false);
    setCreating(false);
    setRunModal(false);
    setDetail(null);
    setError("");
    setNotice("");
  };
  const mutate = (action: string) =>
    work(async () => {
      const r = await api(`/${selected}/${action}`, "POST", {});
      setDetail((d) => (d ? { ...d, process: r } : d));
      await load();
      await loadRuns(selected!);
    });
  const p = detail?.process,
    chosen = version
      ? detail?.versions.find((v) => v.version === version)?.definition
      : p;
  const saveFlow = async (definition: Definition, expectedVersion: number) => {
    setBusy(true);
    try {
      const updated = await api(`/${selected}`, "PUT", {
        definition: procedureOnly(definition),
        expected_version: expectedVersion,
        save_as_draft: true,
      });
      setVersion(0);
      setDetail(previous => previous ? {
        ...previous,
        process: updated,
        versions: [...previous.versions, {version: updated.version, definition: updated}],
      } : previous);
      setItems(previous => previous.map(item => item.id === updated.id ? updated : item));
      try {
        await Promise.all([load(), loadDetail(selected!)]);
      } catch {
        setNotice("Changes saved. Refresh the page to reload the latest details.");
      }
    } finally {
      setBusy(false);
    }
  };
  const ownerName = (id: number) =>
    id ? agents.find((a) => a.id === id)?.name || `Agent ${id}` : "Unassigned";
  const visible = items.filter(
    (p) =>
      (!filter || p.status === filter) &&
      (!category || (category === "uncategorized" ? !p.category : p.category === category)) &&
      (!owner ||
        (p.assignments || []).some((x) => assignmentAgentIDs(x).includes(owner)) ||
        (!p.assignments?.length && p.owner_agent_id === owner)) &&
      `${p.name} ${p.description}`.toLowerCase().includes(search.toLowerCase()),
  );
  const setField = (key: keyof Definition, value: unknown) =>
    setDraft((d) => ({ ...d, [key]: value }));
  const executions = runs.filter((r) => !r.record.schedule_kind);
  const filteredExecutions = executions.filter(
    (r) =>
      (!assignmentFilter || r.assignment_id === assignmentFilter) &&
      (!runStateFilter || r.record.state === runStateFilter) &&
      (!runRatingFilter ||
        (runRatingFilter === "low"
          ? !!r.record.rating?.count && r.record.rating.average <= 2
          : runRatingFilter === "unrated"
            ? terminalRunStates.has(r.record.state) && !r.record.rating?.count
            : true)) &&
      (!runOwnerFilter ||
        r.assignment?.owner_agent_id === runOwnerFilter ||
        r.record.executor_agent_ids?.includes(runOwnerFilter) ||
        r.record.steps?.some(
          (s) =>
            s.executor.kind === "agent" &&
            s.executor.agent_id === runOwnerFilter,
        )),
  );
  const filteredProjectRuns = projectRuns.filter(
    (run) =>
      !run.record.schedule_kind &&
      (!projectProcessFilter || run.process_id === projectProcessFilter) &&
      (!projectAssignmentFilter || run.assignment_id === projectAssignmentFilter.id) &&
      matchesProjectRunFilter(run, projectRunStateFilter),
  );
  useEffect(()=>{
    if(!selected||!selectedRunID||runs.some(run=>run.record.id===selectedRunID))return;
    let alive=true;api(`/${encodeURIComponent(selected)}/runs/${encodeURIComponent(selectedRunID)}`).then(data=>{if(alive)setRuns(previous=>previous.some(run=>run.record.id===selectedRunID)?previous:[...previous,...historyEntries({runs:[{...data.run,steps:data.steps,metadata_only:true,title:"Process run"}]})]);}).catch(e=>alive&&setError(e.message));return()=>{alive=false;};
  },[selected,selectedRunID,runs.length]);
  const selectedExecution =
    executions.find((run) => run.record.id === selectedRunID) || null;
  const selectedProjectRun =
    projectRuns.find((run) => run.record.id === selectedProjectRunID) ||
    null;
  useEffect(() => {
    if (!selected || tab !== "runs" || !selectedRunID || !selectedExecution || terminalRunStates.has(selectedExecution.record.state)) return;
    let live = true;
    const refresh = () => {
      loadRuns(selected).catch((e) => live && setError(e.message));
    };
    const timer = window.setInterval(refresh, 2000);
    return () => {
      live = false;
      window.clearInterval(timer);
    };
  }, [selected, tab, selectedRunID, selectedExecution?.record.state, props.projectId, props.installId]);
  const prepareRun = (x: Assignment, mode: "automatic" | "step_by_step" = "automatic") => {
    setRunControlMode(mode);
    setRunAssignment(x);
    setRunParameters({});
    setRunInput("");
    setRunKey(crypto.randomUUID());
    setError("");
    setRunModal(true);
  };
  const runSchema =
    detail?.versions.find((v) => v.version === runAssignment?.procedure_version)
      ?.definition.parameters || [];
  const newProcess = () => {
    setDraft({ ...empty });
    setCreating(true);
    setError("");
  };
  return (
    <LiveContext.Provider value={liveEvents}><div className="ap-processes">
      <style>{css}</style>
      <style>{qualityStyles}</style>
      <style>{projectAssignmentStyles}</style>
      <style>{stepAssigneeStyles}</style>
      {(selected || creating) && (
        <button className="crumb" disabled={busy} onClick={back}>
          ← All processes
        </button>
      )}
      <header className="row between head">
        <div>
          <h1>
            {creating
              ? "New process"
              : editing
                ? "Edit procedure"
                : p?.name || "Processes"}
          </h1>
          <p className="muted">
            {selected || creating
              ? "One procedure. Independent assignments. A record of every run."
              : "Define the work your company does, and let agents follow through."}
          </p>
        </div>
        {!selected && !creating && area === "processes" && (
          <button className="primary" onClick={newProcess}>
            + New process
          </button>
        )}
        {p && !editing && (
          <div className="process-publishing" role="group" aria-label="Process publishing">
            <div className="row">
              <span className={`pill ${p.status}`}>{p.status === "active" ? "Published" : p.status}</span>
              <span className="small muted">Version {p.version}</span>
              {p.status !== "archived" && (
                <>
                  {p.status !== "active" && (
                    <button className="primary" disabled={busy || p.sync_pending} onClick={() => mutate("activate")}>
                      Publish process
                    </button>
                  )}
                  {p.status !== "draft" && (
                    <button disabled={busy} onClick={() => mutate("draft")}>Return to draft</button>
                  )}
                  {p.status === "active" ? (
                    <button disabled={busy} onClick={() => mutate("pause")}>Pause process</button>
                  ) : (
                    <button disabled={busy || p.sync_pending} onClick={() => {
                      setDraft({ ...p });
                      setEditing(true);
                    }}>Edit procedure</button>
                  )}
                </>
              )}
            </div>
            <p className="small muted">
              {p.status === "draft"
                ? "Draft: review or edit, then publish. Publishing allows enabled assignments to start runs."
                : p.status === "active"
                  ? "Published: enabled assignments can start runs. Returning to draft stops new runs; existing runs continue."
                  : p.status === "paused"
                    ? "Paused: new runs are stopped. Publish to resume, or return to draft for review."
                    : "Archived: new runs are stopped. Existing runs and history remain available."}
            </p>
          </div>
        )}
      </header>
      {!selected && !creating && (
        <nav className="tabs" aria-label="Processes navigation">
          <button
            className={area === "processes" ? "on" : ""}
            onClick={() => setArea("processes")}
          >
            Processes
          </button>
          <button
            className={area === "assignments" ? "on" : ""}
            onClick={() => setArea("assignments")}
          >
            Assignments
          </button>
          <button
            className={area === "runs" ? "on" : ""}
            onClick={() => setArea("runs")}
          >
            Runs
          </button>
          <button
            className={area === "map" ? "on" : ""}
            onClick={() => setArea("map")}
          >
            Project map
          </button>
        </nav>
      )}
      {error && (
        <div role="alert" className="notice">
          {error}
        </div>
      )}
      {notice && (
        <div role="status" className="notice">
          {notice}
        </div>
      )}
      {!props.projectId ? (
        <div className="empty">Select a project to manage its processes.</div>
      ) : loading ? (
        <p className="muted">Loading processes…</p>
      ) : !selected && !creating && area === "assignments" ? (
        <>
          <div className="row between head">
            <div>
              <h2 style={{ margin: 0 }}>Project assignments</h2>
              <p className="small muted">Every agent assignment across processes, with its runs. Updates live.</p>
            </div>
          </div>
          <ProjectAssignments
            sources={toolSources}
            api={(path) => api(path)}
            live={liveEvents}
            ownerName={ownerName}
            cadence={cadence}
            date={date}
            onRuns={(x: ProjectAssignment) => {
              setProjectProcessFilter(x.process_id);
              setProjectAssignmentFilter({ id: x.id, name: x.name });
              setSelectedProjectRunID("");
              setArea("runs");
            }}
            onRun={(x: ProjectAssignment, runID: string) => {
              setProjectProcessFilter(x.process_id);
              setProjectAssignmentFilter({ id: x.id, name: x.name });
              setSelectedProjectRunID(runID);
              setArea("runs");
            }}
            onProcess={(x: ProjectAssignment) => {
              setSelected(x.process_id);
              setVersion(0);
              setTab("assignments");
            }}
          />
        </>
      ) : !selected && !creating && area === "runs" ? (
        <>
          <div className="row between head">
            <div>
              <h2 style={{ margin: 0 }}>Project runs</h2>
              <p className="small muted">Latest and ongoing executions across every process.</p>
            </div>
            <button disabled={busy} onClick={() => work(loadProjectRuns)}>
              Refresh runs
            </button>
          </div>
          <div className="row filters">
            <select
              aria-label="Filter project run state"
              value={projectRunStateFilter}
              onChange={(event) => setProjectRunStateFilter(event.target.value)}
            >
              <option value="">All states</option>
              <option value="ongoing">Ongoing</option>
              <option value="attention">Needs attention</option>
              <option value="completed">Completed</option>
              <option value="failed">Failed</option>
              <option value="cancelled">Cancelled</option>
            </select>
            <select
              aria-label="Filter project runs by process"
              value={projectProcessFilter}
              onChange={(event) => {
                setProjectProcessFilter(event.target.value);
                setProjectAssignmentFilter(null);
              }}
            >
              <option value="">All processes</option>
              {[...items].sort((a, b) => a.name.localeCompare(b.name)).map((p) => (
                <option key={p.id} value={p.id}>{p.name}</option>
              ))}
            </select>
            {projectAssignmentFilter && (
              <span className="filter-chip">
                Assignment: {projectAssignmentFilter.name || "Untitled"}
                <button aria-label="Clear assignment filter" onClick={() => setProjectAssignmentFilter(null)}>×</button>
              </span>
            )}
          </div>
          {filteredProjectRuns.length || selectedProjectRun ? (
            selectedProjectRun ? (
              <div className="run-detail-page">
                <RunDetailCard
                  entry={selectedProjectRun}
                  ownerName={ownerName}
                  agents={agents}
                  projectId={props.projectId}
                  toolSources={toolSources}
                  api={(path, method, body) =>
                    api(`/${selectedProjectRun.process_id}${path}`, method, body)
                  }
                  onChanged={loadProjectRuns}
                  onProcedure={() => {
                    setSelected(selectedProjectRun.process_id || null);
                    setVersion(selectedProjectRun.version);
                    setTab("procedure");
                  }}
                  onOpenProcess={() => {
                    setSelected(selectedProjectRun.process_id || null);
                    setTab("overview");
                    setVersion(0);
                  }}
                  onBack={() => setSelectedProjectRunID("")}
                />
              </div>
            ) : (
              <div className="run-browser">
                <div className="run-list" aria-label="Project runs">
                  {filteredProjectRuns.map((run) => (
                    <button
                      key={run.record.id}
                      className={selectedProjectRunID === run.record.id ? "on" : ""}
                    data-state={run.record.state}
                      aria-pressed={selectedProjectRunID === run.record.id}
                      onClick={() => setSelectedProjectRunID(run.record.id)}
                    >
                      <span className="run-list-title">
                        <strong>{run.process_name || "Process run"}</strong>
                        <Pill state={run.record.state} />
                      </span>
                      <span className="sub">
                        {run.assignment?.name || run.record.title} · v{run.version} · {date(run.record.created_at)}
                      </span>
                      <span className="sub">
                        {run.record.summary?.outcome || run.record.summary?.blocker || run.record.error || run.record.delivery_warning || run.record.current_step ||
                          (run.record.workflow ? "Team workflow" : "Direct run")}
                      </span>
                    </button>
                  ))}
                  {projectRunsCursor && (
                    <button className="load-more" disabled={busy} onClick={()=>work(()=>loadProjectRuns(true))}>Load older runs</button>
                  )}
                </div>
                <div className="empty">
                  <h2>Select a run</h2>
                  <p>Choose an execution to inspect its steps, outcomes, and tool activity.</p>
                </div>
              </div>
            )
          ) : (
            <div className="empty">
              <h2>No runs found</h2>
              <p>{projectProcessFilter || projectAssignmentFilter || projectRunStateFilter ? "No runs match these filters." : "Executions from every process will appear here."}</p>
            </div>
          )}
        </>
      ) : !selected && !creating && area === "map" ? (
        <ProjectMap projectId={props.projectId} installId={props.installId} appName={props.appName} eventRevision={liveEvents.eventRevision} agents={agents} />
      ) : creating || editing ? (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            const incomplete = draft.steps?.find((s) => stepProblem(s));
            if (incomplete) {
              setError(
                `${incomplete.name || "Untitled step"}: ${stepProblem(incomplete)}.`,
              );
              return;
            }
            work(async () => {
              const r = await api(
                creating ? "" : `/${selected}`,
                creating ? "POST" : "PUT",
                {
                  definition: {
                    ...procedureOnly(draft),
                    instructions:
                      draft.instructions ||
                      "Follow the connected steps in dependency order.",
                    completion_criteria:
                      draft.completion_criteria ||
                      "All required steps complete with their required output evidence.",
                  },
                  ...(!creating ? { expected_version: p?.version } : {}),
                },
              );
              setCreating(false);
              setEditing(false);
              setSelected(r.id);
              setVersion(0);
              setTab("procedure");
              await load();
              await loadDetail(r.id);
            });
          }}
        >
          <div className="procedure-save-bar">
            <div className="procedure-save-copy"><strong>Procedure changes</strong><p className="small muted">
              {creating
                ? "Saved as an unassigned draft. Configure execution later in Assignments."
                : "Saving creates a new draft version. Existing runs keep their procedure."}
            </p></div>
            <div className="row">
              <button
                type="button"
                disabled={busy}
                onClick={() => (creating ? back() : setEditing(false))}
              >
                Cancel
              </button>
              <button className="primary" disabled={busy}>
                {busy ? "Saving…" : "Save draft"}
              </button>
            </div>
          </div>
          <section className="card pf-basics">
            {" "}
            <div className="field">
              <label htmlFor="pc-name">Process name</label>
              <input
                id="pc-name"
                required
                maxLength={160}
                value={draft.name}
                onChange={(e) => setField("name", e.target.value)}
                placeholder="Monthly financial close"
              />
            </div>
            <div className="field">
              <label htmlFor="pc-purpose">Purpose</label>
              <textarea
                id="pc-purpose"
                rows={3}
                value={draft.description}
                onChange={(e) => setField("description", e.target.value)}
                placeholder="What does this process achieve?"
              />
            </div>
            <div className="field">
              <label htmlFor="pc-category">Category</label>
              <input id="pc-category" maxLength={80} value={draft.category || ""} onChange={(e) => setField("category", e.target.value)} placeholder="Finance" />
            </div>
            <div className="field">
              <label htmlFor="pc-tags">Tags</label>
              <input id="pc-tags" value={(draft.tags || []).join(", ")} onChange={(e) => setField("tags", e.target.value.split(",").map((x) => x.trim().toLowerCase()).filter(Boolean))} placeholder="monthly-close, approval-required" />
              <div className="small muted">Comma-separated organization tags.</div>
            </div>
          </section>
          <StepEditor
            steps={draft.steps || []}
            onChange={(steps) => setField("steps", steps)}
          />
          <details className="pf-settings" open={!draft.steps?.length}>
            <summary>General instructions & settings</summary>
            <div className="grid">
              <section className="card">
                <h2>Process context</h2>
                {fields
                  .filter(([key]) =>
                    ["instructions", "completion_criteria"].includes(key),
                  )
                  .map(([key, label]) => (
                    <div className="field" key={key}>
                      <label htmlFor={`pc-${key}`}>{label}</label>
                      <textarea
                        id={`pc-${key}`}
                        required={!draft.steps?.length}
                        rows={3}
                        value={draft[key]}
                        onChange={(e) => setField(key, e.target.value)}
                        placeholder={
                          key === "instructions"
                            ? "Shared context for every step. Leave empty to follow the flow."
                            : "What must be true, and what evidence should the agent provide?"
                        }
                      />
                    </div>
                  ))}

                <details className="block"><summary>Run summary fields</summary><p className="small muted">Optional labels for compact history, such as campaign or completed items. Agents record the values in checkpoints.</p>{(draft.summary_fields || []).map((field,index)=><div className="row" key={index} style={{marginBottom:8,flexWrap:"nowrap"}}><input aria-label={`Summary field ${index+1} key`} placeholder="Key" maxLength={64} value={field.key} onChange={e=>setField("summary_fields",draft.summary_fields?.map((item,i)=>i===index?{...item,key:e.target.value}:item))}/><input aria-label={`Summary field ${index+1} label`} placeholder="Label" maxLength={80} value={field.label} onChange={e=>setField("summary_fields",draft.summary_fields?.map((item,i)=>i===index?{...item,label:e.target.value}:item))}/><button type="button" aria-label={`Remove summary field ${index+1}`} onClick={()=>setField("summary_fields",draft.summary_fields?.filter((_,i)=>i!==index))}>Remove</button></div>)}<button type="button" disabled={(draft.summary_fields?.length || 0)>=12} onClick={()=>setField("summary_fields",[...(draft.summary_fields || []),{key:"",label:""}])}>Add summary field</button></details>
                <ParameterEditor
                  fields={draft.parameters || []}
                  onChange={(v) => setField("parameters", v)}
                />
              </section>
              <aside>
                <section className="card" style={{ marginTop: 20 }}>
                  <h2>Inputs & policy</h2>
                  {fields
                    .filter(
                      ([key]) =>
                        !["instructions", "completion_criteria"].includes(key),
                    )
                    .map(([key, label]) => (
                      <div className="field" key={key}>
                        <label htmlFor={`pc-${key}`}>{label}</label>
                        <textarea
                          id={`pc-${key}`}
                          rows={3}
                          value={draft[key]}
                          onChange={(e) => setField(key, e.target.value)}
                        />
                      </div>
                    ))}
                  <p className="small muted">
                    Agents must follow any approval requirements described here
                    using the appropriate tools or communication channel.
                  </p>
                </section>
              </aside>
            </div>
          </details>

        </form>
      ) : !selected ? (
        <>
          <div className="stats">
            {[
              [
                items.filter((p) => p.status === "active").length,
                "Active processes",
              ],
              [
                items.reduce(
                  (n, p) =>
                    n +
                    (p.assignments || []).filter(
                      (x) =>
                        x.status === "active" &&
                        p.status === "active" &&
                        x.schedule,
                    ).length,
                  0,
                ),
                "Recurring assignments",
              ],
              [
                items.filter((p) => p.sync_pending).length,
                "Need synchronization",
              ],
            ].map(([value, label]) => (
              <div className="stat" key={label}>
                <strong>{value}</strong>
                <span>{label}</span>
              </div>
            ))}
          </div>
          <div className="row filters">
            <input
              aria-label="Search processes"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search company processes…"
            />
            <select
              aria-label="Filter status"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
            >
              <option value="">All statuses</option>
              {["active", "draft", "paused", "archived"].map((s) => (
                <option key={s}>{s}</option>
              ))}
            </select>
            <select
              aria-label="Filter category"
              value={category}
              onChange={(e) => setCategory(e.target.value)}
            >
              <option value="">All categories</option>
              <option value="uncategorized">Uncategorized</option>
              {categories.map((x) => <option key={x}>{x}</option>)}
            </select>
            <select
              aria-label="Filter owner"
              value={owner}
              onChange={(e) => setOwner(Number(e.target.value))}
            >
              <option value={0}>All owners</option>
              {agents.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.name}
                </option>
              ))}
            </select>
            <button disabled={busy} onClick={() => work(load)}>
              Refresh
            </button>
          </div>
          {visible.length ? (
            <div className="table-wrap">
              <table className="proc-table">
                <thead>
                  <tr>
                    <th>Process</th>
                    <th className="hide-small">Agents</th>
                    <th className="num" title="Assignments">Assign.</th>
                    <th>Status</th>
                    <th className="hide-small">Ver.</th>
                    <th className="hide-small">Updated</th>
                  </tr>
                </thead>
                <tbody>
                  {visible.map((p) => {
                    const agents =
                      Array.from(
                        new Set(
                          (p.assignments || []).flatMap((x) =>
                            assignmentAgentIDs(x).map(ownerName),
                          ),
                        ),
                      ).join(", ") || ownerName(p.owner_agent_id || 0);
                    const labels = [p.category || "Uncategorized", ...(p.tags || []).map((t) => `#${t}`)];
                    return (
                      <tr key={p.id} className="process-item" onClick={() => open(p)}>
                        <td className="proc-main">
                          <div className="proc-line">
                            <button className="proc-name">{p.name}</button>
                          </div>
                          <div className="proc-labels" title={labels.join("  ")}>
                            {labels.map((l) => <span className="pill" key={l}>{l}</span>)}
                          </div>
                          {p.description && (
                            <div className="proc-desc" title={p.description}>{p.description}</div>
                          )}
                        </td>
                        <td className="hide-small proc-agents" title={agents}>{agents}</td>
                        <td className="num">{p.assignments?.length || 0}</td>
                        <td className="proc-status">
                          <Pill state={p.status} />
                          {p.sync_pending && (
                            <div className="sub">Sync pending</div>
                          )}
                        </td>
                        <td className="hide-small"><span className="version-tag">v{p.version}</span></td>
                        <td className="hide-small muted proc-date" title={date(p.updated_at)}>{shortDate(p.updated_at)}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          ) : (
            <div className="empty">
              <h2>
                {items.length
                  ? "No matching processes"
                  : "Build your company’s operating playbook"}
              </h2>
              <p>
                {items.length
                  ? "Try a different search or filter."
                  : "Start with a weekly sales review, monthly close, or customer follow-up routine."}
              </p>
              {!items.length && (
                <button className="primary" onClick={newProcess}>
                  Create your first process
                </button>
              )}
            </div>
          )}
        </>
      ) : !p ? (
        <p className="muted">Loading procedure…</p>
      ) : (
        <>
          {p.sync_pending && (
            <div className="notice" role="status">
              <strong>Synchronization pending.</strong>{" "}
              {p.sync_error || "Applying the requested schedule change."}{" "}
              Automatic retries run every 30 seconds.{" "}
              <button
                disabled={busy}
                onClick={() =>
                  mutate(
                    p.status === "active"
                      ? "activate"
                      : p.status === "archived"
                        ? "archive"
                        : p.status === "draft" ? "draft" : "pause",
                  )
                }
              >
                Retry now
              </button>
            </div>
          )}
          <nav className="tabs" aria-label="Process detail">
            {["overview", "procedure", "assignments", "triggers", "quality", "runs"].map((t) => (
              <button
                className={tab === t ? "on" : ""}
                key={t}
                onClick={() => setTab(t)}
              >
                {t[0].toUpperCase() + t.slice(1)}
              </button>
            ))}
          </nav>
          {tab === "overview" ? (
            <>
              <ReadinessCard
                definition={p}
                assignments={p.assignments}
                status={p.status}
              />
              <EditableProcedureFlow definition={p} version={p.version} published={p.status === "active"} editable={p.status !== "archived" && !p.sync_pending} save={saveFlow} />
              <div className="grid">
                <section className="card">
                  <div className="block">
                    <h2>Purpose</h2>
                    <p className="prose">{p.description || p.name}</p>
                  </div>
                  <div className="block">
                    <h2>Successful completion</h2>
                    <div className="prose">{p.completion_criteria}</div>
                  </div>
                  <div className="block">
                    <h2>Latest execution</h2>
                    {executions[0] ? (
                      <>
                        <div className="row">
                          <Pill state={executions[0].record.state} />
                          <span className="muted small">
                            {date(executions[0].record.created_at)}
                          </span>
                        </div>
                        <p className="prose">
                          {executions[0].record.result ||
                            executions[0].record.error ||
                            executions[0].record.current_step ||
                            "Waiting for the owner to begin."}
                        </p>
                        <button
                          style={{ marginTop: 12 }}
                          onClick={() => setTab("runs")}
                        >
                          View runs →
                        </button>
                      </>
                    ) : (
                      <p className="muted">No executions yet.</p>
                    )}
                  </div>
                </section>
                <aside className="card">
                  <h2>Operations</h2>
                  <p>
                    {
                      (p.assignments || []).filter((x) => x.status === "active")
                        .length
                    }{" "}
                    enabled assignments · {(p.assignments || []).length} total
                  </p>
                  <p className="small muted">
                    Publishing and draft controls are at the top of this page.
                    Use Assignments to control individual agents, parameters and schedules.
                  </p>
                  <button onClick={() => setTab("assignments")}>
                    Manage assignments
                  </button>
                  <p className="small muted">
                    Recent runs needing attention:{" "}
                    {
                      executions.filter(
                        (r) =>
                          ["blocked", "failed", "waiting"].includes(
                            r.record.state,
                          ) || r.record.delivery_warning,
                      ).length
                    }
                  </p>
                  <div className="row" style={{ marginTop: 25 }}>
                    {p.status === "active" ? (
                      <>
                        <button
                          className="primary"
                          disabled={busy || p.sync_pending}
                          onClick={() => {
                            const active = (p.assignments || []).filter(
                              (x) => x.status === "active" && !x.sync_pending,
                            );
                            if (active.length === 1) prepareRun(active[0]);
                            else setTab("assignments");
                          }}
                        >
                          Run now
                        </button>
                      </>
                    ) : null}
                  </div>
                  {p.status !== "archived" && (
                    <button
                      style={{ marginTop: 25 }}
                      disabled={busy}
                      onClick={() => {
                        if (
                          window.confirm(
                            "Archive this process? Future scheduled runs will stop. Existing runs will continue.",
                          )
                        )
                          mutate("archive");
                      }}
                    >
                      Archive process
                    </button>
                  )}
                </aside>
              </div>
            </>
          ) : tab === "assignments" ? (
            <Assignments
              items={(p.assignments || []).map((x) => ({
                ...x,
                next_run_at:
                  x.next_run_at ||
                  runs.find(
                    (r) =>
                      r.assignment_id === x.id && r.record.schedule_enabled,
                  )?.record.next_run_at,
              }))}
              versions={detail.versions}
              agents={agents}
              processStatus={p.status}
              api={(path, method, body) => api(`/${p.id}${path}`, method, body)}
              onChanged={async () => {
                await loadDetail(p.id);
                await loadRuns(p.id);
                await load();
              }}
              onRun={prepareRun}
            />
          ) : tab === "triggers" ? (
            <section className="card">
              <div className="row between head">
                <div>
                  <h2 style={{ margin: 0 }}>Event triggers</h2>
                  <p className="small muted">
                    App events start an assignment with mapped parameters. Triggers are configured per assignment.
                  </p>
                </div>
                <span className="small muted">
                  {(p.assignments || []).length} assignment{(p.assignments || []).length === 1 ? "" : "s"}
                </span>
              </div>
              {(p.assignments || []).length ? (
                (p.assignments || []).map((assignment) => (
                  <section className="card" key={assignment.id} style={{ marginTop: 16 }}>
                    <div className="row between">
                      <div>
                        <h2 style={{ marginBottom: 4 }}>{assignment.name}</h2>
                        <p className="small muted">
                          Procedure v{assignment.procedure_version}
                        </p>
                      </div>
                      <Pill state={assignment.status} />
                    </div>
                    <Triggers
                      assignment={assignment}
                      parameters={
                        detail.versions.find(
                          (v) => v.version === assignment.procedure_version,
                        )?.definition.parameters || []
                      }
                      api={(path, method, body) =>
                        api(`/${p.id}${path}`, method, body)
                      }
                      processStatus={p.status}
                    />
                  </section>
                ))
              ) : (
                <div className="empty">
                  <h2>No assignments yet</h2>
                  <p>Create an assignment before configuring an event trigger.</p>
                  <button onClick={() => setTab("assignments")}>Manage assignments</button>
                </div>
              )}
            </section>
          ) : tab === "quality" ? (
            <QualityTab
              api={(path, method, body) => api(`/${p.id}${path}`, method, body)}
              agentName={ownerName}
              currentVersion={p.version}
              onOpenRun={(id) => {
                setSelectedRunID(id);
                setTab("runs");
              }}
            />
          ) : tab === "procedure" ? (
            <section className="card">
              <div className="row between head">
                <h2 style={{ margin: 0 }}>Procedure</h2>
                <select
                  aria-label="Procedure version"
                  style={{ width: "auto" }}
                  value={version || p.version}
                  onChange={(e) => setVersion(Number(e.target.value))}
                >
                  {detail.versions.map((v) => (
                    <option key={v.version} value={v.version}>
                      Version {v.version}
                      {v.version === p.version ? " · current" : ""}
                    </option>
                  ))}
                </select>
              </div>
              {version > 0 && version !== p.version && (
                <div className="notice">
                  Historical procedure. Current settings use version {p.version}
                  .
                </div>
              )}
              {chosen && (
                <ReadinessCard
                  definition={chosen}
                  assignments={version > 0 && version !== p.version ? [] : p.assignments}
                  status={version > 0 && version !== p.version ? undefined : p.status}
                />
              )}
              {chosen && <EditableProcedureFlow definition={chosen} version={version || p.version} published={p.status === "active"} editable={(version === 0 || version === p.version) && p.status !== "archived" && !p.sync_pending} save={saveFlow} />}
              {!!chosen?.parameters?.length && (
                <div className="block">
                  <h2>Parameters</h2>
                  {chosen.parameters.map((f) => (
                    <p key={f.key}>
                      <strong>{f.label || f.key}</strong> · {f.type}
                      {f.required ? " · required" : ""}
                      {f.default !== undefined
                        ? ` · default: ${String(f.default)}`
                        : ""}
                    </p>
                  ))}
                </div>
              )}
              {chosen ? (
                fields.map(([key, label]) => (
                  <div className="block" key={key}>
                    <h2>{label}</h2>
                    <div className="prose">
                      {chosen[key] || "None specified."}
                    </div>
                  </div>
                ))
              ) : (
                <p role="alert">This procedure version is unavailable.</p>
              )}
            </section>
          ) : (
            <>
              <div className="row between head">
                <p className="muted">
                  Progress and results from single-agent and team runs.
                </p>
                <button
                  disabled={busy}
                  onClick={() => work(() => loadRuns(p.id))}
                >
                  Refresh history
                </button>
              </div>
              <div className="row filters">
                <select
                  aria-label="Filter run assignment"
                  value={assignmentFilter}
                  onChange={(e) => setAssignmentFilter(e.target.value)}
                >
                  <option value="">All assignments</option>
                  {(p.assignments || []).map((x) => (
                    <option key={x.id} value={x.id}>
                      {x.name}
                    </option>
                  ))}
                </select>
                <select
                  aria-label="Filter run agent"
                  value={runOwnerFilter}
                  onChange={(e) => setRunOwnerFilter(Number(e.target.value))}
                >
                  <option value="0">All agents</option>
                  {agents.map((x) => (
                    <option key={x.id} value={x.id}>
                      {x.name}
                    </option>
                  ))}
                </select>
                <select
                  aria-label="Filter run state"
                  value={runStateFilter}
                  onChange={(e) => setRunStateFilter(e.target.value)}
                >
                  <option value="">All outcomes</option>
                  {[
                    "queued",
                    "running",
                    "waiting",
                    "scheduled",
                    "blocked",
                    "completed",
                    "failed",
                    "cancelled",
                  ].map((x) => (
                    <option key={x}>{x}</option>
                  ))}
                </select>
                <select
                  aria-label="Filter run rating"
                  value={runRatingFilter}
                  onChange={(e) => setRunRatingFilter(e.target.value)}
                >
                  <option value="">All ratings</option>
                  <option value="low">Rated 2 or lower</option>
                  <option value="unrated">Finished, unrated</option>
                </select>
              </div>
              {filteredExecutions.length || selectedExecution ? (
                selectedExecution ? (
                  <div className="run-detail-page">
                    <RunDetailCard
                      entry={selectedExecution}
                      ownerName={ownerName}
                      agents={agents}
                      projectId={props.projectId!}
                      toolSources={toolSources}
                      api={(path, method, body) =>
                        api(`/${p.id}${path}`, method, body)
                      }
                      onChanged={() => loadRuns(p.id)}
                      onBack={() => setSelectedRunID("")}
                      onProcedure={() => {
                        setVersion(selectedExecution.version);
                        setTab("procedure");
                      }}
                    />
                  </div>
                ) : (
                  <div className="run-browser">
                    <div className="run-list" aria-label={`${p.name} runs`}>
                      {filteredExecutions.map((run) => (
                        <button
                          key={run.record.id}
                          className={selectedRunID === run.record.id ? "on" : ""}
                          data-state={run.record.state}
                          aria-pressed={selectedRunID === run.record.id}
                          onClick={() => setSelectedRunID(run.record.id)}
                        >
                          <span className="run-list-title">
                            <strong>{run.assignment?.name || run.record.title}</strong>
                            <RatingBadge rating={run.record.rating} />
                            <Pill state={run.record.state} />
                          </span>
                          <span className="sub">
                            {date(run.record.created_at)} · Procedure v{run.version}
                          </span>
                          <span className="sub">
                            {run.record.current_step ||
                              (run.record.workflow ? "Team workflow" : "Direct run")}
                          </span>
                        </button>
                      ))}
                      {runsCursor && (
                        <button className="load-more" disabled={busy} onClick={()=>work(()=>loadRuns(p.id,true))}>Load older runs</button>
                      )}
                    </div>
                    <div className="empty">
                      <h2>Select a run</h2>
                      <p>Choose an execution to inspect its current step, worker activity, outcome, and tool calls.</p>
                    </div>
                  </div>
                )
              ) : (
                <div className="empty">
                  <h2>No runs yet</h2>
                  <p>Executions will appear here when this process starts.</p>
                </div>
              )}
            </>
          )}
        </>
      )}
      {runModal && p && runAssignment && (
        <div className="overlay">
          <section
            role="dialog"
            aria-modal="true"
            aria-labelledby="pc-run-title"
            className="card dialog"
          >
            <h2 id="pc-run-title">Run {runAssignment.name}</h2>
            <p className="muted">
              {detail?.versions.find(
                (v) => v.version === runAssignment.procedure_version,
              )?.definition.steps?.length ? (
                <>
                  This run follows procedure version{" "}
                  {runAssignment.procedure_version} with its assigned roles.{" "}
                  {ownerName(runAssignment.owner_agent_id)} coordinates the run.
                  Progress and results appear here in Processes.
                </>
              ) : (
                <>
                  {ownerName(runAssignment.owner_agent_id)} receives procedure
                  version {runAssignment.procedure_version}, tracked here in
                  Processes.
                </>
              )}
            </p>
            <div className="field"><label htmlFor="pc-run-control">Run control</label><select id="pc-run-control" value={runControlMode} onChange={e => setRunControlMode(e.target.value as "automatic" | "step_by_step")}><option value="automatic">Automatic · run ready steps</option>{detail?.versions.find(v => v.version === runAssignment.procedure_version)?.definition.steps?.length ? <option value="step_by_step">Step by step · review before advancing</option> : null}</select><p className="small muted">Step by step prepares the run and waits for you to release each step. Independent branches can be selected together. Human approval still requires its own evidence.</p></div>
            <ParameterValues
              fields={runSchema}
              values={{ ...runAssignment.parameters, ...runParameters }}
              prefix="run-parameter"
              onChange={setRunParameters}
            />
            <p className="small muted">
              Parameter changes here apply only to this run.
            </p>
            <div className="field" style={{ marginTop: 20 }}>
              <label htmlFor="pc-run-input">Run-specific context</label>
              <textarea
                autoFocus
                id="pc-run-input"
                rows={5}
                value={runInput}
                onChange={(e) => setRunInput(e.target.value)}
                placeholder="For example: review September’s records."
              />
            </div>
            {error && (
              <div className="notice" role="alert">
                {error}
              </div>
            )}
            <div className="row" style={{ justifyContent: "flex-end" }}>
              <button disabled={busy} onClick={() => setRunModal(false)}>
                Cancel
              </button>
              <button
                className="primary"
                disabled={busy}
                onClick={() =>
                  work(async () => {
                    const r = await api(`/${p.id}/start`, "POST", {
                      assignment_id: runAssignment.id,
                      parameters: runParameters,
                      idempotency_key: runKey,
                      control_mode: runControlMode,
                      inputs: runInput,
                    });
                    setRunModal(false);
                    setNotice(
                      r.delivery_warning
                        ? `Run created; delivery needs attention: ${r.delivery_warning}`
                        : runControlMode === "step_by_step" ? "Run prepared. Select a ready step to begin." : "Run created and sent to the owner.",
                    );
                    setTab("runs");
                    await loadRuns(p.id);
                    await loadProjectRuns();
                  })
                }
              >
                {busy ? "Starting…" : "Start run"}
              </button>
            </div>
          </section>
        </div>
      )}
    </div></LiveContext.Provider>
  );
}
