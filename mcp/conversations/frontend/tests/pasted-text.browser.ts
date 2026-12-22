import {expect,test,type Page} from "@playwright/test";

const log=(lines:number)=>Array.from({length:lines},(_,i)=>`line ${i+1} of the server log: request handled in ${(i*7)%90} ms`).join("\n");
/** A real paste event with our own data; the computer's clipboard is not touched. */
const paste=(page:Page,text:string,keys?:{shift:boolean})=>page.locator(".chat-composer-input").evaluate((input:HTMLTextAreaElement,{text,keys})=>{
 input.focus();
 if(keys)input.dispatchEvent(new KeyboardEvent("keydown",{key:keys.shift?"V":"v",code:"KeyV",metaKey:true,shiftKey:keys.shift,bubbles:true,cancelable:true}));
 const data=new DataTransfer();data.setData("text/plain",text);
 // true: the page left the paste to the browser, which would put it in the input.
 return input.dispatchEvent(new ClipboardEvent("paste",{clipboardData:data,bubbles:true,cancelable:true}));
},{text,keys});
const open=async(page:Page,host:string,width=1280,query="")=>{await page.setViewportSize({width,height:900});await page.goto(`/?host=${host}&theme=terminal${query}`);await expect(page.locator(".chat-composer-input")).toBeVisible();};
const cards=(page:Page)=>page.locator(".chat-attachment-tray .chat-paste-card");
const sentCards=(page:Page)=>page.locator(".chat-transcript .chat-paste-card");
const posts=async(page:Page,path="/messages")=>(await (await page.request.get("/requests")).json()).filter((call:any)=>call.method==="POST"&&call.path.endsWith(path));
const shot=(page:Page,name:string)=>process.env.PASTE_SHOTS?page.screenshot({path:`${process.env.PASTE_SHOTS}/${name}.png`}):undefined;

test.beforeEach(async({request,page})=>{
 await request.post("/reset");await request.post("/seed",{data:{}});
 await page.addInitScript(()=>{const w=window as any;w.copied=[];Object.defineProperty(navigator,"clipboard",{configurable:true,value:{writeText:async(text:string)=>{w.copied.push(text)}}});});
});

for(const host of ["dashboard","external","package"])for(const width of [1280,390])test(`${host} ${width}: a long paste is one block, before and after sending`,async({page})=>{
 await open(page,host,width);const text=log(600),input=page.locator(".chat-composer-input");
 expect(await paste(page,text,{shift:false})).toBe(false);
 await expect(cards(page)).toHaveCount(1);await expect(cards(page)).toContainText("Pasted text");await expect(cards(page)).toContainText("600 lines");await expect(input).toHaveValue("");
 const card=(await cards(page).boundingBox())!,entry=(await input.boundingBox())!,box=(await page.locator(".chat-composer-box").boundingBox())!;
 expect(card.width).toBeLessThanOrEqual(220);expect(card.height).toBeLessThanOrEqual(100);expect(card.y+card.height).toBeLessThanOrEqual(entry.y);
 expect(card.x).toBeGreaterThan(box.x);expect(card.x+card.width).toBeLessThan(box.x+box.width);
 await input.fill("What was the slowest request?");await shot(page,`composer-${host}-${width}`);
 // Read it before sending; the dialog's own paste must not add a block.
 await cards(page).getByRole("button",{name:"Open pasted text, 600 lines"}).click();
 const dialog=page.getByRole("dialog",{name:"Pasted text"});
 await expect(dialog).toContainText("line 600 of the server log");await expect(dialog).toContainText(/600 lines · \d+ KB/);
 await dialog.locator("pre").evaluate((el,text)=>{const data=new DataTransfer();data.setData("text/plain",text);el.dispatchEvent(new ClipboardEvent("paste",{clipboardData:data,bubbles:true,cancelable:true}))},text);
 const size=(await dialog.boundingBox())!;expect(size.x).toBeGreaterThanOrEqual(0);expect(size.x+size.width).toBeLessThanOrEqual(width);expect(size.height).toBeLessThanOrEqual(900);
 await shot(page,`dialog-${host}-${width}`);
 await page.keyboard.press("Escape");await expect(dialog).toHaveCount(0);await expect(cards(page)).toHaveCount(1);
 await input.press("Enter");
 await expect(sentCards(page)).toHaveCount(1);await expect(cards(page)).toHaveCount(0);await expect(input).toHaveValue("");
 const [call]=await posts(page);expect(call.body.content).toBe("What was the slowest request?");expect(call.body.attachments).toHaveLength(1);
 const [upload]=await posts(page,"/attachments");expect(upload).toBeTruthy();
 // The sent message is short, right-aligned, with the block above the words.
 const sent=(await sentCards(page).boundingBox())!,bubble=(await page.locator(".chat-message-user-bubble").last().boundingBox())!;
 expect(sent.y+sent.height).toBeLessThanOrEqual(bubble.y);expect(Math.abs(sent.x+sent.width-(bubble.x+bubble.width))).toBeLessThanOrEqual(2);
 await shot(page,`sent-${host}-${width}`);
 await sentCards(page).getByRole("button").click();await expect(dialog).toContainText("line 600 of the server log");
 await expect(dialog.getByRole("button",{name:"Move to message"})).toHaveCount(0);
 await dialog.getByRole("button",{name:"Copy"}).click();await expect(dialog.getByRole("button",{name:"Copied"})).toBeVisible();
 expect(await page.evaluate(()=>(window as any).copied)).toEqual([text]);
 const download=page.waitForEvent("download");await dialog.getByRole("button",{name:"Download"}).click();
 const file=await download;expect(file.suggestedFilename()).toBe("Pasted text.txt");
 const stream=await file.createReadStream();const parts:Buffer[]=[];for await(const part of stream)parts.push(part as Buffer);expect(Buffer.concat(parts).toString()).toBe(text);
 await dialog.getByRole("button",{name:"Close"}).click();await expect(dialog).toHaveCount(0);
 await page.reload();await expect(sentCards(page)).toHaveCount(1);
});

test("short pastes and paste as plain text go into the input",async({page})=>{
 await open(page,"dashboard");
 for(const text of ["hello",Array(30).fill("x").join("\n"),"a".repeat(2000)])expect(await paste(page,text,{shift:false})).toBe(true);
 expect(await paste(page,log(600),{shift:true})).toBe(true);
 await expect(cards(page)).toHaveCount(0);
 // The keys only cover the paste they were pressed for.
 expect(await paste(page,log(600))).toBe(false);await expect(cards(page)).toHaveCount(1);
});

test("several blocks: remove one, move one back to the message, keep them across a reload",async({page})=>{
 await open(page,"dashboard");const input=page.locator(".chat-composer-input");
 await paste(page,log(40));await paste(page,log(50));await paste(page,log(60));await expect(cards(page)).toHaveCount(3);
 await cards(page).nth(1).getByRole("button",{name:"Remove pasted text"}).click();await expect(cards(page)).toHaveCount(2);
 await input.fill("Compare these");await expect.poll(()=>page.evaluate(()=>Object.keys(sessionStorage).filter(k=>k.endsWith(":attachments")).flatMap(k=>JSON.parse(sessionStorage.getItem(k)!)).length)).toBe(2);
 await page.reload();await expect(cards(page)).toHaveCount(2);await expect(input).toHaveValue("Compare these");await expect(cards(page).last()).toContainText("60 lines");
 await cards(page).last().getByRole("button",{name:"Open pasted text, 60 lines"}).click();
 await page.getByRole("dialog").getByRole("button",{name:"Move to message"}).click();
 await expect(cards(page)).toHaveCount(1);await expect(input).toHaveValue(`Compare these\n\n${log(60)}`);await expect(input).toBeFocused();
 await input.fill("");await input.press("Enter");
 // A block can be the whole message.
 await expect(sentCards(page)).toHaveCount(1);await expect(sentCards(page)).toContainText("40 lines");
 const [call]=await posts(page);expect(call.body.content).toBe("");
});

test("text over the limit is not taken; it can go as a file instead",async({page})=>{
 await open(page,"dashboard");
 await paste(page,"a".repeat(200*1024));await expect(cards(page)).toHaveCount(1);await expect(cards(page)).toContainText("1 line");
 expect(await paste(page,"b".repeat(100*1024))).toBe(false);
 const notice=page.locator(".chat-paste-oversize");await expect(notice).toContainText("300 KB, the limit is 256 KB");await expect(cards(page)).toHaveCount(1);await shot(page,"oversize");
 await notice.getByRole("button",{name:"Attach it as a file"}).click();
 await expect(notice).toHaveCount(0);await expect(page.locator(".chat-attachment-chip")).toContainText("Pasted text.txt");await expect(cards(page)).toHaveCount(1);
 await paste(page,"c".repeat(100*1024));await notice.getByRole("button",{name:"Cancel"}).click();await expect(notice).toHaveCount(0);
 // Typed text counts too: refused here, before anything is sent.
 await page.locator(".chat-composer-input").fill("d".repeat(60*1024));await page.locator(".chat-composer-input").press("Enter");
 await expect(page.getByText("This message is too long (260 KB, the limit is 256 KB)")).toBeVisible();expect(await posts(page)).toHaveLength(0);
});

test("turned off by the install or the host, a long paste goes into the input",async({page,request})=>{
 await request.post("/seed-display",{data:{pasted_text:false}});const settled=page.waitForResponse(r=>r.url().includes("/display-settings"));
 await open(page,"dashboard");await settled;await expect.poll(()=>paste(page,log(600))).toBe(true);
 await request.post("/seed-display",{data:{}});await page.addInitScript(()=>{(window as any).COMPOSER_OPTIONS={pastedText:false}});
 await open(page,"external");expect(await paste(page,log(600))).toBe(true);
});

test("a host without file uploads still folds pasted text",async({page})=>{
 await page.addInitScript(()=>{(window as any).COMPOSER_OPTIONS={files:false,screenshot:false,accept:"image/*"}});
 await open(page,"external");await paste(page,log(600));await expect(cards(page)).toContainText("600 lines");
 await paste(page,"b".repeat(300*1024));await expect(page.locator(".chat-paste-oversize")).toBeVisible();await expect(page.getByRole("button",{name:"Attach it as a file"})).toHaveCount(0);
});

test("a block that cannot be stored is never lost",async({page,request})=>{
 await open(page,"dashboard");const input=page.locator(".chat-composer-input"),text=log(60);
 // A passing fault keeps the block, with a retry; the message waits for it.
 await request.post("/fail-next",{data:{method:"POST",path:"/attachments",status:502,body:"bad gateway"}});
 await paste(page,text);await expect(cards(page).getByRole("button",{name:"Retry upload"})).toBeVisible();await expect(page.getByRole("button",{name:"Send",exact:true})).toBeDisabled();
 await cards(page).getByRole("button",{name:"Retry upload"}).click();await expect(cards(page).getByRole("button",{name:"Retry upload"})).toHaveCount(0);await expect(page.getByRole("button",{name:"Send",exact:true})).toBeEnabled();
 await cards(page).getByRole("button",{name:"Remove pasted text"}).click();
 // Refused for good, or stored by an older app whose agents could not read it.
 await request.post("/fail-next",{data:{method:"POST",path:"/attachments",status:403,body:"pasted text blocks are turned off"}});
 await paste(page,text);await expect(input).toHaveValue(text);await expect(cards(page)).toHaveCount(0);
 await input.fill("");await request.post("/seed-old-uploads");
 await paste(page,text);await expect(input).toHaveValue(text);await expect(cards(page)).toHaveCount(0);
});

test("a refused message does not block the chat",async({page,request})=>{
 await open(page,"dashboard");const input=page.locator(".chat-composer-input");
 await request.post("/fail-next",{data:{method:"POST",path:"/messages",status:409,body:"conversation is archived or unavailable"}});
 await input.fill("first try");await input.press("Enter");await expect(page.getByText("Message not sent: conversation is archived or unavailable")).toBeVisible();
 await page.reload();await expect(input).toHaveValue("first try");await input.fill("second try");await input.press("Enter");
 await expect(page.locator(".chat-message-user-bubble").last()).toHaveText("second try");
 const sent=(await posts(page)).map((call:any)=>call.body.content);expect(sent).toEqual(["first try","second try"]);
});

for(const width of [1280,390])test(`${width}: long typed messages fold, and open in place`,async({page,request})=>{
 const row=(id:number,content:string)=>({id,conversation_id:"chat-operator",role:"user",content,components:[],created_at:`2026-12-22T10:00:${id}Z`});
 await request.post("/append-message",{data:row(31,log(600))});await request.post("/append-message",{data:row(32,Array(14).fill("a short line").join("\n"))});
 await request.post("/append-message",{data:row(33,"word ".repeat(width===390?240:120).trim())});await request.post("/append-message",{data:{...row(34,"Noted."),role:"agent",agent_id:41}});
 await open(page,"dashboard",width);
 const bubbles=page.locator(".chat-message-user-bubble"),long=bubbles.filter({hasText:"line 1 of the server log"});
 const height=async()=>(await long.boundingBox())!.height;
 await expect(long.getByRole("button",{name:"Show more"})).toBeVisible();expect(await height()).toBeLessThan(340);
 // Fourteen lines are shown whole. Text without line breaks is measured, so it folds only where it really is long.
 await expect(bubbles.filter({hasText:"a short line"}).getByRole("button")).toHaveCount(0);
 await expect(bubbles.filter({hasText:"word word"}).getByRole("button",{name:"Show more"})).toHaveCount(width===390?1:0);
 await shot(page,`folded-${width}`);
 await long.getByRole("button",{name:"Show more"}).click();const less=long.getByRole("button",{name:"Show less"});await expect(less).toHaveAttribute("aria-expanded","true");expect(await height()).toBeGreaterThan(9000);
 await less.scrollIntoViewIfNeeded();const before=(await less.boundingBox())!.y;await less.click();
 const more=long.getByRole("button",{name:"Show more"});await expect(more).toBeVisible();expect(await height()).toBeLessThan(340);
 // Folding leaves the button where it was pressed (or as near as the shorter chat allows).
 const after=(await more.boundingBox())!.y;expect(after).toBeGreaterThanOrEqual(0);expect(after).toBeLessThan(900);if(width===1280)expect(Math.abs(after-before)).toBeLessThan(450);
});

test("a queued paste is named by what it is",async({page,request})=>{
 await request.post("/append-message",{data:{id:31,conversation_id:"chat-operator",role:"user",content:"",components:[],queue_behavior:"queue",queue_state:"queued",queue_position:1,created_at:"2026-12-22T10:00:00Z",attachments:[{id:"att-1",type:"file",name:"Pasted text.txt",mime_type:"text/plain",size:900,pasted:true,lines:42,preview:"line 1"}]}});
 await open(page,"dashboard");await expect(page.getByRole("region",{name:"Queued messages"})).toContainText("Pasted text (42 lines)");
});

test("the block follows the reader's language",async({page})=>{
 await open(page,"dashboard",1280,"&locale=fr");await paste(page,log(600));
 await expect(cards(page)).toContainText("Texte collé");await expect(cards(page)).toContainText("600 lignes");await expect(cards(page).getByRole("button",{name:"Ouvrir le texte collé, 600 lignes"})).toBeVisible();
});

for(const width of [1280,320])test(`${width}: the block fits a one-row composer`,async({page})=>{
 await page.addInitScript(()=>{(window as any).COMPOSER_OPTIONS={layout:"single-line"}});await open(page,"external",width);
 await paste(page,log(600));await paste(page,log(40));await expect(cards(page)).toHaveCount(2);await shot(page,`single-line-${width}`);
 const box=(await page.locator(".chat-composer-box").boundingBox())!,input=(await page.locator(".chat-composer-input").boundingBox())!,send=(await page.getByRole("button",{name:"Send",exact:true}).boundingBox())!;
 for(const card of await cards(page).all()){const b=(await card.boundingBox())!;expect(b.x).toBeGreaterThanOrEqual(box.x);expect(b.x+b.width).toBeLessThanOrEqual(box.x+box.width);expect(b.y+b.height).toBeLessThanOrEqual(input.y);}
 // Input and send button stay on one row under the blocks.
 expect(Math.abs((input.y+input.height/2)-(send.y+send.height/2))).toBeLessThan(8);
});

test("a light host: the block, the viewer and their text take its colours",async({page})=>{
 await open(page,"external",1280);await page.goto("/?host=external&theme=clean");await expect(page.locator(".chat-composer-input")).toBeVisible();
 // Text against what is painted behind it, as WCAG measures it.
 const contrast=(selector:string)=>page.locator(selector).first().evaluate(el=>{
  const canvas=document.createElement("canvas").getContext("2d",{willReadFrequently:true})!;
  const rgba=(color:string)=>{canvas.clearRect(0,0,1,1);canvas.fillStyle=color;canvas.fillRect(0,0,1,1);return [...canvas.getImageData(0,0,1,1).data]};
  const light=([r,g,b]:number[])=>[r,g,b].map(v=>v/255).map(v=>v<=.04045?v/12.92:((v+.055)/1.055)**2.4).reduce((sum,v,i)=>sum+v*[.2126,.7152,.0722][i],0);
  let behind:Element|null=el;while(behind&&rgba(getComputedStyle(behind).backgroundColor)[3]<255)behind=behind.parentElement;
  const [a,b]=[light(rgba(getComputedStyle(el).color)),light(behind?rgba(getComputedStyle(behind).backgroundColor):[255,255,255])];
  return {ratio:(Math.max(a,b)+.05)/(Math.min(a,b)+.05),behind:b};
 });
 const readable=async(selector:string)=>{const {ratio,behind}=await contrast(selector);expect(behind,`${selector} is on a light surface`).toBeGreaterThan(.7);expect(ratio,`${selector} contrast`).toBeGreaterThanOrEqual(4.5)};
 await paste(page,log(600));await expect(cards(page)).toHaveCount(1);await shot(page,"light-composer");
 for(const part of [".chat-paste-preview",".chat-paste-label",".chat-paste-label small"])await readable(`.chat-attachment-tray ${part}`);
 await page.locator(".chat-attachment-tray .chat-paste-open").click();await expect(page.locator(".chat-paste-dialog pre")).toContainText("600");await shot(page,"light-viewer");
 for(const part of ["header","header small","pre","footer button"])await readable(`.chat-paste-dialog ${part}`);
});
