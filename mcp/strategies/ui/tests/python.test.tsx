import {test, expect} from "bun:test";
import {act} from "react";
import {createRoot} from "react-dom/client";
import {PythonLab} from "../PythonLab";
test("Python editor saves a version and only starts a backtest on explicit request",async()=>{
 const div=document.createElement("div");document.body.appendChild(div);
 const root=createRoot(div);
 const calls:any[]=[];
 const example={name:"Sample",version:"abc123",window:4,delay_bars:1,params:{weight:1},source:"def on_bar(ctx):\n    return {}"};
 const api:any=async(m:string,url:string,q:any,body:any)=>{
   expect(url).toBe("/hedge-books");
   if(m==="GET"&&q?.book)return {state:{book:q.book,mode:"history",status:"queued",equity:10000,max_drawdown_pct:0,fills:0,funding:0,fees:0,slippage:0,spec:{capital:10000}}};
   if(m==="GET")return {books:[]};
   if(body.action==="python_library")return {saved:[],examples:[example]};
   if(body.action==="python_studies")return {studies:[]};
   calls.push(body);
   return body.action==="python_save"?{version:example.version,interpreter:"3.14"}:{status:"queued"};
 };
 try{
  await act(async()=>root.render(<PythonLab api={api}/>));
  expect(div.textContent).toContain("Paper only");
  expect(calls).toHaveLength(0);
  const el=div.querySelector("input[placeholder='Unique name']") as HTMLInputElement;
  await act(async()=>{Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value")!.set!.call(el,"test-run");el.dispatchEvent(new Event("input",{bubbles:true}))});
  const btn=Array.from(div.querySelectorAll("button")).find(x=>x.textContent==="Save and backtest")!;
  await act(async()=>btn.click());
  expect(calls.map(x=>x.action)).toEqual(["python_save","backtest"]);
  expect(calls[1].spec.python.version).toBe(example.version);
  expect(calls[1].spec.python.source).toBeUndefined();
 }finally{await act(async()=>root.unmount());div.remove()}
});
