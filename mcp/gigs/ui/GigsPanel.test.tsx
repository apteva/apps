import { expect, test } from "bun:test";
import { Window } from "happy-dom";
import { minor, money } from "./Financials";

test("money entry and display use the selected currency precision", () => {
  expect(minor("10.001","KWD")).toBe(10001);
  expect(minor("10000","JPY")).toBe(10000);
  expect(() => minor("1.2","JPY")).toThrow();
  expect(money(10000,"JPY")).toBe(new Intl.NumberFormat(undefined,{style:"currency",currency:"JPY"}).format(10000));
});

test("a slow detail cannot redirect cancellation, and library transcripts load on demand", async () => {
  const win = new Window({url:"http://localhost/"});
  Object.assign(win,{SyntaxError});
  const prior = new Map<string,PropertyDescriptor|undefined>();
  for (const key of ["window","document","HTMLElement","Node","fetch"]) {
    prior.set(key,Object.getOwnPropertyDescriptor(globalThis,key));
  }
  Object.assign(globalThis,{window:win,document:win.document,HTMLElement:win.HTMLElement,Node:win.Node});
  const {createRoot}=await import("react-dom/client");
  const {default:Panel}=await import("./GigsPanel");
  const gigs=[{id:1,title:"Gig A",status:"accepted"},{id:2,title:"Gig B",status:"accepted"}];
  const writes:string[]=[];
  let release!:()=>void;
  const blocked=new Promise<void>(resolve=>{release=resolve});
  let mediaReads=0;
  Object.assign(globalThis,{fetch:async(url:string,opts:RequestInit={})=>{
    const u=new URL(url,"http://localhost");
    const path=u.pathname.replace("/api/apps/gigs","");
    if(opts.method==="POST"){writes.push(path);return Response.json({})}
    if(path==="/gigs/2")await blocked;
    if(path==="/gigs")return Response.json({gigs,total:65});
    if(path.startsWith("/gigs/"))return Response.json({gig:gigs[Number(path.split("/").pop())-1]});
    if(path==="/instructions")return Response.json({instructions:[{id:4,name:"Interview",slug:"interview",kind:"audio",current_version:{version:1,status:"active",body:{storage_file_id:91}}}]});
    if(path==="/media"){
      if(!u.searchParams.get("file_id"))return Response.json({connected:true});
      mediaReads++;
      return Response.json({connected:true,storage_install_id:6,file:{name:"interview.wav",content_type:"audio/wav"},media:{description:"Notes",duration_ms:54000},transcript:{status:"ok",language:"en",segments:[{start_ms:2000,text:"Interview begins"}]}});
    }
    return Response.json({financials:{agreements:[],obligations:[]},sites:[],workers:[]});
  }});
  const root=createRoot(document.body.appendChild(document.createElement("main")));
  const button=(label:string)=>Array.from(document.querySelectorAll("button")).find(el=>el.textContent?.includes(label));
  async function waitFor(fn:()=>unknown) {
    for(let i=0;i<100;i++){if(fn())return;await Bun.sleep(10)}
    throw Error("Unexpected panel state " + document.body.textContent);
  }
  async function click(label:string) {
    await waitFor(()=>button(label));
    button(label)!.click();
    await Bun.sleep(20);
  }
  try{
    root.render(<Panel projectId="demo" appName="gigs" installId={1}/>);
    await click("Gig A");
    expect(document.body.textContent).toContain("1–30 of 65");
    await click("Cancel gig");
    await waitFor(()=>button("Confirm cancel"));
    await click("Gig B");
    expect(button("Confirm cancel")).toBeUndefined();
    expect(document.querySelector("section h2")?.textContent).not.toBe("Gig A");
    release();
    await waitFor(()=>document.querySelector("section h2")?.textContent==="Gig B");
    expect(writes).toEqual([]);
    await click("instructions");
    await waitFor(()=>button("Media & transcript"));
    expect(mediaReads).toBe(0);
    await click("Media & transcript");
    await waitFor(()=>document.body.textContent?.includes("Interview begins"));
    expect(mediaReads).toBe(1);
    expect(document.querySelector("audio")?.getAttribute("src")).toContain("install_id=6");
    await click("0:02");
    expect(document.querySelector("audio")?.currentTime).toBe(2);
  }finally{
    release();
    root.unmount();
    await win.happyDOM.abort();
    for(const [key,descriptor] of prior){
      if(descriptor)Object.defineProperty(globalThis,key,descriptor);
      else Reflect.deleteProperty(globalThis,key);
    }
  }
});
