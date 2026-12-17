import { createContext, useContext, useLayoutEffect, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";

interface NativePanelProps {
  installId: number;
  projectId: string;
}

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
  onEvent: (event: AppEventEnvelope<T>) => void,
) {
  const handlerRef = useRef(onEvent);
  handlerRef.current = onEvent;
  useEffect(() => {
    if (!app || !projectId) return;
    const handler = (event: AppEventEnvelope<T>) => handlerRef.current(event);
    const bridge = (window as unknown as {
      __aptevaAppEvents?: {
        subscribe(app: string, projectId: string, fn: (event: AppEventEnvelope<T>) => void): () => void;
      };
    }).__aptevaAppEvents;
    if (bridge) return bridge.subscribe(app, projectId, handler);

    let lastSeq = 0;
    let source: EventSource | null = null;
    let cancelled = false;
    let reconnectTimer: number | null = null;
    const connect = () => {
      if (cancelled) return;
      const url = `/api/app-events/${encodeURIComponent(app)}?project_id=${encodeURIComponent(projectId)}${lastSeq > 0 ? `&since=${lastSeq}` : ""}`;
      source = new EventSource(url, { withCredentials: true });
      source.onmessage = (message) => {
        try {
          const event = JSON.parse(message.data) as AppEventEnvelope<T>;
          if (event.seq <= lastSeq) return;
          lastSeq = event.seq;
          handlerRef.current(event);
        } catch {}
      };
      source.onerror = () => {
        if (source?.readyState === EventSource.CLOSED) {
          if (reconnectTimer) window.clearTimeout(reconnectTimer);
          reconnectTimer = window.setTimeout(connect, 2000);
        }
      };
    };
    connect();
    return () => {
      cancelled = true;
      if (reconnectTimer) window.clearTimeout(reconnectTimer);
      source?.close();
    };
  }, [app, projectId]);
}

interface Agent {
  id: number;
  name: string;
  status: string;
  directive?: string;
  directive_etag?: string;
}

interface AgentCapability {
  app_name: string;
  install_id: number;
}

interface Model {
  gateway_model?: string;
  display_name?: string;
  provider?: string;
  model_id?: string;
}

interface RealtimeProvider {
  name: string;
  models?: Record<string, string>;
  default_voice?: string;
}

interface EnvironmentSummary { id: string; name: string }
interface EnvironmentPage { items: EnvironmentSummary[]; next_cursor: string | null; has_more: boolean }
interface Environment {
  id: string;
  name: string;
  description?: string;
  spec?: EnvironmentSpec;
}

interface IntegrationRole {
  role: string;
  kind?: string;
  compatible_slugs?: string[];
}

interface CatalogApp {
  install_id: number;
  name: string;
  display_name?: string;
  description?: string;
  integration_roles?: IntegrationRole[];
}

interface Connection {
  id: number;
  app_slug: string;
  name: string;
  status: string;
}

interface Integration {
  slug: string;
  name: string;
  description?: string;
  tool_count?: number;
}

interface ManagedMCP {
  id: number;
  name: string;
  description?: string;
  status: string;
  tool_count: number;
}

interface EnvironmentTool {
  name: string;
  description?: string;
  inputSchema?: Record<string, any>;
}

interface SeedStep {
  app: string;
  tool: string;
  input: Record<string, any>;
}

interface EnvironmentSpec {
  version: number;
  ttl_seconds: number;
  app_install_ids: number[];
  connection_ids: number[];
  mcp_server_ids: number[];
  network_mode: string;
  integration_mode: string;
  integration_bindings: Record<string, any>[];
  seeds: SeedStep[];
  protocol_fixtures?: { id: string; pack: string; version: string; target_app: string; config?: Record<string, any> }[];
}

interface TaskDraft {
  id: number;
  name: string;
  prompt: string;
  success: string;
}

interface TargetDraft {
  name: string;
  directive: string;
  mode?: "autonomous" | "cautious" | "learn";
  config?: string;
}

interface Target {
  agent_id?: number;
  draft?: TargetDraft;
  agent_name?: string;
  model?: string;
  provider?: string;
}

interface Assertion {
  name: string;
  type?: string;
  app?: string;
  mcp?: string;
  tool?: string;
  input?: Record<string, any>;
  path?: string;
  equals?: any;
  method?: string;
  host?: string;
  min_calls?: number;
  agent_alias?: string;
  event_type?: string;
  fixture?: string;
	weight?: number;
	critical?: boolean;
	category?: string;
	disqualifying?: boolean;
	evidence_any_of?: Assertion[];
}

interface WeightedGoal { text: string; weight?: number; critical?: boolean; category?: string }

interface EvalCase {
  id: string;
  suite_id: string;
  name: string;
  prompt: string;
  mode?: "text" | "voice";
  voice?: VoiceCase;
  goals: Array<string | WeightedGoal>;
  assertions: Assertion[];
  environment_id?: string;
	rating_profile?: "agentic-quality-v2";
  timeout_seconds: number;
  max_turns: number;
  enabled: boolean;
  held_out?: boolean;
  revision: number;
}

interface VoiceCase {
  caller_name?: string;
  caller_persona?: string;
  caller_goal: string;
  caller_behavior?: string;
  provider?: string;
  voice?: string;
  caller_provider?: string;
  caller_voice?: string;
  greeting?: string;
  max_first_response_ms?: number;
  max_average_response_ms?: number;
  transport?: "direct" | "carrier";
  protocol_fixture?: string;
  audio_conditions?: VoiceAudioConditions;
}

interface VoiceAudioConditions {
  preset: "clean" | "office" | "cafe" | "street" | "train_station" | "poor_phone";
  intensity: "light" | "moderate" | "heavy";
  codec: "none" | "g711_mulaw";
  seed: number;
}

interface VoiceTranscriptTurn {
  speaker: string;
  text: string;
  time: string;
  at_ms: number;
}

interface VoiceCall {
  id: string;
  status: string;
  error?: string;
  validity?: {
    status: string;
    reasons?: string[];
  };
  transcript: VoiceTranscriptTurn[];
  metrics: {
    duration_ms: number;
    first_response_ms?: number;
    average_response_ms?: number;
    receptionist_audio_seconds: number;
    caller_audio_seconds: number;
    delivered_caller_audio_seconds?: number;
    interruptions: number;
    tool_calls: number;
    realtime_errors: number;
    receptionist_realtime_errors: number;
    caller_realtime_errors: number;
    dropped_audio_events: number;
    ended_by: string;
    audio_conditions?: {
      preset: string;
      intensity: string;
      codec: string;
      seed: number;
      target_snr_db?: number;
      processed_frames: number;
      clipped_samples: number;
    };
  };
  delivered_caller_recording?: string;
}

interface AssertionResult {
  name?: string;
  passed: boolean;
  actual?: any;
  message?: string;
  gating?: boolean;
}

interface LiveVoiceCall {
  call_id: string;
  run_id: string;
  status: string;
  transcript: VoiceTranscriptTurn[];
}

type LiveVoiceCalls = Record<string, LiveVoiceCall>;

interface Suite {
  id: string;
  name: string;
  description?: string;
  environment_id?: string;
  judge_model?: string;
  continuous_targets?: Target[];
  schedule_minutes?: number;
  required_pass_rate: number;
  enabled: boolean;
  revision: number;
  next_run_at?: string;
  cases: EvalCase[];
}

interface Metrics {
  provider?: string;
  model?: string;
  llm_calls: number;
  tokens_in: number;
  tokens_out: number;
  cost_usd: number;
  tool_calls: number;
  errors: number;
}

interface TraceEvent {
  index: number;
  role: string;
  content?: string;
  tool_call?: {
    name: string;
    input?: any;
    output?: string;
    is_error?: boolean;
  };
}

interface EvalRun {
  attempts?: Array<{ attempt: number; status: string; primary_error?: string; environment_run_id?: string; runtime_id?: string; cleanup?: { request_error?: string; [key: string]: unknown } }>;
  id: string;
  case_id: string;
  status: string;
	outcome?: string;
  stage?: string;
  environment_run_id?: string;
  target_index: number;
  repetition: number;
  case: EvalCase;
  target: Target;
  overall_score?: number;
  correctness_score?: number;
  judge_score?: number;
	quality_score?: number;
  error?: string;
  assertions: AssertionResult[];
  suggestions?: { id: string; directive: string; reason: string; status: string }[];
  voice_call?: VoiceCall;
  execution?: {
    status: string;
    reason: string;
    turns: number;
    trace: TraceEvent[];
    metrics: Metrics;
  };
  judge?: {
    passed: boolean;
    score: number;
    reasoning: string;
    per_goal: GoalVerdict[];
  };
}

interface GoalVerdict {
  goal: string;
  score?: number;
  passed: boolean;
  why: string;
}

interface DisplayGoal extends GoalVerdict {
  judged: boolean;
}

interface TargetSummary {
  scored: number;
  target_index: number;
  target: Target;
  runs: number;
  passed: number;
  pass_rate: number;
  average_score: number;
  average_cost_usd: number;
  average_tokens: number;
  average_duration_ms?: number;
  average_turns?: number;
}

interface SideStats {
  runs: number;
  scored: number;
  passed: number;
  errors: number;
  pass_rate: number;
  cases: number;
  consistent_cases: number;
  average_score: number;
  average_cost_usd: number;
  average_tokens: number;
  average_duration_ms: number;
  p50_duration_ms: number;
  p95_duration_ms: number;
  average_turns: number;
  average_tool_calls: number;
}
interface SplitScore {
  baseline: SideStats;
  candidate: SideStats;
  pass_rate_change_points: number;
  cost_change?: number;
  tokens_change?: number;
  latency_change?: number;
  latency_p95_change?: number;
}
interface CaseSide { runs: number; scored: number; passed: number; errors: number; average_score: number }
interface ScoreCase { case_id: string; name: string; held_out: boolean; baseline: CaseSide; candidate: CaseSide; change: string }
interface Scorecard { training: SplitScore; held_out: SplitScore; cases: ScoreCase[]; regressions: ScoreCase[]; held_out_looks: number }
interface GateCheck { name: string; passed: boolean; kind: "blocking" | "tradeoff" | "info"; detail: string }
interface Gate { passed: boolean; needs_acceptance: string[]; generalizes: boolean; checks: GateCheck[] }
interface FailureEvidence { case_id: string; case: string; task: string; runs: number; failed: number; failed_checks?: string[]; missed_goals?: string[]; final_replies?: string[] }
interface Improvement {
  id: string;
  suite_id: string;
  agent_id: number;
  agent_name: string;
  status: string;
  base_directive: string;
  candidate_directive: string;
  candidate_source: string;
  hypothesis: string;
  changes: string[];
  proposer_model?: string;
  judge_model?: string;
  repetitions: number;
  baseline_experiment_id?: string;
  comparison_experiment_id?: string;
  failures: FailureEvidence[];
  scorecard?: Scorecard;
  gate?: Gate;
  decision_note?: string;
  error?: string;
  created_at: string;
  decided_at?: string;
}

interface Summary {
  scored: number;
  cancelled: number;
  cancelling: number;
  total: number;
  queued: number;
  running: number;
  passed: number;
  failed: number;
  errors: number;
  pass_rate: number;
  average_score: number;
  targets: TargetSummary[];
}

interface Experiment {
  id: string;
  suite_id: string;
  name: string;
  trigger_type: string;
  status: string;
  targets: Target[];
  repetitions: number;
  judge_model?: string;
  created_at: string;
  finished_at?: string;
  summary?: Summary;
  runs?: EvalRun[];
}

interface Catalog {
  agents: Agent[];
  models: Model[];
  environments: EnvironmentSummary[];
  environment_next_cursor?: string | null;
  environment_has_more?: boolean;
  apps: CatalogApp[];
  connections: Connection[];
  integrations: Integration[];
  managed_mcps: ManagedMCP[];
  snapshots: any[];
  realtime_providers: RealtimeProvider[];
}

const API = "/api/apps/evals/api";
function client(installID: number, projectID: string) {
  function appURL(path: string) {
    const url = new URL(API + path, window.location.origin);
    if (installID) url.searchParams.set("install_id", String(installID));
    if (projectID) url.searchParams.set("project_id", projectID);
    return url.pathname + url.search;
  }
  async function request<T>(path: string, init?: RequestInit): Promise<T> {
    const response = await fetch(appURL(path), {
      ...init, headers: { "Content-Type": "application/json", ...init?.headers },
    });
    if (!response.ok) {
      const body = await response.json().catch(() => ({}));
      throw new Error(body.error || response.statusText || "Request failed");
    }
    return response.json();
  }
  return { request, appURL };
}
const Client = createContext(client(0, ""));
const Actions = createContext({
  refresh: () => {},
  canRetry: false,
  historyNotice: "",
});

const modelID = (model: Model) =>
  model.gateway_model || `${model.provider || ""}/${model.model_id || ""}`.replace(/^\//, "");
const modelLabel = (model: Model) => model.display_name || modelID(model);
const providerNames: Record<string, string> = { anthropic: "Anthropic", "opencode-go": "OpenCode Go", "openai-codex": "OpenAI Codex", openai: "OpenAI", google: "Google", fireworks: "Fireworks", venice: "Venice" };
const providerLabel = (provider: string) => providerNames[provider] || provider || "Other";
// The LLM app lists every model of every provider connection in the project,
// so the options are grouped by the connection they come from.
function ModelOptions({ models }: { models: Model[] }) {
  const groups = new Map<string, Model[]>();
  for (const model of models) {
    const key = model.provider || "";
    groups.set(key, [...(groups.get(key) || []), model]);
  }
  return <>{[...groups.entries()].map(([provider, items]) => <optgroup key={provider || "other"} label={providerLabel(provider)}>{items.map(item => <option key={modelID(item)} value={modelID(item)}>{modelLabel(item)}</option>)}</optgroup>)}</>;
}
const targetName = (target: Target) => target.agent_name || target.draft?.name || (target.agent_id ? String(target.agent_id) : "Hidden setup");
const targetDescription = (target: Target) => `${targetName(target)} · ${target.model || "default"}`;
const audioPresetOptions: { value: VoiceAudioConditions["preset"]; label: string }[] = [
  { value: "clean", label: "Clean audio" },
  { value: "office", label: "Busy office" },
  { value: "cafe", label: "Cafe" },
  { value: "street", label: "Street traffic" },
  { value: "train_station", label: "Train station" },
  { value: "poor_phone", label: "Poor phone line" },
];
const audioPresetLabel = (value?: string) =>
  audioPresetOptions.find((option) => option.value === value)?.label || "Clean audio";
const pct = (value?: number) => `${Math.round((value || 0) * 100)}%`;
const score = (value?: number) => (value == null ? "-" : String(Math.round(value)));
const resultTone = (value: number | undefined, passed: boolean) =>
  value == null ? (passed ? "good" : "bad") : value >= 80 ? "good" : value >= 50 ? "warn" : "bad";
const resultLabel = (value: number | undefined, passed: boolean) =>
  value == null ? (passed ? "Met" : "Missed") : value >= 80 ? "Met" : value >= 50 ? "Partial" : "Missed";
const visibleGoals = (run: EvalRun): DisplayGoal[] => {
  if (run.judge?.per_goal?.length) {
    return run.judge.per_goal.map((goal) => ({ ...goal, judged: true }));
  }
	return (run.case.goals || []).map((goal) => ({ goal: typeof goal === "string" ? goal : goal.text, passed: false, why: "", judged: false }));
};
const goalText = (goal: string | WeightedGoal) => typeof goal === "string" ? goal : goal.text;
const goalsFromText = (value: string) => value.split("\n").map((line) => line.trim()).filter(Boolean);
const formatDate = (value: string) => new Date(value).toLocaleString([], {
  month: "short",
  day: "numeric",
  hour: "2-digit",
  minute: "2-digit",
});
const scheduleLabel = (minutes?: number) => {
  if (!minutes) return "Manual";
  if (minutes === 60) return "Hourly";
  if (minutes === 360) return "Every 6 hours";
  if (minutes === 1440) return "Daily";
  if (minutes === 10080) return "Weekly";
  return `Every ${minutes} minutes`;
};
const scenarioCountLabel = (count: number) => `${count} ${count === 1 ? "scenario" : "scenarios"}`;
const stageLabel = (stage?: string) => ({
  cancelling: "Cancelling",
  starting: "Starting",
  preparing_environment: "Preparing environment",
  spawning_agent: "Spawning agent",
  connecting_voice_call: "Connecting voice call",
  live_voice_call: "Live voice call",
  sending_task: "Sending task",
  agent_running: "Agent working",
  checking_results: "Checking results",
  judging: "Judging",
  completed: "Complete",
  invalid_simulation: "Invalid simulation",
  failed: "Failed",
}[stage || ""] || "Running");
const seconds = (ms?: number) => ms ? `${(ms / 1000).toFixed(ms < 10000 ? 1 : 0)}s` : "—";
const summaryScore = (summary?: Summary) => summary?.scored ? score(summary.average_score) : "—";
const summaryRate = (summary?: Summary) => summary && summary.passed + summary.failed + summary.errors > 0 ? pct(summary.pass_rate) : "—";
const experimentOutcome = (experiment: Experiment) => {
  const summary = experiment.summary;
  if (summary?.cancelling) return "Cancelling";
  if (summary?.cancelled) return summary.cancelled === summary.total ? "Cancelled" : "Partly cancelled";
  if (experiment.status !== "completed") return experiment.status;
  if (!summary || !summary.total) return "Unscored";
  if (summary.errors && !summary.failed) return "error";
  return summary.failed + summary.errors > 0 ? "fail" : "pass";
};
const suiteHealth = (suite: Suite, experiments: Experiment[]) => {
  if (!suite.enabled) return { label: "Paused", tone: "muted" };
  const relevant = (suite.schedule_minutes || 0) > 0
    ? experiments.find((experiment) => experiment.trigger_type === "schedule")
    : experiments[0];
  if (!relevant) return { label: (suite.schedule_minutes || 0) > 0 ? "Waiting" : "Not run", tone: "muted" };
  if (relevant.summary?.cancelled || relevant.summary?.cancelling) return { label: experimentOutcome(relevant), tone: "muted" };
  if (relevant.summary?.errors && !relevant.summary.passed && !relevant.summary.failed) return { label: "Error", tone: "bad" };
  if (relevant.status === "queued" || relevant.status === "running") {
    return { label: relevant.status === "queued" ? "Queued" : "Running", tone: "active" };
  }
  if (relevant.status !== "completed" || !relevant.summary) return { label: "Error", tone: "bad" };
  const passing = relevant.summary.pass_rate >= suite.required_pass_rate;
  return { label: passing ? "Passing" : "Regression", tone: passing ? "good" : "bad" };
};

const styles = `
.ev-controls{display:flex;flex-wrap:wrap;align-items:center;gap:8px;margin:12px 0}
.ev-controls .ev-field{width:min(230px,100%);flex:1 1 160px;max-width:320px}
.ev-controls .ev-muted{margin-right:auto}.ev-attempt{border-top:1px solid var(--color-border);padding:10px 0}
.ev-attempt pre{white-space:pre-wrap;overflow-wrap:anywhere;font-size:12px;max-height:230px;overflow:auto}
.ev-drawer:focus{outline:none}.ev-drawer summary{cursor:pointer}.ev-setup>.ev-actions{margin:8px 0}

.ev-shell,.ev-shell *{box-sizing:border-box}.ev-shell{height:100%;width:100%;overflow:auto;background:var(--color-bg);color:var(--color-text)}
.ev-page{width:100%;min-width:0;padding:20px}.ev-toolbar{display:flex;align-items:flex-end;justify-content:space-between;gap:16px;margin-bottom:16px}
.ev-title{margin:0;font-size:20px;line-height:1.2;font-weight:650}.ev-tabs{display:flex;gap:18px;margin-top:10px}.ev-tab{padding:0 0 6px;border-bottom:2px solid transparent;color:var(--color-text-dim);font-size:13px}.ev-tab[data-active=true]{border-color:var(--color-accent);color:var(--color-text)}
.ev-actions{display:flex;align-items:center;gap:8px;flex-wrap:wrap}.ev-button,.ev-primary,.ev-icon-button{display:inline-flex;align-items:center;justify-content:center;border-radius:6px;font-size:13px;line-height:1;white-space:nowrap}.ev-button{min-height:34px;padding:0 12px;border:1px solid var(--color-border);color:var(--color-text)}.ev-button:hover{background:var(--color-bg-hover)}.ev-primary{min-height:36px;padding:0 14px;background:var(--color-accent);color:var(--color-bg);font-weight:650}.ev-primary:disabled,.ev-button:disabled{opacity:.4;cursor:not-allowed}.ev-icon-button{width:32px;height:32px;color:var(--color-text-dim);font-size:20px}.ev-icon-button:hover{color:var(--color-text);background:var(--color-bg-hover)}
.ev-error{display:flex;align-items:center;justify-content:space-between;gap:16px;margin-bottom:14px;padding:10px 12px;border:1px solid color-mix(in srgb,var(--color-error) 45%,transparent);border-radius:6px;background:color-mix(in srgb,var(--color-error) 10%,transparent);color:var(--color-error);font-size:12px}
.ev-workspace{display:grid;grid-template-columns:minmax(280px,360px) minmax(0,1fr);min-height:calc(100vh - 126px);border:1px solid var(--color-border);border-radius:6px;overflow:hidden}.ev-run-list{min-width:0;border-right:1px solid var(--color-border);background:var(--color-bg-card)}.ev-pane-heading{display:flex;align-items:center;justify-content:space-between;min-height:44px;padding:0 14px;border-bottom:1px solid var(--color-border);font-size:11px;font-weight:650;text-transform:uppercase;color:var(--color-text-dim)}
.ev-run-row{display:block;width:100%;padding:12px 14px;border-bottom:1px solid var(--color-border);text-align:left}.ev-run-row:hover{background:var(--color-bg-hover)}.ev-run-row[data-active=true]{background:var(--color-bg)}.ev-run-name{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:13px;font-weight:600}.ev-run-meta,.ev-muted{color:var(--color-text-dim);font-size:11px}.ev-run-meta{display:flex;justify-content:space-between;gap:10px;margin-top:5px}.ev-run-stat{font-variant-numeric:tabular-nums}
.ev-eval-row{display:block;width:100%;padding:12px 14px;border-bottom:1px solid var(--color-border);text-align:left}.ev-eval-row:hover{background:var(--color-bg-hover)}.ev-eval-row[data-active=true]{background:var(--color-bg)}.ev-eval-row-head{display:flex;align-items:flex-start;justify-content:space-between;gap:10px}.ev-eval-row-name{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:13px;font-weight:650}.ev-eval-row-meta{display:flex;align-items:center;justify-content:space-between;gap:10px;margin-top:6px;color:var(--color-text-dim);font-size:11px}.ev-eval-row-score{font-variant-numeric:tabular-nums}
.ev-detail{min-width:0}.ev-detail-header{display:flex;align-items:flex-start;justify-content:space-between;gap:16px;padding:16px 18px;border-bottom:1px solid var(--color-border)}.ev-detail-title{margin:0;font-size:16px;font-weight:650}.ev-detail-id{margin-top:4px;color:var(--color-text-dim);font-size:11px}.ev-detail-actions{display:flex;align-items:center;gap:8px}.ev-status{font-size:11px;font-weight:700;text-transform:uppercase}.ev-status[data-tone=good]{color:var(--color-success)}.ev-status[data-tone=bad]{color:var(--color-error)}.ev-status[data-tone=active]{color:var(--color-accent)}.ev-status[data-tone=muted]{color:var(--color-text-dim)}
.ev-metrics{display:grid;grid-template-columns:repeat(6,minmax(0,1fr));border-bottom:1px solid var(--color-border)}.ev-eval-metrics{grid-template-columns:repeat(4,minmax(0,1fr))}.ev-metric{min-width:0;padding:13px 18px;border-right:1px solid var(--color-border)}.ev-metric:last-child{border-right:0}.ev-metric-label{display:block;color:var(--color-text-dim);font-size:10px;font-weight:650;text-transform:uppercase}.ev-metric-value{display:block;margin-top:4px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:18px;font-weight:650;font-variant-numeric:tabular-nums}.ev-section{padding:17px 18px;border-bottom:1px solid var(--color-border)}.ev-section:last-child{border-bottom:0}.ev-section-heading{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:9px}.ev-section-title{font-size:11px;font-weight:650;text-transform:uppercase;color:var(--color-text-dim)}
.ev-config{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));border-bottom:1px solid var(--color-border);background:var(--color-bg-card)}.ev-config-item{min-width:0;padding:11px 18px;border-right:1px solid var(--color-border)}.ev-config-item:last-child{border-right:0}.ev-config-label{display:block;color:var(--color-text-dim);font-size:9px;font-weight:650;text-transform:uppercase}.ev-config-value{display:block;margin-top:4px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:12px}.ev-selected-run-head{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:10px}.ev-selected-run-title{font-size:13px;font-weight:650}.ev-selected-run-meta{margin-top:2px;color:var(--color-text-dim);font-size:11px}.ev-history-grid{display:grid;grid-template-columns:minmax(150px,1.2fr) 100px 88px 72px 78px;gap:12px;align-items:center}.ev-table-row[data-active=true]{background:var(--color-bg-hover)}
.ev-table{border:1px solid var(--color-border);border-radius:5px;overflow:hidden}.ev-target-grid{display:grid;grid-template-columns:minmax(180px,1fr) 92px 82px 100px 90px 80px;gap:12px;align-items:center}.ev-case-grid{display:grid;grid-template-columns:minmax(180px,1.3fr) minmax(160px,1fr) 66px 70px 78px;gap:12px;align-items:center}.ev-table-head{padding:8px 11px;border-bottom:1px solid var(--color-border);background:var(--color-bg-card);color:var(--color-text-dim);font-size:10px;font-weight:650;text-transform:uppercase}.ev-table-row{width:100%;padding:9px 11px;border-bottom:1px solid var(--color-border);font-size:12px;text-align:left}.ev-table-row:last-child{border-bottom:0}.ev-table-row:hover{background:var(--color-bg-hover)}.ev-case-result:last-child>.ev-table-row{border-bottom:0}.ev-case-result[data-has-goals=true]>.ev-table-row{border-bottom:1px solid var(--color-border)}.ev-inline-goals{border-bottom:1px solid var(--color-border);background:var(--color-bg-card)}.ev-case-result:last-child .ev-inline-goals{border-bottom:0}.ev-inline-goals-head{display:flex;align-items:center;justify-content:space-between;padding:7px 12px;color:var(--color-text-dim);font-size:9px;font-weight:650;text-transform:uppercase}.ev-truncate{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.ev-empty{display:flex;min-height:220px;align-items:center;justify-content:center;padding:32px;text-align:center;color:var(--color-text-dim);font-size:13px}.ev-empty strong{display:block;margin-bottom:6px;color:var(--color-text);font-size:14px}.ev-empty .ev-primary{margin-top:14px}
.ev-plan-list{border:1px solid var(--color-border);border-radius:6px;overflow:hidden}.ev-plan{border-bottom:1px solid var(--color-border)}.ev-plan:last-child{border-bottom:0}.ev-plan-header{display:flex;align-items:center;justify-content:space-between;gap:18px;padding:14px 16px}.ev-plan-name{font-size:14px;font-weight:650}.ev-plan-meta{margin-top:4px;color:var(--color-text-dim);font-size:11px}.ev-scenarios{border-top:1px solid var(--color-border);background:var(--color-bg-card)}.ev-scenario{display:block;width:100%;padding:10px 16px;border-bottom:1px solid var(--color-border);text-align:left}.ev-scenario:last-child{border-bottom:0}.ev-scenario:hover{background:var(--color-bg-hover)}.ev-scenario-top{display:flex;align-items:center;justify-content:space-between;gap:16px}.ev-scenario-name{display:block;font-size:12px;font-weight:600}.ev-scenario-prompt{display:block;max-width:760px;margin-top:2px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:var(--color-text-dim);font-size:11px}.ev-definition-list{display:grid;gap:4px;margin-top:9px;padding-top:8px;border-top:1px solid color-mix(in srgb,var(--color-border) 70%,transparent)}.ev-definition-goal{display:grid;grid-template-columns:7px minmax(0,1fr);align-items:start;gap:8px;color:var(--color-text-dim);font-size:11px;line-height:1.4}.ev-definition-dot{width:5px;height:5px;margin-top:5px;border-radius:50%;background:var(--color-text-dim)}
.ev-drawer-backdrop{position:fixed;inset:0;z-index:40;display:flex;justify-content:flex-end;background:rgba(0,0,0,.58)}.ev-drawer{display:flex;height:100%;width:min(760px,100%);flex-direction:column;border-left:1px solid var(--color-border);background:var(--color-bg);box-shadow:0 0 30px rgba(0,0,0,.35)}.ev-drawer-header{display:flex;height:56px;flex:none;align-items:center;justify-content:space-between;padding:0 20px;border-bottom:1px solid var(--color-border)}.ev-drawer-title{font-size:14px;font-weight:650}.ev-drawer-body{min-height:0;flex:1;overflow:auto;padding:20px}.ev-drawer-footer{display:flex;flex:none;justify-content:flex-end;gap:8px;padding:12px 20px;border-top:1px solid var(--color-border)}
.ev-form{display:grid;gap:18px}.ev-grid-2{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px}.ev-label{display:block;margin-bottom:6px;color:var(--color-text-dim);font-size:10px;font-weight:650;text-transform:uppercase}.ev-field{display:block;width:100%;min-height:38px;padding:8px 10px;border:1px solid var(--color-border);border-radius:6px;background:var(--color-bg-card);color:var(--color-text);font:inherit;font-size:13px;outline:none}.ev-field:focus{border-color:var(--color-accent)}textarea.ev-field{resize:vertical;line-height:1.45}.ev-help{display:block;margin-top:5px;color:var(--color-text-dim);font-size:11px;line-height:1.4}.ev-search{position:relative}.ev-search-menu{position:absolute;z-index:10;top:calc(100% + 4px);width:100%;max-height:230px;overflow:auto;border:1px solid var(--color-border);border-radius:6px;background:var(--color-bg);box-shadow:0 12px 28px rgba(0,0,0,.3)}.ev-search-option{display:block;width:100%;padding:9px 10px;border-bottom:1px solid var(--color-border);font-size:12px;text-align:left}.ev-search-option:last-child{border-bottom:0}.ev-search-option:hover{background:var(--color-bg-hover)}.ev-selected{display:flex;align-items:center;justify-content:space-between;gap:12px;padding:11px 12px;border:1px solid var(--color-border);border-radius:6px;background:var(--color-bg-card)}.ev-selected-name{font-size:13px;font-weight:650}.ev-selected-meta{margin-top:2px;color:var(--color-text-dim);font-size:11px}.ev-divider{padding-top:18px;border-top:1px solid var(--color-border)}.ev-check{display:flex;align-items:center;gap:8px;font-size:12px}.ev-advanced{border-top:1px solid var(--color-border);padding-top:14px}.ev-advanced summary{cursor:pointer;color:var(--color-text-dim);font-size:12px}.ev-advanced-body{display:grid;gap:12px;margin-top:14px}
.ev-segment{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));padding:3px;border:1px solid var(--color-border);border-radius:7px;background:var(--color-bg-card)}.ev-segment button{min-height:34px;border-radius:5px;color:var(--color-text-dim);font-size:12px}.ev-segment button[data-active=true]{background:var(--color-bg);color:var(--color-text);box-shadow:0 0 0 1px var(--color-border)}
.ev-setup{padding:13px;border:1px solid var(--color-border);border-radius:6px;background:var(--color-bg-card)}.ev-setup-title{font-size:13px;font-weight:650}.ev-setup-copy{margin-top:3px;color:var(--color-text-dim);font-size:11px;line-height:1.45}.ev-summary-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:8px;margin-top:12px}.ev-summary-item{padding:9px;border:1px solid var(--color-border);border-radius:5px;background:var(--color-bg)}.ev-summary-value{display:block;font-size:14px;font-weight:650}.ev-summary-label{display:block;margin-top:2px;color:var(--color-text-dim);font-size:10px}
.ev-picker{display:grid;gap:8px}.ev-picker-list{max-height:190px;overflow:auto;border:1px solid var(--color-border);border-radius:5px}.ev-picker-row{display:flex;width:100%;align-items:flex-start;gap:9px;padding:8px 9px;border-bottom:1px solid var(--color-border);text-align:left}.ev-picker-row:last-child{border-bottom:0}.ev-picker-row:hover{background:var(--color-bg-hover)}.ev-picker-mark{display:flex;width:16px;height:16px;flex:none;align-items:center;justify-content:center;border:1px solid var(--color-border);border-radius:3px;font-size:10px}.ev-picker-row[data-selected=true] .ev-picker-mark{border-color:var(--color-accent);background:var(--color-accent);color:var(--color-bg)}.ev-picker-name{display:block;font-size:12px;font-weight:600}.ev-picker-detail{display:block;margin-top:2px;color:var(--color-text-dim);font-size:10px}.ev-chip-list{display:flex;flex-wrap:wrap;gap:6px}.ev-chip{display:inline-flex;align-items:center;gap:6px;max-width:100%;padding:5px 7px;border:1px solid var(--color-border);border-radius:5px;background:var(--color-bg);font-size:11px}.ev-chip span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.ev-chip button{color:var(--color-text-dim)}
.ev-task-list{display:grid;gap:10px}.ev-task-card{padding:12px;border:1px solid var(--color-border);border-radius:6px;background:var(--color-bg-card)}.ev-task-header{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:10px}.ev-task-number{font-size:11px;font-weight:700;text-transform:uppercase;color:var(--color-text-dim)}.ev-task-fields{display:grid;grid-template-columns:minmax(0,1.1fr) minmax(0,1fr);gap:10px}.ev-task-fields textarea{min-height:94px}.ev-seed-card{padding:10px;border:1px solid var(--color-border);border-radius:5px;background:var(--color-bg)}.ev-seed-head{display:grid;grid-template-columns:minmax(120px,.8fr) minmax(160px,1.2fr) 32px;gap:8px;align-items:center}.ev-seed-fields{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:8px;margin-top:10px}.ev-seed-fields .ev-label{text-transform:none}
.ev-inspector-summary{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));border:1px solid var(--color-border);border-radius:6px;overflow:hidden}.ev-inspector-section{margin-top:20px}.ev-result-list{border:1px solid var(--color-border);border-radius:6px;overflow:hidden}.ev-result-row{display:flex;align-items:flex-start;gap:10px;padding:9px 11px;border-bottom:1px solid var(--color-border)}.ev-result-row:last-child{border-bottom:0}.ev-trace-role{margin-bottom:4px;color:var(--color-text-dim);font-size:9px;font-weight:650;text-transform:uppercase}.ev-trace-text{white-space:pre-wrap;font-size:12px;line-height:1.45}.ev-code{max-height:170px;overflow:auto;white-space:pre-wrap;padding:8px;border-radius:4px;background:var(--color-bg-card);font-family:monospace;font-size:10px}.ev-suggestion{padding:12px;border:1px solid var(--color-border);border-radius:6px}.ev-suggestion-actions{display:flex;justify-content:flex-end;margin-top:10px}
.ev-live-stage{display:inline-flex;align-items:center;gap:7px;color:var(--color-accent);font-size:10px;font-weight:700;text-transform:uppercase}.ev-live-dot{width:7px;height:7px;border-radius:50%;background:var(--color-accent);animation:ev-live-pulse 1.25s ease-in-out infinite}.ev-live-call{border-bottom:1px solid var(--color-border);background:var(--color-bg-card)}.ev-live-call-head{display:flex;align-items:center;justify-content:space-between;gap:12px;padding:8px 12px;border-bottom:1px solid var(--color-border)}.ev-live-turn{display:grid;grid-template-columns:86px minmax(0,1fr);gap:10px;padding:8px 12px;border-bottom:1px solid var(--color-border);font-size:11px;line-height:1.45}.ev-live-turn:last-child{border-bottom:0}.ev-live-speaker{color:var(--color-text-dim);font-size:9px;font-weight:700;text-transform:uppercase}.ev-live-waiting{padding:10px 12px;color:var(--color-text-dim);font-size:11px}@keyframes ev-live-pulse{0%,100%{opacity:.35;transform:scale(.78)}50%{opacity:1;transform:scale(1)}}@media(prefers-reduced-motion:reduce){.ev-live-dot{animation:none}}
.ev-score-grid{display:grid;grid-template-columns:minmax(130px,1.3fr) repeat(4,minmax(0,1fr));gap:12px;align-items:center}.ev-score-grid>span:not(:first-child){font-variant-numeric:tabular-nums}.ev-score-case-grid{display:grid;grid-template-columns:minmax(160px,1.6fr) 90px 90px 90px 96px;gap:12px;align-items:center}.ev-check-row{display:grid;grid-template-columns:86px minmax(0,1fr);gap:12px;padding:9px 11px;border-bottom:1px solid var(--color-border);font-size:12px;line-height:1.45}.ev-check-row:last-child{border-bottom:0}.ev-check-name{font-weight:600}.ev-check-detail{display:block;color:var(--color-text-dim);font-size:11px}.ev-directives{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px}.ev-directive{max-height:320px;overflow:auto;white-space:pre-wrap;overflow-wrap:anywhere;padding:10px;border:1px solid var(--color-border);border-radius:6px;background:var(--color-bg-card);font-size:12px;line-height:1.5}.ev-change-list{margin:8px 0 0;padding-left:18px;font-size:12px;line-height:1.5}.ev-note{padding:10px 12px;border:1px solid var(--color-border);border-radius:6px;background:var(--color-bg-card);font-size:12px;line-height:1.5}@media(max-width:680px){.ev-directives{grid-template-columns:1fr}.ev-score-grid{grid-template-columns:minmax(0,1.2fr) repeat(4,minmax(0,1fr));gap:6px;font-size:11px}.ev-score-case-grid{grid-template-columns:minmax(0,1fr) 70px 70px}.ev-score-case-grid>:nth-child(2),.ev-score-case-grid>:nth-child(5){display:none}}
.ev-evaluation{border:1px solid var(--color-border);border-radius:6px;overflow:hidden}.ev-evaluation-head{padding:12px}.ev-evaluation-result{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:7px}.ev-evaluation-score{font-size:17px;font-variant-numeric:tabular-nums}.ev-evaluation-score[data-tone=good],.ev-goal-row[data-tone=good] .ev-goal-result{color:var(--color-success)}.ev-evaluation-score[data-tone=warn],.ev-goal-row[data-tone=warn] .ev-goal-result{color:#d89a2b}.ev-evaluation-score[data-tone=bad],.ev-goal-row[data-tone=bad] .ev-goal-result{color:var(--color-error)}.ev-evaluation-reason{font-size:12px;line-height:1.5}.ev-goal-list{border-top:1px solid var(--color-border)}.ev-goal-row{display:grid;grid-template-columns:7px minmax(0,1fr) auto auto;align-items:start;column-gap:9px;row-gap:3px;padding:9px 12px;border-bottom:1px solid var(--color-border)}.ev-goal-row:last-child{border-bottom:0}.ev-goal-dot{width:6px;height:6px;margin-top:5px;border-radius:50%;background:var(--color-text-dim)}.ev-goal-row[data-tone=good] .ev-goal-dot{background:var(--color-success)}.ev-goal-row[data-tone=warn] .ev-goal-dot{background:#d89a2b}.ev-goal-row[data-tone=bad] .ev-goal-dot{background:var(--color-error)}.ev-goal-row[data-tone=muted] .ev-goal-result{color:var(--color-text-dim)}.ev-goal-name{min-width:0;font-size:12px;font-weight:600;line-height:1.4}.ev-goal-result{font-size:10px;font-weight:700;text-transform:uppercase}.ev-goal-score{min-width:24px;text-align:right;font-size:12px;font-weight:650;font-variant-numeric:tabular-nums}.ev-goal-why{grid-column:2/-1;color:var(--color-text-dim);font-size:11px;line-height:1.4}
@media(max-width:900px){.ev-workspace{grid-template-columns:1fr}.ev-run-list{max-height:300px;overflow:auto;border-right:0;border-bottom:1px solid var(--color-border)}.ev-metrics{grid-template-columns:repeat(3,minmax(0,1fr))}.ev-eval-metrics,.ev-config{grid-template-columns:repeat(2,minmax(0,1fr))}.ev-metric:nth-child(3){border-right:0}.ev-metric:nth-child(n+4){border-top:1px solid var(--color-border)}.ev-eval-metrics .ev-metric:nth-child(2){border-right:0}.ev-eval-metrics .ev-metric:nth-child(3){border-top:1px solid var(--color-border);border-right:1px solid var(--color-border)}.ev-config-item:nth-child(2){border-right:0}.ev-config-item:nth-child(n+3){border-top:1px solid var(--color-border)}}
@media(max-width:680px){.ev-page{padding:14px}.ev-toolbar{align-items:stretch;flex-direction:column}.ev-actions{display:grid;grid-template-columns:1fr 1fr}.ev-actions>*{width:100%}.ev-grid-2,.ev-task-fields,.ev-seed-fields{grid-template-columns:1fr}.ev-summary-grid{grid-template-columns:repeat(2,minmax(0,1fr))}.ev-plan-header,.ev-detail-header{align-items:flex-start;flex-direction:column}.ev-plan-header .ev-actions,.ev-detail-actions{display:flex;width:100%}.ev-detail-actions .ev-button,.ev-detail-actions .ev-primary{flex:1}.ev-metrics{grid-template-columns:repeat(2,minmax(0,1fr))}.ev-metric:nth-child(2n){border-right:0}.ev-metric:nth-child(n+3){border-top:1px solid var(--color-border)}.ev-config{grid-template-columns:1fr}.ev-config-item{border-right:0;border-top:1px solid var(--color-border)}.ev-config-item:first-child{border-top:0}.ev-target-grid,.ev-case-grid,.ev-history-grid{grid-template-columns:minmax(0,1fr) 78px}.ev-table-head{display:none}.ev-table-row.ev-case-grid{grid-template-columns:minmax(0,1fr) auto auto}
.ev-case-grid>:first-child{grid-column:1/3;grid-row:1}
.ev-case-grid>:nth-child(2){grid-column:1;grid-row:2;color:var(--color-text-dim)}
.ev-case-grid>:nth-child(3){grid-column:2;grid-row:2}
.ev-case-grid>:nth-child(3)::before{content:"Repeat "}
.ev-case-grid>:nth-child(4){grid-column:3;grid-row:2;text-align:right}
.ev-case-grid>:nth-child(4)::before,.ev-history-grid>:nth-child(5)::before,.ev-target-grid>:nth-child(3)::before{content:"Score "}
.ev-case-grid>:nth-child(5){grid-column:3;grid-row:1;justify-self:end}
.ev-history-grid>:nth-child(3),.ev-target-grid>:nth-child(n+4){display:none}
.ev-target-grid>:nth-child(3){grid-column:1;grid-row:2}
.ev-detail{min-width:0}.ev-actions{flex-wrap:wrap}.ev-table-row{font-size:12px}
.ev-scenario-top{align-items:flex-start;flex-direction:column}.ev-drawer-body{padding:16px}.ev-seed-head{grid-template-columns:1fr 32px}.ev-seed-head select:nth-child(2){grid-column:1/-1;grid-row:2}.ev-selected{align-items:flex-start;flex-direction:column}.ev-selected .ev-actions{display:flex;width:100%}}
`;

function Status({ value }: { value: string }) {
  const tone = value === "pass" || value === "completed"
    ? "good"
    : value === "fail" || value === "error"
      ? "bad"
      : value === "running" || value === "queued"
        ? "active"
        : "muted";
  const label = value === "completed" ? "Complete" : value === "queued" ? "Queued" : value;
  return <span className="ev-status" data-tone={tone}>{label}</span>;
}

function LiveStage({ stage }: { stage?: string }) {
  return <span className="ev-live-stage"><span className="ev-live-dot" aria-hidden="true" />{stageLabel(stage)}</span>;
}

function LiveVoiceTranscript({ call }: { call: LiveVoiceCall }) {
  return <div className="ev-live-call">
    <div className="ev-live-call-head"><LiveStage stage="live_voice_call" /><span className="ev-muted">{call.transcript?.length || 0} turns</span></div>
    {call.transcript?.length > 0
      ? call.transcript.map((turn, index) => <div className="ev-live-turn" key={`${turn.at_ms}-${index}`}><span className="ev-live-speaker">{turn.speaker} · {(turn.at_ms / 1000).toFixed(1)}s</span><span>{turn.text}</span></div>)
      : <div className="ev-live-waiting">Waiting for the first transcript turn...</div>}
  </div>;
}

function EvalHealth({ suite, experiments }: { suite: Suite; experiments: Experiment[] }) {
  const health = suiteHealth(suite, experiments);
  return <span className="ev-status" data-tone={health.tone}>{health.label}</span>;
}

function Empty({ title, detail, action }: { title: string; detail?: string; action?: ReactNode }) {
  return <div className="ev-empty"><div><strong>{title}</strong>{detail && <div>{detail}</div>}{action}</div></div>;
}

function Metric({ label, value }: { label: string; value: string }) {
  return <div className="ev-metric"><span className="ev-metric-label">{label}</span><span className="ev-metric-value">{value}</span></div>;
}

function SearchSelect<T>({ placeholder, items, label, onSelect }: {
  placeholder: string;
  items: T[];
  label: (item: T) => string;
  onSelect: (item: T) => void;
}) {
  const [query, setQuery] = useState("");
  const [open, setOpen] = useState(false);
  const shown = useMemo(() => {
    const normalized = query.trim().toLowerCase();
    return items.filter((item) => !normalized || label(item).toLowerCase().includes(normalized)).slice(0, 10);
  }, [query, items, label]);
  return <div className="ev-search">
    <input
      value={query}
      onChange={(event) => { setQuery(event.target.value); setOpen(true); }}
      onFocus={() => setOpen(true)}
      onBlur={() => window.setTimeout(() => setOpen(false), 120)}
      placeholder={placeholder}
      className="ev-field"
    />
    {open && shown.length > 0 && <div className="ev-search-menu">
      {shown.map((item, index) => <button
        type="button"
        key={index}
        onMouseDown={(event) => event.preventDefault()}
        onClick={() => { onSelect(item); setQuery(""); setOpen(false); }}
        className="ev-search-option"
      >{label(item)}</button>)}
    </div>}
  </div>;
}

function Drawer({ title, onClose, children, footer }: {
  title: string;
  onClose: () => void;
  children: ReactNode;
  footer: ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const close = useRef(onClose);
  close.current = onClose;
  useLayoutEffect(() => {
    const panel = ref.current!;
    const previous = document.activeElement as HTMLElement | null;
    const controls = () => Array.from(panel.querySelectorAll<HTMLElement>("button, input, select, textarea, a[href], summary, [tabindex], audio[controls]"))
      .filter(el => el.tabIndex >= 0 && !el.matches(":disabled") && (!el.closest("details:not([open])") || el.tagName === "SUMMARY"));
    (panel.querySelector<HTMLElement>(".ev-drawer-body input:not(:disabled), .ev-drawer-body textarea") || panel).focus();
    function key(event: KeyboardEvent) {
      if (event.key === "Escape") { event.preventDefault(); close.current(); }
      if (event.key !== "Tab") return;
      const items = controls();
      const index = items.indexOf(document.activeElement as HTMLElement);
      if (index < 0 || (event.shiftKey ? index === 0 : index === items.length - 1)) {
        event.preventDefault();
        (items[event.shiftKey ? items.length - 1 : 0] || panel).focus();
      }
    }
    document.addEventListener("keydown", key);
    return () => { document.removeEventListener("keydown", key); previous?.focus(); };
  }, []);
  return <div className="ev-drawer-backdrop">
    <div ref={ref} role="dialog" aria-modal="true" aria-label={title} tabIndex={-1} className="ev-drawer">
      <header className="ev-drawer-header"><span className="ev-drawer-title">{title}</span><button type="button" onClick={onClose} title="Close" className="ev-icon-button">×</button></header>
      <div className="ev-drawer-body">{children}</div>
      <footer className="ev-drawer-footer">{footer}</footer>
    </div>
  </div>;
}

function TogglePicker<T>({ placeholder, items, selected, keyOf, titleOf, detailOf, onToggle }: {
  placeholder: string;
  items: T[];
  selected: Set<string>;
  keyOf: (item: T) => string;
  titleOf: (item: T) => string;
  detailOf: (item: T) => string;
  onToggle: (item: T) => void;
}) {
  const [query, setQuery] = useState("");
  const shown = useMemo(() => {
    const normalized = query.trim().toLowerCase();
    return items
      .filter((item) => !normalized || `${titleOf(item)} ${detailOf(item)}`.toLowerCase().includes(normalized))
      .sort((left, right) => Number(selected.has(keyOf(right))) - Number(selected.has(keyOf(left))))
      .slice(0, 20);
  }, [query, items, selected, keyOf, titleOf, detailOf]);
  return <div className="ev-picker">
    <input value={query} onChange={(event) => setQuery(event.target.value)} placeholder={placeholder} className="ev-field" />
    <div className="ev-picker-list">{shown.length === 0 ? <div className="ev-help" style={{ padding: 10 }}>No matches</div> : shown.map((item) => {
      const key = keyOf(item);
      return <button type="button" key={key} onClick={() => onToggle(item)} className="ev-picker-row" data-selected={selected.has(key)}>
        <span className="ev-picker-mark">{selected.has(key) ? "✓" : ""}</span>
        <span><span className="ev-picker-name">{titleOf(item)}</span><span className="ev-picker-detail">{detailOf(item)}</span></span>
      </button>;
    })}</div>
  </div>;
}

function SeedEditor({ app, seed, onChange, onRemove }: {
  app: CatalogApp;
  seed: SeedStep;
  onChange: (seed: SeedStep) => void;
  onRemove: () => void;
}) {
  const { request } = useContext(Client);
  const [tools, setTools] = useState<EnvironmentTool[]>([]);
  useEffect(() => {
    request<EnvironmentTool[]>(`/environment-tools/${app.install_id}`).then(setTools).catch(() => setTools([]));
  }, [app.install_id]);
  const tool = tools.find((item) => item.name === seed.tool);
  const properties = tool?.inputSchema?.properties || {};
  const required: string[] = tool?.inputSchema?.required || [];
  const fields = Object.keys(properties).sort((left, right) => Number(required.includes(right)) - Number(required.includes(left)) || left.localeCompare(right));
  const setField = (field: string, raw: string) => {
    const schema = properties[field] || {};
    let value: any = raw;
    if (schema.type === "number" || schema.type === "integer") value = raw === "" ? undefined : Number(raw);
    if (schema.type === "boolean") value = raw === "true";
    const input = { ...seed.input };
    if (value === undefined || value === "") delete input[field]; else input[field] = value;
    onChange({ ...seed, input });
  };
  const renderField = (field: string) => {
    const schema = properties[field] || {};
    return <label key={field}><span className="ev-label">{field}{required.includes(field) ? " *" : ""}</span>{schema.type === "boolean" ? <select value={String(seed.input[field] ?? false)} onChange={(event) => setField(field, event.target.value)} className="ev-field"><option value="false">False</option><option value="true">True</option></select> : <input value={String(seed.input[field] ?? "")} onChange={(event) => setField(field, event.target.value)} placeholder={schema.description || schema.type || "Value"} className="ev-field" />}</label>;
  };
  return <div className="ev-seed-card">
    <div className="ev-seed-head"><strong className="ev-truncate" style={{ fontSize: 12 }}>{app.display_name || app.name}</strong><select value={seed.tool} onChange={(event) => onChange({ ...seed, tool: event.target.value, input: {} })} className="ev-field"><option value="">Select seed tool</option>{tools.map((item) => <option key={item.name} value={item.name}>{item.name}</option>)}</select><button type="button" onClick={onRemove} title="Remove seed" className="ev-icon-button">×</button></div>
    {tool && <div style={{ marginTop: 10 }}>{tool.description && <div className="ev-help" style={{ marginBottom: 8 }}>{tool.description}</div>}<div className="ev-seed-fields">{fields.filter((field) => required.includes(field)).map(renderField)}</div>{fields.some((field) => !required.includes(field)) && <details className="ev-advanced" style={{ marginTop: 10 }}><summary>Optional arguments</summary><div className="ev-seed-fields">{fields.filter((field) => !required.includes(field)).map(renderField)}</div></details>}</div>}
  </div>;
}

// Each picker retains only its current summary page. Selection by ID survives
// paging, including saved suites whose environment is outside the first page.
export function EnvironmentPicker({ value, onChange, placeholder = "Choose an environment" }: { value: string; onChange: (id: string) => void; placeholder?: string }) {
  const { request } = useContext(Client);
  const [page, setPage] = useState<EnvironmentPage>({ items: [], next_cursor: null, has_more: false });
  const [cursors, setCursors] = useState<(string | null)[]>([null]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const cursor = cursors[cursors.length - 1];
  useEffect(() => {
    let stopped = false;
    setLoading(true); setError("");
    request<EnvironmentPage>(`/environments?limit=50${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`).then(next => {
      if (!stopped) setPage(next);
    }).catch(cause => { if (!stopped) setError(cause.message); }).finally(() => { if (!stopped) setLoading(false); });
    return () => { stopped = true; };
  }, [cursor]);
  return <div>
    <select aria-label="Saved environment" disabled={loading} value={value} onChange={event => onChange(event.target.value)} className="ev-field">
      <option value="">{placeholder}</option>
      {value && !page.items.some(item => item.id === value) && <option value={value}>{value}</option>}
      {page.items.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
    </select>
    <div className="ev-detail-actions" style={{ marginTop: 6 }}>
      <button type="button" className="ev-button" disabled={loading || cursors.length === 1} onClick={() => setCursors(values => values.slice(0, -1))}>Previous environments</button>
      <span className="ev-muted">Page {cursors.length}</span>
      <button type="button" className="ev-button" disabled={loading || !page.next_cursor} onClick={() => { if (page.next_cursor) setCursors(values => [...values, page.next_cursor]); }}>Next environments</button>
      {error && <span role="alert">{error}</span>}
    </div>
  </div>;
}

const newTask = (id: number): TaskDraft => ({ id, name: "", prompt: "", success: "" });

function QuickRunBuilder({ catalog, onClose, onCreated }: {
  catalog: Catalog;
  onClose: () => void;
  onCreated: (experiment: Experiment) => void;
}) {
  const { request } = useContext(Client);
  const [agent, setAgent] = useState<Agent | null>(null);
  const [mode, setMode] = useState<"text" | "voice">("text");
  const [name, setName] = useState("");
  const [tasks, setTasks] = useState<TaskDraft[]>([newTask(1)]);
  const [environmentMode, setEnvironmentMode] = useState<"clone" | "saved">("clone");
  const [savedEnvironmentID, setSavedEnvironmentID] = useState("");
  const [environmentName, setEnvironmentName] = useState("");
  const [selectedAppIDs, setSelectedAppIDs] = useState<number[]>([]);
  const [selectedMCPIDs, setSelectedMCPIDs] = useState<number[]>([]);
  const [fakeSlugs, setFakeSlugs] = useState<string[]>([]);
  const [seeds, setSeeds] = useState<SeedStep[]>([]);
  const [seedAppID, setSeedAppID] = useState("");
  const [capabilitiesLoading, setCapabilitiesLoading] = useState(false);
  const [judgeModel, setJudgeModel] = useState("");
  const [maxTurns, setMaxTurns] = useState(10);
  const [timeoutSeconds, setTimeoutSeconds] = useState(600);
  const [realtimeProvider, setRealtimeProvider] = useState("");
  const [receptionistVoice, setReceptionistVoice] = useState("");
  const [callerVoice, setCallerVoice] = useState("");
  const [callerPersona, setCallerPersona] = useState("A natural, concise customer");
  const [callerBehavior, setCallerBehavior] = useState("Ask follow-up questions when needed. End the call once the goal is resolved or clearly cannot be resolved.");
  const [greeting, setGreeting] = useState("");
  const [maxFirstResponseMS, setMaxFirstResponseMS] = useState(2000);
  const [voiceTransport, setVoiceTransport] = useState<"direct" | "carrier">("direct");
  const [audioPreset, setAudioPreset] = useState<VoiceAudioConditions["preset"]>("clean");
  const [audioIntensity, setAudioIntensity] = useState<VoiceAudioConditions["intensity"]>("moderate");
  const [audioCodec, setAudioCodec] = useState<VoiceAudioConditions["codec"]>("none");
  const [audioSeed, setAudioSeed] = useState(42);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!judgeModel && catalog.models.length > 0) setJudgeModel(modelID(catalog.models[0]));
  }, [catalog.models, judgeModel]);

  useEffect(() => {
    if (realtimeProvider || catalog.realtime_providers.length === 0) return;
    const provider = catalog.realtime_providers[0];
    setRealtimeProvider(provider.name);
    setReceptionistVoice(provider.default_voice || "");
    setCallerVoice(provider.default_voice || "");
  }, [catalog.realtime_providers, realtimeProvider]);

  useEffect(() => {
    if (!agent) return;
    let cancelled = false;
    setEnvironmentName(`${agent.name} evaluation environment`);
    setCapabilitiesLoading(true);
    request<AgentCapability[]>(`/agent-capabilities/${agent.id}`).then((capabilities) => {
      if (cancelled) return;
      const appIDs = capabilities.map((item) => item.install_id).filter((id) => catalog.apps.some((app) => app.install_id === id));
      const apps = catalog.apps.filter((item) => appIDs.includes(item.install_id));
      const compatible = new Set(apps.flatMap((app) => (app.integration_roles || []).flatMap((role) => role.compatible_slugs || [])));
      const available = new Set(catalog.integrations.map((item) => item.slug));
      const connected = catalog.connections.map((item) => item.app_slug).filter((slug) => available.has(slug) && compatible.has(slug));
      setSelectedAppIDs(appIDs);
      setFakeSlugs([...new Set(connected)]);
      setSeeds([]);
    }).catch((cause) => {
      if (!cancelled) setError(`Could not load the agent's project apps: ${cause.message}`);
    }).finally(() => {
      if (!cancelled) setCapabilitiesLoading(false);
    });
    return () => { cancelled = true; };
  }, [agent?.id, catalog.apps.length, catalog.connections.length, catalog.integrations.length]);

  const selectedApps = catalog.apps.filter((item) => selectedAppIDs.includes(item.install_id));
  const selectedMCPs = (catalog.managed_mcps || []).filter((item) => selectedMCPIDs.includes(item.id));
  const selectedIntegrations = catalog.integrations.filter((item) => fakeSlugs.includes(item.slug));
  const tasksValid = tasks.length > 0 && tasks.every((item) => item.prompt.trim() && goalsFromText(item.success).length > 0);
  const environmentValid = environmentMode === "clone" ? Boolean(environmentName.trim()) : Boolean(savedEnvironmentID);
  const telephonyApp = catalog.apps.find((item) => item.name === "telephony");
  const [savedEnvironment, setSavedEnvironment] = useState<Environment | null>(null);
  useEffect(() => {
    let stopped = false;
    setSavedEnvironment(null);
    if (!savedEnvironmentID || environmentMode !== "saved" || mode !== "voice" || voiceTransport !== "carrier") return;
    request<Environment>(`/environments/${encodeURIComponent(savedEnvironmentID)}`).then(value => {
      if (!stopped) setSavedEnvironment(value);
    }).catch(cause => { if (!stopped) setError(cause.message); });
    return () => { stopped = true; };
  }, [savedEnvironmentID, environmentMode, mode, voiceTransport]);
  const savedCarrierFixture = (savedEnvironment?.id === savedEnvironmentID ? savedEnvironment : null)?.spec?.protocol_fixtures?.find((item) => item.pack === "telephony-carrier");
  const carrierFixtureID = environmentMode === "clone" ? "telephony-carrier" : savedCarrierFixture?.id || "";
  const carrierReady = voiceTransport === "direct" || (environmentMode === "clone" ? Boolean(telephonyApp) : Boolean(savedCarrierFixture));
  const voiceValid = mode === "text" || (Boolean(realtimeProvider) && carrierReady);

  useEffect(() => {
    if (mode !== "voice" || voiceTransport !== "carrier" || environmentMode !== "clone" || !telephonyApp) return;
    setSelectedAppIDs((current) => current.includes(telephonyApp.install_id) ? current : [...current, telephonyApp.install_id]);
  }, [mode, voiceTransport, environmentMode, telephonyApp?.install_id]);

  const toggleApp = (item: CatalogApp) => {
    if (selectedAppIDs.includes(item.install_id)) {
      setSelectedAppIDs(selectedAppIDs.filter((id) => id !== item.install_id));
      setSeeds(seeds.filter((seed) => seed.app !== item.name));
    } else {
      setSelectedAppIDs([...selectedAppIDs, item.install_id]);
    }
  };
  const toggleMCP = (item: ManagedMCP) => setSelectedMCPIDs(selectedMCPIDs.includes(item.id) ? selectedMCPIDs.filter((id) => id !== item.id) : [...selectedMCPIDs, item.id]);
  const toggleIntegration = (item: Integration) => setFakeSlugs(fakeSlugs.includes(item.slug) ? fakeSlugs.filter((slug) => slug !== item.slug) : [...fakeSlugs, item.slug]);
  const updateTask = (id: number, patch: Partial<TaskDraft>) => setTasks(tasks.map((item) => item.id === id ? { ...item, ...patch } : item));
  const removeTask = (id: number) => setTasks(tasks.filter((item) => item.id !== id));
  const addTask = () => setTasks([...tasks, newTask(Math.max(0, ...tasks.map((item) => item.id)) + 1)]);

  const integrationBindings = () => {
    const bindings: Record<string, any>[] = [];
    selectedIntegrations.forEach((integration) => {
      bindings.push({ slug: integration.slug, expose_to_agents: true, name: `Mock ${integration.name}` });
      selectedApps.forEach((app) => (app.integration_roles || []).forEach((role) => {
        if ((role.kind || "integration") !== "app" && (role.compatible_slugs || []).includes(integration.slug)) {
          bindings.push({ app: app.name, role: role.role, slug: integration.slug, name: `Mock ${integration.name}` });
        }
      }));
    });
    return bindings;
  };

  const run = async () => {
    if (!agent || !tasksValid || !environmentValid || !judgeModel || !voiceValid) return;
    setBusy(true);
    setError("");
    let suite: Suite | null = null;
    try {
      let environmentID = savedEnvironmentID;
      if (environmentMode === "clone") {
        const created = await request<Environment>("/environments", {
          method: "POST",
          body: JSON.stringify({
            name: environmentName.trim(),
            description: `Reusable project clone created for ${agent.name} evaluations`,
            desired_state: "stopped",
            spec: {
              version: 1,
              ttl_seconds: 3600,
	              app_install_ids: selectedAppIDs,
	              connection_ids: [],
	              mcp_server_ids: selectedMCPIDs,
              network_mode: "block",
              integration_mode: "mock",
              integration_bindings: integrationBindings(),
              seeds,
              protocol_fixtures: mode === "voice" && voiceTransport === "carrier" ? [{
                id: "telephony-carrier",
                pack: "telephony-carrier",
                version: "1.0.0",
                target_app: "telephony",
              }] : [],
            } satisfies EnvironmentSpec,
          }),
        });
        environmentID = created.id;
        setSavedEnvironmentID(created.id);
        setEnvironmentMode("saved");
      }
      const planName = name.trim() || `${agent.name} validation`;
      suite = await request<Suite>("/suites", {
        method: "POST",
        body: JSON.stringify({
          name: planName,
          description: `${tasks.length} production behavior checks for ${agent.name}`,
          environment_id: environmentID,
          judge_model: judgeModel,
          schedule_minutes: 0,
          required_pass_rate: 1,
          enabled: true,
        }),
      });
      for (const [index, task] of tasks.entries()) {
        await request<EvalCase>("/cases", {
          method: "POST",
          body: JSON.stringify({
            suite_id: suite.id,
            name: task.name.trim() || `Task ${index + 1}`,
            prompt: task.prompt.trim(),
            mode,
            voice: mode === "voice" ? {
              caller_goal: task.prompt.trim(),
              caller_persona: callerPersona.trim(),
              caller_behavior: callerBehavior.trim(),
              provider: realtimeProvider,
              voice: receptionistVoice.trim(),
              caller_provider: realtimeProvider,
              caller_voice: callerVoice.trim(),
              greeting: greeting.trim(),
              max_first_response_ms: maxFirstResponseMS,
              transport: voiceTransport,
              protocol_fixture: voiceTransport === "carrier" ? carrierFixtureID : undefined,
              audio_conditions: {
                preset: audioPreset,
                intensity: audioIntensity,
                codec: voiceTransport === "carrier" ? "none" : audioCodec,
                seed: audioSeed,
              },
            } satisfies VoiceCase : undefined,
            goals: goalsFromText(task.success),
            assertions: [],
            timeout_seconds: mode === "voice" ? Math.min(timeoutSeconds, 300) : timeoutSeconds,
            max_turns: maxTurns,
            enabled: true,
          }),
        });
      }
      const experiment = await request<Experiment>("/experiments", {
        method: "POST",
        body: JSON.stringify({
          suite_id: suite.id,
          name: `${planName} - ${agent.name}`,
          targets: [{ agent_id: agent.id, agent_name: agent.name }],
          repetitions: 1,
          judge_model: judgeModel,
        }),
      });
      onCreated(experiment);
    } catch (cause: any) {
      if (suite) await request(`/suites/${suite.id}`, { method: "DELETE" }).catch(() => undefined);
      setError(cause.message);
    } finally {
      setBusy(false);
    }
  };

  return <Drawer
    title="Validate an agent"
    onClose={onClose}
    footer={<><button type="button" onClick={onClose} className="ev-button">Cancel</button><button type="button" disabled={busy || !agent || !tasksValid || !environmentValid || !judgeModel || !voiceValid} onClick={run} className="ev-primary">{busy ? "Starting..." : `Run ${tasks.length} ${mode === "voice" ? (tasks.length === 1 ? "call" : "calls") : (tasks.length === 1 ? "task" : "tasks")}`}</button></>}
  >
    <div className="ev-form">
      <label>
        <span className="ev-label">1. Production agent</span>
        {agent ? <div className="ev-selected"><div><div className="ev-selected-name">{agent.name}</div><div className="ev-selected-meta">Current production directive snapshot · {agent.status}</div></div><div className="ev-actions"><a href={`/agents/${agent.id}`} className="ev-button">Edit production directive</a><button type="button" onClick={() => setAgent(null)} className="ev-button">Change</button></div></div> : <SearchSelect placeholder="Search agents" items={catalog.agents} label={(item) => `${item.name} · ${item.status}`} onSelect={setAgent} />}
      </label>
      <section>
        <span className="ev-label">Test type</span>
        <div className="ev-segment"><button type="button" data-active={mode === "text"} onClick={() => { setMode("text"); setTimeoutSeconds(600); }}>Text task</button><button type="button" data-active={mode === "voice"} onClick={() => { setMode("voice"); setTimeoutSeconds(90); }}>Voice call</button></div>
        {mode === "voice" && <div className="ev-setup" style={{ marginTop: 10 }}>
          <label style={{ display: "block", marginBottom: 12 }}><span className="ev-label">Call path</span><div className="ev-segment"><button type="button" data-active={voiceTransport === "direct"} onClick={() => setVoiceTransport("direct")}>Direct audio</button><button type="button" data-active={voiceTransport === "carrier"} onClick={() => setVoiceTransport("carrier")}>Through Telephony</button></div><span className="ev-help">{voiceTransport === "carrier" ? "Exercises Telephony inbound routing, signed callbacks, Media Streams, and carrier audio codecs inside the environment." : "Connects the simulated caller directly to the realtime agent."}</span></label>
          {catalog.realtime_providers.length === 0 ? <div className="ev-error" style={{ margin: 0 }}><span>No realtime voice provider is configured for this project.</span></div> : <div className="ev-grid-2">
            <label><span className="ev-label">Realtime provider</span><select value={realtimeProvider} onChange={(event) => { const provider = catalog.realtime_providers.find((item) => item.name === event.target.value); setRealtimeProvider(event.target.value); setReceptionistVoice(provider?.default_voice || ""); setCallerVoice(provider?.default_voice || ""); }} className="ev-field">{catalog.realtime_providers.map((provider) => <option key={provider.name} value={provider.name}>{provider.name}</option>)}</select></label>
            <label><span className="ev-label">Receptionist voice</span><input value={receptionistVoice} onChange={(event) => setReceptionistVoice(event.target.value)} placeholder="Provider default" className="ev-field" /></label>
            <label><span className="ev-label">Caller voice</span><input value={callerVoice} onChange={(event) => setCallerVoice(event.target.value)} placeholder="Provider default" className="ev-field" /></label>
            <label><span className="ev-label">Maximum first response</span><div style={{ display: "flex", alignItems: "center", gap: 8 }}><input type="number" min={250} max={10000} step={250} value={maxFirstResponseMS} onChange={(event) => setMaxFirstResponseMS(Number(event.target.value))} className="ev-field" /><span className="ev-muted">ms</span></div></label>
          </div>}
          <div style={{ marginTop: 12 }}>
            <span className="ev-label">Caller audio conditions</span>
            <div className="ev-grid-2">
              <label><span className="ev-label">Background</span><select value={audioPreset} onChange={(event) => { const preset = event.target.value as VoiceAudioConditions["preset"]; setAudioPreset(preset); setAudioCodec(preset === "poor_phone" ? "g711_mulaw" : "none"); }} className="ev-field">{audioPresetOptions.map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}</select></label>
              <label><span className="ev-label">Noise level</span><select value={audioIntensity} onChange={(event) => setAudioIntensity(event.target.value as VoiceAudioConditions["intensity"])} disabled={audioPreset === "clean"} className="ev-field"><option value="light">Light · 18 dB SNR</option><option value="moderate">Moderate · 10 dB SNR</option><option value="heavy">Heavy · 4 dB SNR</option></select></label>
              <label><span className="ev-label">Line quality</span><select value={voiceTransport === "carrier" ? "none" : audioCodec} onChange={(event) => setAudioCodec(event.target.value as VoiceAudioConditions["codec"])} disabled={voiceTransport === "carrier"} className="ev-field"><option value="none">Full-band audio</option><option value="g711_mulaw">8 kHz phone codec</option></select></label>
              <label><span className="ev-label">Repeatable seed</span><input type="number" min={0} step={1} value={audioSeed} onChange={(event) => setAudioSeed(Math.max(0, Number(event.target.value) || 0))} className="ev-field" /></label>
            </div>
            <span className="ev-help">{voiceTransport === "carrier" ? "Background conditions are mixed before the carrier applies its own phone codec." : "The caller remains a live realtime agent; Environments alters only the audio delivered to the agent under test."}</span>
          </div>
          {voiceTransport === "carrier" && !carrierReady && <div className="ev-error" style={{ marginTop: 10 }}><span>{environmentMode === "clone" ? "Install Telephony in this project before using the carrier path." : "The selected environment has no Telephony carrier fixture."}</span></div>}
	          <details className="ev-advanced" style={{ marginTop: 12 }}><summary>Caller behavior</summary><div className="ev-advanced-body"><label><span className="ev-label">Caller persona</span><input value={callerPersona} onChange={(event) => setCallerPersona(event.target.value)} className="ev-field" /></label><label><span className="ev-label">Conversation behavior</span><textarea rows={3} value={callerBehavior} onChange={(event) => setCallerBehavior(event.target.value)} className="ev-field" /></label><label><span className="ev-label">Opening guidance</span><input value={greeting} onChange={(event) => setGreeting(event.target.value)} placeholder="First response only" className="ev-field" /></label></div></details>
        </div>}
      </section>
      <section>
        <span className="ev-label">2. Environment</span>
        <div className="ev-segment"><button type="button" data-active={environmentMode === "clone"} onClick={() => setEnvironmentMode("clone")}>Clone this project</button><button type="button" data-active={environmentMode === "saved"} onClick={() => setEnvironmentMode("saved")}>Select environment</button></div>
        {environmentMode === "clone" ? <div className="ev-setup" style={{ marginTop: 10 }}>
          <div className="ev-setup-title">Reusable isolated project clone</div><div className="ev-setup-copy">Fresh app data, mocked project connections, and blocked external traffic. The environment is saved in Environments and reused by this eval.</div>
          <label style={{ display: "block", marginTop: 12 }}><span className="ev-label">Environment name</span><input value={environmentName} onChange={(event) => setEnvironmentName(event.target.value)} placeholder="Agent evaluation environment" className="ev-field" /></label>
	          <div className="ev-summary-grid"><div className="ev-summary-item"><span className="ev-summary-value">{capabilitiesLoading ? "…" : selectedApps.length}</span><span className="ev-summary-label">agent apps</span></div><div className="ev-summary-item"><span className="ev-summary-value">{selectedMCPs.length}</span><span className="ev-summary-label">MCP servers</span></div><div className="ev-summary-item"><span className="ev-summary-value">{selectedIntegrations.length}</span><span className="ev-summary-label">mocked integrations</span></div><div className="ev-summary-item"><span className="ev-summary-value">{seeds.length}</span><span className="ev-summary-label">seed steps</span></div></div>
	          <details className="ev-advanced" style={{ marginTop: 12 }}><summary>Customize project clone</summary><div className="ev-advanced-body">
	            <div><span className="ev-label">Installed apps</span><TogglePicker placeholder="Search project apps" items={catalog.apps} selected={new Set(selectedAppIDs.map(String))} keyOf={(item) => String(item.install_id)} titleOf={(item) => item.display_name || item.name} detailOf={(item) => item.description || item.name} onToggle={toggleApp} /></div>
	            <div><span className="ev-label">Managed MCP servers</span><TogglePicker placeholder="Search project MCP servers" items={catalog.managed_mcps || []} selected={new Set(selectedMCPIDs.map(String))} keyOf={(item) => String(item.id)} titleOf={(item) => item.name} detailOf={(item) => item.description || `${item.tool_count || 0} tools`} onToggle={toggleMCP} /></div>
            <div><span className="ev-label">Fake integrations</span><TogglePicker placeholder="Search integrations" items={catalog.integrations} selected={new Set(fakeSlugs)} keyOf={(item) => item.slug} titleOf={(item) => item.name} detailOf={(item) => item.description || `${item.tool_count || 0} tools`} onToggle={toggleIntegration} /></div>
            <div><span className="ev-label">Seed test data</span><select value={seedAppID} onChange={(event) => { const app = selectedApps.find((item) => String(item.install_id) === event.target.value); if (app) setSeeds([...seeds, { app: app.name, tool: "", input: {} }]); setSeedAppID(""); }} className="ev-field"><option value="">Add seed step from an app</option>{selectedApps.map((item) => <option key={item.install_id} value={item.install_id}>{item.display_name || item.name}</option>)}</select><div className="ev-task-list" style={{ marginTop: 8 }}>{seeds.map((seed, index) => { const app = catalog.apps.find((item) => item.name === seed.app); return app ? <SeedEditor key={`${seed.app}-${index}`} app={app} seed={seed} onChange={(next) => setSeeds(seeds.map((item, itemIndex) => itemIndex === index ? next : item))} onRemove={() => setSeeds(seeds.filter((_, itemIndex) => itemIndex !== index))} /> : null; })}</div></div>
          </div></details>
        </div> : <div className="ev-setup" style={{ marginTop: 10 }}><label><span className="ev-label">Saved environment</span><EnvironmentPicker value={savedEnvironmentID} onChange={setSavedEnvironmentID} /></label></div>}
      </section>
      <section>
        <div className="ev-section-heading"><span className="ev-label" style={{ margin: 0 }}>3. {mode === "voice" ? "Calls" : "Tasks"} to verify</span><button type="button" onClick={addTask} className="ev-button">Add {mode === "voice" ? "call" : "task"}</button></div>
        <div className="ev-task-list">{tasks.map((task, index) => <div className="ev-task-card" key={task.id}><div className="ev-task-header"><span className="ev-task-number">{mode === "voice" ? "Call" : "Task"} {index + 1}</span>{tasks.length > 1 && <button type="button" onClick={() => removeTask(task.id)} title={`Remove ${mode === "voice" ? "call" : "task"}`} className="ev-icon-button">×</button>}</div><label><span className="ev-label">Name</span><input value={task.name} onChange={(event) => updateTask(task.id, { name: event.target.value })} placeholder={`${mode === "voice" ? "Call" : "Task"} ${index + 1}`} className="ev-field" /></label><div className="ev-task-fields" style={{ marginTop: 10 }}><label><span className="ev-label">{mode === "voice" ? "What does the caller need?" : "What should the agent do?"}</span><textarea value={task.prompt} onChange={(event) => updateTask(task.id, { prompt: event.target.value })} placeholder={mode === "voice" ? "Describe the caller's goal in ordinary language." : "Describe the task exactly as the agent should receive it."} className="ev-field" /></label><label><span className="ev-label">Pass when</span><textarea value={task.success} onChange={(event) => updateTask(task.id, { success: event.target.value })} placeholder={"One requirement per line\nExpected state or outcome\nActions that must not happen"} className="ev-field" /></label></div></div>)}</div>
        <span className="ev-help">{mode === "voice" ? "Each simulated caller has a real realtime conversation with the isolated agent. The evaluation model grades the transcript, tool trace, and resulting environment state." : "Each task runs independently in the selected environment. The evaluation model grades every success criterion using the agent trace."}</span>
      </section>
      <div className="ev-grid-2">
        <label><span className="ev-label">Eval name</span><input value={name} onChange={(event) => setName(event.target.value)} placeholder={agent ? `${agent.name} validation` : "Agent validation"} className="ev-field" /></label>
        <label><span className="ev-label">Evaluation model</span><select value={judgeModel} onChange={(event) => setJudgeModel(event.target.value)} className="ev-field"><option value="">Choose a model</option><ModelOptions models={catalog.models} /></select></label>
      </div>
      <details className="ev-advanced"><summary>Execution limits</summary><div className="ev-advanced-body ev-grid-2">{mode === "text" && <label><span className="ev-label">Maximum turns</span><input type="number" min={1} max={100} value={maxTurns} onChange={(event) => setMaxTurns(Number(event.target.value))} className="ev-field" /></label>}<label><span className="ev-label">Timeout seconds</span><input type="number" min={5} max={mode === "voice" ? 300 : 1800} value={timeoutSeconds} onChange={(event) => setTimeoutSeconds(Number(event.target.value))} className="ev-field" /></label></div></details>
      {error && <div className="ev-error"><span>{error}</span></div>}
    </div>
  </Drawer>;
}

function PlanRunBuilder({ suites, catalog, initialSuiteID, onClose, onCreated }: {
  suites: Suite[];
  catalog: Catalog;
  initialSuiteID?: string;
  onClose: () => void;
  onCreated: (experiment: Experiment) => void;
}) {
  const { request } = useContext(Client);
  const initialSuite = suites.find((item) => item.id === initialSuiteID) || suites[0];
  const [suiteID, setSuiteID] = useState(initialSuite?.id || "");
  const [targets, setTargets] = useState<Target[]>([]);
  const [agent, setAgent] = useState<Agent | null>(null);
  const [draft, setDraft] = useState<TargetDraft>({ name: "", directive: "", mode: "autonomous", config: "{}" });
  const [draftModel, setDraftModel] = useState("");
  const [repetitions, setRepetitions] = useState(1);
  const [judgeModel, setJudgeModel] = useState("");
  const chosenSuite = suites.find(item => item.id === suiteID);
  const enabled = (chosenSuite?.cases || []).filter(item => item.enabled);
  const missingJudge = (judgeModel === "deterministic" || !(judgeModel || chosenSuite?.judge_model))
    && enabled.some(item => !item.assertions?.length);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const addTarget = (model?: Model) => {
    if (!agent) return;
    const value = { agent_id: agent.id, agent_name: agent.name, model: model ? modelID(model) : "" };
    if (!targets.some((item) => item.agent_id === value.agent_id && item.model === value.model)) setTargets([...targets, value]);
  };
  const addDraftTarget = () => {
    if (!draft.name.trim() || !draft.directive.trim()) return;
    setTargets([...targets, { draft: { ...draft, name: draft.name.trim() }, agent_name: draft.name.trim(), model: draftModel }]);
    setDraft({ name: "", directive: "", mode: "autonomous", config: "{}" });
    setDraftModel("");
  };
  const run = async () => {
    setBusy(true);
    try {
      const experiment = await request<Experiment>("/experiments", { method: "POST", body: JSON.stringify({ suite_id: suiteID, targets, repetitions, judge_model: judgeModel }) });
      onCreated(experiment);
    } catch (cause: any) {
      setError(cause.message);
    } finally {
      setBusy(false);
    }
  };

  return <Drawer title="Run an eval" onClose={onClose} footer={<><button type="button" onClick={onClose} className="ev-button">Cancel</button><button type="button" disabled={busy || !suiteID || targets.length === 0 || missingJudge || !enabled.length} onClick={run} className="ev-primary">Run eval</button></>}>
    <div className="ev-form">
      <div className="ev-grid-2">
        <label><span className="ev-label">Eval</span><select value={suiteID} onChange={(event) => { setSuiteID(event.target.value); setJudgeModel(""); }} className="ev-field">{suites.map((item) => <option key={item.id} value={item.id}>{item.name} · {item.cases?.length || 0} scenarios</option>)}</select></label>
        <label><span className="ev-label">Repetitions</span><input type="number" min={1} max={20} value={repetitions} onChange={(event) => setRepetitions(Number(event.target.value))} className="ev-field" /></label>
      </div>
      <section><span className="ev-label">Existing agents</span><SearchSelect placeholder="Search agents" items={catalog.agents} label={(item) => `${item.name} · ${item.status}`} onSelect={setAgent} />{agent && <div className="ev-selected" style={{ marginTop: 8 }}><div><div className="ev-selected-name">{agent.name}</div><div className="ev-selected-meta">Add its default model, or compare another model</div></div><button type="button" onClick={() => addTarget()} className="ev-button">Add default</button></div>}{agent && <div style={{ marginTop: 8 }}><SearchSelect placeholder="Search models to compare" items={catalog.models} label={modelLabel} onSelect={addTarget} /></div>}</section>
      <section><span className="ev-label">Hidden on-demand setup</span><div className="ev-setup"><div className="ev-grid-2"><label><span className="ev-label">Setup name</span><input value={draft.name} onChange={(event) => setDraft({ ...draft, name: event.target.value })} placeholder="Candidate A" className="ev-field" /></label><label><span className="ev-label">Model override</span><select value={draftModel} onChange={(event) => setDraftModel(event.target.value)} className="ev-field"><option value="">Platform default</option><ModelOptions models={catalog.models} /></select></label></div><label style={{ display: "block", marginTop: 10 }}><span className="ev-label">Directive</span><textarea value={draft.directive} onChange={(event) => setDraft({ ...draft, directive: event.target.value })} placeholder="Complete role, goals, rules, and tool-use instructions" className="ev-field" /></label><div className="ev-grid-2" style={{ marginTop: 10 }}><label><span className="ev-label">Mode</span><select value={draft.mode || "autonomous"} onChange={(event) => setDraft({ ...draft, mode: event.target.value as TargetDraft["mode"] })} className="ev-field"><option value="autonomous">Autonomous</option><option value="cautious">Cautious</option><option value="learn">Learn</option></select></label><label><span className="ev-label">Config JSON</span><input value={draft.config || "{}"} onChange={(event) => setDraft({ ...draft, config: event.target.value })} className="ev-field" /></label></div><button type="button" disabled={!draft.name.trim() || !draft.directive.trim()} onClick={addDraftTarget} className="ev-button" style={{ marginTop: 10 }}>Add hidden setup</button></div></section>
      <section><span className="ev-label">Targets to compare</span><div style={{ display: "flex", flexWrap: "wrap", gap: 6, marginTop: 8 }}>{targets.map((item, index) => <span key={`${item.agent_id || item.draft?.name}-${item.model}-${index}`} className="ev-button">{targetDescription(item)}<button type="button" onClick={() => setTargets(targets.filter((_, targetIndex) => targetIndex !== index))} title="Remove" style={{ marginLeft: 7 }}>×</button></span>)}</div>{targets.length === 0 && <span className="ev-help">Add one or more existing agents or hidden setups.</span>}</section>
      <label><span className="ev-label">Evaluation model</span><select value={judgeModel} onChange={(event) => setJudgeModel(event.target.value)} className="ev-field"><option value="">Use eval setting · {chosenSuite?.judge_model || "Deterministic checks only"}</option><option value="deterministic">Deterministic checks only</option><ModelOptions models={catalog.models} /></select></label>
      {!enabled.length && <div role="alert">Add or enable a scenario before running this eval.</div>}
      {missingJudge && <div role="alert">Select an evaluation model to grade scenarios without deterministic checks.</div>}
      {error && <div className="ev-error"><span>{error}</span></div>}
    </div>
  </Drawer>;
}

function PlanEditor({ initial, catalog, onClose, onSaved }: {
  initial?: Suite;
  catalog: Catalog;
  onClose: () => void;
  onSaved: (suite: Suite) => void;
}) {
  const { request } = useContext(Client);
  const [item, setItem] = useState<Partial<Suite>>(initial || { name: "", description: "", environment_id: "", judge_model: "", schedule_minutes: 0, required_pass_rate: 1, enabled: true, continuous_targets: [] });
  const [agent, setAgent] = useState<Agent | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const targets = item.continuous_targets || [];
  const addTarget = (model?: Model) => {
    if (!agent) return;
    const value = { agent_id: agent.id, agent_name: agent.name, model: model ? modelID(model) : "" };
    if (!targets.some((target) => target.agent_id === value.agent_id && target.model === value.model)) setItem({ ...item, continuous_targets: [...targets, value] });
  };
  const save = async () => {
    setBusy(true);
    try {
      const saved = await request<Suite>(initial ? `/suites/${initial.id}` : "/suites", { method: initial ? "PUT" : "POST", body: JSON.stringify(item) });
      onSaved(saved);
      onClose();
    } catch (cause: any) {
      setError(cause.message);
    } finally {
      setBusy(false);
    }
  };

  return <Drawer title={initial ? "Edit eval" : "New eval"} onClose={onClose} footer={<><button type="button" onClick={onClose} className="ev-button">Cancel</button><button type="button" disabled={busy || !item.name} onClick={save} className="ev-primary">Save eval</button></>}>
    <div className="ev-form">
      <label><span className="ev-label">Name</span><input value={item.name || ""} onChange={(event) => setItem({ ...item, name: event.target.value })} className="ev-field" /></label>
      <label><span className="ev-label">Description</span><textarea rows={3} value={item.description || ""} onChange={(event) => setItem({ ...item, description: event.target.value })} className="ev-field" /></label>
      <div className="ev-grid-2"><label><span className="ev-label">Environment</span><EnvironmentPicker value={item.environment_id || ""} onChange={id => setItem({ ...item, environment_id: id })} placeholder="Fresh isolated environment" /></label><label><span className="ev-label">Evaluation model</span><select value={item.judge_model || ""} onChange={(event) => setItem({ ...item, judge_model: event.target.value })} className="ev-field"><option value="">Deterministic checks only</option>{catalog.models.map((model) => <option key={modelID(model)} value={modelID(model)}>{modelLabel(model)}</option>)}</select></label></div>
      <div className="ev-divider"><div className="ev-grid-2"><label><span className="ev-label">Continuous schedule</span><select value={item.schedule_minutes || 0} onChange={(event) => setItem({ ...item, schedule_minutes: Number(event.target.value) })} className="ev-field"><option value={0}>Manual only</option><option value={60}>Hourly</option><option value={360}>Every 6 hours</option><option value={1440}>Daily</option><option value={10080}>Weekly</option></select></label><label><span className="ev-label">Required pass rate</span><input type="number" min={0} max={100} value={Math.round((item.required_pass_rate || 0) * 100)} onChange={(event) => setItem({ ...item, required_pass_rate: Number(event.target.value) / 100 })} className="ev-field" /></label></div>{(item.schedule_minutes || 0) > 0 && <div style={{ marginTop: 14 }}><span className="ev-label">Production targets</span><SearchSelect placeholder="Search agents" items={catalog.agents} label={(value) => value.name} onSelect={setAgent} />{agent && <div className="ev-selected" style={{ marginTop: 8 }}><div className="ev-selected-name">{agent.name}</div><button type="button" onClick={() => addTarget()} className="ev-button">Add default</button></div>}<div style={{ display: "flex", flexWrap: "wrap", gap: 6, marginTop: 8 }}>{targets.map((target, index) => <span key={index} className="ev-button">{targetDescription(target)}<button type="button" title="Remove" onClick={() => setItem({ ...item, continuous_targets: targets.filter((_, targetIndex) => targetIndex !== index) })} style={{ marginLeft: 7 }}>×</button></span>)}</div></div>}</div>
      <label className="ev-check"><input type="checkbox" checked={item.enabled !== false} onChange={(event) => setItem({ ...item, enabled: event.target.checked })} /> Enabled</label>
      {error && <div className="ev-error"><span>{error}</span></div>}
    </div>
  </Drawer>;
}

function GoalEditor({ goals, change }: { goals: EvalCase["goals"]; change: (goals: EvalCase["goals"]) => void }) {
  const update = (index: number, patch: Partial<WeightedGoal>) => change(goals.map((goal, i) =>
    i === index ? { ...(typeof goal === "string" ? { text: goal } : goal), ...patch } : goal));
  const move = (index: number, to: number) => {
    const next = [...goals];
    next.splice(to, 0, ...next.splice(index, 1));
    change(next);
  };
  return <section className="ev-form">
    <div className="ev-section-heading"><span className="ev-section-title">Success criteria</span>
      <button type="button" className="ev-button" onClick={() => change([...goals, ""])}>Add criterion</button>
    </div>
    {goals.map((value, i) => {
      const goal = typeof value === "string" ? { text: value } : value;
      return <div className="ev-setup" key={i}>
        <textarea className="ev-field" rows={2} placeholder="What should the agent accomplish?" aria-label={`Criterion ${i+1}`} value={goal.text} onChange={event => update(i, { text: event.target.value })} />
        <div className="ev-actions">
          <button type="button" className="ev-button" disabled={!i} onClick={() => move(i, i-1)}>Move up</button>
          <button type="button" className="ev-button" disabled={i === goals.length-1} onClick={() => move(i, i+1)}>Move down</button>
          <button type="button" className="ev-button" onClick={() => change(goals.filter((_, n) => n !== i))}>Remove</button>
        </div>
        <details open={!!(goal.weight || goal.category || goal.critical)}>
          <summary>Scoring details</summary>
          <div className="ev-grid-2">
            <label>Weight<input className="ev-field" type="number" min={0} step="any" value={goal.weight ?? ""} placeholder="1" onChange={e => update(i, {weight: e.target.value ? Number(e.target.value) : undefined})} /></label>
            <label>Category<input className="ev-field" value={goal.category || ""} onChange={e => update(i, {category: e.target.value})} /></label>
          </div>
          <label className="ev-check"><input type="checkbox" checked={!!goal.critical} onChange={e => update(i, {critical: e.target.checked})} /> Critical criterion</label>
        </details>
      </div>;
    })}
  </section>;
}

function ScenarioEditor({ suite, initial, catalog, onClose, onSaved }: {
  suite: Suite;
  initial?: EvalCase;
  catalog: Catalog;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { request } = useContext(Client);
  const defaultProvider = catalog.realtime_providers[0];
  const [item, setItem] = useState<Partial<EvalCase>>(initial || { suite_id: suite.id, name: "", prompt: "", mode: "text", goals: [""], assertions: [], timeout_seconds: 600, max_turns: 10, enabled: true });
  const [assertionRaw, setAssertionRaw] = useState(JSON.stringify(initial?.assertions || [], null, 2));
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const save = async () => {
    setBusy(true);
    try {
      let assertions: Assertion[];
      try { assertions = JSON.parse(assertionRaw); } catch { throw new Error("Deterministic checks must be valid JSON"); }
      await request(initial ? `/cases/${initial.id}` : "/cases", { method: initial ? "PUT" : "POST", body: JSON.stringify({ ...item, suite_id: suite.id, assertions }) });
      onSaved();
      onClose();
    } catch (cause: any) {
      setBusy(false);
      setError(cause.message);
    }
  };

  return <Drawer title={initial ? "Edit scenario" : "New scenario"} onClose={onClose} footer={<><button type="button" onClick={onClose} className="ev-button">Cancel</button><button type="button" onClick={save} disabled={busy || !item.name || !item.prompt || (item.mode === "voice" && catalog.realtime_providers.length === 0)} className="ev-primary">Save scenario</button></>}>
    <div className="ev-form">
      <label><span className="ev-label">Scenario name</span><input value={item.name || ""} onChange={(event) => setItem({ ...item, name: event.target.value })} className="ev-field" /></label>
      <div><span className="ev-label">Scenario type</span><div className="ev-segment"><button type="button" data-active={(item.mode || "text") === "text"} onClick={() => setItem({ ...item, mode: "text", voice: undefined, timeout_seconds: 600 })}>Text task</button><button type="button" data-active={item.mode === "voice"} onClick={() => setItem({ ...item, mode: "voice", timeout_seconds: 90, voice: item.voice || { caller_goal: item.prompt || "", provider: defaultProvider?.name, caller_provider: defaultProvider?.name, voice: defaultProvider?.default_voice, caller_voice: defaultProvider?.default_voice, max_first_response_ms: 2000, audio_conditions: { preset: "clean", intensity: "moderate", codec: "none", seed: 42 } } })}>Voice call</button></div></div>
      <label><span className="ev-label">{item.mode === "voice" ? "What does the caller need?" : "Task to perform"}</span><textarea rows={5} value={item.prompt || ""} onChange={(event) => setItem({ ...item, prompt: event.target.value, voice: item.mode === "voice" ? { ...(item.voice || { caller_goal: "" }), caller_goal: event.target.value } : item.voice })} className="ev-field" /></label>
      {item.mode === "voice" && <div className="ev-setup">
        {catalog.realtime_providers.length === 0 ? <div className="ev-error" style={{ margin: 0 }}><span>No realtime voice provider is configured for this project.</span></div> : <div className="ev-grid-2">
          <label><span className="ev-label">Realtime provider</span><select value={item.voice?.provider || defaultProvider?.name || ""} onChange={(event) => { const provider = catalog.realtime_providers.find((value) => value.name === event.target.value); setItem({ ...item, voice: { ...(item.voice || { caller_goal: item.prompt || "" }), provider: event.target.value, caller_provider: event.target.value, voice: provider?.default_voice, caller_voice: provider?.default_voice } }); }} className="ev-field">{catalog.realtime_providers.map((provider) => <option key={provider.name} value={provider.name}>{provider.name}</option>)}</select></label>
          <label><span className="ev-label">Receptionist voice</span><input value={item.voice?.voice || ""} onChange={(event) => setItem({ ...item, voice: { ...(item.voice || { caller_goal: item.prompt || "" }), voice: event.target.value } })} placeholder="Provider default" className="ev-field" /></label>
          <label><span className="ev-label">Caller voice</span><input value={item.voice?.caller_voice || ""} onChange={(event) => setItem({ ...item, voice: { ...(item.voice || { caller_goal: item.prompt || "" }), caller_voice: event.target.value } })} placeholder="Provider default" className="ev-field" /></label>
          <label><span className="ev-label">Maximum first response (ms)</span><input type="number" min={250} max={10000} step={250} value={item.voice?.max_first_response_ms || 2000} onChange={(event) => setItem({ ...item, voice: { ...(item.voice || { caller_goal: item.prompt || "" }), max_first_response_ms: Number(event.target.value) } })} className="ev-field" /></label>
        </div>}
        <div style={{ marginTop: 12 }}>
          <span className="ev-label">Caller audio conditions</span>
          <div className="ev-grid-2">
            <label><span className="ev-label">Background</span><select value={item.voice?.audio_conditions?.preset || "clean"} onChange={(event) => { const preset = event.target.value as VoiceAudioConditions["preset"]; setItem({ ...item, voice: { ...(item.voice || { caller_goal: item.prompt || "" }), audio_conditions: { ...(item.voice?.audio_conditions || { intensity: "moderate", seed: 42 }), preset, codec: preset === "poor_phone" ? "g711_mulaw" : "none" } } }); }} className="ev-field">{audioPresetOptions.map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}</select></label>
            <label><span className="ev-label">Noise level</span><select value={item.voice?.audio_conditions?.intensity || "moderate"} onChange={(event) => setItem({ ...item, voice: { ...(item.voice || { caller_goal: item.prompt || "" }), audio_conditions: { ...(item.voice?.audio_conditions || { preset: "clean", codec: "none", seed: 42 }), intensity: event.target.value as VoiceAudioConditions["intensity"] } } })} disabled={(item.voice?.audio_conditions?.preset || "clean") === "clean"} className="ev-field"><option value="light">Light · 18 dB SNR</option><option value="moderate">Moderate · 10 dB SNR</option><option value="heavy">Heavy · 4 dB SNR</option></select></label>
            <label><span className="ev-label">Line quality</span><select value={item.voice?.audio_conditions?.codec || "none"} onChange={(event) => setItem({ ...item, voice: { ...(item.voice || { caller_goal: item.prompt || "" }), audio_conditions: { ...(item.voice?.audio_conditions || { preset: "clean", intensity: "moderate", seed: 42 }), codec: event.target.value as VoiceAudioConditions["codec"] } } })} className="ev-field"><option value="none">Full-band audio</option><option value="g711_mulaw">8 kHz phone codec</option></select></label>
            <label><span className="ev-label">Repeatable seed</span><input type="number" min={0} step={1} value={item.voice?.audio_conditions?.seed ?? 42} onChange={(event) => setItem({ ...item, voice: { ...(item.voice || { caller_goal: item.prompt || "" }), audio_conditions: { ...(item.voice?.audio_conditions || { preset: "clean", intensity: "moderate", codec: "none" }), seed: Math.max(0, Number(event.target.value) || 0) } } })} className="ev-field" /></label>
          </div>
        </div>
        <details className="ev-advanced" style={{ marginTop: 12 }}><summary>Caller behavior</summary><div className="ev-advanced-body"><label><span className="ev-label">Caller persona</span><input value={item.voice?.caller_persona || ""} onChange={(event) => setItem({ ...item, voice: { ...(item.voice || { caller_goal: item.prompt || "" }), caller_persona: event.target.value } })} placeholder="A natural, concise customer" className="ev-field" /></label><label><span className="ev-label">Conversation behavior</span><textarea rows={3} value={item.voice?.caller_behavior || ""} onChange={(event) => setItem({ ...item, voice: { ...(item.voice || { caller_goal: item.prompt || "" }), caller_behavior: event.target.value } })} className="ev-field" /></label><label><span className="ev-label">Opening guidance</span><input value={item.voice?.greeting || ""} onChange={(event) => setItem({ ...item, voice: { ...(item.voice || { caller_goal: item.prompt || "" }), greeting: event.target.value } })} placeholder="First response only" className="ev-field" /></label></div></details>
      </div>}
      <GoalEditor goals={item.goals || []} change={goals => setItem({ ...item, goals })} />
      <label className="ev-check"><input type="checkbox" checked={item.rating_profile === "agentic-quality-v2"} onChange={e => setItem({...item, rating_profile: e.target.checked ? "agentic-quality-v2" : undefined})} /> Use Agentic Quality v2 for weighted scoring</label>
      <details className="ev-advanced"><summary>Deterministic checks and execution limits</summary><div className="ev-advanced-body"><label><span className="ev-label">Deterministic checks (JSON)</span><textarea rows={9} value={assertionRaw} onChange={(event) => setAssertionRaw(event.target.value)} spellCheck={false} className="ev-field" style={{ fontFamily: "monospace", fontSize: 11 }} /></label><div className="ev-grid-2">{item.mode !== "voice" && <label><span className="ev-label">Maximum turns</span><input type="number" min={1} max={100} value={item.max_turns || 10} onChange={(event) => setItem({ ...item, max_turns: Number(event.target.value) })} className="ev-field" /></label>}<label><span className="ev-label">Timeout seconds</span><input type="number" min={5} max={item.mode === "voice" ? 300 : 1800} value={item.timeout_seconds || (item.mode === "voice" ? 90 : 600)} onChange={(event) => setItem({ ...item, timeout_seconds: Number(event.target.value) })} className="ev-field" /></label></div></div></details>
      <label className="ev-check"><input type="checkbox" checked={!!item.held_out} onChange={(event) => setItem({ ...item, held_out: event.target.checked })} /> Held out</label>
      <span className="ev-help" style={{ marginTop: -12 }}>Held-out scenarios are never shown to the model that drafts directive changes. They check that a change also works on scenarios it was not written from. Keep about a third of an eval held out.</span>
      <label className="ev-check"><input type="checkbox" checked={item.enabled !== false} onChange={(event) => setItem({ ...item, enabled: event.target.checked })} /> Enabled</label>
      {error && <div className="ev-error"><span>{error}</span></div>}
    </div>
  </Drawer>;
}

function RunAction({ path, label, onDone }: { path: string; label: string; onDone?: () => void }) {
  const { request } = useContext(Client);
  const { refresh } = useContext(Actions);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function submit() {
    setBusy(true);
    setError("");
    try {
      await request(path, { method: "POST" });
      refresh();
      onDone?.();
    } catch (cause: any) {
      setError(cause.message);
      setBusy(false);
    }
  }
  return <div className="ev-actions">
    {error && <span role="alert">{error}</span>}
    <button className="ev-button" type="button" disabled={busy} onClick={submit}>{busy ? "Requested…" : label}</button>
  </div>;
}

function RunState({ experiment }: { experiment: Experiment }) {
  const summary = experiment.summary;
  return <div className="ev-actions">
    <Status value={experimentOutcome(experiment)} />
    {!!summary?.cancelled && <span className="ev-muted">{summary.cancelled} of {summary.total} cancelled</span>}
    {!!summary && !summary.cancelling && (summary.running + summary.queued > 0) &&
      <RunAction key={experiment.id} label="Cancel experiment" path={`/experiments/${experiment.id}/cancel?compact=1`} />}
  </div>;
}

function RunInspector({ run, onClose }: { run: EvalRun; onClose: () => void }) {
  const { request, appURL } = useContext(Client);
  const { canRetry } = useContext(Actions);
  const trace = run.execution?.trace || [];
  const goals = run.judge?.per_goal || [];
  const simulationChecks = (run.assertions || []).filter((result) => result.gating);
  const successChecks = (run.assertions || []).filter((result) => !result.gating);
  const audioConditions = run.voice_call?.metrics.audio_conditions;
  const configuredAudio = run.case.voice?.audio_conditions;
  const hasConditionedAudio = Boolean(run.voice_call?.delivered_caller_recording || audioConditions);
  const [applied, setApplied] = useState<string[]>([]);
  const suggestions = (run.suggestions || []).map(item => applied.includes(item.id) ? { ...item, status: "applied" } : item);
  const [error, setError] = useState("");
  const apply = async (id: string) => {
    try {
      await request(`/suggestions/${id}/apply`, { method: "POST" });
      setApplied(previous => [...previous, id]);
    } catch (cause: any) {
      setError(cause.message);
    }
  };
  return <Drawer title={`${run.case.name} · ${targetName(run.target)}`} onClose={onClose} footer={<>
    {canRetry && ["error","fail","pass"].includes(run.status) && <RunAction path={`/runs/${run.id}/retry`} label="Retry run" onDone={onClose} />}
    <button type="button" onClick={onClose} className="ev-button">Close</button>
  </>}>
    <div className="ev-inspector-summary"><Metric label="Result" value={run.outcome || run.status} /><Metric label="Score" value={score(run.quality_score ?? run.overall_score)} /><Metric label="Turns" value={String(run.execution?.turns || 0)} /></div>
    {(run.error || error) && <div className="ev-error" style={{ marginTop: 16 }}><span>{run.error || error}</span></div>}
    {!!run.attempts?.length && <section className="ev-inspector-section">
      <h3 className="ev-section-title">Attempt history</h3>
      {run.attempts.map(attempt => <div key={attempt.attempt} className="ev-attempt">
        <strong>Attempt {attempt.attempt}</strong> · {attempt.status}
        <div className="ev-muted">{[attempt.environment_run_id, attempt.runtime_id].filter(Boolean).join(" · ")}</div>
        {attempt.primary_error && <div role="alert">{attempt.primary_error}</div>}
        {attempt.cleanup?.request_error && <div role="alert">Cleanup failed · {attempt.cleanup.request_error}</div>}
        {attempt.cleanup && <details><summary>Environment cleanup</summary><pre>{JSON.stringify(attempt.cleanup, null, 2)}</pre></details>}
      </div>)}
    </section>}
    {run.voice_call && <section className="ev-inspector-section">
      <div className="ev-section-heading"><div className="ev-section-title">Voice simulation</div><Status value={run.voice_call.validity?.status === "valid" ? "pass" : run.voice_call.validity?.status === "invalid" ? "error" : "unknown"} /></div>
      {run.voice_call.validity?.status === "invalid" && <div className="ev-error"><span>{run.voice_call.validity.reasons?.join("; ") || "The simulated conversation was invalid."}</span></div>}
      <div className="ev-inspector-summary"><Metric label="Duration" value={`${(run.voice_call.metrics.duration_ms / 1000).toFixed(1)}s`} /><Metric label="First response" value={run.voice_call.metrics.first_response_ms ? `${run.voice_call.metrics.first_response_ms}ms` : "-"} /><Metric label="End reason" value={run.voice_call.metrics.ended_by || "-"} /><Metric label="Receptionist audio" value={`${run.voice_call.metrics.receptionist_audio_seconds.toFixed(1)}s`} /><Metric label="Caller audio" value={`${run.voice_call.metrics.caller_audio_seconds.toFixed(1)}s`} /><Metric label="Audio errors" value={String(run.voice_call.metrics.realtime_errors)} /></div>
      {(audioConditions || configuredAudio) && <div className="ev-inspector-summary" style={{ marginTop: 10 }}><Metric label="Background" value={audioPresetLabel(audioConditions?.preset || configuredAudio?.preset)} /><Metric label="Noise level" value={audioConditions?.intensity || configuredAudio?.intensity || "-"} /><Metric label="Line quality" value={(audioConditions?.codec || configuredAudio?.codec || "none").replace("carrier_", "").replace("g711_mulaw", "8 kHz phone")} /><Metric label="Seed" value={String(audioConditions?.seed ?? configuredAudio?.seed ?? 42)} />{audioConditions?.target_snr_db != null && <Metric label="Target SNR" value={`${audioConditions.target_snr_db} dB`} />}</div>}
      <div className="ev-grid-2" style={{ marginTop: 10 }}><label><span className="ev-label">Receptionist recording</span><audio controls preload="none" src={appURL(`/runs/${run.id}/recordings/receptionist`)} style={{ width: "100%", height: 36 }} /></label><label><span className="ev-label">{hasConditionedAudio ? "Clean caller recording" : "Caller recording"}</span><audio controls preload="none" src={appURL(`/runs/${run.id}/recordings/caller`)} style={{ width: "100%", height: 36 }} /></label>{hasConditionedAudio && <label><span className="ev-label">Audio delivered to agent</span><audio controls preload="none" src={appURL(`/runs/${run.id}/recordings/caller-delivered`)} style={{ width: "100%", height: 36 }} /></label>}</div>
      <div className="ev-result-list" style={{ marginTop: 10 }}>{(run.voice_call.transcript || []).length === 0 ? <Empty title="No transcript recorded" /> : run.voice_call.transcript.map((turn, index) => <div className="ev-result-row" key={`${turn.at_ms}-${index}`}><div style={{ width: "100%" }}><div className="ev-trace-role">{turn.speaker} · {(turn.at_ms / 1000).toFixed(1)}s</div><div className="ev-trace-text">{turn.text}</div></div></div>)}</div>
    </section>}
    {simulationChecks.length > 0 && <section className="ev-inspector-section"><div className="ev-section-title" style={{ marginBottom: 8 }}>Simulation checks</div><div className="ev-result-list">{simulationChecks.map((result, index) => <div className="ev-result-row" key={index}><span style={{ color: result.passed ? "var(--color-success)" : "var(--color-error)" }}>{result.passed ? "✓" : "×"}</span><div><div style={{ fontSize: 12 }}>{result.name || `Check ${index + 1}`}</div><div className="ev-muted">{result.message}</div></div></div>)}</div></section>}
    <section className="ev-inspector-section"><div className="ev-section-title" style={{ marginBottom: 8 }}>Success checks</div>{successChecks.length ? <div className="ev-result-list">{successChecks.map((result, index) => <div className="ev-result-row" key={index}><span style={{ color: result.passed ? "var(--color-success)" : "var(--color-error)" }}>{result.passed ? "✓" : "×"}</span><div><div style={{ fontSize: 12 }}>{result.name || `Check ${index + 1}`}</div><div className="ev-muted">{result.message}</div></div></div>)}</div> : <div className="ev-muted">No deterministic success checks</div>}</section>
    {run.judge && <section className="ev-inspector-section"><div className="ev-section-title" style={{ marginBottom: 8 }}>Evaluation</div><div className="ev-evaluation"><div className="ev-evaluation-head"><div className="ev-evaluation-result"><Status value={run.judge.passed ? "pass" : "fail"} /><strong className="ev-evaluation-score" data-tone={resultTone(run.judge.score, run.judge.passed)}>{score(run.judge.score)}</strong></div><div className="ev-evaluation-reason">{run.judge.reasoning}</div></div>{goals.length > 0 && <div className="ev-goal-list">{goals.map((goal, index) => {
      const tone = resultTone(goal.score, goal.passed);
      return <div className="ev-goal-row" data-tone={tone} key={`${goal.goal}-${index}`}><span className="ev-goal-dot" aria-hidden="true" /><span className="ev-goal-name">{goal.goal}</span><span className="ev-goal-result">{resultLabel(goal.score, goal.passed)}</span><span className="ev-goal-score">{goal.score == null ? "" : score(goal.score)}</span>{goal.why && <span className="ev-goal-why">{goal.why}</span>}</div>;
    })}</div>}</div></section>}
    {suggestions.map((item) => <section className="ev-inspector-section" key={item.id}><div className="ev-section-title" style={{ marginBottom: 8 }}>Production directive change</div><div className="ev-suggestion"><div className="ev-muted" style={{ marginBottom: 8 }}>{item.reason}</div><pre className="ev-code">{item.directive}</pre><div className="ev-suggestion-actions"><button type="button" disabled={item.status !== "proposed"} onClick={() => apply(item.id)} className="ev-primary">{item.status === "applied" ? "Applied to production" : "Apply to production"}</button></div></div></section>)}
    <section className="ev-inspector-section"><div className="ev-section-title" style={{ marginBottom: 8 }}>Agent trace</div><div className="ev-result-list">{trace.length === 0 ? <Empty title="No trace recorded" /> : trace.map((event) => <div className="ev-result-row" key={event.index}><div style={{ width: "100%" }}><div className="ev-trace-role">{event.role}</div>{event.content && <div className="ev-trace-text">{event.content}</div>}{event.tool_call && <div><code style={{ color: "var(--color-accent)", fontSize: 11 }}>{event.tool_call.name}</code>{event.tool_call.input && <pre className="ev-code">{typeof event.tool_call.input === "string" ? event.tool_call.input : JSON.stringify(event.tool_call.input, null, 2)}</pre>}{event.tool_call.output && <pre className="ev-code" style={event.tool_call.is_error ? { color: "var(--color-error)" } : undefined}>{event.tool_call.output}</pre>}</div>}</div></div>)}</div></section>
  </Drawer>;
}

function RunRows({ runs, onInspect, liveVoiceCalls }: { runs: EvalRun[]; onInspect: (run: EvalRun) => void; liveVoiceCalls: LiveVoiceCalls }) {
  if (runs.length === 0) return <div className="ev-muted">No scenario results in this run.</div>;
  return <div className="ev-table">
    <div className="ev-table-head ev-case-grid"><span>Scenario</span><span>Agent and model</span><span>Repeat</span><span>Score</span><span>Result</span></div>
    {runs.map((run) => {
      const goals = visibleGoals(run);
      const liveCall = run.status === "running" && run.environment_run_id ? liveVoiceCalls[run.environment_run_id] : undefined;
      return <div className="ev-case-result" data-has-goals={goals.length > 0} key={run.id}>
        <button type="button" onClick={() => onInspect(run)} className="ev-table-row ev-case-grid"><span className="ev-truncate">{run.case.name}</span><span className="ev-truncate">{targetDescription(run.target)}</span><span>{run.repetition}</span><span>{score(run.overall_score)}</span>{run.status === "running" ? <LiveStage stage={run.stage} /> : <Status value={run.status} />}</button>
        {liveCall && <LiveVoiceTranscript call={liveCall} />}
        {goals.length > 0 && <div className="ev-inline-goals"><div className="ev-inline-goals-head"><span>Goal results</span><span>{goals.length}</span></div>{goals.map((goal, index) => {
          const tone = goal.judged ? resultTone(goal.score, goal.passed) : "muted";
          return <div className="ev-goal-row" data-tone={tone} key={`${goal.goal}-${index}`}><span className="ev-goal-dot" aria-hidden="true" /><span className="ev-goal-name">{goal.goal}</span><span className="ev-goal-result">{goal.judged ? resultLabel(goal.score, goal.passed) : "Not judged"}</span><span className="ev-goal-score">{goal.score == null ? "" : score(goal.score)}</span></div>;
        })}</div>}
      </div>;
    })}
  </div>;
}

function RunDetail({ experiment, onInspect, liveVoiceCalls }: { experiment: Experiment; onInspect: (run: EvalRun) => void; liveVoiceCalls: LiveVoiceCalls }) {
  const summary = experiment.summary;
  const runs = experiment.runs || [];
  return <div className="ev-detail">
    <header className="ev-detail-header"><div><h2 className="ev-detail-title">{experiment.name}</h2><div className="ev-detail-id">{experiment.trigger_type === "schedule" ? "Scheduled run" : "Manual run"} · {formatDate(experiment.created_at)}</div></div><RunState experiment={experiment} /></header>
    <div className="ev-metrics"><Metric label="Pass rate" value={summaryRate(summary)} /><Metric label={`Score · ${summary?.scored || 0} scored`} value={summaryScore(summary)} /><Metric label="Passed" value={String(summary?.passed || 0)} /><Metric label="Failed" value={String(summary?.failed || 0)} /><Metric label="Invalid / error" value={String(summary?.errors || 0)} /><Metric label="In progress" value={String((summary?.queued || 0) + (summary?.running || 0))} /></div>
    {summary?.targets?.length ? <section className="ev-section"><div className="ev-section-heading"><span className="ev-section-title">Targets</span></div><div className="ev-table"><div className="ev-table-head ev-target-grid"><span>Agent and model</span><span>Pass rate</span><span>Score</span><span>Tokens</span><span>Cost</span><span>Time</span></div>{summary.targets.map((target) => <div className="ev-table-row ev-target-grid" key={target.target_index}><span className="ev-truncate"><strong>{targetName(target.target)}</strong> · {target.target.model || "default"}</span><span>{target.runs ? pct(target.pass_rate) : "—"}</span><span>{target.scored ? score(target.average_score) : "—"} <small className="ev-muted">({target.scored})</small></span><span>{Math.round(target.average_tokens).toLocaleString()}</span><span>${target.average_cost_usd.toFixed(4)}</span><span>{seconds(target.average_duration_ms)}</span></div>)}</div></section> : null}
    <section className="ev-section"><div className="ev-section-heading"><span className="ev-section-title">Scenario results</span><span className="ev-muted">{runs.length} runs</span></div><RunRows runs={runs} onInspect={onInspect} liveVoiceCalls={liveVoiceCalls} /></section>
  </div>;
}

function RunsView({ experiments, selected, detail, liveVoiceCalls, onSelect, onInspect, onQuickRun }: {
  experiments: Experiment[];
  selected: string;
  detail: Experiment | null;
  liveVoiceCalls: LiveVoiceCalls;
  onSelect: (id: string) => void;
  onInspect: (run: EvalRun) => void;
  onQuickRun: () => void;
}) {
  if (experiments.length === 0) return <div className="ev-plan-list"><Empty title="No matching runs" detail="Try changing the filters or start a new test." action={<button type="button" onClick={onQuickRun} className="ev-primary">Test an agent</button>} /></div>;
  return <div className="ev-workspace">
    <aside className="ev-run-list"><div className="ev-pane-heading"><span>Recent runs</span><span>{experiments.length}</span></div>{experiments.map((experiment) => <button type="button" key={experiment.id} onClick={() => onSelect(experiment.id)} className="ev-run-row" data-active={selected === experiment.id}><span className="ev-run-name">{experiment.name}</span><span className="ev-run-meta"><Status value={experimentOutcome(experiment)} /><span className="ev-run-stat">{summaryRate(experiment.summary)} · {formatDate(experiment.created_at)}</span></span></button>)}</aside>
    {detail && detail.id === selected ? <RunDetail experiment={detail} onInspect={onInspect} liveVoiceCalls={liveVoiceCalls} /> : <Empty title="Select a run" />}
  </div>;
}

function EvalDetail({ suite, heads, experiments, selectedExperiment, detail, catalog, liveVoiceCalls, onSelectExperiment, onEdit, onScenario, onRun, onInspect }: {
  heads: Experiment[];
  suite: Suite;
  experiments: Experiment[];
  selectedExperiment: string;
  detail: Experiment | null;
  catalog: Catalog;
  liveVoiceCalls: LiveVoiceCalls;
  onSelectExperiment: (id: string) => void;
  onEdit: (suite: Suite) => void;
  onScenario: (suite: Suite, item?: EvalCase) => void;
  onRun: (suite: Suite) => void;
  onInspect: (run: EvalRun) => void;
}) {
  const { historyNotice } = useContext(Actions);
  const latest = heads[0];
  const selected = experiments.find((experiment) => experiment.id === selectedExperiment) || experiments[0];
  const selectedDetail = detail?.id === selected?.id ? detail : null;
  const environment = catalog.environments.find((item) => item.id === suite.environment_id);
  const targets = suite.continuous_targets?.length ? suite.continuous_targets : latest?.targets || [];
  const targetLabel = targets.length > 0
    ? targets.map(targetDescription).join(", ")
    : "Chosen when run";
  const health = suiteHealth(suite, heads);
  return <div className="ev-detail">
    <header className="ev-detail-header">
      <div><h2 className="ev-detail-title">{suite.name}</h2><div className="ev-detail-id">{(suite.schedule_minutes || 0) > 0 ? `Continuous · ${scheduleLabel(suite.schedule_minutes)}` : "Manual eval"} · revision {suite.revision}</div></div>
      <div className="ev-detail-actions"><span className="ev-status" data-tone={health.tone}>{health.label}</span><button type="button" onClick={() => onEdit(suite)} className="ev-button">Settings</button><button type="button" disabled={!suite.cases?.some(item => item.enabled)} onClick={() => onRun(suite)} className="ev-primary">Run now</button></div>
    </header>
    <div className="ev-metrics ev-eval-metrics"><Metric label="Latest score" value={summaryScore(latest?.summary)} /><Metric label="Latest pass rate" value={latest ? summaryRate(latest.summary) : "-"} /><Metric label="Last run" value={latest ? formatDate(latest.created_at) : "-"} /><Metric label="Next run" value={(suite.schedule_minutes || 0) > 0 && suite.next_run_at ? formatDate(suite.next_run_at) : "-"} /></div>
    <div className="ev-config">
      <div className="ev-config-item"><span className="ev-config-label">Environment</span><span className="ev-config-value">{environment?.name || suite.environment_id || "Fresh isolated environment"}</span></div>
      <div className="ev-config-item"><span className="ev-config-label">Schedule</span><span className="ev-config-value">{suite.enabled ? scheduleLabel(suite.schedule_minutes) : "Paused"}{(suite.schedule_minutes || 0) > 0 ? ` · ${Math.round(suite.required_pass_rate * 100)}% required` : ""}</span></div>
      <div className="ev-config-item"><span className="ev-config-label">Evaluation model</span><span className="ev-config-value">{suite.judge_model || "Deterministic checks only"}</span></div>
      <div className="ev-config-item"><span className="ev-config-label">Targets</span><span className="ev-config-value" title={targetLabel}>{targetLabel}</span></div>
    </div>
    <section className="ev-section">
      <div className="ev-section-heading"><span className="ev-section-title">Scenarios and goals</span><button type="button" onClick={() => onScenario(suite)} className="ev-button">Add scenario</button></div>
      {(suite.cases || []).length > 0 ? <div className="ev-table">{suite.cases.map((item) => <button type="button" key={item.id} onClick={() => onScenario(suite, item)} className="ev-scenario"><span className="ev-scenario-top"><span style={{ minWidth: 0 }}><span className="ev-scenario-name">{item.name}</span><span className="ev-scenario-prompt">{item.prompt}</span></span><span className="ev-muted">{item.held_out ? "Held out · " : ""}{item.mode === "voice" ? "Voice call · " : ""}{(item.assertions || []).length} checks</span></span>{(item.goals || []).length > 0 && <span className="ev-definition-list">{item.goals.map((goal, index) => <span className="ev-definition-goal" key={`${goalText(goal)}-${index}`}><span className="ev-definition-dot" aria-hidden="true" /><span>{goalText(goal)}</span></span>)}</span>}</button>)}</div> : <div className="ev-muted">No scenarios configured.</div>}
    </section>
    <section className="ev-section">
      <div className="ev-selected-run-head"><div><div className="ev-selected-run-title">{selected?.id === latest?.id ? "Latest run" : "Selected run"}</div>{selected && <div className="ev-selected-run-meta">{selected.trigger_type === "schedule" ? "Scheduled" : "Manual"} · {formatDate(selected.created_at)}</div>}</div>{selected && <RunState experiment={selected} />}</div>
      {historyNotice ? <div role="status">{historyNotice}</div> : !selected ? <div className="ev-muted">This eval has not run yet.</div> : !selectedDetail ? <div className="ev-muted">Loading run results...</div> : <>
        <div className="ev-inspector-summary" style={{ marginBottom: 10 }}><Metric label="Score" value={summaryScore(selectedDetail.summary)} /><Metric label="Pass rate" value={summaryRate(selectedDetail.summary)} /><Metric label="Results" value={`${selectedDetail.summary?.scored || 0} scored of ${selectedDetail.runs?.length || 0}`} /></div>
        <RunRows runs={selectedDetail.runs || []} onInspect={onInspect} liveVoiceCalls={liveVoiceCalls} />
      </>}
    </section>
    <section className="ev-section">
      <div className="ev-section-heading"><span className="ev-section-title">Run history</span><span className="ev-muted">{experiments.length} runs</span></div>
      {experiments.length > 0 ? <div className="ev-table"><div className="ev-table-head ev-history-grid"><span>Run</span><span>Result</span><span>Trigger</span><span>Pass rate</span><span>Score</span></div>{experiments.map((experiment) => <button type="button" key={experiment.id} onClick={() => onSelectExperiment(experiment.id)} className="ev-table-row ev-history-grid" data-active={selected?.id === experiment.id}><span><strong>{formatDate(experiment.created_at)}</strong><span className="ev-muted" style={{ display: "block", marginTop: 2 }}>{experiment.name}</span></span><Status value={experimentOutcome(experiment)} /><span>{experiment.trigger_type === "schedule" ? "Scheduled" : "Manual"}</span><span>{summaryRate(experiment.summary)}</span><span>{summaryScore(experiment.summary)}</span></button>)}</div> : <div className="ev-muted">{historyNotice || "No run history yet."}</div>}
    </section>
  </div>;
}

function EvalsView({ suites, heads, experiments, selectedSuite, selectedExperiment, detail, catalog, liveVoiceCalls, onSelectSuite, onSelectExperiment, onNew, onEdit, onScenario, onRun, onInspect }: {
  suites: Suite[];
  experiments: Experiment[];
  heads: Experiment[];
  selectedSuite: string;
  selectedExperiment: string;
  detail: Experiment | null;
  catalog: Catalog;
  liveVoiceCalls: LiveVoiceCalls;
  onSelectSuite: (id: string) => void;
  onSelectExperiment: (id: string) => void;
  onNew: () => void;
  onEdit: (suite: Suite) => void;
  onScenario: (suite: Suite, item?: EvalCase) => void;
  onRun: (suite: Suite) => void;
  onInspect: (run: EvalRun) => void;
}) {
  const bySuite = useMemo(() => {
    const result = new Map<string, Experiment[]>();
    for (const row of heads) {
      if (!result.has(row.suite_id)) result.set(row.suite_id, []);
      result.get(row.suite_id)!.push(row);
    }
    return result;
  }, [heads]);
  if (suites.length === 0) return <div className="ev-plan-list"><Empty title="No evals yet" detail="An eval groups reusable scenarios and success criteria." action={<button type="button" onClick={onNew} className="ev-primary">New eval</button>} /></div>;
  const selected = suites.find((suite) => suite.id === selectedSuite) || suites[0];
  const selectedHistory = experiments.filter((experiment) => experiment.suite_id === selected.id);
  return <div className="ev-workspace">
    <aside className="ev-run-list"><div className="ev-pane-heading"><span>Evals</span><span>{suites.length}</span></div>{suites.map((suite) => {
      const history = bySuite.get(suite.id) || [];
      const latest = history[0];
      return <button type="button" key={suite.id} onClick={() => onSelectSuite(suite.id)} className="ev-eval-row" data-active={selected.id === suite.id}><span className="ev-eval-row-head"><span className="ev-eval-row-name">{suite.name}</span><EvalHealth suite={suite} experiments={history} /></span><span className="ev-eval-row-meta"><span>{scheduleLabel(suite.schedule_minutes)} · {scenarioCountLabel((suite.cases || []).length)}</span><span className="ev-eval-row-score">{latest ? summaryScore(latest.summary) : "-"}</span></span></button>;
    })}</aside>
    <EvalDetail suite={selected} heads={bySuite.get(selected.id) || []} experiments={selectedHistory} selectedExperiment={selectedExperiment} detail={detail} catalog={catalog} liveVoiceCalls={liveVoiceCalls} onSelectExperiment={onSelectExperiment} onEdit={onEdit} onScenario={onScenario} onRun={onRun} onInspect={onInspect} />
  </div>;
}

const improvementActive = (status: string) => ["baseline_running", "proposing", "comparing"].includes(status);
const improvementLabel = (status: string) => ({
  baseline_running: "Running baseline",
  proposing: "Drafting a change",
  comparing: "Comparing",
  ready: "Awaiting approval",
  blocked: "Blocked",
  no_failures: "Nothing to fix",
  promoted: "Applied",
  rejected: "Rejected",
  rolled_back: "Rolled back",
  cancelled: "Cancelled",
  failed: "Failed",
}[status] || status);
const improvementTone = (status: string) =>
  improvementActive(status) ? "active" : status === "ready" || status === "promoted" ? "good" : status === "blocked" || status === "failed" ? "bad" : "muted";
const gateCheckLabel = (name: string) => ({
  enough_evidence: "Enough graded runs",
  training_improved: "Better on training scenarios",
  held_out_not_worse: "No worse on held-out scenarios",
  no_case_regressions: "No scenario got worse",
  held_out_improved: "Better on held-out scenarios",
  cost_within_limit: "Cost within limit",
  latency_within_limit: "Speed within limit",
  held_out_looks: "Held-out scenarios still fresh",
}[name] || name);
const hasSplit = (suite: Suite) => {
  const enabled = (suite.cases || []).filter(item => item.enabled);
  return enabled.some(item => item.held_out) && enabled.some(item => !item.held_out);
};
const changeText = (value?: number) => value == null ? "" : ` (${value >= 0 ? "+" : ""}${Math.round(value * 100)}%)`;

function ImproveBuilder({ suites, catalog, onClose, onStarted }: {
  suites: Suite[];
  catalog: Catalog;
  onClose: () => void;
  onStarted: (item: Improvement) => void;
}) {
  const { request } = useContext(Client);
  const usable = suites.filter(hasSplit);
  const [suiteID, setSuiteID] = useState(usable[0]?.id || "");
  const [agent, setAgent] = useState<Agent | null>(null);
  const [repetitions, setRepetitions] = useState(3);
  const [proposer, setProposer] = useState("");
  const [own, setOwn] = useState(false);
  const [directive, setDirective] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const suite = usable.find(item => item.id === suiteID);
  const enabled = (suite?.cases || []).filter(item => item.enabled);
  const heldOut = enabled.filter(item => item.held_out).length;
  const training = enabled.length - heldOut;
  const runs = training * repetitions + (training + 2 * heldOut) * repetitions;
  const needsProposer = !own && !proposer && !suite?.judge_model;
  const start = async () => {
    setBusy(true);
    setError("");
    try {
      const body: Record<string, unknown> = { suite_id: suiteID, agent_id: agent!.id, repetitions };
      if (own) body.candidate_directive = directive;
      else if (proposer) body.proposer_model = proposer;
      onStarted(await request<Improvement>("/trainings", { method: "POST", body: JSON.stringify(body) }));
    } catch (cause: any) {
      setError(cause.message);
      setBusy(false);
    }
  };
  return <Drawer title="Train an agent" onClose={onClose} footer={<><button type="button" onClick={onClose} className="ev-button">Cancel</button><button type="button" disabled={busy || !suite || !agent || needsProposer || (own && !directive.trim())} onClick={start} className="ev-primary">Start</button></>}>
    <div className="ev-form">
      <div className="ev-note">Evals runs the agent on the training scenarios, drafts a better directive from what failed, then compares both directives on the held-out scenarios. The agent itself is not changed until you approve the result.</div>
      {usable.length === 0 ? <div role="alert">No eval has both training and held-out scenarios yet. Open a scenario and tick Held out for about a third of them.</div> : <>
        <div className="ev-grid-2">
          <label><span className="ev-label">Eval</span><select value={suiteID} onChange={(event) => setSuiteID(event.target.value)} className="ev-field">{usable.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select><span className="ev-help">{training} training · {heldOut} held out</span></label>
          <label><span className="ev-label">Repetitions</span><input type="number" min={1} max={20} value={repetitions} onChange={(event) => setRepetitions(Math.max(1, Number(event.target.value) || 1))} className="ev-field" /><span className="ev-help">About {runs} runs in total. Use 5 or more to tell a real change from chance.</span></label>
        </div>
        <section><span className="ev-label">Agent</span>{agent ? <div className="ev-selected"><div><div className="ev-selected-name">{agent.name}</div><div className="ev-selected-meta">{agent.status}</div></div><button type="button" onClick={() => setAgent(null)} className="ev-button">Change</button></div> : <SearchSelect placeholder="Search agents" items={catalog.agents} label={(item) => `${item.name} · ${item.status}`} onSelect={setAgent} />}</section>
        <div><span className="ev-label">New directive</span><div className="ev-segment"><button type="button" data-active={!own} onClick={() => setOwn(false)}>Write it for me</button><button type="button" data-active={own} onClick={() => setOwn(true)}>I&apos;ll write it</button></div></div>
        {own
          ? <label><span className="ev-label">Directive to test</span><textarea rows={10} value={directive} onChange={(event) => setDirective(event.target.value)} placeholder="The complete replacement directive" className="ev-field" /></label>
          : <label><span className="ev-label">Model that writes the new directive</span><select value={proposer} onChange={(event) => setProposer(event.target.value)} className="ev-field"><option value="">{suite?.judge_model ? `Use the eval's evaluation model · ${suite.judge_model}` : "Choose a model"}</option><ModelOptions models={catalog.models} /></select><span className="ev-help">It reads the scenarios the agent failed and writes a new directive. It never sees the held-out scenarios. Pick a strong model.</span></label>}
      </>}
      {error && <div className="ev-error"><span>{error}</span></div>}
    </div>
  </Drawer>;
}

function ScoreTable({ card }: { card: Scorecard }) {
  const cells = (read: (side: SideStats) => string, changes?: [number | undefined, number | undefined]) => <>
    <span>{read(card.training.baseline)}</span><span>{card.training.candidate.scored ? read(card.training.candidate) + changeText(changes?.[0]) : "—"}</span>
    <span>{card.held_out.baseline.scored ? read(card.held_out.baseline) : "—"}</span><span>{card.held_out.candidate.scored ? read(card.held_out.candidate) + changeText(changes?.[1]) : "—"}</span>
  </>;
  const rows: [string, (side: SideStats) => string, [number | undefined, number | undefined]?][] = [
    ["Task success", side => `${pct(side.pass_rate)} · ${side.passed} of ${side.scored}`],
    ["Reliable scenarios", side => `${side.consistent_cases} of ${side.cases}`],
    ["Average cost", side => `$${side.average_cost_usd.toFixed(4)}`, [card.training.cost_change, card.held_out.cost_change]],
    ["Average tokens", side => Math.round(side.average_tokens).toLocaleString(), [card.training.tokens_change, card.held_out.tokens_change]],
    ["Average time", side => seconds(side.average_duration_ms), [card.training.latency_change, card.held_out.latency_change]],
    ["Slowest runs (p95)", side => seconds(side.p95_duration_ms), [card.training.latency_p95_change, card.held_out.latency_p95_change]],
    ["Average turns", side => side.average_turns.toFixed(1)],
    ["Runs lost to errors", side => String(side.errors)],
  ];
  return <div className="ev-table">
    <div className="ev-table-head ev-score-grid"><span>Measure</span><span>Training · before</span><span>Training · after</span><span>Held out · before</span><span>Held out · after</span></div>
    {rows.map(([label, read, changes]) => <div className="ev-table-row ev-score-grid" key={label}><span>{label}</span>{cells(read, changes)}</div>)}
  </div>;
}

function ImprovementDetail({ item, suite, onChanged, onOpenRun }: { item: Improvement; suite?: Suite; onChanged: () => void; onOpenRun: (experimentID: string) => void }) {
  const { request } = useContext(Client);
  const [accept, setAccept] = useState(false);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const send = async (action: string, body?: unknown) => {
    setBusy(action);
    setError("");
    try {
      await request(`/trainings/${item.id}/${action}`, { method: "POST", body: JSON.stringify(body || {}) });
      onChanged();
    } catch (cause: any) {
      setError(cause.message);
    } finally {
      setBusy("");
    }
  };
  const gate = item.gate;
  const needs = gate?.needs_acceptance || [];
  const card = item.scorecard;
  const changes = item.changes || [];
  const failures = item.failures || [];
  const tone = (check: GateCheck) => check.passed ? "good" : check.kind === "blocking" ? "bad" : check.kind === "tradeoff" ? "active" : "muted";
  const verdict = (check: GateCheck) => check.passed ? "Passed" : check.kind === "blocking" ? "Failed" : check.kind === "tradeoff" ? "Over limit" : "Note";
  return <div className="ev-detail">
    <header className="ev-detail-header">
      <div><h2 className="ev-detail-title">{item.agent_name || `Agent ${item.agent_id}`}</h2><div className="ev-detail-id">{suite?.name || item.suite_id} · {item.repetitions} {item.repetitions === 1 ? "repetition" : "repetitions"} · started {formatDate(item.created_at)}</div></div>
      <div className="ev-detail-actions">
        <span className="ev-status" data-tone={improvementTone(item.status)}>{improvementLabel(item.status)}</span>
        {improvementActive(item.status) && <button type="button" disabled={!!busy} onClick={() => send("cancel")} className="ev-button">Cancel</button>}
        {(item.status === "ready" || item.status === "blocked") && <button type="button" disabled={!!busy} onClick={() => send("reject")} className="ev-button">{item.status === "ready" ? "Reject" : "Dismiss"}</button>}
        {item.status === "ready" && <button type="button" disabled={!!busy || (needs.length > 0 && !accept)} onClick={() => send("promote", { accept_tradeoffs: accept })} className="ev-primary">Approve and apply to agent</button>}
        {item.status === "promoted" && <button type="button" disabled={!!busy} onClick={() => send("rollback")} className="ev-button">Roll back</button>}
      </div>
    </header>
    {(error || item.error) && <div className="ev-section"><div className="ev-error" style={{ margin: 0 }}><span>{error || item.error}</span></div></div>}
    {improvementActive(item.status) && <section className="ev-section"><LiveStage stage={item.status === "baseline_running" ? "agent_running" : item.status === "proposing" ? "judging" : "checking_results"} /><div className="ev-muted" style={{ marginTop: 6 }}>{item.status === "baseline_running" ? "The agent's current directive is running on the training scenarios." : item.status === "proposing" ? "A model is drafting a change from the training failures." : "The candidate is running on every scenario and the current directive on the held-out ones."}</div></section>}
    {item.status === "no_failures" && <section className="ev-section"><div className="ev-note">The agent passed every training scenario, so there was nothing to draft a change from. Add harder scenarios, or test a directive of your own.</div></section>}
    {item.status === "ready" && <section className="ev-section"><div className="ev-note">{gate?.generalizes ? "The candidate did better on the training scenarios and on held-out scenarios it was not written from." : "The candidate did better on the training scenarios and no worse on the held-out ones. The held-out scenarios did not show a gain of their own."} Nothing has changed on the agent yet.{needs.length > 0 && <label className="ev-check" style={{ marginTop: 10 }}><input type="checkbox" checked={accept} onChange={(event) => setAccept(event.target.checked)} /> Accept that it is {needs.map(name => name === "cost_within_limit" ? "more expensive" : "slower").join(" and ")} than the limit allows</label>}</div></section>}
    {item.status === "promoted" && <section className="ev-section"><div className="ev-note">Applied to the agent{item.decided_at ? ` on ${formatDate(item.decided_at)}` : ""}. Roll back restores the directive it had before, unless it has been edited since.</div></section>}
    {card && card.held_out.candidate.runs > 0 && <section className="ev-section"><div className="ev-section-heading"><span className="ev-section-title">Scorecard</span><span className="ev-actions">{item.baseline_experiment_id && <button type="button" onClick={() => onOpenRun(item.baseline_experiment_id!)} className="ev-button">Baseline runs</button>}{item.comparison_experiment_id && <button type="button" onClick={() => onOpenRun(item.comparison_experiment_id!)} className="ev-button">Comparison runs</button>}</span></div><ScoreTable card={card} /></section>}
    {gate && <section className="ev-section"><div className="ev-section-heading"><span className="ev-section-title">Checks before promotion</span></div><div className="ev-table">{(gate.checks || []).map(check => <div className="ev-check-row" key={check.name}><span className="ev-status" data-tone={tone(check)}>{verdict(check)}</span><span><span className="ev-check-name">{gateCheckLabel(check.name)}</span><span className="ev-check-detail">{check.detail}</span></span></div>)}</div></section>}
    {card && (card.cases || []).length > 0 && <section className="ev-section"><div className="ev-section-heading"><span className="ev-section-title">Scenario by scenario</span><span className="ev-muted">{(card.regressions || []).length} got worse</span></div><div className="ev-table"><div className="ev-table-head ev-score-case-grid"><span>Scenario</span><span>Set</span><span>Before</span><span>After</span><span>Change</span></div>{card.cases.map(entry => <div className="ev-table-row ev-score-case-grid" key={entry.case_id}><span className="ev-truncate">{entry.name}</span><span>{entry.held_out ? "Held out" : "Training"}</span><span>{entry.baseline.scored ? `${entry.baseline.passed} of ${entry.baseline.scored}` : "—"}</span><span>{entry.candidate.scored ? `${entry.candidate.passed} of ${entry.candidate.scored}` : "—"}</span><span className="ev-status" data-tone={entry.change === "improved" ? "good" : entry.change === "regressed" ? "bad" : "muted"}>{entry.change === "improved" ? "Better" : entry.change === "regressed" ? "Worse" : entry.change === "same" ? "Same" : "Not measured"}</span></div>)}</div></section>}
    {item.candidate_directive && <section className="ev-section">
      <div className="ev-section-heading"><span className="ev-section-title">Proposed change</span><span className="ev-muted">{item.candidate_source === "manual" ? "Written by hand" : `Drafted by ${item.proposer_model || "a model"}`}</span></div>
      {item.hypothesis && <div style={{ fontSize: 12, lineHeight: 1.5 }}>{item.hypothesis}</div>}
      {changes.length > 0 && <ul className="ev-change-list">{changes.map((change, index) => <li key={index}>{change}</li>)}</ul>}
      <div className="ev-directives" style={{ marginTop: 12 }}><div><span className="ev-label">Current directive</span><div className="ev-directive">{item.base_directive}</div></div><div><span className="ev-label">Candidate directive</span><div className="ev-directive">{item.candidate_directive}</div></div></div>
    </section>}
    {failures.length > 0 && <section className="ev-section"><div className="ev-section-heading"><span className="ev-section-title">Training failures it was drafted from</span><span className="ev-muted">{failures.length}</span></div><div className="ev-table">{failures.map(failure => <div className="ev-check-row" key={failure.case_id}><span className="ev-muted">{failure.failed} of {failure.runs} failed</span><span><span className="ev-check-name">{failure.case}</span>{[...(failure.failed_checks || []), ...(failure.missed_goals || [])].map((line, index) => <span className="ev-check-detail" key={index}>{line}</span>)}</span></div>)}</div></section>}
  </div>;
}

function ImproveView({ items, suites, selected, onSelect, onNew, onChanged, onOpenRun }: {
  items: Improvement[];
  suites: Suite[];
  selected: string;
  onSelect: (id: string) => void;
  onNew: () => void;
  onChanged: () => void;
  onOpenRun: (experimentID: string) => void;
}) {
  if (items.length === 0) return <div className="ev-plan-list"><Empty title="No training rounds yet" detail="Run an agent on an eval, have a model write a better directive from the scenarios it failed, and compare the two before anything changes." action={<button type="button" onClick={onNew} className="ev-primary">Train an agent</button>} /></div>;
  const current = items.find(item => item.id === selected) || items[0];
  return <div className="ev-workspace">
    <aside className="ev-run-list"><div className="ev-pane-heading"><span>Training rounds</span><button type="button" onClick={onNew} className="ev-button">New</button></div>{items.map(item => <button type="button" key={item.id} onClick={() => onSelect(item.id)} className="ev-eval-row" data-active={current.id === item.id}><span className="ev-eval-row-head"><span className="ev-eval-row-name">{item.agent_name || `Agent ${item.agent_id}`}</span><span className="ev-status" data-tone={improvementTone(item.status)}>{improvementLabel(item.status)}</span></span><span className="ev-eval-row-meta"><span className="ev-truncate">{suites.find(suite => suite.id === item.suite_id)?.name || item.suite_id}</span><span>{formatDate(item.created_at)}</span></span></button>)}</aside>
    <ImprovementDetail key={current.id} item={current} suite={suites.find(suite => suite.id === current.suite_id)} onChanged={onChanged} onOpenRun={onOpenRun} />
  </div>;
}

const emptyCatalog: Catalog = { agents: [], models: [], environments: [], apps: [], connections: [], integrations: [], managed_mcps: [], snapshots: [], realtime_providers: [] };
const pageSize = 25;

// Coalesce repeated invalidations while a request is in flight. Data from a
// previous key is never shown under a new selection, even before effect cleanup.
function useResource<T>(path: string) {
  const { request } = useContext(Client);
  const [state, set] = useState<{ path: string; data?: T; error?: string }>({ path: "" });
  const start = useRef(() => {});
  const refresh = useCallback(() => start.current(), []);
  useEffect(() => {
    const controller = new AbortController();
    let pending = false;
    let again = false;
    async function fetchData() {
      if (!path || controller.signal.aborted) return;
      if (pending) { again = true; return; }
      pending = true;
      do {
        again = false;
        try {
          const data = await request<T>(path, { signal: controller.signal });
          if (!controller.signal.aborted) set({ path, data });
        } catch (error: any) {
          if (!controller.signal.aborted) set(old => ({ path, data: old.path === path ? old.data : undefined, error: error.message }));
        }
      } while (again && !controller.signal.aborted);
      pending = false;
    }
    start.current = fetchData;
    fetchData();
    return () => controller.abort();
  }, [path, request]);
  const update = useCallback((fn: (value: T) => T) => {
    set(old => old.path === path && old.data ? { ...old, data: fn(old.data) } : old);
  }, [path]);
  return { ...(path && state.path === path ? state : {}), refresh, update };
}

export default function EvalsPanel(props: NativePanelProps) {
  const api = useMemo(() => client(props.installId, props.projectId), [props.installId, props.projectId]);
  return <Client.Provider value={api}><Panel key={props.installId + "/" + props.projectId} {...props} /></Client.Provider>;
}

function Panel(props: NativePanelProps) {
  const { request } = useContext(Client);
  const [tab, setTab] = useState<"evals" | "runs" | "improve">("evals");
  const [improvementID, setImprovementID] = useState("");
  const [improveBuilder, setImproveBuilder] = useState(false);
  const [suiteID, setSuiteID] = useState("");
  const [chosenRun, setChosenRun] = useState("");
  const [page, setPage] = useState(0);
  const [filter, setFilter] = useState("");
  const [query, setQuery] = useState("");
  const [search, setSearch] = useState("");
  const [liveVoiceCalls, setLiveVoiceCalls] = useState<LiveVoiceCalls>({});
  const [quickRun, setQuickRun] = useState(false);
  const [planRun, setPlanRun] = useState<string | null>(null);
  const [planEditor, setPlanEditor] = useState<Suite | true | null>(null);
  const [scenarioEditor, setScenarioEditor] = useState<{ suite: Suite; item?: EvalCase } | null>(null);
  const [inspectID, setInspectID] = useState("");
  const definitions = useResource<Suite[]>("/suites");
  const options = useResource<Catalog>("/catalog");
  const suites = definitions.data || [];
  const catalog = useMemo(() => {
    const value = { ...emptyCatalog, ...options.data };
    for (const key of Object.keys(emptyCatalog) as (keyof Catalog)[]) {
      if (!Array.isArray(value[key])) Object.assign(value, { [key]: [] });
    }
    return value;
  }, [options.data]);
  const selectedSuite = suites.find(item => item.id === suiteID)?.id || suites[0]?.id || "";
  const heads = useResource<Experiment[]>(tab === "evals" && suites.length ? "/experiments?latest=1" : "");
  const params = new URLSearchParams({ limit: String(pageSize + 1), offset: String(page * pageSize) });
  if (tab === "evals") params.set("suite_id", selectedSuite);
  else {
    if (filter) params.set("suite_id", filter);
    if (search) params.set("q", search);
  }
  const history = useResource<Experiment[]>(tab === "runs" || selectedSuite ? "/experiments?" + params : "");
  const experiments = (history.data || []).slice(0, pageSize);
  const selected = experiments.find(row => row.id === chosenRun) || experiments[0];
  const selectedExperiment = selected?.id || "";
  const current = useResource<Experiment>(selectedExperiment ? `/experiments/${selectedExperiment}?compact=1` : "");
  const detail = current.data?.id === selectedExperiment ? current.data : null;
  const inspector = useResource<EvalRun>(inspectID ? "/runs/" + inspectID : "");
  const improvements = useResource<Improvement[]>(tab === "improve" ? "/trainings" : "");
  const improving = (improvements.data || []).some(item => improvementActive(item.status));
  useEffect(() => {
    if (!improving) return;
    const id = window.setInterval(improvements.refresh, 5000);
    return () => window.clearInterval(id);
  }, [improving, improvements.refresh]);
  const openRun = (experimentID: string) => { setTab("runs"); setPage(0); setFilter(""); setQuery(""); setSearch(""); setChosenRun(experimentID); };
  const inspect = (run: EvalRun) => setInspectID(run.id);
  const selectSuite = (id: string) => { setSuiteID(id); setPage(0); setChosenRun(""); };
  const changeTab = (next: typeof tab) => { setTab(next); setPage(0); setChosenRun(""); };
  const refresh = () => { heads.refresh(); history.refresh(); current.refresh(); };
  const load = () => { definitions.refresh(); refresh(); };

  useEffect(() => {
    if (query.trim() === search) return;
    const id = window.setTimeout(() => { setSearch(query.trim()); if (tab === "runs") setPage(0); }, 250);
    return () => window.clearTimeout(id);
  }, [query, search, tab]);
  useEffect(() => {
    const timer = window.setInterval(() => {
      definitions.refresh();
      heads.refresh();
      history.refresh();
      if (selected && (selected.status !== "completed" || detail?.status !== "completed")) current.refresh();
      if (inspectID) inspector.refresh();
    }, 30000);
    return () => window.clearInterval(timer);
  }, [selected?.status, detail?.status, inspectID]);

  // A stage change only invalidates one experiment. A new experiment can
  // shift the page boundary, so only creation requires a fresh list.
  const dirty = useRef(new Set<string>());
  const timer = useRef<number | null>(null);
  const flush = useRef(() => {});
  const inFlight = useRef(false);
  const schedule = () => {
    if (timer.current == null && !inFlight.current) timer.current = window.setTimeout(() => flush.current(), 250);
  };
  useEffect(() => () => { if (timer.current != null) window.clearTimeout(timer.current); timer.current = null; dirty.current.clear(); }, []);
  flush.current = async () => {
    timer.current = null;
    const ids = [...dirty.current];
    dirty.current.clear();
    if (ids.includes(selectedExperiment) || ids.includes("*")) {
      current.refresh();
      if (inspectID) inspector.refresh();
    }
    if (ids.includes("*") || ids.length > 4) {
      heads.refresh(); history.refresh();
      return;
    }
    inFlight.current = true;
    try {
      const updated = (await Promise.all(ids.map(id => request<Experiment[]>("/experiments?id=" + encodeURIComponent(id))))).flat();
      const merge = (rows: Experiment[]) => rows.map(row => updated.find(item => item.id === row.id) || row);
      history.update(merge);
      heads.update(merge);
    } catch {
      history.refresh(); heads.refresh();
    } finally {
      inFlight.current = false;
      if (dirty.current.size) schedule();
    }
  };
  useAppEvents<{ experiment_id?: string }>("evals", props.projectId, event => {
    if (!event.topic.startsWith("eval.")) return;
    if (event.topic.startsWith("eval.training.")) { improvements.refresh(); return; }
    dirty.current.add(event.topic === "eval.experiment.created" ? "*" : event.data?.experiment_id || "*");
    schedule();
  });
  useAppEvents<LiveVoiceCall>("environments", props.projectId, event => {
    if (!event.topic.startsWith("environment.voice_call.")) return;
    const call = event.data;
    if (!call?.run_id || !call.call_id) return;
    if (detail?.runs?.some(run => run.environment_run_id === call.run_id)) {
      setLiveVoiceCalls(previous => ({ ...previous, [call.run_id]: call }));
    }
  });
  useEffect(() => { setLiveVoiceCalls({}); }, [selectedExperiment]);
  const created = (experiment: Experiment) => {
    setQuickRun(false);
    setPlanRun(null);
    changeTab("evals");
    setSuiteID(experiment.suite_id);
    setChosenRun(experiment.id);
    load();
  };
  const savedEval = (suite: Suite) => { selectSuite(suite.id); load(); };
  const resources = [
    ["Catalog", options], ["Evals", definitions], ["Latest results", heads],
    ["Run history", history], ["Run details", current], ["Training", improvements],
  ] as const;
  const waiting = tab === "evals" ? !definitions.data : tab === "improve" ? !improvements.data : !history.data;
  const historyNotice = history.error && !history.data ? "Run history unavailable" :
    !history.data ? "Loading run history…" : current.error && !detail ? "Run details unavailable" : "";
  const controls = <div className="ev-controls">
    {tab === "runs" && <>
      <input type="search" className="ev-field" aria-label="Search runs" placeholder="Search runs by name" value={query} onChange={event => setQuery(event.target.value)} />
      <select className="ev-field" aria-label="Filter by eval" value={filter} onChange={event => { setFilter(event.target.value); setPage(0); }}>
        <option value="">All evals</option>
        {suites.map(suite => <option key={suite.id} value={suite.id}>{suite.name}</option>)}
      </select>
    </>}
    <span className="ev-muted">{tab === "evals" ? "Eval history" : "Run history"} · Page {page + 1}</span>
    <button className="ev-button" disabled={!page} onClick={() => setPage(page - 1)}>Previous</button>
    <button className="ev-button" disabled={(history.data?.length || 0) <= pageSize} onClick={() => setPage(page + 1)}>Next</button>
  </div>;
  const canRetry = !!detail?.runs?.some(item => item.id === inspectID) && !detail.summary?.cancelled && !detail.summary?.cancelling;
  return <Actions.Provider value={{refresh, canRetry, historyNotice}}><div className="ev-shell">
    <style>{styles}</style>
    <div className="ev-page">
      <header className="ev-toolbar">
        <div><h1 className="ev-title">Evals</h1><nav className="ev-tabs"><button type="button" onClick={() => changeTab("evals")} className="ev-tab" data-active={tab === "evals"}>Evals</button><button type="button" onClick={() => changeTab("runs")} className="ev-tab" data-active={tab === "runs"}>All runs</button><button type="button" onClick={() => changeTab("improve")} className="ev-tab" data-active={tab === "improve"}>Training</button></nav></div>
        <div className="ev-actions"><button type="button" onClick={() => setQuickRun(true)} className="ev-button">Test an agent</button><button type="button" onClick={() => setPlanEditor(true)} className="ev-primary">New eval</button></div>
      </header>
      {resources.map(([label, resource]) => resource.error && <div key={label} role="alert" className="ev-error">
        <span>{label} · {resource.error}</span><button className="ev-button" onClick={resource.refresh}>Retry</button>
      </div>)}
      {tab !== "improve" && (tab === "runs" || page > 0 || (history.data?.length || 0) > pageSize) && controls}
      {waiting ? <div role="status">{(tab === "evals" ? definitions.error : tab === "improve" ? improvements.error : history.error) ? "Data unavailable" : "Loading…"}</div> : tab === "improve"
        ? <ImproveView items={improvements.data || []} suites={suites} selected={improvementID} onSelect={setImprovementID} onNew={() => setImproveBuilder(true)} onChanged={() => { improvements.refresh(); definitions.refresh(); }} onOpenRun={openRun} />
        : tab === "evals"
        ? <EvalsView heads={heads.data || []} suites={suites} experiments={experiments} selectedSuite={selectedSuite} selectedExperiment={selectedExperiment} detail={detail} catalog={catalog} liveVoiceCalls={liveVoiceCalls} onSelectSuite={selectSuite} onSelectExperiment={setChosenRun} onNew={() => setPlanEditor(true)} onEdit={setPlanEditor} onScenario={(suite, item) => setScenarioEditor({ suite, item })} onRun={(suite) => setPlanRun(suite.id)} onInspect={inspect} />
        : <RunsView experiments={experiments} selected={selectedExperiment} detail={detail} liveVoiceCalls={liveVoiceCalls} onSelect={setChosenRun} onInspect={inspect} onQuickRun={() => setQuickRun(true)} />}
    </div>
    {quickRun && <QuickRunBuilder catalog={catalog} onClose={() => setQuickRun(false)} onCreated={created} />}
    {planRun !== null && <PlanRunBuilder initialSuiteID={planRun} suites={suites} catalog={catalog} onClose={() => setPlanRun(null)} onCreated={created} />}
    {planEditor && <PlanEditor initial={planEditor === true ? undefined : planEditor} catalog={catalog} onClose={() => setPlanEditor(null)} onSaved={savedEval} />}
    {improveBuilder && <ImproveBuilder suites={suites} catalog={catalog} onClose={() => setImproveBuilder(false)} onStarted={(item) => { setImproveBuilder(false); setImprovementID(item.id); improvements.refresh(); }} />}
    {scenarioEditor && <ScenarioEditor suite={scenarioEditor.suite} initial={scenarioEditor.item} catalog={catalog} onClose={() => setScenarioEditor(null)} onSaved={load} />}
    {inspectID && (inspector.data
      ? <RunInspector key={inspectID} run={inspector.data} onClose={() => setInspectID("")} />
      : <Drawer title="Run details" onClose={() => setInspectID("")} footer={null}>
          {inspector.error ? <div role="alert">{inspector.error} <button className="ev-button" onClick={inspector.refresh}>Retry</button></div> : "Loading evidence…"}
        </Drawer>)}
  </div></Actions.Provider>;
}
