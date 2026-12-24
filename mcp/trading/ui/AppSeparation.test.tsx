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
for(const [name,Component,expected]of [["Trading",Trading,["portfolios","trade","positions","risk","agents","brokers","journal","futures","hedges","arbitrage"]],["Strategies",Strategies,["strategies","backtests","futures","hedges","arbitrage","python"]]]as const){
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

for (const mode of ["rank","mix","rotation","expression"]) test("Strategies submits paper portfolios with "+mode,async()=>{
 const writes:{url:string,body:any}[]=[];
 const previous=globalThis.FormData;
 Object.assign(globalThis,{FormData:window.FormData});
 try{
  globalThis.fetch=(async(input,init)=>{
   if(init?.method==="POST")writes.push({url:String(input),body:JSON.parse(String(init.body))});
   return new Response(JSON.stringify({portfolios:[],strategies:[],books:[]}),{headers:{"Content-Type":"application/json"}})
  }) as typeof fetch;
  const node=document.createElement("div");document.body.append(node);root=createRoot(node);
  await act(async()=>root.render(<Strategies projectId="paper" installId={1}/>));
  const tab=Array.from(node.querySelectorAll("nav button")).find(b=>b.textContent==="hedges") as HTMLButtonElement;
  await act(async()=>{tab.click();await new Promise(resolve=>setTimeout(resolve,10))});
  const select=node.querySelector('select[name="policy"]') as HTMLSelectElement;
  await act(async()=>{select.value=mode==="expression"?"rank":mode;select.dispatchEvent(new window.Event("change",{bubbles:true}) as any)});
  const input=(key:string)=>node.querySelector('input[name="'+key+'"]') as HTMLInputElement;
  input("book").value="daily";
  input("symbols").value=Array.from({length:93},(_,i)=>"ASSET"+i+"USDT").join(", ");
  if(mode==="rank") input("momentum_weight").value="0.5";
  else if(mode==="rotation"){
    input("volume_weight").value="0.35";
    input("rotationBenchmark").value="asset5usdt";
    input("squeeze_pct").value="12";
    input("squeeze_bars").value="4";
  }
  else if(mode==="expression") (node.querySelector('textarea[name="scoreExpr"]') as HTMLTextAreaElement).value=JSON.stringify({metric:"feature",feature:"portfolio",field:"momentum"});
  else input("minStrategyReturn").value="0";
  await act(async()=>input("filtered").click());
  input("min_return_pct").value="-10";
  input("offScale").value="0";
  await act(async()=>select.form!.dispatchEvent(new window.Event("submit",{bubbles:true,cancelable:true}) as any));
  expect(writes.length).toBe(1);
  expect(writes[0].url).toContain("/hedge-books");
  expect(writes[0].body.action).toBe("backtest");
  expect(writes[0].body.symbols.length).toBe(93);
  const spec=writes[0].body.spec;
  expect(spec.policy).toBe("rank");
  if(mode==="rank"){
    expect(spec.ranking.momentum_weight).toBe(.5);
    expect(spec.ranking.funding_weight).toBe(-1);
  }else if(mode==="rotation"){
    expect(spec.ranking.rotation).toMatchObject({benchmark:"ASSET5USDT",volume_weight:.35,squeeze_pct:12,squeeze_bars:4});
    expect(spec.ranking.long_count).toBe(3);
    expect(spec.ranking.momentum_weight).toBe(1);
  }else if(mode==="expression"){
    expect(spec.ranking).toMatchObject({momentum_weight:0,funding_weight:0,score_expr:{metric:"feature",feature:"portfolio",field:"momentum"}});
  }else{
    expect(spec.allocation.method).toBe("inverse_vol");
    expect(spec.allocation.min_strategy_return_pct).toBe(0);
    expect(spec.allocation.sleeves.map((x:any)=>x.direction)).toEqual(["any","trend","reversal"]);
    expect(spec.allocation.sleeves[2].momentum_weight).toBe(-1);
    expect(spec.ranking.funding_weight).toBeUndefined();
    expect(spec.band_bps).toBeUndefined();
  }
  expect(writes[0].body.spec.top).toBeUndefined();
  expect(writes[0].body.spec.regime).toEqual({days:14,benchmark:"BTCUSDT",min_return_pct:-10,off_scale:0});
 }finally{globalThis.FormData=previous}
});

for(const [name,Component] of [["Trading",Trading],["Strategies",Strategies]] as const) {
 test(name+" displays ranked book performance and paper risk", async()=>{
  const data=process.env.RANK_DASHBOARD_FILE?await Bun.file(process.env.RANK_DASHBOARD_FILE).json():{
   state:{book:"ranked",status:"completed",mode:"history",start:"2025-01-01",last:"2026-01-01",equity:10100,price_pnl:10,fees:10,slippage:5,funding:105,max_drawdown_pct:2,free_cash:10100,margin:0,maintenance:0,spec:{policy:"rank",capital:10000,groups:[{name:"BTCUSDT",legs:[{symbol:"BTCUSDT",kind:"perp",ratio:1}]}]},positions:{},marks:{},rank_scores:{BTCUSDT:1},closed_trades:120}
  };
  globalThis.fetch=(async(input,init)=>{
   const u=new URL(String(input),"http://localhost");
   if(init?.method==="POST")throw Error("unexpected write");
   return new Response(JSON.stringify(u.pathname.endsWith("/hedge-books")?(u.searchParams.get("book")?data:{books:[data.state]}):{portfolios:[],strategies:[]}),{headers:{"Content-Type":"application/json"}})
  }) as typeof fetch;
  const node=document.createElement("div");document.body.append(node);root=createRoot(node);
  await act(async()=>root.render(<Component projectId="paper" installId={1}/>));
  const tab=Array.from(node.querySelectorAll("nav button")).find(b=>b.textContent==="hedges") as HTMLButtonElement;
  await act(async()=>{tab.click();await new Promise(resolve=>setTimeout(resolve,10))});
  expect(node.textContent).toContain("Closed trades / year");
  expect(node.textContent).toContain("Annualized return");
  if(data.state.rotation_decision){
   expect(node.textContent?.includes("Adjust and copy rotation")).toBe(name==="Strategies");
   expect(node.textContent).toContain("sized down for volatility");
  }
  if(data.state.allocation_decision){
   expect(node.textContent).toContain("Strategy allocation");
   expect(node.textContent).toContain("Reversion");
   expect(node.textContent).toContain("target after netting");
  }else expect(node.textContent).toContain("Score ");
  if(data.state.regime) expect(node.textContent).toContain(data.state.regime.reason);
  if(data.report){
   expect(node.textContent).toContain((100*data.report.results.gain_50).toFixed(2)+"%");
   expect(node.textContent).toContain(`Markets and positions (${data.state.spec.groups.length})`);
   expect(node.querySelector('svg[aria-label^="Equity return band"]')).toBeTruthy();
  }
 })
}
