// The Analytics panel: Overview, Dashboards and Objectives to read, then the
// tabs that set the app up. Each reloads as events land on the app bus.
import { useCallback, useEffect, useRef, useState } from "react";
import { Archive, Pencil, Plus, RefreshCw } from "lucide-react";
import { useAppEvents } from "./use-app-events";
import { useLiveRefresh } from "./use-live-refresh";
import { financialStateLabel } from "./FinancialRefresh";
import { ManagementTab, ObjectiveEditor, analyticsRequest } from "./Management";
import {
  formatObjectivePeriod,
  formatObjectiveValue,
  objectiveMonthBounds,
  objectiveProgressWidth,
  scopedAppURL,
} from "./dashboard-ui";
import DashboardsTab from "./Dashboards";
import Overview from "./Overview";
import { ConfirmButton, Empty, fmt, relTime } from "./parts";
import type { Dimensions, EventIngestPolicy, EventPropertySpec, EventSpec, EventViolation, Objective, ObjectiveMetricQuery, ObjectiveTarget } from "./types";

const API = "/api/apps/analytics";

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}

function ChartIcon() {
  return (
    <svg
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M3 3v18h18" />
      <path d="M7 14l4-4 3 3 5-6" />
    </svg>
  );
}

interface EventDecl {
  name: string;
  description?: string;
  dynamic?: boolean;
}

interface WriteKey {
  id: number;
  key: string;
  site: string;
  project_id: string;
  allowed_origins?: string[];
  created_at: number;
  revoked_at?: number;
  last_used_ts?: number;
  event_count: number;
}

function CopyButton({ text, label }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setDone(true);
      setTimeout(() => setDone(false), 1500);
    } catch {
      /* clipboard blocked (insecure context) — no-op */
    }
  };
  return (
    <button
      onClick={copy}
      className={
        "px-2 py-1 text-xs rounded border whitespace-nowrap " +
        (done
          ? "border-success text-success"
          : "border-border text-text-muted hover:text-text")
      }
    >
      {done ? "Copied" : label || "Copy"}
    </button>
  );
}

function currentMonth(): string {
  const now = new Date();
  return `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, "0")}`;
}

const NUMERIC_OBJECTIVE_AGGREGATIONS: ObjectiveMetricQuery["aggregation"][] = [
  "sum",
  "sum_money",
  "average",
  "min",
  "max",
  "latest",
  "change",
];

function ObjectivesTab({ projectId }: { projectId: string }) {
  const [objectives, setObjectives] = useState<Objective[]>([]);
  const [dims, setDims] = useState<Dimensions>({ apps: [], topics: [] });
  const [showForm, setShowForm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [refreshingId, setRefreshingId] = useState(0);
  const [editing, setEditing] = useState(0);
  const [err, setErr] = useState("");
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [targetName, setTargetName] = useState("");
  const [targetValue, setTargetValue] = useState("");
  const [unit, setUnit] = useState<ObjectiveTarget["unit"]>("count");
  const [currency, setCurrency] = useState("USD");
  const [direction, setDirection] =
    useState<ObjectiveTarget["direction"]>("at_least");
  const [month, setMonth] = useState(currentMonth());
  const [aggregation, setAggregation] =
    useState<ObjectiveMetricQuery["aggregation"]>("count");
  const [app, setApp] = useState("");
  const [topic, setTopic] = useState("");
  const [value, setValue] = useState("props.amount_usd");
  const [by, setBy] = useState("session_id");
  const [currencyField, setCurrencyField] = useState("props.currency");
  const [amountUnit, setAmountUnit] = useState<"minor" | "major">("minor");
  const [rateDateField, setRateDateField] = useState("props.accounting_date");
  const [whereKey, setWhereKey] = useState("");
  const [whereValue, setWhereValue] = useState("");

  const scopedURL = useCallback(
    (path: string) => scopedAppURL(path, projectId),
    [projectId],
  );

  const load = useCallback(async () => {
    setErr("");
    try {
      const r = await fetch(scopedURL(`${API}/objectives`), {
        credentials: "same-origin",
      });
      if (!r.ok) throw new Error((await r.text()) || `Objectives ${r.status}`);
      setObjectives((await r.json()).objectives ?? []);
    } catch (e) {
      setErr((e as Error).message);
    }
  }, [scopedURL]);

  useEffect(() => {
    load();
    fetch(scopedURL(`${API}/dimensions`), { credentials: "same-origin" })
      .then((r) => (r.ok ? r.json() : { apps: [], topics: [] }))
      .then((d) => setDims({ apps: d.apps ?? [], topics: d.topics ?? [] }))
      .catch(() => {});
  }, [load, scopedURL]);

  const queueObjectiveLoad = useLiveRefresh(load);
  useAppEvents("analytics", projectId, queueObjectiveLoad);

  const resetForm = () => {
    setName("");
    setDescription("");
    setTargetName("");
    setTargetValue("");
    setUnit("count");
    setCurrency("USD");
    setDirection("at_least");
    setMonth(currentMonth());
    setAggregation("count");
    setApp("");
    setTopic("");
    setValue("props.amount_usd");
    setBy("session_id");
    setCurrencyField("props.currency");
    setAmountUnit("minor");
    setRateDateField("props.accounting_date");
    setWhereKey("");
    setWhereValue("");
  };

  const create = async () => {
    setErr("");
    const numericTarget = Number(targetValue);
    if (
      !name.trim() ||
      !targetName.trim() ||
      !targetValue.trim() ||
      !Number.isFinite(numericTarget)
    ) {
      setErr("Objective name, target name and target value are required.");
      return;
    }
    let bounds: { start: number; end: number };
    try {
      bounds = objectiveMonthBounds(month);
    } catch (e) {
      setErr((e as Error).message);
      return;
    }
    const query: ObjectiveMetricQuery = { aggregation };
    if (app.trim()) query.app = app.trim();
    if (topic.trim()) query.topic = topic.trim();
    if (NUMERIC_OBJECTIVE_AGGREGATIONS.includes(aggregation))
      query.value = value.trim();
    if (aggregation === "sum_money") {
      query.currency_field = currencyField.trim();
      query.reporting_currency = currency.trim().toUpperCase();
      query.amount_unit = amountUnit;
      if (rateDateField.trim()) query.rate_date_field = rateDateField.trim();
    }
    if (aggregation === "distinct") query.by = by.trim();
    if (whereKey.trim() && whereValue.trim())
      query.where = { [whereKey.trim()]: whereValue.trim() };
    setBusy(true);
    try {
      const r = await fetch(scopedURL(`${API}/objectives`), {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          name: name.trim(),
          description: description.trim(),
          status: "active",
          targets: [
            {
              name: targetName.trim(),
              metric_key:
                aggregation === "sum_money"
                  ? "money_sum"
                  : aggregation === "distinct"
                    ? "custom_distinct"
                    : aggregation === "count"
                      ? "custom_count"
                      : `custom_${aggregation}`,
              target_value: numericTarget,
              unit,
              currency: unit === "money" ? currency.trim().toUpperCase() : "",
              direction,
              period_start: bounds.start,
              period_end: bounds.end,
              timezone: "UTC",
              query,
            },
          ],
        }),
      });
      if (!r.ok) throw new Error((await r.text()) || `Create ${r.status}`);
      resetForm();
      setShowForm(false);
      await load();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const refreshObjective = async (id: number) => {
    setRefreshingId(id);
    setErr("");
    try {
      const r = await fetch(scopedURL(`${API}/financial-refresh`), {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ objective_id: id }),
      });
      if (!r.ok) throw new Error((await r.text()) || `Refresh ${r.status}`);
      await load();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setRefreshingId(0);
    }
  };

  const archive = async (id: number) => {
    setErr("");
    try {
      const r = await fetch(scopedURL(`${API}/objectives/${id}`), {
        method: "DELETE",
        credentials: "same-origin",
      });
      if (!r.ok) throw new Error((await r.text()) || `Archive ${r.status}`);
      await load();
    } catch (e) {
      setErr((e as Error).message);
    }
  };

  const inputCls =
    "bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text";
  const labelCls = "flex flex-col gap-1 text-xs text-text-dim";

  return (
    <div className="flex-1 overflow-auto">
      <div className="flex items-center gap-3 border-b border-border px-4 py-3">
        <div>
          <div className="text-text font-medium">Objectives</div>
          <div className="text-text-dim text-xs">
            {objectives.length}{" "}
            {objectives.length === 1 ? "objective" : "objectives"}
          </div>
        </div>
        {err && <span className="text-error text-xs truncate">{err}</span>}
        <button
          onClick={() => setShowForm((v) => !v)}
          className="ml-auto px-3 py-1.5 text-sm border border-accent rounded text-accent hover:text-text flex items-center gap-1.5"
        >
          {!showForm && <Plus size={14} aria-hidden="true" />}
          {showForm ? "Cancel" : "New objective"}
        </button>
      </div>

      {showForm && (
        <section className="border-b border-border px-4 py-4">
          <div
            className="grid gap-3"
            style={{
              gridTemplateColumns: "repeat(auto-fit, minmax(190px, 1fr))",
            }}
          >
            <label className={labelCls}>
              Objective name
              <input
                className={inputCls}
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </label>
            <label className={labelCls}>
              Target name
              <input
                className={inputCls}
                value={targetName}
                onChange={(e) => setTargetName(e.target.value)}
              />
            </label>
            <label className={labelCls}>
              Month
              <input
                type="month"
                className={inputCls}
                value={month}
                onChange={(e) => setMonth(e.target.value)}
              />
            </label>
            <label className={labelCls}>
              Aggregation
              <select
                className={inputCls}
                value={aggregation}
                onChange={(e) => {
                  const next = e.target
                    .value as ObjectiveMetricQuery["aggregation"];
                  setAggregation(next);
                  if (next === "sum_money") setUnit("money");
                }}
              >
                <option value="count">Count</option>
                <option value="distinct">Distinct</option>
                <option value="sum">Sum</option>
                <option value="sum_money">Money total</option>
                <option value="average">Average</option>
                <option value="min">Minimum</option>
                <option value="max">Maximum</option>
                <option value="latest">Latest</option>
                <option value="change">Change</option>
              </select>
            </label>
            <label className={labelCls}>
              App
              <input
                list="objective-apps"
                className={inputCls}
                value={app}
                onChange={(e) => setApp(e.target.value)}
              />
              <datalist id="objective-apps">
                {dims.apps.map((v) => (
                  <option key={v} value={v} />
                ))}
              </datalist>
            </label>
            <label className={labelCls}>
              Event topic
              <input
                list="objective-topics"
                className={inputCls}
                value={topic}
                onChange={(e) => setTopic(e.target.value)}
              />
              <datalist id="objective-topics">
                {dims.topics.map((v) => (
                  <option key={v} value={v} />
                ))}
              </datalist>
            </label>
            {NUMERIC_OBJECTIVE_AGGREGATIONS.includes(aggregation) && (
              <label className={labelCls}>
                Value field
                <input
                  className={inputCls}
                  value={value}
                  onChange={(e) => setValue(e.target.value)}
                />
              </label>
            )}
            {aggregation === "distinct" && (
              <label className={labelCls}>
                Distinct field
                <input
                  className={inputCls}
                  value={by}
                  onChange={(e) => setBy(e.target.value)}
                />
              </label>
            )}
            {aggregation === "sum_money" && (
              <>
                <label className={labelCls}>
                  Currency field
                  <input
                    className={inputCls}
                    value={currencyField}
                    onChange={(e) => setCurrencyField(e.target.value)}
                  />
                </label>
                <label className={labelCls}>
                  Amount unit
                  <select
                    className={inputCls}
                    value={amountUnit}
                    onChange={(e) =>
                      setAmountUnit(e.target.value as "minor" | "major")
                    }
                  >
                    <option value="minor">Minor (cents)</option>
                    <option value="major">Major</option>
                  </select>
                </label>
                <label className={labelCls}>
                  FX date field
                  <input
                    className={inputCls}
                    placeholder="Uses event time when blank"
                    value={rateDateField}
                    onChange={(e) => setRateDateField(e.target.value)}
                  />
                </label>
              </>
            )}
            <label className={labelCls}>
              Target value
              <input
                type="number"
                step="any"
                className={inputCls}
                value={targetValue}
                onChange={(e) => setTargetValue(e.target.value)}
              />
            </label>
            <label className={labelCls}>
              Direction
              <select
                className={inputCls}
                value={direction}
                onChange={(e) =>
                  setDirection(e.target.value as ObjectiveTarget["direction"])
                }
              >
                <option value="at_least">At least</option>
                <option value="at_most">At most</option>
              </select>
            </label>
            <label className={labelCls}>
              Unit
              <select
                className={inputCls}
                value={unit}
                onChange={(e) =>
                  setUnit(e.target.value as ObjectiveTarget["unit"])
                }
              >
                <option value="count">Count</option>
                <option value="money">Money</option>
                <option value="percent">Percent</option>
                <option value="number">Number</option>
              </select>
            </label>
            {unit === "money" && (
              <label className={labelCls}>
                Currency
                <input
                  className={inputCls}
                  maxLength={3}
                  value={currency}
                  onChange={(e) => setCurrency(e.target.value)}
                />
              </label>
            )}
            <label className={labelCls}>
              Property filter
              <input
                className={inputCls}
                placeholder="props.site"
                value={whereKey}
                onChange={(e) => setWhereKey(e.target.value)}
              />
            </label>
            <label className={labelCls}>
              Filter value
              <input
                className={inputCls}
                value={whereValue}
                onChange={(e) => setWhereValue(e.target.value)}
              />
            </label>
          </div>
          <label className={`${labelCls} mt-3`}>
            Description
            <textarea
              className={inputCls}
              rows={2}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
            />
          </label>
          <div className="flex justify-end mt-3">
            <button
              disabled={busy}
              onClick={create}
              className="px-4 py-1.5 text-sm bg-accent text-bg rounded disabled:opacity-50"
            >
              {busy ? "Creating…" : "Create objective"}
            </button>
          </div>
        </section>
      )}

      <main className="px-4 py-4 flex flex-col gap-3">
        {!objectives.length ? (
          <Empty label="No objectives yet. An objective follows one number towards a monthly target." />
        ) : (
          objectives.map((objective) => (
            <section
              key={objective.id}
              className="border border-border rounded overflow-hidden"
            >
              <div className="flex items-center gap-3 px-3 py-2 border-b border-border">
                <div className="min-w-0">
                  <div className="text-text font-medium truncate">
                    {objective.name}
                  </div>
                  {objective.description && (
                    <div className="text-text-dim text-xs truncate">
                      {objective.description}
                    </div>
                  )}
                </div>
                <span className="text-text-dim text-xs">
                  {objective.status}
                </span>
                <button
                  aria-label="Edit objective"
                  title="Edit objective"
                  onClick={() => setEditing(editing === objective.id ? 0 : objective.id)}
                  className="ml-auto w-8 h-8 inline-flex items-center justify-center border border-border rounded text-text-muted hover:text-text"
                >
                  <Pencil size={14} />
                </button>
                <button
                  aria-label="Refresh progress"
                  title="Refresh progress"
                  disabled={refreshingId === objective.id}
                  onClick={() => refreshObjective(objective.id)}
                  className="w-8 h-8 inline-flex items-center justify-center border border-border rounded text-text-muted hover:text-text disabled:opacity-50"
                >
                  <RefreshCw
                    size={14}
                    className={
                      refreshingId === objective.id ? "animate-spin" : ""
                    }
                  />
                </button>
                <ConfirmButton
                  label="Archive objective"
                  question="Stop following this objective?"
                  onConfirm={() => archive(objective.id)}
                  className="w-8 h-8 inline-flex items-center justify-center border border-border rounded text-text-muted hover:text-error"
                >
                  <Archive size={14} />
                </ConfirmButton>
              </div>
              {editing === objective.id && (
                <ObjectiveEditor
                  project={projectId}
                  objective={objective}
                  onClose={() => setEditing(0)}
                  onSaved={load}
                />
              )}
              {objective.targets.map((target) => {
                const p = target.last_progress;
                const actual = p?.actual_value;
                const width = objectiveProgressWidth(p?.progress_percent);
                return (
                  <div
                    key={target.id}
                    className="px-3 py-3 border-t first:border-t-0 border-border"
                  >
                    <div className="flex items-start gap-4 flex-wrap">
                      <div className="flex-1" style={{ minWidth: "220px" }}>
                        <div className="flex items-center gap-2">
                          <span className="text-text text-sm font-medium">
                            {target.name}
                          </span>
                          {p?.achieved && (
                            <span className="text-success text-xs">
                              Achieved
                            </span>
                          )}
                          {p?.status === "error" && (
                            <span className="text-error text-xs">Stale</span>
                          )}
                        </div>
                        <div className="text-text-dim text-xs mt-0.5">
                          {[
                            target.query.app,
                            target.query.topic,
                            target.query.value ||
                              target.query.by ||
                              target.query.aggregation,
                          ]
                            .filter(Boolean)
                            .join(" · ")}
                        </div>
                      </div>
                      <div className="text-right tabular-nums">
                        <div className="text-text font-semibold">
                          {actual == null
                            ? "—"
                            : formatObjectiveValue(
                                actual,
                                target.unit,
                                target.currency,
                              )}
                        </div>
                        <div className="text-text-dim text-xs">
                          {target.direction === "at_least" ? "of" : "limit"}{" "}
                          {formatObjectiveValue(
                            target.target_value,
                            target.unit,
                            target.currency,
                          )}
                        </div>
                      </div>
                    </div>
                    <div
                      className="bg-bg-input rounded overflow-hidden mt-2"
                      style={{ height: "6px" }}
                    >
                      <div
                        className={
                          p?.status === "error"
                            ? "h-full bg-error"
                            : p?.achieved
                              ? "h-full bg-success"
                              : "h-full bg-accent"
                        }
                        style={{ width: `${width}%` }}
                      />
                    </div>
                    <div className="flex items-center justify-between text-text-dim text-xs mt-1">
                      <span>
                        {formatObjectivePeriod(
                          target.period_start,
                          target.period_end,
                          target.timezone,
                        )}
                      </span>
                      <span>
                        {p?.error ||
                          (p?.measured_at
                            ? `${financialStateLabel(p.freshness)} · Updated ${relTime(p.measured_at)}${target.unit === "money" && !p.data_verified ? " · Source completeness unverified" : ""}`
                            : "Not measured")}
                      </span>
                    </div>
                  </div>
                );
              })}
            </section>
          ))
        )}
      </main>
    </div>
  );
}

// TrackingTab — mint/copy public write keys and the static-site snippet.
// All routes are authenticated (dashboard session cookie travels with
// credentials: same-origin). The snippet points at this server's origin.
function TrackingTab({ projectId }: { projectId: string }) {
  const [keys, setKeys] = useState<WriteKey[]>([]);
  const [site, setSite] = useState("");
  const [origins, setOrigins] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  const load = useCallback(async () => {
    try {
      const r = await fetch(
        `${API}/keys?project_id=${encodeURIComponent(projectId)}`,
        {
          credentials: "same-origin",
        },
      );
      if (r.ok) setKeys((await r.json()).keys ?? []);
      else setErr(`keys ${r.status}`);
    } catch (e) {
      setErr((e as Error).message);
    }
  }, [projectId]);

  useEffect(() => {
    load();
  }, [load]);

  const create = async () => {
    const s = site.trim();
    if (!s) return;
    setBusy(true);
    setErr("");
    try {
      const r = await fetch(scopedAppURL(`${API}/keys`, projectId), {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          site: s,
          project_id: projectId,
          allowed_origins: origins
            .split(",")
            .map((s) => s.trim())
            .filter(Boolean),
        }),
      });
      if (r.ok) {
        setSite("");
        load();
      } else {
        setErr("create: " + (await r.text()));
      }
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const revoke = async (id: number) => {
    try {
      const response = await fetch(
        scopedAppURL(`${API}/keys/revoke`, projectId),
        {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ id, project_id: projectId }),
        },
      );
      if (!response.ok) throw new Error(await response.text());
      load();
    } catch (e) {
      setErr((e as Error).message);
    }
  };

  const active = keys.filter((k) => !k.revoked_at);
  const origin = typeof window !== "undefined" ? window.location.origin : "";
  const tagURL = `${origin}/api/apps/analytics/ui/tag.js`;
  const featured = active[0];
  const snippet = featured
    ? `<script async src="${tagURL}" data-key="${featured.key}"></script>`
    : "";

  return (
    <div className="flex-1 overflow-auto p-4 flex flex-col gap-4">
      {err && <div className="text-error text-xs">{err}</div>}

      <section className="border border-border rounded p-4 flex flex-col gap-3">
        <div className="text-text-dim text-xs">
          Install on your site
        </div>
        {featured ? (
          <>
            <div className="text-text-muted text-sm">
              Paste this once in your site's <code>&lt;head&gt;</code>. It
              tracks page views automatically; call{" "}
              <code>apa("event_name", {`{ ...props }`})</code> for custom
              events.
            </div>
            <div className="flex items-start gap-2">
              <pre
                className="flex-1 bg-bg-input border border-border rounded p-2 text-xs overflow-auto"
                style={{ whiteSpace: "pre-wrap", wordBreak: "break-all" }}
              >
                {snippet}
              </pre>
              <CopyButton text={snippet} label="Copy snippet" />
            </div>
            <div className="flex items-center gap-2 text-xs">
              <span className="text-text-dim" style={{ width: "72px" }}>
                Write key
              </span>
              <code className="text-text truncate flex-1">{featured.key}</code>
              <CopyButton text={featured.key} label="Copy key" />
            </div>
            <div className="flex items-center gap-2 text-xs">
              <span className="text-text-dim" style={{ width: "72px" }}>
                Script URL
              </span>
              <code className="text-text-muted truncate flex-1">{tagURL}</code>
              <CopyButton text={tagURL} label="Copy URL" />
            </div>
          </>
        ) : (
          <Empty label="Create a write key below to get your tracking snippet." />
        )}
      </section>

      <section className="border border-border rounded p-4 flex flex-col gap-3">
        <div className="text-text-dim text-xs">Write keys</div>
        <div className="flex items-center gap-2 flex-wrap">
          <input
            type="text"
            value={site}
            onChange={(e) => setSite(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") create();
            }}
            placeholder="site name (e.g. marketing-site)"
            spellCheck={false}
            className="flex-1 bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
          />
          <input
            aria-label="Allowed origins"
            className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
            placeholder="Allowed origins, comma separated"
            value={origins}
            onChange={(e) => setOrigins(e.target.value)}
          />
          <button
            onClick={create}
            disabled={busy || !site.trim()}
            className="px-3 py-1.5 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50"
          >
            Create key
          </button>
        </div>
        {keys.length ? (
          <div className="overflow-x-auto"><table className="w-full text-sm">
            <thead>
              <tr className="text-text-dim text-xs">
                <th className="text-left font-normal py-1">Site</th>
                <th className="text-left font-normal py-1">Key</th>
                <th className="text-right font-normal py-1">Events</th>
                <th className="text-right font-normal py-1">Last used</th>
                <th className="py-1"></th>
              </tr>
            </thead>
            <tbody>
              {keys.map((k) => (
                <tr
                  key={k.id}
                  className="border-t border-border"
                  style={{ opacity: k.revoked_at ? 0.5 : 1 }}
                >
                  <td className="py-1.5 text-text">{k.site}</td>
                  <td className="py-1.5">
                    <div className="flex items-center gap-1.5">
                      <code
                        className="text-text-muted truncate"
                        style={{ maxWidth: "190px" }}
                      >
                        {k.key}
                      </code>
                      {!k.revoked_at && <CopyButton text={k.key} />}
                    </div>
                  </td>
                  <td className="py-1.5 text-right tabular-nums text-text">
                    {fmt(k.event_count)}
                  </td>
                  <td className="py-1.5 text-right text-text-dim">
                    {k.last_used_ts ? relTime(k.last_used_ts) : "—"}
                  </td>
                  <td className="py-1.5 text-right">
                    {k.revoked_at ? (
                      <span className="text-text-dim text-xs">revoked</span>
                    ) : (
                      <ConfirmButton
                        label="Revoke"
                        question="Sites using this key stop tracking at once."
                        onConfirm={() => revoke(k.id)}
                        className="text-xs text-text-muted hover:text-error"
                      />
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table></div>
        ) : (
          <Empty label="No write keys yet." />
        )}
      </section>
    </div>
  );
}

// CaptureTab — toggle + tune the bus auto-capture subscriber. Records
// what every app already emits on the platform bus, no per-app dependency.
function CaptureTab({ projectId }: { projectId: string }) {
  const [enabled, setEnabled] = useState(false);
  const [mode, setMode] = useState("denylist");
  const [patterns, setPatterns] = useState<string[]>([]);
  const [catalog, setCatalog] = useState<
    { app: string; events: EventDecl[] }[]
  >([]);
  const [sampleRate, setSampleRate] = useState(1);
  const [captureWarning, setCaptureWarning] = useState("");
  const [gaps, setGaps] = useState(0);
  const [captured, setCaptured] = useState(0);
  const [failed, setFailed] = useState(0);
  const [status, setStatus] = useState("");

  const togglePattern = (name: string) =>
    setPatterns((ps) =>
      ps.includes(name) ? ps.filter((p) => p !== name) : [...ps, name],
    );

  const load = useCallback(async () => {
    try {
      const r = await fetch(
        `${API}/capture?project_id=${encodeURIComponent(projectId)}`,
        {
          credentials: "same-origin",
        },
      );
      if (!r.ok) {
        setStatus(`load ${r.status}`);
        return;
      }
      const d = await r.json();
      setEnabled(!!d.enabled);
      setMode(d.mode || "denylist");
      setPatterns(Array.isArray(d.topic_patterns) ? d.topic_patterns : []);
      setSampleRate(typeof d.sample_rate === "number" ? d.sample_rate : 1);
      setCaptured(d.captured ?? 0);
      setFailed(d.failed ?? 0);
      setCaptureWarning(d.last_error || "");
      setGaps(d.gaps ?? 0);
    } catch (e) {
      setStatus((e as Error).message);
    }
  }, [projectId]);

  useEffect(() => {
    load();
  }, [load]);

  // Event catalog for the checklist: every installed app's declared
  // `publishes` topics (GET /api/apps — the platform list, not this app).
  useEffect(() => {
    fetch(`/api/apps?project_id=${encodeURIComponent(projectId)}`, {
      credentials: "same-origin",
    })
      .then((r) => (r.ok ? r.json() : []))
      .then((j) => {
        const rows = Array.isArray(j) ? j : (j.apps ?? []);
        setCatalog(
          rows
            .filter(
              (a: any) =>
                a.name !== "analytics" &&
                Array.isArray(a.publishes) &&
                a.publishes.length,
            )
            .map((a: any) => ({
              app: a.name,
              events: a.publishes as EventDecl[],
            })),
        );
      })
      .catch(() => {});
  }, [projectId]);

  const save = async () => {
    setStatus("Saving");
    const topic_patterns = patterns;
    try {
      const r = await fetch(scopedAppURL(`${API}/capture`, projectId), {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          enabled,
          mode,
          topic_patterns,
          sample_rate: sampleRate,
        }),
      });
      setStatus(r.ok ? "Saved" : "Not saved: " + (await r.text()));
      if (r.ok) load();
    } catch (e) {
      setStatus((e as Error).message);
    }
  };

  return (
    <div className="flex-1 overflow-auto p-4 flex flex-col gap-4">
      <section className="border border-border rounded p-4 flex flex-col gap-3">
        <div className="flex items-center gap-3">
          <h3 className="text-text font-medium">Record what your other apps do</h3>
          <span className="ml-auto text-text-dim text-xs">
            {fmt(captured)} events recorded
          </span>
        </div>
        <p className="text-text-muted text-sm">
          Apps announce what happens in them, such as <code>campaign.sent</code> or{" "}
          <code>file.deleted</code>. Turn this on to keep those events here and chart
          them. The apps themselves need no change.
        </p>
        <label className="flex items-center gap-2 text-sm text-text">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          Record events in this project
        </label>
        <p className="text-text-dim text-xs">
          Events sent while Analytics is stopped can be missed if it stays down for long.
          {gaps > 0 && ` Interruptions so far, across all projects: ${fmt(gaps)}.`}
        </p>
        {enabled && sampleRate === 0 && (
          <p role="alert" className="text-warn text-sm">
            This keeps 0% of events, so nothing is recorded. Set it to 100% to record everything.
          </p>
        )}
        {failed > 0 && (
          <p role="status" className="text-warn text-sm">
            {fmt(failed)} {failed === 1 ? "event" : "events"} could not be stored. The reasons are in the
            Catalog tab, under Recent violations. They are tried again when you correct the event's spec.
          </p>
        )}
        {captureWarning && (
          <p role="status" className="text-warn text-sm">{captureWarning}</p>
        )}

        <div className="flex items-center gap-2">
          <span className="text-text-dim text-xs" style={{ width: "72px" }}>
            Which
          </span>
          <select
            aria-label="Which events"
            value={mode}
            onChange={(e) => setMode(e.target.value)}
            className="bg-bg-input border border-border rounded px-2 py-1 text-xs"
          >
            <option value="all">Every event</option>
            <option value="denylist">Every event except the ones chosen</option>
            <option value="allowlist">Only the ones chosen</option>
          </select>
        </div>

        {mode !== "all" && (
          <>
            {catalog.length > 0 && (
              <div className="flex flex-col gap-1">
                <span className="text-text-dim text-xs">
                  {mode === "denylist"
                    ? "Check events to exclude"
                    : "Check events to capture"}
                </span>
                <div
                  className="border border-border rounded p-2 flex flex-col gap-0.5"
                  style={{ maxHeight: "260px", overflow: "auto" }}
                >
                  {catalog.map((a) => (
                    <div key={a.app} className="flex flex-col">
                      <div className="text-text-dim text-xs mt-1.5">
                        {a.app}
                      </div>
                      {a.events.map((ev) => (
                        <label
                          key={ev.name}
                          className="flex items-center gap-2 text-xs py-0.5"
                          style={{ cursor: "pointer" }}
                          title={ev.description || ""}
                        >
                          <input
                            type="checkbox"
                            checked={patterns.includes(ev.name)}
                            onChange={() => togglePattern(ev.name)}
                          />
                          <code className="text-text">{ev.name}</code>
                          {ev.description && (
                            <span className="text-text-dim truncate">
                              {ev.description}
                            </span>
                          )}
                        </label>
                      ))}
                    </div>
                  ))}
                </div>
              </div>
            )}
            <div className="flex flex-col gap-1">
              <span className="text-text-dim text-xs">
                Event names, one per line: exact (<code>file.deleted</code>) or by
                prefix (<code>campaign.*</code>).
              </span>
              <textarea
                value={patterns.join("\n")}
                onChange={(e) =>
                  setPatterns(
                    e.target.value
                      .split(/[\n,]/)
                      .map((s) => s.trim())
                      .filter(Boolean),
                  )
                }
                spellCheck={false}
                className="w-full bg-bg-input border border-border rounded px-2 py-1.5 text-xs"
                style={{ minHeight: "70px", fontFamily: "monospace" }}
              />
            </div>
          </>
        )}

        <div className="flex items-center gap-2">
          <span className="text-text-dim text-xs" style={{ width: "72px" }}>
            Keep
          </span>
          <input
            type="number"
            aria-label="Share of events kept, in percent"
            min={0}
            max={100}
            step={5}
            value={Math.round(sampleRate * 10000) / 100}
            onChange={(e) =>
              setSampleRate(
                Math.max(0, Math.min(100, parseFloat(e.target.value) || 0)) / 100,
              )
            }
            className="bg-bg-input border border-border rounded px-2 py-1 text-xs"
            style={{ width: "90px" }}
          />
          <span className="text-text-dim text-xs">% of events. Below 100%, counts are only a sample.</span>
        </div>

        <div className="flex items-center gap-2 justify-end">
          <span className="text-text-dim text-xs mr-auto">{status}</span>
          <button
            onClick={save}
            className="px-3 py-1.5 text-sm bg-accent text-bg rounded font-bold"
          >
            Save
          </button>
        </div>
      </section>
    </div>
  );
}

const DEFAULT_SPEC: EventSpec = {
  project_id: "",
  app: "",
  topic: "",
  kind: "occurrence",
  display_name: "",
  description: "",
  category: "",
  status: "active",
  validation_mode: "observe",
  ingest_mode: "raw",
  properties: [],
};

const PATREON_TEMPLATE: EventSpec[] = [
  {
    project_id: "",
    app: "patreon",
    topic: "post_view",
    kind: "occurrence",
    display_name: "Post View",
    description: "One post view occurred.",
    category: "content",
    status: "active",
    validation_mode: "warn",
    ingest_mode: "raw_plus_rollup",
    rollup_policy: {
      target_topic: "post_view_daily_rollup",
      bucket: "day",
      timezone: "UTC",
      operation: "increment",
      value: 1,
      output_property: "views",
      dimensions: ["props.post_id"],
    },
    properties: [
      {
        key: "props.creator_id",
        type: "string",
        required: true,
        pii_classification: "identifier",
      },
      {
        key: "props.post_id",
        type: "string",
        required: true,
        pii_classification: "identifier",
      },
      {
        key: "props.post_type",
        type: "string",
        enum_values: ["text", "image", "video", "audio"],
      },
      { key: "session_id", type: "string", required: true },
    ],
  },
  DEFAULT_SPEC,
  {
    project_id: "",
    app: "patreon",
    topic: "active_members_daily_observed",
    kind: "aggregate_observation",
    display_name: "Active Members Daily Observed",
    description: "Imported active member count.",
    category: "membership",
    status: "active",
    validation_mode: "warn",
    ingest_mode: "upsert",
    upsert_policy: {
      bucket: "day",
      timezone: "UTC",
      timestamp_property: "props.date",
      operation: "replace",
      value: "props.members",
      output_property: "members",
      dimensions: ["props.creator_id"],
    },
    properties: [
      {
        key: "props.creator_id",
        type: "string",
        required: true,
        pii_classification: "identifier",
      },
      {
        key: "props.date",
        type: "string",
        required: true,
        example_value: "2026-06-16",
      },
      {
        key: "props.members",
        type: "number",
        required: true,
        example_value: "842",
      },
    ],
  },
];

function CatalogTab({ projectId }: { projectId: string }) {
  const [specs, setSpecs] = useState<EventSpec[]>([]);
  const [catalogCursor, setCatalogCursor] = useState(0);
  const selectedRef = useRef<EventSpec | null>(null);
  const [selected, setSelected] = useState<EventSpec | null>(null);
  const [propsText, setPropsText] = useState("[]");
  const [upsertPolicyText, setUpsertPolicyText] = useState("{}");
  const [rollupPolicyText, setRollupPolicyText] = useState("{}");
  const [sampleText, setSampleText] = useState(`{
  "props": {}
}`);
  const [validation, setValidation] = useState("");
  const [violations, setViolations] = useState<EventViolation[]>([]);
  const [status, setStatus] = useState("");

  selectedRef.current = selected;
  const load = useCallback(async () => {
    try {
      const r = await fetch(
        `${API}/event-specs?project_id=${encodeURIComponent(projectId)}`,
        {
          credentials: "same-origin",
        },
      );
      if (!r.ok) {
        setStatus(`specs ${r.status}`);
        return;
      }
      const payload = await r.json();
      const rows = payload.specs ?? [];
      setCatalogCursor(payload.has_more ? payload.next_cursor : 0);
      setSpecs(rows);
      if (!selectedRef.current && rows[0]) {
        setSelected(rows[0]);
        setPropsText(JSON.stringify(rows[0].properties ?? [], null, 2));
        setUpsertPolicyText(
          JSON.stringify(rows[0].upsert_policy ?? {}, null, 2),
        );
        setRollupPolicyText(
          JSON.stringify(rows[0].rollup_policy ?? {}, null, 2),
        );
      }
    } catch (error) {
      setStatus(error instanceof Error ? error.message : String(error));
    }
  }, [projectId]);

  const loadViolations = useCallback(async () => {
    try {
      const r = await fetch(
        `${API}/event-spec-violations?project_id=${encodeURIComponent(projectId)}&limit=20`,
        {
          credentials: "same-origin",
        },
      );
      if (r.ok) setViolations((await r.json()).violations ?? []);
    } catch (error) {
      setStatus(error instanceof Error ? error.message : String(error));
    }
  }, [projectId]);

  useEffect(() => {
    load();
    loadViolations();
  }, [load, loadViolations]);

  const selectSpec = (spec: EventSpec) => {
    setSelected(spec);
    setPropsText(JSON.stringify(spec.properties ?? [], null, 2));
    setUpsertPolicyText(JSON.stringify(spec.upsert_policy ?? {}, null, 2));
    setRollupPolicyText(JSON.stringify(spec.rollup_policy ?? {}, null, 2));
    setValidation("");
  };

  const newSpec = () => {
    const spec = { ...DEFAULT_SPEC, project_id: projectId, id: undefined };
    setSelected(spec);
    setPropsText(JSON.stringify(spec.properties, null, 2));
    setUpsertPolicyText(JSON.stringify(spec.upsert_policy ?? {}, null, 2));
    setRollupPolicyText(JSON.stringify(spec.rollup_policy ?? {}, null, 2));
  };

  const save = async () => {
    if (!selected) return;
    let properties: EventPropertySpec[];
    try {
      properties = JSON.parse(propsText);
    } catch (e) {
      setStatus("properties json: " + (e as Error).message);
      return;
    }
    let upsertPolicy: EventIngestPolicy | undefined;
    let rollupPolicy: EventIngestPolicy | undefined;
    try {
      const parsed = JSON.parse(upsertPolicyText || "{}");
      upsertPolicy = Object.keys(parsed).length ? parsed : undefined;
    } catch (e) {
      setStatus("upsert policy json: " + (e as Error).message);
      return;
    }
    try {
      const parsed = JSON.parse(rollupPolicyText || "{}");
      rollupPolicy = Object.keys(parsed).length ? parsed : undefined;
    } catch (e) {
      setStatus("rollup policy json: " + (e as Error).message);
      return;
    }
    const body = {
      ...selected,
      project_id: projectId,
      properties,
      upsert_policy: upsertPolicy,
      rollup_policy: rollupPolicy,
    };
    const baseURL = selected.id
      ? `${API}/event-specs/${selected.id}`
      : `${API}/event-specs`;
    const url = scopedAppURL(baseURL, projectId);
    const r = await fetch(url, {
      method: selected.id ? "PUT" : "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    if (!r.ok) {
      setStatus(await r.text());
      return;
    }
    const saved = await r.json();
    setSelected(saved);
    setPropsText(JSON.stringify(saved.properties ?? [], null, 2));
    setUpsertPolicyText(JSON.stringify(saved.upsert_policy ?? {}, null, 2));
    setRollupPolicyText(JSON.stringify(saved.rollup_policy ?? {}, null, 2));
    setStatus("saved");
    await load();
  };

  const installPatreon = async () => {
    try {
      setStatus("creating…");
      for (const spec of PATREON_TEMPLATE) {
        if (
          specs.some(
            (existing) =>
              existing.app === spec.app && existing.topic === spec.topic,
          )
        )
          continue;
        const r = await fetch(scopedAppURL(`${API}/event-specs`, projectId), {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ ...spec, project_id: projectId }),
        });
        if (!r.ok) {
          setStatus(await r.text());
          return;
        }
      }
      setStatus("template created");
      setSelected(null);
      await load();
    } catch (error) {
      setStatus(error instanceof Error ? error.message : String(error));
    }
  };

  const validate = async () => {
    if (!selected) return;
    let sample: any;
    try {
      sample = JSON.parse(sampleText);
    } catch (e) {
      setValidation("sample json: " + (e as Error).message);
      return;
    }
    const r = await fetch(
      scopedAppURL(`${API}/event-specs/validate`, projectId),
      {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          app: selected.app,
          topic: selected.topic,
          project_id: projectId,
          ...sample,
        }),
      },
    );
    setValidation(
      r.ok ? JSON.stringify(await r.json(), null, 2) : await r.text(),
    );
  };

  return (
    <div className="analytics-catalog flex-1 min-h-0 flex">
      <style>{`
        .analytics-catalog-list { width: 250px; }
        @media (max-width: 760px) {
          .analytics-catalog { flex-direction: column; }
          .analytics-catalog-list { width: 100%; max-height: 200px; flex-shrink: 0; overflow: auto; border-right: 0; border-bottom: 1px solid var(--color-border); }
        }
      `}</style>
      <aside className="analytics-catalog-list border-r border-border p-3 flex flex-col gap-2">
        <div className="flex items-center gap-2">
          <button
            onClick={newSpec}
            className="px-2 py-1 text-xs rounded border border-border text-text-muted hover:text-text"
          >
            New spec
          </button>
          <button
            onClick={installPatreon}
            className="px-2 py-1 text-xs rounded border border-border text-text-muted hover:text-text"
          >
            Add Patreon specs
          </button>
        </div>
        {specs.length > 0 && <div className="text-text-dim text-xs mt-2">Event specs</div>}
        <div className="flex flex-col gap-1 overflow-auto">
          {specs.map((spec) => (
            <button
              key={spec.id}
              onClick={() => selectSpec(spec)}
              className={
                "text-left px-2 py-1.5 text-xs rounded border " +
                (selected?.id === spec.id
                  ? "border-accent text-accent"
                  : "border-border text-text-muted hover:text-text")
              }
            >
              <div className="truncate text-text">
                {spec.app}.{spec.topic}
              </div>
              <div className="text-text-dim truncate">
                {spec.kind} · {spec.ingest_mode ?? "raw"} ·{" "}
                {spec.validation_mode}
              </div>
            </button>
          ))}
        </div>
        {catalogCursor > 0 && (
          <button
            onClick={async () => {
              try {
                const payload = await analyticsRequest(
                  projectId,
                  `/event-specs?after=${catalogCursor}`,
                );
                setSpecs((prev) => [...prev, ...payload.specs]);
                setCatalogCursor(payload.has_more ? payload.next_cursor : 0);
              } catch (e) {
                setStatus(String(e));
              }
            }}
          >
            Load more specs
          </button>
        )}
      </aside>
      <main className="flex-1 overflow-auto p-4 flex flex-col gap-4">
        {!selected ? (
          <section className="border border-border rounded p-6">
            <div className="text-text font-medium">No event specs yet</div>
            <p className="text-text-muted text-sm mt-1">
              A spec describes one event: which properties it carries, and whether repeated
              reports count once. Events are recorded without one, so add a spec only for an
              event you want checked or counted once.
            </p>
            {status && <p role="status" className="text-text-dim text-xs mt-2">{status}</p>}
          </section>
        ) : (
          <>
            <section
              className="border border-border rounded p-4 grid gap-3"
              style={{ gridTemplateColumns: "repeat(auto-fit, minmax(200px, 1fr))" }}
            >
              <input
                value={selected.app}
                onChange={(e) =>
                  setSelected({ ...selected, app: e.target.value })
                }
                placeholder="App"
                aria-label="Spec app"
                className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              />
              <input
                value={selected.topic}
                onChange={(e) =>
                  setSelected({ ...selected, topic: e.target.value })
                }
                placeholder="Event topic"
                aria-label="Spec event topic"
                className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              />
              <input
                value={selected.display_name}
                onChange={(e) =>
                  setSelected({ ...selected, display_name: e.target.value })
                }
                placeholder="Display name"
                aria-label="Spec display name"
                className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              />
              <input
                value={selected.category}
                onChange={(e) =>
                  setSelected({ ...selected, category: e.target.value })
                }
                placeholder="Category"
                aria-label="Spec category"
                className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              />
              <select
                aria-label="Kind"
                title="Kind"
                value={selected.kind}
                onChange={(e) =>
                  setSelected({
                    ...selected,
                    kind: e.target.value as EventSpec["kind"],
                  })
                }
                className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              >
                <option value="occurrence">Occurrence</option>
                <option value="aggregate_observation">
                  Aggregate observation
                </option>
              </select>
              <select
                aria-label="When an event breaks the spec"
                title="When an event breaks the spec"
                value={selected.validation_mode}
                onChange={(e) =>
                  setSelected({
                    ...selected,
                    validation_mode: e.target
                      .value as EventSpec["validation_mode"],
                  })
                }
                className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              >
                <option value="observe">Observe</option>
                <option value="warn">Warn</option>
                <option value="reject">Reject</option>
              </select>
              <select
                aria-label="Storage"
                title="Storage"
                value={selected.ingest_mode ?? "raw"}
                onChange={(e) =>
                  setSelected({
                    ...selected,
                    ingest_mode: e.target.value as EventSpec["ingest_mode"],
                  })
                }
                className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              >
                <option value="raw">Raw</option>
                <option value="upsert">Auto upsert</option>
                <option value="raw_plus_rollup">Raw + rollup</option>
              </select>
              <select
                aria-label="Status"
                title="Status"
                value={selected.status}
                onChange={(e) =>
                  setSelected({
                    ...selected,
                    status: e.target.value as EventSpec["status"],
                  })
                }
                className="bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              >
                <option value="draft">Draft</option>
                <option value="active">Active</option>
                <option value="deprecated">Deprecated</option>
                <option value="blocked">Blocked</option>
              </select>
              <button
                onClick={save}
                className="px-3 py-1.5 text-sm bg-accent text-bg rounded font-bold"
              >
                Save
              </button>
              <textarea
                value={selected.description}
                onChange={(e) =>
                  setSelected({ ...selected, description: e.target.value })
                }
                placeholder="Description"
                aria-label="Spec description"
                className="col-span-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"
              />
            </section>

            <section
              className="border border-border rounded p-4 grid gap-3"
              style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 280px), 1fr))" }}
            >
              <div className="flex flex-col gap-2">
                <div className="text-text-dim text-xs">
                  Upsert Policy
                </div>
                <textarea
                  value={upsertPolicyText}
                  onChange={(e) => setUpsertPolicyText(e.target.value)}
                  spellCheck={false}
                  className="bg-bg-input border border-border rounded p-2 text-xs"
                  style={{ minHeight: "160px", fontFamily: "monospace" }}
                />
              </div>
              <div className="flex flex-col gap-2">
                <div className="text-text-dim text-xs">
                  Rollup Policy
                </div>
                <textarea
                  value={rollupPolicyText}
                  onChange={(e) => setRollupPolicyText(e.target.value)}
                  spellCheck={false}
                  className="bg-bg-input border border-border rounded p-2 text-xs"
                  style={{ minHeight: "160px", fontFamily: "monospace" }}
                />
              </div>
            </section>

            <section className="border border-border rounded p-4 flex flex-col gap-2">
              <div className="text-text-dim text-xs">Properties</div>
              <textarea
                value={propsText}
                onChange={(e) => setPropsText(e.target.value)}
                spellCheck={false}
                className="bg-bg-input border border-border rounded p-2 text-xs"
                style={{ minHeight: "190px", fontFamily: "monospace" }}
              />
            </section>

            <section
              className="border border-border rounded p-4 grid gap-3"
              style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 280px), 1fr))" }}
            >
              <div className="flex flex-col gap-2">
                <div className="text-text-dim text-xs">
                  Validate Sample
                </div>
                <textarea
                  value={sampleText}
                  onChange={(e) => setSampleText(e.target.value)}
                  spellCheck={false}
                  className="bg-bg-input border border-border rounded p-2 text-xs"
                  style={{ minHeight: "160px", fontFamily: "monospace" }}
                />
                <button
                  onClick={validate}
                  className="px-3 py-1.5 text-sm border border-border rounded text-text-muted hover:text-text"
                >
                  Validate
                </button>
              </div>
              <pre
                className="bg-bg-input border border-border rounded p-2 text-xs overflow-auto"
                style={{ minHeight: "205px" }}
              >
                {validation || status}
              </pre>
            </section>

            <section className="border border-border rounded p-4 flex flex-col gap-2">
              <div className="text-text-dim text-xs">
                Recent Violations
              </div>
              {violations.length ? (
                violations.map((v) => (
                  <div
                    key={v.id}
                    className="border-t border-border py-1.5 text-xs flex items-center gap-2"
                  >
                    <span className="text-text-dim" style={{ width: "64px" }}>
                      {relTime(v.seen_at)}
                    </span>
                    <span className="text-text-muted">
                      {v.app}.{v.topic}
                    </span>
                    <span className="text-error">{v.violation_type}</span>
                    <span className="text-text-dim truncate">
                      {v.property_key || ""} {v.message}
                    </span>
                  </div>
                ))
              ) : (
                <Empty label="No validation violations." />
              )}
            </section>
          </>
        )}
      </main>
    </div>
  );
}

type View = "overview" | "dashboards" | "objectives" | "tracking" | "capture" | "catalog" | "manage";
const READ: Array<[View, string]> = [["overview", "Overview"], ["dashboards", "Dashboards"], ["objectives", "Objectives"]];
const SET_UP: Array<[View, string]> = [["tracking", "Tracking"], ["capture", "Capture"], ["catalog", "Catalog"], ["manage", "Manage"]];

export default function AnalyticsPanel(props: NativePanelProps) {
  return <AnalyticsPanelContent key={props.projectId} {...props} />;
}

function AnalyticsPanelContent({ projectId }: NativePanelProps) {
  const [view, setView] = useState<View>("overview");
  const tab = ([key, label]: [View, string], quiet: boolean) => (
    <button
      key={key}
      type="button"
      aria-current={view === key ? "page" : undefined}
      onClick={() => setView(key)}
      className={
        "shrink-0 px-2 py-2 border-b-2 " +
        (quiet ? "text-xs " : "text-sm ") +
        (view === key ? "border-accent text-text font-medium" : "border-transparent text-text-muted hover:text-text")
      }
    >
      {label}
    </button>
  );
  return (
    <div className="h-full flex flex-col">
      <header className="flex items-center gap-2 border-b border-border px-4 overflow-x-auto whitespace-nowrap shrink-0">
        <span className="flex items-center gap-2 text-text font-medium mr-3 shrink-0">
          <span className="text-accent"><ChartIcon /></span>
          Analytics
        </span>
        <nav aria-label="Analytics" className="flex items-center gap-2 flex-1">
          {READ.map((item) => tab(item, false))}
          <span className="ml-auto flex items-center gap-2 border-l border-border pl-3" role="group" aria-label="Set up">
            {SET_UP.map((item) => tab(item, true))}
          </span>
        </nav>
      </header>
      {view === "manage" ? <ManagementTab project={projectId} />
        : view === "tracking" ? <TrackingTab projectId={projectId} />
        : view === "capture" ? <CaptureTab projectId={projectId} />
        : view === "dashboards" ? <DashboardsTab projectId={projectId} />
        : view === "objectives" ? <ObjectivesTab projectId={projectId} />
        : view === "catalog" ? <CatalogTab projectId={projectId} />
        : <Overview projectId={projectId} onSetUp={() => setView("tracking")} />}
    </div>
  );
}
