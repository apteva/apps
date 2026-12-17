// Runner-owned real model, sidecars and UI modules. No mocked producer APIs.
// A model opens app views beside the chat; this fails when a tab needs a manual
// open, a resource gets a second tab, focus is taken after the reader chose a
// tab, a closed tab reopens, a reload loses a tab or a tab shows in another chat.
import {chromium,expect} from "@playwright/test";
import {mkdtemp,rm} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {buildAppCardAssets,appCardHTML} from "./app-card-assets";
const env=process.env;
for(const name of ["APTEVA_TEST_SERVER_URL","APTEVA_TEST_SERVER_API_KEY","APTEVA_TEST_PROJECT_ID","APTEVA_TEST_INSTALLS","APTEVA_TEST_AGENT_IDS"])if(!env[name])throw Error(`Missing runner environment ${name}`);
const base=env.APTEVA_TEST_SERVER_URL!,projectId=env.APTEVA_TEST_PROJECT_ID!,installs=JSON.parse(env.APTEVA_TEST_INSTALLS!),agentId=JSON.parse(env.APTEVA_TEST_AGENT_IDS!)[0];
async function api(path:string,method="GET",body?:unknown){
 const url=new URL(path,base);
 if(path.startsWith("/api/apps/")){const app=path.split("/")[3];url.searchParams.set("project_id",projectId);url.searchParams.set("install_id",String(installs[app]));}
 const r=await fetch(url,{method,headers:{Authorization:`Bearer ${env.APTEVA_TEST_SERVER_API_KEY}`,"Content-Type":"application/json"},...(body?{body:JSON.stringify(body)}:{})});
 if(!r.ok)throw Error(`Runner API ${method} ${url.pathname}: ${r.status}`);return r.json();
}
const fail=(what:string):never=>{throw Error(what)};
const dir=await mkdtemp(join(tmpdir(),"conversations-agent-workspace-")),browser=await chromium.launch({headless:true,...(env.PLAYWRIGHT_CHANNEL?{channel:env.PLAYWRIGHT_CHANNEL}:{})});
let chat="",other="";const title="Warehouse views",otherTitle="Unrelated topic";
try{
 chat=(await api("/api/apps/conversations/chats","POST",{agent_id:agentId,title})).id;
 const history=()=>api(`/api/apps/conversations/messages?chat_id=${chat}`);
 const stored=(id=chat)=>api(`/api/apps/conversations/workspace?chat_id=${id}`);
 /** Sends as the reader; returns the newest message id before it. */
 const post=async(text:string,key:string)=>{
  const last=Math.max(0,...(await history()).map((m:any)=>m.id));
  await api(`/api/apps/conversations/messages?chat_id=${chat}`,"POST",{content:text,client_message_id:key});return last as number;
 };
 const final=async(last:number,key:string)=>{
  const until=Date.now()+180000;
  while(Date.now()<until){const rows=await history();if(rows.some((m:any)=>m.id>last&&m.role==="agent"&&m.phase==="final"))return rows as any[];await Bun.sleep(500)}
  throw Error(`No final for ${key}`);
 };
 const send=async(text:string,key:string)=>final(await post(text,key),key);
 const views=(rows:any[],resource:string,after=0)=>rows.filter(m=>m.id>after).flatMap(m=>(m.components??[]).filter((c:any)=>c.app==="view-fixture"&&c.resource?.resource_id===resource));
 const shot=async(name:string)=>{if(env.APTEVA_CARD_ARTIFACTS)await page.screenshot({path:join(env.APTEVA_CARD_ARTIFACTS,name)})};

 const assets=await buildAppCardAssets(dir);
 const context=await browser.newContext({viewport:{width:1920,height:1080},extraHTTPHeaders:{Authorization:`Bearer ${env.APTEVA_TEST_SERVER_API_KEY}`}}),page=await context.newPage();
 const errors:string[]=[];page.on("pageerror",e=>errors.push(e.message));
 await page.addInitScript(config=>(window as any).APP_CARD_TEST=config,{projectId,installId:installs.conversations,agentId});
 await page.route(`${base}/__card-assets/**`,async route=>{const file=assets.get(new URL(route.request().url()).pathname);if(!file)throw Error("Missing host asset");await route.fulfill({body:Buffer.from(await file.arrayBuffer()),contentType:"text/javascript"})});
 await page.route(`${base}/__workspace-test*`,route=>route.fulfill({body:appCardHTML,contentType:"text/html"}));
 // The Conversations page, with a host widget column beside the chat.
 const open=async(name=title)=>{await page.getByText(name,{exact:true}).first().click()};
 const freshPage=async(name=title)=>{await page.evaluate(()=>sessionStorage.clear());await page.reload();await open(name)}; // as on another device
 await page.goto(`${base}/__workspace-test?surface=panel&rail=1`);await open();
 const panel=page.getByRole("complementary",{name:"App views"}),tabs=panel.getByRole("tab"),rail=page.locator("[data-test-rail]");
 const tab=(key:string)=>panel.locator(`[role="tab"][data-tab-key="${key}"]`);
 await expect(rail).toBeVisible();await expect(panel).toHaveCount(0);

 // 1. The agent opens a view. The reader clicks nothing.
 let mark=await post("Open the existing dispatch preview and open its view beside our chat so I can watch it while you work. Then advance dispatch once.","open-dispatch");
 let rows=await final(mark,"open-dispatch");
 const asked=views(rows,"dispatch").filter((c:any)=>c.workspace?.open===true);
 if(!asked.length)fail("The agent did not ask for the dispatch view to open beside the chat");
 if(asked[0].resource.app_install_id!==installs["view-fixture"])fail("Producer resource locator was not preserved");
 await expect(panel,"the requested view needed a manual open").toHaveAttribute("data-card-workspace","side-panel",{timeout:15000});
 await expect(tabs).toHaveCount(1);
 const dispatch=panel.locator('[data-live-resource="dispatch"]');
 await expect(dispatch.getByText("Value: 1",{exact:true})).toBeVisible();await expect(dispatch.getByText("Layout: side-panel",{exact:true})).toBeVisible();
 const dispatchKey=(await tabs.first().getAttribute("data-tab-key"))!;
 if(asked[0].workspace.title)await expect(tabs.first()).toHaveText(asked[0].workspace.title);
 await dispatch.getByRole("button",{name:"Local count: 0",exact:true}).click();
 await expect(rail,"on a wide screen the widget column stays beside a docked view").toBeVisible();await shot("workspace-agent-opened-wide.png");
 // Less room: the widget column folds to the Details button, and comes back.
 await page.setViewportSize({width:1440,height:1000});await expect(rail).toHaveCount(0);await expect(page.getByRole("textbox").last()).toBeVisible();
 await page.getByRole("button",{name:"Conversation details",exact:true}).click();
 const drawer=page.locator('[data-context-drawer="views"]');await expect(drawer.locator("[data-test-rail]")).toBeVisible();await shot("workspace-column-folded.png");
 await drawer.getByRole("button",{name:"Close",exact:true}).last().click();await expect(drawer).toHaveCount(0);
 await page.setViewportSize({width:1920,height:1080});await expect(rail).toBeVisible();

 // 2. A normal follow-up updates the same tab and keeps the view's own state.
 rows=await send("Advance dispatch by one and tell me the result.","advance");
 await expect(dispatch.getByText("Value: 2",{exact:true})).toBeVisible();
 await expect(tabs,"one resource got a second tab").toHaveCount(1);
 await expect(dispatch.getByRole("button",{name:"Local count: 1",exact:true})).toBeVisible();

 // 3. The reader picks a tab after writing: a focus request opens behind it.
 const third="Also open the existing inventory preview beside our chat and bring it to the front.";
 mark=await post(third,"open-inventory");
 await expect(page.getByText(third,{exact:true})).toBeVisible();
 await tab(dispatchKey).click();
 rows=await final(mark,"open-inventory");
 if(!views(rows,"inventory",mark).some((c:any)=>c.workspace?.open===true))fail("The agent did not ask for the inventory view to open beside the chat");
 const inventoryTab=panel.locator(`[role="tab"]:not([data-tab-key="${dispatchKey}"])`);
 await expect(inventoryTab,"the second requested view needed a manual open").toHaveCount(1,{timeout:15000});await expect(tabs).toHaveCount(2);
 await expect(tab(dispatchKey),"focus was taken after the reader chose a tab").toHaveAttribute("aria-selected","true");
 await expect(inventoryTab).toHaveAttribute("data-tab-unread","true");
 const inventoryKey=(await inventoryTab.getAttribute("data-tab-key"))!;
 await expect(dispatch.getByRole("button",{name:"Local count: 1",exact:true})).toBeVisible();await shot("workspace-opened-behind.png");

 // 4. After the reader writes again, a focus request is honoured, in the same tab.
 mark=await post("Bring the inventory view to the front for me.","focus-inventory");
 rows=await final(mark,"focus-inventory");
 if(!views(rows,"inventory",mark).some((c:any)=>c.workspace?.focus===true))fail("The agent did not ask to bring the inventory view to the front");
 await expect(tab(inventoryKey)).toHaveAttribute("aria-selected","true",{timeout:15000});
 await expect(tabs,"one resource got a second tab").toHaveCount(2);
 await expect(panel.locator('[data-live-resource="inventory"]')).toBeVisible();

 // 5. A tab the reader closed stays closed, whatever the agent asks.
 await tab(dispatchKey).locator("xpath=following-sibling::button").click();
 await expect(tabs).toHaveCount(1);await expect(page.locator('[data-live-resource="dispatch"]')).toBeVisible();
 mark=await post("Advance dispatch once more. Attach the dispatch view to your reply again and ask for it to open beside the chat.","reopen-dispatch");
 rows=await final(mark,"reopen-dispatch");
 if(!views(rows,"dispatch",mark).some((c:any)=>c.workspace?.open===true))fail("The agent did not ask again for the dispatch view, so the closed-tab rule was not exercised");
 const references=page.locator(`[data-card-reference="${dispatchKey}"]`);
 await expect(references).toHaveCount(views(rows,"dispatch").length,{timeout:15000}); // the new card reached the page
 await page.waitForTimeout(1000);
 await expect(tab(dispatchKey),"a closed tab reopened").toHaveCount(0);await expect(tabs).toHaveCount(1);
 // Saved for this reader on the server: keys and message pointers only.
 await expect.poll(async()=>(await stored()).state.closed.length).toBe(1);
 let saved=await stored();
 if(saved.state.tabs.length!==1||saved.state.tabs[0].key!==inventoryKey)fail(`Saved tabs are wrong: ${JSON.stringify(saved.state.tabs)}`);
 if(/record_id|dispatch|inventory|preview/i.test(JSON.stringify(saved.state)))fail("Saved views hold card content");
 // Another device: the same tab in front, the closed one still closed.
 await freshPage();
 await expect(tabs,"a reload lost a tab").toHaveCount(1);await expect(tab(inventoryKey)).toHaveAttribute("aria-selected","true");
 await expect(tab(dispatchKey),"a closed tab reopened after a reload").toHaveCount(0);
 // One click on the card in the transcript brings it back.
 await references.first().getByRole("button").first().click();
 await expect(tabs).toHaveCount(2);await expect(tab(dispatchKey)).toHaveAttribute("aria-selected","true");
 await expect(dispatch.getByText("Value: 3",{exact:true})).toBeVisible();
 await expect.poll(async()=>(await stored()).state.tabs.length).toBe(2);
 await freshPage();
 await expect(tabs,"a reload lost a tab").toHaveCount(2);await expect(tab(dispatchKey)).toHaveAttribute("aria-selected","true");await shot("workspace-restored.png");

 // 6. Tabs belong to their conversation.
 other=(await api("/api/apps/conversations/chats","POST",{agent_id:agentId,title:otherTitle})).id;
 await page.reload();await open(otherTitle);await page.waitForTimeout(1000);
 await expect(panel,"a tab showed in another conversation").toHaveCount(0);
 if((await stored(other)).state.tabs.length)fail("Saved tabs leaked into another conversation");
 await open();await expect(tabs).toHaveCount(2);

 // 7. A small window never opens a view by itself.
 await page.setViewportSize({width:390,height:844});await page.reload();await open();
 await expect(page.getByRole("textbox").last()).toBeVisible();await page.waitForTimeout(1000);
 await expect(panel,"a view covered a small window by itself").toHaveCount(0);await shot("workspace-small-window.png");

 if(errors.length)fail(`Browser errors: ${errors.join("; ")}`);
 saved=await stored();
 console.log(JSON.stringify({result:"PASS",opened:"two views opened beside the chat with no click",tabs:saved.state.tabs.length,focus:"reader's tab kept the front; honoured after their next message",closed:"stayed closed to the agent and across a reload; one click reopened it",restore:"tabs and the one in front restored from the server on a clean browser session",scoping:"no tab in another conversation",small_window:"nothing opened by itself",column:"widget column folded beside a docked view and returned",dispatch_requests_in_first_reply:asked.length,dispatch_cards:views(rows,"dispatch").length,inventory_cards:views(rows,"inventory").length,revision:saved.revision}));
 await context.close();
}finally{
 for(const id of [chat,other])if(id)await api(`/api/apps/conversations/chats?id=${id}`,"DELETE").catch(()=>{});
 await browser.close();await rm(dir,{recursive:true,force:true});
}
