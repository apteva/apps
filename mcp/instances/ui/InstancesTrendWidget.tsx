import { useEffect, useMemo, useState } from "react";
import { metricAverage, MetricHistoryChart, type HistoryPoint } from "./MonitoringHistory";
import {
  apiURL,
  formatDuration,
  pageLink,
  settingNumber,
  StatusDot,
  usePolled,
  WidgetFrame,
  WidgetMessage,
  type SummaryResponse,
  type WidgetHostProps,
} from "./widget-common";

// Machine trend: CPU and memory over time for one machine, read passively so
// a pinned chart never keeps the machine on fast sampling.

export const trendRanges = [
  { key: "1h", label: "1 h", ms: 3600000 },
  { key: "24h", label: "24 h", ms: 86400000 },
  { key: "7d", label: "7 d", ms: 604800000 },
] as const;
export type TrendRange = (typeof trendRanges)[number]["key"];

interface HistoryResponse {
  points: HistoryPoint[];
  resolution: string;
  from: number;
  to: number;
}

export interface TrendStats {
  cpuAvg?: number;
  cpuPeak?: number;
  memAvg?: number;
  above80MS: number;
  coverage: number;
}

export function trendStats(points: HistoryPoint[], from: number, to: number): TrendStats {
  let cpuSum = 0, cpuMS = 0, memSum = 0, memMS = 0, observed = 0, above80MS = 0;
  let cpuPeak: number | undefined;
  for (const p of points) {
    if (p.observed_ms <= 0) continue;
    observed += p.observed_ms;
    above80MS += p.above_80_ms || 0;
    const cpu = metricAverage(p, "cpu");
    if (cpu !== undefined) {
      cpuSum += cpu * p.observed_ms;
      cpuMS += p.observed_ms;
    }
    const peak = p.values.cpu?.max;
    if (peak !== undefined && (cpuPeak === undefined || peak > cpuPeak)) cpuPeak = peak;
    const mem = metricAverage(p, "memory");
    if (mem !== undefined) {
      memSum += mem * p.observed_ms;
      memMS += p.observed_ms;
    }
  }
  return {
    cpuAvg: cpuMS ? cpuSum / cpuMS : undefined,
    cpuPeak,
    memAvg: memMS ? memSum / memMS : undefined,
    above80MS,
    coverage: to > from ? Math.min(1, observed / (to - from)) : 0,
  };
}

export function trendDefaultRange(settings: Record<string, unknown> | undefined): TrendRange {
  const raw = settings?.range;
  return trendRanges.some((r) => r.key === raw) ? (raw as TrendRange) : "24h";
}

// The configured machine when it still exists, else this server (id 0), else
// the first machine listed.
export function trendMachine(ids: number[], configured: number | undefined): number | undefined {
  if (configured !== undefined && ids.includes(configured)) return configured;
  if (ids.includes(0)) return 0;
  return ids[0];
}

const legend = [
  { label: "CPU average", color: "#60a5fa" },
  { label: "CPU peak", color: "#f59e0b" },
  { label: "Busiest core", color: "#f87171" },
  { label: "Memory", color: "#a78bfa" },
];

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="min-w-0">
      <div className="text-xs text-text-dim">{label}</div>
      <div className="text-sm font-medium" style={{ fontVariantNumeric: "tabular-nums" }}>{value}</div>
    </div>
  );
}

const pct = (v: number | undefined) => (v === undefined ? "—" : `${v.toFixed(v < 10 ? 1 : 0)}%`);

export default function InstancesTrendWidget(props: WidgetHostProps) {
  const configuredRaw = props.widgetSettings?.instance_id;
  const configured = configuredRaw === undefined || configuredRaw === "" || configuredRaw === null ? undefined : settingNumber(props.widgetSettings, "instance_id", -1, 0, Number.MAX_SAFE_INTEGER);
  const [range, setRange] = useState<TrendRange>(() => trendDefaultRange(props.widgetSettings));
  const [picked, setPicked] = useState<number | undefined>(undefined);
  const machines = usePolled<SummaryResponse>(apiURL(props, "instances-summary"), 60000, props.eventRevision);
  const list = (machines.data?.instances || []).filter((i) => i.status !== "destroyed");
  const ids = list.map((i) => i.id);
  const machineID = picked !== undefined && ids.includes(picked) ? picked : trendMachine(ids, configured !== undefined && configured >= 0 ? configured : undefined);
  const machine = list.find((i) => i.id === machineID);
  const rangeMS = trendRanges.find((r) => r.key === range)!.ms;
  const [span, setSpan] = useState(() => ({ to: Date.now(), from: Date.now() - rangeMS }));
  useEffect(() => {
    const tick = () => setSpan({ to: Date.now(), from: Date.now() - rangeMS });
    tick();
    const timer = setInterval(tick, Math.max(30000, Math.min(300000, rangeMS / 60)));
    return () => clearInterval(timer);
  }, [rangeMS]);
  const url = machineID === undefined ? null : apiURL(props, `instances/${machineID}/metrics/history`, {
    from: new Date(span.from).toISOString(),
    to: new Date(span.to).toISOString(),
    max_points: "300",
    passive: "1",
  });
  const history = usePolled<HistoryResponse>(url, 120000, props.eventRevision);
  const stats = useMemo(() => (history.data ? trendStats(history.data.points, span.from, span.to) : null), [history.data, span]);
  const full = props.widgetSize === "full";

  const picker = list.length > 1 ? (
    <select
      aria-label="Machine"
      value={machineID ?? ""}
      onChange={(e) => setPicked(Number(e.target.value))}
      className="text-xs bg-bg-input border border-border rounded px-2 py-1 text-text"
      style={{ maxWidth: 160 }}
    >
      {list.map((i) => <option key={i.id} value={i.id}>{i.name}</option>)}
    </select>
  ) : null;

  return (
    <WidgetFrame title={machine ? `Trend · ${machine.name}` : "Machine trend"} link={machineID === undefined ? pageLink(props) : pageLink(props, machineID)} linkLabel="Details" aside={picker}>
      {machines.loading && !machines.data ? (
        <WidgetMessage>Loading…</WidgetMessage>
      ) : machines.error && !machines.data ? (
        <WidgetMessage error>{machines.error}</WidgetMessage>
      ) : machineID === undefined ? (
        <WidgetMessage>No machines yet.</WidgetMessage>
      ) : (
        <div className="px-4 py-3">
          <div className="flex items-center gap-2">
            {machine && <StatusDot health={machine.health} title={machine.health} />}
            <div className="flex gap-1" role="group" aria-label="Range">
              {trendRanges.map((r) => (
                <button
                  key={r.key}
                  type="button"
                  aria-pressed={range === r.key}
                  onClick={() => setRange(r.key)}
                  className={`px-2 py-0.5 text-xs rounded border ${range === r.key ? "border-accent text-accent" : "border-border text-text-muted hover:text-text"}`}
                >
                  {r.label}
                </button>
              ))}
            </div>
            {stats && stats.coverage < 0.9 && history.data && history.data.points.length > 0 && (
              <span className="ml-auto text-xs text-text-dim">{Math.round(stats.coverage * 100)}% of the range recorded</span>
            )}
          </div>
          {history.loading && !history.data ? (
            <WidgetMessage>Loading history…</WidgetMessage>
          ) : history.error && !history.data ? (
            <WidgetMessage error>{history.error}</WidgetMessage>
          ) : !history.data || history.data.points.length === 0 ? (
            <WidgetMessage>No metrics recorded for this range yet.</WidgetMessage>
          ) : (
            <>
              <div style={{ display: "grid", gridTemplateColumns: full ? "repeat(4, minmax(0, 1fr))" : "repeat(2, minmax(0, 1fr))", gap: 12, marginTop: 10 }}>
                <Stat label="CPU average" value={pct(stats?.cpuAvg)} />
                <Stat label="CPU peak" value={pct(stats?.cpuPeak)} />
                <Stat label="Memory average" value={pct(stats?.memAvg)} />
                <Stat label="CPU over 80%" value={stats && stats.above80MS > 0 ? formatDuration(stats.above80MS) : "none"} />
              </div>
              <div className="text-text-muted" style={{ marginTop: 8 }}>
                <MetricHistoryChart points={history.data.points} from={span.from} to={span.to} kind="cpu" />
              </div>
              <div className="flex flex-wrap gap-3 text-xs text-text-dim">
                {legend.map((l) => (
                  <span key={l.label} className="inline-flex items-center gap-1">
                    <span style={{ display: "inline-block", width: 10, height: 2, backgroundColor: l.color }} />
                    {l.label}
                  </span>
                ))}
              </div>
            </>
          )}
        </div>
      )}
    </WidgetFrame>
  );
}
