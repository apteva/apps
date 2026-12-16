import { afterEach, expect, test } from "bun:test";
import { Window } from "happy-dom";
import React, { act } from "react";

const window = new Window({ url: "http://localhost" });
Object.assign(globalThis, { window, document: window.document, navigator: window.navigator, HTMLElement: window.HTMLElement, IS_REACT_ACT_ENVIRONMENT: true });
const { createRoot } = await import("react-dom/client");
const { default: Panel } = await import("./EnvironmentsPanel");
let root: ReturnType<typeof createRoot>;
const originalFetch = globalThis.fetch;
afterEach(async () => { if (root) await act(async () => root.unmount()); document.body.innerHTML = ""; globalThis.fetch = originalFetch; });
const catalog = { apps: [], connections: [], integrations: [], managed_mcps: [], agents: [], snapshots: [], web_fixtures: [], protocol_fixtures: [], realtime_providers: [] };
const spec = { app_install_ids: [], connection_ids: [], integration_bindings: [], network_mode: "block", integration_mode: "mock" };
const json = (value: any) => new Response(JSON.stringify(value), { headers: { "Content-Type": "application/json" } });
const summaries = (items: any[], next_cursor: string | null = null) => ({ items, next_cursor, has_more: !!next_cursor });
const running = (id: string, name: string) => ({ id, name, desired_state: "running", active_run: { id: `run-${id}`, runtime_id: `rt-${id}`, status: "running" } });
function deferred() { let resolve!: (value: Response) => void; const promise = new Promise<Response>(r => resolve = r); return { promise, resolve }; }
async function mount(fetch: typeof globalThis.fetch) {
 globalThis.fetch = fetch;
 const host = document.createElement("div"); document.body.appendChild(host); root = createRoot(host);
 await act(async () => { root.render(<Panel appName="environments" installId={1} projectId="p" />); });
}
async function click(label: string) {
 const button = Array.from(document.querySelectorAll("button")).find(b => b.textContent?.startsWith(label));
 expect(button).toBeTruthy();
 await act(async () => button!.click());
}
test("only the selected environment loads detail; stopped selection clears runtime data", async () => {
 let catalogRequests = 0;
 const details: string[] = [];
 const a = running("a", "Alpha"); const b = { id: "b", name: "Beta", desired_state: "stopped" };
 await mount((async (input: any) => {
  const path = new URL(String(input), window.location.origin).pathname;
  if (path.endsWith("/catalog")) { catalogRequests++; return json(catalog); }
  if (path.endsWith("/environments")) return json(summaries([a,b]));
  if (path.endsWith("/environments/a")) { details.push("a"); return json({ ...a, spec }); }
  if (path.endsWith("/environments/b")) { details.push("b"); return json({ ...b, spec }); }
  if (path.endsWith("/inspect")) return json({ runtime: { apps: [{ name: "Alpha-private-app" }], agents: [] } });
  throw new Error(path);
 }) as any);
 expect(details).toEqual([]);
 await click("Alpha"); await click("Alpha"); await click("Apps");
 expect(document.body.textContent).toContain("Alpha-private-app");
 await click("Beta"); await click("Apps");
 expect(document.body.textContent).not.toContain("Alpha-private-app");
 expect(document.body.textContent).toContain("No apps");
 expect(details).toEqual(["a","b"]);
 expect(catalogRequests).toBe(1);
});
test("a delayed detail response cannot overwrite the newly selected environment", async () => {
 const old = deferred();
 await mount((async (input: any) => {
  const path = new URL(String(input), window.location.origin).pathname;
  if (path.endsWith("/catalog")) return json(catalog);
  if (path.endsWith("/environments")) return json(summaries([running("a","Alpha"),running("b","Beta")]));
  if (path.endsWith("/environments/a")) return old.promise;
  if (path.endsWith("/environments/b")) return json({ ...running("b","Beta"), spec });
  if (path.includes("run-b/inspect")) return json({ runtime: { apps: [{ name: "Beta-app" }], agents: [] } });
  throw new Error(path);
 }) as any);
 await click("Alpha"); await click("Beta"); await click("Apps");
 await act(async () => old.resolve(json({ ...running("a","Alpha"), spec })));
 expect(document.body.textContent).toContain("Beta-app");
 expect(document.body.textContent).not.toContain("Stale-alpha-app");
});
test("degraded reconciliation is visible and offers an explicit retry", async () => {
 let retried = false;
 const environment = { id: "env", name: "Broken", desired_state: "running", reconcile_status: "degraded", reconcile_failures: 5, reconcile_error: "seed failed" };
 await mount((async (input: any, init?: RequestInit) => {
  const path = new URL(String(input), window.location.origin).pathname;
  if (path.endsWith("/catalog")) return json(catalog);
  if (path.endsWith("/environments/env/start") && init?.method === "POST") { retried = true; return json({}); }
  if (path.endsWith("/environments")) return json(summaries([environment]));
  if (path.endsWith("/environments/env")) return json({ ...environment, spec });
  throw new Error(path);
 }) as any);
 expect(document.body.textContent).toContain("degraded");
 await click("Broken");
 expect(document.body.textContent).toContain("Automatic reconciliation stopped after 5 failures.");
 expect(document.body.textContent).toContain("seed failed");
 await click("Retry");
 expect(retried).toBe(true);
});
test("pagination replaces the current summary page without loading details", async () => {
 const paths: string[] = [];
 await mount((async (input: any) => {
  const url = new URL(String(input), window.location.origin); paths.push(url.pathname + url.search);
  if (url.pathname.endsWith("/catalog")) return json(catalog);
  if (url.pathname.endsWith("/environments")) return json(url.searchParams.get("cursor") ? summaries([{ id:"b",name:"Beta" }]) : summaries([{id:"a",name:"Alpha"}],"opaque"));
  throw new Error(url.pathname);
 }) as any);
 expect(document.body.textContent).toContain("Alpha");
 await click("Next page");
 expect(document.body.textContent).toContain("Beta");
 expect(document.body.textContent).not.toContain("Alpha");
 expect(paths.some(path => path.includes("cursor=opaque"))).toBe(true);
 await click("Previous page");
 expect(document.body.textContent).toContain("Alpha");
 expect(paths.some(path => path.includes("/api/environments/"))).toBe(false);
});
test("a delayed inspection cannot overwrite the newly selected environment", async () => {
 const old = deferred();
 await mount((async (input: any) => {
  const path = new URL(String(input), window.location.origin).pathname;
  if (path.endsWith("/catalog")) return json(catalog);
  if (path.endsWith("/environments")) return json(summaries([running("a","Alpha"),running("b","Beta")]));
  if (path.endsWith("/environments/a")) return json({ ...running("a","Alpha"), spec });
  if (path.endsWith("/environments/b")) return json({ ...running("b","Beta"), spec });
  if (path.includes("run-a/inspect")) return old.promise;
  if (path.includes("run-b/inspect")) return json({ runtime: { apps: [{ name: "Beta-app" }], agents: [] } });
  throw new Error(path);
 }) as any);
 await click("Alpha"); await click("Beta"); await click("Apps");
 await act(async () => old.resolve(json({ runtime: { apps: [{ name: "Stale-alpha-app" }] } })));
 expect(document.body.textContent).toContain("Beta-app");
 expect(document.body.textContent).not.toContain("Stale-alpha-app");
});

function button(label: string) {
 return Array.from(document.querySelectorAll("button")).find(el => el.textContent === label)!;
}
async function typeValue(field: Element, value: string) {
 const prototype = field.tagName === "TEXTAREA" ? window.HTMLTextAreaElement.prototype : window.HTMLInputElement.prototype;
 await act(async () => {
  Object.getOwnPropertyDescriptor(prototype, "value")!.set!.call(field, value);
  field.dispatchEvent(new window.Event("input", { bubbles: true }) as any);
 });
}
async function withDefinition(environment: any, extraCatalog: any = {}, handler?: (url: URL, init?: RequestInit) => Response | Promise<Response> | undefined) {
 await mount((async (input: any, init?: RequestInit) => {
  const url = new URL(String(input), window.location.origin);
  const response = handler?.(url, init);
  if (response) return response;
  if (url.pathname.endsWith("/catalog")) return json({ ...catalog, ...extraCatalog });
  if (url.pathname.endsWith("/environments")) return json(summaries([environment]));
  if (url.pathname.endsWith("/environments/" + environment.id)) return json({ spec, ...environment });
  if (url.pathname.endsWith("/inspect")) return json({});
  throw new Error(url.pathname);
 }) as any);
}
const stopped = { id: "s", name: "Stopped", desired_state: "stopped" };
test("retry failed cleanup preserves the requested stop", async () => {
 const paths: string[] = [];
 await withDefinition({ ...stopped, reconcile_status:"degraded", active_run:{id:"run",status:"stopping"} }, {}, (url, init) => {
  if (init?.method === "POST") { paths.push(url.pathname); return json({}); }
 });
 await click("Retry stop");
 expect(paths).toEqual(["/api/apps/environments/api/environments/s/stop"]);
});
test("failed start keeps the saved ID for retry and never creates twice", async () => {
 const writes: string[] = [];
 await withDefinition(stopped, {}, (url, init) => {
  if (!init?.method) return;
  writes.push(init.method + " " + url.pathname.split("/api/").pop());
  if (writes.length === 2) return new Response(JSON.stringify({error:"seed error"}),{status:400});
  return json({ ...stopped, spec });
 });
 await click("New environment");
 await typeValue(document.querySelector("input")!, "Review");
 await click("Save and start");
 expect(document.body.textContent).toContain("Saved, start failed");
 await click("Retry start");
 expect(writes).toEqual(["POST environments","POST environments/s/start","PUT environments/s","POST environments/s/start"]);
});
test("minimal fixture, repeated seeds, named apps and invalid raw input", async () => {
 let submitted: any;
 const environment = { ...stopped, spec: {
  ...spec, app_install_ids:[3], apps:[{name:"notes"}], seeds:[{app:"crm",tool:"create", input:{value:"previous"}}],
  web_fixtures:[{id:"w",pack:"patreon"}]
 }};
 await withDefinition(environment, {
  apps:[{install_id:3,name:"crm"}],
  web_fixtures:[{id:"patreon",name:"Patreon",scenarios:[],seed_fields:[{name:"viewer_name",label:"Viewer name",default:"Alex"}]}]
 }, (url, init) => {
  if (url.pathname.endsWith("/tools")) return json([{name:"create"},{name:"update"}]);
  if (init?.method === "PUT") { submitted=JSON.parse(String(init.body)); return json(environment); }
 });
 await click("Stopped"); await click("Apps");
 expect(document.body.textContent).toContain("notes");
 expect(document.body.textContent).toContain("Project install #3");
 await click("Edit definition");
 expect(document.body.textContent).toContain("Viewer name");
 const picker = Array.from(document.querySelectorAll("select")).find(el => el.textContent?.includes("Add seed step"))!;
 expect(picker.textContent).toContain("crm");
 await click("Raw JSON");
 const area=document.querySelector("textarea")!;
 await typeValue(area,"{wrong");
 expect(document.body.textContent).toContain("valid JSON object");
 expect(button("Save").disabled).toBe(true);
 expect(button("Save and start").disabled).toBe(true);
 await typeValue(area,'{"new":true}');
 await typeValue(document.querySelector('[aria-label="App name"]')!, "Tasks");
 await typeValue(document.querySelector('[aria-label="Version constraint"]')!, ">=1.0.0");
 await click("Add app");
 await act(async () => button("Save").click());
 expect(submitted.spec.apps).toEqual([{name:"notes"},{name:"tasks",version:">=1.0.0"}]);
 expect(submitted.spec.seeds[0].input).toEqual({new:true});
});
test("connection picker shows networking changes and can restore previous settings", async () => {
 await withDefinition(stopped, {connections:[{id:3,name:"Mail",app_slug:"mail"}]});
 await click("New environment");
 await act(async () => document.querySelector<HTMLInputElement>('[placeholder="Search project connections"]')!.focus());
 await click("Mail");
 expect(document.body.textContent).toContain("Network allowed");
 await act(async () => document.querySelector<HTMLButtonElement>('[title="Remove connection"]')!.click());
 expect(document.body.textContent).toContain("All connections removed");
 await click("Restore previous settings");
 const values=Array.from(document.querySelectorAll("select")).map(item=>item.value);
 expect(values).toContain("block");
 expect(values).toContain("mock");
});
test("a late website response cannot replace a different selection", async () => {
 const old = deferred();
 await withDefinition(running("a","Alpha"),{},url=>{
  if (url.pathname.endsWith("/inspect")) return json({web_fixtures:[{id:"a",pack:"patreon",scenario:"one"},{id:"b",pack:"patreon",scenario:"two"}]});
  if (url.pathname.endsWith("/fixtures/a")) return old.promise;
  if (url.pathname.endsWith("/fixtures/b")) return json({state:"second website"});
 });
 await click("Alpha"); await click("Websites"); await click("patreontwo");
 await act(async()=>old.resolve(json({state:"first website"})));
 expect(document.body.textContent).toContain("second website");
 expect(document.body.textContent).not.toContain("first website");
});
test("protocol inspector tracks selection and ignores late events", async () => {
 const old = deferred();
 await withDefinition(running("a","Alpha"),{},url=>{
  if (url.pathname.endsWith("/inspect")) return json({protocol_fixtures:[{id:"a",pack:"first"},{id:"b",pack:"second"}]});
  if (url.pathname.endsWith("/protocol-fixtures/a")) return old.promise;
  if (url.pathname.endsWith("/protocol-fixtures/b") && url.searchParams.get("after")==="0") return json({events:[{id:2,type:"current traffic"}]});
 });
 await click("Alpha"); await click("Protocols"); await click("second");
 await act(async()=>old.resolve(json({events:[{id:1,type:"old traffic"}]})));
 expect(document.body.textContent).toContain("current traffic");
 expect(document.body.textContent).not.toContain("old traffic");
});
test("inspection fetches only visible history and surfaces errors",async()=>{
 const views:string[]=[];
 const env={ ...running("a","Alpha"),runtime:{agents:[{alias:"main"}]} };
 await withDefinition(env,{},url=>{
  if (url.pathname.endsWith("/inspect")){
   const view=url.searchParams.get("view")!;
   views.push(view);
   if(view==="network")return json({edge_error:"Edge failed"});
   if(view==="activity")return json({telemetry_error:"Telemetry failed"});
   return json({runtime:env.runtime});
  }
 });
 await click("Alpha");
 expect(views).toEqual(["overview"]);
 await click("Network");
 expect(document.body.textContent).toContain("Edge failed");
 expect(document.body.textContent).not.toContain("No edge calls");
 await click("Activity");
 expect(document.body.textContent).toContain("Telemetry failed");
 expect(document.body.textContent).not.toContain("No telemetry");
 expect(views).toEqual(["overview","network","activity"]);
 await click("Edit definition");
 expect(button("Save for next start")).toBeTruthy();
 expect(button("Save and restart")).toBeTruthy();
});
test("voice history pages summaries and loads only the selected transcript",async()=>{
 const calls:string[]=[];
 const env={ ...running("a","Alpha"),runtime:{agents:[{alias:"main"}]} };
 await withDefinition(env,{},url=>{
  if (url.pathname.endsWith("/voice-calls") && url.searchParams.get("view")==="summary") {
   const older=url.searchParams.get("before")==="b";
   return json({items:[{id:older?"a":"b",caller_goal:older?"Older goal":"New goal",duration_ms:2300}],next:older?"":"b"});
  }
  if (url.pathname.includes("/voice-calls/")){
   const id=url.pathname.split("/").pop()!;
   calls.push(id);
   return json({id,spec:{},metrics:{duration_ms:2300},transcript:[{speaker:"caller",text:"transcript "+id,at_ms:0}]});
  }
 });
 await click("Alpha"); await click("Voice calls"); await click("Load older calls");
 expect(calls).toEqual(["b"]);
 await click("Older goal");
 expect(calls).toEqual(["b","a"]);
 expect(document.body.textContent).toContain("transcript a");
});

test("removing a step preserves reference targets and blocks dangling references", async () => {
 const environment = { ...stopped, spec: { ...spec, apps: [{ name:"crm" }], seeds: [
  {app:"crm",tool:"setup",input:{}},
  {app:"crm",tool:"create",input:{}},
  {app:"crm",tool:"update",input:{contacts:[{$ref:"1.contact.id"}]}}
 ] } };
 let saved: any;
 await withDefinition(environment, {}, (_, init) => {
  if (init?.method === "PUT") { saved=JSON.parse(String(init.body)); return json(environment); }
 });
 await click("Stopped"); await click("Edit definition");
 const remove = (index: number) => act(async () => document.querySelectorAll<HTMLButtonElement>('[title="Remove seed"]')[index].click());
 await remove(1);
 expect(document.body.textContent).toContain("Step 1 is still referenced");
 await remove(0);
 await act(async () => button("Save").click());
 expect(saved.spec.seeds.length).toBe(2);
 expect(saved.spec.seeds[1].input.contacts[0].$ref).toBe("0.contact.id");
});
