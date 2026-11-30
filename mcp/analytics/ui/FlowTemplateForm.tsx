import { useEffect, useState } from "react";
import { analyticsRequest } from "./Management";

// The In / Out / Net template form. It names no app: the operator lists
// the topics that bring money in and send it out, previews what Analytics
// will change (capture, specs, metrics, dashboard), then applies it.

export type FlowSource = {
  app: string; topic: string; amount_field: string; amount_unit: "minor" | "major";
  currency_field: string; id_field: string; date_field: string;
};
export type FlowTemplate = {
  name: string; label: string; currency: string; timezone: string; in: FlowSource[]; out: FlowSource[];
};

const input = "border border-border bg-bg-input rounded px-2 py-1 text-sm min-w-0";
const button = "border border-border rounded px-3 py-1 text-sm hover:text-accent";

export const emptySource = (): FlowSource => ({ app: "", topic: "", amount_field: "", amount_unit: "minor", currency_field: "", id_field: "", date_field: "" });

export function defaultFlowTemplate(): FlowTemplate {
  let timezone = "UTC";
  try { timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"; } catch { /* keep UTC */ }
  return { name: "cash_flow", label: "Cash flow", currency: "EUR", timezone, in: [emptySource()], out: [emptySource()] };
}

// parseFlowTemplate accepts pasted JSON (for example a setup kept in another
// app's docs) and fills any missing fields with defaults.
export function parseFlowTemplate(text: string): FlowTemplate {
  const raw = JSON.parse(text);
  if (!raw || typeof raw !== "object") throw new Error("Paste a JSON object");
  const base = defaultFlowTemplate();
  const sources = (list: unknown): FlowSource[] => Array.isArray(list) && list.length
    ? list.map(item => ({ ...emptySource(), ...(item as Partial<FlowSource>) }))
    : [emptySource()];
  return { ...base, ...raw, in: sources(raw.in), out: sources(raw.out) };
}

function SourceRow({ projectId, source, set, remove }: {
  projectId: string; source: FlowSource; set: (s: FlowSource) => void; remove?: () => void;
}) {
  const [fields, setFields] = useState<string[]>([]);
  useEffect(() => {
    if (!source.app || !source.topic) return;
    let alive = true;
    analyticsRequest(projectId, `/feed?app=${encodeURIComponent(source.app)}&topic=${encodeURIComponent(source.topic)}&limit=1`)
      .then(r => { if (alive) setFields(Object.keys(r.events?.[0]?.props ?? {}).map(k => `props.${k}`)); })
      .catch(() => { if (alive) setFields([]); });
    return () => { alive = false; };
  }, [projectId, source.app, source.topic]);
  const listID = `flow-fields-${source.app}-${source.topic}`.replace(/[^a-z0-9-]/gi, "-");
  const text = (key: keyof FlowSource, label: string, list?: string) => (
    <label className="flex flex-col gap-1 text-xs text-text-dim">
      {label}
      <input aria-label={label} className={input} list={list} value={String(source[key] ?? "")} onChange={e => set({ ...source, [key]: e.target.value })} />
    </label>
  );
  return <div className="grid gap-2 border-t border-border pt-2" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(130px, 1fr))" }}>
    {text("app", "App", "flow-apps")}
    {text("topic", "Topic", "flow-topics")}
    {text("amount_field", "Amount field", listID)}
    <label className="flex flex-col gap-1 text-xs text-text-dim">
      Amount unit
      <select aria-label="Amount unit" className={input} value={source.amount_unit} onChange={e => set({ ...source, amount_unit: e.target.value as FlowSource["amount_unit"] })}>
        <option value="minor">Cents (minor)</option>
        <option value="major">Whole units (major)</option>
      </select>
    </label>
    {text("currency_field", "Currency field", listID)}
    {text("id_field", "Id field (counts once)", listID)}
    {text("date_field", "Date field (when paid)", listID)}
    {remove && <button type="button" className={button} style={{ alignSelf: "end" }} onClick={remove}>Remove</button>}
    <datalist id={listID}>{fields.map(f => <option key={f} value={f} />)}</datalist>
  </div>;
}

export default function FlowTemplateForm({ projectId, onApplied, onCancel }: {
  projectId: string; onApplied: (dashboardID: number) => void; onCancel: () => void;
}) {
  const [t, setT] = useState<FlowTemplate>(defaultFlowTemplate);
  const [apps, setApps] = useState<string[]>([]);
  const [topics, setTopics] = useState<string[]>([]);
  const [plan, setPlan] = useState<any>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [pasted, setPasted] = useState("");
  const [loadHistory, setLoadHistory] = useState(true);

  useEffect(() => {
    analyticsRequest(projectId, "/dimensions").then(r => { setApps(r.apps ?? []); setTopics(r.topics ?? []); }).catch(() => {});
  }, [projectId]);
  const change = (next: FlowTemplate) => { setT(next); setPlan(null); };
  const run = async (dryRun: boolean) => {
    setBusy(true); setError("");
    try {
      const result = await analyticsRequest(projectId, "/templates/in-out-net", "POST", { ...t, dry_run: dryRun, load_history: loadHistory });
      if (dryRun) setPlan(result);
      else onApplied(Number(result.dashboard?.id));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setPlan(null);
    } finally { setBusy(false); }
  };
  const side = (key: "in" | "out", title: string, hint: string) => <fieldset className="space-y-2">
    <legend className="text-sm text-text">{title}</legend>
    <div className="text-xs text-text-dim">{hint}</div>
    {t[key].map((s, i) => <SourceRow key={i} projectId={projectId} source={s}
      set={next => change({ ...t, [key]: t[key].map((x, j) => j === i ? next : x) })}
      remove={t[key].length > 1 ? () => change({ ...t, [key]: t[key].filter((_, j) => j !== i) }) : undefined} />)}
    <button type="button" className={button} onClick={() => change({ ...t, [key]: [...t[key], emptySource()] })}>Add a topic</button>
  </fieldset>;

  return <section className="border border-border rounded p-4 flex flex-col gap-4">
    <div>
      <div className="text-text font-medium">Money in / out</div>
      <div className="text-text-muted text-sm mt-1">Chart money in, money out and net by month from any apps' events. Analytics records each listed topic, counts each item once by its id, files it under its own date, and converts every currency.</div>
    </div>
    <datalist id="flow-apps">{apps.map(a => <option key={a} value={a} />)}</datalist>
    <datalist id="flow-topics">{topics.map(a => <option key={a} value={a} />)}</datalist>
    <div className="grid gap-2" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(150px, 1fr))" }}>
      {([["label", "Dashboard title"], ["name", "Metric name (cash_flow)"], ["currency", "Reporting currency"], ["timezone", "Timezone for months"]] as const).map(([key, label]) =>
        <label key={key} className="flex flex-col gap-1 text-xs text-text-dim">{label}
          <input aria-label={label} className={input} value={t[key]} onChange={e => change({ ...t, [key]: e.target.value })} />
        </label>)}
    </div>
    {side("in", "Money in", "Topics whose amount is money received. Refunds should carry a negative amount.")}
    {side("out", "Money out", "Topics whose amount is money paid out.")}
    <details className="text-xs text-text-dim">
      <summary className="cursor-pointer">Paste a setup as JSON</summary>
      <textarea aria-label="Setup JSON" className={input + " mt-2 w-full font-mono"} rows={6} value={pasted} onChange={e => setPasted(e.target.value)} />
      <button type="button" className={button + " mt-1"} onClick={() => { try { change(parseFlowTemplate(pasted)); setError(""); } catch (e) { setError(e instanceof Error ? e.message : String(e)); } }}>Use this setup</button>
    </details>
    <label className="flex items-center gap-2 text-sm text-text-muted">
      <input type="checkbox" aria-label="Load past events" checked={loadHistory} onChange={e => { setLoadHistory(e.target.checked); setPlan(null); }} />
      Load past events from these apps too
    </label>
    {plan && <div className="border border-border rounded p-3 text-sm space-y-1" role="status">
      <div className="text-text">This will:</div>
      <ul className="list-disc pl-5 text-text-muted">
        {(plan.capture?.changes ?? []).map((c: string) => <li key={c}>Capture: {c}</li>)}
        <li>Count each item once and date it by its own date for {plan.specs?.length ?? 0} topics</li>
        <li>Save metrics {(plan.metrics ?? []).join(", ")} in {plan.currency}</li>
        <li>Create or refresh the dashboard “{plan.dashboard?.name}”</li>
        {Array.isArray(plan.history) && plan.history.length > 0 && <li>Load past events for {plan.history.length} topics from the apps that offer them</li>}
      </ul>
      {plan.warning && <div className="text-warn">{plan.warning}</div>}
      <div className="text-text-dim text-xs">{loadHistory
        ? "Past events load in the background; Management › past events shows progress. An app that offers no history adds only new events."
        : "Only events from now on are counted."}</div>
    </div>}
    {error && <div role="alert" className="text-error text-sm">{error}</div>}
    <div className="flex gap-2">
      <button type="button" className={button} disabled={busy} onClick={() => run(true)}>Preview changes</button>
      <button type="button" className="px-3 py-1 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50" disabled={busy || !plan} onClick={() => run(false)}>Apply</button>
      <button type="button" className={button} onClick={onCancel}>Cancel</button>
    </div>
  </section>;
}
