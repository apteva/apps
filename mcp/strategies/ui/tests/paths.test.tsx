import { afterEach, expect, test } from "bun:test";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { PathControls } from "../PathControls";
import { PaperRisk } from "../../../trading/ui/PathReport";
let root: Root;
let node: HTMLElement;
function mount() {
  node = document.createElement("div");
  document.body.appendChild(node);
  root = createRoot(node);
}
afterEach(async () => {
  await act(async () => root.unmount());
  node.remove();
});
const run = {
  id: 7,
  portfolio_id: 4,
  strategy_id: 1,
  name: "Breakout",
  status: "completed",
};
const dist = {
  low: -1,
  high: 2,
  p05: -1,
  p50: 0.4,
  p95: 1.5,
  counts: [1, 3, 2],
};
const report = {
  id: "r1",
  source_backtest_id: 7,
  name: "Breakout",
  strategy_version: 2,
  config: {
    method: "block",
    seed: 42,
    paths: 10000,
    horizon: 21,
    scale: 1,
    block: 5,
    floor_pct: 50,
    drawdown_pct: 10,
  },
  capital: 100000,
  observations: 47,
  start: "2026-10-02",
  end: "2026-12-11",
  unit: "sessions",
  assessment: "Limited sample",
  warnings: ["Marked daily"],
  results: {
    fan: [
      [0, 0, 0, 0],
      [1, -1, 0.3, 2],
    ],
    return_pct: dist,
    max_drawdown_pct: dist,
    loss: 0.43,
    breach: 0.22,
    ruin: 0,
    es95_pct: 1,
    var95_pct: 0.8,
    longest_loss_streak: dist,
    longest_underwater: dist,
    ending_underwater: 0.25,
  },
};
test("paired simulation uses the selected source and only a matching portfolio", async () => {
  mount();
  const writes: any[] = [];
  const api: any = async (m: string, p: string, q: any, b: any) => {
    if (m === "POST") {
      writes.push({ p, b });
      return { report };
    }
    return { reports: writes.length ? [report] : [] };
  };
  await act(async () =>
    root.render(
      <PathControls
        api={api}
        source={run}
        runs={[
          run,
          { ...run, id: 9, name: "Baseline" },
          { ...run, id: 11, portfolio_id: 6, name: "Outside" },
        ]}
      />,
    ),
  );
  expect(node.textContent).not.toContain("Outside");
  const select = node.querySelectorAll("select")[1];
  await act(async () => {
    select.value = "9";
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
  await act(async () => {
    node
      .querySelector("form")!
      .dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
  });
  expect(writes.length).toBe(1);
  expect(writes[0].p).toBe("/simulations");
  expect(writes[0].b.config).toMatchObject({
    method: "block",
    paths: 10000,
    baseline_id: 9,
    seed: 42,
  });
  expect(node.querySelectorAll("svg").length).toBe(3);
  expect(node.textContent).toContain("43.00%");
});
test("Trading reports are read-only and show risk warnings", async () => {
  mount();
  const calls: any[] = [];
  const api: any = async (m: string, p: string, q: any) => {
    calls.push([m, p, q]);
    return { reports: [report] };
  };
  await act(async () => root.render(<PaperRisk api={api} portfolio={4} />));
  expect(calls).toEqual([["GET", "/paper-risk", { portfolio_id: "4" }]]);
  expect(node.textContent).toContain("Limited sample");
  expect(node.textContent).toContain("Expected shortfall");
  expect(node.textContent).toContain("0 observed");
});
