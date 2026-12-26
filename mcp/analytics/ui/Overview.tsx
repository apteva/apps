// Overview: what happened in this project, for anyone. When the tracking tag
// sends page views it leads with visitors and pages; otherwise with events.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useAppEvents } from "./use-app-events";
import { useLiveRefresh } from "./use-live-refresh";
import { analyticsRequest } from "./Management";
import { ALL_PROJECTS, comparisonText, propertyFilter, propertyNames } from "./dashboard-ui";
import { button, Card, Empty, errorText, EventFeed, fmt, input, Problem, relTime, TopBars, type EventRow, type TopRow } from "./parts";
import TrendChart from "./TrendChart";
import type { ProjectInfo } from "./types";

const PERIODS = [
  { key: "24h", label: "24h", ms: 24 * 3600e3, interval: "hour" },
  { key: "7d", label: "7d", ms: 7 * 24 * 3600e3, interval: "day" },
  { key: "30d", label: "30d", ms: 30 * 24 * 3600e3, interval: "day" },
  { key: "all", label: "All", ms: 0, interval: "day" },
];

interface TopicRow { app: string; topic: string; last_ts: number; count: number }
interface Tile { label: string; value: number; note?: string }
interface Loaded {
  tiles: Tile[];
  chart: { title: string; rows: Array<Record<string, any>> };
  lists: Array<{ title: string; by: string; rows: TopRow[] }>;
  topics: TopicRow[];
  events: EventRow[];
  fields: string[];
  breakdown: string;
}

function browserTimezone(): string {
  try { return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"; } catch { return "UTC"; }
}

export default function Overview({ projectId, projects, onSetUp }: { projectId: string; projects: ProjectInfo[]; onSetUp: () => void }) {
  const all = projectId === ALL_PROJECTS;
  const [only, setOnly] = useState(""); // one of all projects
  const [period, setPeriod] = useState("7d");
  const [app, setApp] = useState("");
  const [topic, setTopic] = useState("");
  const [field, setField] = useState("");
  const [value, setValue] = useState("");
  const [by, setBy] = useState("");
  const [applied, setApplied] = useState({ field: "", value: "", by: "" });
  const [dims, setDims] = useState<{ apps: string[]; topics: string[] }>({ apps: [], topics: [] });
  const [data, setData] = useState<Loaded | null>(null);
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState("");
  const [lastEventAt, setLastEventAt] = useState(0);
  const sequence = useRef(0);

  // Typing asks once, when it pauses.
  useEffect(() => {
    const timer = setTimeout(() => setApplied({ field, value, by }), 400);
    return () => clearTimeout(timer);
  }, [field, value, by]);

  const where = useMemo(() => propertyFilter(applied.field, applied.value), [applied.field, applied.value]);

  const load = useCallback(async () => {
    const mine = ++sequence.current;
    const now = Date.now();
    const chosen = PERIODS.find((p) => p.key === period)!;
    const query = (path: string, extra: Record<string, string> = {}) => {
      const p = new URLSearchParams(extra);
      if (app) p.set("app", app);
      if (topic) p.set("topic", topic);
      if (where) p.set("where", JSON.stringify(where));
      if (only) p.set("project_id", only);
      if (chosen.ms) p.set("since", String(now - chosen.ms));
      p.set("until", String(now));
      return analyticsRequest(projectId, `${path}?${p}`);
    };
    const ask = (type: string, eventTopic: string, config: Record<string, unknown>) =>
      analyticsRequest(projectId, "/query-widget", "POST", {
        widget: { type, title: "", config: { window: period, app, topic: eventTopic, ...(where ? { where } : {}), ...config } },
        ...(only ? { project_id: only } : {}),
      });
    setLoading(true);
    try {
      const [summary, feed] = await Promise.all([query("/summary"), query("/feed", { limit: "50" })]);
      const topics: TopicRow[] = summary.topics_list ?? [];
      const events: EventRow[] = feed.events ?? [];
      const fields = propertyNames(events);
      const web = topics.some((t) => t.topic === "page_view");
      const main = web ? "page_view" : topic;
      const breakdown = applied.by.trim() || (web ? "props.country" : fields[0] ?? "");
      const top = (key: string) => ask("top", main, { by: key, limit: 8 }).then((r) => (r.top ?? []) as TopRow[]);
      const stat = async (label: string, eventTopic: string, config: Record<string, unknown>): Promise<Tile> => {
        const r = await ask("stat", eventTopic, { comparison: "previous_period", ...config });
        return { label, value: Number(r.value) || 0, note: comparisonText(r.comparison) };
      };
      const pages = web
        ? [["Top pages", "props.path"], ["Referrers", "props.referrer"], ["Devices", "props.device"]] as const
        : [];
      const [tiles, series, lists, broken] = await Promise.all([
        Promise.all(web ? [
          stat("Visitors", main, { aggregation: "distinct", by: "props.visitor_id" }),
          stat("Sessions", main, { aggregation: "distinct", by: "session_id" }),
          stat("Page views", main, { aggregation: "count" }),
          stat("All events", topic, { aggregation: "count" }),
        ] : [
          stat("Events", topic, { aggregation: "count" }),
          Promise.resolve({ label: "Event types", value: summary.topics ?? 0 }),
          Promise.resolve({ label: "Apps", value: summary.apps ?? 0 }),
        ]),
        ask("timeseries", main, { aggregation: "count", interval: chosen.interval, timezone: browserTimezone() }).then((r) => r.series ?? []),
        Promise.all(pages.map(async ([title, key]) => ({ title, by: key, rows: (await top(key)).filter((r) => r.value) }))),
        breakdown ? top(breakdown.startsWith("props.") || ["app", "topic", "source", "session_id", "user_id"].includes(breakdown) ? breakdown : `props.${breakdown}`) : Promise.resolve([]),
      ]);
      if (mine !== sequence.current) return;
      setData({
        tiles, topics, events, fields, breakdown,
        chart: { title: web ? "Page views" : "Events", rows: series },
        lists: [...lists, { title: "Breakdown", by: breakdown, rows: broken }],
      });
      setErr("");
    } catch (e) {
      if (mine !== sequence.current) return;
      // Zeros would read as "nothing happened"; show the reason instead.
      setData(null);
      setErr(errorText(e));
    } finally {
      if (mine === sequence.current) setLoading(false);
    }
  }, [projectId, only, period, app, topic, where, applied.by]);

  useEffect(() => { void load(); }, [load]);
  useEffect(() => () => { sequence.current++; }, []);
  const loadDims = useCallback(() => {
    analyticsRequest(projectId, only ? `/dimensions?project_id=${encodeURIComponent(only)}` : "/dimensions")
      .then((d) => setDims({ apps: d.apps ?? [], topics: d.topics ?? [] }))
      .catch(() => {});
  }, [projectId, only]);
  useEffect(loadDims, [loadDims]);

  const queue = useLiveRefresh(load);
  const onEvent = useCallback(() => { setLastEventAt(Date.now()); queue(); }, [queue]);
  // No live channel spans projects; the refresh queue re-reads on its own.
  useAppEvents("analytics", all ? null : projectId, onEvent);

  const filtered = !!(app || topic || field || value);
  const clear = () => { setApp(""); setTopic(""); setField(""); setValue(""); setApplied({ field: "", value: "", by }); };
  const pick = (key: string) => key.startsWith("props.") ? (v: string) => { setField(key); setValue(v); } : undefined;
  const chart = data?.chart;
  const empty = data && !filtered && !dims.apps.length && !data.events.length;

  return (
    <>
      <div className="flex items-center gap-2 flex-wrap border-b border-border px-4 py-2">
        <div role="group" aria-label="Period" className="inline-flex border border-border rounded overflow-hidden">
          {PERIODS.map((p) => (
            <button key={p.key} type="button" aria-pressed={period === p.key} onClick={() => setPeriod(p.key)}
              className={"px-3 py-1 text-xs " + (period === p.key ? "bg-bg-hover text-text font-medium" : "text-text-muted hover:text-text")}>
              {p.label}
            </button>
          ))}
        </div>
        {all && (
          <select aria-label="Project filter" value={only} onChange={(e) => setOnly(e.target.value)} className={input + " text-xs"}>
            <option value="">All projects</option>
            {projects.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
        )}
        <select aria-label="App filter" value={app} onChange={(e) => setApp(e.target.value)} className={input + " text-xs"}>
          <option value="">All apps</option>
          {dims.apps.map((a) => <option key={a}>{a}</option>)}
        </select>
        <select aria-label="Event type filter" value={topic} onChange={(e) => setTopic(e.target.value)} className={input + " text-xs"}>
          <option value="">All event types</option>
          {dims.topics.map((t) => <option key={t}>{t}</option>)}
        </select>
        <input aria-label="Property" list="overview-fields" value={field} onChange={(e) => setField(e.target.value)} placeholder="Property" spellCheck={false} className={input + " text-xs"} style={{ width: 140 }} />
        <span className="text-text-dim text-xs">=</span>
        <input aria-label="Property value" value={value} onChange={(e) => setValue(e.target.value)} placeholder="Value" spellCheck={false} className={input + " text-xs"} style={{ width: 120 }} />
        <datalist id="overview-fields">{(data?.fields ?? []).map((f) => <option key={f} value={f} />)}</datalist>
        {filtered && <button type="button" onClick={clear} className="px-2 py-1 text-xs text-text-muted hover:text-text">Clear</button>}
        <span className="ml-auto flex items-center gap-2 text-xs text-text-dim" aria-live="polite">
          <svg width="8" height="8" viewBox="0 0 8 8" className="text-success" aria-hidden="true"><circle cx="4" cy="4" r="4" fill="currentColor" /></svg>
          {loading ? "Updating" : lastEventAt ? `Live, last event ${relTime(lastEventAt)}` : all ? "Updates by itself" : "Live"}
        </span>
        <button type="button" onClick={() => void load()} disabled={loading} className={button}>Refresh</button>
      </div>

      <div className="flex-1 overflow-auto p-4 flex flex-col gap-4">
        <Problem text={err} />
        {empty ? (
          <section className="border border-border rounded p-6 flex flex-col gap-2 items-start">
            <div className="text-text font-medium">No events yet</div>
            <p className="text-text-muted text-sm">Add the tracking tag to a website, or turn on capture to record what your other apps do.</p>
            <button type="button" className={button} onClick={onSetUp}>Set up tracking</button>
          </section>
        ) : !data && !err ? <Empty label="Loading" /> : data && <>
          <div className="grid gap-3" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(140px, 1fr))" }}>
            {data.tiles.map((t) => (
              <div key={t.label} className="border border-border rounded px-4 py-3">
                <div className="text-text-muted text-xs">{t.label}</div>
                <div className="text-text font-semibold tabular-nums mt-1" style={{ fontSize: 26, lineHeight: 1.1 }}>{fmt(t.value)}</div>
                {t.note && <div className="text-text-dim text-xs mt-1">{t.note}</div>}
              </div>
            ))}
          </div>

          <Card title={`${chart!.title} per ${period === "24h" ? "hour" : "day"}`}>
            {chart!.rows.length
              ? <TrendChart rows={chart!.rows} gradientId="overview-trend" config={{ interval: period === "24h" ? "hour" : "day", format: "number" } as any} />
              : <Empty label="No events in this period." />}
          </Card>

          <div className="grid gap-4" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(min(100%, 320px), 1fr))" }}>
            {data.lists.map((list) => (
              <Card key={list.title} title={list.title} actions={list.title === "Breakdown" && (
                <input aria-label="Breakdown property" list="overview-fields" value={by} onChange={(e) => setBy(e.target.value)} placeholder={data.breakdown || "Property"} spellCheck={false} className={input + " text-xs"} style={{ width: 150 }} />
              )}>
                <TopBars rows={list.rows} onPick={pick(list.by)} />
              </Card>
            ))}
          </div>

          <Card title="Recent events"><EventFeed rows={data.events} projects={all && !only ? projects : undefined} /></Card>

          <Card title="Event types">
            {data.topics.length ? (
              <div className="overflow-x-auto">
                <table className="w-full text-sm">
                  <thead><tr className="text-text-dim text-xs">
                    <th className="text-left font-normal py-1">Event</th><th className="text-left font-normal py-1">App</th>
                    <th className="text-right font-normal py-1">Count</th><th className="text-right font-normal py-1">Last seen</th>
                  </tr></thead>
                  <tbody>{data.topics.map((t) => (
                    <tr key={`${t.app}/${t.topic}`} className="border-t border-border">
                      <td className="py-1.5 text-text">{t.topic}</td><td className="py-1.5 text-text-muted">{t.app}</td>
                      <td className="py-1.5 text-right tabular-nums text-text">{fmt(t.count)}</td>
                      <td className="py-1.5 text-right text-text-dim whitespace-nowrap">{relTime(t.last_ts)}</td>
                    </tr>
                  ))}</tbody>
                </table>
              </div>
            ) : <Empty label="No events in this period." />}
          </Card>
        </>}
      </div>
    </>
  );
}
