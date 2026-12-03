import { afterEach, beforeEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { StorageAlertBanner, StorageView } from "./StorageView";

const initialWindow = new Window();
Object.assign(globalThis, { window: initialWindow, document: initialWindow.document });
const { createRoot } = await import("react-dom/client");
let browser: Window;
let root: Root;
let container: HTMLElement;
const report = {
  database_bytes: 12 * 1024 ** 3, wal_bytes: 2 * 1024 ** 2,
  reusable_bytes: 4 * 1024 ** 3, auto_vacuum: "none",
  oldest_retained: "2026-09-20T00:00:00Z", cleanup_backlog: 1001, backlog_capped: true,
  retention: { summary_days: 30, success_details_days: 7, failure_details_days: 30 },
  alerts: [{ code: "conversion_required", message: "A planned database conversion is required." }],
};
beforeEach(() => {
  browser = new Window();
  Object.assign(globalThis, { window: browser, document: browser.document, HTMLElement: browser.HTMLElement, Event: browser.Event, IS_REACT_ACT_ENVIRONMENT: true });
  container = browser.document.createElement("div") as unknown as HTMLElement;
  browser.document.body.appendChild(container as any);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  await browser.happyDOM.close();
});
test("storage loads on open and labels shared disk versus project backlog", async () => {
  const paths: string[] = [];
  const api = async <T,>(_method: string, path: string) => { paths.push(path); return report as T; };
  await act(async () => root.render(<StorageView api={api} />));
  expect(paths).toEqual(["/storage"]);
  expect(container.textContent).toContain("12.0 GiB");
  expect(container.textContent).toContain("2.0 MiB");
  expect(container.textContent).toContain("4.0 GiB");
  expect(container.textContent).toContain("Cleanup backlog: 1000+");
  expect(container.textContent).toContain("cover this project");
  expect(container.textContent).toContain("Successful call details: 7 days");
  expect(container.querySelector('[role="status"]')?.textContent).toContain("planned database conversion");
  expect(container.textContent).toContain("Freed space is reused");
});
test("the alert banner appears only when storage needs attention and opens storage", async () => {
  let opened = 0;
  const api = async <T,>() => report as T;
  await act(async () => root.render(<StorageAlertBanner api={api} onOpen={() => opened++} />));
  expect(container.textContent).toContain("Automatic conversion cannot run");
  const button = [...container.querySelectorAll("button")].find(b => b.textContent === "Open storage")!;
  await act(async () => { button.dispatchEvent(new browser.Event("click", { bubbles: true }) as any); });
  expect(opened).toBe(1);
  const quiet = async <T,>() => ({ ...report, alerts: [] }) as T;
  await act(async () => root.render(<StorageAlertBanner api={quiet} onOpen={() => {}} />));
  await act(async () => root.render(<StorageAlertBanner key="again" api={quiet} onOpen={() => {}} />));
  expect(container.textContent).toBe("");
});
test("storage reports unavailable metrics without inventing zero disk usage", async () => {
  const api = async <T,>(): Promise<T> => { throw new Error("storage health unavailable"); };
  await act(async () => root.render(<StorageView api={api} />));
  expect(container.querySelector('[role="alert"]')?.textContent).toBe("storage health unavailable");
  expect(container.textContent).not.toContain("0 B");
});
test("a conversion that will run by itself is shown as status, not as an alert", async () => {
  const pending = { ...report, alerts: [], conversion: { state: "pending", reason: "waits for 15 s without calls" } };
  const api = async <T,>() => pending as T;
  await act(async () => root.render(<StorageView api={api} />));
  expect(container.textContent).toContain("Not yet converted");
  expect(container.textContent).toContain("Converts automatically: waits for 15 s without calls");
  expect(container.querySelector('[role="status"]')).toBeNull();
});
