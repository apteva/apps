import {afterEach, beforeAll, expect, test} from "bun:test";
import {Window} from "happy-dom";
import React, {act} from "react";
import type {Root} from "react-dom/client";
import InstancesMachinesWidget, {machineSubtitle, machinesShown} from "./InstancesMachinesWidget";
import InstancesIncidentsWidget, {attentionMachines, incidentPeak, incidentSummary} from "./InstancesIncidentsWidget";
import InstancesTrendWidget, {trendMachine, trendStats} from "./InstancesTrendWidget";
import {apiURL, formatBytes, formatUptime, machineKind, pageLink, relativeTime, type WidgetInstance} from "./widget-common";
import {panelFocusInstanceID} from "./InstancesPanel";

let createRoot: typeof import("react-dom/client").createRoot;
const win = new Window({url: "http://localhost"});
let root: Root | undefined;
let container: HTMLDivElement;
const originalFetch = globalThis.fetch;
beforeAll(async () => {
  Object.assign(globalThis, {window: win, document: win.document, navigator: win.navigator, HTMLElement: win.HTMLElement, IS_REACT_ACT_ENVIRONMENT: true});
  createRoot = (await import("react-dom/client")).createRoot;
});
afterEach(async () => {
  if (root) await act(async () => root!.unmount());
  root = undefined;
  container?.remove();
  globalThis.fetch = originalFetch;
});
async function render(element: React.ReactNode) {
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(element));
  await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
}
const response = (body: unknown) => new Response(JSON.stringify(body), {headers: {"Content-Type": "application/json"}});

const machine = (over: Partial<WidgetInstance>): WidgetInstance => ({id: 1, name: "m", provider: "external", status: "ready", local: false, connected: true, monitoring: "running", open_spike: false, health: "ok", ...over});
const metrics = {cpu_pct: 42, cores: 4, mem_used_bytes: 4 * 2 ** 30, mem_total_bytes: 8 * 2 ** 30, mem_pct: 50, disk_used_bytes: 97, disk_total_bytes: 100, disk_pct: 97, disk_mount: "/data", load_1: 1.5, uptime_s: 90000, rx_bps: 2048, tx_bps: 1024};
const summary = {
  instances: [
    machine({id: 3, name: "broken", health: "error", status: "error", error: "provider says no", reasons: ["Error"]}),
    machine({id: 2, name: "apteva-pi3", connected: false, health: "offline", last_seen_at: new Date(Date.now() - 3 * 3600000).toISOString(), connect_mode: "reverse_tunnel", reasons: ["Offline"]}),
    machine({id: 0, name: "localhost", local: true, provider: "local", health: "critical", reasons: ["Disk 97%"], metrics, open_spike: true}),
    machine({id: 4, name: "web", provider: "hetzner", region: "fsn1", health: "ok", metrics: {...metrics, cpu_pct: 10, disk_pct: 20}}),
  ],
  counts: {total: 4, online: 2, offline: 1, problems: 3, removing: 2},
  generated_at: new Date().toISOString(), warn_pct: 80, critical_pct: 95,
};

test("helpers format sizes, uptime, ages and machine kinds", () => {
  expect(formatBytes(0)).toBe("0 B");
  expect(formatBytes(1536)).toBe("1.5 KB");
  expect(formatBytes(8 * 2 ** 30)).toBe("8.0 GB");
  expect(formatUptime(90000)).toBe("1d 1h");
  expect(formatUptime(3700)).toBe("1h 1m");
  expect(relativeTime(undefined)).toBe("never");
  expect(relativeTime(Date.now() - 5 * 60000)).toBe("5 min ago");
  expect(machineKind({local: true, provider: "local"})).toBe("This server");
  expect(machineKind({local: false, provider: "hetzner"})).toBe("Hetzner");
  expect(machineKind({local: false, provider: "external", platform: "macos"})).toBe("Mac");
  expect(machineKind({local: false, provider: "external", connect_mode: "reverse_tunnel"})).toBe("Tunnel");
});

test("links and API URLs carry install and project and open one machine", () => {
  const props = {appName: "instances", installId: 40, projectId: "p1"};
  expect(apiURL(props, "instances-summary")).toBe("/api/apps/instances/api/instances-summary?install_id=40&project_id=p1");
  expect(pageLink(props, 7)).toBe("/apps/instances/page?install_id=40&project_id=p1&instance_id=7");
  expect(pageLink({installId: 40, dashboardScope: "global"})).toBe("/apps/instances/page?install_id=40");
  expect(panelFocusInstanceID("?install_id=40&instance_id=7")).toBe(7);
  expect(panelFocusInstanceID("instance_id=0")).toBe(0);
  expect(panelFocusInstanceID("?instance_id=x")).toBeUndefined();
  expect(panelFocusInstanceID("")).toBeUndefined();
});

test("problems-only and the row limit", () => {
  const all = summary.instances;
  expect(machinesShown(all, false, 2)).toEqual({shown: all.slice(0, 2), hidden: 2});
  expect(machinesShown(all, true, 10).shown.map((i) => i.name)).toEqual(["broken", "apteva-pi3", "localhost"]);
  expect(machineSubtitle(all[1])).toBe("Offline · last seen 3 h ago");
  expect(machineSubtitle(all[3])).toBe("fsn1 · up 1d 1h");
  expect(machineSubtitle(machine({monitoring: "disabled"}))).toBe("Monitoring off");
  expect(machineSubtitle(machine({health: "warning", metrics: {...metrics, sample_age_ms: 3 * 86400000}}))).toBe("Last metrics 3 d ago");
});

test("Machines widget lists problems first with meters and links", async () => {
  const urls: string[] = [];
  globalThis.fetch = (async (input: any) => { urls.push(String(input)); return response(summary); }) as unknown as typeof fetch;
  await render(<InstancesMachinesWidget appName="instances" installId={40} dashboardScope="global" widgetSize="half" />);
  const text = container.textContent || "";
  expect(urls[0]).toBe("/api/apps/instances/api/instances-summary?install_id=40");
  expect(text).toContain("4 machines · 2 online · 1 offline · 3 need attention · 2 being removed");
  expect(text.indexOf("broken")).toBeLessThan(text.indexOf("localhost"));
  expect(text).toContain("Disk 97%");
  expect(text).toContain("provider says no");
  const links = Array.from(container.querySelectorAll("a")).map((a) => a.getAttribute("href"));
  expect(links).toContain("/apps/instances/page?install_id=40&instance_id=0");
  // Half size: CPU, Memory, Disk meters only on live machines.
  expect(container.querySelectorAll('[title^="Disk:"]').length).toBe(2);
  expect(text).not.toContain("Network");
});

test("Machines widget full size adds load and network", async () => {
  globalThis.fetch = (async () => response(summary)) as unknown as typeof fetch;
  await render(<InstancesMachinesWidget installId={40} widgetSize="full" />);
  expect(container.textContent).toContain("Network");
  expect(container.textContent).toContain("2.0 KB/s");
});

test("Machines widget shows an error without data", async () => {
  globalThis.fetch = (async () => new Response(JSON.stringify({error: "monitoring unavailable"}), {status: 500})) as unknown as typeof fetch;
  await render(<InstancesMachinesWidget installId={40} />);
  expect(container.textContent).toContain("monitoring unavailable");
});

const incidents = {
  incidents: [
    {instance_id: 0, instance_name: "localhost", id: "a", start: Date.now() - 120000, updated: Date.now(), peak: 99, peak_at: Date.now(), core_peak: 100, reason: "CPU ≥90%", open: true, duration_ms: 120000, top_process: "ffmpeg", top_process_cpu: 80},
    {instance_id: 4, instance_name: "web", id: "b", start: Date.now() - 7200000, end: Date.now() - 7000000, updated: Date.now() - 7000000, peak: 93, peak_at: 0, core_peak: 0, reason: "CPU ≥90%", open: false, duration_ms: 200000},
  ],
  count: 2, open: 1, hours: 24,
};

test("incident helpers", () => {
  expect(incidentSummary([], 24)).toBe("No CPU spikes in 24 h");
  expect(incidentPeak({peak: 62.2, core_peak: 100, reason: "Core ≥95% for 1s"})).toBe("CPU peak 62% · busiest core 100%");
  expect(incidentPeak({peak: 99, core_peak: 100, reason: "CPU ≥90%"})).toBe("CPU peak 99%");
  expect(incidentSummary(incidents.incidents as any, 168)).toBe("2 spikes in 7 d · 1 ongoing");
  expect(incidentSummary(incidents.incidents as any, 24, 30)).toBe("30 spikes in 24 h · 1 ongoing · latest 2 shown");
  expect(attentionMachines([...summary.instances, machine({id: 9, monitoring: "stale"})]).map((i) => i.id)).toEqual([3, 2, 9]);
});

test("Incidents widget shows machines down and spikes with top process", async () => {
  const urls: string[] = [];
  globalThis.fetch = (async (input: any) => {
    const url = String(input);
    urls.push(url);
    return response(url.includes("instances-incidents") ? incidents : summary);
  }) as unknown as typeof fetch;
  await render(<InstancesIncidentsWidget installId={40} widgetSettings={{hours: 24}} />);
  const text = container.textContent || "";
  expect(urls.some((u) => u.includes("instances-incidents?hours=24&limit=6&install_id=40"))).toBe(true);
  expect(text).toContain("apteva-pi3");
  expect(text).toContain("Offline since 3 h ago");
  expect(text).toContain("2 spikes in 24 h · 1 ongoing");
  expect(text).toContain("top: ffmpeg (80%)");
  expect(text).toContain("ongoing for 2m 0s");
});

test("Incidents widget says all quiet", async () => {
  globalThis.fetch = (async (input: any) => response(String(input).includes("incidents") ? {incidents: [], count: 0, open: 0, hours: 24} : {...summary, instances: [summary.instances[3]]})) as unknown as typeof fetch;
  await render(<InstancesIncidentsWidget installId={40} />);
  expect(container.textContent).toContain("All quiet");
});

const point = (time: number, cpu: number, max: number, memory: number, observed = 60000) => ({
  time, step_ms: 60000, observed_ms: observed, above_80_ms: max >= 80 ? 30000 : 0,
  values: {cpu: {sum: cpu * observed, observed_ms: observed, min: cpu, max, peak_at: time}, memory: {sum: memory * observed, observed_ms: observed, min: memory, max: memory, peak_at: time}},
});

test("trend stats and machine choice", () => {
  const from = 0, to = 240000;
  const stats = trendStats([point(0, 10, 20, 40), point(60000, 30, 90, 60), point(120000, 0, 0, 0, 0)], from, to);
  expect(stats.cpuAvg).toBe(20);
  expect(stats.cpuPeak).toBe(90);
  expect(stats.memAvg).toBe(50);
  expect(stats.above80MS).toBe(30000);
  expect(stats.coverage).toBe(0.5);
  expect(trendMachine([0, 4, 7], 7)).toBe(7);
  expect(trendMachine([0, 4], 9)).toBe(0);
  expect(trendMachine([4, 7], undefined)).toBe(4);
  expect(trendMachine([], undefined)).toBeUndefined();
});

test("Trend widget reads history passively for the configured machine", async () => {
  const urls: string[] = [];
  const now = Date.now();
  globalThis.fetch = (async (input: any) => {
    const url = String(input);
    urls.push(url);
    if (url.includes("metrics/history")) return response({points: [point(now - 120000, 10, 20, 40), point(now - 60000, 30, 90, 60)], resolution: "1m", from: now - 86400000, to: now});
    return response(summary);
  }) as unknown as typeof fetch;
  await render(<InstancesTrendWidget installId={40} widgetSettings={{instance_id: 4, range: "1h"}} />);
  await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
  const history = urls.find((u) => u.includes("metrics/history")) || "";
  expect(history).toContain("/instances/4/metrics/history?");
  expect(history).toContain("passive=1");
  expect(history).toContain("max_points=300");
  const text = container.textContent || "";
  expect(text).toContain("Trend · web");
  expect(text).toContain("CPU peak");
  expect(text).toContain("90%");
  expect(container.querySelector("svg")).not.toBeNull();
  expect(container.querySelector("select")).not.toBeNull();
});
