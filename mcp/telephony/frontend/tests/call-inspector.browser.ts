import { tmpdir } from "node:os";
import { test, expect, type Page } from "@playwright/test";
async function fixture(page: Page) {
  const requests: string[] = [],
    mutations: string[] = [],
    now = Date.now(),
    date = (offset = 0) => new Date(now + offset).toISOString();
  await page.addInitScript(() => {
    navigator.mediaDevices.getUserMedia = () => {
      throw new Error("Inspector must not open microphone");
    };
  });
  await page.route("**/api/**", async (route) => {
    const u = new URL(route.request().url());
    // The idle network check runs by itself, at a random time.
    if (route.request().method() !== "GET" && !u.pathname.includes("/softphone/network-")) mutations.push(u.pathname);
    requests.push(u.href);
    if (u.pathname.endsWith("/events"))
      return route.fulfill({
        status: 200,
        contentType: "text/event-stream",
        body: ": fixture\n\n",
      });
    if (u.pathname.endsWith("/calls"))
      return route.fulfill({
        json: {
          calls: [
            {
              id: "live-call",
              status: "in-progress",
              to_number: "+1 202 555 0101",
              from_number: "+1 202 555 0111",
              direction: "outbound",
              peer_kind: "human",
              placed_at: date(-120000),
              recording_mode: "off",
            },
            {
              id: "finished-call",
              status: "completed",
              to_number: "+1 202 555 0102",
              direction: "outbound",
              peer_kind: "realtime",
              placed_at: date(-180000),
              ended_at: date(-60000),
              recording_mode: "off",
            },
          ],
        },
      });
    if (!u.pathname.endsWith("/audio-health"))
      return route.fulfill({ json: { recordings: [], numbers: [] } });
    const id = u.searchParams.get("call_id"),
      active = id !== "finished-call";
    const sip = (i: number) => ({
      id: String(i),
      at: date(-30000 + i * 3000),
      sip: {
        signaling: { codec: "G.722", bye_failures: 0 },
        rtp: {
          packets_received: 1900 + i * 140,
          packets_sent: 1800 + i * 145,
          sequence_loss: 0,
          out_of_order: 1,
          jitter_ms: 8 + (i % 4),
          max_gap_ms: 81,
          max_send_gap_ms: 24,
          socket_receive_drops: 0,
          socket_receive_drops_available: true,
          read_errors: 0,
          send_errors: 0,
          decode_errors: 0,
        },
        jitter_buffer: {
          queue_ms: 60 + (i % 3) * 10,
          late_discarded_ms: 0,
          expired_discarded_ms: 20,
          overflow_discarded_ms: 0,
          concealed_ms: 40,
          clock_drift_ppm: 25,
          fresh_delivery_rebuffers: 1,
          events: [
            {
              occurred_at: date(-12000),
              reason: "fresh_delivery_rebuffer",
              duration_ms: 20,
            },
          ],
        },
      },
    });
    const browser = active
      ? {
          received_at: date(),
          media_transport: "webrtc",
          rtt_ms: 38,
          webrtc: {
            candidateType: "relay",
            protocol: "udp",
            jitterMs: 9,
            packetsLost: 2,
            concealedMs: 60,
            sendBitrateBps: 32000,
            receiveBitrateBps: 34000,
            jitterBufferIntervalMs: 42,
          },
          session_events: [
            {
              timestamp: date(-16000),
              action: "ice_restart",
              outcome: "media resumed",
            },
          ],
          transport_samples: Array.from({ length: 11 }, (_, i) => ({
            id: String(i),
            timestamp: date(-30000 + i * 3000),
            metrics: {
              rtt_ms: 32 + (i % 4) * 8,
              receiver_jitter_buffer_interval_ms: 40 + (i % 3) * 5,
            },
          })),
        }
      : {};
    return route.fulfill({
      json: {
        call: {
          call_id: id,
          status: active ? "in-progress" : "completed",
          active,
          peer_kind: active ? "human" : "realtime",
          provider: "telnyx",
          ended_at: active ? "" : date(-60000),
        },
        generated_at: date(),
        offer_delivery: {
          offers: [{offer_id:"offer-browser",status:"claimed",offer_created_at:date(-10000),receipt_acknowledged_at:date(-9900),claimed_at:date(-9000)}],
          events: [{offer_id:"offer-browser",stage:"browser_acknowledged",browser_tab_id:"tab-fixture",browser_session_id:"session-fixture",received_at:date(-9900),facts:{}}],
          watch_health: [{watch_id:"watch-fixture",browser_tab_id:"tab-fixture",browser_session_id:"session-fixture",state:"reconnecting",connections:2,reconnects:1,disconnects:1,last_failure:{category:"callback",code:"on_calls_exception",requestId:"fixture-request"}}],
        },
        browser,
        carrier: {
          updated_at: date(),
          agent_audio: active
            ? {}
            : {
                reply_timing: {
                  recent: [
                    {
                      speech_to_core_audio_ms: 870,
                      core_audio_to_carrier_write_ms: 12,
                      first_core_audio_received_at: date(-90000),
                      first_carrier_write_at: date(-89988),
                    },
                  ],
                },
              },
        },
        carrier_live: sip(10),
        ...(u.searchParams.get("history") === "incremental"
          ? {
              carrier_history: {
                records: Array.from({ length: 11 }, (_, i) => sip(i)),
                next_cursor: "end",
              },
            }
          : {}),
      },
    });
  });
  return { requests, mutations };
}
test("select live and finished calls, expand, inspect and export without touching audio", async ({
  page,
}) => {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const { requests, mutations } = await fixture(page);
  await page.goto("/");
  const liveRow = page.getByRole("button", { name: /in-progress.*202 555 0101/ });
  const finishedRow = page.getByRole("button", { name: /completed.*202 555 0102/ });
  await expect(liveRow).toHaveAttribute("aria-pressed", "false");
  await expect(page.getByText("Select a call.", { exact: true })).toBeVisible();
  expect(requests.some(r => r.includes("audio-health"))).toBe(false);
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(liveRow).toHaveAttribute("aria-pressed", "false");
  await liveRow.click();
  await expect(liveRow).toHaveAttribute("aria-pressed", "true");
  const inspector = page.getByRole("region", { name: "Call diagnostics" });
  await expect(
    inspector.getByRole("heading", { name: "Call diagnostics" }),
  ).toBeVisible();
  await expect(inspector.getByText("38 ms", { exact: true })).toBeVisible();
  expect(
    new URL(requests.find((r) => r.includes("audio-health"))!).searchParams.get(
      "history",
    ),
  ).toBe("none");
  await inspector.getByRole("button", { name: "Expand", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  await dialog
    .getByRole("button", { name: "SIP / carrier", exact: true })
    .click();
  await expect(dialog.getByText("81 ms", { exact: true })).toBeVisible();
  await dialog.getByRole("button", { name: "Timeline", exact: true }).click();
  await expect(
    dialog.getByText("fresh delivery rebuffer", { exact: true }),
  ).toBeVisible();
  await dialog.getByRole("button", { name: "Overview", exact: true }).click();
  await page.screenshot({
    path: `${tmpdir()}/telephony-call-inspector-expanded.png`,
  });
  const downloaded = page.waitForEvent("download");
  await dialog.getByRole("button", { name: "Export", exact: true }).click();
  expect((await downloaded).suggestedFilename()).toBe(
    "call-live-call-diagnostics.json",
  );
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await finishedRow.click();
  await expect(finishedRow).toHaveAttribute("aria-pressed", "true");
  await expect(liveRow).toHaveAttribute("aria-pressed", "false");
  await expect(
    inspector.getByText("Finished call · completed", { exact: true }),
  ).toBeVisible();
  await inspector.getByRole("button", { name: "Browser", exact: true }).click();
  await expect(
    inspector.getByText("This AI call has no adviser browser leg.", {
      exact: false,
    }),
  ).toBeVisible();
  await inspector
    .getByRole("button", { name: "AI / Core", exact: true })
    .click();
  await expect(inspector.getByText("870 ms", { exact: true })).toBeVisible();
  expect(errors).toEqual([]);
  expect(mutations).toEqual([]);
});
test("narrow dark/light views remain readable and expanded dialog fits", async ({
  page,
}) => {
  await fixture(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/?standalone");
  await expect(page.getByText("38 ms", { exact: true })).toBeVisible();
  for (const mode of ["dark", "light"]) {
    await page.evaluate(
      (mode) => (document.documentElement.dataset.mode = mode),
      mode,
    );
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    ).toBe(true);
    await page.screenshot({
      path: `${tmpdir()}/telephony-call-inspector-${mode}.png`,
      fullPage: true,
    });
  }
  await page.getByRole("button", { name: "Expand", exact: true }).click();
  const box = await page.getByRole("dialog").boundingBox();
  expect(box!.width).toBeLessThanOrEqual(390);
  expect(box!.height).toBeLessThanOrEqual(844);
  await page.getByRole("button", { name: "Close", exact: true }).click();
  await expect(
    page.getByRole("button", { name: "Expand", exact: true }),
  ).toBeFocused();
});
test("access revocation clears raw evidence, shows error and does not loop", async ({
  page,
}) => {
  const { requests } = await fixture(page);
  await page.goto("/?standalone");
  await expect(page.getByText("38 ms", { exact: true })).toBeVisible();
  await expect
    .poll(() => requests.some((r) => r.includes("history=incremental")))
    .toBe(true);
  let denied = 0;
  await page.route("**/audio-health?**", (route) => {
    denied++;
    return route.fulfill({ status: 403, json: {} });
  });
  await page.getByRole("button", { name: "Refresh", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("Operator access");
  await expect(page.getByText("38 ms", { exact: true })).toHaveCount(0);
  await page.waitForTimeout(3500);
  expect(denied).toBe(1);
});

test("managed direct HTTPS blocked by dashboard CSP keeps history through gateway",async({page})=>{
 await fixture(page);
 let external=0;
 await page.route("http://localhost:5301/**",route=>{external++;return route.abort();});
 await page.route("**/runtime-endpoints?**",route=>route.fulfill({json:{managed:true,browser_api_base:"http://localhost:5301/runtime-browser"}}));
 await page.route("**/runtime-browser-bootstrap?**",route=>route.fulfill({json:{token:"fixture-only",expires_at:Math.floor(Date.now()/1000)+300,endpoint:"http://localhost:5301/runtime-browser"}}));
 await page.goto("/?restrict_connect=1");
 await expect(page.getByText(/active \/ .* recent/)).toBeVisible();
 await expect(page.getByText("No calls yet.",{exact:true})).toHaveCount(0);
 expect(external).toBe(0); // browser blocked it before the request reached a server
});
test("failed initial call load is unavailable, never zero calls; recovery clears error",async({page})=>{
 await fixture(page);
 let fail=true;
 await page.route("**/calls?**",route=>fail?route.abort("failed"):route.fulfill({json:{calls:[]}}));
 await page.goto("/");
 await expect(page.getByText("Call list unavailable",{exact:true})).toBeVisible();
 await expect(page.getByText("0 active / 0 recent",{exact:true})).toHaveCount(0);
 await expect(page.getByText("No calls yet.",{exact:true})).toHaveCount(0);
 fail=false;
 await page.getByRole("button",{name:"Refresh",exact:true}).click();
 await expect(page.getByText("0 active / 0 recent",{exact:true})).toBeVisible();
 await expect(page.getByText(/Call refresh failed/)).toHaveCount(0);
});

test("pickup evidence distinguishes receipt from unconfirmed display and ringtone",async({page})=>{
 await fixture(page);await page.goto("/");await page.getByRole("button",{name:/in-progress.*202 555 0101/}).click();
 const inspector=page.getByRole("region",{name:"Call diagnostics"});await inspector.getByRole("button",{name:"Pickup",exact:true}).click();
 await expect(inspector.getByText("Tab tab-fixture · session session-fixture",{exact:true}).first()).toBeVisible();
 await expect(inspector.getByText("Call stream · reconnecting",{exact:true})).toBeVisible();
 await expect(inspector.getByText(/Last failure: callback · on_calls_exception/)).toBeVisible();
 await expect(inspector.getByText("No retained evidence",{exact:true}).first()).toBeVisible();
 await expect(inspector.getByText(/Receipt ACKs confirm receipt only/)).toBeVisible();
});

test("live calls survive 100 newer calls and recordings stay with their selected call", async ({page}) => {
  await fixture(page);
  const old = {id:"ongoing",status:"in-progress",to_number:"+15550000000",placed_at:"2026-01-01T10:00:00Z"};
  const history = Array.from({length:100}, (_,i)=>({
    id:"recent-"+i,status:"completed",to_number:"+1555111"+String(i).padStart(4,"0"),placed_at:"2026-01-01T11:00:00Z"
  }));
  await page.route("**/calls?**", route=>{
    const params=new URL(route.request().url()).searchParams;
    return route.fulfill({json:{calls:params.get("view")==="live"?[old]:history}});
  });
  let release!:()=>void;
  const wait = new Promise<void>(resolve=>{release=resolve});
  await page.route("**/recordings/?**",async route=>{
    const id=new URL(route.request().url()).searchParams.get("call_id");
    if(id==="recent-0")await wait;
    await route.fulfill({json:{recordings:[{id:"rec-"+id,call_id:id,storage_status:"stored",provider_recording_id:"provider-"+id}]}});
  });
  await page.goto("/");
  await expect(page.getByText("1 active / 100 recent",{exact:true})).toBeVisible();
  await page.getByRole("button",{name:/in-progress.*15550000000/}).click();
  await expect(page.getByText("provider-ongoing",{exact:true})).toBeVisible();
  await page.getByRole("button",{name:/completed.*15551110000/}).click();
  await expect(page.getByText("provider-ongoing",{exact:true})).toHaveCount(0);
  await expect(page.getByRole("button",{name:"Delete",exact:true})).toHaveCount(0);
  release();
  await expect(page.getByText("provider-recent-0",{exact:true})).toBeVisible();
});

test("operator can inspect queue progress on demand", async ({page})=>{
 await fixture(page);
 let hits=0;
 await page.route("**/recordings/queue*",async route=>{
   hits++;
   await route.fulfill({json:{pending:3,importing:1,failed:2,running:[{id:"rec-123",stage:"encoding",percent:47,elapsed_ms:1000}],metrics:{stored:4,failures:1,last_ms:900,total_ms:6000,last_encoder:"native"}}});
 });
 await page.goto("/");
 await page.getByRole("button",{name:"Settings",exact:true}).click();
 const button=page.getByRole("button",{name:"Recording queue"});
 await expect(button).toBeVisible();
 expect(hits).toBe(0);
 await button.click();
 const queue=page.getByRole("region",{name:"Recording queue"});
 await expect(queue).toContainText("3 pending");
 await expect(queue.getByRole("progressbar")).toHaveAttribute("value","47");
 await expect(queue).toContainText("Average 1.2s");
 await button.click();
 await expect(queue).toHaveCount(0);
});

test("number quotes, review and compliance stay on the selected carrier account", async ({page}) => {
  await fixture(page);
  const calls: {path:string; body:Record<string, unknown>}[] = [];
  const accounts = [
    {carrier_connection_id:37, provider:"twilio", is_default:true},
    {carrier_connection_id:147, provider:"telnyx"},
    {carrier_connection_id:148, provider:"telnyx"},
  ];
  await page.route("**/numbers/**", async route => {
    const path = new URL(route.request().url()).pathname.split("/numbers/")[1];
    const body = route.request().postDataJSON();
    calls.push({path,body});
    const account = accounts.find(a => a.carrier_connection_id === body.carrier_connection_id);
    const offer = {...account, phone_number:"+12025550147", number_type:"local", country:"US",
      monthly_price:"1.00", currency:"USD", purchase_ready:true, confirmation_token:"quote-147", features:["voice","sms"]};
    const responses: Record<string,unknown> = {
      accounts:{accounts}, connected:{numbers:[]}, agents:{agents:[]},
      search:{...account, supported:true, offers:[offer]},
      "addresses/list":{addresses:[]}, "regulatory/bundles/list":{profiles:[],provider:account?.provider},
      purchase:{provider:"telnyx", phone_number:offer.phone_number, purchased:true},
    };
    await route.fulfill({json:responses[path] ?? {}});
  });
  await page.goto("/");
  const tab = (name:string) => page.getByRole("navigation",{name:"Telephony views"}).getByRole("button",{name,exact:true});
  await tab("Numbers").click();
  const select = page.getByLabel("Carrier account");
  await expect(select).toHaveValue("37");
  await select.selectOption("147");
  await page.getByLabel("Countries",{exact:true}).fill("US");
  await page.getByRole("combobox",{name:"Features",exact:true}).selectOption("voice,sms");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await page.getByRole("button",{name:"Review",exact:true}).click();
  await expect(page.getByText(/Confirm purchase of .*telnyx #147/)).toBeVisible();
  expect(calls.find(c=>c.path==="search")?.body).toMatchObject({carrier_connection_id:147,features:["voice","sms"],countries:["US"]});
  await expect.poll(()=>calls.filter(c=>c.path.endsWith("/list")).length).toBe(2);
  expect(calls.filter(c=>c.path.endsWith("/list")).every(c=>c.body.carrier_connection_id===147)).toBeTruthy();
  await select.selectOption("148");
  await expect(page.getByRole("button",{name:"Confirm purchase"})).toHaveCount(0);
  await expect(page.getByRole("button",{name:"Review",exact:true})).toHaveCount(0);
  expect(calls.some(c=>c.path==="purchase")).toBeFalsy();
  await tab("Addresses").click();
  await expect(select).toHaveValue("148");
  await expect.poll(()=>calls.filter(c=>c.path==="addresses/list").at(-1)?.body.carrier_connection_id).toBe(148);
  await tab("Compliance").click();
  await expect.poll(()=>calls.filter(c=>c.path==="regulatory/bundles/list").at(-1)?.body.carrier_connection_id).toBe(148);
  await select.selectOption("147");
  await tab("Numbers").click();
  await page.getByLabel("Countries",{exact:true}).fill("US");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await page.getByRole("button",{name:"Review",exact:true}).click();
  await page.getByRole("button",{name:"Confirm purchase",exact:true}).click();
  await expect.poll(()=>calls.filter(c=>c.path==="purchase").map(c=>c.body)).toEqual([{confirmation_token:"quote-147"}]);
});

test("late search results cannot replace a different account's quotes", async ({page}) => {
  await fixture(page);
  const accounts = [147,148].map(id=>({provider:"telnyx",carrier_connection_id:id,is_default:id===147}));
  let release!: () => void;
  const pending = new Promise<void>(resolve => { release = resolve; });
  await page.route("**/numbers/accounts*", route => route.fulfill({json:{accounts}}));
  await page.route("**/numbers/search*", async route => {
    const id = route.request().postDataJSON().carrier_connection_id;
    if (id === 147) await pending;
    const account = {provider:"telnyx",carrier_connection_id:id};
    await route.fulfill({json:{...account,supported:true,offers:[{...account,
      country:"US",phone_number:"+12025550"+id,number_type:"local",purchase_ready:true}]}});
  });
  await page.goto("/");
  await page.getByRole("button",{name:"Numbers",exact:true}).click();
  const search = page.getByRole("button",{name:"Search",exact:true});
  const countries = page.getByLabel("Countries",{exact:true});
  await countries.fill("US");
  const started = page.waitForRequest("**/numbers/search*");
  await search.click();
  await started;
  await page.getByLabel("Carrier account").selectOption("148");
  await countries.fill("US");
  await search.click();
  await expect(page.getByText("+12025550148",{exact:true})).toBeVisible();
  const finished = page.waitForResponse("**/numbers/search*");
  release();
  await (await finished).finished();
  await page.evaluate(()=>new Promise<void>(resolve=>requestAnimationFrame(()=>requestAnimationFrame(()=>resolve()))));
  await expect(page.getByText("+12025550148",{exact:true})).toBeVisible();
  await expect(page.getByText("+12025550147",{exact:true})).toHaveCount(0);
});

test("one bound account keeps direct voice search without a selector", async ({page}) => {
  await fixture(page);
  await page.route("**/numbers/accounts*", route => route.fulfill({json:{accounts:[
    {provider:"twilio",carrier_connection_id:37,is_default:true},
  ]}}));
  await page.goto("/");
  await page.getByRole("button",{name:"Numbers",exact:true}).click();
  const search = page.getByRole("button",{name:"Search",exact:true});
  await expect(search).toBeEnabled();
  await expect(page.getByLabel("Carrier account")).toHaveCount(0);
  await page.getByLabel("Countries",{exact:true}).fill("US");
  const request = page.waitForRequest("**/numbers/search*");
  await search.click();
  expect((await request).postDataJSON()).toMatchObject({carrier_connection_id:37,features:["voice"]});
});

test("SIP external forwarding checks first and never submits a transport change",async({page})=>{
  await fixture(page);
  const actions:Record<string,unknown>[]=[];
  const unexpected:string[]=[];
  await page.route("**/numbers/**",async route=>{
    const path=new URL(route.request().url()).pathname.split("/numbers/")[1];
    const account={carrier_connection_id:147,provider:"telnyx",is_default:true};
    const number={...account,phone_number:"+33189313431",voice_webhook_status:"sip_direct",status_callback_status:"not_applicable",route_status:"enabled",route:{id:"sip-line",agent_id:7,answer_mode:"human_browser",enabled:true,inbound_transport:"sip_direct",transport_configured:true},outbound:{status:"setup_required",profiles:[]}};
    if(path==="accounts")return route.fulfill({json:{accounts:[account]}});
    if(path==="connected")return route.fulfill({json:{numbers:[number]}});
    if(path==="agents")return route.fulfill({json:{agents:[]}});
    if(path==="external-forwarding"){
      const body=route.request().postDataJSON();
      actions.push(body);
      return route.fulfill({json:{ready:body.apply,profiles:[{id:"one",name:"Local"},{id:"two",name:"Business"}]}});
    }
    unexpected.push(path);
    await route.fulfill({status:400});
  });
  await page.goto("/");
  await page.getByRole("button",{name:"Numbers",exact:true}).click();
  await page.getByRole("button",{name:"Configure external forwarding"}).click();
  const apply=page.getByRole("button",{name:"Enable forwarding",exact:true});
  await expect(apply).toBeDisabled();
  await page.getByRole("combobox",{name:"Outbound voice profile"}).selectOption("two");
  await apply.click();
  await expect(page.getByRole("status").filter({hasText:"External forwarding ready"})).toBeVisible();
  expect(actions).toEqual([{route_id:"sip-line",apply:false},{route_id:"sip-line",apply:true,profile_id:"two"}]);
  expect(unexpected).toEqual([]);
});

test("advanced flows save named decisions, nested rules and queue and transfer checks", async ({ page }) => {
  await fixture(page);
  const draft = { entry: "end", nodes: [{ id: "end", type: "hangup", label: "Finish" }] };
  const flow = { id: "flow", name: "Support", draft };
  let saved: any;
  await page.route("**/routing/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path.endsWith("/snapshot"))
      return route.fulfill({
        json: {
          flows: [flow],
          routes: [{ id: "route", phone_number: "+12025550129", enabled: true, flow_id: flow.id }],
          node_types: ["branch", "decision", "queue", "hangup"],
          queues: [],
          ring_groups: [],
          destinations: [
            {
              id: "mobile",
              name: "Duty mobile",
              kind: "pstn",
              enabled: true,
              config: { phone_number: "+12025550123" },
            },
          ],
        },
      });
    if (path.endsWith("/flows/save")) {
      saved = route.request().postDataJSON().draft;
      return route.fulfill({ json: { ...flow, draft: saved } });
    }
    await route.fulfill({ json: {} });
  });
  const button = (name: string) => page.getByRole("button", { name, exact: true });
  await page.goto("/");
  await button("Routing").click();
  await button("Advanced flows").click();
  await button("Decision").click();
  await page.getByLabel("Rule value").fill("+33");
  await button("+ Condition").click();
  await page.getByLabel("Rule field").last().selectOption("weekday");
  await page.getByLabel("Rule value").last().fill("mon");
  await page.getByLabel("New outcome").fill("priority");
  await button("Add outcome").click();
  await page.getByRole("combobox", { name: "priority", exact: true }).selectOption("end");
  await page.getByRole("combobox", { name: "If no rule matches" }).selectOption("$function");
  await page.getByLabel("Function ID", { exact: true }).fill("45");
  await page.getByLabel("Check transfers from this flow").check();
  await button("Adviser selection").click();
  await page.getByLabel("Allowed destination prefixes").fill("desk-west-, desk-east-");
  await button("Queue").click();
  await page.getByLabel("Allowed destination prefixes").last().fill("desk-north-");
  await page.getByLabel("After a wait, also ring an outside number").selectOption("mobile");
  await page.getByLabel("Decide before forwarding").check();
  await page.getByLabel("Decide before each queue round").check();
  await button("Save draft").click();
  await expect.poll(() => saved?.nodes.length).toBe(4);
  expect(saved.nodes[1]).toMatchObject({
    type: "branch",
    config: {
      function_id: 45,
      rules: [
        {
          when: {
            all: [
              { field: "caller", op: "prefix", value: "+33" },
              { field: "weekday", op: "eq", value: "mon" },
            ],
          },
          outcome: "yes",
        },
      ],
    },
    branches: { priority: "end" },
  });
  expect(saved.nodes[2].config.destination_prefixes).toEqual(["desk-west-", "desk-east-"]);
  expect(saved.nodes[3].config.decision.destination_prefixes).toEqual(["desk-north-"]);
  expect(saved.nodes[3].config.forward.policy.rules[0].outcome).toBe("allow");
  expect(saved.nodes[3].config.round_policy.rules[0].outcome).toBe("continue");
  expect(saved.transfer_policy.rules[0].outcome).toBe("allow");
});
