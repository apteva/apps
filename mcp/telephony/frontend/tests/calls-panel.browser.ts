import { test, expect, type Page, type Route } from "@playwright/test";

// The real Calls panel against made-up answers. The dashboard stylesheet is not
// part of this repository, so the few rules that decide layout are given here.
const css = `
  .hidden{display:none} .block{display:block} .flex{display:flex} .grid{display:grid} .flex-1{flex:1 1 0%} .flex-wrap{flex-wrap:wrap}
  .flex-col{flex-direction:column} .min-w-0{min-width:0} .min-h-0{min-height:0} .h-full{height:100%} .w-full{width:100%} .shrink-0{flex-shrink:0}
  .overflow-auto{overflow:auto} .overflow-x-auto{overflow-x:auto} .truncate{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
  .gap-2{gap:8px} .gap-3{gap:12px} .px-4{padding-left:16px;padding-right:16px} .text-sm{font-size:14px} .text-xs{font-size:12px} button,select,input{font:inherit}
  html,body,#root{font-family:Verdana,"DejaVu Sans",sans-serif} /* The widest font a system is likely to have. */
`;
type Body = Record<string, any> | undefined;
type Answer = (path: string, request: { method: string; body: Body; url: URL }) => unknown;
const minutesAgo = (minutes: number) => new Date(Date.now() - minutes * 60000).toISOString();
const call = (id: string, over: Record<string, unknown> = {}) => ({
  id, status: "completed", direction: "inbound", peer_kind: "human", from_number: "+33612345678", to_number: "+33155501000",
  placed_at: minutesAgo(60), answered_at: minutesAgo(59), ended_at: minutesAgo(55), recording_mode: "off", ...over,
});
const live = call("live", { status: "in-progress", from_number: "+33611111111", placed_at: minutesAgo(3), answered_at: minutesAgo(2), ended_at: "", handled_by: { id: "u1", name: "Alex Martin", kind: "person" } });
const ringing = call("ringing", {
  status: "pending", from_number: "+33698765432", placed_at: minutesAgo(0), answered_at: "", ended_at: "",
  ring_offers: [{ id: "offer-1", destination_id: "d1", name: "Team", kind: "browser", expires_at: minutesAgo(-1) }],
});

async function open(page: Page, answer: Answer, path = "/") {
  const sent: { path: string; body: Body }[] = [], reads: URL[] = [];
  await page.addInitScript((style) => {
    document.addEventListener("DOMContentLoaded", () => { const element = document.createElement("style"); element.textContent = style; document.head.append(element); });
  }, css);
  await page.route("**/api/**", async (route: Route) => {
    const url = new URL(route.request().url()), method = route.request().method();
    const path = url.pathname.replace(/^\/api\/apps\/telephony(?:\/_install\/42)?/, "");
    let body: Body;
    try { body = route.request().postDataJSON() ?? undefined; } catch { /* no JSON body */ }
    if (method === "GET") reads.push(url); else sent.push({ path, body });
    const value = await answer(path, { method, body, url }) as { status?: number } | undefined;
    if (value?.status) return route.fulfill({ status: value.status, json: { error: "fixture failure" } });
    if (path.includes("events") && value === undefined) return route.fulfill({ status: 503, body: "" });
    return route.fulfill({ json: value ?? {} });
  });
  await page.goto(path);
  return { sent, reads };
}
const tab = (page: Page, name: string) => page.getByRole("navigation", { name: "Telephony views" }).getByRole("button", { name, exact: true });
const list = (page: Page) => page.getByRole("region", { name: "Call list" });

test("the call list shows who handled each call and whole phone numbers", async ({ page }) => {
  await open(page, (path, { url }) => path === "/calls" ? { calls: url.searchParams.get("view") === "live" ? [live] : [
    call("person", { handled_by: { id: "u2", name: "Sam Durand", kind: "person" } }),
    call("ai", { handled_by: { id: "9", kind: "ai" }, direction: "outbound", to_number: "+4915112345678901" }),
    call("outside", { handled_by: { id: "o1", name: "Duty mobile", kind: "outside_number" } }),
    call("missed", { status: "no-answer", answered_at: "" }),
  ], next_cursor: "" } : undefined);
  await expect(list(page)).toContainText("Handled by");
  await expect(list(page).getByRole("button", { name: /Sam Durand/ })).toBeVisible();
  await expect(list(page).getByRole("button", { name: /Duty mobile\s*Outside number/ })).toBeVisible();
  const longest = list(page).getByText("+4915112345678901", { exact: true });
  expect(await longest.evaluate((element) => {
    const range = document.createRange(); range.selectNodeContents(element);
    return range.getBoundingClientRect().right <= element.getBoundingClientRect().right + 1;
  })).toBe(true);
  expect(await list(page).evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
  await list(page).getByRole("button", { name: /Sam Durand/ }).click();
  await expect(page.getByRole("complementary", { name: "Call details" }).locator("dl").first()).toContainText("Handled bySam Durand");
});

test("the call list never scrolls sideways, as a table or as compact rows", async ({ page }) => {
  await open(page, (path) => path === "/calls" ? { calls: [call("person", { to_number: "+4915112345678901", handled_by: { id: "u2", name: "Sam Durand", kind: "person" } })], next_cursor: "" } : undefined);
  await expect(list(page).getByRole("button", { name: /Sam Durand/ })).toBeVisible();
  for (const width of [1400, 1340, 1330, 1280, 1024, 899, 805, 799, 768, 375]) {
    await page.setViewportSize({ width, height: 900 });
    await expect.poll(() => list(page).evaluate((element) => element.scrollWidth - element.clientWidth), { message: `at ${width} px` }).toBeLessThanOrEqual(0);
  }
});

test("a search and loaded pages survive live updates", async ({ page }) => {
  let current = [live];
  const pageOf = (name: string, count: number) => Array.from({ length: count }, (_, i) => call(`${name}-${i}`, { from_number: `+3360000${name === "first" ? 1 : 2}${String(i).padStart(3, "0")}`, placed_at: minutesAgo((name === "first" ? 100 : 300) + i) }));
  const { reads } = await open(page, (path, { url }) => {
    if (path !== "/calls") return undefined;
    const query = url.searchParams;
    if (query.get("view") === "live") return { calls: current };
    if (query.get("q") === "Sam") return { calls: [call("found", { from_number: "+33677777777", handled_by: { id: "u2", name: "Sam Durand", kind: "person" } })], next_cursor: "" };
    return query.get("cursor") === "page-2" ? { calls: pageOf("second", 100), next_cursor: "" } : { calls: pageOf("first", 100), next_cursor: "page-2" };
  });
  const rows = list(page).locator("button[aria-pressed]");
  await expect(rows).toHaveCount(101);
  await list(page).getByRole("button", { name: "Load more" }).click();
  await expect(rows).toHaveCount(201);
  await expect(list(page).getByRole("button", { name: "Load more" })).toHaveCount(0);
  current = [{ ...live, status: "completed", ended_at: minutesAgo(0) }, call("new", { status: "in-progress", from_number: "+33622222222", ended_at: "" })];
  await expect(list(page).getByText("+33622222222")).toBeVisible({ timeout: 8000 });
  await expect(rows).toHaveCount(202);

  await page.getByLabel("Search calls").fill("Sam");
  await expect(rows).toHaveCount(1);
  await page.getByLabel("Direction").selectOption("inbound");
  await page.getByLabel("Outcome").selectOption("answered");
  await expect.poll(() => reads.filter((url) => url.searchParams.has("limit")).at(-1)?.search).toContain("q=Sam&direction=inbound&outcome=answered");
  current = [call("other", { status: "in-progress", from_number: "+33633333333", ended_at: "" }), ringing];
  // The active count comes from the live window, so it proves the update arrived.
  await expect(page.getByText("+33698765432")).toBeVisible({ timeout: 8000 });
  await expect(rows).toHaveCount(1);
  await expect(list(page).getByText("+33677777777")).toBeVisible();
  await list(page).getByRole("button", { name: "Clear" }).click();
  await expect(rows).toHaveCount(102);
});

test("a server without search still filters what it returned", async ({ page }) => {
  await open(page, (path, { url }) => path === "/calls" ? { calls: url.searchParams.get("view") === "live" ? [] : [call("in"), call("out", { direction: "outbound", to_number: "+33699999999" })] } : undefined);
  await expect(list(page).locator("button[aria-pressed]")).toHaveCount(2);
  await page.getByLabel("Search calls").fill("99 99 99");
  await expect(list(page).locator("button[aria-pressed]")).toHaveCount(1);
  await expect(list(page).getByText("+33699999999")).toBeVisible();
});

test("on a phone the list fits, and a call opens in its place with a way back", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await open(page, (path, { url }) => path === "/calls" ? { calls: url.searchParams.get("view") === "live" ? [] : [call("one", { to_number: "+4915112345678901", handled_by: { id: "o", name: "Duty mobile", kind: "outside_number" } })], next_cursor: "" } : undefined);
  const row = list(page).getByRole("button", { name: /completed/ });
  await expect(row).toContainText("+33612345678");
  expect(await list(page).evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(375);
  await row.click();
  await expect(list(page)).toBeHidden();
  await expect(page.getByRole("heading", { name: "Recordings" })).toBeVisible();
  await page.getByRole("button", { name: "Back to calls" }).click();
  await expect(row).toBeVisible();
  await expect(page.getByRole("button", { name: "Back to calls" })).toHaveCount(0);
});

test("call details start with the facts and recordings, and hold no settings", async ({ page }) => {
  await open(page, (path, { url }) => path === "/calls" ? { calls: url.searchParams.get("view") === "live" ? [] : [call("one", { placed_at: "2026-07-01T10:00:00Z" })], next_cursor: "" } : undefined);
  await list(page).getByRole("button", { name: /completed/ }).click();
  const details = page.getByRole("complementary", { name: "Call details" });
  await expect(details).toContainText("01/07/2026, 12:00:00"); // The reader's own time zone.
  const top = async (name: string) => (await details.getByRole("heading", { name, exact: true }).boundingBox())!.y;
  expect(await top("Recordings")).toBeLessThan(await top("Diagnostics"));
  for (const name of ["Automatic pickup", "Browser network settings", "WebRTC relay / TURN settings", "Microphone test"]) {
    await expect(details.getByText(name)).toHaveCount(0);
  }
  await tab(page, "Settings").click();
  await expect(tab(page, "Settings")).toHaveAttribute("aria-current", "page");
  for (const name of ["Automatic pickup", "Browser network settings", "WebRTC relay / TURN settings", "Microphone test"]) {
    await expect(page.getByText(name).first()).toBeVisible();
  }
});

test("an incoming call shows and rings on every tab, also after a reload", async ({ page }) => {
  let calls = [] as unknown[];
  const answer: Answer = (path) => path === "/calls" ? { calls, next_cursor: "" } : undefined;
  const { sent } = await open(page, answer);
  await page.getByRole("button", { name: "Enable call sounds" }).click();
  await expect(page.getByRole("button", { name: "Call sounds on" })).toBeVisible();
  await tab(page, "Statistics").click();
  calls = [ringing];
  const banner = page.getByRole("region", { name: "Incoming calls" });
  await expect(banner).toBeVisible({ timeout: 8000 });
  await expect(banner.getByRole("button", { name: "Answer" })).toBeEnabled();
  await expect.poll(() => JSON.stringify(sent)).toContain("ui_displayed");
  await page.reload();
  await expect(banner).toBeVisible();
  // The choice is remembered; the first click anywhere lets the browser play it.
  await page.getByRole("heading", { name: "Calls", exact: true }).click();
  await expect(page.getByRole("button", { name: "Call sounds on", exact: true })).toBeVisible();
});

test("declining a ringing transfer removes the offer and never ends the call", async ({ page }) => {
  let status = 500;
  const transferred = call("moving", { status: "in-progress", ended_at: "", answerable: true, transfer: { id: "tr-1", status: "ringing", source: "human" },
    ring_offers: [{ id: "tr-1", destination_id: "d1", name: "Team", kind: "browser", expires_at: minutesAgo(-1) }] });
  const { sent } = await open(page, (path) => path === "/calls" ? { calls: [transferred], next_cursor: "" }
    : path.startsWith("/softphone/offer/decline/") ? status === 200 ? { offer_id: "tr-1", declined: true, transfer_ended: false } : { status } : undefined);
  const banner = page.getByRole("region", { name: "Incoming calls" });
  await banner.getByRole("button", { name: "Decline" }).click();
  await expect(page.getByText("The transfer could not be declined. Try again.")).toBeVisible();
  await expect(banner).toBeVisible();
  for (status of [404, 403, 200]) {
    await banner.getByRole("button", { name: "Decline" }).click();
    await expect(banner).toHaveCount(0);
    await page.reload();
  }
  const declines = sent.filter(({ path }) => path === "/softphone/offer/decline/moving");
  expect(declines).toHaveLength(4);
  expect(declines.every(({ body }) => body?.offer_id === "tr-1")).toBe(true);
  expect(sent.some(({ path }) => path.includes("hangup"))).toBe(false);
});

test("ending a colleague's call asks first and Escape changes nothing", async ({ page }) => {
  const { sent } = await open(page, (path) => path === "/calls" ? { calls: [live], next_cursor: "" } : undefined);
  await list(page).getByRole("button", { name: /in-progress/ }).click();
  const button = page.getByRole("complementary", { name: "Call details" }).getByRole("button", { name: "Hang up" });
  await button.click();
  const dialog = page.getByRole("dialog", { name: "Hang up this call?" });
  await expect(dialog).toContainText("Alex Martin");
  await expect(dialog.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(button).toBeFocused();
  expect(sent.some(({ path }) => path.includes("hangup"))).toBe(false);
  await button.press("Enter");
  await dialog.getByRole("button", { name: "Hang up" }).click();
  await expect.poll(() => sent.some(({ path }) => path.includes("hangup"))).toBe(true);
});

const connected = {
  provider: "twilio",
  numbers: [["+33155501000", "FR"], ["+33155501001", "FR"], ["+3725550100", "EE"]].map(([phone_number], i) => ({
    phone_number, provider: "twilio", carrier_connection_id: 1, capabilities: ["voice"], outbound_enabled: true, outbound_number_enabled: true,
    route_status: "enabled", voice_webhook_status: "configured", status_callback_status: "configured", routing_health: "healthy", outbound: { required: false, status: "ready", profiles: [] },
    route: { id: `r${i}`, enabled: true, answer_mode: "human_browser", agent_id: 0, recording_mode: "off", inbound_transport: "programmable_websocket", transport_configured: true },
  })),
  provider_statuses: [{ provider: "twilio", carrier_connection_id: 1, binding_state: "active", provider_outbound_enabled: true, connection_outbound_enabled: true }],
};

test("switches that affect everyone ask first", async ({ page }) => {
  const { sent } = await open(page, (path) => path === "/numbers/connected" ? connected
    : path === "/numbers/accounts" ? { accounts: [{ carrier_connection_id: 1, provider: "twilio", is_default: true }] }
    : path === "/recording-settings" ? { default_mode: "off", storage_format: "mp3", carrier: "twilio", recording_supported: true } : undefined);
  await tab(page, "Numbers").click();
  const switches: [string, string][] = [
    ["All twilio outbound · disable", "/numbers/outbound-policy"], ["twilio · connection 1 · outbound enabled — disable", "/numbers/outbound-policy"],
    ["Disable outbound", "/numbers/outbound-policy"], ["Disable inbound", "/numbers/routes/disable"], ["Route to agent", "/numbers/answer-mode"],
  ];
  for (const [name, path] of switches) {
    const before = sent.filter((request) => request.path === path).length;
    await page.getByRole("button", { name, exact: true }).first().click();
    await page.getByRole("dialog").getByRole("button", { name: "Cancel" }).click();
    expect(sent.filter((request) => request.path === path).length).toBe(before);
    await page.getByRole("button", { name, exact: true }).first().click();
    await page.getByRole("dialog").getByRole("button").last().click();
    await expect.poll(() => sent.filter((request) => request.path === path).length).toBe(before + 1);
    await expect(page.getByRole("button", { name: "Refresh", exact: true }).last()).toBeEnabled();
  }
  await tab(page, "Settings").click();
  await page.getByLabel("Record future calls").click();
  await expect(page.getByRole("dialog", { name: "Record future calls?" })).toBeVisible();
  await page.keyboard.press("Escape");
  expect(sent.some(({ path }) => path === "/recording-settings")).toBe(false);
});

test("a number search starts from the project's own countries", async ({ page }) => {
  let numbers: unknown = connected;
  await open(page, (path) => path === "/numbers/connected" ? numbers
    : path === "/numbers/accounts" ? { accounts: [{ carrier_connection_id: 1, provider: "twilio", is_default: true }] } : undefined);
  await tab(page, "Numbers").click();
  await expect(page.getByLabel("Countries", { exact: true })).toHaveValue("FR, EE");
  numbers = { provider: "twilio", numbers: [] };
  await page.reload();
  await tab(page, "Numbers").click();
  await expect(page.getByText("No phone numbers found on connected accounts.")).toBeVisible();
  await expect(page.getByLabel("Countries", { exact: true })).toHaveValue("");
});

const advancedFlow = {
  id: "f1", name: "Main line", description: "Weekday line", published_version_id: "v1",
  draft: { entry: "answer", nodes: [{ id: "answer", type: "destination", label: "Ring browser operators", config: { destination_id: "d1" } }, { id: "end", type: "hangup", label: "End call" }] },
};
const snapshot = (flow: unknown) => ({
  flows: [flow], destinations: [{ id: "d1", name: "Browser operators", kind: "browser", enabled: true, config: {} }],
  ring_groups: [], routes: [{ id: "r1", phone_number: "+33155501000", flow_id: "f1", enabled: true }], node_types: [], queues: [],
});

test("Publish saves the edits first and stops when they cannot be saved", async ({ page }) => {
  let refuse = true;
  const { sent } = await open(page, (path, { body }) => path === "/routing/snapshot" ? snapshot(advancedFlow)
    : path === "/routing/flows/save" ? refuse ? { status: 400 } : { ...advancedFlow, ...body, id: "f1" }
    : path === "/routing/flows/publish" ? { valid: true, version: { id: "v2" } } : undefined);
  await tab(page, "Routing").click();
  await page.getByRole("button", { name: "Advanced flows" }).click();
  await expect(page.getByLabel("Flow description")).toHaveValue("Weekday line");
  await page.getByLabel("Flow name").fill("Main line, new");
  await page.getByRole("button", { name: "Save and publish" }).click();
  await expect(page.getByText(/Not published/)).toBeVisible();
  expect(sent.some(({ path }) => path === "/routing/flows/publish")).toBe(false);
  await expect(page.getByLabel("Flow name")).toHaveValue("Main line, new");
  refuse = false;
  await page.getByRole("button", { name: "Save and publish" }).click();
  await expect(page.getByText("Published v2")).toBeVisible();
  const steps = sent.map(({ path }) => path).filter((path) => path.startsWith("/routing/flows/"));
  expect(steps).toEqual(["/routing/flows/save", "/routing/flows/save", "/routing/flows/publish"]);
  expect(sent.find(({ path }) => path === "/routing/flows/save")!.body).toMatchObject({ id: "f1", name: "Main line, new" });
  await expect(page.getByLabel("Flow name")).toHaveValue("Main line, new");
});

test("leaving a changed flow asks before dropping the changes", async ({ page }) => {
  await open(page, (path) => path === "/routing/snapshot" ? snapshot(advancedFlow) : undefined);
  await tab(page, "Routing").click();
  await page.getByRole("button", { name: "Advanced flows" }).click();
  await expect(page.getByLabel("Flow description")).toHaveValue("Weekday line");
  await page.getByLabel("Flow name").fill("Changed");
  const dialog = page.getByRole("dialog", { name: "Leave without saving?" });
  for (const leave of [tab(page, "Calls"), page.getByRole("button", { name: "Back to guided setup" }), page.getByRole("button", { name: "New", exact: true }).first()]) {
    await leave.click();
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await expect(page.getByLabel("Flow name")).toHaveValue("Changed");
  }
  await tab(page, "Calls").click();
  await dialog.getByRole("button", { name: "Discard changes" }).click();
  await expect(list(page)).toBeVisible();
});

test("guided Activate leaves a flow from the advanced editor alone and updates its own", async ({ page }) => {
  let flow: typeof advancedFlow = advancedFlow;
  const { sent } = await open(page, (path, { body }) => path === "/routing/snapshot" ? snapshot(flow)
    : path === "/routing/flows/save" ? { ...body, id: body!.id || "f2" } : path === "/routing/flows/publish" ? { valid: true } : undefined);
  const saves = () => sent.filter(({ path }) => path === "/routing/flows/save").map(({ body }) => body!.id);
  await tab(page, "Routing").click();
  await page.getByRole("button", { name: "Activate for 1" }).click();
  await expect(page.getByText(/“Main line” is unchanged/)).toBeVisible();
  expect(saves()).toEqual([""]);
  // The same page now meets the flow it would have made itself.
  flow = { ...advancedFlow, name: "+33155501000 · Ring in browsers", description: "Shared routing for +33155501000", draft: { entry: "answer", nodes: [advancedFlow.draft.nodes[0]] } };
  await page.reload();
  await tab(page, "Routing").click();
  await page.getByRole("button", { name: "Activate for 1" }).click();
  await expect(page.getByText("Routing is active for +33155501000.", { exact: true })).toBeVisible();
  expect(saves()).toEqual(["", "f1"]);
});

test("the advanced editor stacks on a phone", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await open(page, (path) => path === "/routing/snapshot" ? snapshot(advancedFlow) : undefined);
  await tab(page, "Routing").click();
  await page.getByRole("button", { name: "Advanced flows" }).click();
  const flows = (await page.getByRole("complementary", { name: "Call flows" }).boundingBox())!, name = (await page.getByLabel("Flow name").boundingBox())!;
  expect(name.y).toBeGreaterThanOrEqual(flows.y + flows.height);
  expect(name.x + name.width).toBeLessThanOrEqual(375);
});

test("rules that could not be loaded cannot be saved over", async ({ page }) => {
  let fail = true;
  const { sent } = await open(page, (path) => path === "/routing/snapshot" ? snapshot(advancedFlow)
    : path === "/routing/forwarding" ? fail ? { status: 500 } : { allowed_country_codes: ["33"], block_premium: true, effective_country_codes: ["33"], dial_country_codes: [] }
    : path === "/routing/forwarding/save" ? { allowed_country_codes: ["33"], block_premium: true, effective_country_codes: ["33"], dial_country_codes: ["33"] } : undefined);
  await tab(page, "Routing").click();
  await page.getByRole("button", { name: "Advanced flows" }).click();
  await expect(page.getByText(/The rules could not be loaded/)).toBeVisible();
  await expect(page.getByRole("button", { name: "Save rules" })).toHaveCount(0);
  fail = false;
  await page.getByRole("button", { name: "Retry" }).click();
  await page.getByLabel(/ordinary outbound calls can reach/).fill("+33");
  await page.getByRole("button", { name: "Save rules" }).click();
  await expect.poll(() => sent.find(({ path }) => path === "/routing/forwarding/save")?.body).toEqual({ allowed_country_codes: ["33"], block_premium: true, dial_country_codes: ["33"] });
});

test("a saved microphone that is unplugged is shown as such, and volume stays adjustable", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("apteva.telephony.softphone.audio.v4", JSON.stringify({ inputDeviceId: "headset", outputVolume: 1 }));
    navigator.mediaDevices.enumerateDevices = async () => [{ kind: "audioinput", deviceId: "built-in", label: "Built-in microphone", groupId: "", toJSON() {} }] as MediaDeviceInfo[];
  });
  await open(page, () => undefined, "/?tab=settings");
  const microphone = page.getByRole("combobox", { name: "Microphone" }).first();
  await expect(microphone.locator("option:checked")).toHaveText("Saved microphone (not connected)");
  await page.getByLabel("Speaker volume").fill("0.5");
  await expect.poll(() => page.evaluate(() => JSON.parse(localStorage.getItem("apteva.telephony.softphone.audio.v4")!).outputVolume)).toBe(0.5);
});

test("a search that fails says so and can be tried again", async ({ page }) => {
  let status: number | undefined = 500;
  await open(page, (path, { url }) => path !== "/calls" ? undefined
    : url.searchParams.get("q") && status ? { status } : { calls: url.searchParams.get("view") === "live" ? [] : [call("one")], next_cursor: "" });
  await expect(list(page).getByText("+33612345678")).toBeVisible();
  await page.getByLabel("Search calls").fill("612345678");
  await expect(list(page).getByText(/The search did not finish/)).toBeVisible();
  await expect(list(page).getByText("No call matches this search.")).toHaveCount(0);
  status = undefined;
  await list(page).getByRole("button", { name: "Try again" }).click();
  await expect(list(page).getByText("+33612345678")).toBeVisible();
});

test("an incomplete recording says why", async ({ page }) => {
  await open(page, (path, { url }) => path === "/calls" ? { calls: url.searchParams.get("view") === "live" ? [] : [call("one", { recording_mode: "always", recording_status: "stored" })], next_cursor: "" }
    : path === "/recordings/" ? { recordings: [{ id: "rec", call_id: "one", provider_recording_id: "local", channels: 1, duration_ms: 1000, size_bytes: 1000, storage_status: "stored", last_error: "",
      storage_state_label: "Stored successfully (incomplete audio)", incomplete_reason: "recording interrupted by an app restart" }] } : undefined);
  await list(page).getByRole("button", { name: /completed/ }).click();
  await expect(page.getByText("Stored successfully (incomplete audio)")).toBeVisible();
  await expect(page.getByText("Recording interrupted by an app restart.")).toBeVisible();
});

test("when sign-in checks fail for a moment the calls stay on screen", async ({ page }) => {
  let down = false;
  await open(page, (path, { url }) => path !== "/calls" ? undefined : down ? { status: 503 } : { calls: url.searchParams.get("view") === "live" ? [live] : [call("one")], next_cursor: "" });
  await expect(list(page).locator("button[aria-pressed]")).toHaveCount(2);
  down = true;
  await expect(page.getByRole("alert")).toContainText("Trying again", { timeout: 8000 });
  await expect(list(page).locator("button[aria-pressed]")).toHaveCount(2);
});

test("a failing call list says so in plain words", async ({ page }) => {
  await open(page, (path) => path === "/calls" ? { status: 503 } : undefined);
  const alert = page.getByRole("alert");
  await expect(alert).toHaveText("The call list is not updating: the server had a problem. Trying again.");
  await expect(alert).toHaveAttribute("title", /HTTP 503/);
});
