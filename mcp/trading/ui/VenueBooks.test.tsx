import {afterEach,expect,test} from "bun:test";
import {Window} from "happy-dom";
import {act} from "react";
import {createRoot,type Root} from "react-dom/client";
import {VenueBooks,buildSpec,priceResult,reading} from "./VenueBooks";
const window=new Window({url:"http://localhost"});
Object.assign(globalThis,{window,document:window.document,HTMLElement:window.HTMLElement,IS_REACT_ACT_ENVIRONMENT:true});
let root:Root;
afterEach(async()=>{await act(async()=>root?.unmount());document.body.innerHTML=""});
const A="binance:perp:BTC-USDT",B="hyperliquid:perp:BTC-USDC",K="kraken:spot:BTC-USD",J="bitflyer:spot:BTC-JPY";
const at="2026-01-01T00:00:00Z";
const q=(p:number)=>({b:[[p-1,1]] as [number,number][],a:[[p+1,1]] as [number,number][],t:at});
const frame={at,s:{[A]:q(1000),[B]:q(1000),[K]:q(1000),[J]:q(100000)},fx:{USDT:{v:1,t:at},USDC:{v:1,t:at},JPY:{v:.01,t:at}}};
const state={book:"pair",mode:"forward",status:"active",policy:"funding",capital:10000,equity:10012,profit:12.5,trades:3,open:1,start:at,last:at,frames:9,max_drawdown_pct:.4,spec:{policy:"funding",notional_usd:1000,routes:[{name:"r",a:A,b:B}]},balances:{binance:{USDT:5000}},positions:{[A]:{qty:.5,avg:1000}},holds:{},in_transit:[],stats:{funding:20,fees:5,slippage:1,gas:.5,transfer_fees:1,penalties:0,fills:6,failed_legs:2,repairs:1,trades:3,transfers:0,liquidations:0}};
const cover={enabled:true,interval_seconds:60,at,coins:1870,markets:21710,tokens:1880,wallet_lists:12,venues:{"bitget spot":{markets:9},"luno spot":{markets:0,error:"timeout"},"on chain":{markets:5}}};
const wide={type:"funding",coin:"ABC",a:"bitget:perp:ABC-USDT:ABCUSDT",b:"gate:perp:ABC-USDT:ABC_USDT",grade:"good",gross_bps:160,fee_bps:20,spread_bps:20,moving_bps:0,net_bps:120,net_usd:3,size_usd:250,rate_now_bps:900,rate_week_bps:160,price_a:1,price_b:1,identity:"likely",checked_at:at,since:at,paper:["bitget:perp:ABC-USDT","gate:perp:ABC-USDT"]};
const auto={enabled:true,capital:11000,config:{notional_usd:1000,max_open:5,max_gaps:3,horizon_hours:168,min_net_bps:20,min_minutes:10},since:at,at,profit:-4.2,closed:3,wins:2,gaps:{closed:1,wins:1,profit:7.5},open:[{book:"auto-abc-1",type:"carry",coin:"ABC",a:"mexc:spot:ABC-USDT",b:"gate:perp:ABC-USDT",expected_usd:9,started:at,opened:at,profit:-4.2,funding:.8,costs:5}],done:[]};
const reply=(action:string)=>({auto,status:{recording:true,config:{markets:[A,B,K,J],interval_seconds:30,retain_days:30},last:{markets:3,errors:{[J]:"timeout"}},last_at:1,observations:10,from:1,to:2},list:{books:[state]},latest:{frame},scan:{opportunities:[{route:"r",a:A,b:B,policy:"funding",dir:-1,gross_bps:30,fee_bps:19,spread_and_depth_bps:1,network_bps:0,net_bps:10,notional_usd:1000}]},get:{state},equity:{points:[[1,10000],[3600,10012.5]]},events:{events:[{at,kind:"leg_failed",market:B}]},coverage:cover,opportunities:{at,opportunities:[wide],counts:{mismatched:4},coverage:cover}} as Record<string,unknown>)[action];
for(const research of [true,false]) test(`arbitrage ${research?"research":"read"} view is paper only and shows costs`,async()=>{
 const posts:any[]=[];
 const api=(async(method:string,path:string,params:any,body:any)=>{expect(path).toBe(research?"/arbitrage":"/venue-books");if(method==="POST"){posts.push(body);return {}}if(!research)expect(params.action).not.toBe("scan");return reply(params.action)}) as any;
 const node=document.createElement("div");document.body.append(node);root=createRoot(node);
 await act(async()=>{root.render(<VenueBooks api={api} research={research}/>);await new Promise(r=>setTimeout(r,10))});
 expect(node.textContent).toContain("Nothing here can place a real order");
 expect(node.textContent).toContain("bitFlyer (Japan) BTC/JPY (timeout)");
 expect(node.textContent?.includes("Test a pair")).toBe(research);
 expect(node.textContent?.includes("Automatic paper trader")).toBe(research);
 if(research){expect(node.textContent).toContain("After one day");expect(node.textContent).toContain("1: $7.50");expect(node.textContent).toContain("1 of 8");expect(node.textContent).toContain("MEXC USDT");expect(node.textContent).toContain("Close all and stop")}
 const b=Array.from(node.querySelectorAll("button")).find(b=>b.textContent==="pair")!;
 await act(async()=>{b.click();await new Promise(r=>setTimeout(r,10))});
 expect(node.textContent).toContain("$12.50");
 expect(node.textContent).toContain("-$1.50");
 expect(node.textContent).toContain("Leg failed, Hyperliquid BTC/USDC perpetual");
 expect(posts).toEqual([]);
});
test("a price pair starts with cash, coins and return lanes on both venues",()=>{
 const s=buildSpec({a:K,b:J,capital:4000,notional:500,entry:5,fail:0},frame) as any;
 expect(s.policy).toBe("gap");
 expect(s.accounts).toEqual([{venue:"kraken",currency:"USD",amount:2000},{venue:"kraken",currency:"BTC",amount:2},{venue:"bitflyer",currency:"JPY",amount:200000},{venue:"bitflyer",currency:"BTC",amount:2}]);
 expect(s.lanes.length).toBe(4);
 expect(()=>buildSpec({a:K,b:J,capital:4000,notional:500,entry:5,fail:0},null)).toThrow("No current price");
 const one=buildSpec({a:"mexc:spot:BTC-USDT",b:"mexc:perp:BTC-USDT",capital:4000,notional:500,entry:5,fail:0,days:7},null) as any;
 expect([one.policy,one.horizon_hours,one.accounts]).toEqual(["carry",168,[{venue:"mexc",currency:"USDT",amount:8000}]]);
 expect((buildSpec({a:K,b:A,capital:4000,notional:500,entry:5,fail:0},null) as any).accounts).toEqual([{venue:"kraken",currency:"USD",amount:4000},{venue:"binance",currency:"USDT",amount:4000}]);
 expect((buildSpec({a:A,b:B,capital:4000,notional:500,entry:5,fail:0,days:7},null) as any).horizon_hours).toBe(168);
 expect((buildSpec({a:A,b:B,capital:4000,notional:500,entry:5,fail:0},null) as any).accounts.length).toBe(2);
});

test("says when a result is chance or when nothing traded",()=>{
 expect(priceResult(state)).toBeCloseTo(0);
 expect(reading(state)).toBe("");
 const lucky={...state,profit:155};
 expect(reading(lucky)).toContain("chance");
 expect(reading({...state,status:"completed",profit:0,stats:{...state.stats,fills:0}})).toContain("No trade was made");
});

test("a found opportunity explains itself and can start a paper test",async()=>{
 const posts:any[]=[];
 const api=(async(method:string,path:string,params:any,body:any)=>{if(method==="POST"){posts.push(body);return {}}return reply(params.action)}) as any;
 const node=document.createElement("div");document.body.append(node);root=createRoot(node);
 await act(async()=>{root.render(<VenueBooks api={api} research/>)});
 await act(async()=>{await new Promise(r=>setTimeout(r,320))});
 expect(node.textContent).toContain("1,870 coins in 21,710 markets on 2 exchanges");
 expect(node.textContent).toContain("1 exchange lists failed");
 expect(node.textContent).toContain("on $250 only");
 expect(node.textContent).toContain("Left out 4 large gaps");
 const click=async(t:string)=>{const b=Array.from(node.querySelectorAll("button")).find(b=>b.textContent===t)!;await act(async()=>{b.click();await new Promise(r=>setTimeout(r,20))})};
 await click("ABC");
 expect(node.textContent).toContain("+9.00% at today's rates, +1.60% at last week's average");
 await click("Set up a paper test");
 expect(posts.length).toBe(1);
 expect(posts[0].action).toBe("record");
 expect(posts[0].config.markets).toEqual([A,B,K,J,...wide.paper]);
});

test("the price-gap tab shows its own account and sends a scoped stop",async()=>{
 const posts:string[]=[];
 const gap={...auto,capital:3300,profit:7,closed:0,open:[],done:[],config:{...auto.config,max_open:0}};
 const api=(async(method:string,path:string,params:any,body:any)=>{
  if(method==="POST"){posts.push(body.action);return {...gap,enabled:false}}
  return params.action==="gap_auto"?gap:reply(params.action)
 }) as any;
 const node=document.createElement("div");document.body.append(node);root=createRoot(node);
 await act(async()=>{root.render(<VenueBooks api={api} research/>)});
 const click=async(label:string)=>act(async()=>{
  const btn=Array.from(node.querySelectorAll("button")).find(b=>b.textContent===label);
  expect(btn).toBeDefined();btn!.click();
 });
 await click("Price gaps only");
 expect(node.textContent).toContain("Price-gap paper account");
 expect(node.textContent).toContain("$3,300");
 await click("Close gaps and stop this account");
 expect(posts).toEqual(["gap_auto_stop"]);
 await click("Mixed account");
 expect(node.textContent).toContain("Automatic paper trader");
});

test("euro test scores completed trades separately from open gains and controls only its own account",async()=>{
 const posts:any[]=[];
 const euro={...auto,capital:1155,closed:1,open:[],config:{...auto.config,max_open:0,max_gaps:3,notional_usd:350},
  euro:{start:at,end:"2026-01-31T00:00:00Z",period:1,target_eur:200,usd_per_eur:1.155,equity_eur:1234,open_eur:200,realized_eur:34,
   current:{closed:1,wins:1,net_eur:34,costs_eur:4},remaining_eur:166,stress_25_eur:33}};
 const api=(async(method:string,path:string,params:any,body:any)=>{
  if(method==="POST"){posts.push(body);return {...euro,enabled:body.action.endsWith("_start")}}
  return params.action==="eur_gap_auto"?euro:reply(params.action)
 }) as any;
 const node=document.createElement("div");document.body.append(node);root=createRoot(node);
 await act(async()=>{root.render(<VenueBooks api={api} research/>)});
 const click=async(label:string)=>act(async()=>{
  const btn=Array.from(node.querySelectorAll("button")).find(b=>b.textContent===label);
  expect(btn).toBeDefined();btn!.click();
 });
 await click("€1,000 price gaps");
 expect(node.textContent).toContain("€34.00");
 expect(node.textContent).toContain("€166.00");
 expect(node.textContent).toContain("€33.00");
 await click("Close gaps and stop this account");
 await click("Resume €1,000 paper test");
 expect(posts).toEqual([{action:"eur_gap_auto_stop"},{action:"eur_gap_auto_start"}]);
});

test("depth test uses separate controls and reports discovery",async()=>{
 const posts:any[]=[];
 const euro={...auto,depth:{universe:120,distinct:24,complete:7,matches:4,liquid:2,shortlist:["ABC","XYZ"]},capital:1155,closed:1,open:[],config:{...auto.config,max_open:0,max_gaps:3,notional_usd:350},
  euro:{start:at,end:"2026-01-31T00:00:00Z",period:1,target_eur:200,usd_per_eur:1.155,equity_eur:1234,open_eur:200,realized_eur:34,
   current:{closed:1,wins:1,net_eur:34,costs_eur:4},remaining_eur:166,stress_25_eur:33}};
 const api=(async(method:string,path:string,params:any,body:any)=>{
  if(method==="POST"){posts.push(body);return {...euro,enabled:body.action.endsWith("_start")}}
  return params.action==="depth_gap_auto"?euro:reply(params.action)
 }) as any;
 const node=document.createElement("div");document.body.append(node);root=createRoot(node);
 await act(async()=>{root.render(<VenueBooks api={api} research/>)});
 const click=async(label:string)=>act(async()=>{
  const btn=Array.from(node.querySelectorAll("button")).find(b=>b.textContent===label);
  expect(btn).toBeDefined();btn!.click();
 });
 await click("€1,000 depth test");
 expect(node.textContent).toContain("120 shared listings");
 expect(node.textContent).toContain("ABC, XYZ");
 expect(node.textContent).toContain("€166.00");
 expect(node.textContent).toContain("€33.00");
 await click("Close gaps and stop this account");
 await click("Resume €1,000 paper test");
 expect(posts).toEqual([{action:"depth_gap_auto_stop"},{action:"depth_gap_auto_start"}]);
});

test("execution comparison shows both paper ledgers and controls the pair", async()=>{
 const posts:any[]=[];
 const pair=(enabled:boolean)=>Object.fromEntries(["standard","conservative"].map((k,i)=>[k,{...auto,enabled,since:at,open:[],done:[],
   euro:{start:at,end:"2026-01-31T00:00:00Z",period:1,target_eur:200,usd_per_eur:1.155,equity_eur:1020-i,open_eur:0,realized_eur:20-i,
     current:{closed:1,wins:1,net_eur:20-i,costs_eur:4},remaining_eur:180+i,stress_25_eur:19-i}}]));
 let enabled=true;
 const api=(async(method:string,path:string,params:any,body:any)=>{
   if(method==="POST"){posts.push(body);enabled=body.action.endsWith("_start");return pair(enabled)}
   return params.action==="gap_comparison"?pair(enabled):reply(params.action)
 }) as any;
 const node=document.createElement("div");document.body.append(node);root=createRoot(node);
 await act(async()=>{root.render(<VenueBooks api={api} research/>)});
 const click=async(label:string)=>act(async()=>{
   const btn=Array.from(node.querySelectorAll("button")).find(b=>b.textContent===label);
   expect(btn).toBeDefined();btn!.click();
 });
 await click("Compare execution");
 expect(node.textContent).toContain("€180.00");
 expect(node.textContent).toContain("€181.00");
 await click("Stop both paper tests");
 await click("Resume both paper tests");
 expect(posts).toEqual([{action:"gap_comparison_stop"},{action:"gap_comparison_start"}]);
});
