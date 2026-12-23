import {expect,test} from 'bun:test';
import type {AppHandle} from '@apteva/web-sdk';
import {RuntimeTelephonyTransport} from '../src/runtime-transport';

function fixture(endpoint='https://voice.example/runtime-browser'){
 const calls:Array<{path:string;body?:any}>=[];
 const app={name:'telephony',projectId:'project-a',installId:42,mcpURL:()=> 'https://management.example/api/apps/telephony/_install/42/mcp',
  get:async(path:string)=>{calls.push({path});return {managed:true,browser_api_base:endpoint,generation:1};},
  post:async(path:string,body:any)=>{calls.push({path,body});return {token:'scoped-browser-credential',expires_at:Math.floor(Date.now()/1000)+300,endpoint};},
  subscribe:()=>({close(){}}),
 } as unknown as AppHandle;
 return {app,calls};
}
test('direct requests use discovered endpoint and scoped credentials, with refresh sharing',async()=>{
 const f=fixture(),sent:Array<{url:URL;init:RequestInit}>=[];
 const transport=new RuntimeTelephonyTransport(f.app,'direct',(async(input: RequestInfo | URL, init?: RequestInit)=>{sent.push({url:new URL(String(input)),init:init!});return Response.json({ok:true});}) as unknown as typeof fetch);
 await Promise.all([transport.request('GET','/calls'),transport.request('POST','/softphone/place',{to:'+12025550100'})]);
 expect(f.calls.filter(x=>x.path==='/runtime-endpoints')).toHaveLength(1);
 expect(f.calls.filter(x=>x.path==='/runtime-browser-bootstrap')).toHaveLength(1);
 expect(f.calls.at(-1)?.body.origin).toBe('https://management.example');
 for(const request of sent){expect(request.url.origin).toBe('https://voice.example');expect(request.url.searchParams.get('project_id')).toBe('project-a');expect(new Headers(request.init.headers).get('Authorization')).toBe('Bearer scoped-browser-credential');expect(request.init.credentials).toBe('omit');expect(request.init.redirect).toBe('error');}
 const main=new URL('https://management.example/api/apps/telephony/_install/42/softphone/media/call-a/media-secret?session_generation=session-a');
 expect(transport.mediaURL(main).href).toBe('https://voice.example/runtime-browser/softphone/media/call-a/media-secret?session_generation=session-a');
});
test('legacy proxy request initiates synchronously and does not discover or delegate',async()=>{
 const f=fixture();let started=false;f.app.get=async()=>{started=true;return {ok:true} as any;};
 const transport=new RuntimeTelephonyTransport(f.app,'proxy');const result=transport.request('GET','/calls');expect(started).toBe(true);await result;expect(f.calls).toHaveLength(0);
});
test('discovery rejects credential-bearing, insecure and unrelated ingress paths',async()=>{
 for(const endpoint of ['http://voice.example/runtime-browser','https://user:secret@voice.example/runtime-browser','https://voice.example/runtime-browser?token=x','https://voice.example/arbitrary']){
  const f=fixture(endpoint),transport=new RuntimeTelephonyTransport(f.app,'direct');await expect(transport.prepare()).rejects.toThrow();expect(f.calls.some(c=>c.path==='/runtime-browser-bootstrap')).toBe(false);
 }
});
test('authorization failure never retries call creation through proxy',async()=>{
 const f=fixture(),transport=new RuntimeTelephonyTransport(f.app,'direct',(async()=>new Response('',{status:403})) as unknown as typeof fetch);
 await expect(transport.request('POST','/softphone/place',{idempotency_key:'same-call'})).rejects.toMatchObject({status:403});
 expect(f.calls.map(x=>x.path)).toEqual(['/runtime-endpoints','/runtime-browser-bootstrap']);
});
test('direct SSE uses bearer headers, bounded events and normal cleanup',async()=>{
 const f=fixture(),seen:any[]=[];
 const transport=new RuntimeTelephonyTransport(f.app,'direct',(async(_input: RequestInfo | URL, init?: RequestInit)=>{expect(new Headers(init?.headers).get('Authorization')).toBe('Bearer scoped-browser-credential');return new Response('data: {"type":"calls.changed"}\n\n',{headers:{'Content-Type':'text/event-stream'}});}) as unknown as typeof fetch);
 const watch=transport.subscribe('/calls/events',e=>seen.push(e));
 for(let i=0;i<30&&!seen.length;i++)await Bun.sleep(5);
 watch.close();expect(seen).toEqual([{type:'calls.changed'}]);
});

test('backend can separate browser PCM media and WebRTC signaling ingress',async()=>{
 const f=fixture();
 f.app.get=async()=>({managed:true,browser_api_base:'https://voice.example/runtime-browser',browser_media_base:'https://pcm.example/runtime-browser',browser_signaling_base:'https://rtc.example/runtime-browser'}) as any;
 const transport=new RuntimeTelephonyTransport(f.app,'direct');await transport.prepare();
 const original=new URL('https://management.example/api/apps/telephony/_install/42/softphone/media/call-a/media-secret');
 expect(transport.mediaURL(original,'websocket').origin).toBe('https://pcm.example');
 expect(transport.mediaURL(original,'webrtc').origin).toBe('https://rtc.example');
 expect(transport.mediaURL(original,'auto').origin).toBe('https://rtc.example');
});
test('direct SSE retries transient reads and stops retrying when closed',async()=>{
 const f=fixture();let reads=0;const seen:any[]=[];
 const transport=new RuntimeTelephonyTransport(f.app,'direct',(async()=>{reads++;return reads===1?new Response('',{status:503}):new Response('data: {"type":"calls.changed"}\n\n');}) as unknown as typeof fetch);
 let watch:{close():void};watch=transport.subscribe('/calls/events',event=>{seen.push(event);watch.close();});
 for(let i=0;i<250&&!seen.length;i++)await Bun.sleep(5);
 expect(seen).toEqual([{type:'calls.changed'}]);expect(reads).toBe(2);
 await Bun.sleep(550);expect(reads).toBe(2);
});
test('direct call conflicts preserve the structured body used by offer handling',async()=>{
 const f=fixture(),transport=new RuntimeTelephonyTransport(f.app,'direct',(async()=>new Response('{"code":"offer_expired"}',{status:409})) as unknown as typeof fetch);
 await expect(transport.request('POST','/softphone/answer/call-a',{})).rejects.toMatchObject({status:409,body:'{"code":"offer_expired"}'});
});

test('configured external connection bypasses management discovery and only sends scoped grants',async()=>{
 const f=fixture();let issues=0;const sent:any[]=[];
 const transport=new RuntimeTelephonyTransport(f.app,'direct',(async(url:any,init:any)=>{sent.push({url:String(url),init});return Response.json({ok:true})}) as typeof fetch,{baseURL:'https://voice.example/runtime-browser',credentialProvider:async()=>{issues++;return {token:'external-scoped-grant',expires_at:Math.floor(Date.now()/1000)+300,endpoint:'https://voice.example/runtime-browser'}}});
 await Promise.all([transport.request('GET','/calls'),transport.request('GET','/softphone/numbers')]);
 expect(f.calls).toHaveLength(0);expect(issues).toBe(1);
 expect(sent.every(r=>r.url.startsWith('https://voice.example/runtime-browser/'))).toBe(true);
 expect(new Headers(sent[0].init.headers).get('Authorization')).toBe('Bearer external-scoped-grant');
});

test('native fetch is invoked with its global receiver',async()=>{
 const f=fixture();const branded=function(this:unknown){expect(this).toBe(globalThis);return Promise.resolve(Response.json({ok:true}))} as unknown as typeof fetch;
 const transport=new RuntimeTelephonyTransport(f.app,'direct',branded,{baseURL:'https://voice.example/runtime-browser',credentialProvider:async()=>({token:'scoped',expires_at:Math.floor(Date.now()/1000)+300,endpoint:'https://voice.example/runtime-browser'})});
 await transport.request('GET','/calls');
});

test('auto reads, writes and notifications use proxy even when direct transport is blocked',async()=>{
 const f=fixture();let direct=0,closed=false;
 f.app.subscribe=((path:any)=>{f.calls.push({path});return {close(){closed=true}}}) as any;
 const transport=new RuntimeTelephonyTransport(f.app,'auto',(async()=>{direct++;throw new TypeError('Failed to fetch')}) as unknown as typeof fetch);
 await transport.request('GET','/calls');
 await transport.request('POST','/softphone/place',{to:'+12025550100'});
 const stream=transport.subscribe('/calls/events',()=>{});stream.close();
 expect(f.calls.map(c=>c.path)).toEqual(['/calls','/softphone/place','/calls/events']);
 expect(direct).toBe(0);expect(closed).toBe(true);
});
test('automatic media creation and renewal authorize the same remote ingress as the socket',async()=>{
 const previous=Object.getOwnPropertyDescriptor(globalThis,'location');
 Object.defineProperty(globalThis,'location',{configurable:true,value:{origin:'https://management.example',href:'https://management.example/'}});
 try {
  const f=fixture(), sent:any[]=[];const transport=new RuntimeTelephonyTransport(f.app,'auto',(async(url:any, init:any)=>{sent.push({url:new URL(url),init});return Response.json({ok:true});}) as unknown as typeof fetch);
  await transport.requestMedia('/softphone/answer/call-a',{});
  await transport.requestMedia('/softphone/renew/call-a',{session_token:'session'});
  expect(f.calls.map(c=>c.path)).toEqual(['/runtime-endpoints','/runtime-browser-bootstrap']);
  expect(sent.map(r=>r.url.pathname)).toEqual(['/runtime-browser/softphone/answer/call-a','/runtime-browser/softphone/renew/call-a']);
  expect(sent.every(r=>new Headers(r.init.headers).get('Authorization')==='Bearer scoped-browser-credential')).toBe(true);
  await transport.request('GET','/calls');
  expect(f.calls.at(-1)?.path).toBe('/calls');
  expect(transport.mediaURL(new URL('https://management.example/api/apps/telephony/_install/42/softphone/media/call-a/token'),'webrtc').origin).toBe('https://voice.example');
  const ctrl=new AbortController();ctrl.abort();
  await expect(transport.requestMedia('/softphone/place',{}, {signal:ctrl.signal})).rejects.toThrow();
  expect(f.calls.some(c=>c.path==='/softphone/place')).toBe(false);
 } finally {if(previous)Object.defineProperty(globalThis,'location',previous);else delete (globalThis as any).location;}
});
test('unavailable media discovery does not prevent ordinary dashboard reads and subscriptions',async()=>{
 const f=fixture();f.app.get=async(path:string)=>{if(path==='/runtime-endpoints')throw Error('discovery unavailable');return {calls:[]} as any};
 const t=new RuntimeTelephonyTransport(f.app,'auto');
 expect(await t.request<{calls:unknown[]}>('GET','/calls')).toEqual({calls:[]});
});

test('auto media fails closed on authorization or network failure, without proxy retry',async()=>{
 const previous=Object.getOwnPropertyDescriptor(globalThis,'location');Object.defineProperty(globalThis,'location',{configurable:true,value:{origin:'https://management.example',href:'https://management.example/'}});
 try {
  for(const fail of ['authorization','network']) {
   const f=fixture();let sent=0;const t=new RuntimeTelephonyTransport(f.app,'auto',(async()=>{sent++;if(fail==='network')throw new TypeError('Failed to fetch');return new Response('denied',{status:403});}) as unknown as typeof fetch);
   await expect(t.requestMedia('/softphone/answer/call-a',{})).rejects.toThrow();
   expect(sent).toBe(1);expect(f.calls.map(c=>c.path)).toEqual(['/runtime-endpoints','/runtime-browser-bootstrap']);
  }
 }finally{if(previous)Object.defineProperty(globalThis,'location',previous);else delete (globalThis as any).location;}
});
test('unmanaged auto media stays on gateway, without acquiring remote credentials',async()=>{
 const previous=Object.getOwnPropertyDescriptor(globalThis,'location');Object.defineProperty(globalThis,'location',{configurable:true,value:{origin:'https://management.example',href:'https://management.example/'}});
 try {
  const f=fixture();f.app.get=async()=>({managed:false}) as any;
  const t=new RuntimeTelephonyTransport(f.app,'auto',(async()=>{throw Error('Unexpected remote call');}) as unknown as typeof fetch);
  await t.requestMedia('/softphone/answer/call-a',{});await t.requestMedia('/softphone/renew/call-a',{});
  expect(f.calls.map(c=>c.path)).toEqual(['/softphone/answer/call-a','/softphone/renew/call-a']);
  expect(t.mediaURL(new URL('https://management.example/api/apps/telephony/_install/42/softphone/media/call-a/token')).origin).toBe('https://management.example');
 }finally{if(previous)Object.defineProperty(globalThis,'location',previous);else delete (globalThis as any).location;}
});

test('direct diagnostics preserve response request ID, HTTP status and safe server code',async()=>{
 const f=fixture();let sent:Headers|undefined;
 const t=new RuntimeTelephonyTransport(f.app,'direct',(async(_url,init)=>{sent=new Headers(init?.headers);return Response.json({code:'runtime_not_admitting'},{status:503,headers:{'X-Request-ID':'server-503'}})}) as typeof fetch);
 await expect(t.request('GET','/calls',undefined,{headers:{'X-Request-ID':'client-503'}})).rejects.toMatchObject({category:'http',status:503,code:'runtime_not_admitting',requestId:'server-503',clientRequestId:'client-503'});
 expect(sent!.get('X-Request-ID')).toBe('client-503');
});
test('direct malformed successful JSON is invalid_response and retains the actual HTTP status',async()=>{
 const f=fixture();const t=new RuntimeTelephonyTransport(f.app,'direct',(async()=>new Response('{invalid',{status:200,headers:{'X-Request-ID':'server-json'}})) as unknown as typeof fetch);
 await expect(t.request('GET','/calls')).rejects.toMatchObject({category:'invalid_response',status:200,requestId:'server-json'});
});

/** Grants live 300 s on the server; this computer's clock is off by `skewSeconds`. */
function skewedClock(skewSeconds:number,options:{revoked?:()=>boolean;expiresIn?:boolean}={}){
 const wall=Date.now,mono=performance.now;let server=1_800_000_000,at=0,issued=0;const tokens=new Map<string,number>(),sent:string[]=[];
 Date.now=()=>(server+skewSeconds)*1000;performance.now=()=>at*1000;
 const f=fixture();
 f.app.post=async()=>{const token='grant-'+(++issued);tokens.set(token,server+300);return {token,expires_at:server+300,...(options.expiresIn?{expires_in:300}:{}),endpoint:'https://voice.example/runtime-browser'} as any;};
 const transport=new RuntimeTelephonyTransport(f.app,'direct',(async(_url:any,init:any)=>{
  const token=new Headers(init.headers).get('Authorization')!.slice(7);sent.push(token);
  return tokens.get(token)!>server&&!options.revoked?.()?Response.json({ok:true}):new Response('',{status:403});
 }) as unknown as typeof fetch);
 return {transport,sent,issued:()=>issued,advance(seconds:number,asleep=false){server+=seconds;if(!asleep)at+=seconds;},restore(){Date.now=wall;performance.now=mono;}};
}
for(const skew of [-7200,-65,-45,0,45,280,400])test(`a computer clock ${skew} s off never presents an expired credential`,async()=>{
 const f=skewedClock(skew);
 try{
  for(let i=0;i<60;i++){await f.transport.request('GET','/calls');f.advance(20);}
  expect(f.issued()).toBeLessThan(45);
 }finally{f.restore();}
});
test('the lifetime stated by the server is used whatever this clock says',async()=>{
 const f=skewedClock(-7200,{expiresIn:true});
 try{for(let i=0;i<60;i++){await f.transport.request('GET','/calls');f.advance(20);}expect(f.issued()).toBeLessThan(7);}finally{f.restore();}
});
test('a credential that expired while the computer slept is replaced',async()=>{
 const f=skewedClock(0);
 try{await f.transport.request('GET','/calls');f.advance(3600,true);await f.transport.request('GET','/calls');expect(f.sent).toEqual(['grant-1','grant-2']);}finally{f.restore();}
});
test('a refused media renewal is asked once more with a new credential, then counts as revoked',async()=>{
 let refuse='grant-1';const f=skewedClock(0,{revoked:()=>refuse==='all'||f.sent.at(-1)===refuse});
 try{
  refuse='';await f.transport.request('GET','/calls');refuse='grant-1';
  await f.transport.requestMedia('/softphone/renew/call-a',{});
  expect(f.sent).toEqual(['grant-1','grant-1','grant-2']);
  refuse='all';
  await expect(f.transport.requestMedia('/softphone/renew/call-a',{})).rejects.toMatchObject({status:403});
  expect(f.sent.slice(3)).toEqual(['grant-2','grant-3']);
  await expect(f.transport.requestMedia('/softphone/answer/call-a',{})).rejects.toMatchObject({status:403});
  expect(f.sent).toHaveLength(6);
 }finally{f.restore();}
});
