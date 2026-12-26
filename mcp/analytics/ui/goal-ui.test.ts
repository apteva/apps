import { describe, expect, test } from "bun:test";
import { dayIn, describeQuery, goalPace, goalPerMonth, goalQuery, goalRank, goalState, goalUnit, historySummary, periodDays, periodName, quietText, sortGoals, widgetGoal } from "./goal-ui";

const active = { period_state: "active" as const, unit: "count", direction: "at_least" as const };

describe("goals in words", () => {
  test("states", () => {
    expect(goalState({ ...active, health: "behind" })).toEqual({ label: "Behind", tone: "warn" });
    expect(goalState({ health: "reached", direction: "at_most" }).label).toBe("Kept");
    expect(goalState(undefined).label).toBe("Not measured yet");
  });
  test("pace is shown only when it says something", () => {
    expect(goalPace({ ...active, health: "behind", projected_value: 425.4, expected_value: 419.6 })).toBe("On pace for 425, should be 420 by now");
    expect(goalPace({ ...active, health: "on_track", projected_value: 600 })).toBe("On pace for 600");
    expect(goalPace({ ...active, health: "reached", projected_value: 600 })).toBe("");
    expect(goalPace({ ...active, health: "met" })).toBe("");
  });
  test("goals that need something come first, paused and finished last", () => {
    const goal = (name: string, health: string, status = "active", period_state = "active") => ({ name, status, targets: [{ last_progress: { health, period_state } as any }] });
    const order = sortGoals([goal("ended", "missed", "active", "ended"), goal("ok", "on_track"), goal("paused", "behind", "paused"), goal("late", "behind"), goal("over", "over")]);
    expect(order.map((g) => g.name)).toEqual(["over", "late", "ok", "ended", "paused"]);
    expect(goalRank(undefined)).toBeGreaterThan(goalRank({ health: "behind" }));
  });
  test("history leaves out periods that could not be measured", () => {
    const p = (achieved: boolean, status: any = "ok") => ({ period_start: 0, period_end: 1, target_value: 1, direction: "at_least" as const, achieved, status });
    expect(historySummary([p(true), p(false), p(false, "error"), p(true)], "month")).toBe("Met 2 of the last 3 months");
    expect(historySummary([p(true)], "week")).toBe("Met 1 of the last 1 week");
    expect(historySummary([], "week")).toBe("");
  });
});

describe("goal dates", () => {
  test("days follow the goal's timezone", () => {
    const at = Date.UTC(2026, 11, 1, 3);
    expect(dayIn(at, "UTC")).toBe("2026-12-01");
    expect(dayIn(at, "America/New_York")).toBe("2026-11-30");
  });
  test("this month and this quarter", () => {
    expect(periodDays("this_month", "2028-02-10")).toEqual({ first_day: "2028-02-01", last_day: "2028-02-29" });
    expect(periodDays("this_quarter", "2026-12-26")).toEqual({ first_day: "2026-10-01", last_day: "2026-12-31" });
  });
  test("period names", () => {
    expect(periodName(Date.UTC(2026, 9, 1), Date.UTC(2027, 0, 1), "quarter")).toBe("Q4 2026");
    expect(periodName(Date.UTC(2026, 11, 1), Date.UTC(2027, 0, 1), "month")).toBe("December 2026");
  });
});

describe("goal measurements", () => {
  test("a widget's settings become a goal's query", () => {
    expect(goalQuery({ topic: "signup", window: "30d", where: {}, objective_target_ids: [1] })).toEqual({ aggregation: "count", topic: "signup" });
    expect(goalQuery({ metric: "net", topic: "left over", where: { "props.site": "a" } })).toEqual({ metric: "net", aggregation: "metric", where: { "props.site": "a" } });
    expect(goalQuery({ aggregation: "distinct", by: "session_id", value: "" })).toEqual({ aggregation: "distinct", by: "session_id" });
    expect(goalQuery({ aggregation: "sum", value: "props.n", currency_field: "props.c" })).toEqual({ aggregation: "sum", value: "props.n" });
  });
  test("units follow the measurement where it settles them", () => {
    expect(goalUnit({ aggregation: "count" }).unit).toBe("count");
    expect(goalUnit({ aggregation: "sum_money", reporting_currency: "USD" })).toEqual({ unit: "money", currency: "USD" });
    expect(goalUnit({ metric: "rate" }, [{ key: "rate", format: "percent" }]).unit).toBe("percent");
    expect(goalUnit({ aggregation: "average" }).unit).toBe("");
  });
  test("descriptions", () => {
    expect(describeQuery({ aggregation: "count", topic: "signup", app: "site", where: { "props.plan": "pro" } })).toBe("Number of signup events from site · plan = pro");
    expect(describeQuery({ aggregation: "metric", metric: "net" }, [{ key: "net", label: "Net income" }])).toBe("Net income");
  });
});

test("a widget's dashboard filters are filled in, and all means no filter", () => {
  const config = { metric: "", topic: "sale", app: "$filters.app", where: { "props.site": "$filters.site", "props.kind": "x" }, source: "$filters.source|web" };
  expect(widgetGoal(config, { app: "all", site: "blog" })).toEqual({ topic: "sale", source: "web", where: { "props.site": "blog", "props.kind": "x" } });
});

describe("goals over several months", () => {
  const money = { unit: "money", currency: "EUR" };
  test("say what each month needs, or may still use", () => {
    expect(goalPerMonth({ ...money, direction: "at_least", per_month: 3750 })).toMatch(/^Needs .*3,750.* a month$/);
    expect(goalPerMonth({ ...money, direction: "at_most", per_month: 900 })).toMatch(/900.* a month left to use$/);
    expect(goalPerMonth({ unit: "count", direction: "at_least", per_month: 4.2 })).toBe("Needs 5 a month");
    expect(goalPerMonth({ unit: "percent" })).toBe("");
  });
  test("a share of two amounts is a percentage, not money", () => {
    expect(goalUnit({ metric: "costs" }, [{ key: "costs", format: "percent", currency: "EUR" }])).toEqual({ unit: "percent", currency: "" });
  });
  test("name what stopped arriving", () => {
    expect(quietText([{ project_id: "m", name: "Office", topic: "bill.paid", last_at: Date.UTC(2026, 9, 7) }]))
      .toBe("This may be incomplete. Nothing new since: Office, bill.paid (7 Oct 2026).");
  });
});
