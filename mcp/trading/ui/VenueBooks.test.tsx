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
const reply=(action:string)=>({status:{recording:true,config:{markets:[A,B,K,J],interval_seconds:30,retain_days:30},last:{markets:3,errors:{[J]:"timeout"}},last_at:1,observations:10,from:1,to:2},list:{books:[state]},latest:{frame},scan:{opportunities:[{route:"r",a:A,b:B,policy:"funding",dir:-1,gross_bps:30,fee_bps:19,spread_and_depth_bps:1,network_bps:0,net_bps:10,notional_usd:1000}]},get:{state},equity:{points:[[1,10000],[3600,10012.5]]},events:{events:[{at,kind:"leg_failed",market:B}]}} as Record<string,unknown>)[action];
for(const research of [true,false]) test(`arbitrage ${research?"research":"read"} view is paper only and shows costs`,async()=>{
 const posts:any[]=[];
 const api=(async(method:string,path:string,params:any,body:any)=>{expect(path).toBe(research?"/arbitrage":"/venue-books");if(method==="POST"){posts.push(body);return {}}if(!research)expect(params.action).not.toBe("scan");return reply(params.action)}) as any;
 const node=document.createElement("div");document.body.append(node);root=createRoot(node);
 await act(async()=>{root.render(<VenueBooks api={api} research={research}/>);await new Promise(r=>setTimeout(r,10))});
 expect(node.textContent).toContain("Nothing here can place a real order");
 expect(node.textContent).toContain("bitFlyer (Japan) BTC/JPY (timeout)");
 expect(node.textContent?.includes("Test a pair")).toBe(research);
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
 expect((buildSpec({a:A,b:B,capital:4000,notional:500,entry:5,fail:0},null) as any).accounts.length).toBe(2);
});

test("says when a result is chance or when nothing traded",()=>{
 expect(priceResult(state)).toBeCloseTo(0);
 expect(reading(state)).toBe("");
 const lucky={...state,profit:155};
 expect(reading(lucky)).toContain("chance");
 expect(reading({...state,status:"completed",profit:0,stats:{...state.stats,fills:0}})).toContain("No trade was made");
});
