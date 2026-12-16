import {TelephonyClient} from '../src/client';
import type {AppHandle} from '@apteva/web-sdk';
const request=async(path:string,method:string,body?:unknown)=>{((window as any).requests??=[]).push({path,method,at:performance.now()});if (path.startsWith("/softphone/answer/") && transport) await rendering;
const r=await fetch('/api'+path,{method,headers:{'Content-Type':'application/json'},body:body===undefined?undefined:JSON.stringify(body)});if(!r.ok)throw Error(`${r.status}: ${await r.text()}`);return path.startsWith("/ui/frontend/")?r.text():r.json()};
const app={name:'telephony',projectId:'project-a',installId:42,mcpURL:()=>location.origin+'/api/mcp',get:(p:string)=>request(p,'GET'),post:(p:string,b:unknown)=>request(p,'POST',b)} as unknown as AppHandle;
const client=new TelephonyClient(app,{runtime:'proxy'});
const w=window as any;w.states=[];w.cue=[];
const warningMode=new URLSearchParams(location.search).get('warning');
const params=new URLSearchParams(location.search);
const transport=params.get("transport");
let started!:()=>void;
const rendering=new Promise<void>(resolve=>{started=resolve;});
if (transport) {
 // Inject known speech as soon as the pickup graph takes the microphone.
 const pcm=new Int16Array(await (await fetch("/speech")).arrayBuffer());
 const original=AudioContext.prototype.createMediaStreamSource;
 let injected=false;
 AudioContext.prototype.createMediaStreamSource=function(stream:MediaStream) {
   if(injected)return original.call(this,stream);
   injected=true;
   const buffer=this.createBuffer(1,pcm.length,24000);
   buffer.getChannelData(0).set(Float32Array.from(pcm,x=>x/32768));
   const source=this.createBufferSource();
   source.buffer=buffer;
   // Start the injected setup delay on the audio clock. Cold Chromium
   // may resume a context several hundred ms before its first render.
   const at=this.currentTime+.02;
   source.start(at);
   const timer=setInterval(()=>{if(this.currentTime>=at){clearInterval(timer);started();}},5);
   return source as unknown as MediaStreamAudioSourceNode;
 };
}
const originalOscillator=AudioContext.prototype.createOscillator;
AudioContext.prototype.createOscillator=function(){
 if(warningMode==='blocked')throw new DOMException('Blocked warning','NotAllowedError');
 const node=originalOscillator.call(this),start=node.start.bind(node);
 node.start=(when=0)=>{w.cue.push({stage:'scheduled',at:performance.now(),frequency:node.frequency.value});start(when)};
 node.addEventListener('ended',()=>w.cue.push({stage:'rendered',at:performance.now()}));return node;
};w.phone=client.createSoftphone({pollIntervalMs:0,onAutoAnswer:s=>{w.states.push({...s,at:performance.now()});if(s.state==='warning'&&warningMode==='cancel')setTimeout(()=>w.phone.cancelAutoAnswer(),70)},pickupSpeechBuffer:!!transport,onPickupSpeech:(id,stats)=>{w.pickup={id,...stats}},ringStandby:false,audio:{mediaTransport:transport==="auto"?"auto":transport==="webrtc"?"webrtc":"websocket"},onSessionEvent:e=>{(w.events??=[]).push(e)}});
document.querySelector('button')!.addEventListener('click',()=>{if(params.get("manual")==="true"){
 w.ready=w.phone.answer("auto-browser",{destination_id:"sales"}).catch((e:Error)=>{w.error=e.message});
 return;
}
w.ready=w.phone.setAutoAnswerAvailable(true).then(()=>{w.phone.observeCalls([{id:'auto-browser',status:'pending',direction:'inbound',peer_kind:'human',from_number:'+1',to_number:'+2',ring_offers:[{id:'sales-auto-browser',destination_id:'sales',kind:'browser'}]}]);}).catch((e:Error)=>{w.error=e.message;});});
