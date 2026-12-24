import { expect, test } from "bun:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { OutcomeChart, overviewFigures } from "./CallsOverviewWidget";

const totals = { calls: 6, answered_person: 1, answered_ai: 2, missed: 0, abandoned: 0, failed: 0, active: 0, answer_rate: 100, average_wait_seconds: 3, average_length_seconds: 60 };
const bucket = { from: "2026-01-01T10:00:00Z", until: "2026-01-01T11:00:00Z", answered_person: 1, answered_ai: 2, missed: 0, abandoned: 0 };
const chart = (answered_outside_number?: number) => renderToStaticMarkup(createElement(OutcomeChart, {
  data: { generated_at: bucket.until, granularity: "hour", totals, numbers: [], buckets: [{ ...bucket, answered_outside_number }] },
}));
const outside = (count?: number) => overviewFigures({ ...totals, answered_outside_number: count }).find((figure) => figure.label === "Outside number")?.value;

test("calls answered on an outside number have their own figure and bar", () => {
  expect(outside(3)).toBe("3");
  expect(chart(3)).toContain("Peak 6 calls per hour");
  expect(chart(3)).toContain('fill="var(--recurring)" opacity');
});

test("a server that does not count outside numbers shows none", () => {
  expect(outside()).toBe("0");
  expect(chart()).toContain("Peak 3 calls per hour");
  expect(chart()).not.toContain('fill="var(--recurring)" opacity');
});
