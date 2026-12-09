import "./testDom";
import { afterEach, beforeEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { AptevaClient } from "@apteva/web-sdk";
import { conversationsExtension } from "../frontend/src/client";
import { ConversationsProvider } from "../frontend/src/context";
import { ChatToolActivity } from "../frontend/src/ToolActivity";
import { liveIconCandidates, mergeToolSources, probeToolIcon, type LiveToolApp } from "../frontend/src/liveToolSources";
import { toolVisualRegistry, useToolVisualRegistry } from "../frontend/src/toolActivityAdapter";
import type { ToolActivity } from "../frontend/src/toolActivityModel";
import { toolSources } from "../frontend/src/toolSources";
import { buildToolVisualRegistry, resolveToolVisual, type ToolVisualRegistry } from "../frontend/src/toolVisuals";

const proposalsIcon = "/api/apps/proposals/ui/icon.svg?install_id=346&v=0.3.2";
const proposals: LiveToolApp = { name: "proposals", display_name: "Proposals", icon: proposalsIcon, icon_style: "monochrome" };
const builtInCode = toolSources.find(row => row.name === "code")!;
const linkCall: ToolActivity = {
  id: "1", callId: "call-1", agentId: 1, threadId: "thread-1", name: "proposals_link_create",
  reason: "Creating the proposal link", state: "done", success: true, startedAt: 1000, finishedAt: 2000,
};
const visual = (rows: ReturnType<typeof mergeToolSources>, tool = "proposals_link_create") =>
  resolveToolVisual(tool, buildToolVisualRegistry(rows, [], []));

test("an installed app missing from the built-in list gets its name and loaded icon", () => {
  expect(toolSources.some(row => row.name === "proposals")).toBe(false);
  expect(liveIconCandidates(toolSources, [proposals])).toEqual([proposalsIcon]);

  const loaded = visual(mergeToolSources(toolSources, [proposals], new Set([proposalsIcon])));
  expect(loaded).toMatchObject({ label: "Proposals", iconUrl: proposalsIcon, iconStyle: "monochrome" });
  const markup = renderToStaticMarkup(<ChatToolActivity tools={[linkCall]} registry={buildToolVisualRegistry(mergeToolSources(toolSources, [proposals], new Set([proposalsIcon])), [], [])} />);
  expect(markup).toContain("/api/apps/proposals/ui/icon.svg");

  // Until (or unless) the page can load the icon, the row keeps a glyph.
  const unloaded = visual(mergeToolSources(toolSources, [proposals]));
  expect(unloaded.label).toBe("Proposals");
  expect(unloaded.iconUrl).toBeUndefined();
  expect(unloaded.iconStyle).toBeUndefined();
});

test("built-in apps keep their inline icon and style; the live name wins", () => {
  const liveIcon = "/api/apps/code/ui/icon.svg?install_id=9";
  const live = { name: "code", display_name: "Code Studio", icon: liveIcon, icon_style: "image" };
  expect(liveIconCandidates(toolSources, [live])).toEqual([]);
  const resolved = visual(mergeToolSources(toolSources, [live], new Set([liveIcon])), "code_repos_list");
  expect(resolved.label).toBe("Code Studio");
  expect(resolved.iconUrl).toBe(builtInCode.icon);
  expect(resolved.iconStyle).toBe(builtInCode.icon_style);
});

test("an older sidecar without apps leaves the built-in list as it was", () => {
  expect(mergeToolSources(toolSources)).toEqual([...toolSources]);
  const before = renderToStaticMarkup(<ChatToolActivity tools={[linkCall]} registry={toolVisualRegistry} />);
  const after = renderToStaticMarkup(<ChatToolActivity tools={[linkCall]} registry={buildToolVisualRegistry(mergeToolSources(toolSources, []), [], [])} />);
  expect(after).toBe(before);
});

const platformPage = { href: "https://platform.test/dashboard", origin: "https://platform.test" };
const response = (status: number, type: string) => new Response(status === 200 ? "<svg/>" : "", { status, headers: { "content-type": type } });

test("an icon is used only after this page loads it the way the mask will", async () => {
  expect(await probeToolIcon("data:image/svg+xml,%3Csvg%2F%3E", { page: platformPage, fetch: () => { throw new Error("no fetch"); } })).toBe(true);

  const requests: Array<{ url: string; credentials?: RequestCredentials }> = [];
  const ok = await probeToolIcon(proposalsIcon, { page: platformPage, fetch: async (url, init) => {
    requests.push({ url: String(url), credentials: init?.credentials });
    return response(200, "image/svg+xml");
  } });
  expect(ok).toBe(true);
  expect(requests).toEqual([{ url: `https://platform.test${proposalsIcon}`, credentials: "same-origin" }]);

  // On another domain the relative URL lands on that site: no session, or its own page.
  const site = { href: "https://shop.example/help", origin: "https://shop.example" };
  expect(await probeToolIcon(proposalsIcon, { page: site, fetch: async () => response(401, "text/plain") })).toBe(false);
  expect(await probeToolIcon(proposalsIcon, { page: site, fetch: async () => response(200, "text/html") })).toBe(false);
  expect(await probeToolIcon(proposalsIcon, { page: site, fetch: async () => { throw new TypeError("blocked"); } })).toBe(false);
  // Plain http on another origin is never tried, and nothing loads without a page.
  expect(await probeToolIcon("http://platform.test/icon.svg", { page: site, fetch: async () => response(200, "image/svg+xml") })).toBe(false);
  Object.assign(globalThis, { location: undefined });
  expect(await probeToolIcon(proposalsIcon, { fetch: async () => response(200, "image/svg+xml") })).toBe(false);
});

let win: Window;
let root: Root;
let container: HTMLElement;
let iconStatus = 200;
let visuals: unknown = {};
let fetched: string[] = [];
const saved = { fetch: globalThis.fetch, location: (globalThis as { location?: Location }).location };

beforeEach(() => {
  win = new Window({ url: "https://platform.test/dashboard" });
  Object.assign(globalThis, { window: win, document: win.document, location: win.location, IS_REACT_ACT_ENVIRONMENT: true });
  container = win.document.createElement("div") as unknown as HTMLElement;
  win.document.body.appendChild(container as never);
  root = createRoot(container);
  fetched = [];
  globalThis.fetch = (async (input: unknown) => {
    const url = String(input);
    fetched.push(url);
    if (url.includes("/tool-visuals")) return new Response(JSON.stringify(visuals), { headers: { "content-type": "application/json" } });
    if (url.includes("/ui/icon.svg")) return response(iconStatus, iconStatus === 200 ? "image/svg+xml" : "text/plain");
    return new Response("{}", { status: 404 });
  }) as typeof fetch;
});

afterEach(async () => {
  await act(async () => root.unmount());
  await win.happyDOM.abort();
  globalThis.fetch = saved.fetch;
  Object.assign(globalThis, { location: saved.location });
});

let seen: ToolVisualRegistry | undefined;
function Registry() {
  seen = useToolVisualRegistry();
  const resolved = resolveToolVisual("proposals_link_create", seen);
  return <span data-label={resolved.label} data-icon={resolved.iconUrl || ""} />;
}

const mount = async (node: ReactNode) => {
  const conversations = new AptevaClient({ baseURL: "" }).use(conversationsExtension(), { projectId: "project", installId: 7 });
  await act(async () => root.render(<ConversationsProvider conversations={conversations}>{node}</ConversationsProvider>));
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 20)); });
  const span = container.querySelector("span")!;
  return { label: span.getAttribute("data-label"), icon: span.getAttribute("data-icon") };
};

test("the chat shows a project app's icon once the dashboard has loaded it", async () => {
  const icon = "/api/apps/proposals/ui/icon.svg?install_id=346&v=hook-ok";
  visuals = { integrations: [], apps: [{ ...proposals, icon }] };
  expect(await mount(<Registry />)).toEqual({ label: "Proposals", icon });
  expect(fetched.some(url => url.endsWith(icon))).toBe(true);
});

test("an icon the page cannot load leaves the glyph", async () => {
  iconStatus = 401;
  try {
    visuals = { integrations: [], apps: [{ ...proposals, icon: "/api/apps/proposals/ui/icon.svg?install_id=346&v=hook-401" }] };
    expect(await mount(<Registry />)).toEqual({ label: "Proposals", icon: "" });
  } finally {
    iconStatus = 200;
  }
});

test("an older sidecar response keeps today's registry and loads no icons", async () => {
  visuals = { integrations: [] };
  expect(await mount(<Registry />)).toEqual({ label: "Apteva tool", icon: "" });
  expect(seen).toBe(toolVisualRegistry);
  expect(fetched.filter(url => url.includes("/ui/icon.svg"))).toEqual([]);
});
