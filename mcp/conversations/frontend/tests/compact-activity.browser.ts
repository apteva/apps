import { expect,test } from "@playwright/test";

// Compact activity: a reply's work shows as one bubble with the current tool's
// icon and dots, then a "Show steps" link under the reply.
for (const host of ["dashboard","external"]) {
 test(`${host}: compact activity folds the work into one bubble and a steps link`,async({page,request})=>{
  await request.post("/reset");
  await request.post("/seed-display",{data:{activity:{display:"compact",after_reply:"steps"}}});
  await page.goto(`/?host=${host}`);
  await expect(page.getByTitle("Live")).toBeVisible();
  const chat=host==="dashboard"?"chat-operator":"chat-visitor-a";
  const t0=Date.now()-60_000;
  const at=(ms:number)=>new Date(t0+ms).toISOString();
  await request.post("/append-message",{data:{id:10,conversation_id:chat,role:"user",content:"What's in the news today?",components:[],created_at:at(0)}});
  const progress=(phase:string,revision:number)=>({chat_id:chat,agent_id:41,thread_id:chat,call_id:"",text:"",done:false,response_progress:{run_id:"run-news",revision,after_message_id:10,started_at:at(0),phase}});
  await request.post("/emit",{data:progress("thinking",1)});
  const bubble=page.locator("[data-compact-activity]");
  await expect(bubble).toHaveCount(1);
  await expect(page.getByText("Thinking…")).toHaveCount(0);
  const tool=(i:number,status:string)=>({id:800+i,chat_id:chat,agent_id:41,thread_id:chat,call_id:`news-${i}`,name:i?"web_search":"news_top_stories",
   reason:i?"Searching European headlines":"Reading top stories",status,started_at:at(1000+i*1000),ended_at:status==="running"?"":at(1500+i*1000),revision:status==="running"?1:2});
  await request.post("/emit",{data:{chat_id:chat,tool_activity:tool(0,"running")}});
  await expect(bubble).toHaveCount(1);
  await expect(bubble.locator(".chat-tool-icon")).toHaveCount(1);
  await expect(page.locator(".chat-tool-activity")).toHaveCount(0);
  await expect(page.getByText("Reading top stories")).toHaveCount(0);
  // Tapping the bubble shows the steps the detailed view would show.
  await bubble.getByRole("button").click();
  await expect(page.locator(".chat-compact-steps .chat-tool-activity")).toHaveCount(1);
  await expect(page.locator(".chat-compact-steps")).toContainText("Reading top stories");
  await bubble.getByRole("button").click();
  await expect(page.locator(".chat-compact-steps")).toHaveCount(0);
  await request.post("/emit",{data:{chat_id:chat,tool_activity:tool(0,"completed")}});
  await request.post("/emit",{data:progress("continuing",2)});
  await request.post("/emit",{data:{chat_id:chat,tool_activity:tool(1,"running")}});
  await expect(bubble).toHaveCount(1);
  await request.post("/emit",{data:{chat_id:chat,tool_activity:tool(1,"completed")}});
  await request.post("/emit",{data:progress("idle",3)});
  await request.post("/append-message",{data:{id:11,conversation_id:chat,role:"agent",agent_id:41,phase:"final",content:"Top stories today: the energy package passed.",components:[],created_at:at(4000)}});
  await expect(page.getByText("Top stories today: the energy package passed.")).toBeVisible();
  await expect(bubble).toHaveCount(0);
  const link=page.locator("[data-compact-steps]");
  await expect(link).toHaveText("Show 2 steps");
  await link.click();
  await expect(link).toHaveText("Hide steps");
  await expect(page.locator(".chat-compact-steps")).toContainText("Searching European headlines");
 });
}

test("dashboard: the Display menu and the chat's details choose the activity display",async({page,request})=>{
 // The Display menu belongs to the Conversations page, not to the chat widget.
 await request.post("/reset");
 const chat="chat-operator";
 await request.post("/seed-panel",{data:[{id:chat,title:"Support chat",project_id:"project",lead_agent_id:41,kind:"direct",origin:"web",created_at:"",updated_at:""}]});
 await page.setViewportSize({width:1280,height:900});
 await page.goto("/?host=dashboard&surface=panel");await page.getByText("Support chat",{exact:true}).first().click();
 await expect(page.getByTitle("Live")).toBeVisible();
 const at=(ms:number)=>new Date(Date.now()-60_000+ms).toISOString();
 await request.post("/append-message",{data:{id:10,conversation_id:chat,role:"user",content:"Check the news",components:[],created_at:at(0)}});
 await request.post("/emit",{data:{chat_id:chat,tool_activity:{id:900,chat_id:chat,agent_id:41,thread_id:chat,call_id:"n",name:"web_search",reason:"Searching the news",status:"running",started_at:at(500),ended_at:"",revision:1}}});
 await expect(page.locator(".chat-tool-activity")).toHaveCount(1);
 await expect(page.locator("[data-compact-activity]")).toHaveCount(0);
 await page.getByText("Display",{exact:true}).click();
 await page.getByLabel("Agent activity").selectOption("compact");
 await expect(page.locator("[data-compact-activity]")).toHaveCount(1);
 await expect(page.locator(".chat-tool-activity")).toHaveCount(0);
 await page.getByLabel("Agent activity").selectOption("default");
 await expect(page.locator(".chat-tool-activity")).toHaveCount(1);
});
