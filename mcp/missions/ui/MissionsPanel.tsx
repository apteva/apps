import { RecoverySwitch, PeriodSettings, PeriodEditor, PeriodSummary, type Recurring, type Usage, Changes, Health, ObjectiveEditor, Reviews, type Ledger, type Link, type Objective, type Plan, type Policy } from "./Oversight";
import { DraftReview, type Draft } from "./DraftReview";
import { type JSX, useCallback, useEffect, useMemo, useState } from "react";

interface HostProps {
  appName: string;
  installId: number;
  projectId: string;
  eventRevision?: number;
}

interface Mission extends Plan {
  id: number;
  title: string;
  outcome: string;
  status: string;
  waiting_reason?: string;
  lead_agent_id: number;
  judge_agent_id: number;
  budget_usd: number;
  deadline_at?: string;
  max_agents?: number;
  approvals: string[];
  keep_team: boolean;
  spent_usd: number;
  spend_known: boolean;
  spend_unpriced?: boolean;
  last_activity_at?: string;
  report?: string;
  label: string;
  percent: number;
  budget?: Budget;
  created_at: string;
  finished_at?: string;
}

interface Budget {
 recurring?:Usage;
  budget_tokens: number;
  tokens_used: number;
  tokens_cached: number;
  budget_usd: number;
  spent_usd: number;
  spend_known: boolean;
  used_percent: number;
  measured: boolean;
  over: boolean;
  hard_stop: boolean;
  pace_amount: number;
  pace_unit?: string;
  pace_window?: string;
  pace_used: number;
  pace_over: boolean;
  projected_tokens?: number;
  projected_usd?: number;
  line: string;
}

interface Evidence {
  id: number;
  agent_id?: number;
  body: string;
  created_at: string;
}

interface Check {
  id: number;
  position: number;
  statement: string;
  weight: number;
  percent: number;
  reason?: string;
  judged_by?: number;
  judged_by_operator?: boolean;
  evidence: Evidence[];
}

interface Member {
  id: number;
  name: string;
  status: string;
  role: string;
  created_by?: number;
  paused?: boolean;
  missing?: boolean;
  tokens?: number;
  cost_usd?: number;
}

interface MissionEvent {
  id: number;
  kind: string;
  agent_id?: number;
  body?: string;
  percent: number;
  spent_usd: number;
  created_at: string;
}

interface Bundle extends Ledger {
  mission: Mission;
  checks: Check[];
  team: Member[];
  events: MissionEvent[];
  team_error?: string;
}

interface Agent {
  id: number;
  name: string;
  status: string;
}

const statusTone: Record<string, string> = {
  running: "border-accent/30 bg-accent/10 text-accent",
  waiting: "border-warn/30 bg-warn/10 text-warn",
  paused: "border-border bg-bg-input text-text-muted",
  done: "border-green/30 bg-green/10 text-green",
  failed: "border-error/30 bg-error/10 text-error",
  cancelled: "border-border bg-bg-input text-text-dim",
};

const statusLabel: Record<string, string> = {
  running: "Running",
  waiting: "Waiting for you",
  paused: "Paused",
  done: "Done",
  failed: "Stopped",
  cancelled: "Cancelled",
};

const waitingText: Record<string, string> = {
  operator: "Review the previous request in history before resuming. Use a connected app for clarification.",
  budget: "The budget is used up.",
 recurring_budget: "Recurring budget reached. Check the current window before resuming.",
  deadline: "The time limit has passed.",
  stalled: "The team stopped making progress.",
  "team size": "The team is larger than the mission allows.",
};

function api(props: HostProps, path: string): string {
  const query = new URLSearchParams({ install_id: String(props.installId), project_id: props.projectId });
  return `/api/apps/${encodeURIComponent(props.appName || "missions")}${path}?${query}`;
}

async function request<T>(url: string, body?: unknown): Promise<T> {
  const response = await fetch(url, {
    method: body === undefined ? "GET" : "POST",
    credentials: "same-origin",
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await response.text();
  let data: any = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = null;
  }
  if (!response.ok) {
    throw new Error((data && data.error) || text.trim() || `Request failed (${response.status})`);
  }
  return data as T;
}

function money(value: number): string {
  return `$${value.toFixed(2)}`;
}

function tokens(value: number): string {
  if (value >= 1_000_000) return `${(value / 1_000_000).toFixed(1).replace(/\.0$/, "")}M`;
  if (value >= 10_000) return `${Math.floor(value / 1000)}k`;
  return String(Math.round(value));
}

function paceAmount(budget: Budget, value: number): string {
  return budget.pace_unit === "usd" ? money(value) : `${tokens(value)} tokens`;
}

function when(value?: string): string {
  if (!value) return "";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

function Bar({ value, tone }: { value: number; tone?: string }) {
  const width = Math.max(0, Math.min(100, value));
  return (
    <div className="h-2 w-full overflow-hidden rounded bg-bg-input">
      <div className={`h-full rounded ${tone || "bg-accent"}`} style={{ width: `${width}%` }} />
    </div>
  );
}

function StatusPill({ status }: { status: string }) {
  return (
    <span className={`rounded border px-2 py-0.5 text-xs font-medium ${statusTone[status] || statusTone.paused}`}>
      {statusLabel[status] || status}
    </span>
  );
}

function budgetPercent(mission: Mission): number | null {
  if (mission.budget?.measured) return mission.budget.used_percent;
  if (!mission.spend_known || mission.budget_usd <= 0) return null;
  return Math.round((mission.spent_usd / mission.budget_usd) * 100);
}

// BudgetBar shows how much of the budget is used, with a mark for how far
// the mission is done: spend ahead of the mark is spend ahead of progress.
function BudgetBar({ used, done }: { used: number; done?: number }) {
  const width = Math.max(0, Math.min(100, used));
  return (
    <div className="relative h-2 w-full rounded bg-bg-input">
      <div className={`h-full rounded ${used >= 100 ? "bg-warn" : "bg-accent"}`} style={{ width: `${width}%` }} />
      {done !== undefined && <div className="absolute -top-1 h-4 w-0.5 bg-green" style={{ left: `${Math.max(0, Math.min(100, done))}%` }} title="Percent done" />}
    </div>
  );
}

function UsageLine({ mission }: { mission: Mission }) {
  const budget = mission.budget;
  if (!budget) return <SpendLine mission={mission} />;
  const parts: string[] = [];
  if (budget.budget_tokens > 0) parts.push(`${tokens(budget.tokens_used)} of ${tokens(budget.budget_tokens)} tokens`);
  else if (budget.tokens_used > 0) parts.push(`${tokens(budget.tokens_used)} tokens`);
  if (budget.spend_known && budget.budget_usd > 0) parts.push(`${money(budget.spent_usd)} of ${money(budget.budget_usd)}`);
  else if (budget.spend_known && budget.spent_usd > 0) parts.push(money(budget.spent_usd));
  if (parts.length === 0) return <span className="text-text-dim">No usage recorded yet</span>;
  return <span>{parts.join(", ")}</span>;
}

function SpendLine({ mission }: { mission: Mission }) {
  if (!mission.spend_known) {
    if (!mission.spend_unpriced) return <span className="text-text-dim">No spend recorded yet</span>;
    return (
      <span className="text-warn">
        {mission.budget_usd > 0 ? "Spend not measured: the model reports no cost, so the budget cannot be enforced" : "Spend not measured: the model reports no cost"}
      </span>
    );
  }
  const used = budgetPercent(mission);
  if (used === null) return <span>{money(mission.spent_usd)} spent, no lifetime budget set</span>;
  return (
    <span>
      {money(mission.spent_usd)} of {money(mission.budget_usd)} ({used}% of budget){mission.spend_unpriced ? ", some calls unpriced" : ""}
    </span>
  );
}

function MissionRow({ mission, onOpen }: { mission: Mission; onOpen: () => void }) {
  const used = budgetPercent(mission);
  return (
    <button type="button" onClick={onOpen} className="w-full rounded border border-border bg-bg-card p-4 text-left hover:bg-bg-hover">
      <div className="flex items-center gap-3">
        <div className="min-w-0 flex-1">
          <div className="truncate text-sm font-semibold text-text">{mission.title}</div>
          <div className="mt-0.5 truncate text-xs text-text-dim">{mission.outcome}</div>
        </div>
        <StatusPill status={mission.status} />
      </div>
      <div className="mt-3 grid grid-cols-2 gap-4">
        {mission.mode==="continuous" ? <Health m={mission}/> : <div>
          <div className="mb-1 flex justify-between text-xs text-text-muted">
            <span>Done</span>
            <span>{mission.percent}%</span>
          </div>
          <Bar value={mission.percent} tone="bg-green" />
        </div>}
        <div>
          <div className="mb-1 flex justify-between text-xs text-text-muted">
            <span>{mission.budget?.over ? "Over budget" : used === null ? "Usage" : "Budget used"}</span>
            <span>{used === null ? (mission.budget && mission.budget.tokens_used > 0 ? `${tokens(mission.budget.tokens_used)} tokens` : "no usage yet") : `${used}%`}</span>
          </div>
          <PeriodSummary cap={mission.recurring_budget} usage={mission.budget?.recurring}/>
          {used !== null && <BudgetBar used={used} done={mission.mode==="continuous" ? undefined : mission.percent} />}
        </div>
      </div>
    </button>
  );
}

function NewMission({ props, draft, link, onCreated, onCancel }: { props: HostProps; draft?: Draft; link?: Link; onCreated: (id?: number) => void; onCancel: () => void }) {
  const [agents, setAgents] = useState<Agent[]>([]);
  const parent = link?.parent_mission_id ?? draft?.parent_mission_id;
  const predecessor = link?.predecessor_mission_id ?? draft?.predecessor_mission_id;
  const [ongoing, setOngoing] = useState(draft?.mode === "continuous");
  const [items,set] = useState<Objective[]>(draft?.objectives || [{statement:""}]);
  const [cap,update] = useState<Recurring|undefined>(draft?.recurring_budget);
  const [policy,setPolicy] = useState<Policy>(draft?.review_policy || {});
  const [interval,setInterval] = useState(draft?.max_interval_minutes || 0);
  const [outcome, setOutcome] = useState(draft?.outcome ?? "");
  const [checks, setChecks] = useState<string[]>(draft?.checks?.map(c => c.statement) ?? ["", ""]);
  const [lead, setLead] = useState(draft?.lead_agent_id ?? 0);
  const [judge, setJudge] = useState(draft && draft.judge_agent_id !== draft.lead_agent_id ? draft.judge_agent_id : 0);
  const [budget, setBudget] = useState(String(draft?.budget_usd || ""));
  const [budgetTokens, setBudgetTokens] = useState(draft?.budget.budget_tokens ? String(draft.budget.budget_tokens / 1_000_000) : "");
  const [paceAmount, setPaceAmount] = useState(draft?.budget.pace_amount ? String(draft.budget.pace_amount / (draft.budget.pace_unit === "tokens" ? 1_000_000 : 1)) : "");
  const [paceUnit, setPaceUnit] = useState(draft?.budget.pace_unit || "tokens");
  const [paceWindow, setPaceWindow] = useState(draft?.budget.pace_window || "hour");
  const tokenTotal = Math.round(Number(budgetTokens) * 1_000_000);
  const hasBudget = Number(budget) > 0 || tokenTotal > 0;
  const [hardStop, setHardStop] = useState(draft?.budget.hard_stop ?? false);
  const [hours, setHours] = useState(String(draft?.hours ?? ""));
  const [maxAgents, setMaxAgents] = useState(String(draft?.max_agents ?? ""));
  const [approvals, setApprovals] = useState(draft?.approvals.join("\n") ?? "");
  const [keepTeam, setKeepTeam] = useState(draft?.keep_team ?? true);
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    request<{ agents: Agent[] }>(api(props, "/agents"))
      .then((data) => setAgents(data.agents || []))
      .catch((reason) => setError(reason instanceof Error ? reason.message : String(reason)));
  }, [props.installId, props.projectId]);

  const submit = async (saveDraft: boolean) => {
    setSaving(true);
    setError("");
    try {
      if ([budget, budgetTokens, paceAmount].some(value => !Number.isFinite(Number(value)) || Number(value) < 0) ||
          (Number(budgetTokens) > 0 && tokenTotal < 1)) {
        throw new Error("Enter valid budget amounts or leave them blank.");
      }
      const data = await request<{ mission: Mission }>(api(props, "/missions"), {
        status: saveDraft ? "draft" : "running",
        mission_id: draft?.id,
        draft_revision: draft?.draft_revision,
        title: draft?.title === draft?.outcome ? undefined : draft?.title,
        outcome,
        parent_mission_id: parent, predecessor_mission_id: predecessor,
        mode: ongoing ? "continuous" : "finite",
        objectives: ongoing ? items : undefined,
        recurring_budget:cap,
        review_policy: ongoing ? policy : undefined,
        max_interval_minutes: ongoing ? interval : undefined,
        checks: ongoing ? undefined : checks.map((statement, i) => ({ statement, weight: draft?.checks?.[i]?.weight ?? 1 })).filter(c => c.statement.trim()),
        lead_agent_id: lead,
        judge_agent_id: judge || lead,
        budget_usd: Number(budget) || 0,
        budget_tokens: tokenTotal,
        pace_amount: paceUnit === "tokens" ? Math.round((Number(paceAmount) || 0) * 1_000_000) : Number(paceAmount) || 0,
        pace_unit: paceUnit,
        pace_window: paceWindow,
        hard_stop: hasBudget && hardStop,
        hours: Number(hours) || 0,
        max_agents: Number(maxAgents) || 0,
        approvals: approvals.split("\n").map((line) => line.trim()).filter(Boolean),
        keep_team: keepTeam,
      });
      onCreated(saveDraft ? undefined : data.mission.id);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setSaving(false);
    }
  };

  const field = "w-full rounded border border-border bg-bg-input px-3 py-2 text-sm text-text";
  const label = "mb-1 block text-xs font-medium text-text-muted";
  return (
    <div className="mx-auto w-full max-w-2xl space-y-4 p-6">
      <h2 className="text-lg font-semibold text-text">{draft ? `Edit mission #${draft.id}` : "New mission"}</h2>
      {error && <div className="rounded border border-error/30 bg-error/10 p-3 text-xs text-error">{error}</div>}
      <div>
        {!!parent && <p>Initiative for mission #{parent}</p>}
        {!!predecessor && <p>Follow-up to mission #{predecessor}</p>}
        {!parent && <select className={field+" mb-3"} value={ongoing?"continuous":"finite"} onChange={e=>setOngoing(e.target.value==="continuous")}>
          <option value="finite">Finite · deliver an outcome</option>
          <option value="continuous">Continuous · maintain an outcome</option>
        </select>}
        <label className={label}>Outcome</label>
        <textarea className={field} rows={3} value={outcome} onChange={(event) => setOutcome(event.target.value)} placeholder={ongoing?"What should the lead maintain?":"What should be true at the end?"} />
      </div>
      {ongoing ? <ObjectiveEditor sourcesURL={api(props,"/review-sources")} {...{items,set,interval,setInterval,policy,setPolicy}}/> : <div>
        <label className={label}>Done when</label>
        <div className="space-y-2">
          {checks.map((value, index) => (
            <input
              key={index}
              className={field}
              value={value}
              placeholder={`Check ${index + 1}`}
              onChange={(event) => setChecks(checks.map((line, at) => (at === index ? event.target.value : line)))}
            />
          ))}
        </div>
        {checks.length < 8 && (
          <button type="button" className="mt-2 text-xs text-accent" onClick={() => setChecks([...checks, ""])}>
            Add a check
          </button>
        )}
      </div>}
      <div className="grid grid-cols-2 gap-4">
        <div>
          <label className={label}>Lead</label>
          <select className={field} value={lead} onChange={(event) => setLead(Number(event.target.value))}>
            <option value={0}>Create Manager at launch</option>
            {agents.map((agent) => (
              <option key={agent.id} value={agent.id}>
                {agent.name} ({agent.status})
              </option>
            ))}
          </select>
          <p className="mt-1 text-xs text-text-dim">To build a team, the lead must be allowed to create and manage agents.</p>
        </div>
        <div>
          <label className={label}>Judge</label>
          <select className={field} value={judge} onChange={(event) => setJudge(Number(event.target.value))}>
            <option value={0}>Same as the lead</option>
            {agents.map((agent) => (
              <option key={agent.id} value={agent.id}>
                {agent.name}
              </option>
            ))}
          </select>
          <p className="mt-1 text-xs text-text-dim">{ongoing?"A separate reviewer must verify each assessment.":"Only the judge’s percentages count."}</p>
        </div>
      </div>
      <div>
        <div className="grid grid-cols-3 gap-4">
          <div>
            <label className={label}>Budget (million tokens)</label>
            <input className={field} inputMode="decimal" value={budgetTokens} onChange={(event) => setBudgetTokens(event.target.value)} placeholder="None" />
          </div>
          <div>
            <label className={label}>Budget (USD)</label>
            <input className={field} inputMode="decimal" value={budget} onChange={(event) => setBudget(event.target.value)} placeholder="None" />
          </div>
          <div>
            <label className={label}>Pace</label>
            <div className="flex gap-1">
              <input className={field} inputMode="decimal" value={paceAmount} onChange={(event) => setPaceAmount(event.target.value)} placeholder="None" />
              <select className={field} value={paceUnit} onChange={(event) => setPaceUnit(event.target.value)}>
                <option value="tokens">M tokens</option>
                <option value="usd">USD</option>
              </select>
              <select className={field} value={paceWindow} onChange={(event) => setPaceWindow(event.target.value)}>
                <option value="hour">per hour</option>
                <option value="day">per day</option>
              </select>
            </div>
          </div>
        </div>
        <p className="mt-1 text-xs text-text-dim">
          Budgets and pacing are optional. Leave blank to track usage only. Dollar costs depend on the model. Calls can exceed the limit before usage is reported.
        </p>
        <label className="mt-2 flex items-center gap-2 text-sm text-text">
          <input type="checkbox" checked={hasBudget && hardStop} disabled={!hasBudget} onChange={(event) => setHardStop(event.target.checked)} />
          Wait for approval when measured usage reaches a budget
        </label>
      </div>
      <div className="grid grid-cols-2 gap-4">
        <div>
          <label className={label}>Time limit (hours)</label>
          <input className={field} inputMode="decimal" value={hours} onChange={(event) => setHours(event.target.value)} placeholder="No limit" />
        </div>
        <div>
          <label className={label}>Maximum new specialists</label>
          <input className={field} inputMode="numeric" value={maxAgents} onChange={(event) => setMaxAgents(event.target.value)} placeholder="No limit" />
        </div>
      </div>
      <div>
        <PeriodEditor {...{cap,update}}/>
        <label className={label}>Ask me before (one per line)</label>
        <textarea className={field} rows={2} value={approvals} onChange={(event) => setApprovals(event.target.value)} placeholder="Sending email to customers" />
      </div>
      <label className="flex items-center gap-2 text-sm text-text">
        <input type="checkbox" checked={keepTeam} onChange={(event) => setKeepTeam(event.target.checked)} />
        Keep the team's agents after the mission ends
      </label>
      <p className="text-xs text-text-dim">{ongoing?"Set objectives and a specialist limit. Time limits are optional.":"Drafts need a check, a time limit and a specialist limit."} Saving starts no work.</p>
      <div className="flex flex-wrap gap-2">
        <button type="button" disabled={saving || !outcome.trim()} onClick={() => submit(true)} className="rounded bg-accent px-4 py-2 text-sm font-medium text-bg disabled:opacity-50">
          Save draft
        </button>
        {!draft && !!lead && <button type="button" disabled={saving || !outcome.trim()} onClick={() => submit(false)} className="rounded border border-border px-4 py-2 text-sm text-text">
          Start mission
        </button>}
        <button type="button" onClick={onCancel} className="rounded border border-border px-4 py-2 text-sm text-text-muted hover:bg-bg-hover">
          Cancel
        </button>
      </div>
    </div>
  );
}

function TeamTree({ team }: { team: Member[] }) {
  const ids = new Set(team.map((member) => member.id));
  const children = (parent: number) => team.filter((member) => member.created_by === parent && member.id !== parent);
  const roots = team.filter((member) => !member.created_by || !ids.has(member.created_by));
  const row = (member: Member, depth: number, seen: Set<number>): JSX.Element[] => {
    if (seen.has(member.id)) return [];
    seen.add(member.id);
    const state = member.missing ? "not found" : member.paused ? "paused" : member.status;
    return [
      <div key={member.id} className="flex items-center gap-2 py-1.5 text-sm" style={{ paddingLeft: depth * 20 }}>
        <span className={`h-2 w-2 shrink-0 rounded-full ${state === "running" ? "bg-green" : "bg-text-dim"}`} />
        <span className="min-w-0 flex-1 truncate text-text">{member.name}</span>
        <span className="w-24 text-right text-xs text-text-dim">{member.tokens ? `${tokens(member.tokens)} tokens` : ""}</span>
        <span className="text-xs text-text-dim">{member.role}</span>
        <span className="w-20 text-right text-xs text-text-muted">{state}</span>
      </div>,
      ...children(member.id).flatMap((child) => row(child, depth + 1, seen)),
    ];
  };
  const seen = new Set<number>();
  return <div>{roots.flatMap((member) => row(member, 0, seen))}</div>;
}

function History({ events }: { events: MissionEvent[] }) {
  const points = useMemo(() => [...events].reverse(), [events]);
  if (points.length < 2) return null;
  const maxSpend = Math.max(...points.map((point) => point.spent_usd), 0.01);
  const width = 320;
  const height = 64;
  const line = (value: (point: MissionEvent) => number) =>
    points.map((point, index) => `${(index / (points.length - 1)) * width},${height - value(point) * height}`).join(" ");
  return (
    <div>
      <svg viewBox={`0 0 ${width} ${height}`} className="h-16 w-full" preserveAspectRatio="none">
        <polyline points={line((point) => point.percent / 100)} fill="none" stroke="var(--color-green, currentColor)" strokeWidth="2" vectorEffect="non-scaling-stroke" />
        <polyline points={line((point) => point.spent_usd / maxSpend)} fill="none" stroke="var(--color-accent, currentColor)" strokeWidth="2" strokeDasharray="4 3" vectorEffect="non-scaling-stroke" />
      </svg>
      <div className="mt-1 flex gap-4 text-xs text-text-dim">
        <span>Solid: percent done</span>
        <span>Dashed: spend</span>
      </div>
    </div>
  );
}

function Detail({ props, id, onBack, follow }: { follow: (link:Link)=>void; props: HostProps; id: number; onBack: () => void }) {
  const [bundle, setBundle] = useState<Bundle | null>(null);
  const [error, setError] = useState("");
  const [budget, setBudget] = useState("");
  const [busy, setBusy] = useState(false);
  const [overrule, setOverrule] = useState<{ check: number; percent: string; reason: string } | null>(null);

  const load = useCallback(async () => {
    try {
      setBundle(await request<Bundle>(api(props, `/missions/${id}`)));
      setError("");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    }
  }, [props.installId, props.projectId, id]);

  useEffect(() => {
    load();
    const timer = setInterval(load, 10000);
    return () => clearInterval(timer);
  }, [load, props.eventRevision]);

  const act = async (action: string, body?: Record<string, unknown>) => {
    setBusy(true);
    try {
      setBundle(await request<Bundle>(api(props, `/missions/${id}/${action}`), {...(body ?? {}),round:bundle?.mission.round}));
      setError("");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setBusy(false);
    }
  };

  if (!bundle) {
    return <div className="p-6 text-sm text-text-dim">{error || "Loading mission"}</div>;
  }
  const { mission, checks, team, events } = bundle;
  const isOpen = ["running", "paused", "waiting"].includes(mission.status);
  const button = "rounded border border-border px-3 py-1.5 text-xs text-text hover:bg-bg-hover disabled:opacity-50";
  const periodHeld = mission.budget?.recurring?.hard_stop && mission.budget.recurring.over;
  const budgetHeld = periodHeld || (mission.budget?.hard_stop && mission.budget.over);
  const expired = !!mission.deadline_at && Date.parse(mission.deadline_at) <= Date.now();
  const waitingMessage = periodHeld ? waitingText.recurring_budget
    : budgetHeld ? waitingText.budget
    : expired ? waitingText.deadline
    : ["budget", "recurring_budget", "deadline"].includes(mission.waiting_reason || "")
      ? "Limits updated. Resume when ready."
      : waitingText[mission.waiting_reason || ""] || "The mission is waiting for you.";
  const inTokens = (mission.budget?.budget_tokens || 0) > 0;
  const hasLimit = inTokens || mission.budget_usd > 0;
  const newTotal = inTokens ? Math.round(Number(budget) * 1_000_000) : Number(budget);
  const budgetControls = hasLimit && (
    <>
      {mission.budget?.over && (
        <>
          <input className="w-44 rounded border border-border bg-bg-input px-3 py-1.5 text-sm text-text" inputMode="decimal" value={budget} onChange={(event) => setBudget(event.target.value)} placeholder={inTokens ? "New total (M tokens)" : "New total (USD)"} />
          <button type="button" disabled={busy || !Number.isFinite(newTotal) || newTotal <= 0} className={button}
            onClick={() => act("limits", inTokens ? { budget_tokens: newTotal } : { budget_usd: newTotal }).then(() => setBudget(""))}>
            Set budget
          </button>
        </>
      )}
      {inTokens && (
        <button type="button" disabled={busy} className={button} onClick={() => act("limits", { budget_tokens: 0 }).then(() => setBudget(""))}>
          Remove token limit
        </button>
      )}
      {mission.budget_usd > 0 && (
        <button type="button" disabled={busy} className={button} onClick={() => act("limits", { budget_usd: 0 }).then(() => setBudget(""))}>
          Remove USD limit
        </button>
      )}
    </>
  );
  const card = "rounded border border-border bg-bg-card p-4";
  const heading = "mb-3 text-xs font-semibold uppercase tracking-wide text-text-muted";

  return (
    <div className="mx-auto w-full max-w-5xl space-y-4 p-6">
      <button type="button" onClick={onBack} className="text-xs text-text-muted hover:text-text">
        All missions
      </button>
      <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1">
          <h2 className="text-lg font-semibold text-text">{mission.title}</h2>
          <p className="mt-1 text-sm text-text-muted">{mission.outcome}</p>
        </div>
        <StatusPill status={mission.status} />
      </div>
      {error && <div className="rounded border border-error/30 bg-error/10 p-3 text-xs text-error">{error}</div>}

      {mission.status === "waiting" && (
        <div className="rounded border border-warn/30 bg-warn/10 p-4">
          <div className="text-sm font-medium text-warn">{waitingMessage}</div>
          <div className="mt-3 flex flex-wrap items-center gap-2">
            {budgetControls}
            {expired && (
              <button type="button" disabled={busy} className={button} onClick={() => act("limits", { add_hours: 2 })}>
                Add 2 hours
              </button>
            )}
            <button type="button" disabled={busy || budgetHeld || expired} className={button} onClick={() => act("resume")}>
              Resume
            </button>
          </div>
        </div>
      )}

      <div className={card}>
        <div className="grid grid-cols-2 gap-6">
          {mission.mode==="continuous" ? <Health m={mission}/> : <div>
            <div className="mb-1 flex items-baseline justify-between">
              <span className="text-xs text-text-muted">Done</span>
              <span className="text-lg font-semibold text-text">{mission.percent}%</span>
            </div>
            <Bar value={mission.percent} tone="bg-green" />
          </div>}
          <div>
            <div className="mb-1 flex items-baseline justify-between">
              <span className="text-xs text-text-muted">{mission.budget?.over ? "Over budget" : hasLimit || mission.recurring_budget ? "Budget" : "Usage · No limit"}</span>
              <span className="text-sm text-text">
                <UsageLine mission={mission} />
              </span>
            </div>
            <PeriodSummary cap={mission.recurring_budget} usage={mission.budget?.recurring}/>
            {isOpen && <PeriodSettings key={JSON.stringify(mission.recurring_budget)} m={mission} busy={busy} save={cap=>act("limits",{recurring_budget:cap})}/>}
            {hasLimit && <BudgetBar used={budgetPercent(mission) ?? 0} done={mission.mode==="continuous" ? undefined : mission.percent} />}
            {mission.budget && mission.budget.pace_amount > 0 && (
              <div className={`mt-1 text-xs ${mission.budget.pace_over ? "text-warn" : "text-text-dim"}`}>
                {mission.budget.pace_window === "day" ? "Today" : "This hour"}: {paceAmount(mission.budget, mission.budget.pace_used)} of {paceAmount(mission.budget, mission.budget.pace_amount)}
              </div>
            )}
            {mission.budget && (mission.budget.projected_tokens || 0) > 0 && isOpen && (
              <div className="mt-1 text-xs text-text-dim">
                At this rate: about {tokens(mission.budget.projected_tokens || 0)} tokens{mission.budget.projected_usd ? `, ${money(mission.budget.projected_usd)}` : ""} by the end
              </div>
            )}
          </div>
        </div>
        <div className="mt-4">
          {mission.mode!=="continuous" && <History events={events} />}
          {bundle.related?.map(r=><p key={r.id} className="mb-1 text-xs text-text-dim">Linked mission #{r.id} · {r.status}</p>)}
          {isOpen && mission.mode === "continuous" && (
            <div className="mb-3">
              <RecoverySwitch policy={mission.review_policy} disabled={busy}
                onChange={(auto_recovery) => act("recovery", { auto_recovery })} />
            </div>
          )}
          <Changes sourcesURL={api(props,"/review-sources")} key={String(mission.agreement_revision) + ":" + String(mission.review_policy?.auto_recovery)} m={mission} checks={checks} history={bundle.history} follow={follow} reload={load} post={(path,body)=>request(api(props,`/missions/${id}/${path}`),body)}/>
        </div>
        <div className="mt-3 flex flex-wrap gap-x-6 gap-y-1 text-xs text-text-dim">
          <span>Team label: {mission.label}</span>
          {mission.deadline_at && <span>Time limit: {when(mission.deadline_at)}</span>}
          {mission.max_agents ? <span>Largest team: {mission.max_agents}</span> : null}
          {mission.last_activity_at && <span>Last activity: {when(mission.last_activity_at)}</span>}
        </div>
        {isOpen && (
          <div className="mt-4 flex flex-wrap gap-2">
            {mission.status === "running" && (
              <button type="button" disabled={busy} className={button} onClick={() => act("pause")}>
                Pause
              </button>
            )}
            {mission.status === "paused" && (
              <button type="button" disabled={busy || budgetHeld || expired} className={button} onClick={() => act("resume")}>
                Resume
              </button>
            )}
            {mission.status !== "waiting" && budgetControls}
            {mission.status === "paused" && expired && (
              <button type="button" disabled={busy} className={button} onClick={() => act("limits", { add_hours: 2 })}>Add 2 hours</button>
            )}
            <button type="button" disabled={busy} className={button} onClick={() => window.confirm("Stop this mission? The team will be asked to stop.") && act("stop")}>
              Stop
            </button>
            <button type="button" disabled={busy} className={button} onClick={() => window.confirm("Cancel this mission?") && act("cancel")}>
              Cancel
            </button>
          </div>
        )}
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <div className={card}>
          {bundle.subscription_pending && <p className="text-warn">Business event connection pending. Scheduled reviews continue while Missions retries.</p>}
          {mission.mode==="continuous" ? <Reviews m={mission} trends={bundle.trends} reviews={bundle.reviews}/> : <> <h3 className={heading}>Checks</h3>
          <div className="space-y-4">
            {checks.map((check) => (
              <div key={check.id}>
                <div className="flex items-baseline gap-2">
                  <span className="min-w-0 flex-1 text-sm text-text">
                    {check.position}. {check.statement}
                  </span>
                  <span className="text-sm font-semibold text-text">{check.percent}%</span>
                </div>
                <div className="mt-1">
                  <Bar value={check.percent} tone="bg-green" />
                </div>
                {check.reason && (
                  <p className="mt-1 text-xs text-text-muted">
                    {check.judged_by_operator ? "You" : "Judge"}: {check.reason}
                  </p>
                )}
                {check.evidence.map((item) => (
                  <p key={item.id} className="mt-1 border-l border-border pl-2 text-xs text-text-dim">
                    {item.body}
                  </p>
                ))}
                {isOpen &&
                  (overrule && overrule.check === check.position ? (
                    <div className="mt-2 flex flex-wrap gap-2">
                      <input className="w-20 rounded border border-border bg-bg-input px-2 py-1 text-xs text-text" inputMode="numeric" value={overrule.percent} placeholder="%" onChange={(event) => setOverrule({ ...overrule, percent: event.target.value })} />
                      <input className="min-w-0 flex-1 rounded border border-border bg-bg-input px-2 py-1 text-xs text-text" value={overrule.reason} placeholder="Reason" onChange={(event) => setOverrule({ ...overrule, reason: event.target.value })} />
                      <button
                        type="button"
                        disabled={busy || overrule.percent === "" || !overrule.reason.trim()}
                        className={button}
                        onClick={() => act("verdict", { round: mission.round, check: check.position, percent: Number(overrule.percent), reason: overrule.reason }).then(() => setOverrule(null))}
                      >
                        Save
                      </button>
                      <button type="button" className={button} onClick={() => setOverrule(null)}>
                        Cancel
                      </button>
                    </div>
                  ) : (
                    <button type="button" className="mt-1 text-xs text-accent" onClick={() => setOverrule({ check: check.position, percent: String(check.percent), reason: "" })}>
                      Overrule
                    </button>
                  ))}
              </div>
            ))}
          </div></>}
        </div>

        <div className={card}>
          <h3 className={heading}>Team</h3>
          {bundle.team_error ? <p className="text-xs text-error">{bundle.team_error}</p> : <TeamTree team={team} />}
          {mission.approvals.length > 0 && (
            <>
              <h3 className={`${heading} mt-5`}>Asks you before</h3>
              <ul className="space-y-1 text-sm text-text-muted">
                {mission.approvals.map((line) => (
                  <li key={line}>{line}</li>
                ))}
              </ul>
            </>
          )}
        </div>
      </div>

      <div className={card}>
        <h3 className={heading}>Activity</h3>
        <div className="space-y-2">
          {events.map((event) => (
            <div key={event.id} className="flex gap-3 text-sm">
              <span className="w-28 shrink-0 text-xs text-text-dim">{when(event.created_at)}</span>
              <span className="w-20 shrink-0 text-xs font-medium text-text-muted">{event.kind}</span>
              <span className="min-w-0 flex-1 text-text">{event.body}</span>
            </div>
          ))}
        </div>
      </div>

      {mission.report && (
        <div className={card}>
          <h3 className={heading}>Report</h3>
          <pre className="whitespace-pre-wrap text-sm text-text">{mission.report}</pre>
        </div>
      )}
    </div>
  );
}

export default function MissionsPanel(props: HostProps) {
  return <ProjectMissions key={props.installId + ":" + props.projectId} {...props} />;
}

function ProjectMissions(props: HostProps) {
  const [missions, setMissions] = useState<(Mission | Draft)[] | null>(null);
  const drafts = (missions || []).filter((m): m is Draft => m.status === "draft");
  const launched = (missions || []).filter((m): m is Mission => m.status !== "draft");
  const [error, setError] = useState("");
  const [view, setView] = useState<{ kind: "list" } | { kind: "new"; draft?: Draft; link?:Link } | { kind: "detail"; id: number }>(() => {
    const id = Number(new URLSearchParams(window.location.search).get("mission"));
    return id > 0 && Number.isSafeInteger(id) ? { kind: "detail", id } : { kind: "list" };
  });

  const load = useCallback(async () => {
    try {
      const data = await request<{ missions: (Mission | Draft)[] }>(api(props, "/missions"));
      setMissions(data.missions || []);
      setError("");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    }
  }, [props.installId, props.projectId]);

  useEffect(() => {
    if (view.kind !== "list") return;
    load();
    const timer = setInterval(load, 15000);
    return () => clearInterval(timer);
  }, [load, view.kind, props.eventRevision]);

  if (view.kind === "new") {
    return (
      <div className="h-full overflow-y-auto bg-bg">
        <NewMission props={props} draft={view.draft} link={view.link} onCancel={() => setView({ kind: "list" })} onCreated={(id) => setView(id ? { kind: "detail", id } : { kind: "list" })} />
      </div>
    );
  }
  if (view.kind === "detail") {
    return (
      <div className="h-full overflow-y-auto bg-bg">
        <Detail follow={link=>setView({kind:"new",link})} props={props} id={view.id} onBack={() => setView({ kind: "list" })} />
      </div>
    );
  }
  const openMissions = launched.filter((mission) => ["running", "paused", "waiting"].includes(mission.status));
  const past = launched.filter((mission) => !openMissions.includes(mission));
  return (
    <div className="h-full overflow-y-auto bg-bg">
      <div className="mx-auto w-full max-w-5xl space-y-4 p-6">
        <div className="flex items-center gap-3">
          <div className="min-w-0 flex-1">
            <h2 className="text-lg font-semibold text-text">Missions</h2>
            <p className="text-xs text-text-dim">Review drafts, launch teams and track results.</p>
          </div>
          <button type="button" onClick={() => setView({ kind: "new" })} className="rounded bg-accent px-4 py-2 text-sm font-medium text-bg">
            New mission
          </button>
        </div>
        {error && <div className="rounded border border-error/30 bg-error/10 p-3 text-xs text-error">{error}</div>}
        <DraftReview key={props.installId + ":" + props.projectId} scope={props} onChange={load} drafts={drafts} onEdit={(draft) => setView({ kind: "new", draft })} />
        {missions === null && !error && <div className="p-6 text-sm text-text-dim">Loading missions</div>}
        {missions !== null && missions.length === 0 && (
          <div className="rounded border border-dashed border-border p-8 text-center text-sm text-text-dim">
            Create a draft here or ask Helper in Conversations. Review it before starting any agents.
          </div>
        )}
        {openMissions.length > 0 && (
          <div className="space-y-3">
            {openMissions.map((mission) => (
              <MissionRow key={mission.id} mission={mission} onOpen={() => setView({ kind: "detail", id: mission.id })} />
            ))}
          </div>
        )}
        {past.length > 0 && (
          <>
            <h3 className="pt-2 text-xs font-semibold uppercase tracking-wide text-text-muted">Finished</h3>
            <div className="space-y-3">
              {past.map((mission) => (
                <MissionRow key={mission.id} mission={mission} onOpen={() => setView({ kind: "detail", id: mission.id })} />
              ))}
            </div>
          </>
        )}
      </div>
    </div>
  );
}
