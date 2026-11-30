import { describe, expect, test } from "bun:test";
import { axisLabel, bucketLabel, chartScale, firstFilledBucket, seriesValue } from "./SeriesChart";
import { defaultFlowTemplate, parseFlowTemplate } from "./FlowTemplateForm";
import { WINDOW_OPTIONS } from "./dashboard-ui";

describe("series chart helpers", () => {
  test("reads value before count and ignores bad numbers", () => {
    expect(seriesValue({ value: 12.5, count: 3 })).toBe(12.5);
    expect(seriesValue({ count: 3 })).toBe(3);
    expect(seriesValue({ value: null })).toBeNull();
    expect(seriesValue({ value: "x" })).toBeNull();
    expect(seriesValue(undefined)).toBeNull();
  });

  test("month labels come from the server label, not the UTC bucket", () => {
    const label = bucketLabel({ label: "2026-03", bucket: "2026-02-28T23:00:00Z" }, "month");
    expect(label).toContain("2026");
    expect(label).not.toContain("Feb");
    expect(bucketLabel({ label: "2026-W11" }, "week")).toBe("2026-W11");
  });

  test("scale always includes zero so net below zero shows", () => {
    expect(chartScale([10, 20]).min).toBe(0);
    const s = chartScale([-50, 100]);
    expect(s.min).toBeLessThan(-50);
    expect(s.max).toBeGreaterThan(100);
    expect(chartScale([]).max).toBeGreaterThan(0);
    expect(chartScale([null, 0]).max).toBeGreaterThan(0);
  });
});

describe("chart axis", () => {
  test("leading empty buckets are skipped, gaps after the first value are kept", () => {
    expect(firstFilledBucket([[0, 0, 5, 0, 3], [null, 0, 0, 2, 0]], 5)).toBe(2);
    expect(firstFilledBucket([[0, -4], [0, 0]], 2)).toBe(1);
    expect(firstFilledBucket([[0, 0]], 2)).toBe(2);
  });

  test("month labels are short, with the year on the first bucket and on January", () => {
    const first = axisLabel({ label: "2026-06" }, "month", true);
    const later = axisLabel({ label: "2026-07" }, "month", false);
    const january = axisLabel({ label: "2027-01" }, "month", false);
    expect(first).toMatch(/26/);
    expect(later).not.toMatch(/26/);
    expect(january).toMatch(/27/);
    expect(axisLabel({ label: "2026-W03" }, "week", false)).toBe("2026-W03");
  });
});

describe("in / out / net template form", () => {
  test("defaults have one empty source per side", () => {
    const t = defaultFlowTemplate();
    expect(t.name).toBe("cash_flow");
    expect(t.in).toHaveLength(1);
    expect(t.out).toHaveLength(1);
  });

  test("pasted setup keeps its values and fills the rest", () => {
    const t = parseFlowTemplate(JSON.stringify({
      name: "shop", currency: "USD",
      in: [{ app: "shop", topic: "shop.paid", amount_field: "amount", id_field: "id", date_field: "paid_at" }],
    }));
    expect(t.name).toBe("shop");
    expect(t.currency).toBe("USD");
    expect(t.label).toBe("Cash flow");
    expect(t.in[0].amount_unit).toBe("minor");
    expect(t.in[0].topic).toBe("shop.paid");
    expect(t.out).toHaveLength(1);
    expect(() => parseFlowTemplate("null")).toThrow();
  });

  test("pickers offer the calendar windows", () => {
    const values = WINDOW_OPTIONS.map(o => o.value);
    expect(values).toContain("this_month");
    expect(values).toContain("12mo");
    expect(values).not.toContain("12m");
  });
});

test("day labels read as dates", () => {
  const label = bucketLabel({ label: "2026-10-01" }, "day");
  expect(label).toContain("1");
  expect(label).not.toContain("2026-10-01");
});
