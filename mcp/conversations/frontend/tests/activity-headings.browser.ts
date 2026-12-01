import { expect,test } from "@playwright/test";

// An agent's activity heading names a run of its calls ("Rescheduling 5 todos")
// in place of one call's reason, then shows the outcome it wrote.
for (const host of ["dashboard","external"]) {
 test(`${host}: an activity heading names its calls and closes with the result`,async({page,request})=>{
  await request.post("/reset");await page.goto(`/?host=${host}`);
  await expect(page.getByTitle("Live")).toBeVisible();
  const chat=host==="dashboard"?"chat-operator":"chat-visitor-a";
  const t0=Date.now()-60_000;
  const at=(ms:number)=>new Date(t0+ms).toISOString();
  const heading={id:7,chat_id:chat,agent_id:41,thread_id:chat,call_id:"act-call",request_id:"req-1",title:"Rescheduling 5 todos to 2 dates",result:"",status:"running",started_at:at(0),ended_at:"",revision:1};
  await request.post("/emit",{data:{chat_id:chat,activity_heading:heading}});
  const subjects=["Pay rent","Call the bank","Book dentist","Renew passport","Send invoice"];
  const tool=(i:number,status:string)=>({id:700+i,chat_id:chat,agent_id:41,thread_id:chat,call_id:`todo-${i}`,request_id:"req-1",
   name:"todo_update",reason:i<3?"Moving to today":"Moving to Dec 7",status,started_at:at(10+i),ended_at:status==="running"?"":at(500+i),
   ...(status==="running"?{}:{subject:subjects[i]}),revision:status==="running"?1:2});
  for (let i=0;i<5;i++) await request.post("/emit",{data:{chat_id:chat,tool_activity:tool(i,"running")}});
  const rows=page.locator(".chat-tool-activity");
  await expect(rows).toHaveCount(1);
  const row=rows.first();
  await expect(row.locator(".chat-tool-copy").first()).toHaveText("Rescheduling 5 todos to 2 dates");
  // The heading replaces "+4": it already says what the run is.
  await expect(row.getByText("+4",{exact:true})).toHaveCount(0);
  await expect(row.locator("[data-heading-status]")).toHaveText("5 running");
  for (let i=0;i<5;i++) await request.post("/emit",{data:{chat_id:chat,tool_activity:tool(i,"completed")}});
  await expect(row.locator("[data-heading-status]")).toHaveText("5 done");
  await request.post("/emit",{data:{chat_id:chat,activity_heading:{...heading,status:"done",result:"Rescheduled 5 todos: 3 today, 2 Dec 7",ended_at:at(600),revision:2}}});
  await expect(row.locator(".chat-tool-copy").first()).toHaveText("Rescheduled 5 todos: 3 today, 2 Dec 7");
  // Expanded, three calls with one reason fold into a counted row; two stay as rows.
  await row.getByRole("button").first().click();
  const group=row.locator("[data-reason-group]");
  await expect(group).toHaveCount(1);
  await expect(group.locator("[data-reason-count]")).toHaveText("3");
  await expect(row.getByText("Moving to Dec 7 · Renew passport")).toBeVisible();
  await group.getByRole("button").click();
  await expect(group.locator("[data-tool-subject]")).toHaveText(["Pay rent","Call the bank","Book dentist"]);
  await page.screenshot({path:test.info().outputPath("activity-heading-expanded.png")});
  // A later call in the same round, outside the closed heading, joins its row:
  // one round of calls is one row.
  const later={...tool(5,"running"),id:799,call_id:"later",request_id:"req-2",name:"tasks_list",reason:"Checking tasks",started_at:at(5000)};
  await request.post("/emit",{data:{chat_id:chat,tool_activity:later}});
  await expect(row.locator("[data-heading-status]")).toHaveText("1 running");
  await expect(rows).toHaveCount(1);
  await request.post("/emit",{data:{chat_id:chat,tool_activity:{...later,status:"completed",ended_at:at(5100),revision:2}}});
  await expect(row.locator("[data-heading-status]")).toHaveText("6 done");
  await expect(row.locator(".chat-tool-copy").first()).toHaveText("Rescheduled 5 todos: 3 today, 2 Dec 7");
  // The heading comes back from history.
  await page.reload();
  await expect(rows).toHaveCount(1);
  await expect(rows.first().locator(".chat-tool-copy").first()).toHaveText("Rescheduled 5 todos: 3 today, 2 Dec 7");
  await expect(rows.first().locator("[data-heading-status]")).toHaveText("6 done");
 });
}

// Local 0.40.1: "Created 8 todos…" opened to a second row "Creating todo 8"
// that repeated it, with the todos indented under that. The run opens to one
// row per call saying what it did to which item, and the count stays apart
// from the result. Older Core reasons name only the kind ("Creating todo");
// newer ones name the item, which then is not repeated.
const titles=["Buy milk","Call the bank","Renew passport","Book dentist"];
for (const style of [
 {name:"a kind",reason:(_:string)=>"Creating todo",rows:titles.map((title)=>`Creating todo · ${title}`)},
 {name:"the item",reason:(title:string)=>`Creating todo ${title}`,rows:titles.map((title)=>`Creating todo ${title}`)},
]) test(`a heading over calls whose reasons name ${style.name} opens to what each call did`,async({page,request})=>{
 await request.post("/reset");await page.goto("/?host=dashboard");
 await expect(page.getByTitle("Live")).toBeVisible();
 const chat="chat-operator";
 const t0=Date.now()-60_000;
 const at=(ms:number)=>new Date(t0+ms).toISOString();
 await request.post("/emit",{data:{chat_id:chat,activity_heading:{id:9,chat_id:chat,agent_id:41,thread_id:chat,call_id:"act-create",request_id:"req-c",
  title:"Creating 4 todos in the Test list",result:"Created 4 todos in the Test list: 2 due Dec 1, 2 due Dec 2",status:"done",started_at:at(0),ended_at:at(900),revision:2}}});
 for (let i=0;i<4;i++) await request.post("/emit",{data:{chat_id:chat,tool_activity:{id:900+i,chat_id:chat,agent_id:41,thread_id:chat,call_id:`create-${i}`,request_id:"req-c",
  name:"todo_todos_create",reason:style.reason(titles[i]!),status:"completed",started_at:at(10+i),ended_at:at(500+i),subject:titles[i],revision:2}}});
 const row=page.locator(".chat-tool-activity").first();
 await expect(row.locator(".chat-tool-copy").first()).toHaveText("Created 4 todos in the Test list: 2 due Dec 1, 2 due Dec 2");
 const summary=row.getByRole("button").first();
 const status=row.locator("[data-heading-status]");
 await expect(status).toHaveText("4 done");
 const [box,statusBox,copyBox]=await Promise.all([summary.boundingBox(),status.boundingBox(),row.locator(".chat-tool-copy").first().boundingBox()]);
 expect(statusBox!.x).toBeGreaterThan(copyBox!.x+copyBox!.width);
 expect(box!.x+box!.width-(statusBox!.x+statusBox!.width)).toBeLessThan(48);
 await summary.click();
 await expect(row.locator("[data-reason-group]")).toHaveCount(0);
 await expect(row.locator(".chat-tool-copy").filter({hasNotText:"Created 4 todos"})).toHaveText(style.rows);
 await page.screenshot({path:test.info().outputPath(`activity-heading-reasons-${style.name.replace(" ","-")}.png`)});
});

// Local 0.40.3: "Creating Reason check list" stood as its own row above the
// heading over the todos it then created. One round of calls is one row.
test("a call before the heading shares the heading's row",async({page,request})=>{
 await request.post("/reset");await page.goto("/?host=dashboard");
 await expect(page.getByTitle("Live")).toBeVisible();
 const chat="chat-operator";
 const t0=Date.now()-60_000;
 const at=(ms:number)=>new Date(t0+ms).toISOString();
 const base={chat_id:chat,agent_id:41,thread_id:chat,status:"completed",revision:2};
 await request.post("/emit",{data:{chat_id:chat,tool_activity:{...base,id:950,call_id:"list",request_id:"req-l",name:"todo_lists_create",reason:"Creating Reason check list",started_at:at(0),ended_at:at(200)}}});
 await request.post("/emit",{data:{chat_id:chat,activity_heading:{id:11,chat_id:chat,agent_id:41,thread_id:chat,call_id:"act-rc",request_id:"req-t",
  title:"Creating 5 todos in the Reason check list",result:"Created 5 todos in the Reason check list",status:"done",started_at:at(1000),ended_at:at(1900),revision:2}}});
 const titles=["Renew car insurance","Call the plumber","Update LinkedIn profile","Pay rent","Book dentist"];
 for (let i=0;i<5;i++) await request.post("/emit",{data:{chat_id:chat,tool_activity:{...base,id:960+i,call_id:`rc-${i}`,request_id:"req-t",name:"todo_todos_create",reason:`Adding ${titles[i]}`,subject:titles[i],started_at:at(1010+i),ended_at:at(1500+i)}}});
 const rows=page.locator(".chat-tool-activity");
 await expect(rows.first().locator("[data-heading-status]")).toHaveText("6 done");
 await expect(rows).toHaveCount(1);
 await expect(rows.first().locator(".chat-tool-copy").first()).toHaveText("Created 5 todos in the Reason check list");
 await rows.first().getByRole("button").first().click();
 await expect(rows.first().locator(".chat-tool-copy").filter({hasNotText:"Created 5 todos"})).toHaveText(["Creating Reason check list",...titles.map((title)=>`Adding ${title}`)]);
 await page.screenshot({path:test.info().outputPath("activity-heading-one-round.png")});
});

test("a heading the model is still writing names the calls it is writing",async({page,request})=>{
 await request.post("/reset");await page.goto("/?host=dashboard");
 await expect(page.getByTitle("Live")).toBeVisible();
 const chat="chat-operator";
 const start=new Date(Date.now()-1000).toISOString();
 const frame={chat_id:chat,agent_id:41,thread_id:chat,call_id:"",text:"",done:false};
 const progress={run_id:"response-heading",revision:1,after_message_id:0,started_at:start,activity_title:"Archiving 3 finished tasks",activity_call_id:"act-live"};
 const ready=(id:string)=>({call_id:id,tool_name:"tasks_archive",reason:"Archiving task",arg_bytes:40,started_at:start,ready_at:new Date().toISOString()});
 await request.post("/emit",{data:{...frame,response_progress:{...progress,phase:"preparing_tool",revision:2,tool_name:"tasks_archive",call_id:"c-3",tool_reason:"Archiving task",ready_tools:[ready("c-1"),ready("c-2")]}}});
 const rows=page.locator(".chat-tool-activity");
 await expect(rows).toHaveCount(1);
 await expect(rows.first().locator(".chat-tool-copy").first()).toHaveText("Archiving 3 finished tasks");
 await expect(rows.first().locator("[data-heading-status]")).toHaveText("1 writing · 2 ready");
 await page.screenshot({path:test.info().outputPath("activity-heading-live.png")});
});

// Prod 2026-12-01: Codex wrote a heading, then spent 29 s on calls it sends
// only when the response ends. The heading stands alone, with a timer, until
// its calls arrive and take it over.
test("an open heading shows before its calls arrive",async({page,request})=>{
 await request.post("/reset");await page.goto("/?host=dashboard");
 await expect(page.getByTitle("Live")).toBeVisible();
 const chat="chat-operator";
 const t0=Date.now()-20_000;
 const at=(ms:number)=>new Date(t0+ms).toISOString();
 const frame={chat_id:chat,agent_id:41,thread_id:chat,call_id:"",text:"",done:false};
 await request.post("/emit",{data:{...frame,response_progress:{run_id:"response-close",revision:1,after_message_id:0,started_at:at(0),phase:"thinking"}}});
 const heading={id:21,chat_id:chat,agent_id:41,thread_id:chat,call_id:"act-close",request_id:"req-close",title:"Closing 33 approved CRM email threads",result:"",status:"running",started_at:at(4000),ended_at:"",revision:1};
 await request.post("/emit",{data:{chat_id:chat,activity_heading:heading}});
 const open=page.locator("[data-open-heading]");
 await expect(open).toHaveCount(1);
 await expect(open.locator(".chat-tool-copy")).toHaveText("Closing 33 approved CRM email threads");
 await expect(open).toContainText(/1\d\.\ds/);
 // The heading row is the wait: no second Thinking row under it.
 await expect(page.getByText("Thinking…",{exact:true})).toHaveCount(0);
 await page.screenshot({path:test.info().outputPath("activity-heading-open.png")});
 for (let i=0;i<3;i++) await request.post("/emit",{data:{chat_id:chat,tool_activity:{id:2100+i,chat_id:chat,agent_id:41,thread_id:chat,call_id:`close-${i}`,request_id:"req-close",
  name:"crm_contacts_set_conversation_status",reason:"Closing thread",status:"completed",started_at:at(18_000+i),ended_at:at(18_100+i),revision:2}}});
 await expect(open).toHaveCount(0);
 const rows=page.locator(".chat-tool-activity");
 await expect(rows).toHaveCount(1);
 await expect(rows.first().locator(".chat-tool-copy").first()).toHaveText(/Closing 33 approved CRM email threads|Thinking/);
 await expect(rows.first().locator("[data-heading-status]")).toHaveText("3 done");
});

test("an open heading without a running response shows nothing",async({page,request})=>{
 await request.post("/reset");await page.goto("/?host=dashboard");
 await expect(page.getByTitle("Live")).toBeVisible();
 const chat="chat-operator";
 await request.post("/emit",{data:{chat_id:chat,activity_heading:{id:22,chat_id:chat,agent_id:41,thread_id:chat,call_id:"act-left",request_id:"req-left",
  title:"Checking the inbox",result:"",status:"running",started_at:new Date(Date.now()-5000).toISOString(),ended_at:"",revision:1}}});
 await expect(page.locator(".chat-tool-activity")).toHaveCount(0);
 await expect(page.locator("[data-open-heading]")).toHaveCount(0);
});
