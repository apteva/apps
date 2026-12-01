import { describe, expect, test } from "bun:test";
import { historyStatusText } from "./HistoryLoads";
import { comparisonText, globalMetricWidget, globalWidgetSettings, parseGlobalMetrics } from "./dashboard-ui";

describe("All projects metric entries", () => {
  test("old entries still parse as before", () => {
    const specs = parseGlobalMetrics("monthly_visits:timeseries, monthly_sales:stat, bad key:stat, rate");
    expect(specs.map((s) => [s.metrics[0].key, s.type])).toEqual([["monthly_visits", "timeseries"], ["monthly_sales", "stat"], ["rate", "stat"]]);
    const w = globalMetricWidget(specs[0], globalWidgetSettings(undefined, "UTC"));
    expect(w.config).toEqual({ window: "all", timezone: "UTC", metric: "monthly_visits", interval: "day" });
    expect(globalMetricWidget(specs[1], globalWidgetSettings({}, "UTC")).config.comparison).toBeUndefined();
  });

  test("several metrics on one chart with styles and a window override", () => {
    const [chart] = parseGlobalMetrics("cash_flow_in/bar+cash_flow_out/bar+cash_flow_net/line:timeseries@12mo");
    expect(chart.window).toBe("12mo");
    const w = globalMetricWidget(chart, globalWidgetSettings({ global_interval: "month", global_timezone: "Europe/Paris" }));
    expect(w.config).toEqual({
      window: "12mo", timezone: "Europe/Paris", interval: "month",
      series: [{ metric: "cash_flow_in", style: "bar" }, { metric: "cash_flow_out", style: "bar" }, { metric: "cash_flow_net", style: "line" }],
    });
  });

  test("stats compare with the previous period unless all time or turned off", () => {
    const [stat] = parseGlobalMetrics("cash_flow_net:stat@this_month");
    expect(globalMetricWidget(stat, globalWidgetSettings({})).config.comparison).toBe("previous_period");
    expect(globalMetricWidget(stat, globalWidgetSettings({ global_compare: false })).config.comparison).toBeUndefined();
  });

  test("only a timeseries may combine metrics; tables group by project", () => {
    expect(parseGlobalMetrics("a+b:stat")).toEqual([]);
    const [table] = parseGlobalMetrics("cash_flow_net:table");
    expect(globalMetricWidget(table, globalWidgetSettings({})).config).toMatchObject({ by: "project_id", metric: "cash_flow_net" });
  });

  test("comparison text names the period", () => {
    expect(comparisonText({ window: "this_month", change_percent: 12.4, previous_value: 10 })).toBe("+12% vs the same days last month");
    expect(comparisonText({ window: "custom", change_percent: -3 })).toBe("-3% vs the previous period");
    expect(comparisonText({ window: "this_month", previous_value: 0 })).toBe("nothing in the same days last month");
    expect(comparisonText(undefined)).toBe("");
  });
});

import { PERIOD_OPTIONS, defaultPeriodLabel, periodOptions, windowLabel, withPeriod } from "./dashboard-ui";

describe("period", () => {
  test("windows have readable names", () => {
    expect(windowLabel("this_month")).toBe("This month");
    expect(windowLabel("12mo")).toBe("Last 12 months");
    expect(windowLabel("30d")).toBe("Last 30 days");
    expect(windowLabel("1d")).toBe("Last 1 day");
    expect(windowLabel("all")).toBe("All time");
    expect(windowLabel(undefined)).toBe("");
  });

  test("the picker's first option keeps each entry's own period", () => {
    expect(PERIOD_OPTIONS[0].value).toBe("");
    expect(PERIOD_OPTIONS.map((o) => o.value)).toContain("last_month");
  });

  test("a chosen period applies to every entry; charts pick their own buckets", () => {
    const stat = { type: "stat", title: "x", config: { metric: "a", window: "this_month", comparison: "previous_period" } };
    const chart = { type: "timeseries", title: "x", config: { series: [], window: "12mo", interval: "month" } };
    expect(withPeriod(stat, "")).toBe(stat);
    expect(withPeriod(stat, "last_month").config).toMatchObject({ window: "last_month", comparison: "previous_period" });
    expect(withPeriod(stat, "all").config.comparison).toBeUndefined();
    expect(withPeriod(stat, "30d", false).config.comparison).toBeUndefined();
    expect(withPeriod(chart, "30d").config).toMatchObject({ window: "30d", interval: "auto" });
  });

  test("comparison names longer periods too", () => {
    expect(comparisonText({ window: "30d", change_percent: 5 })).toBe("+5% vs the 30 days before");
    expect(comparisonText({ window: "12mo", change_percent: -2 })).toBe("-2% vs the 12 months before");
  });
});

describe("default period label", () => {
  const s = { window: "all", interval: "month", timezone: "Europe/Paris", compare: true } as any;
  test("names the stats' period and the chart's", () => {
    const specs = parseGlobalMetrics("a:stat@this_month,b:stat@this_month,a/bar+b/line:timeseries@12mo,b:table@this_month");
    expect(defaultPeriodLabel(specs, s)).toBe("This month · 12-month chart");
    expect(periodOptions(defaultPeriodLabel(specs, s))[0]).toEqual({ value: "", label: "This month · 12-month chart" });
  });
  test("one period reads plainly", () => {
    expect(defaultPeriodLabel(parseGlobalMetrics("a:stat@last_month,a:table@last_month"), s)).toBe("Last month");
    expect(defaultPeriodLabel(parseGlobalMetrics("a:timeseries@12mo"), s)).toBe("Last 12 months");
    expect(defaultPeriodLabel(parseGlobalMetrics("a:stat"), s)).toBe("All time");
  });
});

describe("past events status", () => {
  const base = { id: 1, app: "shop", topic: "sale.settled", source_install_id: 7, updated_at: 0 };
  test("reads as progress", () => {
    expect(historyStatusText({ ...base, status: "running", loaded: 1200, skipped: 0 })).toBe(`Loading… ${(1200).toLocaleString()} loaded`);
    expect(historyStatusText({ ...base, status: "done", loaded: 3, skipped: 1 })).toBe("Done, 3 loaded, 1 skipped");
    expect(historyStatusText({ ...base, status: "failed", loaded: 0, skipped: 0, error: "boom" })).toBe("Stopped: boom");
    expect(historyStatusText({ ...base, status: "unsupported", loaded: 0, skipped: 0 })).toContain("does not offer");
  });
});
