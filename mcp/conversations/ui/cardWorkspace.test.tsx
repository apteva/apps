import "./testDom";
import {afterEach, beforeEach, expect, test} from "bun:test";
import {Window} from "happy-dom";
import {act, useMemo} from "react";
import {createRoot, type Root} from "react-dom/client";
import {AptevaClient} from "@apteva/web-sdk";
import {conversationsExtension} from "../frontend/src/client";
import {ConversationsProvider} from "../frontend/src/context";
import {MessageComponents} from "../frontend/src/messageComponents";
import {InstalledAppComponentProvider, type AppComponentLoader} from "../frontend/src/appComponents";
import {CardWorkspaceProvider, useCardConversation, WorkspaceRestoredCards, type WorkspaceTransport} from "../frontend/src/cardWorkspace";
import {emptyWorkspace, type WorkspaceDocument, type WorkspaceState} from "../frontend/src/cardWorkspaceModel";
import type {Message} from "../frontend/src/types";

type Hint={open?:boolean;focus?:boolean;title?:string};
const card=(id:number,resource:string,workspace?:Hint,title=resource):Message=>({id,conversation_id:"chat",role:"agent",content:"",created_at:"",
  components:[{app:"computer",name:"preview",props:{title},resource:{app_install_id:19,resource_type:"preview.document",resource_id:resource},workspace}]});
const person=(id:number):Message=>({id,conversation_id:"chat",role:"user",content:"Go on",created_at:"",components:[]});
const front={open:true,focus:true};
const loader:AppComponentLoader={
  catalog:async()=>[{name:"computer",install_id:19,project_id:"",version:"1.0.0",status:"running",ui_components:[{name:"preview",entry:"/ui/PreviewCard.mjs",slots:["chat.message_attachment"]}]}],
  loadModule:async()=>({default:(props:any)=><p data-view={props.title}>View of {props.title} ({props.presentation?.mode})</p>}),
};

/** The sidecar's two routes: per-reader state, a revision check, the cards of open tabs. */
function sidecar(history:Message[]) {
  let doc:WorkspaceDocument={revision:0,state:emptyWorkspace(),messages:[]};
  const server={
    saves:0,missing:false,delay:0,
    state:()=>doc.state as WorkspaceState,
    transport:{
      workspace:async()=>{
        if(server.delay)await new Promise(resolve=>setTimeout(resolve,server.delay));
        if(server.missing)throw Object.assign(new Error("not found"),{status:404});return structuredClone(doc)},
      saveWorkspace:async(_chat:string,revision:number,state:WorkspaceState)=>{
        if(revision!==doc.revision)throw Object.assign(new Error("stale"),{status:409,body:JSON.stringify(doc)});
        doc={revision:revision+1,state:structuredClone(state),messages:history.filter(message=>state.tabs.some(tab=>tab.message_id===message.id))};
        server.saves++;return structuredClone(doc);
      },
    } satisfies WorkspaceTransport,
  };
  return server;
}

let win:Window,root:Root,element:HTMLElement;
const mountRoot=()=>{element=win.document.createElement("div") as any;win.document.body.append(element as any);root=createRoot(element)};
beforeEach(()=>{
  win=new Window({url:"http://localhost"});
  Object.assign(globalThis,{window:win,document:win.document,navigator:win.navigator,HTMLElement:win.HTMLElement,sessionStorage:win.sessionStorage,IS_REACT_ACT_ENVIRONMENT:true});
  mountRoot();
});
afterEach(async()=>{await act(async()=>root.unmount());await win.happyDOM.abort()});
const conversations=new AptevaClient({baseURL:"http://localhost"}).use(conversationsExtension(),{projectId:"project",installId:7});
const settle=async(ms=20)=>{await act(async()=>{await new Promise(resolve=>setTimeout(resolve,ms))})};
const saved=()=>settle(320);

function Thread({messages,transport,agentViews}:{messages:Message[];transport:WorkspaceTransport;agentViews:boolean}) {
  const live=useMemo(()=>({client:transport,messages,agentViews}),[transport,messages,agentViews]);
  useCardConversation("project","chat",false,live);
  return <>{messages.map(message=><MessageComponents key={message.id} message={message} projectId="project"/>)}<WorkspaceRestoredCards project="project" conversation="chat" messages={messages}/></>;
}
async function show(messages:Message[],server:ReturnType<typeof sidecar>,options:{agentViews?:boolean;storageKey?:string}={}) {
  await act(async()=>root.render(<ConversationsProvider conversations={conversations}><CardWorkspaceProvider storageKey={options.storageKey??"reader"}><InstalledAppComponentProvider loader={loader}>
    <Thread messages={messages} transport={server.transport} agentViews={options.agentViews??true}/>
  </InstalledAppComponentProvider></CardWorkspaceProvider></ConversationsProvider>));
  await settle();
}
/** A page reload: nothing in memory survives, the sidecar and the session do. */
async function reload() {await act(async()=>root.unmount());element.remove();mountRoot()}
const panel=()=>element.querySelector("[data-card-workspace]");
const tabs=()=>[...element.querySelectorAll('[role="tab"]')] as unknown as HTMLButtonElement[];
const labels=()=>tabs().map(tab=>tab.textContent);
const selected=()=>tabs().find(tab=>tab.getAttribute("aria-selected")==="true")?.textContent;
const click=async(target:Element|null|undefined)=>{if(!target)throw Error("nothing to click");await act(async()=>(target as unknown as HTMLElement).click());await settle()};
const button=(name:string,within:Element|null=element)=>[...(within?.querySelectorAll("button")??[])].find(item=>item.textContent===name||item.getAttribute("aria-label")===name);

test("an agent's request opens the view beside the chat without a click, and it is saved for this reader",async()=>{
  const history=[person(1),card(2,"dispatch",{...front,title:"Dispatch board"})],server=sidecar(history);
  await show(history,server);
  expect(panel()).not.toBeNull();
  expect(labels()).toEqual(["Dispatch board"]);
  expect(selected()).toBe("Dispatch board");
  expect(panel()!.querySelector('[role="tabpanel"]')!.textContent).toContain("View of dispatch");
  await saved();
  expect(server.state().tabs).toHaveLength(1);
  expect(server.state().tabs[0]).toMatchObject({message_id:2,index:0,by:"agent"});
  expect(server.state().seen).toEqual(["2:0"]);
  expect(JSON.stringify(server.state())).not.toContain("dispatch"); // keys and pointers only, never props
});

test("a card without a request stays in its message until the reader opens it",async()=>{
  const history=[person(1),card(2,"dispatch")],server=sidecar(history);
  await show(history,server);
  expect(panel()).toBeNull();
  expect(element.textContent).toContain("View of dispatch (inline)");
  await click(button("Keep visible"));
  expect(labels()).toEqual(["dispatch"]);
  await saved();
  expect(server.state().tabs[0].by).toBe("user");
});

test("the reader's tab choice holds until they write again; a view opened behind it shows a dot",async()=>{
  const history=[person(1),card(2,"dispatch",front)],server=sidecar(history);
  await show(history,server);
  history.push(card(3,"inventory",front));
  await show([...history],server);
  expect(selected()).toBe("inventory"); // nothing chosen by hand: the agent may bring it forward
  await click(tabs().find(tab=>tab.textContent==="dispatch"));
  history.push(card(4,"returns",front));
  await show([...history],server);
  expect(labels()).toEqual(["dispatch","inventory","returns"]);
  expect(selected()).toBe("dispatch");
  const behind=tabs().find(tab=>tab.textContent==="returns")!;
  expect(behind.getAttribute("data-tab-unread")).toBe("true");
  expect(element.querySelectorAll("[data-view]")).toHaveLength(3); // every view stays mounted
  // The reader writes again: the next request may take the front, in the same tab.
  history.push(person(5),card(6,"returns",front));
  await show([...history],server);
  expect(labels()).toEqual(["dispatch","inventory","returns"]);
  expect(selected()).toBe("returns");
  expect(tabs().find(tab=>tab.textContent==="returns")!.getAttribute("data-tab-unread")).toBeNull();
});

test("arrow keys move between tabs and Delete closes the one in front",async()=>{
  const history=[person(1),card(2,"dispatch",front),card(3,"inventory",front)],server=sidecar(history);
  await show(history,server);
  const press=async(key:string)=>{await act(async()=>{element.querySelector('[role="tablist"]')!.dispatchEvent(new (win as any).KeyboardEvent("keydown",{key,bubbles:true}))});await settle()};
  expect(selected()).toBe("inventory");
  await press("ArrowLeft");expect(selected()).toBe("dispatch");
  await press("End");expect(selected()).toBe("inventory");
  await press("Delete");expect(labels()).toEqual(["dispatch"]);
});

test("a closed tab stays closed to the agent, also after a reload, and opens again from its message",async()=>{
  const history=[person(1),card(2,"dispatch",front)],server=sidecar(history);
  await show(history,server);
  await click(button("Close view: dispatch",panel()));
  expect(panel()).toBeNull();
  expect(element.textContent).toContain("View of dispatch (inline)");
  history.push(card(3,"dispatch",front,"Dispatch refreshed"));
  await show([...history],server);
  expect(panel()).toBeNull();
  expect(element.textContent).toContain("View of Dispatch refreshed");
  await saved();
  expect(server.state().tabs).toEqual([]);
  expect(server.state().closed).toHaveLength(1);
  await reload();
  await show([...history],server,{storageKey:"another-device"});
  expect(panel()).toBeNull();
  await click(button("Keep visible"));
  expect(labels()).toEqual(["Dispatch refreshed"]);
});

test("after a reload the same tabs come back, also when their message is further up the history",async()=>{
  const history=[person(1),card(2,"dispatch",front),card(3,"inventory",front)],server=sidecar(history);
  await show(history,server);
  await click(tabs().find(tab=>tab.textContent==="dispatch"));
  await saved();
  await reload();
  // Another device: no session copy, and only the newest page of history on screen.
  await show([person(40)],server,{storageKey:"another-device"});
  expect(labels()).toEqual(["dispatch","inventory"]);
  expect(selected()).toBe("dispatch");
  expect(panel()!.querySelector('[role="tabpanel"]')!.textContent).toContain("View of dispatch");
  expect(element.querySelector("[data-workspace-restored]")).not.toBeNull();
});

test("older pages of history never open views",async()=>{
  const server=sidecar([]);
  await show([person(10),card(11,"dispatch")],server);
  await show([card(5,"archive",front),person(10),card(11,"dispatch")],server);
  expect(panel()).toBeNull();
  await saved();
  expect(server.state().seen).toEqual([]);
});

test("agent requests wait until the host allows them",async()=>{
  const history=[person(1),card(2,"dispatch",front)],server=sidecar(history);
  await show(history,server,{agentViews:false});
  expect(panel()).toBeNull();
  expect(element.textContent).toContain("View of dispatch (inline)");
  await show(history,server,{agentViews:true});
  expect(labels()).toEqual(["dispatch"]);
});

test("a view saved from somewhere else first wins over this page's copy",async()=>{
  const history=[person(1),card(2,"dispatch",front),card(3,"inventory")],server=sidecar(history);
  await show(history,server);
  await saved();
  // Another device closes everything while this page still holds revision 1.
  await server.transport.saveWorkspace("chat",1,emptyWorkspace());
  await click(button("Keep visible"));
  await saved();
  expect(panel()).toBeNull();
  expect(server.state().tabs).toEqual([]);
});

test("a sidecar without saved views falls back to this browser session",async()=>{
  const history=[person(1),card(2,"dispatch",front)],server=sidecar(history);
  server.missing=true;
  await show(history,server);
  expect(labels()).toEqual(["dispatch"]);
  await saved();
  expect(server.saves).toBe(0);
  await reload();
  await show(history,server);
  expect(labels()).toEqual(["dispatch"]);
});

test("a view kept before the saved tabs arrive is saved, on top of what was saved",async()=>{
  const history=[person(1),card(2,"dispatch",front),card(3,"inventory")],server=sidecar(history);
  await show(history,server);
  await saved();
  expect(server.state().tabs).toHaveLength(1);
  await reload();
  // Another device, a slow connection: the reader keeps a second view first.
  server.delay=150;
  await show(history,server,{storageKey:"another-device"});
  expect(panel()).toBeNull();
  await click([...element.querySelectorAll("button")].filter(item=>item.textContent==="Keep visible").at(-1));
  expect(labels()).toEqual(["inventory"]);
  await settle(200);
  expect(labels()).toEqual(["dispatch","inventory"]);
  expect(selected()).toBe("inventory");
  await saved();
  expect(server.state().tabs.map(tab=>tab.message_id)).toEqual([2,3]);
});

test("a reload before the save goes out keeps the change instead of the older saved copy",async()=>{
  const history=[person(1),card(2,"dispatch"),card(3,"inventory")],server=sidecar(history);
  await show(history,server);
  await click(button("Keep visible"));
  expect(labels()).toEqual(["dispatch"]);
  expect(server.saves).toBe(0); // still waiting to be sent
  await reload();
  await show(history,server);
  expect(labels()).toEqual(["dispatch"]);
  await saved();
  expect(server.state().tabs).toHaveLength(1);
});

test("a tab keeps the name the agent gave it when a later reference gives none",async()=>{
  const history=[person(1),card(2,"dispatch",{...front,title:"Dispatch board"})],server=sidecar(history);
  await show(history,server);
  history.push(person(3),card(4,"dispatch",front,"Preview dispatch"));
  await show([...history],server);
  expect(labels()).toEqual(["Dispatch board"]);
  history.push(card(5,"dispatch",{open:true,title:"Dispatch, evening"}));
  await show([...history],server);
  expect(labels()).toEqual(["Dispatch, evening"]);
});
