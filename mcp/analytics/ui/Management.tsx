import { useCallback, useEffect, useId, useState } from "react";
import { propertyNames, scopedAppURL, windowLabel } from "./dashboard-ui";
import { FinancialRefresh } from "./FinancialRefresh";
import HistoryLoads from "./HistoryLoads";
import { button, ConfirmButton, errorText, input, primary, Problem } from "./parts";
import type { DashboardFilter } from "./types";
export async function analyticsRequest(
  project: string,
  path: string,
  method = "GET",
  body?: unknown,
) {
  const r = await fetch(scopedAppURL(`/api/apps/analytics${path}`, project), {
    method,
    credentials: "same-origin",
    headers:
      body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!r.ok)
    throw new Error((await r.text()).trim() || `Request failed (${r.status})`);
  return r.json();
}
function Field({
  name,
  value,
  set,
  type = "text",
  options,
  placeholder,
}: {
  name: string;
  value: any;
  set: (v: string) => void;
  type?: string;
  options?: string[];
  placeholder?: string;
}) {
  const list = useId();
  return (
    <label className="flex flex-col gap-1 text-xs text-text-dim">
      {name}
      <input
        aria-label={name}
        className={input}
        type={type}
        step={type === "number" ? "any" : undefined}
        value={value ?? ""}
        placeholder={placeholder}
        list={options?.length ? list : undefined}
        onChange={(e) => set(e.target.value)}
      />
      {!!options?.length && <datalist id={list}>{options.map((o) => <option key={o} value={o} />)}</datalist>}
    </label>
  );
}

// Choice keeps a saved value that is not on the list, so opening a form never
// changes a setting made elsewhere.
function Choice({ name, value, set, options }: {
  name: string; value: any; set: (v: string) => void; options: Array<[string, string]>;
}) {
  const current = String(value ?? "");
  return (
    <label className="flex flex-col gap-1 text-xs text-text-dim">
      {name}
      <select aria-label={name} className={input} value={current} onChange={(e) => set(e.target.value)}>
        {!options.some(([v]) => v === current) && <option value={current}>{current || "Not set"}</option>}
        {options.map(([v, label]) => <option key={v} value={v}>{label}</option>)}
      </select>
    </label>
  );
}

const AGGREGATIONS: Array<[string, string]> = [
  ["count", "Count events"], ["distinct", "Count different values"], ["sum", "Add up"], ["sum_money", "Add up money"],
  ["average", "Average"], ["min", "Lowest"], ["max", "Highest"], ["latest", "Latest value"], ["change", "Change over the period"],
];
const WINDOWS = ["24h", "7d", "30d", "90d", "this_week", "last_week", "this_month", "last_month", "12mo", "all"];

type Metric = { key: string; label: string };
export type Lists = { apps: string[]; topics: string[]; metrics: Metric[]; fields: string[] };

// useLists offers what this project already has, so nobody types a key from
// memory. Every list is a suggestion: a form works without it.
export function useLists(project: string, app = "", topic = ""): Lists {
  const [lists, setLists] = useState<Lists>({ apps: [], topics: [], metrics: [], fields: [] });
  useEffect(() => {
    let active = true;
    const add = (part: Partial<Lists>) => { if (active) setLists((l) => ({ ...l, ...part })); };
    analyticsRequest(project, "/dimensions").then((d) => add({ apps: d.apps ?? [], topics: d.topics ?? [] })).catch(() => {});
    analyticsRequest(project, "/metrics").then((d) => add({ metrics: d.metrics ?? [] })).catch(() => {});
    return () => { active = false; };
  }, [project]);
  useEffect(() => {
    let active = true;
    const timer = setTimeout(() => {
      const q = new URLSearchParams({ limit: "20", ...(app ? { app } : {}), ...(topic ? { topic } : {}) });
      analyticsRequest(project, `/feed?${q}`)
        .then((d) => { if (active) setLists((l) => ({ ...l, fields: propertyNames(d.events ?? []) })); })
        .catch(() => {});
    }, 300);
    return () => { active = false; clearTimeout(timer); };
  }, [project, app, topic]);
  return lists;
}

export function MetricFields({
  config,
  set,
  lists,
  calculations = AGGREGATIONS.map(([key]) => key),
}: {
  config: Record<string, any>;
  set: (cfg: Record<string, any>) => void;
  lists: Lists;
  calculations?: string[]; // empty where the widget always counts
}) {
  const update = (k: string, v: unknown) => set({ ...config, [k]: v });
  const agg = String(config.aggregation || "count");
  const metrics: Array<[string, string]> = lists.metrics.map((m) => [m.key, m.label || m.key]);
  return (
    <div
      className="grid gap-2"
      style={{ gridTemplateColumns: "repeat(auto-fit,minmax(150px,1fr))" }}
    >
      {calculations.length > 0 && (metrics.length > 0 || config.metric) && (
        <Choice name="Saved metric" value={config.metric} set={(v) => update("metric", v)} options={[["", "None, use events"], ...metrics]} />
      )}
      {!config.metric && <>
        <Field name="App" value={config.app} set={(v) => update("app", v)} options={lists.apps} placeholder="All apps" />
        <Field name="Event topic" value={config.topic} set={(v) => update("topic", v)} options={lists.topics} placeholder="All events" />
        {calculations.length > 0 && <Choice
          name="Calculation"
          value={agg}
          options={AGGREGATIONS.filter(([key]) => calculations.includes(key))}
          set={(aggregation) =>
            set({
              ...config,
              aggregation,
              ...(aggregation === "sum_money"
                ? {
                    amount_unit: config.amount_unit || "minor",
                    currency_field: config.currency_field || "props.currency",
                    reporting_currency: config.reporting_currency || "EUR",
                    value: config.value || "props.amount_cents",
                  }
                : {}),
            })
          }
        />}
        {calculations.length > 0 && !["count", "distinct"].includes(agg) && (
          <Field name="Value field" value={config.value} set={(v) => update("value", v)} options={lists.fields} />
        )}
        {calculations.length > 0 && agg === "distinct" && (
          <Field name="Distinct field" value={config.by} set={(v) => update("by", v)} options={["session_id", "user_id", ...lists.fields]} />
        )}
        {calculations.length > 0 && agg === "sum_money" && (
          <>
            <Field name="Currency field" value={config.currency_field} set={(v) => update("currency_field", v)} options={lists.fields} />
            <Field name="Reporting currency" value={config.reporting_currency} set={(v) => update("reporting_currency", v.toUpperCase())} />
            <Choice name="Input amount unit" value={config.amount_unit || "minor"} set={(v) => update("amount_unit", v)} options={[["minor", "Minor (cents)"], ["major", "Major"]]} />
            <Field name="Exchange rate date field" placeholder="Event time" value={config.rate_date_field} set={(v) => update("rate_date_field", v)} options={lists.fields} />
          </>
        )}
        <Choice
          name="Recorded by"
          value={config.source}
          set={(v) => update("source", v)}
          options={[["", "Any source"], ["web", "Tracking tag"], ["bus", "Capture"], ["track", "Tools and API"], ["rollup", "Rollups"], ["auto", "Automatic"]]}
        />
      </>}
      <div className="col-span-full">
        <WhereFields
          value={config.where || {}}
          set={(where) => update("where", where)}
          fields={lists.fields}
        />
      </div>
    </div>
  );
}
function WhereFields({
  value,
  set,
  fields,
}: {
  value: Record<string, any>;
  fields: string[];
  set: (v: Record<string, any>) => void;
}) {
  const list = useId();
  const [rows, setRows] = useState(() =>
    Object.entries(value).map(([key, v]) => ({
      key,
      type: v === null ? "null" : Array.isArray(v) ? "array" : typeof v,
      raw: typeof v === "string" ? v : JSON.stringify(v),
    })),
  );
  const parse = (row: (typeof rows)[number]): unknown => {
    if (row.type === "string") return row.raw;
    if (row.type === "null") return null;
    if (row.type === "number") {
      if (!row.raw.trim() || !Number.isFinite(Number(row.raw)))
        throw new Error("Enter a finite number");
      return Number(row.raw);
    }
    if (row.type === "boolean") {
      if (row.raw !== "true" && row.raw !== "false")
        throw new Error("Enter true or false");
      return row.raw === "true";
    }
    const list: unknown = JSON.parse(row.raw);
    if (
      !Array.isArray(list) ||
      list.length > 100 ||
      list.some(
        (v) =>
          v !== null && !["string", "number", "boolean"].includes(typeof v),
      )
    )
      throw new Error("Enter a JSON list of at most 100 scalar values");
    return list;
  };
  const change = (next: typeof rows) => {
    setRows(next);
    const out: Record<string, unknown> = {};
    try {
      for (const r of next) {
        if (r.key) out[r.key] = parse(r);
      }
    } catch {
      return;
    }
    set(out);
  };
  return (
    <fieldset className="space-y-2">
      <legend className="text-xs text-text-dim">Only events where</legend>
      <datalist id={list}>{fields.map((f) => <option key={f} value={f} />)}</datalist>
      {rows.map((r, i) => (
        <div className="flex flex-wrap gap-2" key={i}>
          <input
            aria-label={`Filter field ${i + 1}`}
            placeholder="props.plan"
            list={list}
            required
            className={input}
            value={r.key}
            onChange={(e) =>
              change(
                rows.map((r, j) =>
                  i === j ? { ...r, key: e.target.value } : r,
                ),
              )
            }
          />
          <select
            aria-label={`Filter type ${i + 1}`}
            className={input}
            value={r.type}
            onChange={(e) =>
              change(
                rows.map((r, j) =>
                  i === j ? { ...r, type: e.target.value } : r,
                ),
              )
            }
          >
            {["string", "number", "boolean", "null", "array"].map((v) => (
              <option key={v}>{v}</option>
            ))}
          </select>
          <input
            aria-label={`Filter value ${i + 1}`}
            ref={(node) => {
              if (!node) return;
              try {
                parse(r);
                node.setCustomValidity("");
              } catch (error) {
                node.setCustomValidity(String(error));
              }
            }}
            className={input}
            disabled={r.type === "null"}
            value={r.raw}
            onChange={(e) =>
              change(
                rows.map((r, j) =>
                  i === j ? { ...r, raw: e.target.value } : r,
                ),
              )
            }
          />
          <button
            type="button"
            className={button}
            onClick={() => change(rows.filter((_, j) => j !== i))}
          >
            Remove
          </button>
        </div>
      ))}
      <button
        type="button"
        className={button}
        onClick={() => change([...rows, { key: "", raw: "", type: "string" }])}
      >
        Add filter
      </button>
    </fieldset>
  );
}
// What each widget can work out; the others offer every calculation.
const CALCULATIONS: Record<string, string[] | undefined> = {
  top: [], breakdown: [], feed: [],
  table: ["count", "sum", "average", "min", "max", "latest"],
};

export function WidgetEditor({
  project,
  widget,
  filters = [],
  onClose,
  onSaved,
}: {
  project: string;
  widget: any;
  filters?: DashboardFilter[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [draft, setDraft] = useState(widget),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false);
  const config = draft.config ?? {};
  const lists = useLists(project, config.app, config.topic);
  const change = (patch: Record<string, unknown>) => setDraft({ ...draft, config: { ...config, ...patch } });
  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    setError("");
    try {
      await fn();
      onClose();
      onSaved();
    } catch (e) {
      setError(errorText(e));
      setBusy(false);
    }
  };
  const windows: Array<[string, string]> = [
    ...filters.filter((f) => f.type === "date_window").map((f): [string, string] => [`$filters.${f.key}`, `Follows the "${f.label}" filter`]),
    ...WINDOWS.map((w): [string, string] => [w, windowLabel(w)]),
  ];
  const multi = draft.type === "timeseries" && Array.isArray(config.series) && config.series.length > 0;
  return (
    <form
      onSubmit={(e) => { e.preventDefault(); void run(() => analyticsRequest(project, `/widgets/${widget.id}`, "PUT", draft)); }}
      className="space-y-3 border-t border-border pt-3"
    >
      <div className="grid gap-2" style={{ gridTemplateColumns: "repeat(auto-fit,minmax(150px,1fr))" }}>
        <Field name="Widget title" value={draft.title} set={(title) => setDraft({ ...draft, title })} />
        <Choice name="Period" value={config.window || "24h"} set={(window) => change({ window })} options={windows} />
        {draft.type === "timeseries" && (
          <Choice name="One point per" value={config.interval || "day"} set={(interval) => change({ interval })}
            options={["minute", "hour", "day", "week", "month"].map((v) => [v, v[0].toUpperCase() + v.slice(1)])} />
        )}
        {["top", "breakdown", "table"].includes(draft.type) && (
          <Field name="Group by" value={config.by} set={(by) => change({ by })} options={["app", "topic", "source", ...lists.fields]} />
        )}
        {!["top", "breakdown", "feed"].includes(draft.type) && (
          <Choice name="Show as" value={config.format || "number"} set={(format) => change({ format })}
            options={[["number", "Number"], ["compact", "Short number (1.2K)"], ["currency", "Money"], ["percent", "Percent"]]} />
        )}
        {config.format === "percent" && (
          <Choice name="Percent values are" value={config.percent_input || "fraction"} set={(percent_input) => change({ percent_input })}
            options={[["fraction", "Fractions (0.25 is 25%)"], ["points", "Points (25 is 25%)"]]} />
        )}
      </div>
      {!multi && <MetricFields config={config} lists={lists} calculations={CALCULATIONS[draft.type]} set={(next) => setDraft({ ...draft, config: next })} />}
      {draft.type === "stat" && (
        <label className="flex items-center gap-2 text-sm text-text-muted">
          <input type="checkbox" checked={config.comparison === "previous_period"} onChange={(e) => change({ comparison: e.target.checked ? "previous_period" : undefined })} />
          Compare with the period before
        </label>
      )}
      {draft.type === "timeseries" && (
        <SeriesFields
          metrics={lists.metrics}
          series={Array.isArray(config.series) ? config.series : []}
          set={(series) => change({ series: series.length ? series : undefined })}
        />
      )}
      <details className="text-xs text-text-dim">
        <summary className="cursor-pointer">More</summary>
        <div className="mt-2" style={{ maxWidth: 260 }}>
          <Field name="Timezone for days, weeks and months" value={config.timezone} placeholder="UTC" options={timezones()} set={(timezone) => change({ timezone: timezone || undefined })} />
        </div>
      </details>
      <Problem text={error} />
      <div className="flex flex-wrap items-center gap-2">
        <button className={primary} disabled={busy}>Save widget</button>
        <button type="button" className={button} onClick={onClose}>
          Cancel
        </button>
        <span className="ml-auto">
          <ConfirmButton label="Delete widget" question="Remove it from this dashboard?" onConfirm={() => void run(() => analyticsRequest(project, `/widgets/${widget.id}`, "DELETE"))} />
        </span>
      </div>
    </form>
  );
}

function timezones(): string[] {
  const all = (Intl as any).supportedValuesOf;
  return typeof all === "function" ? ["UTC", ...all("timeZone")] : ["UTC"];
}

export function ObjectiveEditor({
  project,
  objective,
  onClose,
  onSaved,
}: {
  project: string;
  objective: any;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [draft, setDraft] = useState<any>(() => structuredClone(objective)),
    [error, setError] = useState("");
  const lists = useLists(project);
  const update = (i: number, patch: any) =>
    setDraft({
      ...draft,
      targets: draft.targets.map((t: any, j: number) =>
        i === j ? { ...t, ...patch } : t,
      ),
    });
  return (
    <form
      className="space-y-3 border-b border-border p-3"
      onSubmit={async (e) => {
        e.preventDefault();
        if (
          draft.targets.some(
            (t: any) => t.target_value === "" || t.target_value == null,
          )
        ) {
          setError("Target values are required");
          return;
        }
        try {
          await analyticsRequest(
            project,
            `/objectives/${draft.id}`,
            "PUT",
            draft,
          );
          onClose();
          onSaved();
        } catch (e) {
          setError(String(e));
        }
      }}
    >
      <Field
        name="Objective name"
        value={draft.name}
        set={(name) => setDraft({ ...draft, name })}
      />
      {draft.targets.map((t: any, i: number) => (
        <fieldset className="space-y-2 border border-border p-2" key={t.id}>
          <legend>{t.name}</legend>
          <div className="grid gap-2" style={{ gridTemplateColumns: "repeat(auto-fit,minmax(170px,1fr))" }}>
            <Field
              name="Target name"
              value={t.name}
              set={(name) => update(i, { name })}
            />
            <Field
              name="Target value"
              type="number"
              value={t.target_value}
              set={(v) =>
                update(i, { target_value: v === "" ? null : Number(v) })
              }
            />
            <Choice name="Direction" value={t.direction} set={(direction) => update(i, { direction })} options={[["at_least", "At least"], ["at_most", "At most"]]} />
            <Choice name="Unit" value={t.unit} set={(unit) => update(i, { unit })} options={[["count", "Count"], ["money", "Money"], ["percent", "Percent"], ["number", "Number"]]} />
            {t.unit === "money" && (
              <Field
                name="Target currency"
                value={t.currency}
                set={(currency) =>
                  update(i, { currency: currency.toUpperCase() })
                }
              />
            )}
            <Field
              name="Period start (UTC)"
              type="datetime-local"
              value={new Date(t.period_start).toISOString().slice(0, 16)}
              set={(v) => {
                const ms = Date.parse(v + "Z");
                if (Number.isFinite(ms)) update(i, { period_start: ms });
              }}
            />
            <Field
              name="Period end exclusive (UTC)"
              type="datetime-local"
              value={new Date(t.period_end).toISOString().slice(0, 16)}
              set={(v) => {
                const ms = Date.parse(v + "Z");
                if (Number.isFinite(ms)) update(i, { period_end: ms });
              }}
            />
          </div>
          <MetricFields
            config={t.query}
            lists={lists}
            set={(query) => update(i, { query })}
          />
          <button
            type="button"
            className={button}
            disabled={draft.targets.length === 1}
            onClick={() =>
              setDraft({
                ...draft,
                targets: draft.targets.filter((_: any, j: number) => j !== i),
              })
            }
          >
            Retire target
          </button>
        </fieldset>
      ))}
      {error && (
        <p role="alert" className="text-error">
          {error}
        </p>
      )}
      <button className={primary}>Save objective</button>{" "}
      <button type="button" className={button} onClick={onClose}>
        Cancel
      </button>
      <p className="text-xs text-text-dim">
        Percent targets use percentage points: 25 means 25%.
      </p>
    </form>
  );
}
const SECTIONS = [
  ["retention", "Data retention"], ["past events", "Past events"], ["FX rates", "Exchange rates"],
  ["references", "Reference sets"], ["financial", "Financial reporting"],
] as const;

export function ManagementTab({ project }: { project: string }) {
  const [tab, setTab] = useState<(typeof SECTIONS)[number][0]>("retention"),
    [error, setError] = useState(""),
    [status, setStatus] = useState("");
  const [sets, setSets] = useState<any[]>([]),
    [set, setSet] = useState(""),
    [values, setValues] = useState<any[]>([]),
    [search, setSearch] = useState(""),
    [cursor, setCursor] = useState(0),
    [total, setTotal] = useState(0);
  const [key, setKey] = useState(""),
    [label, setLabel] = useState(""),
    [value, setValue] = useState(""),
    [valueStatus, setValueStatus] = useState("active");
  const [rates, setRates] = useState<any[]>([]),
    [base, setBase] = useState("USD"),
    [quote, setQuote] = useState("EUR"),
    [date, setDate] = useState(new Date().toISOString().slice(0, 10)),
    [rate, setRate] = useState("");
  const [policy, setPolicy] = useState({
      event_days: 0,
      diagnostic_days: 30,
      archive_days: 30,
    }),
    [health, setHealth] = useState<any>(null),
    [archiveID, setArchiveID] = useState("");
  const run = async (fn: () => Promise<void>) => {
    setError("");
    setStatus("");
    try {
      await fn();
    } catch (e) {
      setError(String(e));
    }
  };
  const loadSets = useCallback(async () => {
    const data = await analyticsRequest(project, "/references");
    setSets(data.sets ?? []);
  }, [project]);
  useEffect(() => {
    let active = true;
    Promise.all([
      loadSets(),
      analyticsRequest(project, "/fx-rates"),
      analyticsRequest(project, "/retention"),
      analyticsRequest(project, "/diagnostics"),
    ])
      .then(([, fx, p, h]) => {
        if (active) {
          setRates(fx.rates ?? []);
          setPolicy(p);
          setHealth(h);
        }
      })
      .catch((e) => {
        if (active) setError(String(e));
      });
    return () => {
      active = false;
    };
  }, [project, loadSets]);
  useEffect(() => {
    if (!set) {
      setValues([]);
      return;
    }
    let active = true;
    analyticsRequest(
      project,
      `/references?reference_set=${encodeURIComponent(set)}&search=${encodeURIComponent(search)}`,
    )
      .then((d) => {
        if (active) {
          setValues(d.values);
          setCursor(d.next_cursor);
          setTotal(d.total);
        }
      })
      .catch((e) => {
        if (active) setError(String(e));
      });
    return () => {
      active = false;
    };
  }, [project, set, search]);
  return (
    <section className="flex-1 overflow-auto p-4 space-y-4">
      <nav aria-label="Manage" className="flex flex-wrap gap-2">
        {SECTIONS.map(([key, label]) => (
          <button
            key={key}
            type="button"
            aria-current={tab === key ? "page" : undefined}
            onClick={() => { setTab(key); setError(""); setStatus(""); }}
            className={"px-3 py-1 text-sm rounded " + (tab === key ? "bg-bg-hover text-text font-medium" : "text-text-muted hover:text-text")}
          >
            {label}
          </button>
        ))}
      </nav>
      {error && (
        <p role="alert" className="text-error">
          {error}
        </p>
      )}
      {status && <p role="status">{status}</p>}
      {tab === "references" && (
        <>
          <h3 className="text-text font-medium">Reference sets</h3>
          <p className="text-sm text-text-dim">
            Readable names for values your events carry, such as sites or plans.
          </p>
          <form
            className="flex flex-wrap gap-2 items-end"
            onSubmit={(e) => {
              e.preventDefault();
              void run(async () => {
                await analyticsRequest(project, "/references", "POST", {
                  key,
                  label,
                });
                await loadSets();
                setSet(key);
                setStatus("Reference set saved");
              });
            }}
          >
            <Field name="Set key" value={key} set={setKey} />
            <Field name="Set label" value={label} set={setLabel} />
            <button className={primary}>Save set</button>
          </form>
          <select
            aria-label="Reference set"
            className={input}
            value={set}
            onChange={(e) => {
              setSet(e.target.value);
              setValue("");
            }}
          >
            <option value="">Choose a set</option>
            {sets.map((s) => (
              <option key={s.key} value={s.key}>
                {s.label}
              </option>
            ))}
          </select>
          {set && (
            <>
              <Field name="Search values" value={search} set={setSearch} />
              <form
                className="flex flex-wrap gap-2 items-end"
                onSubmit={(e) => {
                  e.preventDefault();
                  void run(async () => {
                    await analyticsRequest(project, "/references", "POST", {
                      reference_set: set,
                      value,
                      label,
                      status: valueStatus,
                    });
                    const data = await analyticsRequest(
                      project,
                      `/references?reference_set=${encodeURIComponent(set)}`,
                    );
                    setValues(data.values);
                    setTotal(data.total);
                    setCursor(data.next_cursor);
                    setStatus("Reference value saved");
                  });
                }}
              >
                <Field name="Value" value={value} set={setValue} />
                <Field name="Value label" value={label} set={setLabel} />
                <select
                  aria-label="Value status"
                  className={input}
                  value={valueStatus}
                  onChange={(e) => setValueStatus(e.target.value)}
                >
                  <option value="active">Active</option>
                  <option value="inactive">Inactive</option>
                </select>
                <button className={primary}>Save value</button>
              </form>
              <p>
                {values.length} of {total} values
              </p>
              <ul>
                {values.map((v) => (
                  <li key={v.id}>
                    <button
                      className="py-1 text-sm"
                      onClick={() => {
                        setValue(v.value);
                        setLabel(v.label);
                        setValueStatus(v.status);
                      }}
                    >
                      {v.label} · {v.value} · {v.status}
                    </button>
                  </li>
                ))}
              </ul>
              {cursor > 0 && (
                <button
                  className={button}
                  onClick={() =>
                    void run(async () => {
                      const data = await analyticsRequest(
                        project,
                        `/references?reference_set=${encodeURIComponent(set)}&after=${cursor}&search=${encodeURIComponent(search)}`,
                      );
                      setValues((prev) => [...prev, ...data.values]);
                      setCursor(data.next_cursor);
                    })
                  }
                >
                  Load more
                </button>
              )}
            </>
          )}
        </>
      )}
      {tab === "past events" && <HistoryLoads project={project} />}
      {tab === "financial" && <FinancialRefresh project={project} />}
      {tab === "FX rates" && (
        <>
          <h3 className="text-text font-medium">Exchange rates</h3>
          <p className="text-sm text-text-dim">
            Used to convert amounts. Saving a rate for a date that has one adds a revision; the
            earlier one stays on record.
          </p>
          <form
            className="flex flex-wrap items-end gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              if (!rate.trim()) {
                setError("Rate is required");
                return;
              }
              void run(async () => {
                await analyticsRequest(project, "/fx-rates", "POST", {
                  base_currency: base,
                  quote_currency: quote,
                  as_of: Date.parse(date + "T00:00:00Z"),
                  rate: Number(rate),
                  source: "manual",
                });
                const d = await analyticsRequest(project, "/fx-rates");
                setRates(d.rates);
                setStatus("Rate revision saved");
              });
            }}
          >
            <Field name="Base currency" value={base} set={setBase} />
            <Field name="Quote currency" value={quote} set={setQuote} />
            <Field
              name="Effective date (UTC)"
              type="date"
              value={date}
              set={setDate}
            />
            <Field name="Rate" type="number" value={rate} set={setRate} />
            <button className={primary}>Save rate</button>
          </form>
          <table className="w-full text-sm">
            <thead>
              <tr className="text-left text-text-dim text-xs">
                <th>Pair</th>
                <th>Date</th>
                <th>Rate</th>
                <th>Revision</th>
              </tr>
            </thead>
            <tbody>
              {rates.map((r) => (
                <tr key={r.id} className="border-t border-border">
                  <td>
                    {r.base_currency}/{r.quote_currency}
                  </td>
                  <td>{new Date(r.as_of).toISOString().slice(0, 10)}</td>
                  <td>{r.rate}</td>
                  <td>{r.revision_id}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
      {tab === "retention" && (
        <>
          <h3 className="text-text font-medium">Data retention</h3>
          <p className="text-sm text-text-dim">
            Events are kept for good unless you set a number of days. Expired events wait in an
            archive, where they can be restored, and are deleted when the archive period ends.
            Daily totals built from them stay.
          </p>
          <form
            className="flex flex-wrap items-end gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              void run(async () => {
                setPolicy(
                  await analyticsRequest(project, "/retention", "PUT", policy),
                );
                setStatus("Retention policy saved");
              });
            }}
          >
            {(
              [
                ["event_days", "Keep events for (days, 0 keeps all)"],
                ["diagnostic_days", "Keep diagnostics for (days)"],
                ["archive_days", "Keep the archive for (days)"],
              ] as const
            ).map(([key, label]) => (
              <Field
                key={key}
                name={label}
                type="number"
                value={policy[key]}
                set={(v) =>
                  setPolicy({ ...policy, [key]: v === "" ? NaN : Number(v) })
                }
              />
            ))}
            <button className={primary}>Save retention</button>
          </form>
          <form
            className="flex items-end gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              void run(async () => {
                await analyticsRequest(project, "/archive/restore", "POST", {
                  id: Number(archiveID),
                });
                setStatus("Archived event restored");
              });
            }}
          >
            <Field
              name="Archived event ID"
              type="number"
              value={archiveID}
              set={setArchiveID}
            />
            <button className={button}>Restore event</button>
          </form>
          <details className="text-sm space-y-3">
          <summary className="cursor-pointer text-text-dim">Diagnostics</summary>
          {health && (
            <dl className="grid gap-3 text-sm" style={{ gridTemplateColumns: "repeat(auto-fit,minmax(180px,1fr))" }}>
              {Object.entries(health).map(([key, value]) => (
                <div key={key}>
                  <dt className="text-text-dim">{key.replaceAll("_", " ")}</dt>
                  <dd>{String(value)}</dd>
                </div>
              ))}
            </dl>
          )}
          <button
            className={button}
            onClick={() =>
              void run(async () =>
                setHealth(await analyticsRequest(project, "/diagnostics")),
              )
            }
          >
            Refresh diagnostics
          </button>
          </details>
        </>
      )}
    </section>
  );
}

type SeriesEntry = { metric?: string; label?: string; style?: "bar" | "line"; [key: string]: unknown };

// Several series on one chart: each a saved metric shown as bars or a line.
// With no entries the widget charts its own single series as before.
function SeriesFields({ series, metrics, set }: { series: SeriesEntry[]; metrics: Metric[]; set: (s: SeriesEntry[]) => void }) {
  const update = (i: number, patch: Partial<SeriesEntry>) =>
    set(series.map((entry, j) => (j === i ? { ...entry, ...patch } : entry)));
  return (
    <fieldset className="space-y-2 text-xs text-text-dim">
      <legend>Compare several saved metrics on this chart</legend>
      {series.map((entry, i) => (
        <div key={i} className="flex flex-wrap items-end gap-2">
          {entry.metric !== undefined || !entry.topic
            ? <Choice name="Metric" value={entry.metric} set={(metric) => update(i, { metric })} options={metrics.map((m) => [m.key, m.label || m.key])} />
            : <span className="py-1 text-sm text-text-muted">{String(entry.topic)}</span>}
          <Field name="Label" value={entry.label} set={(label) => update(i, { label })} />
          <label className="flex flex-col gap-1">
            Style
            <select aria-label="Style" className={input} value={entry.style || "line"} onChange={(e) => update(i, { style: e.target.value as "bar" | "line" })}>
              <option value="bar">Bars</option>
              <option value="line">Line</option>
            </select>
          </label>
          <button type="button" className={button} onClick={() => set(series.filter((_, j) => j !== i))}>
            Remove
          </button>
        </div>
      ))}
      {!metrics.length && !series.length && <p>This project has no saved metrics yet.</p>}
      {series.length < 8 && metrics.length > 0 && (
        <button type="button" className={button} onClick={() => set([...series, { metric: metrics[0].key, style: series.length ? "line" : "bar" }])}>
          Add series
        </button>
      )}
    </fieldset>
  );
}
