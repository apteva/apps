import {afterEach, beforeAll, expect, test} from "bun:test";
import {Window} from "happy-dom";
import React, {act} from "react";
import type {Root} from "react-dom/client";
let createRoot:typeof import("react-dom/client").createRoot;
import InstancesPanel, {CleanupCommandDialog, CreateDialog, InstanceCard, HostOnboardingDialog, ObjectStorageSection, PublicSSHDialog, presenceText, publicSSHCommand} from "./InstancesPanel";
import {normalizeArchitecture} from "./catalog-state";

const win = new Window({url:"http://localhost"});
let root: Root | undefined;
let container: HTMLDivElement;
const originalFetch = globalThis.fetch;
beforeAll(async () => {
  Object.assign(globalThis, {window:win, document:win.document, navigator:win.navigator, HTMLElement:win.HTMLElement, IS_REACT_ACT_ENVIRONMENT:true});
  createRoot = (await import("react-dom/client")).createRoot;
});
afterEach(async () => {if(root) await act(async()=>root!.unmount()); root=undefined;container?.remove();globalThis.fetch=originalFetch;});
async function render(element: React.ReactNode) {container=document.createElement("div");document.body.append(container);root=createRoot(container);await act(async()=>root!.render(element));}
const response = (body: unknown) => new Response(JSON.stringify(body),{headers:{"Content-Type":"application/json"}});
const params = () => "install_id=1&project_id=test";

test("architecture aliases match across provider catalogs",()=>{expect(normalizeArchitecture("aarch64")).toBe(normalizeArchitecture("arm"));expect(normalizeArchitecture("x86_64")).toBe(normalizeArchitecture("amd64"));expect(normalizeArchitecture("arm")).not.toBe(normalizeArchitecture("x86"));});

test("null disk metrics render without a panel crash",async()=>{
 globalThis.fetch=(async()=>response({metrics:{cpu:{total_pct:0,cores:2},mem:{used_bytes:0,total_bytes:0},disk:null,load:{l1:0,l5:0,l15:0},uptime_s:1,process_count:1}})) as unknown as typeof fetch;
 await render(<InstanceCard inst={{id:1,name:"Null disks",provider:"hetzner",status:"ready",monthly_cost_cents:0} as any} withParams={params} busy={false} onUpgrade={()=>{}} onVolumes={()=>{}} onDestroy={()=>{}}/>);
 expect(container.textContent).toContain("Null disks");
});

test("late catalog responses cannot replace the selected account",async()=>{
 const pending:Array<()=>void>=[];
 globalThis.fetch=(async(input:any)=>{
  const url=new URL(String(input),"http://localhost");
  if(url.pathname.endsWith("instances-providers"))return response({providers:[{provider:"hetzner",connection_id:7,default:true},{provider:"digitalocean",connection_id:8}]});
  const name=url.searchParams.get("provider_connection_id")==="7"?"old-account":"new-account";
  const body=url.pathname.endsWith("server-types")?{server_types:[{name,cores:2,memory_gb:4,disk_gb:40}]}:url.pathname.endsWith("locations")?{locations:[{name:"zone"}]}:url.pathname.endsWith("images")?{images:[{name:"ubuntu"}]}:{capabilities:{storage_classes:[],tiers:[]}};
  if(name==="old-account")return new Promise<Response>(resolve=>pending.push(()=>resolve(response(body))));
  return response(body);
 }) as unknown as typeof fetch;
 await render(<CreateDialog withParams={params} setError={()=>{}} onCreated={()=>{}} onClose={()=>{}}/>);
 const provider=container.querySelector("select")!;
 await act(async()=>{provider.value="8";provider.dispatchEvent(new win.Event("change",{bubbles:true}) as any);});
 expect(container.textContent).toContain("new-account");
 await act(async()=>{pending.forEach(resolve=>resolve());});
 expect(container.textContent).not.toContain("old-account");
 expect(container.textContent).toContain("new-account");
});

test("onboarding resumes an existing registration through the shared endpoint", async () => {
 const calls: Array<{path:string; body:any}> = [];
 const inst = { id: 9, name: 'Home', provider: 'external', status: 'provisioning', monthly_cost_cents: 0, setup: { requested: {baseline:true,docker:true,runtimes:false}, status:'pending',stage:'Connecting',completed:[] } };
 globalThis.fetch=(async(input:any,init:any)=>{
  calls.push({path:String(input),body:init?.body ? JSON.parse(init.body):null});
  return response({instance:inst, authorization:{command:'sudo sh example',public_key:'ssh-ed25519 example'}});
 }) as unknown as typeof fetch;
 await render(<HostOnboardingDialog initial={inst as any} withParams={params} onClose={()=>{}} onChange={()=>{}} />);
 const show = Array.from(container.querySelectorAll('button')).find(b=>b.textContent==='Show connection command')!;
 await act(async()=>{show.click();});
 expect(calls[0].path).toContain('instances-register');
 expect(calls[0].body).toEqual({id:9});
 expect(container.textContent).toContain('sudo sh example');
 const verify = Array.from(container.querySelectorAll('button')).find(b=>b.textContent==='Verify connection')!;
 await act(async()=>{verify.click();});
 expect(calls[1].path).toContain('instances/9/wait-ready');
 expect(calls[1].body).toEqual({async:true});
});

test("setup retry uses wait-ready and sends the selected capabilities", async () => {
 let sent:any;
 const setup={baseline:true,docker:true,runtimes:false};
 globalThis.fetch=(async(_input:any,init:any)=>{sent=JSON.parse(init.body);return response({instance:{id:9,name:'Home',provider:'external',status:'provisioning',setup:{requested:setup,status:'pending',stage:'Connecting',completed:[]}}});}) as unknown as typeof fetch;
 await render(<HostOnboardingDialog initial={{id:9,name:'Home',provider:'external',status:'error',monthly_cost_cents:0,setup:{requested:setup,status:'error',stage:'Docker',completed:['Connecting'],error:'Package unavailable'}} as any} withParams={params} onClose={()=>{}} onChange={()=>{}} />);
 expect(container.textContent).toContain('Package unavailable');
 const retry=Array.from(container.querySelectorAll('button')).find(b=>b.textContent==='Retry setup')!;
 await act(async()=>{retry.click();});
 expect(sent).toEqual({async:true,retry:true,setup});
});


test("bucket setup asks for credentials and rotates only with explicit selection", async () => {
 const item={id:12,name:"Media",provider:"vultr",provider_id:"subscription-1",status:"error",setup:{stage:"cors",error:"Unsupported operation"}};
 const posts:any[]=[];
 globalThis.fetch=(async(_input:any,init:any)=>{
  if(init?.method==="POST"){posts.push(JSON.parse(init.body));return response({object_storage:{...item,status:"ready",setup:{stage:"ready"}},credentials:{endpoint:"https://storage.example.com",access_key_id:"new-key",secret_access_key:"returned-secret"}});}
  return response({object_storages:[item]});
 }) as unknown as typeof fetch;
 await render(<ObjectStorageSection withParams={params} setError={()=>{}} refresh={0}/>);
 const retry=Array.from(container.querySelectorAll("button")).find(button=>button.textContent==="Retry setup")!;
 await act(async()=>retry.click());
 expect(posts).toEqual([]);
 expect(container.querySelector('input[type="password"]')).not.toBeNull();
 const checkbox=container.querySelector('input[type="checkbox"]') as HTMLInputElement;
 await act(async()=>checkbox.click());
 const submit=Array.from(container.querySelectorAll("button")).find(button=>button.textContent==="Run bucket setup")!;
 await act(async()=>submit.click());
 expect(posts).toEqual([{id:12,setup:{cors_origins:[]},rotate_credentials:true}]);
 expect(container.textContent).toContain("returned-secret");
 expect(container.textContent).not.toContain("S3 connection");
});

test("historical CPU spikes remain visible and incident detail loads",async()=>{
 const {MonitoringHistory}=await import("./MonitoringHistory");const now=Date.now();const event={id:"spike-1",start:now-60000,end:now-1000,peak:100,peak_at:now-59000,core_peak:100,reason:"CPU ≥90%"};
 const calls:string[]=[];
 globalThis.fetch=(async(input:any)=>{const path=String(input);calls.push(path);
  if(path.includes("incident_id="))return response({incident:{...event,recordings:[{time:now-60000,cpu:10,core:10,memory:20,interval_ms:250},{time:now-59750,cpu:100,core:100,memory:20,interval_ms:250}],processes:[{pid:42,name:"worker",cpu_pct:99,memory_bytes:1024}]}});
  if(path.includes("/metrics/incidents"))return response({incidents:[event]});
  if(path.includes("/monitoring"))return response({monitoring:{enabled:false,state:"disabled"}});
  return response({points:[{time:now-60000,step_ms:60000,observed_ms:60000,values:{cpu:{sum:600000,observed_ms:60000,min:10,max:100,peak_at:now-59000},core:{sum:600000,observed_ms:60000,min:10,max:100,peak_at:now-59000}}}],resolution:"1m",from:now-3600000,to:now,monitoring:{enabled:true,state:"running",version:"0.6.0"}});
 }) as unknown as typeof fetch;
 await render(<MonitoringHistory id={8} withParams={params}/>);
 expect(container.textContent).toContain("Peak 100.0%");expect(container.querySelector('svg title')?.textContent).toContain("100.0% CPU");
 const incident=Array.from(container.querySelectorAll("button")).find(button=>button.textContent?.includes("CPU ≥90%"))!;
 await act(async()=>incident.click());expect(calls.some(path=>path.includes("incident_id=spike-1"))).toBe(true);expect(container.textContent).toContain("worker · PID 42");expect(container.querySelectorAll("svg").length).toBe(2);
 const disable=Array.from(container.querySelectorAll("button")).find(button=>button.textContent==="Disable monitoring")!;await act(async()=>disable.click());expect(calls.some(path=>path.includes("/monitoring"))).toBe(true);
});

test("history paths do not bridge outages and averages use observed coverage",async()=>{
 const {chartPath,metricAverage}=await import("./MonitoringHistory");
 const point=(time:number)=>({time,step_ms:1000,observed_ms:1000,values:{cpu:{sum:10000,observed_ms:1000,min:10,max:100,peak_at:time}}});
 const path=chartPath([point(0),point(1000),point(5000)],"cpu",true,0,6000);
 expect(path.match(/M/g)?.length).toBe(2);expect(path.match(/L/g)?.length).toBe(1);
 const p=point(0);p.observed_ms=500;p.values.cpu.observed_ms=100;p.values.cpu.sum=1000;expect(metricAverage(p,"cpu")).toBe(10);
});

test("I/O wait history shows weighted averages, original peaks and incident samples",async()=>{
 const {MonitoringHistory}=await import("./MonitoringHistory");const now=Date.now();
 const event={id:"io-spike",start:now-60000,end:now-1000,peak:10,core_peak:20,reason:"Memory pressure or I/O wait for 1s"};
 const peakAt=now-59250;
 globalThis.fetch=(async(input:any)=>{const path=String(input);
  if(path.includes("incident_id="))return response({incident:{...event,recordings:[{time:now-60000,cpu:10,core:20,iowait:0,interval_ms:250},{time:peakAt,cpu:10,core:20,iowait:35,interval_ms:250}]}});
  if(path.includes("/metrics/incidents"))return response({incidents:[event]});
  return response({points:[
   {time:now-60000,step_ms:60000,observed_ms:10000,values:{iowait:{sum:100000,observed_ms:10000,min:0,max:30,peak_at:peakAt}}},
   {time:now-30000,step_ms:1000,observed_ms:1000,values:{iowait:{sum:0,observed_ms:1000,min:0,max:0,peak_at:now-30000}}},
  ],resolution:"1m",from:now-3600000,to:now,monitoring:{enabled:true,state:"running",version:"0.6.3"}});
 }) as unknown as typeof fetch;
 await render(<MonitoringHistory id={6} withParams={params}/>);
 const chart=container.querySelector('svg[aria-label="I/O wait average and recorded peaks over time"]')!;
 expect(chart).not.toBeNull();expect(chart.querySelectorAll("path").length).toBe(2);
 expect(chart.querySelector("title")?.textContent).toContain(`30.00% I/O wait peak at ${new Date(peakAt).toLocaleString()}`);
 expect(chart.querySelectorAll("title")[1].textContent).toContain("0.00% I/O wait peak");
 expect(container.textContent).toContain("Average 9.09% · Peak 30.00%");
 const incident=Array.from(container.querySelectorAll("button")).find(b=>b.textContent?.includes(event.reason))!;
 await act(async()=>incident.click());
 expect(container.querySelectorAll('svg[aria-label="I/O wait average and recorded peaks over time"]').length).toBe(2);
 expect(container.textContent).toContain("Average 17.50% · Peak 35.00%");
});

test("missing I/O wait observations are not shown as zero",async()=>{
 const {MonitoringHistory}=await import("./MonitoringHistory");const now=Date.now();
 globalThis.fetch=(async(input:any)=>String(input).includes("/metrics/incidents")?response({incidents:[]}):response({points:[{time:now-1000,step_ms:1000,observed_ms:1000,values:{}}],from:now-3600000,to:now,resolution:"1s",monitoring:{enabled:true,state:"running"}})) as unknown as typeof fetch;
 await render(<MonitoringHistory id={6} withParams={params}/>);
 expect(container.textContent).toContain("No I/O wait observations in this range.");
 expect(container.querySelector('svg[aria-label="I/O wait average and recorded peaks over time"]')).toBeNull();
});

test("chart hover shows weighted values and original peak times across the plot",async()=>{
 const {MetricHistoryChart}=await import("./MonitoringHistory");
 const time=Date.now()-60000,peakAt=time+3750;
 const aggregate=(sum:number,max:number)=>({sum,observed_ms:1000,min:0,max,peak_at:peakAt});
 const points=[{time,step_ms:60000,observed_ms:1000,values:{cpu:aggregate(12345,87.6),core:aggregate(0,99.9),memory:aggregate(23456,30)}}];
 await render(<MetricHistoryChart kind="cpu" points={points} from={time} to={time+60000}/>);
 const svg=container.querySelector("svg")!;
 svg.getBoundingClientRect=()=>({left:100,width:1600,height:135} as DOMRect);
 await act(async()=>{svg.dispatchEvent(new win.PointerEvent("pointermove",{clientX:530,clientY:10,bubbles:true,pointerType:"mouse"}) as any);});
 const tooltip=container.querySelector('[role="tooltip"]')!;
 expect(tooltip.textContent).toContain("CPU average: 12.3%");
 expect(tooltip.textContent).toContain(`CPU peak: 87.6% at ${new Date(peakAt).toLocaleString()}`);
 expect(tooltip.textContent).toContain("Busiest core peak: 99.9%");expect(tooltip.textContent).toContain("Memory average: 23.5%");
 expect(tooltip.textContent).toContain("Partial observations: 2% coverage");
 expect(svg.getAttribute("aria-describedby")).toBe(tooltip.id);
 await act(async()=>{svg.dispatchEvent(new win.PointerEvent("pointerout",{bubbles:true,pointerType:"mouse"}) as any);});
 expect(container.querySelector('[role="tooltip"]')===null).toBe(true);
});

test("hover leaves outages empty while keyboard and touch expose zero I/O wait",async()=>{
 const {MetricHistoryChart}=await import("./MonitoringHistory");
 const aggregate=(value:number,time:number)=>({sum:value*1000,observed_ms:1000,min:value,max:value,peak_at:time+250});
 const points=[{time:0,step_ms:1000,observed_ms:1000,values:{iowait:aggregate(0,0)}},{time:5000,step_ms:1000,observed_ms:1000,values:{iowait:aggregate(10,5000)}}];
 await render(<MetricHistoryChart kind="iowait" points={points} from={0} to={6000} max={10}/>);
 const svg=container.querySelector("svg")!;svg.getBoundingClientRect=()=>({left:0,width:800,height:135} as DOMRect);
 await act(async()=>{svg.dispatchEvent(new win.PointerEvent("pointermove",{clientX:20+760*2/6,bubbles:true,pointerType:"mouse"}) as any);});
 expect(container.querySelector('[role="tooltip"]')===null).toBe(true);
 await act(async()=>{svg.dispatchEvent(new win.KeyboardEvent("keydown",{key:"Home",bubbles:true}) as any);});
 expect(container.querySelector('[role="tooltip"]')?.textContent).toContain("I/O wait average: 0.00%");
 await act(async()=>{svg.dispatchEvent(new win.KeyboardEvent("keydown",{key:"ArrowRight",bubbles:true}) as any);});
 expect(container.querySelector('[role="tooltip"]')?.textContent).toContain("I/O wait peak: 10.00%");
 await act(async()=>{svg.dispatchEvent(new win.KeyboardEvent("keydown",{key:"Escape",bubbles:true}) as any);});
 expect(container.querySelector('[role="tooltip"]')===null).toBe(true);
 await act(async()=>{svg.dispatchEvent(new win.PointerEvent("pointerdown",{clientX:20,bubbles:true,pointerType:"touch"}) as any);svg.dispatchEvent(new win.PointerEvent("pointerout",{bubbles:true,pointerType:"touch"}) as any);});
 expect(container.querySelector('[role="tooltip"]')?.textContent).toContain("I/O wait peak: 0.00%");
});

test("chart pointer mapping handles letterboxing and missing series stay missing",async()=>{
 const {MetricHistoryChart,pointerChartTime}=await import("./MonitoringHistory");
 expect(pointerChartTime(520,{left:100,width:1600,height:135},0,6000)).toBe(0);
 expect(pointerChartTime(1280,{left:100,width:1600,height:135},0,6000)).toBe(6000);
 expect(pointerChartTime(100,{left:100,width:1600,height:135},0,6000)).toBeUndefined();
 expect(pointerChartTime(20,{left:0,width:0,height:0},0,6000)).toBeUndefined();
 await render(<MetricHistoryChart kind="cpu" from={0} to={1000} points={[{time:0,step_ms:1000,observed_ms:1000,values:{cpu:{sum:0,observed_ms:1000,min:0,max:0,peak_at:0}}}]}/>);
 const svg=container.querySelector("svg")!;
 await act(async()=>{svg.dispatchEvent(new win.KeyboardEvent("keydown",{key:"Home",bubbles:true}) as any);});
 expect(container.querySelector('[role="tooltip"]')?.textContent).toContain("CPU average: 0.0%");
 expect(container.querySelector('[role="tooltip"]')?.textContent).toContain("Memory average: No observation");
});

test("generic catalog shows bare metal and unavailable offers, and requires diskless boot storage",async()=>{
 globalThis.fetch=(async(input:any)=>{
  const path=String(input);
  if(path.includes("instances-providers"))return response({providers:[{provider:"vultr",connection_id:7,default:true}]});
  if(path.includes("server-types"))return response({server_types:[
   {name:"diskless",cores:4,memory_gb:16,disk_gb:0,monthly_price_usd:10,resource_class:"virtual",available:true,configurable_boot:true,requires_boot_storage:true,boot_storage:[{storage_class:"block",provider_type:"high_perf",allowed_tiers:["performance"]}]},
   {name:"physical",cores:8,memory_gb:32,disk_gb:480,monthly_price_usd:100,resource_class:"bare_metal",platform:"linux",available:true,configurable_boot:false},
   {name:"gpu-unavailable",available:false,unavailable_reason:"No available regions reported by Vultr"},
  ]});
  if(path.includes("locations"))return response({locations:[{name:"cdg"}]});
  if(path.includes("images"))return response({images:[{name:"2284",description:"Ubuntu",architecture:"x86"}]});
  return response({capabilities:{boot_size_configurable:true,storage_classes:["local","block"],tiers:[{name:"local",storage_class:"local",provider_type:"local"},{name:"balanced",storage_class:"block",provider_type:"storage_opt"},{name:"performance",storage_class:"block",provider_type:"high_perf"}]}});
 }) as unknown as typeof fetch;
 await render(<CreateDialog withParams={params} setError={()=>{}} onCreated={()=>{}} onClose={()=>{}}/>);
 expect(container.textContent).toContain("required for this diskless plan; billed separately");
 const custom=Array.from(container.querySelectorAll('input[type="checkbox"]')).find(e=>e.parentElement?.textContent?.includes("Custom boot volume")) as HTMLInputElement;
 expect(custom.checked).toBe(true);expect(custom.disabled).toBe(true);
 const storage=container.querySelector('select[aria-label="Boot storage class"]') as HTMLSelectElement;
 expect(storage.value).toBe("block");
 expect(container.textContent).toContain("physical cores");
 expect(container.textContent).not.toContain("Mac mini bare metal");
 const unavailable=container.querySelector('option[value="gpu-unavailable"]') as HTMLOptionElement;expect(unavailable.disabled).toBe(true);
 const sizes=container.querySelector('option[value="physical"]')!.parentElement as HTMLSelectElement;
 await act(async()=>{sizes.value="physical";sizes.dispatchEvent(new win.Event("change",{bubbles:true}) as any);});
 expect(container.querySelector('select[aria-label="Boot storage class"]')).toBeNull();
});

test("Clouding creation shows fractional vCPU allocation and Barcelona",async()=>{
 globalThis.fetch=(async(input:any)=>{
  const path=new URL(String(input),"http://localhost").pathname;
  if(path.endsWith("instances-providers"))return response({providers:[{provider:"clouding",connection_id:7,default:true}]});
  if(path.endsWith("server-types"))return response({server_types:[{name:"0.5x1",cores:0,vcpus:0.5,memory_gb:1,disk_gb:0,price_known:false,configurable_boot:true,requires_boot_storage:true,available_in:["barcelona"]}]});
  if(path.endsWith("locations"))return response({locations:[{name:"barcelona",city:"Barcelona",country:"ES"}]});
  if(path.endsWith("images"))return response({images:[{name:"ubuntu",description:"Ubuntu 24.04",architecture:"x86",platform:"linux"}]});
  return response({capabilities:{boot_size_configurable:true,storage_classes:["block"],tiers:[{name:"balanced",provider_type:"ssd"}]}});
 }) as unknown as typeof fetch;
 await render(<CreateDialog withParams={params} setError={()=>{}} onCreated={()=>{}} onClose={()=>{}}/>);
 expect(container.textContent).toContain("0.5 vCPU");
 expect(container.textContent).toContain("Barcelona");
 expect(container.textContent).not.toContain("$0.00/mo");
});

test("OVH contracts require review and reuse the reviewed payload for purchase",async()=>{
 const posts:Array<{path:string;body:any}>=[];let created=0;
 const size='ovh/vps/plan-1';
 globalThis.fetch=(async(input:any,init:any)=>{
  const path=String(input);
  if(init?.method==='POST'){
   posts.push({path,body:JSON.parse(init.body)});
   if(path.includes('instances-quote'))return response({quote_id:'quote-1',status:'quoted',expires_at:new Date(Date.now()+60000).toISOString(),quote:{prices:{withTax:{value:14.52,currencyCode:'EUR'},withoutTax:{value:12,currencyCode:'EUR'},tax:{value:2.52,currencyCode:'EUR'}},details:[{description:'VPS setup and first month',totalPrice:{value:14.52,currencyCode:'EUR'}}],contracts:[{name:'OVH VPS terms',content:'Contract terms',url:'https://www.ovhcloud.com/terms'}]}});
   return response({instance:{id:9}});
  }
  if(path.includes('instances-providers'))return response({providers:[{provider:'ovhcloud',connection_id:7,default:true}]});
  if(path.includes('server-types'))return response({server_types:[{name:size,cores:2,memory_gb:4,disk_gb:80,resource_class:'virtual',available_in:['ovh/vps/MAD'],configurable_boot:false,ovh_offer:{product:'vps',plan_code:'plan-1',configurations:[],addon_families:[{name:'os',required:true,exclusive:true,default:'linux',options:['linux']}],prices:[{mode:'default',duration:'P1M',amount:12,currency:'EUR'}],options:{linux:{description:'Linux operating system'}}}}]});
  if(path.includes('locations'))return response({locations:[{name:'ovh/vps/MAD'}]});
  if(path.includes('images'))return response({images:[{name:'ovh-vps/Ubuntu 24.04',resource_class:'virtual',compatible_types:[size]}]});
  return response({capabilities:{storage_classes:[],tiers:[]}});
 }) as typeof fetch;
 await render(<CreateDialog withParams={params} onCreated={()=>created++} onClose={()=>{}} setError={()=>{}}/>);
 const name=container.querySelector('input[type="text"]') as HTMLInputElement;
 await act(async()=>{const setter=Object.getOwnPropertyDescriptor(win.HTMLInputElement.prototype,'value')!.set!;setter.call(name,'Madrid VPS');name.dispatchEvent(new win.Event('input',{bubbles:true}) as any);});
 if(!(container.querySelector('button[type="submit"]') as HTMLButtonElement).disabled){
  await act(async()=>container.querySelector('form')!.dispatchEvent(new win.Event('submit',{bubbles:true,cancelable:true}) as any));
  expect(posts).toHaveLength(1);expect(posts[0].path).toContain('instances-quote');expect(created).toBe(0);
  expect(container.textContent).toContain('14.52 EUR');expect(container.textContent).toContain('OVH VPS terms');expect(container.textContent).toContain('Place order');
  await act(async()=>container.querySelector('form')!.dispatchEvent(new win.Event('submit',{bubbles:true,cancelable:true}) as any));
  expect(posts).toHaveLength(2);expect(posts[1].body.ovh.quote_id).toBe('quote-1');expect(posts[1].body.ovh.request_key).toBe(posts[0].body.ovh.request_key);expect(created).toBe(1);
 } else { throw new Error('Name change did not enable the order review form'); }
});

test("OVH cancellation sends its email token only in a POST and clears it",async()=>{
 let sent:any;let url='';
 globalThis.fetch=(async(input:any,init:any)=>{url=String(input);sent=init?.body?JSON.parse(init.body):undefined;return response({order:{status:'termination_pending'},message:'OVH service still exists'});}) as typeof fetch;
 await render(<InstanceCard inst={{id:9,name:'OVH host',provider:'ovhcloud',size:'ovh/vps/p',status:'destroying',monthly_cost_cents:0} as any} withParams={params} busy={false} onUpgrade={()=>{}} onVolumes={()=>{}} onDestroy={()=>{}}/>);
 const field=container.querySelector('input[type="password"]') as HTMLInputElement;
 await act(async()=>{const setter=Object.getOwnPropertyDescriptor(win.HTMLInputElement.prototype,'value')!.set!;setter.call(field,'email-secret');field.dispatchEvent(new win.Event('input',{bubbles:true}) as any);});
 const button=Array.from(container.querySelectorAll('button')).find(b=>b.textContent==='Confirm OVH cancellation')!;
 await act(async()=>button.click());
 expect(sent).toEqual({id:9,action:'confirm_termination',token:'email-secret'});expect(url).not.toContain('email-secret');expect(field.value).toBe('');expect(container.textContent).toContain('OVH service still exists');
});

test("a Mac behind a router registers with a reverse tunnel and no Docker", async () => {
 let sent:any;
 globalThis.fetch=(async(_input:any,init:any)=>{sent=JSON.parse(init.body);return response({instance:{id:12,name:'Studio',provider:'external',status:'provisioning',platform:'macos',connect_mode:'reverse_tunnel',monthly_cost_cents:0},authorization:{command:'sudo sh tunnel',public_key:'ssh-ed25519 k'}});}) as unknown as typeof fetch;
 await render(<HostOnboardingDialog withParams={params} onClose={()=>{}} onChange={()=>{}} />);
 const setValue=async(el:HTMLInputElement|HTMLSelectElement,value:string)=>{await act(async()=>{const proto=el instanceof win.HTMLSelectElement?win.HTMLSelectElement.prototype:win.HTMLInputElement.prototype;Object.getOwnPropertyDescriptor(proto,'value')!.set!.call(el,value);el.dispatchEvent(new win.Event(el.tagName==='SELECT'?'change':'input',{bubbles:true}) as any);});};
 const [machine,connect]=Array.from(container.querySelectorAll('select')) as HTMLSelectElement[];
 await setValue(container.querySelector('input')!,'Studio');
 await setValue(machine,'macos');
 const vpnOption=Array.from(connect.options).find(o=>o.value==='vpn')!;
 expect(vpnOption.disabled).toBe(true);
 await setValue(connect,'reverse_tunnel');
 expect(container.textContent).toContain('behind a router');
 expect(container.textContent).not.toContain('SSH address');
 expect(container.textContent).not.toContain('Docker engine');
 expect(container.textContent).toContain('Machine SSH port');
 const apps=Array.from(container.querySelectorAll('label')).find(l=>l.textContent?.includes('Run Apteva apps on this Mac'))!.querySelector('input')!;
 await act(async()=>{apps.click();});
 const register=Array.from(container.querySelectorAll('button')).find(b=>b.textContent==='Register server')!;
 expect(register.disabled).toBe(false);
 await act(async()=>{register.click();});
 expect(sent).toMatchObject({name:'Studio',connect:'reverse_tunnel',platform:'macos',ssh_port:22,setup:{docker:false,apps:true}});
 expect(sent.ssh_host).toBeUndefined();
 expect(container.textContent).toContain('tunnel key');
 expect(container.textContent).toContain('Remote Login');
});

test("machine list shows online status", async () => {
 const now=Date.parse('2026-11-17T12:00:00Z');
 expect(presenceText({connected:true},now)).toBe('online');
 expect(presenceText({connected:false},now)).toBe('never reached');
 expect(presenceText({connected:false,last_seen_at:'2026-11-17T11:55:00Z'},now)).toBe('offline · seen 5m ago');
 globalThis.fetch=(async()=>response({metrics:null})) as unknown as typeof fetch;
 await render(<InstanceCard inst={{id:3,name:'Mac',provider:'external',status:'ready',connect_mode:'reverse_tunnel',ssh_host:'127.0.0.1',ssh_port:22004,connected:true,monthly_cost_cents:0} as any} withParams={params} busy={false} onUpgrade={()=>{}} onVolumes={()=>{}} onDestroy={()=>{}}/>);
 expect(container.textContent).toContain('online');
 expect(container.textContent).toContain('reverse tunnel · port 22004');
});

test("public SSH turns on with allowed sources and shows the customer command", async () => {
 expect(publicSSHCommand({ssh_user:'apteva',public_ssh:{enabled:true,host:'tunnel.example.com',port:23001}})).toBe('ssh -p 23001 apteva@tunnel.example.com');
 expect(publicSSHCommand({ssh_user:'apteva',public_ssh:{enabled:false}})).toBe('');
 let sent:any, path='';
 globalThis.fetch=(async(input:any,init:any)=>{path=new URL(String(input),'http://localhost').pathname;sent=JSON.parse(init.body);return response({public_ssh:{enabled:true,host:'tunnel.example.com',port:23001,allowed_cidrs:['203.0.113.7/32'],max_connections:5,firewall:'ufw'}});}) as unknown as typeof fetch;
 await render(<PublicSSHDialog inst={{id:4,name:'Studio',provider:'external',status:'ready',connect_mode:'reverse_tunnel',ssh_user:'apteva',monthly_cost_cents:0} as any} withParams={params} onClose={()=>{}} onChange={()=>{}}/>);
 const [sources,max]=Array.from(container.querySelectorAll('input')) as HTMLInputElement[];
 const setValue=async(el:HTMLInputElement,value:string)=>{await act(async()=>{Object.getOwnPropertyDescriptor(win.HTMLInputElement.prototype,'value')!.set!.call(el,value);el.dispatchEvent(new win.Event('input',{bubbles:true}) as any);});};
 await setValue(sources,'203.0.113.7, 198.51.100.0/24');
 await setValue(max,'5');
 await act(async()=>{Array.from(container.querySelectorAll('button')).find(b=>b.textContent==='Turn on')!.click();});
 expect(path).toBe('/api/apps/instances/api/instances/4/public-ssh');
 expect(sent).toEqual({enabled:true,allowed_cidrs:['203.0.113.7','198.51.100.0/24'],max_connections:5});
 expect(container.textContent).toContain('ssh -p 23001 apteva@tunnel.example.com');
 expect(container.textContent).toContain('opened in ufw');
 expect(container.textContent).toContain('Turn off');
});

test("paused public SSH is shown and can be resumed", async () => {
 const paused={enabled:true,paused:true,host:'tunnel.example.com',port:23001,max_connections:5};
 const inst={id:4,name:'Studio',provider:'external',status:'ready',connect_mode:'reverse_tunnel',ssh_user:'apteva',monthly_cost_cents:0,public_ssh:paused} as any;
 expect(publicSSHCommand(inst)).toBe('');
 globalThis.fetch=(async()=>response({metrics:null})) as unknown as typeof fetch;
 await render(<InstanceCard inst={inst} withParams={params} busy={false} onUpgrade={()=>{}} onVolumes={()=>{}} onDestroy={()=>{}} onPublicSSH={()=>{}}/>);
 expect(container.textContent).toContain('Public SSH paused');
 expect(container.textContent).toContain('tunnel.example.com:23001 · paused');
 const calls:any[]=[]; let fail=true;
 globalThis.fetch=(async(input:any,init:any)=>{calls.push([new URL(String(input),'http://localhost').pathname,JSON.parse(init.body)]);return fail?new Response('public SSH stays paused: port in use',{status:409}):response({public_ssh:{...paused,paused:undefined}});}) as unknown as typeof fetch;
 await render(<PublicSSHDialog key="dialog" inst={inst} withParams={params} onClose={()=>{}} onChange={()=>{}}/>);
 expect(container.textContent).toContain('Paused: tunnel.example.com:23001');
 const resume=()=>Array.from(container.querySelectorAll('button')).find(b=>b.textContent==='Resume');
 await act(async()=>{resume()!.click();});
 expect(calls[0]).toEqual(['/api/apps/instances/api/instances/4/public-ssh/pause',{paused:false}]);
 expect(container.textContent).toContain('public SSH stays paused: port in use');
 fail=false;
 await act(async()=>{resume()!.click();});
 expect(container.textContent).toContain('On: tunnel.example.com:23001');
 expect(container.textContent).toContain('ssh -p 23001 apteva@tunnel.example.com');
 expect(resume()).toBeUndefined();
});

test("removing a machine shows its cleanup command", async () => {
 await render(<CleanupCommandDialog name="Studio" command="sudo sh cleanup" onClose={()=>{}}/>);
 expect(container.textContent).toContain('Studio was removed');
 expect(container.textContent).toContain('sudo sh cleanup');
});


test("runtime storage shows live byte and package thresholds and recovers on refresh", async () => {
  const snapshot = {
    used_bytes: 0, max_bytes: 2147483648, package_count: 103, max_packages: 128,
    sealed_count: 101, incomplete_count: 2, disk_available_bytes: 4294967296 as number | null, reserve_bytes: 268435456,
  };
  const urls: string[] = [];
  globalThis.fetch = (async (input: any) => {
    const url = String(input);
    if (!url.includes("instances-artifact-store")) return response({ instances: [] });
    urls.push(url);
    return response(snapshot);
  }) as unknown as typeof fetch;
  await render(<InstancesPanel appName="instances" installId={40} projectId="demo" />);
  const button = (label: string) => Array.from(container.querySelectorAll("button")).find(b => b.textContent?.startsWith(label))!;
  expect(urls[0]).toContain("install_id=40");
  expect(urls[0]).toContain("project_id=demo");
  expect(button("Runtime storage").querySelector('[aria-label="Storage warning"]')).toBeTruthy();
  await act(async () => button("Runtime storage").click());
  expect(container.textContent).toContain("0 B / 2 GiB");
  expect(container.textContent).toContain("103 / 128");
  expect(container.textContent).toContain("Approaching limit");
  expect(container.textContent).toContain("Incomplete uploads2");
  snapshot.package_count = 2;
  snapshot.used_bytes = Math.ceil(0.95 * snapshot.max_bytes);
  snapshot.disk_available_bytes = null;
  await act(async () => button("Refresh").click());
  expect(container.textContent).toContain("Almost full");
  expect(container.textContent).toContain("Disk space could not be checked");
  snapshot.used_bytes = snapshot.max_bytes * 2;
  snapshot.disk_available_bytes = 0;
  await act(async () => button("Refresh").click());
  expect(container.textContent).toContain("Limit reached");
  expect(container.textContent).toContain("reached its reserve");
  expect(container.querySelector('[aria-label="Package storage"]')?.getAttribute("aria-valuenow")).toBe("100");
  snapshot.used_bytes = 0;
  snapshot.disk_available_bytes = 4294967296;
  await act(async () => button("Refresh").click());
  expect(button("Runtime storage").querySelector('[aria-label="Storage warning"]')).toBeNull();
});
