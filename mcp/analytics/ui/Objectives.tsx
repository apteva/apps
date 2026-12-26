// Objectives: how each goal is doing, the ones that need something first, and
// one form to create or change them.
import { useCallback, useEffect, useState } from "react";
import { Archive, Pencil, Plus, RefreshCw } from "lucide-react";
import { useAppEvents } from "./use-app-events";
import { useLiveRefresh } from "./use-live-refresh";
import { ALL_PROJECTS, formatObjectiveValue, objectiveProgressWidth } from "./dashboard-ui";
import { financialStateLabel } from "./FinancialRefresh";
import {
  dayIn, describeQuery, goalPace, goalPerMonth, goalQuery, goalState, goalUnit, historySummary, periodDays, periodName, quietText, sortGoals,
  type MetricInfo, type PeriodChoice, type Tone,
} from "./goal-ui";
import { analyticsRequest, Choice, Field, MetricFields, timezones, useLists } from "./Management";
import { button, ConfirmButton, Empty, errorText, input, primary, Problem, relTime } from "./parts";
import type { Objective, ObjectiveTarget, ProjectInfo, TargetPeriod, TargetProgress } from "./types";

const TEXT: Record<Tone, string> = { good: "text-success", warn: "text-warn", bad: "text-error", plain: "text-text-dim" };
const BAR: Record<Tone, string> = { good: "bg-success", warn: "bg-warn", bad: "bg-error", plain: "bg-accent" };
const icon = "w-8 h-8 inline-flex items-center justify-center border border-border rounded text-text-muted hover:text-text disabled:opacity-50";

export function StateLabel({ progress }: { progress?: Partial<TargetProgress> | null }) {
  const { label, tone } = goalState(progress);
  return <span className={`shrink-0 text-xs font-medium ${TEXT[tone]}`}>{label}</span>;
}

export const barTone = (progress?: Partial<TargetProgress> | null) => BAR[goalState(progress).tone];

interface Agent { id: number; name: string }

// useAgents names the project's agents; without the list, ids still work.
function useAgents(project: string): Agent[] {
  const [agents, setAgents] = useState<Agent[]>([]);
  useEffect(() => {
    let active = true;
    fetch(project === ALL_PROJECTS ? "/api/agents" : `/api/agents?project_id=${encodeURIComponent(project)}`, { credentials: "same-origin" })
      .then((r) => (r.ok ? r.json() : []))
      .then((rows) => { if (active && Array.isArray(rows)) setAgents(rows); })
      .catch(() => {});
    return () => { active = false; };
  }, [project]);
  return agents;
}

const PERIODS: Array<[PeriodChoice, string]> = [
  ["week", "Every week"], ["month", "Every month"], ["quarter", "Every quarter"], ["year", "Every year"],
  ["this_month", "This month only"], ["this_quarter", "This quarter only"], ["custom", "Custom dates"],
];
const REPEATS = ["week", "month", "quarter", "year"];

interface TargetDraft {
  key: number;
  saved?: ObjectiveTarget;
  name: string;
  value: string;
  unit: string;
  currency: string;
  direction: string;
  config: Record<string, any>;
  measured: boolean; // the measurement was chosen in this form
  period: PeriodChoice;
  first: string;
  last: string;
  dated: boolean; // the dates were changed in this form
  timezone: string;
}

let draftKey = 0;

function newTarget(config: Record<string, any> = { aggregation: "count" }): TargetDraft {
  const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  const days = periodDays("this_month", dayIn(Date.now(), timezone));
  return {
    key: ++draftKey, name: "", value: "", unit: "number", currency: "USD", direction: "at_least", config, measured: true,
    period: "month", first: days.first_day, last: days.last_day, dated: false, timezone,
  };
}

function savedTarget(t: ObjectiveTarget): TargetDraft {
  return {
    key: ++draftKey, saved: t, name: t.name, value: String(t.target_value), unit: t.unit, currency: t.currency || "", direction: t.direction,
    config: { ...t.query }, measured: false, period: t.repeat || "custom", dated: false, timezone: t.timezone || "UTC",
    first: dayIn(t.period_start, t.timezone), last: dayIn(t.period_end - 1, t.timezone),
  };
}

function targetUnit(t: TargetDraft, metrics: MetricInfo[]) {
  const implied = goalUnit(goalQuery(t.config), metrics);
  if (t.measured && implied.unit) return { ...implied, fixed: true };
  return { unit: t.unit, currency: t.unit === "money" ? t.currency : "", fixed: !!implied.unit };
}

function targetPeriod(t: TargetDraft): Record<string, unknown> {
  const saved = t.saved;
  const sameZone = saved?.timezone === t.timezone;
  if (REPEATS.includes(t.period)) {
    if (!saved) return { repeat: t.period };
    if (sameZone && saved.repeat) return { repeat: t.period, repeat_from: saved.repeat_from };
    return { repeat: t.period, first_day: dayIn(saved.repeat_from || saved.period_start, saved.timezone) };
  }
  if (t.period === "custom") {
    if (saved && sameZone && !t.dated) return { period_start: saved.period_start, period_end: saved.period_end };
    return { first_day: t.first, last_day: t.last };
  }
  return periodDays(t.period as "this_month" | "this_quarter", dayIn(Date.now(), t.timezone));
}

export function GoalForm({ project, projects = [], objective, initial, onClose, onSaved }: {
  project: string;
  projects?: ProjectInfo[]; // to choose from, for a goal across projects
  objective?: Objective;
  initial?: { name: string; config: Record<string, any> };
  onClose: () => void;
  onSaved: (goal: Objective) => void;
}) {
  const [name, setName] = useState(objective?.name ?? initial?.name ?? "");
  const [description, setDescription] = useState(objective?.description ?? "");
  const [ownerType, setOwnerType] = useState(objective?.owner_type ?? "");
  const [ownerID, setOwnerID] = useState(objective?.owner_id ?? "");
  const [status, setStatus] = useState<string>(objective?.status ?? "active");
  const [targets, setTargets] = useState<TargetDraft[]>(() => objective ? objective.targets.map(savedTarget) : [newTarget(initial ? goalQuery(initial.config) : undefined)]);
  const all = project === ALL_PROJECTS;
  const [some, setSome] = useState(!!objective?.project_ids?.length);
  const [chosen, setChosen] = useState<string[]>(objective?.project_ids ?? []);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const lists = useLists(project, targets[0]?.config.app, targets[0]?.config.topic);
  const agents = useAgents(project);
  const update = (key: number, patch: Partial<TargetDraft>) => setTargets((all) => all.map((t) => (t.key === key ? { ...t, ...patch } : t)));

  const save = async () => {
    if (!name.trim()) return setError("Give the objective a name.");
    if (targets.some((t) => !t.value.trim() || !Number.isFinite(Number(t.value)))) return setError("Every target needs a value to reach.");
    if (all && some && !chosen.length) return setError("Choose at least one project.");
    setBusy(true);
    setError("");
    try {
      const body = {
        ...(all ? { project_ids: some ? chosen : [] } : {}),
        name: name.trim(), description: description.trim(), status, owner_type: ownerType, owner_id: ownerType ? ownerID.trim() : "",
        targets: targets.map((t) => {
          const query = goalQuery(t.config);
          const { unit, currency } = targetUnit(t, lists.metrics);
          return {
            ...(t.saved ? { id: t.saved.id, metric_key: t.saved.metric_key } : {}),
            name: t.name.trim() || describeQuery(query, lists.metrics), target_value: Number(t.value), unit, currency: currency.toUpperCase(),
            direction: t.direction, timezone: t.timezone, query, ...targetPeriod(t),
          };
        }),
      };
      const { objective: goal } = await analyticsRequest(project, objective ? `/objectives/${objective.id}` : "/objectives", objective ? "PUT" : "POST", body);
      // Measure it now, so the card does not wait for the next refresh.
      if (objective) await analyticsRequest(project, `/objectives/${goal.id}/progress`, "POST").catch(() => {});
      onClose();
      onSaved(goal);
    } catch (e) {
      setError(errorText(e));
      setBusy(false);
    }
  };

  return (
    <form aria-label={objective ? "Edit objective" : "New objective"} className="flex flex-col gap-4 border-t border-border p-3" onSubmit={(e) => { e.preventDefault(); void save(); }}>
      <Field name="Objective name" value={name} set={setName} placeholder="Grow the site" />
      {all && (
        <div className="flex flex-col gap-2">
          <Choice name="Projects" value={some ? "some" : "all"} set={(v) => setSome(v === "some")} options={[["all", "All projects, also new ones"], ["some", "Chosen projects"]]} />
          {some && (
            <div role="group" aria-label="Chosen projects" className="grid gap-2" style={{ gridTemplateColumns: "repeat(auto-fill,minmax(150px,1fr))" }}>
              {[...projects, ...chosen.filter((id) => !projects.some((p) => p.id === id)).map((id) => ({ id, name: "Deleted project" }))].map((p) => (
                <label key={p.id} className="flex items-center gap-2 text-sm text-text min-w-0">
                  <input type="checkbox" checked={chosen.includes(p.id)} onChange={(e) => setChosen((ids) => e.target.checked ? [...ids, p.id] : ids.filter((id) => id !== p.id))} />
                  <span className="truncate" title={p.name}>{p.name}</span>
                </label>
              ))}
            </div>
          )}
        </div>
      )}
      {targets.map((t, i) => {
        const { unit, currency, fixed } = targetUnit(t, lists.metrics);
        return (
          <fieldset key={t.key} className="flex flex-col gap-3 border-t border-border pt-3 min-w-0">
            <legend className="text-text text-sm font-medium pr-2">{targets.length > 1 ? `Target ${i + 1}` : "Target"}</legend>
            <MetricFields config={t.config} lists={lists} set={(config) => update(t.key, { config: !config.metric && config.aggregation === "metric" ? { ...config, aggregation: "count" } : config, measured: true })} />
            <div className="grid gap-2" style={{ gridTemplateColumns: "repeat(auto-fit,minmax(150px,1fr))" }}>
              <Choice name="Goal" value={t.direction} set={(direction) => update(t.key, { direction })} options={[["at_least", "Reach at least"], ["at_most", "Stay at or under"]]} />
              <Field name={unit === "percent" ? "Target value (25 means 25%)" : unit === "money" && currency ? `Target value (${currency.toUpperCase()})` : "Target value"} type="number" value={t.value} set={(value) => update(t.key, { value })} />
              {!fixed && <Choice name="Unit" value={t.unit} set={(u) => update(t.key, { unit: u })} options={[["number", "Number"], ["count", "Count"], ["percent", "Percent"], ["money", "Money"]]} />}
              {!fixed && t.unit === "money" && <Field name="Currency" value={t.currency} set={(c) => update(t.key, { currency: c.toUpperCase() })} />}
              <Choice name="Period" value={t.period} set={(period) => update(t.key, { period: period as PeriodChoice })} options={PERIODS} />
              {t.period === "custom" && <>
                <Field name="First day" type="date" value={t.first} set={(first) => update(t.key, { first, dated: true })} />
                <Field name="Last day" type="date" value={t.last} set={(last) => update(t.key, { last, dated: true })} />
              </>}
              <Field name="Timezone" value={t.timezone} set={(timezone) => update(t.key, { timezone })} options={timezones()} />
              <Field name="Target name" value={t.name} set={(v) => update(t.key, { name: v })} placeholder={describeQuery(goalQuery(t.config), lists.metrics)} />
            </div>
            {targets.length > 1 && (
              <div><button type="button" className={button} onClick={() => setTargets((all) => all.filter((x) => x.key !== t.key))}>Remove target</button></div>
            )}
          </fieldset>
        );
      })}
      <div><button type="button" className={button} onClick={() => setTargets((all) => [...all, newTarget()])}>Add another target</button></div>
      <details open={!!(ownerType || description || (objective && status !== "active"))}>
        <summary className="cursor-pointer text-xs text-text-dim">Owner, notes and status</summary>
        <div className="grid gap-2 mt-2" style={{ gridTemplateColumns: "repeat(auto-fit,minmax(150px,1fr))" }}>
          <Choice name="Owner" value={ownerType} set={(type) => { setOwnerType(type); setOwnerID(""); }} options={[["", "Nobody"], ["user", "Person"], ["agent", "Agent"], ["team", "Team"]]} />
          {ownerType === "agent" && agents.length > 0
            ? <Choice name="Which agent" value={ownerID} set={setOwnerID} options={[["", "Choose an agent"], ...agents.map((a): [string, string] => [String(a.id), a.name])]} />
            : ownerType && <Field name="Owner name" value={ownerID} set={setOwnerID} />}
          <Choice name="Status" value={status} set={setStatus} options={[["active", "Active"], ["paused", "Paused"], ["draft", "Draft"]]} />
          <label className="flex flex-col gap-1 text-xs text-text-dim col-span-full">
            Notes
            <textarea className={input} rows={2} value={description} onChange={(e) => setDescription(e.target.value)} />
          </label>
        </div>
      </details>
      <Problem text={error} />
      <div className="flex items-center gap-2">
        <button className={primary} disabled={busy}>{busy ? "Saving" : objective ? "Save objective" : "Create objective"}</button>
        <button type="button" className={button} onClick={onClose}>Cancel</button>
      </div>
    </form>
  );
}

function PastPeriods({ target, history }: { target: ObjectiveTarget; history: TargetPeriod[] }) {
  const show = (v?: number) => (v == null ? "—" : formatObjectiveValue(v, target.unit, target.currency));
  const max = Math.max(...history.map((p) => Math.max(p.actual_value ?? 0, p.target_value)), 0) || 1;
  const result = (p: TargetPeriod) => (p.status === "error" ? "Not measured" : p.achieved ? "Met" : "Missed");
  return (
    <details className="mt-2 text-xs text-text-dim">
      <summary className="cursor-pointer">
        <span className="inline-flex items-end gap-3">
          <span aria-hidden="true" className="inline-flex items-end gap-0.5" style={{ height: 24 }}>
            {history.map((p) => (
              <span key={p.period_start} title={`${periodName(p.period_start, p.period_end, target.repeat, target.timezone)}: ${show(p.actual_value)}, ${result(p)}`}
                className={p.status === "error" ? "bg-border" : p.achieved ? "bg-success" : "bg-error"}
                style={{ width: 8, height: `${Math.max(8, (Math.max(p.actual_value ?? 0, 0) / max) * 100)}%`, opacity: p.achieved ? 1 : 0.6 }} />
            ))}
          </span>
          <span>{historySummary(history, target.repeat) || "Past periods"}</span>
        </span>
      </summary>
      <table className="mt-2 text-xs w-full" style={{ maxWidth: 520 }}>
        <thead><tr className="text-left"><th className="font-normal pb-1">Period</th><th className="font-normal pb-1 text-right">Result</th><th className="font-normal pb-1 text-right">Target</th><th className="font-normal pb-1 text-right">Outcome</th></tr></thead>
        <tbody>
          {[...history].reverse().map((p) => (
            <tr key={p.period_start} className="border-t border-border">
              <td className="py-1 text-text">{periodName(p.period_start, p.period_end, target.repeat, target.timezone)}</td>
              <td className="py-1 text-right tabular-nums text-text">{show(p.actual_value)}</td>
              <td className="py-1 text-right tabular-nums">{show(p.target_value)}</td>
              <td className={"py-1 text-right " + (p.status === "error" ? "" : p.achieved ? "text-success" : "text-error")} title={p.error}>{result(p)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {history.some((p) => p.error) && <p className="mt-1">{history.filter((p) => p.error).at(-1)!.error}</p>}
    </details>
  );
}

function Parts({ target }: { target: ObjectiveTarget }) {
  const { projects, months } = target.last_progress?.details ?? {};
  const show = (v?: number) => (v == null ? "—" : formatObjectiveValue(v, target.unit, target.currency));
  // An even share of the target, for the months the period spans.
  const share = target.target_value / Math.max(1, Math.round((target.period_end - target.period_start) / 2629746000));
  return <>
    {!!projects?.length && (
      <details className="mt-2 text-xs text-text-dim">
        <summary className="cursor-pointer">By project</summary>
        <table className="mt-2 text-xs w-full" style={{ maxWidth: 520 }}>
          <thead><tr className="text-left"><th className="font-normal pb-1">Project</th><th className="font-normal pb-1 text-right">Result</th></tr></thead>
          <tbody>
            {projects.map((p) => (
              <tr key={p.project_id} className="border-t border-border">
                <td className="py-1 text-text">{p.name || "Deleted project"}</td>
                <td className="py-1 text-right tabular-nums text-text">{show(p.value)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </details>
    )}
    {!!months?.length && (
      <details className="mt-2 text-xs text-text-dim">
        <summary className="cursor-pointer">Month by month</summary>
        <table className="mt-2 text-xs w-full" style={{ maxWidth: 520 }}>
          <thead><tr className="text-left"><th className="font-normal pb-1">Month</th><th className="font-normal pb-1 text-right">Result</th><th className="font-normal pb-1 text-right">Even share</th></tr></thead>
          <tbody>
            {[...months].reverse().map((m) => (
              <tr key={m.start} className="border-t border-border">
                <td className="py-1 text-text">{periodName(m.start, m.end, "month", target.timezone)}</td>
                <td className="py-1 text-right tabular-nums text-text">{show(m.value)}</td>
                <td className="py-1 text-right tabular-nums">{show(share)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </details>
    )}
  </>;
}

function TargetRow({ target, metrics }: { target: ObjectiveTarget; metrics: MetricInfo[] }) {
  const p = target.last_progress;
  const show = (v: number) => formatObjectiveValue(v, target.unit, target.currency);
  const pace = goalPace(p);
  const quiet = p?.details?.quiet ?? [];
  const marker = pace && p?.expected_value != null && target.target_value > 0 ? (p.expected_value / target.target_value) * 100 : null;
  // A limit fills up as it is used; reaching the end of the bar is bad.
  const width = target.direction === "at_most" && p?.actual_value != null && target.target_value > 0
    ? Math.min(100, Math.max(0, (p.actual_value / target.target_value) * 100)) : objectiveProgressWidth(p?.progress_percent);
  const measured = p?.error || (p?.measured_at
    ? [target.unit === "money" && p.freshness !== "current" ? financialStateLabel(p.freshness) : "", `Updated ${relTime(p.measured_at)}`].filter(Boolean).join(" · ")
    : "");
  return (
    <div className="px-3 py-3 border-t border-border">
      <div className="flex items-start gap-4 flex-wrap">
        <div className="flex-1" style={{ minWidth: 220 }}>
          <div className="flex items-center gap-2 flex-wrap">
            <span className="text-text text-sm font-medium">{target.name}</span>
            <StateLabel progress={p} />
          </div>
          {describeQuery(target.query, metrics) !== target.name && <div className="text-text-dim text-xs mt-0.5">{describeQuery(target.query, metrics)}</div>}
        </div>
        <div className="text-right tabular-nums">
          <span className="text-text font-semibold">{p?.actual_value == null ? "—" : show(p.actual_value)}</span>
          <span className="text-text-dim text-xs"> {target.direction === "at_least" ? "of" : "limit"} {show(target.target_value)}</span>
        </div>
      </div>
      <div className="relative bg-bg-input rounded mt-2" style={{ height: 6 }} role="progressbar" aria-label={target.name} aria-valuenow={Math.round(width)} aria-valuemin={0} aria-valuemax={100}>
        <div className={`h-full rounded ${barTone(p)}`} style={{ width: `${width}%` }} />
        {marker != null && <span title="An even pace would be here now" className="absolute bg-text" style={{ left: `${Math.min(100, marker)}%`, top: -3, width: 2, height: 12 }} />}
      </div>
      <div className="flex items-center justify-between gap-3 flex-wrap text-text-dim text-xs mt-1.5">
        <span>{[periodName(target.period_start, target.period_end, target.repeat, target.timezone), pace, goalPerMonth(p)].filter(Boolean).join(" · ")}</span>
        <span>{measured}</span>
      </div>
      {quiet.length > 0 && <p className="text-warn text-xs mt-1.5">{quietText(quiet, target.timezone)}</p>}
      <Parts target={target} />
      {!!target.history?.length && <PastPeriods target={target} history={target.history} />}
    </div>
  );
}

export default function ObjectivesTab({ projectId, projects }: { projectId: string; projects: ProjectInfo[] }) {
  const all = projectId === ALL_PROJECTS;
  const [objectives, setObjectives] = useState<Objective[] | null>(null);
  const [metrics, setMetrics] = useState<MetricInfo[]>([]);
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState(0);
  const [refreshing, setRefreshing] = useState(0);
  const [error, setError] = useState("");
  const agents = useAgents(projectId);

  const load = useCallback(async () => {
    try {
      setObjectives((await analyticsRequest(projectId, "/objectives")).objectives ?? []);
      setError("");
    } catch (e) {
      setError(errorText(e));
    }
  }, [projectId]);
  useEffect(() => {
    void load();
    analyticsRequest(projectId, "/metrics").then((d) => setMetrics(d.metrics ?? [])).catch(() => {});
  }, [load, projectId]);
  useAppEvents("analytics", all ? null : projectId, useLiveRefresh(load));

  const attempt = async (fn: () => Promise<unknown>) => {
    try { await fn(); await load(); } catch (e) { setError(errorText(e)); }
  };
  const refresh = async (id: number) => {
    setRefreshing(id);
    await attempt(async () => {
      if (!all) await analyticsRequest(projectId, "/financial-refresh", "POST", { objective_id: id });
      await analyticsRequest(projectId, `/objectives/${id}/progress`, "POST");
    });
    setRefreshing(0);
  };
  const owner = (o: Objective) => o.owner_type === "agent" ? agents.find((a) => String(a.id) === o.owner_id)?.name || (o.owner_id ? `Agent ${o.owner_id}` : "") : o.owner_id;

  return (
    <main className="flex-1 overflow-auto p-4 flex flex-col gap-4">
      <div className="flex items-center gap-3">
        <h2 className="text-text font-medium">Objectives</h2>
        {!creating && (
          <button type="button" onClick={() => { setCreating(true); setEditing(0); }} className={button + " ml-auto inline-flex items-center gap-1.5"}>
            <Plus size={14} aria-hidden="true" /> New objective
          </button>
        )}
      </div>
      <Problem text={error} />
      {creating && (
        <section className="border border-border rounded">
          <GoalForm project={projectId} projects={projects} onClose={() => setCreating(false)} onSaved={() => void load()} />
        </section>
      )}
      {objectives === null ? <Empty label={error ? "" : "Loading"} /> : !objectives.length && !creating ? (
        <Empty label={all ? "No objectives across projects yet. One can cover every project or the ones you choose, such as the income of the whole business this year." : "No objectives yet. An objective follows a number, such as signups or income, towards a target every week, month, quarter or year."} />
      ) : sortGoals(objectives).map((o) => (
        <section key={o.id} aria-label={o.name} className="border border-border rounded">
          <div className="flex items-center gap-2 px-3 py-2 flex-wrap">
            <div className="min-w-0 flex-1">
              <h3 className="text-text text-sm font-medium truncate" title={o.name}>{o.name}</h3>
              {(all || o.description || owner(o) || o.status !== "active") && (
                <div className="text-text-dim text-xs truncate" title={o.description}>
                  {[all && (o.project_ids?.length ? o.project_ids.map((id) => projects.find((p) => p.id === id)?.name || "Deleted project").join(", ") : "All projects"), o.status === "active" ? "" : o.status === "paused" ? "Paused" : "Draft", owner(o) && `Owner: ${owner(o)}`, o.description].filter(Boolean).join(" · ")}
                </div>
              )}
            </div>
            <button type="button" aria-label="Edit objective" title="Edit objective" aria-expanded={editing === o.id} className={icon}
              onClick={() => { setEditing(editing === o.id ? 0 : o.id); setCreating(false); }}><Pencil size={14} /></button>
            <button type="button" aria-label="Refresh progress" title="Refresh progress" disabled={refreshing === o.id} className={icon}
              onClick={() => void refresh(o.id)}><RefreshCw size={14} className={refreshing === o.id ? "animate-spin" : ""} /></button>
            <ConfirmButton label="Archive objective" question="Stop following this objective?" className={icon}
              onConfirm={() => void attempt(() => analyticsRequest(projectId, `/objectives/${o.id}`, "DELETE"))}><Archive size={14} /></ConfirmButton>
          </div>
          {o.targets.map((t) => <TargetRow key={t.id} target={t} metrics={metrics} />)}
          {editing === o.id && <GoalForm project={projectId} projects={projects} objective={o} onClose={() => setEditing(0)} onSaved={() => void load()} />}
        </section>
      ))}
    </main>
  );
}
