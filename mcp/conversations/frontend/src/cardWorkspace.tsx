import {createContext, memo, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent as ReactKeyboardEvent, type ReactNode} from "react";
import {createPortal} from "react-dom";
import {useConversationLocalization} from "./i18n";
import {AppComponentView} from "./messageComponents";
import type {Message} from "./types";
import {applyRequest, closeTab, hasTab, mergeLoaded, normalizeWorkspace, openByUser, selectTab, setMode, setPinned, type AgentViewsChoice, type WorkspaceDocument, type WorkspaceMode, type WorkspaceRequest, type WorkspaceState} from "./cardWorkspaceModel";
export type {AgentViewsChoice, WorkspaceDocument} from "./cardWorkspaceModel";

export interface CardPresentation {mode:"inline"|"side-panel"|"floating";width:number;height:number;active:boolean}
type Mode=WorkspaceMode;
/** Where a card sits in its message: the saved state points here, never at props. */
export interface CardSource {messageId:number;index:number}
interface Owner {anchor:HTMLElement;content:ReactNode;order:number;label:string;named:boolean;source:CardSource}
interface View {key:string;scope:string;label:string;node:HTMLDivElement;owners:Map<string,Owner>;content:ReactNode}

/** The sidecar's saved views for one reader and conversation. */
export interface WorkspaceTransport {
  workspace(chat:string):Promise<WorkspaceDocument>;
  saveWorkspace(chat:string,revision:number,state:WorkspaceState):Promise<WorkspaceDocument>;
}
/** What a live conversation gives the workspace: storage, its transcript and
 * whether agents may open views for this reader. */
export interface LiveCardConversation {client:WorkspaceTransport;messages:Message[];agentViews:boolean}

interface ScopeState {
  state:WorkspaceState;revision:number;
  chat:string;transport?:WorkspaceTransport;agentViews:boolean;
  loaded:boolean;loading:boolean;remote:boolean;touched:boolean;
  /** The reader chose a tab since their last message: agents wait behind it. */
  manual:boolean;
  focusFrom:number;
  /** The reader opened the workspace here. Narrow hosts show nothing before that. */
  revealed:boolean;
  unread:Set<string>;
  /** Message ids of the first page of history: older pages never open views. */
  window?:{first:number;last:number};
  lastUser:number;
  queue:WorkspaceRequest[];
  restored:Message[];
  timer?:ReturnType<typeof setTimeout>;saving:boolean;again:boolean;
}

function moveNode(node:HTMLElement,destination:HTMLElement|null|undefined){
  if(!destination||node.parentElement===destination)return;
  const move=(destination as HTMLElement&{moveBefore?:(node:Node,before:Node|null)=>void}).moveBefore;
  if(move&&node.isConnected&&destination.isConnected)move.call(destination,node,null);
  else destination.appendChild(node);
}

function createWorkspace(storageKey:string) {
  const views=new Map<string,View>(),scopes=new Map<string,ScopeState>(),listeners=new Set<()=>void>();
  let revision=0,scope="",narrow=false;
  let parking:HTMLElement|null=null;
  // This browser session's copy: shown at once on reload, and the only store
  // when the sidecar is older than saved views.
  let cache:Record<string,unknown>={};
  try {cache=JSON.parse(sessionStorage.getItem(storageKey)??"{}")??{}}catch{}
  const changed=()=>{revision++;for(const listener of listeners)listener()};
  // `unsaved` marks a change the sidecar has not confirmed: a reload before the
  // save goes out must not let the older saved copy replace it.
  const remember=(id:string,state:WorkspaceState,unsaved=false)=>{
    delete cache[id];cache[id]=unsaved?{...state,unsaved:true}:state;
    try{sessionStorage.setItem(storageKey,JSON.stringify(Object.fromEntries(Object.entries(cache).slice(-50))))}catch{}
  };
  const scopeOf=(id:string)=>{
    let entry=scopes.get(id);
    if(!entry){
      entry={state:normalizeWorkspace(cache[id]),revision:0,chat:"",agentViews:false,loaded:false,loading:false,remote:false,touched:Boolean((cache[id] as {unsaved?:boolean}|undefined)?.unsaved),
        manual:false,focusFrom:0,revealed:false,unread:new Set(),lastUser:0,queue:[],restored:[],saving:false,again:false};
      scopes.set(id,entry);
    }
    return entry;
  };
  const push=async(id:string)=>{
    const entry=scopeOf(id);
    if(!entry.transport||!entry.remote||!entry.loaded)return;
    if(entry.saving){entry.again=true;return}
    entry.saving=true;
    try{
      const sent=entry.state,saved=await entry.transport.saveWorkspace(entry.chat,entry.revision,sent);
      entry.revision=saved.revision;if(entry.state===sent)remember(id,sent);
    }catch(error){
      // Saved from somewhere else first: that copy wins and replaces this one.
      const failure=error as {status?:number;body?:string};
      if(failure?.status===409){
        try{const current=JSON.parse(failure.body??"") as WorkspaceDocument;entry.state=normalizeWorkspace(current.state);entry.revision=current.revision;entry.restored=current.messages??[];entry.again=false;remember(id,entry.state);changed()}catch{}
      }
    }finally{
      entry.saving=false;
      if(entry.again){entry.again=false;void push(id)}
    }
  };
  const commit=(id:string,next:WorkspaceState)=>{
    const entry=scopeOf(id);
    if(next===entry.state)return false;
    entry.state=next;entry.touched=true;remember(id,next,true);
    clearTimeout(entry.timer);entry.timer=setTimeout(()=>void push(id),250);
    return true;
  };
  // Agent requests wait until this reader's saved views and the first page of
  // history are known, then run oldest first so the newest one ends in front.
  const flush=(id:string)=>{
    const entry=scopeOf(id);
    if(!entry.loaded||!entry.window||!entry.agentViews||!entry.queue.length)return;
    const queue=entry.queue.sort((a,b)=>a.message_id-b.message_id||a.index-b.index);entry.queue=[];
    let next=entry.state;
    for(const request of queue){
      if(request.message_id<entry.window.first)continue;
      const result=applyRequest(next,request,!entry.manual&&request.message_id>=entry.focusFrom);
      next=result.state;
      if(result.outcome==="focused"){entry.focusFrom=request.message_id;entry.unread.delete(request.key)}
      else if(result.outcome==="background")entry.unread.add(request.key);
    }
    if(commit(id,next))changed();
  };
  const workspace={
    views,
    subscribe:(listener:()=>void)=>{listeners.add(listener);return()=>{listeners.delete(listener)}},
    snapshot:()=>revision,
    scope:()=>scope,
    state:(id=scope)=>scopeOf(id).state,
    /** Narrow hosts show the workspace only after the reader opens it there. */
    hidden:(id:string)=>narrow&&!scopeOf(id).revealed,
    /** The view is out of its message: in the workspace, in front or behind. */
    shown(key:string){const view=views.get(key);return Boolean(view&&hasTab(scopeOf(view.scope).state,key)&&!this.hidden(view.scope))},
    /** Tabs whose card has loaded, in order. */
    tabs(){
      const entry=scopeOf(scope);
      return entry.state.tabs.flatMap(tab=>{const view=views.get(tab.key);return view&&view.scope===scope?[{key:tab.key,label:view.label,pinned:Boolean(tab.pinned),unread:entry.unread.has(tab.key)}]:[]});
    },
    current(){
      if(!scope||this.hidden(scope))return null;
      const entry=scopeOf(scope),tabs=this.tabs();
      const key=tabs.some(tab=>tab.key===entry.state.active)?entry.state.active:tabs[0]?.key;
      const view=key?views.get(key):undefined;
      return view?{view,mode:entry.state.mode}:null;
    },
    setParking(element:HTMLElement|null){parking=element},
    setNarrow(value:boolean){if(narrow!==value){narrow=value;changed()}},
    activate(next:string){if(scope!==next){const current=this.current()?.view;if(current)moveNode(current.node,parking);scope=next;changed()}},
    /** A live conversation: load this reader's saved views once. */
    attach(id:string,chat:string,transport:WorkspaceTransport,agentViews:boolean){
      const entry=scopeOf(id);
      entry.chat=chat;entry.transport=transport;
      if(entry.agentViews!==agentViews){entry.agentViews=agentViews;flush(id)}
      if(entry.loaded||entry.loading)return;
      entry.loading=true;
      transport.workspace(chat).then(saved=>{
        entry.remote=true;entry.revision=saved.revision;entry.restored=saved.messages??[];
        // The reader already acted while this loaded: their action stands, on top of what was saved.
        const stored=normalizeWorkspace(saved.state);
        entry.state=entry.touched?mergeLoaded(entry.state,stored):stored;remember(id,entry.state,entry.touched);
      },()=>{entry.remote=false}).finally(()=>{entry.loading=false;entry.loaded=true;if(entry.touched)void push(id);flush(id);changed()});
    },
    /** The transcript as it loads: the first page, the newest message, the reader's last message. */
    observe(id:string,first:number,last:number,lastUser:number){
      const entry=scopeOf(id);
      if(lastUser>entry.lastUser){entry.lastUser=lastUser;entry.manual=false}
      if(!entry.window&&first>0){entry.window={first,last};flush(id)}
    },
    /** Cards of open tabs whose message is not on screen. */
    restorable(id:string){
      const entry=scopeOf(id);
      return entry.state.tabs.flatMap(tab=>{const message=entry.restored.find(item=>item.id===tab.message_id);return message?[{message,index:tab.index}]:[]});
    },
    invalidate(){for(const view of views.values())view.node.remove();views.clear();changed()},
    register(key:string,nextScope:string,label:string,owner:string,anchor:HTMLElement,content:ReactNode,order:number,source:CardSource,request?:{focus:boolean},named=false){
      let view=views.get(key);
      if(!view){view={key,scope:nextScope,label,node:document.createElement("div"),owners:new Map(),content};views.set(key,view)}
      const entry=scopeOf(nextScope),fresh=!view.owners.has(owner);
      view.owners.set(owner,{anchor,content,order,label,named,source});
      const newest=[...view.owners.values()].sort((a,b)=>b.order-a.order),latest=newest[0];
      // A name the agent gave the tab outlives later references that give none.
      view.content=latest.content;view.label=(newest.find(item=>item.named)??latest).label;
      // New since the page loaded, for a tab that is open behind another one.
      if(fresh&&entry.window&&order>entry.window.last&&hasTab(entry.state,key)&&entry.state.active!==key)entry.unread.add(key);
      if(fresh&&request&&entry.queue.length<64){entry.queue.push({key,message_id:source.messageId,index:source.index,focus:request.focus});flush(nextScope)}
      changed();
    },
    unregister(key:string,owner:string){
      const view=views.get(key);if(!view)return;
      const open=hasTab(scopeOf(view.scope).state,key);
      if(open&&view.owners.get(owner)?.anchor.contains(view.node))moveNode(view.node,parking);
      view.owners.delete(owner);
      if(!view.owners.size&&!open){view.node.remove();views.delete(key)}
      changed();
    },
    primary(key:string){const view=views.get(key);return view?[...view.owners.entries()].sort((a,b)=>a[1].order-b[1].order)[0]?.[0]:undefined},
    /** The reader opens a view, or brings its tab forward. */
    open(key:string,mode?:Mode){
      const view=views.get(key);if(!view)return;
      const entry=scopeOf(view.scope),source=view.owners.get(this.primary(key)??"")?.source??{messageId:0,index:0};
      scope=view.scope;entry.manual=true;entry.revealed=true;entry.unread.delete(key);
      commit(view.scope,openByUser(entry.state,{key,message_id:source.messageId,index:source.index},mode));changed();
    },
    select(key:string){const entry=scopeOf(scope);entry.manual=true;entry.revealed=true;entry.unread.delete(key);commit(scope,selectTab(entry.state,key));changed()},
    close(key?:string){
      const target=key??this.current()?.view.key,view=target?views.get(target):undefined;if(!view)return;
      const entry=scopeOf(view.scope);
      moveNode(view.node,view.owners.get(this.primary(view.key)??"")?.anchor??parking);
      entry.manual=true;entry.unread.delete(view.key);
      commit(view.scope,closeTab(entry.state,view.key));
      if(!view.owners.size){view.node.remove();views.delete(view.key)}
      changed();
    },
    pin(key:string,pinned:boolean){if(commit(scope,setPinned(scopeOf(scope).state,key,pinned)))changed()},
    mode(mode:Mode){const entry=scopeOf(scope);entry.revealed=true;if(commit(scope,setMode(entry.state,mode)))changed()},
  };
  return workspace;
}
type Workspace=ReturnType<typeof createWorkspace>;
const Context=createContext<Workspace|null>(null);
const Presentation=createContext<CardPresentation>({mode:"inline",width:0,height:0,active:true});
export const useCardPresentation=()=>useContext(Presentation);
/** Room the docked workspace takes from its host, so the host can fold its own side column. */
export interface CardWorkspaceLayout {boxWidth:number;dockedWidth:number}
const Layout=createContext<CardWorkspaceLayout>({boxWidth:0,dockedWidth:0});
export const useCardWorkspaceLayout=()=>useContext(Layout);
const AgentViews=createContext<AgentViewsChoice>("default");
/** The host's say on agent-opened views: default follows the install. */
export const useAgentViewsChoice=()=>useContext(AgentViews);

const CLOSE_ICON="M4 4l8 8M12 4l-8 8";

// Saved state holds opaque resource keys and message pointers, never component
// props, screenshots or credentials. The authorized transcript recreates each view.
export function CardWorkspaceProvider({storageKey,agentViews="default",children}:{storageKey:string;agentViews?:AgentViewsChoice;children:ReactNode}) {
  const workspace=useMemo(()=>createWorkspace(`conversations:views:${storageKey}`),[storageKey]);
  useSyncExternalStore(workspace.subscribe,workspace.snapshot,workspace.snapshot);
  const {t}=useConversationLocalization();
  const root=useRef<HTMLDivElement>(null),target=useRef<HTMLDivElement>(null),parking=useRef<HTMLDivElement>(null);
  const [box,setBox]=useState({width:0,height:0});const [width,setWidth]=useState(420);
  const [minimized,setMinimized]=useState(false),[expanded,setExpanded]=useState(false);
  const [position,setPosition]=useState<{left:number;top:number}|null>(null);
  const [size,setSize]=useState({width:0,height:0});
  const panel=useRef<HTMLElement>(null);
  // Measured before the first paint: a narrow host must not flash a panel it will hide.
  useLayoutEffect(()=>{
    if(!root.current)return;
    const measure=()=>{if(root.current){const {width,height}=root.current.getBoundingClientRect();setBox({width,height})}};measure();
    if(typeof ResizeObserver==="undefined"){window.addEventListener("resize",measure);return()=>window.removeEventListener("resize",measure)}
    const observer=new ResizeObserver(entries=>{const {width,height}=entries[0].contentRect;setBox({width,height})});observer.observe(root.current);return()=>observer.disconnect();
  },[]);
  // Too narrow to dock: nothing opens by itself, cards stay in their messages.
  useLayoutEffect(()=>{workspace.setNarrow(box.width>0&&box.width<960)},[workspace,box.width]);
  const current=workspace.current(),tabs=current?workspace.tabs():[];
  const floating=Boolean(current&&(current.mode==="floating"||box.width<960));
  const compact=box.width>0&&box.width<640;
  const full=floating&&!minimized&&(expanded||compact);
  const actualWidth=Math.min(width,Math.max(280,box.width-520));
  const floatingWidth=Math.min(420,Math.max(280,box.width-24));
  // CSS viewport clamps apply immediately, before resize observers run.
  const left=position?`clamp(8px, ${position.left}px, max(8px, calc(100vw - ${floatingWidth}px - 8px)))`:undefined;
  const top=position?`clamp(8px, ${position.top}px, max(8px, calc(100dvh - min(65vh, 560px) - 8px)))`:undefined;
  useEffect(()=>{const invalidate=()=>workspace.invalidate();window.addEventListener("apteva:apps-changed",invalidate);return()=>window.removeEventListener("apteva:apps-changed",invalidate)},[workspace]);
  useLayoutEffect(()=>{
    if(!target.current)return;
    if(typeof ResizeObserver==="undefined"){const {width,height}=target.current.getBoundingClientRect();setSize({width,height});return;}
    const observer=new ResizeObserver(entries=>{const {width,height}=entries[0].contentRect;setSize({width,height})});observer.observe(target.current);return()=>observer.disconnect();
  },[Boolean(current),floating]);
  // A newly opened workspace starts at its default size and place; switching tabs keeps both.
  const scope=workspace.scope(),open=Boolean(current);
  useEffect(()=>{setMinimized(false);setExpanded(false);setPosition(null)},[scope,open]);
  useEffect(()=>{
    const clamp=()=>setPosition(value=>value?{left:Math.max(8,Math.min(value.left,innerWidth-(panel.current?.offsetWidth??280)-8)),top:Math.max(8,Math.min(value.top,innerHeight-(panel.current?.offsetHeight??60)-8))}:value);
    window.addEventListener("resize",clamp);return()=>window.removeEventListener("resize",clamp);
  },[]);
  useLayoutEffect(()=>{
    workspace.setParking(parking.current);
    for(const view of workspace.views.values()){
      const owner=workspace.primary(view.key);const anchor=owner?view.owners.get(owner)?.anchor:undefined;
      const destination=current?.view.key===view.key?target.current:workspace.shown(view.key)?parking.current:anchor??parking.current;
      moveNode(view.node,destination);
    }
  });
  const tabButton=(key:string)=>panel.current?.querySelector<HTMLButtonElement>(`[role="tab"][data-tab-key="${key}"]`);
  const select=(key:string)=>{workspace.select(key);setMinimized(false)};
  const close=(key:string)=>{
    const at=tabs.findIndex(tab=>tab.key===key),next=(tabs[at+1]??tabs[at-1])?.key;
    const owner=workspace.primary(key),inline=workspace.views.get(key)?.owners.get(owner??"")?.anchor.parentElement?.querySelector<HTMLButtonElement>("button");
    workspace.close(key);
    // Focus follows the reader: the neighbouring tab, or the card back in its message.
    queueMicrotask(()=>{(next?tabButton(next):inline)?.focus()});
  };
  const tabKeys=(event:ReactKeyboardEvent<HTMLDivElement>)=>{
    const at=tabs.findIndex(tab=>tab.key===current?.view.key);if(at<0)return;
    const to=event.key==="ArrowRight"?(at+1)%tabs.length:event.key==="ArrowLeft"?(at-1+tabs.length)%tabs.length:event.key==="Home"?0:event.key==="End"?tabs.length-1:-1;
    if(to>=0){event.preventDefault();const key=tabs[to].key;select(key);queueMicrotask(()=>tabButton(key)?.focus())}
    else if(event.key==="Delete"){event.preventDefault();close(tabs[at].key)}
  };
  const drag=useRef<{x:number;y:number;left:number;top:number}|null>(null);
  const activeTab=tabs.find(tab=>tab.key===current?.view.key);
  const layout=useMemo(()=>({boxWidth:box.width,dockedWidth:current&&!floating?actualWidth+12:0}),[box.width,Boolean(current),floating,actualWidth]);
  const action="text-xs text-text-muted hover:text-text";
  return <Context.Provider value={workspace}><AgentViews.Provider value={agentViews}><Layout.Provider value={layout}><div ref={root} className="flex h-full min-h-0 min-w-0 w-full" style={{position:"relative",height:"100%",maxHeight:"100%",minHeight:0,overflow:"hidden"}}>
    <div className="min-h-0 min-w-0 flex-1" style={{height:"100%",minHeight:0,overflow:"hidden"}}>{children}</div>
    <div ref={parking} style={{display:"none"}}/>
    {current&&<aside ref={panel} aria-label={t("view.workspace")} data-card-workspace={floating?"floating":"side-panel"}
      className="flex min-w-0 flex-col overflow-hidden rounded-lg border border-border bg-bg-card text-text shadow-lg"
      style={floating?{position:"fixed",zIndex:110,...(full?{inset:8,width:"auto",height:"auto"}:{...(position?{left,top}:{right:16,bottom:16}),width:floatingWidth,height:minimized?"auto":"min(65vh, 560px)",maxWidth:left?`calc(100vw - ${left} - 8px)`:"calc(100vw - 16px)",maxHeight:top?`calc(100dvh - ${top} - 8px)`:"calc(100dvh - 16px)",resize:minimized?"none":"both"})}:{width:actualWidth,height:"100%",maxHeight:"100%",flexShrink:0,marginLeft:12,position:"relative"}}>
      {!floating&&<div role="separator" tabIndex={0} aria-label={t("view.resize")} aria-orientation="vertical" aria-valuenow={Math.round(actualWidth)} className="absolute bottom-0 left-0 top-0 w-2 cursor-col-resize" onKeyDown={event=>{if(event.key==="ArrowLeft"||event.key==="ArrowRight"){event.preventDefault();setWidth(value=>Math.max(280,Math.min(box.width-520,value+(event.key==="ArrowLeft"?24:-24))))}}}
        onPointerDown={event=>{event.currentTarget.setPointerCapture(event.pointerId);drag.current={x:event.clientX,y:0,left:width,top:0}}} onPointerMove={event=>{if(drag.current&&event.currentTarget.hasPointerCapture(event.pointerId))setWidth(Math.max(280,Math.min(box.width-520,drag.current.left+drag.current.x-event.clientX)))}} onPointerUp={()=>{drag.current=null}}/>}
      <header className="shrink-0 border-b border-border" style={{cursor:floating&&!full?"move":undefined,touchAction:"none"}}
        onPointerDown={event=>{if(!floating||full||(event.target as HTMLElement).closest("button,select"))return;const rect=panel.current!.getBoundingClientRect();drag.current={x:event.clientX,y:event.clientY,left:rect.left,top:rect.top};event.currentTarget.setPointerCapture(event.pointerId)}}
        onPointerMove={event=>{if(!drag.current||!event.currentTarget.hasPointerCapture(event.pointerId))return;setPosition({left:Math.max(8,Math.min(innerWidth-(panel.current?.offsetWidth??280)-8,drag.current.left+event.clientX-drag.current.x)),top:Math.max(8,Math.min(innerHeight-(panel.current?.offsetHeight??60)-8,drag.current.top+event.clientY-drag.current.y))})}} onPointerUp={()=>{drag.current=null}}>
        <div role="tablist" aria-label={t("view.tabs")} onKeyDown={tabKeys} className="flex min-w-0 items-stretch gap-1 px-2 pt-2" style={{overflowX:"auto"}}>
          {tabs.map(tab=>{
            const selected=tab.key===current.view.key;
            return <div key={tab.key} role="presentation" className={`flex min-w-0 shrink-0 items-center rounded-t border border-b-0 border-border ${selected?"bg-bg-input text-text":"text-text-muted hover:text-text"}`} style={{maxWidth:200}}>
              <button type="button" role="tab" id={`view-tab-${tab.key}`} aria-selected={selected} aria-controls="view-tab-panel" tabIndex={selected?0:-1} data-tab-key={tab.key} data-tab-unread={tab.unread?"true":undefined} data-tab-pinned={tab.pinned?"true":undefined} aria-description={tab.unread?t("view.updated"):undefined}
                onClick={()=>select(tab.key)} className="flex min-w-0 items-center gap-1.5 py-1 pl-2 pr-1 text-xs" style={{fontWeight:selected?600:400}}>
                <span className="truncate">{tab.label}</span>
                {tab.unread&&<span aria-hidden="true" title={t("view.updated")} className="shrink-0 bg-accent" style={{width:6,height:6,borderRadius:999}}/>}
              </button>
              <button type="button" aria-label={`${t("view.closeTab")}: ${tab.label}`} onClick={()=>close(tab.key)} className="shrink-0 rounded text-text-muted hover:text-text" style={{padding:4,marginRight:2,lineHeight:0}}>
                <svg aria-hidden="true" width="10" height="10" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><path d={CLOSE_ICON}/></svg>
              </button>
            </div>;
          })}
        </div>
        <div data-view-actions="" className="flex flex-wrap items-center justify-end gap-3 border-t border-border px-3 py-1.5">
          {activeTab&&<button type="button" className={action} aria-pressed={activeTab.pinned} onClick={()=>workspace.pin(activeTab.key,!activeTab.pinned)}>{t(activeTab.pinned?"view.unpin":"view.pin")}</button>}
          {(!floating||box.width>=960)&&<button type="button" className={action} onClick={()=>workspace.mode(floating?"side-panel":"floating")}>{t(floating?"view.dock":"view.float")}</button>}
          {floating&&<>{!compact&&<button type="button" className={action} onClick={()=>{setExpanded(value=>!value);setMinimized(false)}}>{t(expanded?"view.restore":"view.expand")}</button>}<button type="button" className={action} onClick={()=>setMinimized(value=>!value)}>{t(minimized?"view.show":"view.minimize")}</button></>}
          <button type="button" className={action} onClick={()=>close(current.view.key)}>{t("view.return")}</button>
        </div>
      </header>
      <div ref={target} id="view-tab-panel" role="tabpanel" aria-labelledby={`view-tab-${current.view.key}`} className="min-h-0 min-w-0 flex-1 overflow-auto p-2" style={{display:minimized?"none":undefined}}/>
    </aside>}
    {[...workspace.views.values()].map(view=>{
      const front=current?.view.key===view.key;
      return createPortal(<Presentation.Provider value={{mode:front?(floating?"floating":"side-panel"):"inline",width:front?size.width:0,height:front?size.height:0,active:!workspace.shown(view.key)||(front&&!minimized)}}>{view.content}</Presentation.Provider>,view.node,view.key);
    })}
  </div></Layout.Provider></AgentViews.Provider></Context.Provider>;
}

const noSubscription=()=>()=>{},zero=()=>0;

/** Names the conversation on screen. With `live`, the workspace also loads the
 * reader's saved views and honours agent requests for it. It does not
 * subscribe: a transcript must not re-render each time a card registers. */
export function useCardConversation(project:string,conversation:string,retain=false,live?:LiveCardConversation) {
  const workspace=useContext(Context);
  const scope=conversation?JSON.stringify([project,conversation]):"";
  useLayoutEffect(()=>{if(!workspace||!conversation)return;workspace.activate(scope);return()=>{if(!retain&&workspace.scope()===scope)workspace.activate("")}},[workspace,scope,conversation,retain]);
  const client=live?.client,agentViews=live?.agentViews??false,messages=live?.messages;
  useEffect(()=>{if(workspace&&scope&&client)workspace.attach(scope,conversation,client,agentViews)},[workspace,scope,conversation,client,agentViews]);
  const span=useMemo(()=>{
    let first=0,last=0,lastUser=0;
    for(const message of messages??[]){
      if(!(message.id>0))continue;
      first=first?Math.min(first,message.id):message.id;last=Math.max(last,message.id);
      if(message.role==="user")lastUser=Math.max(lastUser,message.id);
    }
    return {first,last,lastUser};
  },[messages]);
  useEffect(()=>{if(workspace&&scope&&messages)workspace.observe(scope,span.first,span.last,span.lastUser)},[workspace,scope,messages,span]);
}

/** Cards of open tabs whose message is further up the history than the
 * transcript on screen. Hidden here; the workspace shows each in its tab. */
export function WorkspaceRestoredCards({project,conversation,messages}:{project:string;conversation:string;messages:Message[]}) {
  const workspace=useContext(Context);
  useSyncExternalStore(workspace?.subscribe??noSubscription,workspace?.snapshot??zero,zero);
  if(!workspace||!conversation)return null;
  const onScreen=new Set(messages.map(message=>message.id));
  const away=workspace.restorable(JSON.stringify([project,conversation])).filter(item=>!onScreen.has(item.message.id));
  if(!away.length)return null;
  return <div hidden data-workspace-restored="">{away.map(({message,index})=><RestoredCard key={`${message.id}:${index}`} message={message} index={index} projectId={project}/>)}</div>;
}
// Memoized: this list re-renders with the workspace, its cards must not, or
// each registration would start the next one.
const RestoredCard=memo(AppComponentView);

/** A stable portal container moves between placements without remounting the
 * producer component, iframe or subscriptions. Repeated references share it. */
export function PersistentAppCard({viewKey,projectId,conversationId,owner,label,named=false,order,source,request,children}:{viewKey:string;projectId:string;conversationId:string;owner:string;label:string;/** The label is a tab name the agent chose. */named?:boolean;order:number;source?:CardSource;request?:{focus:boolean};children:ReactNode}) {
  const workspace=useContext(Context),anchor=useRef<HTMLDivElement>(null);const {t}=useConversationLocalization();
  useSyncExternalStore(workspace?.subscribe??noSubscription,workspace?.snapshot??zero,zero);
  const scope=JSON.stringify([projectId,conversationId]);
  const messageId=source?.messageId??order,index=source?.index??0,wanted=Boolean(request),focus=Boolean(request?.focus);
  useLayoutEffect(()=>{if(workspace&&anchor.current)workspace.register(viewKey,scope,label,owner,anchor.current,children,order,{messageId,index},wanted?{focus}:undefined,named)},[workspace,viewKey,scope,label,named,owner,children,order,messageId,index,wanted,focus]);
  useLayoutEffect(()=>()=>workspace?.unregister(viewKey,owner),[workspace,viewKey,owner]);
  if(!workspace)return <>{children}</>;
  const primary=workspace.primary(viewKey)===owner;
  const kept=workspace.shown(viewKey);
  return <div className="min-w-0" data-card-reference={viewKey}>
    <div className="mb-1 flex flex-wrap gap-3 text-xs text-text-muted">
      <button type="button" onClick={()=>workspace.open(viewKey,"side-panel")}>{t(kept||!primary?"view.open":"view.keep")}</button>
      <button type="button" onClick={()=>workspace.open(viewKey,"floating")}>{t("view.float")}</button>
    </div>
    {(kept||!primary)&&<p className="text-xs text-text-muted">{label} · {t(kept?"view.kept":"view.reused")}</p>}
    <div ref={anchor} style={{display:kept||!primary?"none":undefined}}/>
  </div>;
}

function stable(value:unknown):string {if(Array.isArray(value))return `[${value.map(stable).join(",")}]`;if(value&&typeof value==="object")return `{${Object.entries(value).sort(([a],[b])=>a.localeCompare(b)).map(([key,v])=>`${JSON.stringify(key)}:${stable(v)}`).join(",")}}`;return JSON.stringify(value)??"null"}
/** SHA-256 also keeps arbitrary legacy props out of preference storage. */
export async function appViewKey(project:string,conversation:string,install:number,app:string,name:string,resource:unknown,props:Record<string,unknown>) {
  const bytes=new TextEncoder().encode(stable([project,conversation,install,app,resource??[name,props]]));
  const hash=await crypto.subtle.digest("SHA-256",bytes);
  return Array.from(new Uint8Array(hash),byte=>byte.toString(16).padStart(2,"0")).join("");
}
