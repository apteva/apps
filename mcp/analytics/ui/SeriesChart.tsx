import { useState } from "react";
import { formatMetric } from "./dashboard-ui";

// Several series on one chart: "bar" series side by side per bucket, "line"
// series over them, one shared axis with zero marked (net can go negative).
// Colours come from the dashboard theme variables, so light and dark match.

export type ChartSeries = {
  key: string;
  label?: string;
  style?: "bar" | "line";
  format?: string;
  currency?: string;
  series?: Array<Record<string, any>>;
};

const PALETTE = [
  "var(--color-accent)",
  "var(--color-blue)",
  "var(--color-text)",
  "var(--color-green)",
  "var(--color-yellow)",
  "var(--color-red)",
  "var(--color-info)",
  "var(--color-text-muted)",
];

export function seriesValue(row: Record<string, any> | undefined): number | null {
  if (!row) return null;
  const raw = Object.prototype.hasOwnProperty.call(row, "value") ? row.value : row.count;
  const n = raw == null ? null : Number(raw);
  return n != null && Number.isFinite(n) ? n : null;
}

export function bucketLabel(row: Record<string, any> | undefined, interval?: string): string {
  if (!row) return "";
  if (typeof row.label === "string" && row.label) {
    const month = /^(\d{4})-(\d{2})$/.exec(row.label);
    if (month) return new Date(Date.UTC(+month[1], +month[2] - 1, 15)).toLocaleDateString(undefined, { month: "short", year: "numeric", timeZone: "UTC" });
    const day = /^(\d{4})-(\d{2})-(\d{2})$/.exec(row.label);
    if (day) return new Date(Date.UTC(+day[1], +day[2] - 1, +day[3], 12)).toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: "UTC" });
    return row.label;
  }
  // A bucket named by its day is that day everywhere, not midnight UTC.
  if (/^\d{4}-\d{2}-\d{2}$/.test(String(row.bucket ?? ""))) {
    return new Date(`${row.bucket}T12:00:00Z`).toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: "UTC" });
  }
  const ts = Number(row.ts) || Date.parse(String(row.bucket));
  if (!Number.isFinite(ts)) return String(row.bucket ?? "");
  return new Date(ts).toLocaleDateString(undefined, {
    month: "short", day: "numeric", ...(interval === "hour" || interval === "minute" ? { hour: "numeric", minute: "2-digit" } : {}),
  });
}

// firstFilledBucket is the first bucket where any series has a non-zero
// value. Leading empty months (a 12-month window over 6 months of data) are
// not drawn; the rest, gaps included, are.
export function firstFilledBucket(values: Array<Array<number | null>>, buckets: number): number {
  for (let b = 0; b < buckets; b++) {
    if (values.some((series) => series[b] != null && series[b] !== 0)) return b;
  }
  return buckets;
}

// axisLabel is the short label under one bucket: "Jun" for a month, with the
// year on the first bucket and on January; a date otherwise.
export function axisLabel(row: Record<string, any> | undefined, interval: string | undefined, first: boolean): string {
  const month = typeof row?.label === "string" ? /^(\d{4})-(\d{2})$/.exec(row.label) : null;
  if (month) {
    const d = new Date(Date.UTC(+month[1], +month[2] - 1, 15));
    return d.toLocaleDateString(undefined, { month: "short", ...(first || month[2] === "01" ? { year: "2-digit" } : {}), timeZone: "UTC" });
  }
  return bucketLabel(row, interval);
}

// chartScale returns the value range including zero, padded a little.
export function chartScale(values: Array<number | null>): { min: number; max: number } {
  const valid = values.filter((v): v is number => v != null);
  let min = Math.min(0, ...valid), max = Math.max(0, ...valid);
  if (max === min) max = min + 1;
  const pad = (max - min) * 0.06;
  return { min: min < 0 ? min - pad : 0, max: max + pad };
}

export default function SeriesChart({ multi, config, height = 180 }: {
  multi: ChartSeries[]; config: Record<string, any>; height?: number;
}) {
  const [active, setActive] = useState<number | null>(null);
  const total = multi.reduce((n, s) => Math.max(n, s.series?.length ?? 0), 0);
  if (!total) return <div className="text-text-dim text-sm">No observations in this window.</div>;
  const allRows = multi.find(s => (s.series?.length ?? 0) === total)?.series ?? [];
  const fmt = { ...config, format: multi[0]?.format || config.format, currency: multi[0]?.currency || config.currency };
  const allValues = multi.map(s => Array.from({ length: total }, (_, i) => seriesValue(s.series?.[i])));
  const start = firstFilledBucket(allValues, total);
  const buckets = total - start;
  if (!buckets) return <div className="text-text-dim text-sm">No observations in this window.</div>;
  const axisRows = allRows.slice(start);
  const values = allValues.map(v => v.slice(start));
  const { min, max } = chartScale(values.flat());
  const W = 600, H = 160, left = 4, right = 4, top = 8, bottom = 8;
  const plotW = W - left - right, plotH = H - top - bottom;
  const y = (v: number) => top + (max - v) / (max - min) * plotH;
  const slot = plotW / buckets;
  const bars = multi.map((s, i) => ({ s, i })).filter(({ s }) => s.style === "bar");
  const lines = multi.map((s, i) => ({ s, i })).filter(({ s }) => s.style !== "bar");
  const barW = Math.max(1, (slot * 0.72) / Math.max(1, bars.length));
  const cx = (b: number) => left + slot * (b + 0.5);
  const color = (i: number) => PALETTE[i % PALETTE.length];
  const name = (s: ChartSeries) => s.label || s.key.replaceAll("_", " ");
  const every = Math.max(1, Math.ceil(buckets / 12));
  const ticks = [max, (max + min) / 2, min];

  return <div className="flex flex-col gap-2">
    <div className="flex flex-wrap gap-3 text-xs text-text-muted" aria-hidden="true">
      {multi.map((s, i) => <span key={s.key} className="inline-flex items-center gap-1.5">
        <svg width="14" height="10" viewBox="0 0 14 10">{s.style === "bar"
          ? <rect x="2" y="1" width="10" height="8" rx="1" fill={color(i)} />
          : <line x1="1" y1="5" x2="13" y2="5" stroke={color(i)} strokeWidth="2.5" strokeLinecap="round" />}</svg>
        {name(s)}
      </span>)}
    </div>
    <div className="flex gap-2">
      <div className="relative shrink-0 text-right text-text-dim tabular-nums" style={{ width: 52, fontSize: 10 }} aria-hidden="true">
        {ticks.map((t, i) => <span key={i} className="absolute right-0" style={{ top: `${y(t) / H * 100}%`, transform: "translateY(-50%)" }}>
          {formatMetric(t, { ...fmt, compact: true, decimals: 0 })}
        </span>)}
      </div>
      <div className="relative min-w-0 flex-1" style={{ height }}>
        <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" className="absolute inset-0 h-full w-full outline-none"
          role="group" tabIndex={0} aria-label={`${multi.map(name).join(", ")} by ${config.interval || "period"}. Hover or use the arrow keys for values.`}
          onPointerMove={e => {
            const r = e.currentTarget.getBoundingClientRect();
            const b = Math.floor(((e.clientX - r.left) / r.width * W - left) / slot);
            setActive(Math.max(0, Math.min(buckets - 1, b)));
          }}
          onPointerLeave={() => setActive(null)} onFocus={() => setActive(buckets - 1)} onBlur={() => setActive(null)}
          onKeyDown={e => {
            if (!["ArrowLeft", "ArrowRight", "Home", "End", "Escape"].includes(e.key)) return;
            e.preventDefault();
            setActive(c => e.key === "Escape" ? null : e.key === "Home" ? 0 : e.key === "End" ? buckets - 1 :
              Math.max(0, Math.min(buckets - 1, (c ?? buckets - 1) + (e.key === "ArrowLeft" ? -1 : 1))));
          }}>
          {ticks.map((t, i) => <line key={i} x1={0} x2={W} y1={y(t)} y2={y(t)} stroke="var(--color-border)" strokeWidth="1" vectorEffect="non-scaling-stroke" opacity={0.6} />)}
          {min < 0 && <line x1={0} x2={W} y1={y(0)} y2={y(0)} stroke="var(--color-text-dim)" strokeWidth="1" vectorEffect="non-scaling-stroke" />}
          {active != null && <rect x={left + slot * active} y={top} width={slot} height={plotH} fill="var(--color-bg-hover)" opacity={0.6} />}
          {bars.map(({ s, i }, n) => values[i].map((v, b) => v == null || v === 0 ? null :
            <rect key={`${s.key}-${b}`} x={cx(b) - (barW * bars.length) / 2 + n * barW} width={barW * 0.9}
              y={Math.min(y(v), y(0))} height={Math.abs(y(v) - y(0))} fill={color(i)} rx={1} />))}
          {lines.map(({ s, i }) => {
            let d = "";
            values[i].forEach((v, b) => { if (v != null) d += `${d ? "L" : "M"}${cx(b)},${y(v)}`; });
            return <path key={s.key} d={d} fill="none" stroke={color(i)} strokeWidth="2.5" strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />;
          })}
        </svg>
        {active != null && <div role="tooltip" className="pointer-events-none absolute z-10 rounded border border-border bg-bg-card px-3 py-2 text-xs shadow-lg"
          style={{ top: 0, left: `${(cx(active)) / W * 100}%`, transform: active < buckets / 4 ? "translateX(0)" : active > buckets * 3 / 4 ? "translateX(-100%)" : "translateX(-50%)" }}>
          <div className="whitespace-nowrap text-text-muted" style={{ fontSize: 10 }}>{bucketLabel(axisRows[active], config.interval)}</div>
          {multi.map((s, i) => <div key={s.key} className="flex items-center justify-between gap-3 whitespace-nowrap">
            <span className="inline-flex items-center gap-1.5 text-text-muted"><svg width="8" height="8" viewBox="0 0 8 8"><rect width="8" height="8" rx="2" fill={color(i)} /></svg>{name(s)}</span>
            <span className="font-bold tabular-nums text-text">{formatMetric(values[i][active], fmt)}</span>
          </div>)}
        </div>}
      </div>
    </div>
    <div className="relative text-text-dim" style={{ marginLeft: 60, height: 14, fontSize: 10 }} aria-hidden="true">
      {axisRows.map((row, b) => (b % every === 0 && buckets - 1 - b >= every) || b === buckets - 1 ? <span key={b} className="absolute whitespace-nowrap" style={{ left: `${cx(b) / W * 100}%`, transform: "translateX(-50%)" }}>{axisLabel(row, config.interval, b === 0)}</span> : null)}
    </div>
  </div>;
}
