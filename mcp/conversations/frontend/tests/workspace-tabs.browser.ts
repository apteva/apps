import {expect,test,type APIRequestContext,type Page} from "@playwright/test";

// Views an agent opens beside the chat: tabs, the reader's choice, saved state,
// small windows, and the host's own widget column.
type Hint={open?:boolean;focus?:boolean;title?:string};
const chat="chat-operator";
const card=(id:number,resource:string,workspace?:Hint,title=`Preview ${resource}`)=>({id,conversation_id:chat,role:"agent",agent_id:41,phase:"final",content:`The ${resource} view is ready.`,created_at:new Date().toISOString(),
 components:[{app:"view-fixture",name:"preview-card",resource:{app_install_id:21,resource_type:"preview.document",resource_id:resource},props:{record_id:resource,title},workspace}]});
const person=(id:number,content="Go on")=>({id,conversation_id:chat,role:"user",content,created_at:new Date().toISOString(),components:[]});
const front={open:true,focus:true};
async function fixtures(page:Page){
 await page.route("**/api/apps?*",route=>route.fulfill({json:[{name:"view-fixture",install_id:21,project_id:"project",version:"1.0.0",status:"running",ui_components:[{name:"preview-card",entry:"/ui/PreviewCard.mjs",slots:["chat.message_attachment"],resource_types:["preview.document"]}]}]}));
 await page.route("**/api/apps/view-fixture/records/**",route=>route.fulfill({json:{value:2}}));
 await page.route("**/api/apps/view-fixture/frame?*",route=>route.fulfill({contentType:"text/html",body:"<button>Frame control</button>"}));
}
const post=(request:APIRequestContext,...messages:object[])=>messages.reduce<Promise<unknown>>((done,data)=>done.then(()=>request.post("/append-message",{data})),Promise.resolve());
const panel=(page:Page)=>page.getByRole("complementary",{name:"App views"});
const tab=(page:Page,name:string)=>panel(page).getByRole("tab",{name,exact:true});
const saved=async(request:APIRequestContext)=>(await (await request.get("/workspace-state")).json())[`operator:${chat}`];

test("an agent opens views as tabs; the reader's choice, closed tabs and reloads hold",async({page,request})=>{
 await request.post("/reset");await post(request,person(700),card(701,"dispatch",{...front,title:"Dispatch board"}));await fixtures(page);
 await page.setViewportSize({width:1440,height:1000});await page.goto("/__app-card-test?agent_views=on");
 // No click: the view is already beside the chat, in front.
 await expect(panel(page)).toHaveAttribute("data-card-workspace","side-panel");
 await expect(tab(page,"Dispatch board")).toHaveAttribute("aria-selected","true");
 const dispatch=panel(page).locator('[data-live-resource="dispatch"]');await dispatch.getByRole("button",{name:"Local count: 0"}).click();
 // Nothing chosen by hand yet: a second request may take the front.
 await post(request,card(702,"inventory",{...front,title:"Stock"}));
 await expect(tab(page,"Stock")).toHaveAttribute("aria-selected","true");await expect(panel(page).getByRole("tab")).toHaveCount(2);
 // The reader picks a tab: the next request opens behind it, with a dot.
 await tab(page,"Dispatch board").click();
 await post(request,card(703,"returns",{...front,title:"Returns"}));
 await expect(panel(page).getByRole("tab")).toHaveCount(3);await expect(tab(page,"Dispatch board")).toHaveAttribute("aria-selected","true");
 await expect(tab(page,"Returns")).toHaveAttribute("data-tab-unread","true");
 await expect(dispatch.getByRole("button",{name:"Local count: 1"})).toBeVisible(); // kept its state behind the other tab
 // An update to an open resource reuses its tab.
 await post(request,card(704,"dispatch",undefined,"Dispatch refreshed"));
 await expect(panel(page).getByRole("tab")).toHaveCount(3);await expect(panel(page).locator('[data-live-resource="dispatch"]')).toHaveCount(1);
 await expect(dispatch.getByRole("button",{name:"Local count: 1"})).toBeVisible();
 // The update gave no tab name: the tab keeps the one the agent chose.
 await expect(tab(page,"Dispatch board")).toHaveCount(1);await expect(tab(page,"Dispatch refreshed")).toHaveCount(0);
 // Keyboard: arrows move, Delete closes.
 await tab(page,"Dispatch board").focus();await page.keyboard.press("ArrowRight");await expect(tab(page,"Stock")).toHaveAttribute("aria-selected","true");
 await page.keyboard.press("Delete");await expect(panel(page).getByRole("tab")).toHaveCount(2);await expect(tab(page,"Stock")).toHaveCount(0);
 // Closed stays closed to the agent; the card in the message stays usable.
 await post(request,card(705,"inventory",{...front,title:"Stock"}));
 await expect(page.locator('[data-live-resource="inventory"]')).toBeVisible();await expect(panel(page).getByRole("tab")).toHaveCount(2);
 // After the reader writes again, a focus request is honoured.
 await page.getByRole("textbox").last().fill("Show me the returns");await page.getByRole("textbox").last().press("Enter");
 await expect(page.getByText("Show me the returns",{exact:true})).toBeVisible();
 await post(request,card(900,"returns",front,"Returns today"));
 await expect(tab(page,"Returns")).toHaveAttribute("aria-selected","true");await expect(panel(page).getByRole("tab")).toHaveCount(2);
 // Saved on the server, without card content.
 await expect.poll(async()=>(await saved(request))?.state.tabs.length).toBe(2);
 const state=await saved(request);expect(state.state.closed).toHaveLength(1);
 expect(JSON.stringify(state)).not.toContain("record_id");expect(JSON.stringify(state)).not.toContain("Dispatch");
 // Another device: no session copy. Tabs, the one in front and the closed one come back.
 await page.evaluate(()=>sessionStorage.clear());await page.reload();
 await expect(panel(page).getByRole("tab")).toHaveCount(2);await expect(tab(page,"Returns")).toHaveAttribute("aria-selected","true");
 await expect(tab(page,"Stock")).toHaveCount(0);
 // One click on the card in the message brings a closed view back.
 await page.locator('[data-live-resource="inventory"]').locator('xpath=ancestor::*[@data-card-reference]').getByRole("button",{name:"Keep visible",exact:true}).click();
 await expect(tab(page,"Stock")).toHaveAttribute("aria-selected","true");
 // Pinning protects a tab; the reader can still close it.
 await panel(page).getByRole("button",{name:"Pin tab",exact:true}).click();await expect(tab(page,"Stock")).toHaveAttribute("data-tab-pinned","true");
 await expect(panel(page).getByRole("button",{name:"Unpin tab",exact:true})).toBeVisible();
});

test("public chats keep requested views in their message unless the host allows them",async({page,request})=>{
 await request.post("/reset");await post(request,person(700),card(701,"dispatch",front));await fixtures(page);
 await page.setViewportSize({width:1440,height:1000});await page.goto("/__app-card-test");
 await expect(page.locator('[data-live-resource="dispatch"]')).toBeVisible();await expect(panel(page)).toHaveCount(0);
 await page.goto("/__app-card-test?agent_views=off");
 await expect(page.locator('[data-live-resource="dispatch"]')).toBeVisible();await expect(panel(page)).toHaveCount(0);
});

test("the install setting can turn agent-opened views off for operators",async({page,request})=>{
 await request.post("/reset");await request.post("/seed-display",{data:{agent_views:"off"}});await post(request,person(700),card(701,"dispatch",front));await fixtures(page);
 const conv=(id:string,title:string)=>({id,title,project_id:"project",lead_agent_id:41,kind:"direct",origin:"web",created_at:"",updated_at:""});
 await request.post("/seed-panel",{data:[conv(chat,"Support chat")]});
 await page.setViewportSize({width:1440,height:1000});await page.goto("/__app-card-test?surface=panel");await page.getByText("Support chat",{exact:true}).first().click();
 await expect(page.locator('[data-live-resource="dispatch"]')).toBeVisible();await expect(panel(page)).toHaveCount(0);
});

test("a small window never opens a view by itself; opened by hand it covers the surface",async({page,request})=>{
 await request.post("/reset");await post(request,person(700),card(701,"dispatch",front));await fixtures(page);
 await page.setViewportSize({width:390,height:844});await page.goto("/__app-card-test?agent_views=on");
 await expect(page.locator('[data-live-resource="dispatch"]')).toBeVisible();await expect(panel(page)).toHaveCount(0);
 await expect(page.getByRole("textbox").last()).toBeVisible(); // the composer is not covered
 await page.getByRole("button",{name:"Keep visible",exact:true}).click();
 await expect(panel(page)).toHaveAttribute("data-card-workspace","floating");await expect(panel(page).getByRole("tab")).toHaveCount(1);
 const box=await panel(page).boundingBox();expect(box!.width).toBeGreaterThanOrEqual(370);expect(box!.height).toBeGreaterThanOrEqual(820);
 await panel(page).getByRole("button",{name:"Return inline",exact:true}).click();await expect(panel(page)).toHaveCount(0);
 await expect(page.locator('[data-live-resource="dispatch"]')).toBeVisible();
});

test("a docked view folds the host's widget column and gives it back",async({page,request})=>{
 await request.post("/reset");await post(request,person(700));await fixtures(page);
 const conv=(id:string,title:string)=>({id,title,project_id:"project",lead_agent_id:41,kind:"direct",origin:"web",created_at:"",updated_at:""});
 await request.post("/seed-panel",{data:[conv(chat,"Support chat")]});
 await page.setViewportSize({width:1280,height:900});await page.goto("/__app-card-test?surface=panel&rail=1");await page.getByText("Support chat",{exact:true}).first().click();
 const rail=page.locator("[data-test-rail]");await expect(rail).toBeVisible();
 // The agent opens a view: no room for list, chat, column and view together.
 await post(request,card(701,"dispatch",{...front,title:"Dispatch board"}));
 await expect(tab(page,"Dispatch board")).toHaveAttribute("aria-selected","true");await expect(rail).toHaveCount(0);
 await expect(page.getByRole("textbox").last()).toBeVisible();
 // The column is one click away while folded.
 await page.getByRole("button",{name:"Conversation details",exact:true}).click();
 const drawer=page.locator('[data-context-drawer="views"]');await expect(drawer.locator("[data-test-rail]")).toBeVisible();
 await drawer.getByRole("button",{name:"Close",exact:true}).last().click();await expect(drawer).toHaveCount(0);
 // Closing the view gives the column back.
 await panel(page).getByRole("button",{name:"Close view: Dispatch board",exact:true}).click();
 await expect(panel(page)).toHaveCount(0);await expect(rail).toBeVisible();
 // On a wide screen both stay visible.
 await page.setViewportSize({width:1920,height:1000});
 await page.locator('[data-live-resource="dispatch"]').locator('xpath=ancestor::*[@data-card-reference]').getByRole("button",{name:"Keep visible",exact:true}).click();
 await expect(panel(page)).toHaveAttribute("data-card-workspace","side-panel");await expect(rail).toBeVisible();
});

test("tabs do not leak into another conversation",async({page,request})=>{
 await request.post("/reset");await post(request,person(700),card(701,"dispatch",front));await fixtures(page);
 const conv=(id:string,title:string)=>({id,title,project_id:"project",lead_agent_id:41,kind:"direct",origin:"web",created_at:"",updated_at:""});
 await request.post("/seed-panel",{data:[conv(chat,"Support chat"),conv("chat-other","Other chat")]});
 await page.route("**/api/apps/conversations/messages?*",route=>new URL(route.request().url()).searchParams.get("chat_id")==="chat-other"?route.fulfill({json:{messages:[],cursor:0,has_more:false,before:0}}):route.continue());
 await page.setViewportSize({width:1440,height:1000});await page.goto("/__app-card-test?surface=panel");await page.getByText("Support chat",{exact:true}).first().click();
 await expect(panel(page).getByRole("tab")).toHaveCount(1);
 await page.getByText("Other chat",{exact:true}).first().click();await expect(panel(page)).toHaveCount(0);
 await page.getByText("Support chat",{exact:true}).first().click();await expect(panel(page).locator('[data-live-resource="dispatch"]')).toBeVisible();
});

test("an older sidecar keeps the tabs for the browser session",async({page,request})=>{
 await request.post("/reset");await request.post("/seed-workspace",{data:{available:false}});await post(request,person(700),card(701,"dispatch",front));await fixtures(page);
 await page.setViewportSize({width:1440,height:1000});await page.goto("/__app-card-test?agent_views=on");
 await expect(panel(page).getByRole("tab")).toHaveCount(1);
 await page.reload();await expect(panel(page).getByRole("tab")).toHaveCount(1);
 expect(await saved(request)).toBeUndefined();
});
