export interface DashboardWidgetResult {
  widget_id: number;
  data?: Record<string, unknown>;
  error?: string;
}

export interface DashboardChoice {
  id: number;
}

export interface DashboardFilterDefault {
  key: string;
  type?: string;
  default?: string;
}

export function defaultDashboardFilters(
  filters: DashboardFilterDefault[],
): Record<string, string> {
  return Object.fromEntries(
    filters.map((filter) => [
      filter.key,
      filter.default || (filter.type === "date_window" ? "30d" : "all"),
    ]),
  );
}

export function selectDashboardID(
  rows: DashboardChoice[],
  preferredID: number,
  storedID: number,
): number {
  return (
    rows.find((row) => row.id === preferredID)?.id ||
    rows.find((row) => row.id === storedID)?.id ||
    rows[0]?.id ||
    0
  );
}

export interface ObjectiveQueryLike {
  aggregation?: string;
  app?: string;
  topic?: string;
  source?: string;
  value?: string;
  by?: string;
  where?: Record<string, unknown>;
  currency_field?: string;
  reporting_currency?: string;
  amount_unit?: string;
  rate_date_field?: string;
}

export function metricAggregation(config: Record<string, unknown>): string {
  const explicit =
    typeof config.aggregation === "string"
      ? config.aggregation.toLowerCase().trim()
      : "";
  if (explicit === "avg") return "average";
  if (explicit) return explicit;
  if (
    typeof config.by === "string" &&
    config.by &&
    !(typeof config.value === "string" && config.value)
  )
    return "distinct";
  if (typeof config.value === "string" && config.value) return "sum";
  return "count";
}

export function objectiveTargetIDs(config: Record<string, unknown>): number[] {
  if (!Array.isArray(config.objective_target_ids)) return [];
  return [
    ...new Set(
      config.objective_target_ids
        .map(Number)
        .filter((id) => Number.isSafeInteger(id) && id > 0),
    ),
  ];
}

function stableRecord(value: unknown): string {
  if (!value || typeof value !== "object" || Array.isArray(value)) return "{}";
  return JSON.stringify(
    Object.fromEntries(
      Object.entries(value as Record<string, unknown>).sort(([a], [b]) =>
        a.localeCompare(b),
      ),
    ),
  );
}

export function objectiveMatchesMetric(
  config: Record<string, unknown>,
  query: ObjectiveQueryLike,
): boolean {
  const aggregation = metricAggregation(config);
  const targetAggregation =
    query.aggregation === "avg" ? "average" : query.aggregation || "count";
  if (aggregation !== targetAggregation) return false;
  for (const key of ["app", "topic", "source"] as const) {
    if (String(config[key] ?? "") !== String(query[key] ?? "")) return false;
  }
  if (
    ["sum", "sum_money", "average", "min", "max", "latest", "change"].includes(
      aggregation,
    )
  ) {
    if (String(config.value ?? "") !== String(query.value ?? "")) return false;
  }
  if (aggregation === "sum_money") {
    for (const key of [
      "currency_field",
      "reporting_currency",
      "amount_unit",
      "rate_date_field",
    ] as const) {
      if (String(config[key] ?? "") !== String(query[key] ?? "")) return false;
    }
  }
  if (aggregation === "distinct") {
    if (String(config.by ?? config.value ?? "") !== String(query.by ?? ""))
      return false;
  }
  return stableRecord(config.where) === stableRecord(query.where);
}

export function formatMetric(
  value: number | null,
  config: Record<string, unknown>,
): string {
  if (value == null || !Number.isFinite(value)) return "—";
  const raw = value;
  const configuredScale = Number(config.scale ?? 1);
  const numeric =
    raw * (Number.isFinite(configuredScale) ? configuredScale : 1);
  const configuredDecimals = Number(config.decimals);
  const hasConfiguredDecimals = Number.isFinite(configuredDecimals);
  const decimals = Math.max(
    0,
    Math.min(6, hasConfiguredDecimals ? Math.floor(configuredDecimals) : 2),
  );
  const moneyAggregation = metricAggregation(config) === "sum_money";
  if (config.format === "currency" || moneyAggregation) {
    const currency =
      typeof config.currency === "string" && config.currency
        ? config.currency
        : typeof config.reporting_currency === "string" &&
            config.reporting_currency
          ? config.reporting_currency
          : "USD";
    return new Intl.NumberFormat("en-US", {
      style: "currency",
      currency: /^[A-Za-z]{3}$/.test(currency) ? currency.toUpperCase() : "USD",
      minimumFractionDigits: hasConfiguredDecimals ? decimals : 0,
      maximumFractionDigits: decimals,
    }).format(numeric);
  }
  if (config.format === "percent") {
    return new Intl.NumberFormat("en-US", {
      style: "percent",
      minimumFractionDigits: hasConfiguredDecimals ? decimals : 0,
      maximumFractionDigits: hasConfiguredDecimals ? decimals : 1,
    }).format(config.percent_input === "points" ? numeric / 100 : numeric);
  }
  const formatted = new Intl.NumberFormat("en-US", {
    ...(config.format === "compact" || config.compact === true
      ? { notation: "compact" as const }
      : {}),
    ...(hasConfiguredDecimals
      ? { minimumFractionDigits: decimals, maximumFractionDigits: decimals }
      : {}),
  }).format(numeric);
  return typeof config.unit === "string" && config.unit
    ? `${formatted} ${config.unit}`
    : formatted;
}

export interface AreaChartPoint {
  index?: number;
  x: number;
  y: number;
}

export function areaChartGeometry(
  values: Array<number | null>,
  width = 300,
  height = 72,
  timestamps?: number[],
): {
  points: AreaChartPoint[];
  linePath: string;
  areaPath: string;
  baseline: number;
} {
  const pad = 8,
    top = 8,
    bottom = height - 6;
  const valid = values.filter(
    (v): v is number => v != null && Number.isFinite(v),
  );
  const min = Math.min(0, ...valid),
    max = Math.max(1, ...valid),
    span = max - min;
  const y = (value: number) => bottom - ((value - min) / span) * (bottom - top);
  const baseline = y(0);
  const first = timestamps?.[0] ?? 0,
    last = timestamps?.at(-1) ?? values.length - 1;
  const points: AreaChartPoint[] = [];
  const segments: AreaChartPoint[][] = [];
  let segment: AreaChartPoint[] = [];
  values.forEach((value, index) => {
    if (value == null || !Number.isFinite(value)) {
      if (segment.length) segments.push(segment);
      segment = [];
      return;
    }
    const time = timestamps?.[index] ?? index;
    const point = {
      index,
      x:
        last > first
          ? pad + ((time - first) / (last - first)) * (width - pad * 2)
          : width / 2,
      y: y(value),
    };
    points.push(point);
    segment.push(point);
  });
  if (segment.length) segments.push(segment);
  const path = (points: AreaChartPoint[]) =>
    points.map((p, i) => `${i === 0 ? "M" : "L"} ${p.x} ${p.y}`).join(" ");
  return {
    points,
    baseline,
    linePath: segments.map(path).join(" "),
    areaPath: segments
      .map(
        (ps) =>
          `${path(ps)} L ${ps.at(-1)!.x} ${baseline} L ${ps[0].x} ${baseline} Z`,
      )
      .join(" "),
  };
}

export function areaChartEndMarkerPath(
  points: AreaChartPoint[],
  baseline: number,
): string {
  const point = points.at(-1) ?? { x: 292, y: baseline };
  // A nearly zero-length path with a round, non-scaling stroke renders as a
  // true screen-space dot. An SVG circle is distorted when the chart uses
  // preserveAspectRatio="none" to fill a wide dashboard card.
  return `M ${point.x} ${point.y} h 0.001`;
}

export function resolveMetricConfig(
  config: Record<string, unknown>,
  filters: Record<string, string>,
): Record<string, unknown> {
  const out = { ...config };
  for (const [key, value] of Object.entries(out)) {
    if (typeof value === "string" && value.startsWith("$filters.")) {
      out[key] = filters[value.slice("$filters.".length)] || value;
    }
  }
  return out;
}

export function resolvedWindow(
  config: Record<string, unknown>,
  filters: Record<string, string>,
): string {
  const raw = typeof config.window === "string" ? config.window : "24h";
  if (!raw.startsWith("$filters.")) return raw;
  return filters[raw.slice("$filters.".length)] || "all";
}

export function isCurrentRequest(
  responseSequence: number,
  currentSequence: number,
): boolean {
  return responseSequence === currentSequence;
}

export function scopedAppURL(path: string, projectID: string): string {
  const separator = path.includes("?") ? "&" : "?";
  return `${path}${separator}project_id=${encodeURIComponent(projectID)}`;
}

export function batchResultsByID(
  results: DashboardWidgetResult[],
): Record<number, Record<string, unknown>> {
  return Object.fromEntries(
    results.map((result) => [
      result.widget_id,
      result.error ? { error: result.error } : (result.data ?? {}),
    ]),
  );
}

export function dedupeWidgetGoals(
  widgetIDs: number[],
  dataByWidget: Record<number, Record<string, any>>,
): Record<number, Record<string, any>> {
  const seen = new Set<number>();
  const out = { ...dataByWidget };
  for (const widgetID of widgetIDs) {
    const data = dataByWidget[widgetID];
    if (!data || !Array.isArray(data.goals)) continue;
    out[widgetID] = {
      ...data,
      goals: data.goals.filter((goal: Record<string, unknown>) => {
        const targetID = Number(goal.target_id);
        if (!Number.isSafeInteger(targetID) || targetID <= 0) return true;
        if (seen.has(targetID)) return false;
        seen.add(targetID);
        return true;
      }),
    };
  }
  return out;
}

export function partitionDashboardWidgets<T extends { type: string }>(
  widgets: T[],
): { stats: T[]; charts: T[] } {
  return {
    stats: widgets.filter((widget) => widget.type === "stat"),
    charts: widgets.filter((widget) => widget.type !== "stat"),
  };
}

export function objectiveMonthBounds(month: string): {
  start: number;
  end: number;
} {
  if (!/^\d{4}-\d{2}$/.test(month)) throw new Error("month must be YYYY-MM");
  const [year, monthNumber] = month.split("-").map(Number);
  if (monthNumber < 1 || monthNumber > 12) throw new Error("invalid month");
  return {
    start: Date.UTC(year, monthNumber - 1, 1),
    end: Date.UTC(year, monthNumber, 1),
  };
}

export function objectiveProgressWidth(percent?: number): number {
  if (!Number.isFinite(percent)) return 0;
  return Math.max(0, Math.min(100, percent as number));
}

export function formatObjectiveValue(
  value: number,
  unit: string,
  currency = "",
): string {
  if (unit === "money") {
    return new Intl.NumberFormat("en-US", {
      style: "currency",
      currency: /^[A-Za-z]{3}$/.test(currency) ? currency.toUpperCase() : "USD",
      maximumFractionDigits: 2,
    }).format(value);
  }
  if (unit === "percent")
    return `${value.toLocaleString(undefined, { maximumFractionDigits: 1 })}%`;
  return value.toLocaleString(undefined, { maximumFractionDigits: 2 });
}

export function formatObjectivePeriod(
  start: number,
  end: number,
  timezone = "UTC",
): string {
  const formatter = new Intl.DateTimeFormat("en-US", {
    year: "numeric",
    month: "short",
    day: "numeric",
    timeZone: timezone || "UTC",
  });
  return `${formatter.format(new Date(start))} - ${formatter.format(new Date(end - 1))}`;
}

// Windows every picker offers. Rolling windows count back from now;
// calendar windows follow the widget's timezone ("mo" is months, "m" minutes).
export const WINDOW_OPTIONS: Array<{ value: string; label: string }> = [
  { value: "7d", label: "7d" },
  { value: "30d", label: "30d" },
  { value: "90d", label: "90d" },
  { value: "this_month", label: "This month" },
  { value: "last_month", label: "Last month" },
  { value: "12mo", label: "12 months" },
  { value: "all", label: "All" },
];

// All projects Home: each global_metrics entry is "key:type". A timeseries
// entry may chart several metrics together, each with a style:
// "in/bar+out/bar+net/line:timeseries". "@window" after the type overrides
// the widget's window for that entry ("in:stat@this_month",
// "net:timeseries@12mo"). Keys name metrics of the global catalog; the
// server refuses anything else.
export interface GlobalMetricSeries {
  key: string;
  style: "bar" | "line";
}
export interface GlobalMetricSpec {
  id: string;
  type: "stat" | "timeseries" | "table";
  metrics: GlobalMetricSeries[];
  window?: string;
}

const METRIC_KEY = /^[a-zA-Z0-9_-]+$/;

export function parseGlobalMetrics(raw: unknown): GlobalMetricSpec[] {
  if (typeof raw !== "string") return [];
  const out: GlobalMetricSpec[] = [];
  for (const entry of raw.split(",").map((part) => part.trim()).filter(Boolean)) {
    const at = entry.lastIndexOf(":");
    const body = at >= 0 ? entry.slice(0, at).trim() : entry;
    const [requested, windowOverride] = (at >= 0 ? entry.slice(at + 1).trim() : "stat").split("@", 2).map((part) => part.trim());
    const window = windowOverride && /^[a-z0-9_]+$/.test(windowOverride) ? windowOverride : undefined;
    const type: GlobalMetricSpec["type"] = requested === "timeseries" || requested === "table" ? requested : "stat";
    const metrics = body.split("+").map((part) => {
      const [key, style] = part.split("/", 2).map((s) => s.trim());
      return { key, style: style === "bar" ? "bar" : "line" } as GlobalMetricSeries;
    });
    if (!metrics.length || metrics.some((m) => !METRIC_KEY.test(m.key))) continue;
    if (type !== "timeseries" && metrics.length > 1) continue;
    out.push({ id: `${body}:${type}${window ? "@" + window : ""}`, type, metrics: metrics.slice(0, 8), ...(window ? { window } : {}) });
  }
  return out;
}

export interface GlobalWidgetSettings {
  window: string;
  interval: string;
  timezone: string;
  compare: boolean;
}

export function globalWidgetSettings(settings: Record<string, unknown> | undefined, defaultTimezone = "UTC"): GlobalWidgetSettings {
  const text = (key: string, fallback: string) => {
    const value = settings?.[key];
    return typeof value === "string" && value.trim() ? value.trim() : fallback;
  };
  return {
    window: text("global_window", "all"),
    interval: text("global_interval", "day"),
    timezone: text("global_timezone", defaultTimezone),
    compare: settings?.global_compare !== false,
  };
}

// globalMetricWidget is the widget sent to /global-query-widget.
export function globalMetricWidget(spec: GlobalMetricSpec, s: GlobalWidgetSettings): { type: string; title: string; config: Record<string, unknown> } {
  const window = spec.window || s.window;
  const shared = { window, timezone: s.timezone };
  const title = spec.metrics.map((m) => m.key).join(" · ");
  if (spec.type === "timeseries" && spec.metrics.length > 1) {
    return { type: "timeseries", title, config: { ...shared, interval: s.interval, series: spec.metrics.map((m) => ({ metric: m.key, style: m.style })) } };
  }
  const metric = spec.metrics[0].key;
  if (spec.type === "timeseries") return { type: "timeseries", title, config: { ...shared, metric, interval: s.interval } };
  if (spec.type === "table") return { type: "table", title, config: { ...shared, metric, by: "project_id", limit: 25 } };
  return { type: "stat", title, config: { ...shared, metric, ...(s.compare && window !== "all" ? { comparison: "previous_period" } : {}) } };
}

// comparisonText describes a stat's previous-period comparison, e.g.
// "+12% vs last month". Empty when there is nothing to compare.
export function comparisonText(comparison: Record<string, any> | undefined): string {
  if (!comparison) return "";
  const against: Record<string, string> = { this_month: "the same days last month", last_month: "the month before", this_week: "the same days last week", last_week: "the week before" };
  const w = String(comparison.window ?? "");
  const label = against[w] || (/^\d+(mo|d|h)$/.test(w) ? `the ${windowLabel(w).toLowerCase().replace(/^last /, "")} before` : "the previous period");
  const pct = Number(comparison.change_percent);
  if (!Number.isFinite(pct)) return Number(comparison.previous_value) === 0 ? `nothing in ${label}` : "";
  return `${pct > 0 ? "+" : ""}${Math.round(pct)}% vs ${label}`;
}

// windowLabel names a window for people: "This month", "Last 30 days",
// "Last 12 months", "All time". Unknown windows are shown as given.
export function windowLabel(window: unknown): string {
  const w = String(window ?? "").trim();
  const fixed: Record<string, string> = {
    this_month: "This month", last_month: "Last month", this_week: "This week", last_week: "Last week",
    all: "All time", "24h": "Last 24 hours", "": "",
  };
  if (w in fixed) return fixed[w];
  const m = /^(\d+)(mo|d|h|m)$/.exec(w);
  if (!m) return w;
  const n = Number(m[1]);
  const unit = { mo: "month", d: "day", h: "hour", m: "minute" }[m[2] as "mo" | "d" | "h" | "m"];
  return `Last ${n} ${unit}${n === 1 ? "" : "s"}`;
}

// The period picker on the All projects widget: "" keeps each entry's own.
export const PERIOD_OPTIONS: Array<{ value: string; label: string }> = [
  { value: "", label: "Default" },
  ...["this_month", "last_month", "this_week", "last_week", "7d", "30d", "90d", "6mo", "12mo", "24mo", "all"].map((value) => ({ value, label: windowLabel(value) })),
];

// defaultPeriodLabel names what the widget shows when no period is picked,
// from its own entries: "This month" when they agree, otherwise the stats'
// period followed by the others ("This month · 12-month chart").
export function defaultPeriodLabel(specs: GlobalMetricSpec[], s: GlobalWidgetSettings): string {
  const charts = new Set<string>(), others: string[] = [];
  for (const spec of specs) {
    const w = spec.window || s.window;
    if (spec.type === "timeseries") charts.add(w);
    else if (!others.includes(w)) others.push(w);
  }
  const parts = others.map(windowLabel);
  for (const w of charts) {
    if (others.includes(w)) continue;
    const m = /^(\d+)(mo|d)$/.exec(w);
    if (m) parts.push(`${m[1]}-${m[2] === "mo" ? "month" : "day"} chart`);
    else if (w === "all") parts.push("all-time chart");
    else parts.push(`${windowLabel(w).toLowerCase()} chart`);
  }
  if (!others.length && charts.size === 1) return windowLabel([...charts][0]);
  return parts.filter(Boolean).join(" · ") || "Default";
}

// periodOptions is the period picker's list; the first entry keeps each
// entry's own period and is named after it.
export function periodOptions(defaultLabel: string): Array<{ value: string; label: string }> {
  return [{ value: "", label: defaultLabel || "Default" }, ...PERIOD_OPTIONS.slice(1)];
}

// withPeriod applies a chosen period to every entry; a chart then picks its
// buckets from the range.
export function withPeriod(widget: { type: string; title: string; config: Record<string, unknown> }, period: string, compare = true) {
  if (!period) return widget;
  const config: Record<string, unknown> = { ...widget.config, window: period };
  if (widget.type === "timeseries") config.interval = "auto";
  if (widget.type === "stat") {
    if (compare && period !== "all") config.comparison = "previous_period";
    else delete config.comparison;
  }
  return { ...widget, config };
}

// propertyFilter turns the Overview's "property = value" boxes into a where
// clause. Events keep 5 and "5" apart, and nobody typing in a box knows which
// one an app sent, so both readings are asked for.
export function propertyFilter(key: string, value: string): Record<string, unknown> | undefined {
  const name = key.trim().replace(/^props\./, "");
  const text = value.trim();
  if (!name || !text) return undefined;
  const readings: unknown[] = [text];
  if (text === "true" || text === "false") readings.push(text === "true");
  else if (Number.isFinite(Number(text))) readings.push(Number(text));
  return { [`props.${name}`]: readings.length > 1 ? readings : text };
}

// propertyNames lists the simple properties seen on some events, most common
// first, as the "props.x" names every query uses.
export function propertyNames(events: Array<{ props?: Record<string, unknown> }>): string[] {
  const seen = new Map<string, number>();
  for (const event of events) {
    for (const [key, value] of Object.entries(event.props ?? {})) {
      if (value === null || typeof value !== "object") seen.set(key, (seen.get(key) ?? 0) + 1);
    }
  }
  return [...seen].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).map(([key]) => `props.${key}`);
}
