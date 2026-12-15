import {afterEach,expect,test} from "bun:test";
import {Window} from "happy-dom";
import {act} from "react";
import {createRoot,type Root} from "react-dom/client";
import Trading from "./TradingPanel";
import Strategies from "../../strategies/ui/StrategiesPanel";
const originalFetch=globalThis.fetch;
const window=new Window({url:"http://localhost"});
Object.assign(globalThis,{window,document:window.document,HTMLElement:window.HTMLElement,IS_REACT_ACT_ENVIRONMENT:true,EventSource:class {close(){}}});
let root:Root;
afterEach(async()=>{await act(async()=>root?.unmount());document.body.innerHTML="";globalThis.fetch=originalFetch});
for(const [name,Component,expected]of [["Trading",Trading,["portfolios","trade","positions","risk","agents","brokers","journal","futures","hedges"]],["Strategies",Strategies,["strategies","backtests","futures","hedges"]]]as const){
 test(`${name} exposes only its own work areas`,async()=>{
  globalThis.fetch=(async()=>new Response(JSON.stringify({portfolios:[],strategies:[]}),{headers:{"Content-Type":"application/json"}}))as typeof fetch;
  const node=document.createElement("div");document.body.append(node);root=createRoot(node);
  await act(async()=>{root.render(<Component projectId="test" installId={10}/>);await new Promise(resolve=>setTimeout(resolve,0))});
  expect(Array.from(node.querySelectorAll("nav button")).map(button=>button.textContent)).toEqual([...expected]);
 });
}

for(const [name,Component] of [["Trading",Trading],["Strategies",Strategies]] as const) {
 test(name+" shows the isolated futures account without sending any order", async()=>{
  const writes:string[]=[];
  globalThis.fetch=(async(input,init)=>{
   const path=String(input);
   if(init?.method==="POST") writes.push(path);
   const item={book:"Futures test",spec:{symbol:"TEST",source:"stream",starting_cash:10000},status:"active",equity:10000,margin_used:0,version:1,strategy_id:99,last_bar:"0001-01-01T00:00:00Z"};
   return new Response(JSON.stringify({portfolios:[],strategies:[],issues:{},books:[item]}));
  }) as typeof fetch;
  const node=document.createElement("div");document.body.append(node);root=createRoot(node);
  await act(async()=>root.render(<Component projectId="paper" installId={1}/>));
  const tab=Array.from(node.querySelectorAll("nav button")).find(b=>b.textContent==="futures") as HTMLButtonElement;
  await act(async()=>{tab.click();await new Promise(resolve=>setTimeout(resolve,10))});
  expect(node.textContent).toContain("Futures test");
  expect(writes).toEqual([]);
 });
}

for(const [name,Component] of [["Trading",Trading],["Strategies",Strategies]] as const) {
 test(name+" inspects isolated hedge funding and margin without an order",async()=>{
  const writes:string[]=[]
  globalThis.fetch=(async(input,init)=>{
   const u=new URL(String(input),"http://localhost")
   if((init?.method||"GET")!=="GET")writes.push(u.pathname)
   const state={book:"pair",mode:"history",status:"completed",start:"2025-01-01",last:"2026-01-01",equity:10100,price_pnl:10,fees:10,slippage:5,funding:105,max_drawdown_pct:2,free_cash:10100,margin:0,maintenance:0,spec:{capital:10000,groups:[]},positions:{},marks:{}}
   return new Response(JSON.stringify(u.pathname.endsWith("/hedge-books")?(u.searchParams.get("book")?{state}:{books:[state]}):{portfolios:[],strategies:[]}),{headers:{"Content-Type":"application/json"}})
  }) as typeof fetch
  const node=document.createElement("div");document.body.append(node);root=createRoot(node)
  await act(async()=>root.render(<Component projectId="paper" installId={1}/>))
  const tab=Array.from(node.querySelectorAll("nav button")).find(b=>b.textContent==="hedges") as HTMLButtonElement
  await act(async()=>{tab.click();await new Promise(resolve=>setTimeout(resolve,10))})
  expect(node.textContent).toContain("Net funding")
  expect(node.textContent).toContain("105.00")
  expect(node.textContent?.includes("Run simulation")).toBe(name==="Strategies")
  expect(writes).toEqual([])
 })
}
