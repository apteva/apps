import { describe, expect, test } from "bun:test";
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
    expect(comparisonText({ window: "this_month", change_percent: 12.4, previous_value: 10 })).toBe("+12% vs last month");
    expect(comparisonText({ window: "12mo", change_percent: -3 })).toBe("-3% vs the previous period");
    expect(comparisonText({ window: "this_month", previous_value: 0 })).toBe("nothing in last month");
    expect(comparisonText(undefined)).toBe("");
  });
});
