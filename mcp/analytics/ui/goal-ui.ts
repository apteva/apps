// What a goal's numbers mean in words, and its dates as calendar days.
import { formatObjectivePeriod, formatObjectiveValue } from "./dashboard-ui";
import type { ObjectiveMetricQuery, TargetPeriod, TargetProgress } from "./types";

export type Tone = "good" | "warn" | "bad" | "plain";

const STATES: Record<string, [string, Tone]> = {
  on_track: ["On track", "good"],
  behind: ["Behind", "warn"],
  heading_over: ["Heading over", "warn"],
  over: ["Over the limit", "bad"],
  reached: ["Reached", "good"],
  missed: ["Missed", "bad"],
  met: ["Met", "good"],
  not_met: ["Not met yet", "warn"],
  early: ["Just started", "plain"],
  upcoming: ["Not started", "plain"],
  no_data: ["No data yet", "plain"],
  error: ["Not up to date", "bad"],
};

export function goalState(progress?: Partial<TargetProgress> | null): { label: string; tone: Tone } {
  if (!progress) return { label: "Not measured yet", tone: "plain" };
  // The target of a limit is to stay under it, which only the end settles.
  if (progress.health === "reached" && progress.direction === "at_most") return { label: "Kept", tone: "good" };
  const [label, tone] = STATES[progress.health ?? ""] ?? ["Not measured yet", "plain"];
  return { label, tone };
}

// goalPace: where the current pace ends, when that says something.
export function goalPace(progress?: Partial<TargetProgress> | null): string {
  if (!progress || progress.projected_value == null || progress.period_state !== "active") return "";
  if (!["on_track", "behind", "heading_over"].includes(progress.health ?? "")) return "";
  const show = (v: number) => formatObjectiveValue(progress.unit === "count" ? Math.round(v) : v, progress.unit ?? "", progress.currency);
  const expected = progress.health === "behind" && progress.expected_value != null ? `, should be ${show(progress.expected_value)} by now` : "";
  return `On pace for ${show(progress.projected_value)}${expected}`;
}

// goalPerMonth: what the months still to come have to bring, or may still use.
export function goalPerMonth(progress?: Partial<TargetProgress> | null): string {
  if (!progress || progress.per_month == null) return "";
  const show = formatObjectiveValue(progress.unit === "count" ? Math.ceil(progress.per_month) : progress.per_month, progress.unit ?? "", progress.currency);
  return progress.direction === "at_most" ? `${show} a month left to use` : `Needs ${show} a month`;
}

// quietText names the projects that stopped recording what a goal reads.
export function quietText(quiet: Array<{ project_id: string; name?: string; topic: string; last_at: number }>, timezone = "UTC"): string {
  const day = (ms: number) => new Intl.DateTimeFormat("en-GB", { day: "numeric", month: "short", year: "numeric", timeZone: timezone }).format(new Date(ms));
  return `This may be incomplete. Nothing new since: ${quiet.map((q) => `${q.name ? `${q.name}, ` : ""}${q.topic} (${day(q.last_at)})`).join("; ")}.`;
}

const NEEDS_ATTENTION = ["over", "behind", "heading_over", "error", "not_met", "no_data", "early", "on_track", "met", "reached", "upcoming", "missed"];

// goalRank orders goals: the ones that need something first. A finished
// period can no longer be helped, so it goes last.
export function goalRank(progress?: Partial<TargetProgress> | null): number {
  if (!progress) return NEEDS_ATTENTION.indexOf("no_data");
  if (progress.period_state === "ended") return NEEDS_ATTENTION.length;
  const i = NEEDS_ATTENTION.indexOf(progress.health ?? "");
  return i < 0 ? NEEDS_ATTENTION.length : i;
}

export function sortGoals<T extends { status: string; targets: Array<{ last_progress?: TargetProgress }> }>(goals: T[]): T[] {
  const rank = (g: T) => (g.status === "active" ? 0 : 100) + Math.min(...g.targets.map((t) => goalRank(t.last_progress)), 99);
  return goals.map((g, i) => [g, rank(g), i] as const).sort((a, b) => a[1] - b[1] || a[2] - b[2]).map(([g]) => g);
}

export function historySummary(history: TargetPeriod[] | undefined, repeat = "month"): string {
  const judged = (history ?? []).filter((p) => p.status !== "error");
  if (!judged.length) return "";
  const unit = judged.length === 1 ? repeat : `${repeat}s`;
  return `Met ${judged.filter((p) => p.achieved).length} of the last ${judged.length} ${unit}`;
}

export function periodName(start: number, end: number, repeat = "", timezone = "UTC"): string {
  const at = new Date(start);
  const part = (o: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat("en-GB", { ...o, timeZone: timezone }).format(at);
  if (repeat === "month") return part({ month: "long", year: "numeric" });
  if (repeat === "year") return part({ year: "numeric" });
  if (repeat === "quarter") return `Q${Math.floor((Number(part({ month: "numeric" })) - 1) / 3) + 1} ${part({ year: "numeric" })}`;
  return formatObjectivePeriod(start, end, timezone);
}

// dayIn: the calendar day of a moment in a timezone, as YYYY-MM-DD.
export function dayIn(ms: number, timezone = "UTC"): string {
  const parts = Object.fromEntries(new Intl.DateTimeFormat("en-GB", { year: "numeric", month: "2-digit", day: "2-digit", timeZone: timezone || "UTC" })
    .formatToParts(new Date(ms)).map((p) => [p.type, p.value]));
  return `${parts.year}-${parts.month}-${parts.day}`;
}

export type PeriodChoice = "week" | "month" | "quarter" | "year" | "this_month" | "this_quarter" | "custom";

// periodDays: first and last day of this month or quarter, for a day in it.
export function periodDays(choice: "this_month" | "this_quarter", today: string): { first_day: string; last_day: string } {
  const [y, m] = today.split("-").map(Number);
  const from = choice === "this_quarter" ? m - 1 - ((m - 1) % 3) : m - 1;
  const iso = (d: Date) => d.toISOString().slice(0, 10);
  return { first_day: iso(new Date(Date.UTC(y, from, 1))), last_day: iso(new Date(Date.UTC(y, from + (choice === "this_quarter" ? 3 : 1), 0))) };
}

export interface MetricInfo { key: string; label?: string; format?: string; currency?: string }

// goalUnit: the unit a measurement implies, or "" when only the person knows.
export function goalUnit(query: Partial<ObjectiveMetricQuery>, metrics: MetricInfo[] = []): { unit: string; currency: string } {
  if (query.metric) {
    const m = metrics.find((x) => x.key === query.metric);
    // A share of two amounts carries their currency and is still a share.
    if (m?.format === "percent") return { unit: "percent", currency: "" };
    return m?.currency ? { unit: "money", currency: m.currency } : { unit: "", currency: "" };
  }
  if (query.aggregation === "sum_money") return { unit: "money", currency: query.reporting_currency || "EUR" };
  if (!query.aggregation || query.aggregation === "count" || query.aggregation === "distinct") return { unit: "count", currency: "" };
  return { unit: "", currency: "" };
}

// goalQuery keeps only what the chosen measurement uses.
export function goalQuery(config: Record<string, any>): ObjectiveMetricQuery {
  const where = config.where && Object.keys(config.where).length ? { where: config.where } : {};
  if (config.metric) return { metric: config.metric, aggregation: "metric", ...where };
  let aggregation = config.aggregation || (config.value ? "sum" : config.by ? "distinct" : "count");
  if (aggregation === "avg") aggregation = "average";
  if (aggregation === "metric") aggregation = "count";
  const out: Record<string, any> = { aggregation, ...where };
  for (const key of ["app", "topic", "source"]) if (config[key]) out[key] = config[key];
  if (aggregation === "distinct") out.by = config.by || config.value;
  else if (aggregation !== "count") out.value = config.value;
  if (aggregation === "sum_money") {
    for (const key of ["currency_field", "reporting_currency", "amount_unit", "rate_date_field"]) if (config[key]) out[key] = config[key];
  }
  return out as ObjectiveMetricQuery;
}

const WORDS: Record<string, string> = {
  count: "Number of", distinct: "Different", sum: "Total", sum_money: "Total", average: "Average", min: "Lowest", max: "Highest", latest: "Latest", change: "Change in",
};

export function describeQuery(q: ObjectiveMetricQuery, metrics: MetricInfo[] = []): string {
  const bare = (s = "") => s.replace(/^props\./, "");
  const conditions = Object.entries(q.where ?? {}).map(([k, v]) => `${bare(k)} = ${Array.isArray(v) ? v.join(" or ") : v}`);
  let main: string;
  if (q.metric) main = metrics.find((m) => m.key === q.metric)?.label || q.metric;
  else {
    const events = q.topic ? `${q.topic} events` : "events";
    main = q.aggregation === "count" ? `${WORDS.count} ${events}` : `${WORDS[q.aggregation] ?? q.aggregation} ${bare(q.by || q.value)} in ${events}`;
    if (q.app) main += ` from ${q.app}`;
  }
  return [main, ...conditions].join(" · ");
}

// widgetGoal: a widget's settings with the dashboard's filters filled in, as
// a goal can be made from them. A filter set to "all" is no filter.
export function widgetGoal(config: Record<string, any>, filters: Record<string, string>): Record<string, any> {
  const fill = (value: unknown): unknown => {
    if (typeof value !== "string" || !value.startsWith("$filters.")) return value;
    const [key, fallback = ""] = value.slice("$filters.".length).split("|");
    const chosen = filters[key];
    const out = !chosen || chosen === "default" ? fallback : chosen;
    return out === "all" ? "" : out;
  };
  const out = Object.fromEntries(Object.entries(config).map(([k, v]) => [k, fill(v)]).filter(([, v]) => v !== "")) as Record<string, any>;
  if (config.where) out.where = Object.fromEntries(Object.entries(config.where).map(([k, v]) => [k, fill(v)]).filter(([, v]) => v !== ""));
  return out;
}
