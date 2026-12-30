import{useCallback as Pe,useEffect as _,useId as At,useRef as X,useState as m}from"react";import{forwardRef as ls,createElement as is}from"react";var Bo=(e)=>e.replace(/([a-z0-9])([A-Z])/g,"$1-$2").toLowerCase(),Pa=(...e)=>e.filter((t,o,s)=>Boolean(t)&&s.indexOf(t)===o).join(" ");import{forwardRef as ds,createElement as qo}from"react";var To={xmlns:"http://www.w3.org/2000/svg",width:24,height:24,viewBox:"0 0 24 24",fill:"none",stroke:"currentColor",strokeWidth:2,strokeLinecap:"round",strokeLinejoin:"round"};var _o=ds(({color:e="currentColor",size:t=24,strokeWidth:o=2,absoluteStrokeWidth:s,className:l="",children:d,iconNode:f,...p},x)=>qo("svg",{ref:x,...To,width:t,height:t,stroke:e,strokeWidth:s?Number(o)*24/Number(t):o,className:Pa("lucide",l),...p},[...f.map(([I,b])=>qo(I,b)),...Array.isArray(d)?d:[d]]));var U=(e,t)=>{let o=ls(({className:s,...l},d)=>is(_o,{ref:d,iconNode:t,className:Pa(`lucide-${Bo(e)}`,s),...l}));return o.displayName=`${e}`,o};var je=U("AudioLines",[["path",{d:"M2 10v3",key:"1fnikh"}],["path",{d:"M6 6v11",key:"11sgs0"}],["path",{d:"M10 3v18",key:"yhl04a"}],["path",{d:"M14 8v7",key:"3a1oy3"}],["path",{d:"M18 5v13",key:"123xd1"}],["path",{d:"M22 10v3",key:"154ddg"}]]);var Je=U("Maximize2",[["polyline",{points:"15 3 21 3 21 9",key:"mznyad"}],["polyline",{points:"9 21 3 21 3 15",key:"1avn1i"}],["line",{x1:"21",x2:"14",y1:"3",y2:"10",key:"ota7mn"}],["line",{x1:"3",x2:"10",y1:"21",y2:"14",key:"1atl0r"}]]);var Ze=U("Pause",[["rect",{x:"14",y:"4",width:"4",height:"16",rx:"1",key:"zuxfzm"}],["rect",{x:"6",y:"4",width:"4",height:"16",rx:"1",key:"1okwgv"}]]);var Ne=U("Play",[["polygon",{points:"6 3 20 12 6 21 6 3",key:"1oa8hb"}]]);var Qe=U("Plus",[["path",{d:"M5 12h14",key:"1ays0h"}],["path",{d:"M12 5v14",key:"s699le"}]]);var Ye=U("Upload",[["path",{d:"M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4",key:"ih7n3h"}],["polyline",{points:"17 8 12 3 7 8",key:"t8dd8p"}],["line",{x1:"12",x2:"12",y1:"3",y2:"15",key:"widbto"}]]);var ea=U("Volume2",[["polygon",{points:"11 5 6 9 2 9 2 15 6 15 11 19 11 5",key:"16drj5"}],["path",{d:"M15.54 8.46a5 5 0 0 1 0 7.07",key:"ltjumu"}],["path",{d:"M19.07 4.93a10 10 0 0 1 0 14.14",key:"1kegas"}]]);var aa=U("VolumeX",[["polygon",{points:"11 5 6 9 2 9 2 15 6 15 11 19 11 5",key:"16drj5"}],["line",{x1:"22",x2:"16",y1:"9",y2:"15",key:"1ewh16"}],["line",{x1:"16",x2:"22",y1:"9",y2:"15",key:"5ykzw1"}]]);var ta=U("X",[["path",{d:"M18 6 6 18",key:"1bl5f8"}],["path",{d:"m6 6 12 12",key:"d8bk6v"}]]);var Eo="jpeg";var us={video:{min:1,max:60},audio_sfx:{min:1,max:30},music:{min:3,max:600}};function Uo(e,t){let o=us[e];if(!Number.isFinite(t))return o.min;return Math.min(o.max,Math.max(o.min,t))}function ge(e){let t=e.indexOf(":");return t>0?e.slice(0,t):""}function Oo(e,t,o){return e||ge(t)||o}function Ho(e,t,o,s,l){let d={safe_mode:l};if(!e||e==="openai-api"||e==="openai-codex"){if(t!=="dall-e-2")d.quality=o;if(t.startsWith("gpt-image"))d.output_format=s}else if(e==="venice-ai")d.output_format=s;return d}function Vo(e,t){return`/api/apps/storage/files/${encodeURIComponent(e)}/content?project_id=${encodeURIComponent(t)}`}function Go(e,t){let o=String(e||"").toLowerCase(),s=t.toLowerCase();return o==="image-to-video"||s.includes("image-to-video")||s.includes("reference-to-video")}function oa(e){return e.toLowerCase().includes("reference-to-video")}function Lt(e,t="reference"){let o=e.toLowerCase();if(o.startsWith("kling-"))return t==="identity"?4:7;if(o.startsWith("grok-imagine-"))return 7;return 9}function zo(e,t,o){if(!oa(e)||o<=0)return[];let s=e.toLowerCase();if(s.startsWith("kling-")&&t==="identity")return[{token:"@Element1",label:"Subject"}];return Array.from({length:o},(l,d)=>{let f=d+1;if(s.startsWith("happyhorse-1-0-"))return{token:`character${f}`,label:`Reference ${f}`};if(s.startsWith("happyhorse-"))return{token:`[Image ${f}]`,label:`Reference ${f}`};return{token:`@Image${f}`,label:t==="identity"?`Identity photo ${f}`:`Reference ${f}`}})}function Wo(e,t,o,s){let l=Math.max(0,Math.min(o,e.length)),d=Math.max(l,Math.min(s,e.length)),f=e.slice(0,l),p=e.slice(d),x=f.length>0&&!/\s$/.test(f)?" ":"",I=p.length>0&&!/^\s/.test(p)?" ":"",b=x+t+I;return{value:f+b+p,cursor:f.length+x.length+t.length}}function $o(e,t,o){if(o.length===0)return{};if(oa(e))return{reference_groups:[{role:t,images:o}]};return{source_image:o[0]}}function vt(e,t){return!t||!!e?.length}function Aa(e){return e!=="deepgram"}function Ma(e){if(e==="deepgram")return["mp3","wav","opus","flac","aac"];if(e==="fish-audio")return["mp3","wav","opus","pcm"];if(e==="cartesia")return["mp3","wav","pcm"];if(e==="minimax-audio")return["mp3","wav","flac","pcm"];return[]}function Ee(e){return e==="elevenlabs"||e==="minimax-audio"}function Da(e){return e==="elevenlabs"||e==="fish-audio"||e==="cartesia"||e==="minimax-audio"}function Ko(e,t){return t.filter((o)=>(o.provider||ge(o.id)||e)===e)}function Xo(e,t,o){let s=[...t,...o];return!s.includes(e)&&(!!e||s.length>0)}function ht(e){if(!Number.isFinite(e)||e<0)return"0:00";let t=Math.floor(e),o=Math.floor(t/3600),s=Math.floor(t%3600/60),l=t%60;if(o>0)return`${o}:${String(s).padStart(2,"0")}:${String(l).padStart(2,"0")}`;return`${s}:${String(l).padStart(2,"0")}`}function te(e,t){return e===t}function jo(e,t,o){if(!o)return t;let s=new Set(e.map((l)=>l.id));return[...e,...t.filter((l)=>!s.has(l.id))]}function Jo(e){let t=e.trim().toLowerCase();return t.startsWith("storage:")||t.startsWith("http://")||t.startsWith("https://")}function Zo(e,t,o,s){return e===t&&o===s}function Ra(e,t){let o=`${t}/`;if(!e.type.startsWith(o))return`Choose a valid ${t} file.`;let s=t==="image"?20971520:26214400;if(e.size>s)return`${t==="image"?"Image":"Audio"} files must be ${s/1048576} MB or smaller.`;return""}var Fa={"heygen-avatar-6":{label:"Avatar 6",resolutions:["1080p","2k"],motionPrompt:!0,maxMotionPromptChars:1200,expressiveness:"engine",requiresAdvertised:!0},"heygen-avatar-6-turbo":{label:"Avatar 6 Turbo",resolutions:["1080p","2k"],motionPrompt:!0,maxMotionPromptChars:1200,expressiveness:"engine",requiresAdvertised:!0},avatar_v:{label:"Avatar V",motionPrompt:!1,expressiveness:"",requiresAdvertised:!0},avatar_iv:{label:"Avatar IV",motionPrompt:!0,expressiveness:"top",requiresAdvertised:!1},avatar_iii:{label:"Avatar III",motionPrompt:!1,expressiveness:"",requiresAdvertised:!1}},ns=["1080p","720p","2k","4k"],No=["1080p","720p","4k"];function Ba(e){if(e==="auto")return"Auto";return Fa[e]?.label||e}function It(e){let t=["auto"],o=e?.supported_api_engines||[];if(e&&o.length>0){for(let s of o)if(s&&!t.includes(s))t.push(s);return t}for(let[s,l]of Object.entries(Fa)){if(e&&l.requiresAdvertised)continue;t.push(s)}return t}function Qo(e){if(e==="auto")return No;let t=Fa[e];if(!t)return ns;return t.resolutions||No}function Yo(e){return e==="2k"||e==="4k"?e.toUpperCase():e}function Ta(e){if(e==="auto")return{prompt:!1,expressiveness:""};let t=Fa[e];if(!t)return{prompt:!0,expressiveness:"top"};return{prompt:t.motionPrompt,maxChars:t.maxMotionPromptChars,expressiveness:t.expressiveness}}function bt(e){if(e==="engine")return["default","less"];if(e==="top")return["high","medium","low"];return[]}function Ct(e,t){if(e==="auto"||!t)return!1;return!It(t).includes(e)}function er(e,t,o){let s={};if(e==="auto")return s;s.engine={type:e};let l=Ta(e),d=t.trim();if(l.prompt&&d)s.motion_prompt=d;if(o&&bt(l.expressiveness).includes(o))if(l.expressiveness==="engine")s.motion_expressiveness=o;else s.expressiveness=o;return s}function ar(e,t,o,s){if(e<=0)return 0;let l=s.toLowerCase();if(t==="heygen-avatar-6-turbo")return l==="1080p"?e*.05:0;if(!["auto","avatar_iii","avatar_iv","avatar_v"].includes(t))return 0;let d=o||"photo_avatar",f=d==="studio_avatar"||d==="digital_twin"?.0667:.05;if(l==="4k")f=d==="photo_avatar"?.0667:.0833;return e*f}function St(e){if(!e)return 0;let t=e.trim();if(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}(:\d{2}(\.\d+)?)?$/.test(t))t=t.replace(" ","T")+"Z";let o=Date.parse(t);return Number.isFinite(o)?o:0}var ra={instrumental:!0,lyrics:"",style:"",title:"",plan:"",seed:"",editId:0,audioRef:"",wav:!1};function yt(e){switch(ge(e)){case"mureka":return{min:120,max:300};case"gemini":return{min:45,max:300};case"elevenlabs":return{min:3,max:600};default:return{min:0,max:0}}}function tr(e,t,o,s=!1){let l=ge(e),{min:d,max:f}=yt(e),p={},x={model:e,options:p};if(f&&!o.editId)x.duration=Math.max(d,Math.min(f,t));if(l==="elevenlabs"&&o.plan.trim()){let I=JSON.parse(o.plan);if(!Array.isArray(e.endsWith(":music_v1")?I?.sections:I?.chunks))throw Error("Check the plan format for this model.");if(!s){if(p.composition_plan=I,delete x.duration,o.seed!=="")p.seed=Number(o.seed);return x}p.source_composition_plan=I}if(s)p.create_plan=!0;if(l==="gemini"){if(o.wav)p.output_format="wav";if(!o.editId&&o.audioRef.trim())p.source_audio="storage:"+o.audioRef.trim();if(o.editId)return p.edit_generation_id=o.editId,x}if(o.style.trim())p.style=o.style.trim();if(l==="suno"&&o.title.trim())p.title=o.title.trim();if(p.instrumental=o.instrumental,!o.instrumental&&o.lyrics.trim())p.lyrics=o.lyrics.trim();return x}import{jsx as a,jsxs as r,Fragment as K}from"react/jsx-runtime";function fs(e,t,o){let s=X(o);s.current=o,_(()=>{if(!e||!t)return;let l=(M)=>s.current(M),d=window.__aptevaAppEvents;if(d)return d.subscribe(e,t,l);let f=0,p=null,x=!1,I=null,b=()=>{if(x)return;let M=`/api/app-events/${encodeURIComponent(e)}?project_id=${encodeURIComponent(t)}`+(f>0?`&since=${f}`:"");p=new EventSource(M,{withCredentials:!0}),p.onmessage=(D)=>{try{let P=JSON.parse(D.data);if(P.seq<=f)return;f=P.seq,s.current(P)}catch{}},p.onerror=()=>{if(p&&p.readyState===EventSource.CLOSED){if(I)window.clearTimeout(I);I=window.setTimeout(b,2e3)}}};return b(),()=>{if(x=!0,I)window.clearTimeout(I);if(p)p.close()}},[e,t])}function ee(e){if(!e||e<=0)return"";if(e>=.01)return"$"+e.toFixed(2);if(e>=.001)return"$"+e.toFixed(4);return"$"+e.toFixed(6)}var V="/api/apps/media-studio",cs=24,or={image:"Images",video:"Videos",audio_tts:"Audio",music:"Music",avatar:"Avatar"},wt={image:"image",video:"video",audio_tts:"voiceover",audio_sfx:"sound effect",music:"music track",avatar:"avatar video"},ps={"gpt-image-2":"GPT Image 2 (current)","gpt-image-1.5":"GPT Image 1.5","gpt-image-1":"GPT Image 1","gpt-image-1-mini":"GPT Image 1 Mini","dall-e-3":"DALL·E 3 (legacy)","dall-e-2":"DALL·E 2 (legacy)"},ms=["gpt-image-2","gpt-image-1.5","gpt-image-1","gpt-image-1-mini","dall-e-3","dall-e-2"],lr={"gpt-image-2":["1024x1024","1024x1536","1536x1024","2048x2048","3840x2160"],"gpt-image-1.5":["1024x1024","1024x1536","1536x1024"],"gpt-image-1":["1024x1024","1024x1536","1536x1024"],"gpt-image-1-mini":["1024x1024","1024x1536","1536x1024"],"dall-e-3":["1024x1024","1792x1024","1024x1792"],"dall-e-2":["256x256","512x512","1024x1024"]},ir=["auto","low","medium","high"],ur=["standard","hd"];function nr(e){return e.startsWith("gpt-image")}function gs(e){let t=[e.label||e.id];if(e.model_type==="image-to-video")t.push("img→vid");if(e.size_modes&&e.size_modes.length>0)t.push(e.size_modes.join("+"));let o=ee(e.price_usd||0);if(o)t.push(o);return t.join(" · ")}function sa(e){if(e==="fish-audio")return"Fish Audio";if(e==="elevenlabs")return"ElevenLabs";if(e==="deepgram")return"Deepgram";if(e==="cartesia")return"Cartesia";if(e==="minimax-audio")return"MiniMax";return e}var xs=["firered-image-edit","qwen-edit","grok-imagine-edit","flux-2-max-edit","gpt-image-2-edit"],Ls={"firered-image-edit":3,"qwen-edit":3,"grok-imagine-edit":3,"flux-2-max-edit":3,"gpt-image-2-edit":3};function vs(){return r("svg",{"aria-hidden":"true",width:"14",height:"14",viewBox:"0 0 16 16",fill:"none",stroke:"currentColor",strokeWidth:"1.5",children:[a("rect",{x:"1.5",y:"2.5",width:"13",height:"11",rx:"1"}),a("circle",{cx:"5.5",cy:"6",r:"1"}),a("path",{d:"M2 12l3.5-3.5 3 3L11 7l3 3"})]})}function hs(){return r("svg",{"aria-hidden":"true",width:"14",height:"14",viewBox:"0 0 16 16",fill:"none",stroke:"currentColor",strokeWidth:"1.5",children:[a("rect",{x:"1.5",y:"3.5",width:"10",height:"9",rx:"1"}),a("path",{d:"M11.5 7l3-2v6l-3-2z"})]})}function Is(){return r("svg",{"aria-hidden":"true",width:"14",height:"14",viewBox:"0 0 16 16",fill:"none",stroke:"currentColor",strokeWidth:"1.5",children:[a("path",{d:"M3 6v4h2l3 2.5v-9L5 6H3z"}),a("path",{d:"M10 5.5a3 3 0 010 5"}),a("path",{d:"M12 3.5a6 6 0 010 9"})]})}function bs(){return r("svg",{"aria-hidden":"true",width:"14",height:"14",viewBox:"0 0 16 16",fill:"none",stroke:"currentColor",strokeWidth:"1.5",children:[a("path",{d:"M6 12V3l7-1.5v9"}),a("circle",{cx:"4.5",cy:"12",r:"1.5"}),a("circle",{cx:"11.5",cy:"10.5",r:"1.5"})]})}function Mt(e){if(e.storage_urls&&e.storage_urls.length>0)return e.storage_urls[0];if(e.local_cache_url)return e.local_cache_url;if(e.thumbnail_b64)return`data:image/jpeg;base64,${e.thumbnail_b64}`;return""}function Cs({projectId:e}){let[t,o]=m("image"),[s,l]=m("audio_tts"),d=t==="audio"?s:t,[f,p]=m([]),[x,I]=m(""),[b,M]=m(!1),[D,P]=m(!1),[L,v]=m(!1),[S,h]=m(null),[B,c]=m(""),[E,k]=m(!1),[N,C]=m(null),[le,ie]=m(!1),[la,Oe]=m(null),[O,ae]=m(null),[fe,Ae]=m(null),[Ua,Ie]=m(""),[j,F]=m(null);_(()=>{F((i)=>i&&i.kind!==d?null:i)},[d]);let[re,G]=m(null),[Me,ue]=m(!1),[z,ia]=m(""),[se,Rt]=m("gpt-image-2"),[ua,Ft]=m("1024x1024"),[na,Bt]=m("1K"),[He,Oa]=m("auto"),[fa,Lr]=m(Eo),[Tt,vr]=m({video:5,audio_sfx:5,music:30}),[De,Ha]=m("16:9"),[Va,hr]=m(!1),[ca,qt]=m("720p"),[be,Ir]=m("identity"),[xe,pa]=m(""),[W,_t]=m(""),[Le,Ga]=m(""),[Ce,Nt]=m(""),[ce,za]=m(""),[Se,Re]=m(ra),[br,Et]=m(!1);_(()=>{Re(ra),za(""),Et(!1)},[e]);let Ut=(i)=>{za(i),Re((u)=>({...u,editId:0,plan:"",seed:""}))},[ma,Cr]=m(!1),[Ot,Sr]=m([]),[ye,Ht]=m(""),[Wa,yr]=m("avatar_v"),[$a,wr]=m("1080p"),[Ka,kr]=m("16:9"),[Xa,Pr]=m(""),[ja,Ar]=m(""),[Ja,Mr]=m(null),[Dr,Rr]=m([]),[Fr,Br]=m(!1),[Vt,Gt]=m(""),[pe,zt]=m("photo"),[ga,Wt]=m(""),[Za,$t]=m(""),[Kt,Xt]=m(!1),[Qa,Tr]=m([]),[Ya,qr]=m([]),[_r,jt]=m(!1),[Jt,Zt]=m(""),[Qt,Nr]=m(""),[Yt,Er]=m("prompt"),[eo,ao]=m(""),[to,Ur]=m("eleven_ttv_v3"),[Fe,oo]=m(""),[Be,Or]=m(!0),[et,ro]=m(""),[at,so]=m(""),[tt,lo]=m(""),[io,uo]=m("en"),[no,fo]=m(!1),[ve,co]=m("mp3"),[Ve,Hr]=m(1),[J,ot]=m([]),[he,po]=m("firered-image-edit"),ne=d==="image"&&J.length>0,[xa,La]=m(null),[mo,Ge]=m(null),[go,rt]=m(""),[xo,st]=m(!1),[Vr,va]=m(!1),[Gr,ha]=m([]),[Lo,Ia]=m(null),[zr,ba]=m(!1),[Wr,$r]=m({image:"",video:"",audio_tts:"",audio_sfx:"",music:"",avatar:""}),[Kr,dt]=m([]),Z=X(d),vo=X(z),lt=X(null),ze=X(0);Z.current=d,vo.current=z;let We=d==="video"||d==="audio_sfx"||d==="music"?d:null,Te=We?Tt[We]:Tt.video,ho=(i)=>{if(!We)return;vr((u)=>({...u,[We]:Uo(We,i)}))},we=Wr[d]||"",Xr=(i)=>$r((u)=>({...u,[d]:i})),Io=Pe(async()=>{try{let i=await fetch(`${V}/bindings?project_id=${encodeURIComponent(e)}`,{credentials:"same-origin"});if(!i.ok)return;let u=await i.json();h(u)}catch{}},[e]),me=Pe(async(i="")=>{let u=d,n=++ze.current,g=i!=="";if(g)v(!0);else P(!0);try{let y=new URLSearchParams({project_id:e,kind:d,limit:String(cs)});if(i)y.set("cursor",i);let w=await fetch(`${V}/generations?${y.toString()}`,{credentials:"same-origin"});if(n!==ze.current||!te(u,Z.current))return;if(!w.ok){c(`Error: ${w.status}`);return}let R=await w.json();if(n!==ze.current||!te(u,Z.current))return;let T=Array.isArray(R.generations)?R.generations:[];p((q)=>jo(q,T,g)),I(String(R.next_cursor||"")),M(Boolean(R.has_more)),c("")}catch(y){if(n===ze.current&&te(u,Z.current))c("Error: "+y.message)}finally{if(n===ze.current&&te(u,Z.current))P(!1),v(!1)}},[e,d]),$e=Pe(async()=>{try{let i=await fetch(`${V}/avatars?project_id=${encodeURIComponent(e)}`,{credentials:"same-origin"});if(!i.ok)return;let u=await i.json(),n=Array.isArray(u.avatars)?u.avatars:[];if(Sr(n),n.length>0&&!n.some((g)=>g.id===ye))Ht(n[0].id)}catch{}},[e,ye]),it=Pe(async()=>{try{let i=await fetch(`${V}/avatar-create-jobs?project_id=${encodeURIComponent(e)}`,{credentials:"same-origin"});if(!i.ok)return[];let u=await i.json(),n=Array.isArray(u.jobs)?u.jobs:[];return Rr(n),n}catch{return[]}},[e]),bo=Pe(async()=>{try{let i=await fetch(`${V}/avatar-capabilities?project_id=${encodeURIComponent(e)}`,{credentials:"same-origin"});if(!i.ok)return;let u=await i.json();Mr({bound:!!u.bound,provider:u.provider||"",source_types:Array.isArray(u.source_types)?u.source_types:[],notes:u.notes||""})}catch{}},[e]),ut=Pe(async()=>{try{let i=await fetch(`${V}/identities?project_id=${encodeURIComponent(e)}&kind=voice`,{credentials:"same-origin"});if(!i.ok)return;let u=await i.json();qr(Array.isArray(u.identities)?u.identities:[])}catch{}},[e]),nt=Pe(async()=>{let i=d;try{let u=await fetch(`${V}/voices?project_id=${encodeURIComponent(e)}&kind=${encodeURIComponent(d)}`,{credentials:"same-origin"});if(!te(i,Z.current))return;if(!u.ok)return;let n=await u.json();if(!te(i,Z.current))return;let g=Array.isArray(n.voices)?n.voices:[];Tr(g)}catch{}},[d,e]);_(()=>{Io()},[Io]),_(()=>{p([]),I(""),M(!1),me()},[me]),_(()=>{if(!S?.storage?.bound){dt([]);return}let i=!1,u=window.setTimeout(()=>{let n=new URLSearchParams({project_id:e,folder:"/",recursive:"true",limit:"240"});if(we.trim())n.set("q",we.trim());fetch(`${V}/storage-files?${n.toString()}`,{credentials:"same-origin"}).then((g)=>g.ok?g.json():null).then((g)=>{if(i||!g)return;dt(Xs(g.files||[]))}).catch(()=>{if(!i)dt([])})},250);return()=>{i=!0,window.clearTimeout(u)}},[S?.storage?.bound,e,we]),_(()=>{let i=Ja?.source_types||[];if(i.length>0&&!i.includes(pe)){let u=i.find((n)=>n==="photo"||n==="prompt"||n==="video");if(u)zt(u)}},[Ja,pe]),_(()=>{if(d!=="video"&&d!=="avatar"&&d!=="music")return;let i=!1,u=new Set,n=()=>{fetch(`${V}/video-jobs?project_id=${encodeURIComponent(e)}`,{credentials:"same-origin"}).then((y)=>y.ok?y.json():null).then((y)=>{if(i||!y)return;let w=Array.isArray(y.jobs)?y.jobs:[];ha(w);let R=new Set(w.filter((q)=>q.status==="queued"||q.status==="polling"||q.status==="finalizing").map((q)=>q.id)),T=!1;for(let q of u)if(!R.has(q))T=!0;if(T)me();u=R}).catch(()=>{})};n();let g=window.setInterval(n,5e3);return()=>{i=!0,window.clearInterval(g)}},[d,e,me]),_(()=>{if(!B.startsWith("Error")&&!B.startsWith("Delete failed"))return;let i=B,u=window.setTimeout(()=>{c((n)=>n===i?"":n)},12e3);return()=>window.clearTimeout(u)},[B]),_(()=>{if(d!=="avatar")return;let i=!1,u=new Set,n=async()=>{let y=await it();if(i)return;let w=new Set(y.filter((T)=>T.status==="queued"||T.status==="training").map((T)=>T.id)),R=!1;for(let T of u)if(!w.has(T))R=!0;if(R)$e();u=w};bo(),n();let g=window.setInterval(n,5e3);return()=>{i=!0,window.clearInterval(g)}},[d,bo,it,$e]),_(()=>{if(d!=="avatar"&&d!=="audio_tts")return;if(d==="avatar")$e();if(nt(),d==="audio_tts")ut()},[d,S,$e,ut,nt,e]),_(()=>{if(!S?.[d]?.slug){La(null),Ge(null),rt(""),st(!1),va(!1);return}let u=!1;if(La(null),rt(""),st(!0),fetch(`${V}/models?project_id=${encodeURIComponent(e)}&kind=${encodeURIComponent(d)}`,{credentials:"same-origin"}).then((n)=>n.ok?n.json():null).then((n)=>{if(u||!n)return;if(Array.isArray(n.models)){if(La(n.models),rt(String(n.provider||"")),d==="music")Et(!!n.unavailable?.includes("suno"));if(n.models.length>0){if(d==="image"){if(!n.models.some((y)=>y.id===se))Rt(n.models[0].id)}else if(d==="video"){if(!n.models.some((y)=>y.id===W))_t(n.models[0].id)}else if(d==="audio_tts"){if(!n.models.some((y)=>y.id===Le))Ga(n.models[0].id)}else if(d==="audio_sfx"){if(!n.models.some((y)=>y.id===Ce))Nt(n.models[0].id)}else if(d==="music"){if(!n.models.some((y)=>y.id===ce))Ut(n.models[0].id)}}}}).catch(()=>{if(!u)La(null)}).finally(()=>{if(!u)st(!1)}),d==="image")Ge(null),va(!0),fetch(`${V}/models?project_id=${encodeURIComponent(e)}&kind=image&capability=image.edit`,{credentials:"same-origin"}).then((n)=>n.ok?n.json():null).then((n)=>{if(u||!n)return;let g=Array.isArray(n.models)?n.models:[];if(Ge(g),g.length>0&&!g.some((y)=>y.id===he))po(g[0].id)}).catch(()=>{if(!u)Ge(null)}).finally(()=>{if(!u)va(!1)});else Ge(null),va(!1);return()=>{u=!0}},[d,S,e]),fs("media-studio",e,(i)=>{if(i.topic==="media.generated"){if(i.data?.kind===d)me()}});let Ca=S?S[d]:null,qe=!!Ca?.bound,Co=d==="image"?ne?he:se:d==="video"?W:d==="audio_tts"?Le:d==="audio_sfx"?Ce:d==="music"?ce:"",A=(d==="image"&&ne?mo:xa)?.find((i)=>i.id===Co),Ke=Oo(A?.provider,se,go),Sa=S?.audio_tts.providers?.length?S.audio_tts.providers:S?.audio_tts.slug?[{connection_id:0,slug:S.audio_tts.slug,default:!0}]:[],So=Sa.filter((i)=>Da(i.slug)).length,Q=A?.provider||ge(Le)||Sa[0]?.slug||"";_(()=>{if(d!=="audio_tts"||!Q)return;let i=Qa.filter((n)=>!n.provider||n.provider===Q),u=Ya.filter((n)=>n.status==="ready"&&n.provider===Q).map((n)=>So>1?`${n.provider}:${n.provider_identity_id}`:n.provider_identity_id);if(Xo(xe,i.map((n)=>n.id),u))pa(i[0]?.id||u[0]||"")},[d,Q,Ya,So,Qa,xe]),_(()=>{let i=Ma(Q);if(i.length>0&&!i.includes(ve))co(i[0])},[Q,ve]);let ft=Array.from(z).length,ya=A?.prompt_char_limit||(d==="video"&&Ca?.slug==="venice-ai"?2500:0),wa=ya>0&&ft>ya,yo=d==="image"?ne?he:se:d==="video"?W:d==="audio_tts"?Le:d==="audio_sfx"?Ce:d==="music"?ce:ye,wo=d==="video"||d==="avatar"||d==="music"?Gr.filter((i)=>(i.kind||"video")===d&&(i.status==="queued"||i.status==="polling"||i.status==="finalizing")):[],ko=d==="video"&&Go(A?.model_type,W),ka=d==="video"&&(!!A?.supports_image_to_video||ko),Po=d==="video"&&oa(W),Ao=ko&&J.length===0,Mo=J.some((i)=>!Jo(i.value)),Xe=d==="image"?A?.max_source_images||Ls[he]||1:1,ct=d==="video"&&ka?oa(W)?Math.min(A?.max_source_images||Lt(W,be),Lt(W,be)):A?.max_source_images||1:1,pt=d==="image"?Xe:ct,jr=Po?zo(W,be,J.length):[],mt=(i,u)=>{let n=i.trim();if(!n)return;ot((g)=>[...g.filter((w)=>w.value!==n),{value:n,label:u}].slice(0,pt))},Jr=(i)=>{ot((u)=>u.filter((n,g)=>g!==i))},Zr=(i)=>{let u=lt.current,n=u?.selectionStart??z.length,g=u?.selectionEnd??n,y=Wo(z,i,n,g);ia(y.value),window.requestAnimationFrame(()=>{let w=lt.current;if(!w)return;w.focus(),w.setSelectionRange(y.cursor,y.cursor)})};_(()=>{if(!A)return;if(d==="image"&&!ne){let i=A.pixel_sizes&&A.pixel_sizes.length>0?A.pixel_sizes:lr[se]||[];if(i.length>0&&!i.includes(ua))Ft(i[0]);if(A.resolutions&&A.resolutions.length>0&&!A.resolutions.includes(na))Bt(A.default_resolution||A.resolutions[0]);if(A.aspect_ratios&&A.aspect_ratios.length>0&&!A.aspect_ratios.includes(De))Ha(A.default_aspect_ratio||A.aspect_ratios[0]);if(!Ke||Ke==="openai-api"||Ke==="openai-codex"){if(nr(se)&&!ir.includes(He))Oa("auto");else if(se==="dall-e-3"&&!ur.includes(He))Oa("standard")}}if(A.aspect_ratios&&A.aspect_ratios.length>0&&!A.aspect_ratios.includes(De))Ha(A.default_aspect_ratio||A.aspect_ratios[0]);if(d==="video"&&A.resolutions&&A.resolutions.length>0&&!A.resolutions.includes(ca))qt(A.default_resolution||A.resolutions[0]);if(A.durations&&A.durations.length>0){let i=`${Te}s`;if(!A.durations.includes(i)){let u=A.durations[0],n=parseInt(u.replace(/[^\d]/g,""),10);if(!isNaN(n))ho(n)}}},[Co,d,ne]);let Qr=async()=>{if(Kt)return;let i="avatar",u=(g)=>{if(te(i,Z.current))c(g)},n=Vt.trim();if(!n){c("Avatar name required.");return}if(pe==="photo"&&!ga.trim()){c("Photo avatar source required.");return}if(pe==="prompt"&&!Za.trim()){c("Prompt avatar text required.");return}Xt(!0),c("Creating avatar…");try{let g={project_id:e,name:n,source_type:pe};if(pe==="photo")g.source_image=ga.trim();if(pe==="prompt")g.prompt=Za.trim();if(pe==="video")g.source_video=ga.trim();let y=await fetch(`${V}/avatar-create?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify(g)}),w=await y.text();if(!y.ok){u(`Error ${y.status}: ${w.slice(0,300)}`);return}let R={};try{R=JSON.parse(w)}catch{}if(R.isError){let T=R.content?.find((q)=>q.type==="text")?.text||"avatar creation failed";u(`Error: ${T}`);return}u(R._meta?.status==="completed"?"Avatar created.":"Avatar creation started."),Gt(""),Wt(""),$t(""),await it(),await $e()}catch(g){u("Error: "+g.message)}finally{Xt(!1)}},Yr=async()=>{if(no)return;let i="audio_tts",u=(T)=>{if(te(i,Z.current))c(T)},n=Jt.trim(),g=eo.trim(),y=Sa.filter((T)=>Da(T.slug)),w=Qt||y.find((T)=>T.slug===Q)?.slug||y[0]?.slug,R=Ee(w)?Yt:"audio";if(!n){c("Voice name required.");return}if(!w){c("Voice provider required.");return}if(R==="prompt"&&g.length<20){c("Voice description must be at least 20 characters.");return}if(R==="audio"&&!et.trim()){c("Voice audio sample required.");return}fo(!0),c("Creating voice…");try{let T=R==="prompt"?w==="minimax-audio"?{preview_text:Fe.trim()||"Hello, this is a preview of my new voice."}:{model_id:to,auto_generate_text:!Fe.trim(),should_enhance:Be,quality:.9,loudness:.5,output_format:"mp3_44100_128"}:w==="fish-audio"?{visibility:"private",enhance_audio_quality:Be,generate_sample:!0}:w==="minimax-audio"?{need_noise_reduction:Be,need_volume_normalization:Be,language_boost:"auto"}:w==="elevenlabs"?{remove_background_noise:Be}:{};if(R==="prompt"&&w==="elevenlabs"&&Fe.trim())T.text=Fe.trim();let q={project_id:e,kind:"voice",provider:w,name:n,source_type:R,voice_description:g,preview_text:Fe.trim(),language:io.trim()||"en",labels:{created_in:"media-studio"},options:T};if(R==="audio"){if(q.source_audio=et.trim(),at.trim())q.source_audio_filename=at.trim();if(tt.trim())q.transcripts=[tt.trim()]}let H=await fetch(`${V}/identity-create?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify(q)}),de=await H.text();if(!H.ok){u(`Error ${H.status}: ${de.slice(0,300)}`);return}let Y={};try{Y=JSON.parse(de)}catch{}if(Y.isError){let xt=Y.content?.find((ss)=>ss.type==="text")?.text||"voice creation failed";u(`Error: ${xt}`);return}let ke=Y._meta?.provider_identity_id||Y._meta?.identity?.provider_identity_id||"",_e=ke&&y.length>1?`${w}:${ke}`:ke,Fo=xa?.find((xt)=>xt.provider===w);if(Fo)Ga(Fo.id);if(_e)pa(_e);if(Zt(""),ao(""),oo(""),ro(""),so(""),lo(""),uo("en"),jt(!1),u("Voice created."),await ut(),await nt(),_e)pa(_e)}catch(T){u("Error: "+T.message)}finally{fo(!1)}},Do=(i="estimate")=>{let u={kind:d,prompt:z,project_id:e};if(we.trim())u.storage_folder=we.trim();if(d==="image")if(ne){if(J.length>Xe)return c(`Error: ${he} supports at most ${Xe} source image${Xe===1?"":"s"}.`),null;if(u.model=he,J.length===1)u.source_image=J[0].value;else u.source_images=J.map((n)=>n.value);u.options={output_format:fa,safe_mode:ma}}else{u.model=se;let n=!!A?.aspect_ratios?.length,g=!!A?.resolutions?.length;if(!n||!!A?.pixel_sizes?.length)u.size=ua;if(n)u.aspect=De;if(g)u.resolution=na;u.options=Ho(Ke,se,He,fa,ma)}else if(d==="video"){if(W)u.model=W;if(u.duration=Te,vt(A?.aspect_ratios,!!A))u.aspect=De;let n={};if(A?.resolutions?.length)n.resolution=ca;if(Va)n.audio=!1;if(Object.keys(n).length>0)u.options=n;if(ka&&J.length>0){if(J.length>ct)return c(`Error: ${W} supports at most ${ct} ${be==="identity"?"identity":"reference"} images.`),null;Object.assign(u,$o(W,be,J.map((g)=>g.value)))}}else if(d==="audio_tts"){if(Le)u.model=Le;if(xe&&Aa(Q))u.voice=xe;if(Q==="fish-audio")u.options={output_format:ve,prosody:{speed:Ve,normalize_loudness:!0}};else if(Q==="deepgram")u.options={output_format:ve};else if(Q==="cartesia")u.options={output_format:ve,generation_config:{speed:Ve}};else if(Q==="minimax-audio")u.options={output_format:ve,voice_setting:{speed:Ve}}}else if(d==="audio_sfx"){if(Ce)u.model=Ce;u.duration=Te}else if(d==="music"){if(!A||!ce)return null;try{Object.assign(u,tr(ce,Te,Se,i==="plan"))}catch{if(i!=="estimate")c("Error: check the composition plan JSON and selected model.");return null}}else if(d==="avatar"){if(u.avatar=ye,xe)u.voice=xe;if(Ca?.slug==="heygen"){let n=Ot.find((y)=>y.id===ye),g={resolution:$a,aspect:Ka,estimated_duration_seconds:pr(z)};if(Object.assign(g,er(Wa,Xa,ja)),n?.avatar_type)g.avatar_type=n.avatar_type;u.options=g}}return u};_(()=>{if(!z.trim()||!qe||wa){Ia(null),ba(!1);return}let i=Do();if(!i){Ia(null),ba(!1);return}let u=!1;ba(!0);let n=window.setTimeout(()=>{fetch(`${V}/estimate?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify(i)}).then((g)=>g.ok?g.json():null).then((g)=>{if(u)return;Ia(g||null)}).catch(()=>{if(!u)Ia(null)}).finally(()=>{if(!u)ba(!1)})},350);return()=>{u=!0,window.clearTimeout(n)}},[e,z,wa,qe,d,ne,se,he,ua,na,He,fa,ma,W,Te,De,Va,ca,be,Le,ve,Ve,Q,Ce,ce,Se,xe,ye,Wa,$a,Ka,Xa,ja,we,J]);let gt=async(i)=>{if(!z.trim()||E||le)return!1;if(wa)return c(`Error: prompt is ${ft} characters; this model allows ${ya}.`),!1;if(Ao)return c("Error: the selected video model requires at least one source image."),!1;if(i==="draft"&&Mo)return c("Error: drafts require Storage references or HTTP(S) source URLs."),!1;if(d==="music"&&(!A||xo||!ce))return!1;if(d==="music"&&ce.startsWith("mureka:")&&!Se.instrumental&&!Se.lyrics.trim())return c("Error: add lyrics for Mureka vocals."),!1;let u=d,n=z,g=(w)=>{if(te(u,Z.current))c(w)},y=()=>{if(Zo(u,Z.current,n,vo.current))ia("")};if(i!=="draft")k(!0),C({kind:u,prompt:n,model:yo,costUSD:Lo?.cost_usd||0}),c("Generating…");else ie(!0),c("Saving draft…");try{let w=Do(i==="plan"?"plan":"generate");if(!w)return!1;if(i==="draft")w.mode="draft";let R=await fetch(`${V}/generate?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify(w)}),T=await R.text();if(!R.ok)return g(`Error ${R.status}: ${T.slice(0,300)}`),!1;let q={};try{q=JSON.parse(T)}catch{}if(q.isError){let de=q.content?.find((Y)=>Y.type==="text")?.text||"generation failed";return g(`Error: ${de}`),!1}let H=q._meta;if(i==="plan"){let de=q._meta?.composition_plan;if(!de)return g("Error: no composition plan returned."),!1;return Re((Y)=>Y===Se?{...Y,plan:JSON.stringify(de,null,2)}:Y),g("Review your plan before generating audio."),!0}if(H?.status==="draft"){y();let de=H.cost_usd?` · est. ${ee(H.cost_usd)}`:"";return g(`Draft saved.${de}`),me(),!0}if(H?.status==="queued"){let de=n;y();let Y=H.cost_usd?` · est. ${ee(H.cost_usd)}`:"";if(g(`Generating…${Y}`),H.job_id&&(u==="video"||u==="avatar"||u==="music"))ha((ke)=>{if(ke.some((_e)=>_e.id===H.job_id))return ke;return[{id:H.job_id||0,kind:u,queue_id:"",model:yo,prompt:de,status:"queued",error:"",generation_id:H.generation_id||0,cost_usd:H.cost_usd||0},...ke]});return!0}return y(),g("Done."),me(),!0}catch(w){return g("Error: "+w.message),!1}finally{k(!1),C(null),ie(!1)}},es=async()=>{if(await gt("generate")){if(d==="music")Re((i)=>i===Se?ra:i);ue(!1)}},as=async()=>{if(await gt("draft"))ue(!1)},ts=async(i)=>{if(la||i.status!=="draft")return;let u=i.kind,n=(g)=>{if(te(u,Z.current))c(g)};Oe(i.id),c("Generating draft…");try{let g=await fetch(`${V}/generate?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify({generation_id:i.id,project_id:e})}),y=await g.text();if(!g.ok){n(`Error ${g.status}: ${y.slice(0,300)}`);return}let w={};try{w=JSON.parse(y)}catch{}if(w.isError){let T=w.content?.find((q)=>q.type==="text")?.text||"generation failed";n(`Error: ${T}`);return}let R=w._meta;if(R?.status==="queued"){let T=R.cost_usd?` · est. ${ee(R.cost_usd)}`:"";if(n(`Generating…${T}`),R.job_id&&(i.kind==="video"||i.kind==="avatar"||i.kind==="music"))ha((q)=>{if(q.some((H)=>H.id===R.job_id))return q;return[{id:R.job_id||0,kind:i.kind,queue_id:"",model:i.model,prompt:i.prompt,status:"queued",error:"",generation_id:R.generation_id||i.id,cost_usd:R.cost_usd||i.cost_usd||0},...q]})}else n("Done.");me()}catch(g){n("Error: "+g.message)}finally{Oe(null)}},os=(i)=>{if(O)return;Ie(""),Ae(i)},rs=async(i)=>{if(O)return;let u=i.kind,n=(g)=>{if(te(u,Z.current))c(g)};ae(i.id),Ie("");try{let g=await fetch(`${V}/delete?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify({id:i.id,delete_storage:!0})}),y=await g.json().catch(()=>({}));if(!g.ok||y.error){Ie(String(y.error||`The server returned ${g.status}.`));return}Ae(null),p((w)=>w.filter((R)=>R.id!==i.id)),F((w)=>w?.id===i.id?null:w),G((w)=>w?.id===i.id?null:w),ha((w)=>w.filter((R)=>R.generation_id!==i.id)),n("Deleted.")}catch(g){Ie(g.message||"Network error.")}finally{ae(null)}},Ro=`${f.length}${b?"+":""} generation${f.length===1&&!b?"":"s"}`;return r("div",{className:"h-full flex flex-col",children:[a("style",{children:`
        .ms-media-main { flex-direction: row; overflow: hidden; }
        .ms-media-content { padding: 12px; }
        .ms-media-detail { width: 384px; border-left-width: 1px; border-left-style: solid; }
        .ms-kind-tabs { scrollbar-width: none; }
        .ms-kind-tabs::-webkit-scrollbar { display: none; }
        .ms-detail-header { display: flex; flex-direction: column; gap: 10px; padding: 14px 16px 12px; }
        .ms-detail-title {
          flex: 1;
          min-width: 0;
          margin: 0;
          font-size: 14px;
          line-height: 1.4;
          display: -webkit-box;
          -webkit-line-clamp: 2;
          -webkit-box-orient: vertical;
          overflow: hidden;
          overflow-wrap: anywhere;
        }
        .ms-detail-close {
          flex-shrink: 0;
          display: inline-flex;
          align-items: center;
          justify-content: center;
          width: 28px;
          height: 28px;
          margin: -4px -6px 0 0;
          border-radius: 6px;
        }
        .ms-detail-close:hover { background: var(--bg-input); }
        .ms-detail-request summary { cursor: pointer; padding: 8px 10px; user-select: none; }
        .ms-detail-request[open] summary { border-bottom: 1px solid var(--border); }
        .ms-detail-request pre {
          margin: 0;
          padding: 10px;
          max-height: 260px;
          overflow: auto;
          font-size: 11px;
          line-height: 1.5;
          white-space: pre-wrap;
          overflow-wrap: anywhere;
        }
        .ms-btn-icon { display: inline-flex; align-items: center; justify-content: center; gap: 6px; }
        .ms-btn-danger {
          color: var(--error);
          background: transparent;
          border: 1px solid color-mix(in srgb, var(--error) 45%, transparent);
          transition: background-color 120ms ease, border-color 120ms ease;
        }
        .ms-btn-danger:hover:not(:disabled) {
          background: color-mix(in srgb, var(--error) 12%, transparent);
          border-color: var(--error);
        }
        .ms-btn-danger:disabled { opacity: .5; }
        .ms-btn-danger-solid {
          color: #fff;
          background: var(--error);
          border: 1px solid var(--error);
          transition: filter 120ms ease;
        }
        .ms-btn-danger-solid:hover:not(:disabled) { filter: brightness(1.1); }
        .ms-btn-danger-solid:disabled { opacity: .7; cursor: progress; }
        .ms-btn-danger:focus-visible, .ms-btn-danger-solid:focus-visible {
          outline: 2px solid color-mix(in srgb, var(--error) 60%, transparent);
          outline-offset: 2px;
        }
        .ms-confirm-backdrop {
          position: fixed;
          inset: 0;
          z-index: 10000;
          display: flex;
          align-items: center;
          justify-content: center;
          padding: 24px;
          background: rgba(0, 0, 0, 0.72);
        }
        .ms-confirm-dialog {
          width: min(460px, 100%);
          border: 1px solid var(--border);
          background: var(--bg-card);
          box-shadow: 0 24px 64px rgba(0, 0, 0, 0.45);
          overflow: hidden;
        }
        .ms-confirm-body { display: flex; gap: 14px; padding: 20px 20px 18px; }
        .ms-confirm-body h2 { margin: 2px 0 12px; }
        .ms-confirm-icon {
          flex-shrink: 0;
          display: flex;
          align-items: center;
          justify-content: center;
          width: 36px;
          height: 36px;
          border-radius: 999px;
          color: var(--error);
          background: color-mix(in srgb, var(--error) 14%, transparent);
        }
        .ms-confirm-item { display: flex; align-items: center; gap: 10px; padding: 8px; margin-bottom: 12px; }
        .ms-confirm-thumb {
          flex-shrink: 0;
          width: 48px;
          height: 48px;
          border-radius: 4px;
          object-fit: cover;
          background: var(--bg);
        }
        .ms-confirm-thumb-icon { display: flex; align-items: center; justify-content: center; }
        .ms-confirm-prompt {
          margin: 0 0 2px;
          display: -webkit-box;
          -webkit-line-clamp: 2;
          -webkit-box-orient: vertical;
          overflow: hidden;
          overflow-wrap: anywhere;
          line-height: 1.35;
        }
        .ms-confirm-error {
          margin-top: 12px;
          padding: 8px 10px;
          color: var(--error);
          background: color-mix(in srgb, var(--error) 10%, transparent);
          border: 1px solid color-mix(in srgb, var(--error) 35%, transparent);
        }
        .ms-confirm-actions { display: flex; justify-content: flex-end; gap: 8px; padding: 12px 20px; background: var(--bg); }
        .ms-confirm-spinner {
          width: 13px;
          height: 13px;
          border-radius: 999px;
          border: 2px solid rgba(255, 255, 255, 0.4);
          border-top-color: #fff;
          animation: ms-confirm-spin 0.8s linear infinite;
        }
        @keyframes ms-confirm-spin { to { transform: rotate(360deg); } }
        .ms-tile-media {
          display: flex;
          align-items: center;
          justify-content: center;
          width: 100%;
          aspect-ratio: 1 / 1;
          overflow: hidden;
        }
        .ms-tile-media img { width: 100%; height: 100%; object-fit: contain; display: block; }
        .ms-tile-empty { flex-direction: column; gap: 8px; font-size: 12px; }
        .ms-tile-failed { color: var(--error); }
        .ms-card-selected { box-shadow: 0 0 0 1px var(--accent); }
        .ms-media-card.ms-card-selected { border-color: var(--accent); }
        .ms-create-backdrop {
          position: fixed;
          inset: 0;
          z-index: 9998;
          display: flex;
          align-items: center;
          justify-content: center;
          padding: 24px;
          background: rgba(0, 0, 0, 0.72);
        }
        .ms-create-dialog {
          width: min(960px, calc(100vw - 48px));
          max-height: min(820px, calc(100vh - 48px));
          display: flex;
          flex-direction: column;
          overflow: hidden;
        }
        .ms-create-body { overflow: auto; padding: 20px; }
        .ms-create-body > * + * { margin-top: 16px; }
        .ms-composer { display: flex; flex-direction: column; gap: 20px; }
        .ms-prompt-input { min-height: 156px; line-height: 1.5; }
        .ms-composer-options {
          display: grid;
          grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
          gap: 14px;
          align-items: end;
        }
        .ms-composer-options select,
        .ms-composer-options input[type="text"],
        .ms-composer-options input[type="number"] { width: 100%; min-width: 0 !important; }
        .ms-option-wide { grid-column: 1 / -1; }
        .ms-gen-card {
          align-self: start;
          display: flex;
          flex-direction: column;
          border: 1px solid var(--border);
          background: var(--bg-card);
          animation: ms-gen-enter 200ms ease-out both;
        }
        .ms-gen-stage {
          position: relative;
          width: 100%;
          overflow: hidden;
          background: var(--bg-input);
          display: flex;
          align-items: center;
          justify-content: center;
        }
        .ms-gen-stage-square { aspect-ratio: 1 / 1; }
        .ms-gen-stage-wide { aspect-ratio: 16 / 10; }
        .ms-gen-stage-short { min-height: 140px; }
        .ms-gen-center {
          display: flex;
          flex-direction: column;
          align-items: center;
          gap: 10px;
        }
        .ms-gen-dots { display: flex; gap: 5px; }
        .ms-gen-dots span {
          width: 5px;
          height: 5px;
          border-radius: 999px;
          background: var(--text-muted);
          animation: ms-gen-bounce 1.4s ease-in-out infinite;
        }
        .ms-gen-dots span:nth-child(2) { animation-delay: 0.16s; }
        .ms-gen-dots span:nth-child(3) { animation-delay: 0.32s; }
        .ms-gen-label {
          display: flex;
          align-items: baseline;
          gap: 6px;
          font-size: 11px;
          color: var(--text-muted);
        }
        .ms-gen-time { color: var(--text-dim); font-variant-numeric: tabular-nums; }
        .ms-gen-progress {
          position: absolute;
          left: 0;
          right: 0;
          bottom: 0;
          height: 1px;
          background: var(--border);
        }
        .ms-gen-progress-fill {
          height: 100%;
          background: var(--text-muted);
          transition: width 1s linear;
        }
        .ms-gen-meta { padding: 8px; display: flex; flex-direction: column; gap: 4px; min-width: 0; }
        .ms-gen-prompt {
          font-size: 12px;
          color: var(--text-muted);
          white-space: nowrap;
          overflow: hidden;
          text-overflow: ellipsis;
        }
        .ms-gen-facts {
          display: flex;
          justify-content: space-between;
          gap: 8px;
          font-size: 10px;
          color: var(--text-dim);
          min-width: 0;
        }
        .ms-gen-cost { flex-shrink: 0; }
        @keyframes ms-gen-enter { from { opacity: 0; } to { opacity: 1; } }
        @keyframes ms-gen-bounce { 0%, 80%, 100% { transform: translateY(0); opacity: 0.35; } 40% { transform: translateY(-3px); opacity: 1; } }
        @media (prefers-reduced-motion: reduce) {
          .ms-gen-card, .ms-gen-dots span { animation: none; }
          .ms-gen-dots span { opacity: 0.7; }
        }
        .ms-option-check { min-height: 34px; }
        .ms-lightbox {
          position: fixed;
          inset: 0;
          z-index: 9999;
          display: flex;
          flex-direction: column;
          align-items: center;
          gap: 12px;
          padding: clamp(12px, 3vw, 24px);
          background: rgba(0, 0, 0, 0.88);
        }
        .ms-lightbox:focus { outline: none; }
        .ms-lightbox-close {
          position: absolute;
          top: 12px;
          right: 12px;
          z-index: 1;
          width: 34px;
          height: 34px;
          display: flex;
          align-items: center;
          justify-content: center;
          border-radius: 6px;
          border: 1px solid var(--border);
          background: var(--bg-card);
          color: var(--text-muted);
        }
        .ms-lightbox-close:hover { color: var(--text); }
        .ms-lightbox-media {
          flex: 1 1 auto;
          min-height: 0;
          width: 100%;
          display: flex;
          align-items: center;
          justify-content: center;
        }
        .ms-lightbox-media img {
          max-width: 100%;
          max-height: 100%;
          object-fit: contain;
          border-radius: 4px;
        }
        .ms-lightbox-info {
          flex: 0 0 auto;
          width: min(820px, 100%);
          display: flex;
          flex-direction: column;
          gap: 10px;
          padding: 12px 14px;
          border: 1px solid var(--border);
          border-radius: 6px;
          background: var(--bg-card);
        }
        .ms-lightbox-prompt {
          font-size: 13px;
          line-height: 1.5;
          color: var(--text);
          white-space: pre-wrap;
          overflow-wrap: anywhere;
          display: -webkit-box;
          -webkit-line-clamp: 3;
          -webkit-box-orient: vertical;
          overflow: hidden;
        }
        .ms-lightbox-prompt.is-open {
          display: block;
          max-height: 32vh;
          overflow-y: auto;
          padding-right: 4px;
        }
        .ms-lightbox-bar {
          display: flex;
          flex-wrap: wrap;
          align-items: center;
          justify-content: space-between;
          gap: 8px 16px;
        }
        .ms-lightbox-meta {
          display: flex;
          flex-wrap: wrap;
          gap: 4px 12px;
          min-width: 0;
          font-size: 11px;
          color: var(--text-dim);
        }
        .ms-lightbox-actions { display: flex; flex-wrap: wrap; gap: 6px; }
        .ms-lightbox-actions button,
        .ms-lightbox-actions a {
          font-size: 12px;
          padding: 5px 10px;
          border: 1px solid var(--border);
          border-radius: 4px;
          color: var(--text-muted);
          background: transparent;
          text-decoration: none;
        }
        .ms-lightbox-actions button:hover,
        .ms-lightbox-actions a:hover { color: var(--text); border-color: var(--text-dim); }
        .ms-tts-settings {
          grid-column: 1 / -1;
          display: flex;
          flex-direction: column;
          gap: 16px;
          min-width: 0;
        }
        .ms-tts-controls {
          display: grid;
          grid-template-columns: minmax(240px, 1.6fr) minmax(140px, 0.8fr) minmax(120px, 0.6fr);
          gap: 14px;
          align-items: end;
        }
        .ms-tts-controls > div { min-width: 0; }
        .ms-tts-controls select,
        .ms-tts-controls input { width: 100%; max-width: none !important; }
        .ms-voice-picker {
          min-width: 0;
          padding-top: 14px;
          border-top: 1px solid var(--border);
        }
        .ms-voice-picker-header {
          display: flex;
          align-items: center;
          justify-content: space-between;
          gap: 12px;
          margin-bottom: 7px;
        }
        .ms-voice-picker-row {
          display: grid;
          grid-template-columns: minmax(0, 1fr) auto;
          gap: 8px;
          align-items: stretch;
        }
        .ms-voice-picker-row select { width: 100%; min-width: 0; min-height: 40px; }
        .ms-provider-label {
          display: inline-flex;
          align-items: center;
          min-height: 20px;
          padding: 1px 6px;
          border: 1px solid var(--border);
          border-radius: 4px;
          color: var(--text-muted);
          font-size: 10px;
          font-weight: 600;
        }
        .ms-voice-backdrop {
          position: fixed;
          inset: 0;
          z-index: 10010;
          display: flex;
          align-items: center;
          justify-content: center;
          padding: 24px;
          background: rgba(0, 0, 0, 0.78);
        }
        .ms-voice-dialog {
          width: min(720px, calc(100vw - 48px));
          max-height: min(760px, calc(100vh - 48px));
          display: flex;
          flex-direction: column;
          overflow: hidden;
          border: 1px solid var(--border);
          border-radius: 6px;
          background: var(--bg-card);
          box-shadow: 0 24px 80px rgba(0, 0, 0, 0.45);
        }
        .ms-voice-dialog-body {
          display: flex;
          flex-direction: column;
          gap: 18px;
          overflow: auto;
          padding: 20px;
        }
        .ms-voice-form-grid {
          display: grid;
          grid-template-columns: repeat(2, minmax(0, 1fr));
          gap: 14px;
          align-items: end;
        }
        .ms-voice-form-grid > div { min-width: 0; }
        .ms-voice-form-grid select,
        .ms-voice-form-grid input,
        .ms-voice-form-grid textarea { width: 100%; min-width: 0; }
        .ms-voice-mode {
          display: inline-grid;
          grid-auto-flow: column;
          grid-auto-columns: 1fr;
          padding: 3px;
          border: 1px solid var(--border);
          border-radius: 6px;
          background: var(--bg-input);
        }
        .ms-voice-mode button {
          min-height: 34px;
          padding: 5px 12px;
          border-radius: 4px;
          color: var(--text-muted);
          font-size: 12px;
          font-weight: 600;
        }
        .ms-voice-mode button[data-active="true"] {
          background: var(--accent);
          color: var(--bg);
        }
        .ms-voice-dialog-footer {
          display: flex;
          align-items: center;
          justify-content: space-between;
          gap: 12px;
          padding: 14px 20px;
          border-top: 1px solid var(--border);
          background: var(--bg-card);
        }
        .ms-composer-footer {
          display: flex;
          align-items: center;
          justify-content: space-between;
          gap: 16px;
          padding-top: 16px;
          border-top-width: 1px;
          border-top-style: solid;
        }
        .ms-composer-actions { margin-left: auto; }
        .ms-gallery-grid {
          display: grid;
          gap: 10px;
          padding: 10px;
          align-items: start;
          align-content: start;
        }
        .ms-gallery-video {
          grid-template-columns: repeat(auto-fill, minmax(min(360px, 100%), 1fr));
        }
        .ms-gallery-audio {
          grid-template-columns: repeat(auto-fill, minmax(min(340px, 100%), 1fr));
        }
        .ms-media-card {
          min-width: 0;
          overflow: hidden;
          border: 1px solid var(--border);
          border-radius: 6px;
          background: var(--bg-card);
          transition: border-color 140ms ease, background-color 140ms ease;
        }
        .ms-media-card:hover { border-color: color-mix(in srgb, var(--accent) 55%, var(--border)); }
        .ms-video-player {
          position: relative;
          width: 100%;
          aspect-ratio: 16 / 10;
          overflow: hidden;
          background: #050505;
        }
        .ms-video-player video {
          display: block;
          width: 100%;
          height: 100%;
          object-fit: contain;
        }
        .ms-video-player.ms-player-lightbox {
          width: min(1100px, 92vw, calc((100vh - 220px) * 1.6));
        }
        .ms-video-player:fullscreen,
        .ms-video-player:-webkit-full-screen {
          width: 100vw;
          height: 100vh;
          aspect-ratio: auto;
        }
        .ms-audio-player {
          display: grid;
          grid-template-columns: 42px minmax(0, 1fr);
          align-items: center;
          gap: 10px;
          min-height: 84px;
          padding: 12px;
          background: var(--bg-input);
        }
        .ms-audio-player.ms-player-lightbox {
          width: min(560px, calc(100vw - 32px));
          border: 1px solid var(--border);
          border-radius: 6px;
        }
        .ms-audio-mark {
          width: 42px;
          height: 42px;
          display: flex;
          align-items: center;
          justify-content: center;
          color: var(--accent);
          border: 1px solid color-mix(in srgb, var(--accent) 55%, var(--border));
          border-radius: 6px;
          background: var(--bg-card);
        }
        .ms-audio-content { min-width: 0; }
        .ms-audio-kicker {
          margin-bottom: 6px;
          color: var(--text-dim);
          font-size: 10px;
          line-height: 1;
          text-transform: uppercase;
        }
        .ms-player-controls {
          display: grid;
          grid-template-columns: 32px minmax(56px, 1fr) auto 32px;
          align-items: center;
          gap: 8px;
          min-width: 0;
        }
        .ms-video-player .ms-player-controls {
          position: absolute;
          inset: auto 0 0;
          z-index: 2;
          padding: 8px 10px;
          color: #fff;
          background: rgba(0, 0, 0, 0.78);
          grid-template-columns: 32px minmax(56px, 1fr) auto 32px 32px;
        }
        .ms-player-button {
          width: 32px;
          height: 32px;
          display: inline-flex;
          align-items: center;
          justify-content: center;
          flex: 0 0 auto;
          border: 0;
          border-radius: 50%;
          color: inherit;
          background: transparent;
          cursor: pointer;
        }
        .ms-player-button:hover { color: var(--accent); background: rgba(255, 255, 255, 0.08); }
        .ms-player-button:focus-visible { outline: 2px solid var(--accent); outline-offset: 1px; }
        .ms-player-range {
          width: 100%;
          min-width: 0;
          margin: 0;
          accent-color: var(--accent);
          cursor: pointer;
        }
        .ms-player-time {
          min-width: 68px;
          color: var(--text-muted);
          font-size: 10px;
          font-variant-numeric: tabular-nums;
          text-align: right;
          white-space: nowrap;
        }
        .ms-video-player .ms-player-time { color: rgba(255, 255, 255, 0.82); }
        .ms-video-play-overlay {
          position: absolute;
          inset: 50% auto auto 50%;
          z-index: 2;
          width: 48px;
          height: 48px;
          transform: translate(-50%, -50%);
          display: flex;
          align-items: center;
          justify-content: center;
          border: 1px solid rgba(255, 255, 255, 0.28);
          border-radius: 50%;
          color: #fff;
          background: rgba(0, 0, 0, 0.72);
          cursor: pointer;
        }
        .ms-video-play-overlay:hover { color: var(--accent); border-color: var(--accent); }
        .ms-card-meta { min-height: 54px; }
        .ms-card-facts {
          display: grid;
          grid-template-columns: minmax(0, 1fr) auto;
          align-items: center;
          gap: 8px;
        }
        @media (max-width: 1023px) {
          .ms-media-main { flex-direction: column; overflow: auto; }
          .ms-media-content { padding: 12px; }
          .ms-media-detail {
            width: 100%;
            max-height: 45vh;
            border-left-width: 0;
            border-top-width: 1px;
            border-top-style: solid;
          }
        }
        @media (max-width: 640px) {
          .ms-media-detail {
            position: fixed;
            inset: 0;
            z-index: 9990;
            max-height: none;
            border-top-width: 0;
          }
          .ms-confirm-backdrop { align-items: flex-end; padding: 0; }
          .ms-confirm-dialog { width: 100%; border-radius: 12px 12px 0 0 !important; }
          .ms-confirm-actions { flex-direction: column-reverse; }
          .ms-confirm-actions button { width: 100%; min-height: 44px; }
          .ms-gallery-grid { gap: 8px; padding: 8px; }
          .ms-gallery-video, .ms-gallery-audio { grid-template-columns: minmax(0, 1fr); }
          .ms-create-backdrop { padding: 0; align-items: stretch; }
          .ms-create-dialog { width: 100%; max-height: none; height: 100%; border-radius: 0 !important; }
          .ms-create-body { padding: 16px; }
          .ms-composer-options { grid-template-columns: 1fr; }
          .ms-tts-controls,
          .ms-voice-form-grid { grid-template-columns: 1fr; }
          .ms-voice-picker-row { grid-template-columns: 1fr; }
          .ms-voice-picker-row button { width: 100%; justify-content: center; }
          .ms-voice-backdrop { padding: 0; align-items: stretch; }
          .ms-voice-dialog {
            width: 100%;
            max-height: none;
            height: 100%;
            border-radius: 0;
          }
          .ms-voice-dialog-body { padding: 16px; }
          .ms-voice-dialog-footer {
            position: sticky;
            bottom: 0;
            flex-direction: column;
            align-items: stretch;
            padding: 12px 16px;
          }
          .ms-voice-dialog-footer > * { width: 100%; }
          .ms-composer-footer {
            position: sticky;
            bottom: -16px;
            z-index: 2;
            align-items: stretch;
            flex-direction: column;
            margin-bottom: -16px;
            padding: 16px 0;
            background: var(--bg-card);
          }
          .ms-composer-actions { display: grid; grid-template-columns: 1fr 1fr; margin-left: 0; }
          .ms-composer-actions button { width: 100%; }
        }
      `}),a("nav",{className:"ms-kind-tabs flex items-center flex-shrink-0 overflow-x-auto border-b border-border px-2 sm:px-4",role:"tablist","aria-label":"Media type",children:Object.keys(or).map((i)=>{let u=i==="audio_tts"?"audio":i,n=t===u,y=S?S[i]?.bound:!1;return r("button",{onClick:()=>o(u),role:"tab","aria-selected":n,"aria-controls":"media-studio-panel",className:"flex flex-shrink-0 items-center gap-1.5 px-3 py-2.5 text-sm border-b-2 transition-colors "+(n?"border-accent text-text":"border-transparent text-text-muted hover:text-text"),children:[a(fr,{kind:i}),or[i],a(cr,{bound:y})]},u)})}),t==="audio"&&r("div",{className:"flex items-center gap-1 px-4 py-1.5 border-b border-border bg-bg-card",role:"tablist","aria-label":"Audio type",children:[a(rr,{label:"TTS",active:s==="audio_tts",onClick:()=>l("audio_tts"),bound:!!S?.audio_tts.bound}),a(rr,{label:"SFX",active:s==="audio_sfx",onClick:()=>l("audio_sfx"),bound:!!S?.audio_sfx.bound})]}),S&&!qe&&r("div",{className:"px-4 py-2 text-xs text-text-muted bg-bg-card border-b border-border",children:["No provider bound for ",a("strong",{className:"text-text",children:d}),". Open the app settings to pick one."]}),r("div",{className:"ms-media-main flex-1 flex min-h-0",children:[r("div",{id:"media-studio-panel",role:"tabpanel",className:"ms-media-content flex-1 flex flex-col gap-4 min-w-0 min-h-0",children:[r("div",{className:"flex items-center justify-between gap-3 flex-wrap",children:[r("div",{className:"min-w-0",children:[a("div",{className:"text-sm font-medium text-text",children:Ro}),B&&B!==Ro&&r("div",{role:B.startsWith("Error")||B.startsWith("Delete failed")?"alert":"status",className:"flex items-center gap-1 text-xs text-text-dim min-w-0",children:[a("span",{className:"truncate",title:B,children:B}),(B.startsWith("Error")||B.startsWith("Delete failed"))&&a("button",{type:"button",onClick:()=>c(""),className:"flex-shrink-0 px-1 text-text-muted hover:text-text","aria-label":"Dismiss error",title:"Dismiss",children:"×"})]})]}),r("button",{onClick:()=>{c(""),ue(!0)},disabled:!qe,className:"flex items-center gap-2 px-3 py-2 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50",title:qe?`Create a new ${wt[d]}`:"Bind a provider first",children:[a("span",{"aria-hidden":"true",className:"text-base leading-none",children:"+"}),"New ",wt[d]]})]}),Me&&r(Ss,{title:ne?"Edit image":`Create ${wt[d]}`,onClose:()=>ue(!1),children:[(d==="image"||ka)&&a(Hs,{projectId:e,sources:J,maxSources:pt,onAdd:mt,onRemove:Jr,onClear:()=>ot([]),onError:c,referencePurpose:Po?be:void 0,onReferencePurposeChange:Ir,promptReferences:jr,onInsertPromptReference:Zr,hint:ka?pt>1?"Reference images for this video model":"Source image for the image-to-video model (required)":void 0}),a(ks,{kind:d,prompt:z,setPrompt:ia,promptInputRef:lt,promptLength:ft,promptLimit:ya,promptTooLong:wa,generate:es,createDraft:as,generating:E,creatingDraft:le,disabled:!qe||xo||d==="music"&&!A||ne&&Vr,isEditMode:ne,liveModels:xa,liveProvider:go,imageProvider:Ke,imageModel:se,setImageModel:Rt,imageSize:ua,setImageSize:Ft,imageResolution:na,setImageResolution:Bt,imageQuality:He,setImageQuality:Oa,imageFormat:fa,setImageFormat:Lr,editModel:he,setEditModel:po,editSourceLimit:Xe,editModels:mo||xa?.filter((i)=>i.supports_image_edit)||[],videoModel:W,setVideoModel:_t,audioModel:Le,setAudioModel:Ga,sfxModel:Ce,setSfxModel:Nt,musicModel:ce,setMusicModel:Ut,music:Se,setMusic:Re,sunoUnavailable:br,createPlan:()=>gt("plan"),currentModel:A,safeMode:ma,setSafeMode:Cr,duration:Te,setDuration:ho,aspect:De,setAspect:Ha,videoNoSound:Va,setVideoNoSound:hr,videoResolution:ca,setVideoResolution:qt,voice:xe,setVoice:pa,avatars:Ot,selectedAvatar:ye,setSelectedAvatar:Ht,avatarCaps:Ja,avatarCreateJobs:Dr,avatarCreateOpen:Fr,setAvatarCreateOpen:Br,avatarCreateName:Vt,setAvatarCreateName:Gt,avatarCreateSourceType:pe,setAvatarCreateSourceType:zt,avatarCreateSource:ga,setAvatarCreateSource:Wt,avatarCreatePrompt:Za,setAvatarCreatePrompt:$t,avatarCreating:Kt,createAvatar:Qr,avatarProvider:Ca?.slug||"",avatarEngine:Wa,setAvatarEngine:yr,avatarResolution:$a,setAvatarResolution:wr,avatarAspect:Ka,setAvatarAspect:kr,avatarMotionPrompt:Xa,setAvatarMotionPrompt:Pr,avatarExpressiveness:ja,setAvatarExpressiveness:Ar,voices:Qa,voiceIdentities:Ya,voiceCreateOpen:_r,setVoiceCreateOpen:jt,voiceCreateName:Jt,setVoiceCreateName:Zt,voiceCreateProvider:Qt,setVoiceCreateProvider:Nr,voiceCreateSourceType:Yt,setVoiceCreateSourceType:Er,voiceCreateDescription:eo,setVoiceCreateDescription:ao,voiceCreateModel:to,setVoiceCreateModel:Ur,voiceCreatePreviewText:Fe,setVoiceCreatePreviewText:oo,voiceCreateEnhance:Be,setVoiceCreateEnhance:Or,voiceCreateAudio:et,setVoiceCreateAudio:ro,voiceCreateAudioFilename:at,setVoiceCreateAudioFilename:so,voiceCreateTranscript:tt,setVoiceCreateTranscript:lo,voiceCreateLanguage:io,setVoiceCreateLanguage:uo,voiceCreating:no,createVoice:Yr,onError:c,audioProviders:Sa,audioFormat:ve,setAudioFormat:co,audioSpeed:Ve,setAudioSpeed:Hr,storageBound:!!S?.storage?.bound,storageFolder:we,setStorageFolder:Xr,storageFolderDefault:Ks(d),folderSuggestions:Kr,estimate:Lo,estimateLoading:zr,sourceRequiredMissing:Ao,draftBlocked:Mo})]}),a("div",{className:"flex-1 overflow-auto border border-border rounded",children:f.length===0&&!(N&&N.kind===d)&&wo.length===0?a("div",{className:"py-12 px-6 text-center text-text-muted text-sm",children:D?"Loading…":B||"No generations yet for this kind."}):r(K,{children:[a(Zs,{kind:d,items:f,selectedId:j?.id??null,onSelect:F,onOpenLightbox:G,onGenerateDraft:ts,generating:!!N&&N.kind===d,generatingPrompt:N?.prompt||"",generatingModel:N?.model||"",generatingCostUSD:N?.costUSD||0,pendingJobs:wo,generatingDraftId:la}),b&&x&&a("div",{className:"flex justify-center px-3 py-4 border-t border-border",children:a("button",{onClick:()=>me(x),disabled:L,className:"px-4 py-2 text-sm border border-border rounded text-text hover:border-accent disabled:opacity-50",children:L?"Loading…":"Load more"})})]})})]}),j&&a(Ys,{onEditMusic:j.kind==="music"&&j.provider==="gemini"?()=>{za("gemini:lyria-4"),Re({...ra,editId:j.id}),ia(""),F(null),ue(!0)}:void 0,selected:j,onClose:()=>F(null),deleting:O===j.id,onDelete:()=>os(j),onUseAsReference:j.kind==="image"&&j.storage_ids.length>0?()=>{let i=j.storage_ids[0];mt(`storage:${i}`,`Storage #${i}`),F(null),o("image"),ue(!0)}:void 0})]}),fe&&a(sd,{generation:fe,busy:O===fe.id,error:Ua,onCancel:()=>{if(O)return;Ae(null),Ie("")},onConfirm:()=>rs(fe)}),re&&a(ad,{item:re,onClose:()=>G(null),onUseAsReference:re.kind==="image"&&re.storage_ids.length>0?()=>{let i=re.storage_ids[0];mt(`storage:${i}`,`Storage #${i}`),G(null),o("image"),ue(!0)}:void 0})]})}function Ss({title:e,onClose:t,children:o}){let s=X(null),l=X(t);return l.current=t,_(()=>{let d=document.activeElement instanceof HTMLElement?document.activeElement:null,f=(p)=>{if(s.current?.querySelector('[role="dialog"][aria-modal="true"]'))return;if(p.key==="Escape"){l.current();return}if(p.key!=="Tab"||!s.current)return;let I=Array.from(s.current.querySelectorAll("button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), a[href]"));if(I.length===0)return;let b=I[0],M=I[I.length-1];if(p.shiftKey&&document.activeElement===b)p.preventDefault(),M.focus();else if(!p.shiftKey&&document.activeElement===M)p.preventDefault(),b.focus()};return window.addEventListener("keydown",f),s.current?.querySelector("textarea")?.focus(),()=>{window.removeEventListener("keydown",f),d?.focus()}},[]),a("div",{className:"ms-create-backdrop",onMouseDown:t,children:r("div",{ref:s,role:"dialog","aria-modal":"true","aria-labelledby":"media-create-title",className:"ms-create-dialog border border-border rounded bg-bg-card",onMouseDown:(d)=>d.stopPropagation(),children:[r("header",{className:"flex items-center justify-between gap-4 px-5 py-4 border-b border-border flex-shrink-0",children:[a("h2",{id:"media-create-title",className:"text-base font-semibold text-text",children:e}),a("button",{onClick:t,"aria-label":"Close creation dialog",className:"text-text-muted hover:text-text leading-none px-2 py-1",style:{fontSize:22},children:"×"})]}),a("div",{className:"ms-create-body",children:o})]})})}function fr({kind:e}){if(e==="image")return a(vs,{});if(e==="video")return a(hs,{});if(e==="music")return a(bs,{});if(e==="avatar")return a(ys,{});return a(Is,{})}function ys(){return r("svg",{"aria-hidden":"true",width:"14",height:"14",viewBox:"0 0 16 16",fill:"none",stroke:"currentColor",strokeWidth:"1.5",children:[a("circle",{cx:"8",cy:"5.5",r:"2.5"}),a("path",{d:"M3 13.5c0-2.8 2.2-4.5 5-4.5s5 1.7 5 4.5"})]})}function cr({bound:e}){return a("span",{"aria-hidden":"true",className:"rounded-full ml-1",style:{width:6,height:6,background:e?"var(--apteva-accent, #4ade80)":"var(--apteva-text-dim, #555)"}})}function rr({label:e,active:t,bound:o,onClick:s}){return r("button",{onClick:s,role:"tab","aria-selected":t,className:"flex items-center gap-1.5 px-2.5 py-1 text-xs rounded transition-colors "+(t?"bg-bg-input text-text":"text-text-muted hover:text-text"),children:[e,a(cr,{bound:o})]})}function ws({p:e}){let t=ge(e.musicModel),o=yt(e.musicModel),s=e.music,l=(f)=>e.setMusic({...s,...f}),d="block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text";return r(K,{children:[e.sunoUnavailable&&a("p",{className:"w-full text-xs text-text-muted",children:"Suno tools unavailable. Check the OAuth connection and server version."}),s.editId>0?r("div",{className:"text-sm",children:["Editing track #",s.editId," · Each edit is billed separately.",a("button",{type:"button",className:"ml-2 text-accent",onClick:()=>l({editId:0}),children:"Cancel edit"})]}):t&&r(K,{children:[!s.plan&&r(K,{children:[r("label",{className:"text-xs text-text-muted",children:["Arrangement",r("select",{className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",value:s.instrumental?"instrumental":"vocals",onChange:(f)=>l({instrumental:f.target.value==="instrumental"}),children:[a("option",{value:"instrumental",children:"Instrumental"}),a("option",{value:"vocals",children:"Vocals"})]})]}),o.max>0&&a(Na,{label:t==="gemini"?"Target length (s)":"Duration (s)",value:Math.min(o.max,Math.max(o.min,e.duration)),onChange:e.setDuration,min:o.min,max:o.max}),t==="suno"&&r("label",{className:"text-xs text-text-muted",children:["Title",a("input",{className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",value:s.title,onChange:(f)=>l({title:f.target.value})})]}),r("label",{className:"text-xs text-text-muted grow",children:["Style",a("input",{className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",placeholder:"Genre, tempo, instruments",value:s.style,onChange:(f)=>l({style:f.target.value})})]}),!s.instrumental&&r("label",{className:"w-full text-xs text-text-muted",children:[t==="mureka"?"Lyrics (required)":"Lyrics (optional)",a("textarea",{className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",rows:4,maxLength:5e3,value:s.lyrics,onChange:(f)=>l({lyrics:f.target.value})})]})]}),t==="elevenlabs"&&r(K,{children:[a("button",{type:"button",className:"text-sm text-accent disabled:opacity-50",disabled:e.disabled||!e.prompt.trim()||e.generating||e.creatingDraft,onClick:e.createPlan,children:s.plan?"Revise plan":"Create plan"}),s.plan&&r(K,{children:[a("button",{type:"button",className:"text-sm",onClick:()=>l({plan:"",seed:""}),children:"Discard plan"}),r("label",{className:"w-full text-xs text-text-muted",children:["Composition plan · Generate uses this plan. To change it with the prompt, choose Revise plan.",a("textarea",{rows:7,className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text font-mono",value:s.plan,onChange:(f)=>l({plan:f.target.value})})]}),r("label",{className:"text-xs text-text-muted",children:["Seed (optional)",a("input",{type:"number",min:0,max:2147483647,className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",value:s.seed,onChange:(f)=>l({seed:f.target.value})})]})]})]})]}),t==="gemini"&&!s.editId&&r("label",{className:"text-xs text-text-muted",children:["Instrumental reference (optional)",a("input",{type:"number",min:1,placeholder:"Storage file ID",className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",value:s.audioRef,onChange:(f)=>l({audioRef:f.target.value})})]}),t==="gemini"&&r("label",{className:"text-sm",children:[a("input",{type:"checkbox",checked:s.wav,onChange:(f)=>l({wav:f.target.checked})})," WAV"]})]})}function ks(e){let t=e.isEditMode?"Edit instruction — 'remove the tree', 'change sky to sunset'":e.kind==="avatar"?"Script the avatar will speak…":e.kind==="audio_tts"?"Text to speak":e.kind==="music"?e.music.editId?"Describe the changes to this track":"A jazzy lo-fi loop with piano":e.kind==="video"?"A cat walking through a sunlit garden":e.kind==="audio_sfx"?"A door creaking open":"a cat in a hat",o=e.avatars.find((h)=>h.id===e.selectedAvatar),s=e.currentModel?.provider||ge(e.audioModel)||e.audioProviders[0]?.slug||"",l=e.audioProviders.filter((h)=>h.slug==="elevenlabs"||h.slug==="fish-audio"||h.slug==="cartesia"||h.slug==="minimax-audio"),d=l.some((h)=>h.slug===e.voiceCreateProvider)?e.voiceCreateProvider:l.some((h)=>h.slug===s)?s:l[0]?.slug||"",f=l.length>1,p=e.voiceIdentities.filter((h)=>h.status==="ready"&&h.provider_identity_id).map((h)=>({id:f?`${h.provider}:${h.provider_identity_id}`:h.provider_identity_id,name:h.name||h.provider_identity_id,provider:h.provider,preview:h.preview_url})),x=new Set(e.voices.map((h)=>h.id)),I=[...e.voices,...p.filter((h)=>!x.has(h.id))],b=Ko(s,I),M=(h)=>{e.setVoice(h)},D=()=>{let h=Da(s)?s:d;if(e.setVoiceCreateProvider(h),!Ee(h))e.setVoiceCreateSourceType("audio");e.setVoiceCreateOpen(!0)},P=e.kind==="avatar"&&e.avatarProvider==="heygen"&&Ct(e.avatarEngine,o),L=Ta(e.avatarEngine).maxChars,v=e.kind==="avatar"&&e.avatarProvider==="heygen"&&!!L&&e.avatarMotionPrompt.length>L,S=e.kind==="audio_tts"&&Aa(s)&&!e.voice;return r("div",{className:"ms-composer",children:[r("div",{children:[r("label",{className:"text-text-muted text-xs flex items-center justify-between gap-2",children:[a("span",{children:"Prompt"}),e.promptLimit>0&&r("span",{className:e.promptTooLong?"text-red":"text-text-dim",children:[e.promptLength,"/",e.promptLimit]})]}),a("textarea",{ref:e.promptInputRef,rows:7,value:e.prompt,onChange:(h)=>e.setPrompt(h.target.value),onKeyDown:(h)=>{if(h.key==="Enter"&&(h.metaKey||h.ctrlKey))e.generate()},placeholder:t,autoFocus:!0,className:`ms-prompt-input w-full bg-bg-input border rounded px-3 py-2.5 text-sm resize-y ${e.promptTooLong?"border-red":"border-border"}`})]}),r("div",{className:"ms-composer-options",children:[e.kind==="image"&&e.isEditMode&&a(Os,{model:e.editModel,setModel:e.setEditModel,format:e.imageFormat,setFormat:e.setImageFormat,maxSources:e.editSourceLimit,liveModels:e.editModels,liveProvider:e.liveProvider}),e.kind==="image"&&!e.isEditMode&&a(Vs,{model:e.imageModel,setModel:e.setImageModel,size:e.imageSize,setSize:e.setImageSize,imageResolution:e.imageResolution,setImageResolution:e.setImageResolution,quality:e.imageQuality,setQuality:e.setImageQuality,format:e.imageFormat,setFormat:e.setImageFormat,liveModels:e.liveModels,liveProvider:e.liveProvider,selectedProvider:e.imageProvider,currentModel:e.currentModel,aspect:e.aspect,setAspect:e.setAspect}),e.kind==="video"&&r(K,{children:[a(qa,{model:e.videoModel,setModel:e.setVideoModel,liveModels:e.liveModels,liveProvider:e.liveProvider}),a(Ws,{durations:e.currentModel?.durations,value:e.duration,onChange:e.setDuration}),a(mr,{aspects:e.currentModel?.aspect_ratios,value:e.aspect,onChange:e.setAspect,disabledHint:e.currentModel&&!vt(e.currentModel.aspect_ratios,!0)?e.currentModel.model_type==="image-to-video"?"Inherited from source image":"Not supported by this model":void 0}),e.currentModel?.resolutions&&e.currentModel.resolutions.length>0&&a(gr,{resolutions:e.currentModel.resolutions,value:e.videoResolution,onChange:e.setVideoResolution}),a(Us,{value:e.videoNoSound,onChange:e.setVideoNoSound,configurable:e.currentModel?.audio_configurable})]}),e.kind==="audio_tts"&&r("div",{className:"ms-tts-settings",children:[r("div",{className:"ms-tts-controls",children:[a(qa,{model:e.audioModel,setModel:e.setAudioModel,liveModels:e.liveModels,liveProvider:e.liveProvider,label:s==="deepgram"?"Voice model":"Provider & model"}),Ma(s).length>0&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Format"}),a("select",{value:e.audioFormat,onChange:(h)=>e.setAudioFormat(h.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:Ma(s).map((h)=>a("option",{value:h,children:h.toUpperCase()},h))})]}),(s==="fish-audio"||s==="cartesia"||s==="minimax-audio")&&a(Na,{label:"Speed",value:e.audioSpeed,onChange:e.setAudioSpeed,min:.5,max:2,step:.1})]}),Aa(s)&&a(Gs,{voice:e.voice,provider:s,voices:b,onChange:M,canCreate:l.length>0,onCreate:D}),l.length>0&&a(As,{providers:l,provider:d,setProvider:e.setVoiceCreateProvider,sourceType:e.voiceCreateSourceType,setSourceType:e.setVoiceCreateSourceType,open:e.voiceCreateOpen,setOpen:e.setVoiceCreateOpen,name:e.voiceCreateName,setName:e.setVoiceCreateName,description:e.voiceCreateDescription,setDescription:e.setVoiceCreateDescription,model:e.voiceCreateModel,setModel:e.setVoiceCreateModel,previewText:e.voiceCreatePreviewText,setPreviewText:e.setVoiceCreatePreviewText,enhance:e.voiceCreateEnhance,setEnhance:e.setVoiceCreateEnhance,audio:e.voiceCreateAudio,setAudio:e.setVoiceCreateAudio,audioFilename:e.voiceCreateAudioFilename,setAudioFilename:e.setVoiceCreateAudioFilename,transcript:e.voiceCreateTranscript,setTranscript:e.setVoiceCreateTranscript,language:e.voiceCreateLanguage,setLanguage:e.setVoiceCreateLanguage,creating:e.voiceCreating,createVoice:e.createVoice,onError:e.onError})]}),e.kind==="audio_sfx"&&r(K,{children:[a(qa,{model:e.sfxModel,setModel:e.setSfxModel,liveModels:e.liveModels,liveProvider:e.liveProvider}),a(Na,{label:"Duration (s)",value:e.duration,onChange:e.setDuration,min:1,max:30})]}),e.kind==="music"&&r(K,{children:[a(qa,{model:e.musicModel,setModel:e.setMusicModel,liveModels:e.liveModels,liveProvider:e.liveProvider}),a(ws,{p:e})]}),e.kind==="avatar"&&a(Ms,{provider:e.avatarProvider,caps:e.avatarCaps,jobs:e.avatarCreateJobs,open:e.avatarCreateOpen,setOpen:e.setAvatarCreateOpen,name:e.avatarCreateName,setName:e.setAvatarCreateName,sourceType:e.avatarCreateSourceType,setSourceType:e.setAvatarCreateSourceType,source:e.avatarCreateSource,setSource:e.setAvatarCreateSource,prompt:e.avatarCreatePrompt,setPrompt:e.setAvatarCreatePrompt,creating:e.avatarCreating,createAvatar:e.createAvatar,onError:e.onError}),e.kind==="avatar"&&a(Rs,{avatars:e.avatars,selected:e.selectedAvatar,setSelected:e.setSelectedAvatar}),e.kind==="avatar"&&e.avatarProvider==="heygen"&&a(Ns,{prompt:e.prompt,selectedAvatar:o,engine:e.avatarEngine,setEngine:e.setAvatarEngine,resolution:e.avatarResolution,setResolution:e.setAvatarResolution,aspect:e.avatarAspect,setAspect:e.setAvatarAspect,motionPrompt:e.avatarMotionPrompt,setMotionPrompt:e.setAvatarMotionPrompt,expressiveness:e.avatarExpressiveness,setExpressiveness:e.setAvatarExpressiveness}),e.kind==="avatar"&&e.voices.length>0&&a(zs,{voice:e.voice,setVoice:e.setVoice,voices:e.voices}),e.kind==="image"&&a(Es,{value:e.safeMode,onChange:e.setSafeMode}),e.storageBound&&a($s,{value:e.storageFolder,onChange:e.setStorageFolder,placeholder:e.storageFolderDefault,suggestions:e.folderSuggestions})]}),r("div",{className:"ms-composer-footer border-border",children:[a(Ps,{estimate:e.estimate,loading:e.estimateLoading}),r("div",{className:"ms-composer-actions flex items-center gap-2",children:[a("button",{onClick:e.createDraft,disabled:!e.prompt.trim()||e.promptTooLong||e.generating||e.creatingDraft||e.disabled||e.sourceRequiredMissing||e.draftBlocked,title:e.sourceRequiredMissing?"The selected video model requires a source image":e.draftBlocked?"Drafts require Storage references or HTTP(S) source URLs":void 0,className:"px-3 py-2 text-sm border border-border rounded text-text-muted hover:text-text hover:border-accent disabled:opacity-50",children:e.creatingDraft?"Saving…":"Save draft"}),a("button",{onClick:e.generate,disabled:!e.prompt.trim()||e.promptTooLong||e.generating||e.creatingDraft||e.disabled||P||v||e.sourceRequiredMissing||S,className:"px-4 py-2 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50",title:P?`Selected avatar does not support ${Ba(e.avatarEngine)}`:v?`Motion prompt is limited to ${L} characters`:e.sourceRequiredMissing?"The selected video model requires a source image":S?"Select a voice":void 0,children:e.generating?"Generating…":e.isEditMode?"Generate edit":e.kind==="avatar"?"Generate video":"Generate"})]})]})]})}function Ps({estimate:e,loading:t}){let o=ee(e?.cost_usd||0),s=t?"estimating":o?`est. ${o}`:e&&!e.available?"cost unavailable":"";if(!s)return null;return a("div",{className:"px-2 py-1 rounded border border-border bg-bg-card text-xs text-text-muted",title:e?.source||"estimate",children:s})}function As({providers:e,provider:t,setProvider:o,sourceType:s,setSourceType:l,open:d,setOpen:f,name:p,setName:x,description:I,setDescription:b,model:M,setModel:D,previewText:P,setPreviewText:L,enhance:v,setEnhance:S,audio:h,setAudio:B,audioFilename:c,setAudioFilename:E,transcript:k,setTranscript:N,language:C,setLanguage:le,creating:ie,createVoice:la,onError:Oe}){let O=t||e[0]?.slug||"",ae=Ee(O)?s:"audio",fe=X(null),Ae=At();_(()=>{if(!d)return;let F=document.activeElement instanceof HTMLElement?document.activeElement:null,re=(G)=>{if(G.key==="Escape"&&!ie){f(!1);return}if(G.key!=="Tab"||!fe.current)return;let Me=Array.from(fe.current.querySelectorAll("button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled])"));if(Me.length===0)return;let ue=Me[0],z=Me[Me.length-1];if(G.shiftKey&&document.activeElement===ue)G.preventDefault(),z.focus();else if(!G.shiftKey&&document.activeElement===z)G.preventDefault(),ue.focus()};return window.addEventListener("keydown",re),window.setTimeout(()=>{fe.current?.querySelector('input[type="text"]')?.focus()},0),()=>{window.removeEventListener("keydown",re),F?.focus()}},[d,ie,f]);let Ua=!!h.trim(),Ie=I.trim().length>=20,j=(F)=>{if(!F)return;let re=Ra(F,"audio");if(re){Oe(re);return}let G=new FileReader;G.onload=()=>{B(String(G.result||"")),E(F.name)},G.onerror=()=>Oe(`Could not read ${F.name}.`),G.readAsDataURL(F)};if(!d)return null;return a("div",{className:"ms-voice-backdrop",onMouseDown:()=>!ie&&f(!1),children:r("div",{ref:fe,role:"dialog","aria-modal":"true","aria-labelledby":Ae,className:"ms-voice-dialog",onMouseDown:(F)=>F.stopPropagation(),children:[r("header",{className:"flex items-center justify-between gap-4 px-5 py-4 border-b border-border flex-shrink-0",children:[r("div",{className:"min-w-0",children:[a("h3",{id:Ae,className:"text-base font-semibold text-text",children:"New custom voice"}),a("span",{className:"text-text-dim text-xs",children:sa(O)})]}),a("button",{type:"button",onClick:()=>f(!1),disabled:ie,"aria-label":"Close custom voice dialog",title:"Close",className:"p-2 text-text-muted hover:text-text disabled:opacity-50",children:a(ta,{size:18})})]}),r("div",{className:"ms-voice-dialog-body",children:[r("div",{className:"ms-voice-form-grid",children:[r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Provider"}),a("select",{value:O,onChange:(F)=>{if(o(F.target.value),!Ee(F.target.value))l("audio")},className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:e.map((F)=>a("option",{value:F.slug,children:sa(F.slug)},F.slug))})]}),a(Ue,{label:"Voice name",value:p,onChange:x,placeholder:"Narrator"})]}),Ee(O)&&r("div",{children:[a("label",{className:"text-text-muted text-xs block mb-1",children:"Method"}),r("div",{className:"ms-voice-mode",role:"group","aria-label":"Voice creation method",children:[a("button",{type:"button","data-active":ae==="audio",onClick:()=>l("audio"),children:"Clone audio"}),a("button",{type:"button","data-active":ae==="prompt",onClick:()=>l("prompt"),children:"Design voice"})]})]}),ae==="prompt"&&O==="elevenlabs"&&a("div",{className:"ms-voice-form-grid",children:r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Design model"}),r("select",{value:M,onChange:(F)=>D(F.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:[a("option",{value:"eleven_ttv_v3",children:"Eleven v3"}),a("option",{value:"eleven_multilingual_ttv_v2",children:"Multilingual v2"})]})]})}),ae==="audio"&&r("div",{className:"ms-voice-form-grid",children:[r("div",{style:{gridColumn:"1 / -1"},children:[a("label",{className:"text-text-muted text-xs block",children:"Audio sample"}),r("div",{className:"flex items-stretch gap-2",children:[r("label",{className:"inline-flex items-center justify-center gap-2 px-3 py-2 border border-border rounded text-accent text-xs cursor-pointer hover:border-accent flex-shrink-0",children:[a(Ye,{size:14}),c||"Choose audio",a("input",{type:"file",accept:"audio/*",className:"hidden",onChange:(F)=>j(F.target.files?.[0])})]}),a("input",{type:"text",value:h.startsWith("data:")?"":h,onChange:(F)=>{B(F.target.value),E("")},placeholder:"storage:123 or https://...",className:"flex-1 bg-bg-input border border-border rounded px-3 py-2 text-sm min-w-0"})]})]}),O==="cartesia"&&a(Ue,{label:"Language",value:C,onChange:le,placeholder:"en"}),r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Transcript"}),a("textarea",{value:k,onChange:(F)=>N(F.target.value),rows:2,className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]})]}),ae==="prompt"&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Voice description"}),a("textarea",{value:I,onChange:(F)=>b(F.target.value),placeholder:"Warm, composed narrator with clear pacing and a polished studio tone.",rows:4,className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]}),ae==="prompt"&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Preview text"}),a("textarea",{value:P,onChange:(F)=>L(F.target.value),placeholder:O==="minimax-audio"?"Text for the MiniMax voice preview.":"Optional. Leave empty to let ElevenLabs generate preview text.",rows:2,className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]})]}),r("footer",{className:"ms-voice-dialog-footer",children:[O!=="cartesia"?r("label",{className:"inline-flex items-center gap-2 text-xs text-text-muted cursor-pointer select-none",children:[a("input",{type:"checkbox",checked:v,onChange:(F)=>S(F.target.checked),style:{accentColor:"var(--accent)"}}),ae==="audio"?O==="elevenlabs"?"Clean audio":O==="minimax-audio"?"Clean and normalize":"Enhance audio":"Enhance description"]}):a("span",{className:"text-text-dim text-xs",children:"Audio clone · Cartesia"}),r("div",{className:"flex items-center justify-end gap-2",children:[a("button",{type:"button",onClick:()=>f(!1),disabled:ie,className:"px-3 py-2 text-sm border border-border rounded text-text-muted hover:text-text disabled:opacity-50",children:"Cancel"}),a("button",{type:"button",onClick:la,disabled:ie||!p.trim()||!O||(ae==="audio"?!Ua:!Ie),className:"px-4 py-2 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50",children:ie?"Creating...":ae==="audio"?"Clone voice":"Create voice"})]})]})]})})}function Ms({provider:e,caps:t,jobs:o,open:s,setOpen:l,name:d,setName:f,sourceType:p,setSourceType:x,source:I,setSource:b,prompt:M,setPrompt:D,creating:P,createAvatar:L,onError:v}){let S=(t?.source_types||["photo"]).filter((k)=>k==="photo"||k==="prompt"||k==="video"),h=S.length>0?S:["photo"],B=o.filter((k)=>k.status==="queued"||k.status==="training"),c=o.filter((k)=>k.status==="failed"),E=(k)=>{let N=Ra(k,"image");if(N){v(N);return}let C=new FileReader;C.onload=()=>b(String(C.result||"")),C.onerror=()=>v(`Could not read ${k.name}.`),C.readAsDataURL(k)};return r("div",{style:{flexBasis:"100%"},className:"ms-option-wide border border-border rounded p-2 bg-bg-card",children:[r("div",{className:"flex items-center gap-2",children:[a("button",{onClick:()=>l(!s),className:"text-xs px-2 py-1 border border-border rounded text-accent hover:border-accent",disabled:!e,children:s?"Close avatar creator":"Create avatar"}),B.length>0&&r("span",{className:"text-text-dim",style:{fontSize:10},children:[B.length," creating"]}),c.length>0&&r("span",{style:{fontSize:10,color:"var(--apteva-danger, #ef4444)"},children:[c.length," failed"]})]}),s&&r("div",{className:"flex items-end gap-2 flex-wrap mt-2",children:[a(Ue,{label:"Name",value:d,onChange:f,placeholder:"Avatar name"}),r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Source"}),a("select",{value:p,onChange:(k)=>x(k.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:h.map((k)=>a("option",{value:k,children:k==="photo"?"Photo":k==="prompt"?"Prompt":"Video"},k))})]}),p==="photo"&&r(K,{children:[r("div",{className:"flex-1",style:{minWidth:220},children:[a("label",{className:"text-text-muted text-xs block",children:"Photo"}),a("input",{type:"text",value:I,onChange:(k)=>b(k.target.value),placeholder:"storage:123 or https://...",className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]}),r("label",{className:"text-xs px-2 py-1.5 border border-border rounded text-text hover:border-accent cursor-pointer",children:["Upload",a("input",{type:"file",accept:"image/*",onChange:(k)=>{let N=k.target.files?.[0];if(N)E(N);k.currentTarget.value=""},style:{display:"none"}})]})]}),p==="prompt"&&r("div",{className:"flex-1",style:{minWidth:260},children:[a("label",{className:"text-text-muted text-xs block",children:"Prompt"}),a("input",{type:"text",value:M,onChange:(k)=>D(k.target.value),className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]}),p==="video"&&r("div",{className:"flex-1",style:{minWidth:260},children:[a("label",{className:"text-text-muted text-xs block",children:"Video URL"}),a("input",{type:"text",value:I,onChange:(k)=>b(k.target.value),placeholder:"https://...",className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]}),a("button",{onClick:L,disabled:P||!d.trim()||(p==="photo"||p==="video")&&!I.trim()||p==="prompt"&&!M.trim(),className:"px-3 py-1.5 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50",children:P?"…":"Create"})]}),o.length>0&&a("div",{className:"flex gap-2 flex-wrap mt-2",children:o.slice(0,6).map((k)=>a(Ds,{job:k},k.id))})]})}function Ds({job:e}){let t=e.status==="failed",o=e.status==="completed";return r("div",{className:"border rounded px-2 py-1 bg-bg-input",style:{borderColor:t?"var(--apteva-danger, #ef4444)":o?"var(--apteva-accent, #4ade80)":"var(--apteva-border, #333)",fontSize:10,maxWidth:180},title:e.error||e.provider_avatar_id||e.name,children:[a("span",{className:"text-text truncate block",children:e.name||`#${e.id}`}),r("span",{className:"text-text-dim truncate block",children:["#",e.id," · ",e.provider," · ",e.status]})]})}function Rs({avatars:e,selected:t,setSelected:o}){if(e.length===0)return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Avatar"}),a("div",{className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text-dim",style:{minWidth:200},children:"no replicas — train one in your provider"})]});let s=Ts(e);return r("div",{className:"ms-option-wide",style:{flexBasis:"100%"},children:[r("label",{className:"text-text-muted text-xs block mb-1",children:["Avatar / replica (",e.length,")"]}),a("div",{className:"flex flex-col gap-2",style:{maxHeight:324,overflow:"auto",paddingRight:4},children:s.map((l)=>r("div",{children:[r("div",{className:"text-text-dim mb-1",style:{fontSize:10},children:[l.label," (",l.items.length,")"]}),a("div",{className:"flex gap-2 flex-wrap",children:l.items.map((d)=>a(Fs,{avatar:d,selected:d.id===t,onSelect:()=>o(d.id)},d.id))})]},l.key))})]})}function Fs({avatar:e,selected:t,onSelect:o}){let s=[e.name||e.id,e.status?`(${e.status})`:"",e.avatar_type?e.avatar_type.replace(/_/g," "):""].filter(Boolean);return r("button",{onClick:o,title:s.join(" "),className:"border rounded overflow-hidden text-left bg-bg-card "+(t?"border-accent":"border-border hover:border-accent"),style:{width:96},children:[a(Bs,{avatar:e}),a("div",{className:"text-text truncate px-1 pt-0.5",style:{fontSize:10},children:e.name||e.id}),a("div",{className:"text-text-dim truncate px-1 pb-0.5",style:{fontSize:9},children:qs(e)})]})}function Bs({avatar:e}){if(!e.thumbnail)return a("div",{className:"flex items-center justify-center text-text-dim",style:{width:96,height:96,background:"var(--apteva-bg-input, #222)",fontSize:10},children:e.name||e.id});if(e.thumbnail_type==="image"||_s(e.thumbnail))return a("img",{src:e.thumbnail,alt:"",loading:"lazy",style:{width:96,height:96,objectFit:"cover",display:"block"}});return a("video",{src:e.thumbnail,muted:!0,loop:!0,playsInline:!0,onMouseEnter:(t)=>t.currentTarget.play(),onMouseLeave:(t)=>t.currentTarget.pause(),style:{width:96,height:96,objectFit:"cover",display:"block"}})}function Ts(e){let t=(l)=>l.ownership==="private",o=(l)=>l.ownership!=="private";return[{key:"mine",label:"My avatars",items:e.filter(t)},{key:"photo",label:"Photo avatars",items:e.filter((l)=>o(l)&&l.avatar_type==="photo_avatar")},{key:"studio",label:"Studio avatars",items:e.filter((l)=>o(l)&&(l.avatar_type==="studio_avatar"||l.avatar_type==="digital_twin"))},{key:"library",label:"Library",items:e.filter((l)=>o(l)&&l.avatar_type!=="photo_avatar"&&l.avatar_type!=="studio_avatar"&&l.avatar_type!=="digital_twin")}].filter((l)=>l.items.length>0)}function qs(e){if(e.ownership==="private")return"mine";if(!e.avatar_type)return e.ownership==="public"?"library":"";return e.avatar_type.replace(/_/g," ")}function _s(e){let t=e.split("?",1)[0].toLowerCase();return t.endsWith(".png")||t.endsWith(".jpg")||t.endsWith(".jpeg")||t.endsWith(".webp")}function Ns({prompt:e,selectedAvatar:t,engine:o,setEngine:s,resolution:l,setResolution:d,aspect:f,setAspect:p,motionPrompt:x,setMotionPrompt:I,expressiveness:b,setExpressiveness:M}){let D=It(t),P=Qo(o),L=Ta(o),v=bt(L.expressiveness),S=Ct(o,t);_(()=>{if(!D.includes(o))s("auto")},[D.join("|"),o]),_(()=>{if(!P.includes(l))d(P[0])},[P.join("|"),l]),_(()=>{if(b&&!v.includes(b))M("")},[v.join("|"),b]);let h=ar(pr(e),o,t?.avatar_type,l),B=!!L.maxChars&&x.length>L.maxChars;return r(K,{children:[r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Engine"}),a("select",{value:D.includes(o)?o:"auto",onChange:(c)=>s(c.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:D.map((c)=>a("option",{value:c,children:Ba(c)},c))})]}),r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Resolution"}),a("select",{value:P.includes(l)?l:P[0],onChange:(c)=>d(c.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:P.map((c)=>a("option",{value:c,children:Yo(c)},c))})]}),r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Aspect"}),r("select",{value:f,onChange:(c)=>p(c.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:[a("option",{value:"16:9",children:"16:9"}),a("option",{value:"9:16",children:"9:16"})]})]}),v.length>0&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Expressiveness"}),r("select",{value:b,onChange:(c)=>M(c.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:[a("option",{value:"",children:"Engine default"}),v.map((c)=>a("option",{value:c,children:c.charAt(0).toUpperCase()+c.slice(1)},c))]})]}),a("div",{className:"text-text-dim text-xs pb-1",children:S?`${Ba(o)} unavailable for this avatar`:h?`est. ${ee(h)} API`:e.trim()?"no published rate":"est. after script"}),L.prompt&&r("div",{className:"ms-option-wide",children:[r("label",{className:"text-text-muted text-xs flex items-center justify-between gap-2",children:[a("span",{children:"Motion prompt (optional)"}),L.maxChars?r("span",{className:B?"text-red":"text-text-dim",children:[x.length,"/",L.maxChars]}):null]}),a("textarea",{value:x,onChange:(c)=>I(c.target.value),rows:2,placeholder:"Gestures, expression and posture, e.g. calm, open hand gestures, nods while listening",className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]})]})}function pr(e){let t=e.trim().split(/\s+/).filter(Boolean).length;if(t===0)return 0;return Math.max(5,t/2.5)}function Es({value:e,onChange:t}){return r("label",{className:"ms-option-check flex items-center gap-1.5 text-xs text-text-muted cursor-pointer select-none",title:"When on, Venice blurs adult-classified output. Off = pass-through (default).",children:[a("input",{type:"checkbox",checked:e,onChange:(o)=>t(o.target.checked),style:{accentColor:"var(--apteva-accent, #4ade80)"}}),"Safe mode"]})}function Us({value:e,onChange:t,configurable:o}){return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Audio"}),r("select",{value:e?"silent":"default",onChange:(s)=>t(s.target.value==="silent"),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",title:o===!1?"This model does not advertise configurable audio; silent output may already be its default.":"No sound sends audio=false to Venice video models that support generated audio.",children:[a("option",{value:"default",children:"Default"}),a("option",{value:"silent",children:"No sound"})]})]})}function Os({model:e,setModel:t,format:o,setFormat:s,maxSources:l,liveModels:d,liveProvider:f}){let p=d.length>0?d:xs.map((x)=>({id:x,label:x}));return r(K,{children:[r("div",{children:[r("label",{className:"text-text-muted text-xs block",children:["Edit model",r("span",{className:"text-text-dim ml-1",style:{fontSize:10},children:["· max ",l," ref",l===1?"":"s"]})]}),a("select",{value:e,onChange:(x)=>t(x.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",title:d.length>0?`${d.length} models from ${f}`:void 0,children:p.map((x)=>a("option",{value:x.id,children:x.label},x.id))})]}),r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Format"}),r("select",{value:o,onChange:(x)=>s(x.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:[a("option",{value:"png",children:"PNG"}),a("option",{value:"jpeg",children:"JPEG"}),a("option",{value:"webp",children:"WebP"})]})]})]})}function Hs({projectId:e,sources:t,maxSources:o,onAdd:s,onRemove:l,onClear:d,onError:f,hint:p,referencePurpose:x,onReferencePurposeChange:I,promptReferences:b,onInsertPromptReference:M}){let[D,P]=m(""),L=X(null),v=t.length>=o,S=(c)=>{let E=Ra(c,"image");if(E){f(E);return}let k=new FileReader;k.onload=()=>{let N=String(k.result||"");s(N,`Upload (${c.name})`)},k.onerror=()=>f(`Could not read ${c.name}.`),k.readAsDataURL(c)},h=(c)=>{c.preventDefault(),Array.from(c.dataTransfer.files||[]).slice(0,Math.max(0,o-t.length)).forEach(S)},B=()=>{let c=D.trim();if(!c||v)return;s(c,c.length>40?c.slice(0,37)+"...":c),P("")};return r("div",{onDrop:h,onDragOver:(c)=>c.preventDefault(),className:"flex flex-col gap-2 p-2 rounded bg-bg-card "+(t.length>0?"border border-accent":"border border-dashed border-border"),children:[x&&I&&r("div",{className:"flex items-center justify-between gap-3 flex-wrap",children:[a("span",{className:"text-text-muted text-xs font-medium",children:"Reference use"}),a("div",{role:"group","aria-label":"Reference use",className:"inline-flex border border-border rounded overflow-hidden",children:[["identity","Subject identity"],["reference","General reference"]].map(([c,E])=>a("button",{type:"button","aria-pressed":x===c,onClick:()=>I(c),className:"px-2.5 py-1.5 text-xs border-0 "+(x===c?"bg-accent text-bg font-bold":"bg-bg-input text-text-muted hover:text-text"),children:E},c))})]}),b&&b.length>0&&M&&r("div",{className:"flex items-start gap-2 flex-wrap",children:[a("span",{className:"text-text-muted text-xs font-medium py-1",children:"Prompt references"}),a("div",{className:"flex items-center gap-1.5 flex-wrap min-w-0",children:b.map((c)=>r("button",{type:"button",onClick:()=>M(c.token),className:"flex items-center gap-1.5 max-w-full px-2 py-1 text-xs border border-border rounded bg-bg-input text-text hover:border-accent",title:`Insert ${c.token} at the prompt cursor`,children:[a("span",{className:"text-text-dim truncate",children:c.label}),a("code",{className:"text-accent flex-shrink-0",children:c.token})]},c.token))})]}),t.length>0&&a("div",{className:"flex gap-2 overflow-x-auto pb-1",children:t.map((c,E)=>{let k=ed(c.value,e),N=x==="identity"?E===0?"Primary identity":`Identity angle ${E+1}`:`Reference ${E+1}`;return r("div",{className:"flex items-center gap-2 border border-border rounded p-1.5 bg-bg",style:{minWidth:180,maxWidth:240},children:[k?a("img",{src:k,alt:"",style:{width:44,height:44,objectFit:"cover",borderRadius:4,flexShrink:0}}):a("div",{style:{width:44,height:44,borderRadius:4,background:"var(--apteva-bg-input, #222)",flexShrink:0},className:"flex items-center justify-center text-text-dim text-xs",children:"ref"}),r("div",{className:"min-w-0 flex-1",children:[a("div",{className:"text-text-dim",style:{fontSize:10},children:N}),a("div",{className:"text-xs text-text truncate",title:c.label,children:c.label||"(set)"})]}),a("button",{onClick:()=>l(E),"aria-label":`Remove ${N.toLowerCase()}`,className:"text-text-muted hover:text-text text-xs px-1.5 py-0.5 border border-border rounded",title:"Remove reference",children:"x"})]},`${c.value}-${E}`)})}),r("div",{className:"flex items-center justify-between gap-3 flex-wrap",children:[r("span",{className:"text-text-muted text-xs font-medium",children:[p||"Reference images",r("span",{className:"text-text-dim",children:[" · ",t.length,"/",o]})]}),r("div",{className:"flex items-center gap-2",children:[t.length>0&&a("button",{onClick:d,className:"text-text-muted hover:text-text text-xs px-2 py-1 border border-border rounded",children:"Clear"}),a("button",{disabled:v,onClick:()=>L.current?.click(),className:"text-xs px-2 py-1 border border-border rounded text-text hover:border-accent disabled:opacity-50",children:"Upload"})]}),a("input",{ref:L,type:"file",accept:"image/*",multiple:!0,onChange:(c)=>{Array.from(c.target.files||[]).slice(0,Math.max(0,o-t.length)).forEach(S),c.target.value=""},style:{display:"none"}})]}),r("div",{className:"flex items-end gap-2",children:[r("label",{className:"flex-1 min-w-0 text-text-muted text-xs",children:["Image URL",a("input",{type:"text",value:D,disabled:v,onChange:(c)=>P(c.target.value),onKeyDown:(c)=>{if(c.key==="Enter")B()},placeholder:v?"reference limit reached":"https://...",className:"block w-full mt-1 bg-bg-input border border-border rounded px-2 py-1.5 text-sm disabled:opacity-50"})]}),a("button",{onClick:B,disabled:v||!D.trim(),className:"px-3 py-1.5 text-sm border border-border rounded text-text hover:border-accent disabled:opacity-50",children:"Add"})]})]})}function Vs({model:e,setModel:t,size:o,setSize:s,imageResolution:l,setImageResolution:d,quality:f,setQuality:p,format:x,setFormat:I,liveModels:b,liveProvider:M,selectedProvider:D,currentModel:P,aspect:L,setAspect:v}){let S=b&&b.length>0,h=P?.pixel_sizes&&P.pixel_sizes.length>0?P.pixel_sizes:S?[]:lr[e]||["1024x1024"],B=!S||!P?.aspect_ratios?.length||!!P?.pixel_sizes?.length,c=!!P?.aspect_ratios?.length,E=!!P?.resolutions?.length,k=!S||D==="openai-api"||D==="openai-codex",N=!S||D==="openai-api"||D==="openai-codex"||D==="venice-ai";return r(K,{children:[r("div",{children:[r("label",{className:"text-text-muted text-xs block",children:["Model",S&&r("span",{className:"text-text-dim ml-1",style:{fontSize:10},children:["· ",M," (",b.length,")"]})]}),a("select",{value:e,onChange:(C)=>t(C.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:S?b.map((C)=>a("option",{value:C.id,children:gs(C)},C.id)):ms.map((C)=>a("option",{value:C,children:ps[C]},C))})]}),B&&(h.length>0?r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Size"}),a("select",{value:o,onChange:(C)=>s(C.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:h.map((C)=>a("option",{value:C,children:C},C))})]}):a(Ue,{label:"Size",value:o,onChange:s,placeholder:"720x1280"})),c&&a(mr,{aspects:P?.aspect_ratios,value:L,onChange:v}),E&&a(gr,{resolutions:P?.resolutions,value:l,onChange:d}),k&&e!=="dall-e-2"&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Quality"}),a("select",{value:f,onChange:(C)=>p(C.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:(nr(e)?ir:ur).map((C)=>a("option",{value:C,children:C},C))})]}),N&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Format"}),r("select",{value:x,onChange:(C)=>I(C.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:[a("option",{value:"png",children:"PNG"}),a("option",{value:"jpeg",children:"JPEG"}),a("option",{value:"webp",children:"WebP"})]})]})]})}function qa({model:e,setModel:t,liveModels:o,liveProvider:s,label:l="Model"}){let d=o||[];if(d.length===0)return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:l}),a("div",{className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text-dim",style:{minWidth:200},children:s?`loading ${s}…`:"no provider bound"})]});return r("div",{children:[r("label",{className:"text-text-muted text-xs block",children:[l,r("span",{className:"text-text-dim ml-1",style:{fontSize:10},children:["· ",s," (",d.length,")"]})]}),a("select",{value:e,onChange:(f)=>t(f.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",style:{maxWidth:280},children:d.map((f)=>{let p=f.model_type==="image-to-video"?" · img→vid":"",x=ee(f.price_usd||0),I=[p,x?` ${x}`:""].filter(Boolean).join("");return r("option",{value:f.id,children:[f.label||f.id,I]},f.id)})})]})}function Gs({voice:e,provider:t,voices:o,onChange:s,canCreate:l,onCreate:d}){let f=At(),p=new Map;for(let x of o){let I=x.provider||ge(x.id)||t,b=p.get(I)||[];b.push(x),p.set(I,b)}return r("div",{className:"ms-voice-picker",children:[a("div",{className:"ms-voice-picker-header",children:r("div",{className:"flex items-center gap-2 min-w-0",children:[a("label",{className:"text-text-muted text-xs font-semibold",htmlFor:f,children:"Voice"}),t&&a("span",{className:"ms-provider-label",children:sa(t)})]})}),r("div",{className:"ms-voice-picker-row",children:[r("select",{id:f,value:o.some((x)=>x.id===e)?e:"",onChange:(x)=>s(x.target.value),className:"bg-bg-input border border-border rounded px-3 py-2 text-sm",children:[a("option",{value:"",children:o.length>0?"Select a voice":`No ${sa(t)} voices available`}),Array.from(p.entries()).map(([x,I])=>a("optgroup",{label:sa(x),children:I.map((b)=>{let M=[b.language,b.gender].filter(Boolean).join(" · ");return r("option",{value:b.id,children:[b.name||b.id,M?` · ${M}`:""]},b.id)})},x))]}),l&&r("button",{type:"button",onClick:d,className:"inline-flex items-center gap-2 px-3 py-2 border border-border rounded text-accent text-xs font-semibold hover:border-accent",children:[a(Qe,{size:14}),"New custom voice"]})]})]})}function zs({voice:e,setVoice:t,voices:o}){return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Voice"}),a("select",{value:e,onChange:(s)=>t(s.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",style:{maxWidth:260},children:o.map((s)=>r("option",{value:s.id,children:[s.name||s.id,s.language?` · ${s.language}`:"",s.gender?` · ${s.gender}`:""]},s.id))})]})}function Ws({durations:e,value:t,onChange:o}){if(!e||e.length===0)return a(Na,{label:"Duration (s)",value:t,onChange:o,min:1,max:60});return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Duration"}),a("select",{value:`${t}s`,onChange:(s)=>{let l=parseInt(s.target.value.replace(/[^\d]/g,""),10);if(!isNaN(l))o(l)},className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:e.map((s)=>a("option",{value:s,children:s},s))})]})}function mr({aspects:e,value:t,onChange:o,disabledHint:s}){if(s)return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Aspect"}),a("div",{className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text-dim",style:{minWidth:160},title:s,children:s})]});if(!e||e.length===0)return a(Ue,{label:"Aspect",value:t,onChange:o});return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Aspect"}),a("select",{value:t,onChange:(l)=>o(l.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:e.map((l)=>a("option",{value:l,children:l},l))})]})}function gr({resolutions:e,value:t,onChange:o}){if(!e||e.length===0)return a(Ue,{label:"Resolution",value:t,onChange:o});return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Resolution"}),a("select",{value:t,onChange:(s)=>o(s.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:e.map((s)=>a("option",{value:s,children:s},s))})]})}function Na({label:e,value:t,onChange:o,min:s,max:l,step:d}){return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:e}),a("input",{type:"number",value:t,min:s,max:l,step:d,onChange:(f)=>o(Number(f.target.value)||0),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",style:{width:96}})]})}function Ue({label:e,value:t,onChange:o,placeholder:s}){return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:e}),a("input",{type:"text",value:t,onChange:(l)=>o(l.target.value),placeholder:s,className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",style:{width:140}})]})}function $s({value:e,onChange:t,placeholder:o,suggestions:s}){return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Output folder"}),a("input",{type:"text",value:e,onChange:(l)=>t(l.target.value),placeholder:o,list:"media-storage-folder-suggestions",className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",title:"Storage folder for generated output. Leave empty for the default."}),a("datalist",{id:"media-storage-folder-suggestions",children:s.map((l)=>a("option",{value:l},l))})]})}function Ks(e){if(e==="image")return"/.generated/images/";if(e==="video")return"/.generated/videos/";if(e==="music")return"/.generated/music/";if(e==="avatar")return"/.generated/avatars/";return"/.generated/audio/"}function Dt(e){if(e==="music")return"Music";if(e==="audio_sfx")return"Sound effect";if(e==="audio_tts")return"Voiceover";if(e==="avatar")return"Avatar video";return"Video"}function Ea(e){return e.thumbnail_b64?`data:image/jpeg;base64,${e.thumbnail_b64}`:void 0}function Xs(e){let t=new Set;for(let o of e||[]){let s=js(o.folder||"");if(s&&!Js(s))t.add(s)}return Array.from(t).sort().slice(0,40)}function js(e){let t=String(e||"").trim();if(!t)return"";let o=t.startsWith("/")?t:`/${t}`;return o.endsWith("/")?o:`${o}/`}function Js(e){return e.split("/").some((t)=>t.startsWith("."))}var kt="media-studio:player-play";function da({src:e,mediaType:t,label:o,durationSeconds:s=0,poster:l,variant:d="card"}){let f=At(),p=X(null),x=X(null),[I,b]=m(!1),[M,D]=m(!1),[P,L]=m(0),[v,S]=m(s>0?s:0);_(()=>{let C=(le)=>{if(le.detail!==f)p.current?.pause()};return window.addEventListener(kt,C),()=>window.removeEventListener(kt,C)},[f]),_(()=>{b(!1),L(0),S(s>0?s:0)},[e,s]);let h=()=>{window.dispatchEvent(new CustomEvent(kt,{detail:f}))},B=()=>{let C=p.current;if(!C)return;if(C.paused)h(),C.play().catch(()=>b(!1));else C.pause()},c=()=>{let C=p.current;if(!C)return;C.muted=!C.muted,D(C.muted)},E=()=>{let C=x.current;if(C?.requestFullscreen){C.requestFullscreen();return}p.current?.webkitEnterFullscreen?.()},k=()=>{let C=p.current?.duration||0;if(Number.isFinite(C)&&C>0)S(C)},N=r("div",{className:"ms-player-controls",children:[a("button",{type:"button",className:"ms-player-button",onClick:B,"aria-label":I?`Pause ${o}`:`Play ${o}`,title:I?"Pause":"Play",children:I?a(Ze,{size:16,strokeWidth:1.8}):a(Ne,{size:16,strokeWidth:1.8,fill:"currentColor"})}),a("input",{type:"range",className:"ms-player-range",min:0,max:Math.max(v,.01),step:.01,value:Math.min(P,Math.max(v,.01)),onChange:(C)=>{let le=Number(C.currentTarget.value);if(p.current)p.current.currentTime=le;L(le)},"aria-label":`Seek ${o}`}),r("span",{className:"ms-player-time",children:[ht(P)," / ",ht(v)]}),a("button",{type:"button",className:"ms-player-button",onClick:c,"aria-label":M?`Unmute ${o}`:`Mute ${o}`,title:M?"Unmute":"Mute",children:M?a(aa,{size:16,strokeWidth:1.8}):a(ea,{size:16,strokeWidth:1.8})}),t==="video"&&a("button",{type:"button",className:"ms-player-button",onClick:E,"aria-label":`View ${o} fullscreen`,title:"Fullscreen",children:a(Je,{size:16,strokeWidth:1.8})})]});if(t==="audio")return r("div",{className:`ms-audio-player ms-player-${d}`,children:[a("div",{className:"ms-audio-mark","aria-hidden":"true",children:a(je,{size:22,strokeWidth:1.7})}),r("div",{className:"ms-audio-content",children:[a("div",{className:"ms-audio-kicker",children:o}),a("audio",{ref:(C)=>{p.current=C},src:e,preload:"metadata",onLoadedMetadata:k,onDurationChange:k,onTimeUpdate:()=>L(p.current?.currentTime||0),onPlay:()=>{h(),b(!0)},onPause:()=>b(!1),onEnded:()=>b(!1),onVolumeChange:()=>D(Boolean(p.current?.muted))}),N]})]});return r("div",{ref:x,className:`ms-video-player ms-player-${d}`,children:[a("video",{ref:(C)=>{p.current=C},src:e,poster:l,preload:"metadata",playsInline:!0,onClick:B,onLoadedMetadata:k,onDurationChange:k,onTimeUpdate:()=>L(p.current?.currentTime||0),onPlay:()=>{h(),b(!0)},onPause:()=>b(!1),onEnded:()=>b(!1),onVolumeChange:()=>D(Boolean(p.current?.muted))}),!I&&a("button",{type:"button",className:"ms-video-play-overlay",onClick:B,"aria-label":`Play ${o}`,title:"Play",children:a(Ne,{size:20,strokeWidth:1.8,fill:"currentColor"})}),N]})}function Zs({kind:e,items:t,onSelect:o,onOpenLightbox:s,onGenerateDraft:l,generating:d,generatingPrompt:f,generatingModel:p,generatingCostUSD:x,pendingJobs:I,generatingDraftId:b,selectedId:M}){if(e==="image")return r("div",{style:{display:"grid",gridTemplateColumns:"repeat(auto-fill, minmax(min(280px, 100%), 1fr))",gap:8,padding:8,alignItems:"start",alignContent:"start"},children:[d&&a(_a,{prompt:f,model:p,costUSD:x,kind:"image"}),t.map((L)=>{let v=Mt(L),S=L.status==="draft";return r("div",{className:"ms-image-card border rounded overflow-hidden hover:border-accent transition-colors "+(M===L.id?"border-accent ms-card-selected":"border-border"),children:[S?a(sr,{generation:L,busy:b===L.id,onGenerate:l}):v?a("button",{onClick:()=>s(L),className:"ms-tile-media bg-bg-input",title:"Open full size","aria-label":`Open ${L.prompt||"image"} full size`,children:a("img",{src:v,alt:"",loading:"lazy"})}):r("div",{className:`ms-tile-media ms-tile-empty bg-bg-input ${L.status==="failed"?"ms-tile-failed":"text-text-muted"}`,children:[a(od,{failed:L.status==="failed"}),a("span",{children:L.status==="failed"?"Generation failed":"No preview"})]}),a("button",{onClick:()=>o(L),className:"block w-full text-left",title:"Show details","aria-pressed":M===L.id,children:a(dr,{g:L})})]},L.id)})]});let D=e==="video"||e==="avatar",P=Dt(e);return r("div",{className:`ms-gallery-grid ${D?"ms-gallery-video":"ms-gallery-audio"}`,children:[d&&a(_a,{prompt:f,model:p,costUSD:x,kind:e}),(e==="video"||e==="avatar"||e==="music")&&I.map((L)=>a(_a,{prompt:L.prompt,model:L.model?`#${L.id} · ${L.model}`:`#${L.id}`,costUSD:L.cost_usd||0,kind:e,status:L.status,estimatedSeconds:L.estimated_duration_seconds||0,startedAt:St(L.created_at)},`job-${L.id}`)),(()=>{let L=new Set(I.map((v)=>v.generation_id||0).filter((v)=>v>0));return t.map((v)=>{let S=v.storage_urls?.[0]||v.local_cache_url||v.upstream_urls?.[0]||"",h=(e==="video"||e==="avatar"||e==="music")&&(v.status==="queued"||v.status==="generating")&&!S;if(h&&L.has(v.id))return null;if(h)return a(_a,{prompt:v.prompt,model:v.model?`#${v.id} · ${v.model}`:`#${v.id}`,costUSD:v.cost_usd||0,kind:e,status:v.status,startedAt:St(v.created_at)},v.id);let B=v.status==="draft";return r("div",{className:M===v.id?"ms-media-card ms-card-selected":"ms-media-card",children:[B?a(sr,{generation:v,busy:b===v.id,onGenerate:l}):S?a(da,{src:S,mediaType:D?"video":"audio",label:P,durationSeconds:v.duration_ms>0?v.duration_ms/1e3:0,poster:Ea(v)}):a("div",{className:"bg-bg-input py-6 text-center text-text-muted text-xs",children:"no source"}),a("button",{onClick:()=>o(v),className:"block w-full text-left",title:"Show details","aria-pressed":M===v.id,children:a(dr,{g:v})})]},v.id)})})()]})}function sr({generation:e,busy:t,onGenerate:o}){let s=ee(e.cost_usd);return r("div",{className:"bg-bg-input flex flex-col items-center justify-center text-center px-4 py-8",style:{minHeight:160},children:[a("div",{className:"text-xs uppercase text-text-dim",children:"Draft"}),a("div",{className:"mt-2 text-sm text-text",style:{maxWidth:280},children:e.prompt.length>90?e.prompt.slice(0,87)+"…":e.prompt}),s&&r("div",{className:"mt-2 text-accent",style:{fontSize:10},children:["est. ",s]}),a("button",{type:"button",disabled:t,onClick:(l)=>{l.stopPropagation(),o(e)},className:"mt-4 px-3 py-1.5 text-xs bg-accent text-bg rounded font-bold disabled:opacity-50",children:t?"Generating…":"Generate"})]})}function _a({prompt:e,model:t,costUSD:o=0,kind:s="image",status:l="",estimatedSeconds:d=0,startedAt:f=0}){let p=ee(o),[x]=m(()=>Date.now()),I=f>0&&f<=x+5e3&&x-f<864e5?Math.min(f,x):x,[b,M]=m(()=>Date.now());_(()=>{let h=setInterval(()=>M(Date.now()),1e3);return()=>clearInterval(h)},[]);let D=Math.max(0,Math.floor((b-I)/1e3)),P=l==="queued"||l==="pending",L=P?"Queued":s==="image"?"Generating":"Rendering",v=d>0&&!P?Math.min(.95,D/d):0,S=s==="image"?"ms-gen-stage-square":s==="video"||s==="avatar"?"ms-gen-stage-wide":"ms-gen-stage-short";return r("div",{className:"ms-gen-card rounded overflow-hidden",role:"status","aria-live":"polite","aria-label":`${L}: ${e}`,children:[r("div",{className:`ms-gen-stage ${S}`,children:[r("div",{className:"ms-gen-center",children:[r("div",{className:"ms-gen-dots","aria-hidden":"true",children:[a("span",{}),a("span",{}),a("span",{})]}),r("div",{className:"ms-gen-label",children:[L,a("span",{className:"ms-gen-time",children:Qs(D)})]})]}),v>0&&a("div",{className:"ms-gen-progress","aria-hidden":"true",children:a("div",{className:"ms-gen-progress-fill",style:{width:`${Math.round(v*100)}%`}})})]}),r("div",{className:"ms-gen-meta",children:[e&&a("div",{className:"ms-gen-prompt",title:e,children:e}),r("div",{className:"ms-gen-facts",children:[t&&a("span",{className:"truncate",children:t}),p&&r("span",{className:"ms-gen-cost",children:["est. ",p]})]})]})]})}function Qs(e){if(e<60)return`${e}s`;let t=Math.floor(e/60),o=e%60;return`${t}:${String(o).padStart(2,"0")}`}function dr({g:e}){let t=ee(e.cost_usd),o=e.status&&e.status!=="ready"?e.status:"";return r("div",{className:"ms-card-meta p-2",children:[r("div",{className:"text-text text-xs truncate flex items-center gap-1.5",children:[o&&a("span",{className:"text-[10px] px-1.5 py-0.5 rounded bg-border text-text-muted uppercase",children:o}),a("span",{className:"truncate",children:e.prompt})]}),r("div",{className:"ms-card-facts text-text-dim mt-1",style:{fontSize:10},children:[r("span",{className:"truncate",title:`${e.provider} · ${e.model||e.size||"—"}`,children:[e.provider," · ",e.model||e.size||"—"]}),r("span",{className:"flex items-center gap-1.5 whitespace-nowrap",children:[a("span",{children:new Date(e.created_at).toLocaleString()}),t&&r("span",{className:"text-accent",children:["· ",t]})]})]})]})}function Ys({onEditMusic:e,selected:t,onClose:o,deleting:s,onDelete:l,onUseAsReference:d}){let f=t.storage_urls?.[0]||t.local_cache_url||t.upstream_urls?.[0]||"",p=Dt(t.kind);return r("aside",{className:"ms-media-detail flex-shrink-0 border-border bg-bg-card flex flex-col",children:[r("header",{className:"ms-detail-header border-b border-border",children:[r("div",{className:"flex items-start gap-3",children:[a("h3",{className:"ms-detail-title text-text font-medium",title:t.prompt,children:t.prompt||"Untitled generation"}),a("button",{onClick:o,"aria-label":"Close details",title:"Close details",className:"ms-detail-close text-text-muted hover:text-text",children:a(xr,{})})]}),r("div",{className:"flex flex-wrap items-center gap-2",children:[e&&a("button",{type:"button",className:"text-sm text-accent",onClick:e,children:"Edit track"}),d&&a("button",{onClick:d,className:"text-xs px-2.5 py-1.5 border border-border rounded text-accent hover:border-accent",title:"Use this image as the reference for an edit",children:"Use as reference"}),r("button",{onClick:l,disabled:s,className:"ms-btn-danger ms-btn-icon text-xs px-2.5 py-1.5 rounded",title:"Delete this generation and its linked Storage files",children:[a(Pt,{size:13}),s?"Deleting…":"Delete"]})]})]}),r("div",{className:"flex-1 overflow-auto",children:[f&&t.kind==="image"&&a("img",{src:f,alt:"",className:"w-full"}),f&&(t.kind==="video"||t.kind==="avatar")&&a(da,{src:f,mediaType:"video",label:p,durationSeconds:t.duration_ms>0?t.duration_ms/1e3:0,poster:Ea(t),variant:"detail"}),f&&(t.kind==="audio_tts"||t.kind==="audio_sfx"||t.kind==="music")&&a(da,{src:f,mediaType:"audio",label:p,durationSeconds:t.duration_ms>0?t.duration_ms/1e3:0,variant:"detail"}),r("dl",{className:"px-4 py-3 text-xs flex flex-col gap-2",children:[t.prompt&&a(oe,{label:"Prompt",value:t.prompt,wrap:!0}),a(oe,{label:"Kind",value:t.kind}),t.status&&a(oe,{label:"Status",value:t.status}),a(oe,{label:"Provider",value:t.provider}),a(oe,{label:"Model",value:t.model||"—"}),t.size&&a(oe,{label:"Size",value:t.size}),t.duration_ms>0&&a(oe,{label:"Duration",value:`${(t.duration_ms/1e3).toFixed(1)}s`}),a(oe,{label:"Count",value:String(t.count)}),ee(t.cost_usd)&&a(oe,{label:"Cost",value:ee(t.cost_usd)}),a(oe,{label:"Created",value:new Date(t.created_at).toLocaleString()}),t.revised_prompt&&a(oe,{label:"Revised",value:t.revised_prompt,wrap:!0}),t.storage_ids.length>0&&a(oe,{label:"Storage IDs",value:t.storage_ids.map((x)=>`#${x}`).join(", ")})]}),t.request_json&&r("details",{className:"ms-detail-request mx-4 mb-3 border border-border rounded",children:[a("summary",{className:"text-xs text-text-muted",children:"Request details"}),a("pre",{className:"text-text",children:td(t.request_json)})]}),t.storage_urls&&t.storage_urls.length>0&&a("div",{className:"px-4 pb-3 flex flex-col gap-1",children:t.storage_urls.map((x,I)=>r("a",{href:x,target:"_blank",rel:"noopener",className:"text-accent text-xs hover:underline",children:["Open #",t.storage_ids[I]," →"]},I))})]})]})}function ed(e,t){let o=e.trim();if(!o)return"";if(o.startsWith("storage:")){let s=o.slice(8);return Vo(s,t)}if(o.startsWith("http://")||o.startsWith("https://")||o.startsWith("data:"))return o;return`data:image/png;base64,${o}`}function ad({item:e,onClose:t,onUseAsReference:o}){let s=e.storage_urls?.[0]||e.local_cache_url||e.upstream_urls?.[0]||Mt(e),l=Dt(e.kind),d=X(null);_(()=>{let L=document.activeElement instanceof HTMLElement?document.activeElement:null,v=(S)=>{if(S.key==="Escape")t()};return window.addEventListener("keydown",v),d.current?.focus(),()=>{window.removeEventListener("keydown",v),L?.focus()}},[t]);let f=e.prompt||"",p=f.length>220||f.includes(`
`),[x,I]=m(!1),[b,M]=m(!1),D=async()=>{try{await navigator.clipboard.writeText(f),M(!0),setTimeout(()=>M(!1),1500)}catch{}},P=ee(e.cost_usd);return r("div",{ref:d,role:"dialog","aria-modal":"true","aria-label":`${e.kind} preview`,tabIndex:-1,onClick:t,className:"ms-lightbox",children:[a("button",{type:"button",className:"ms-lightbox-close",onClick:t,"aria-label":"Close preview",title:"Close (Esc)",children:a(xr,{})}),r("div",{className:"ms-lightbox-media",children:[s&&e.kind==="image"&&a("img",{src:s,alt:"",onClick:(L)=>L.stopPropagation()}),s&&(e.kind==="video"||e.kind==="avatar")&&a("div",{onClick:(L)=>L.stopPropagation(),children:a(da,{src:s,mediaType:"video",label:l,durationSeconds:e.duration_ms>0?e.duration_ms/1e3:0,poster:Ea(e),variant:"lightbox"})}),s&&(e.kind==="audio_tts"||e.kind==="audio_sfx"||e.kind==="music")&&a("div",{onClick:(L)=>L.stopPropagation(),children:a(da,{src:s,mediaType:"audio",label:l,durationSeconds:e.duration_ms>0?e.duration_ms/1e3:0,variant:"lightbox"})})]}),r("div",{className:"ms-lightbox-info",onClick:(L)=>L.stopPropagation(),children:[f&&a("div",{className:`ms-lightbox-prompt ${x?"is-open":""}`,title:x?void 0:f,children:f}),r("div",{className:"ms-lightbox-bar",children:[r("div",{className:"ms-lightbox-meta",children:[r("span",{className:"truncate",children:[e.provider," · ",e.model||e.size||"—"]}),a("span",{children:new Date(e.created_at).toLocaleString()}),P&&a("span",{className:"text-accent",children:P})]}),r("div",{className:"ms-lightbox-actions",children:[p&&a("button",{type:"button",onClick:()=>I((L)=>!L),"aria-expanded":x,children:x?"Show less":"Show full prompt"}),f&&a("button",{type:"button",onClick:D,children:b?"Copied":"Copy prompt"}),o&&a("button",{type:"button",onClick:o,children:"Use as reference"}),s&&a("a",{href:s,target:"_blank",rel:"noopener",children:"Open original"})]})]})]})]})}function oe({label:e,value:t,wrap:o}){return r("div",{className:"flex gap-2",children:[a("span",{className:"text-text-dim flex-shrink-0",style:{width:80},children:e}),a("span",{className:"flex-1 min-w-0 text-text "+(o?"break-words":"break-all"),style:o?{whiteSpace:"pre-wrap",lineHeight:1.5}:void 0,title:o?void 0:t,children:t})]})}function td(e){try{return JSON.stringify(JSON.parse(e),null,2)}catch{return e}}function Pt({size:e=14}){return r("svg",{width:e,height:e,viewBox:"0 0 24 24",fill:"none",stroke:"currentColor",strokeWidth:"2",strokeLinecap:"round",strokeLinejoin:"round","aria-hidden":"true",children:[a("path",{d:"M3 6h18"}),a("path",{d:"M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"}),a("path",{d:"M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"}),a("path",{d:"M10 11v6M14 11v6"})]})}function xr(){return a("svg",{width:"16",height:"16",viewBox:"0 0 24 24",fill:"none",stroke:"currentColor",strokeWidth:"2",strokeLinecap:"round","aria-hidden":"true",children:a("path",{d:"M18 6 6 18M6 6l12 12"})})}function od({failed:e}){return e?r("svg",{width:"22",height:"22",viewBox:"0 0 24 24",fill:"none",stroke:"currentColor",strokeWidth:"1.8",strokeLinecap:"round","aria-hidden":"true",children:[a("circle",{cx:"12",cy:"12",r:"9"}),a("path",{d:"M12 7.5v5.5M12 16.5h.01"})]}):r("svg",{width:"22",height:"22",viewBox:"0 0 24 24",fill:"none",stroke:"currentColor",strokeWidth:"1.8",strokeLinecap:"round",strokeLinejoin:"round","aria-hidden":"true",children:[a("rect",{x:"3",y:"3",width:"18",height:"18",rx:"2"}),a("circle",{cx:"9",cy:"9",r:"2"}),a("path",{d:"m21 15-3.1-3.1a2 2 0 0 0-2.8 0L6 21"})]})}var rd={image:"image",video:"video",audio_tts:"voiceover",audio_sfx:"sound effect",music:"track",avatar:"avatar video"};function sd({generation:e,busy:t,error:o,onCancel:s,onConfirm:l}){let d=X(null),f=X(null),p=X(s);p.current=s,_(()=>{let D=document.activeElement instanceof HTMLElement?document.activeElement:null;f.current?.focus();let P=(L)=>{if(L.key==="Escape"){L.preventDefault(),L.stopImmediatePropagation(),p.current();return}if(L.key!=="Tab"||!d.current)return;let v=Array.from(d.current.querySelectorAll("button:not([disabled])"));if(v.length===0)return;let S=v[0],h=v[v.length-1];if(L.shiftKey&&document.activeElement===S)L.preventDefault(),h.focus();else if(!L.shiftKey&&document.activeElement===h)L.preventDefault(),S.focus()};return window.addEventListener("keydown",P,!0),()=>{window.removeEventListener("keydown",P,!0),D?.focus()}},[]);let x=rd[e.kind]||"generation",I=e.storage_ids||[],b=e.kind==="image"?Mt(e):Ea(e)||"",M=e.created_at?new Date(e.created_at).toLocaleString():"";return a("div",{className:"ms-confirm-backdrop",onMouseDown:()=>p.current(),children:r("div",{ref:d,role:"alertdialog","aria-modal":"true","aria-labelledby":"ms-confirm-title","aria-describedby":"ms-confirm-desc",className:"ms-confirm-dialog rounded",onMouseDown:(D)=>D.stopPropagation(),children:[r("div",{className:"ms-confirm-body",children:[a("div",{className:"ms-confirm-icon","aria-hidden":"true",children:a(Pt,{size:18})}),r("div",{className:"min-w-0 flex-1",children:[r("h2",{id:"ms-confirm-title",className:"text-base font-semibold text-text",children:["Delete this ",x,"?"]}),r("div",{className:"ms-confirm-item border border-border rounded bg-bg-input",children:[b?a("img",{src:b,alt:"",className:"ms-confirm-thumb"}):a("span",{className:"ms-confirm-thumb ms-confirm-thumb-icon text-text-muted",children:a(fr,{kind:e.kind})}),r("div",{className:"min-w-0",children:[a("p",{className:"ms-confirm-prompt text-sm text-text",children:e.prompt||"Untitled generation"}),a("p",{className:"text-xs text-text-dim truncate",children:[e.model,M].filter(Boolean).join(" · ")})]})]}),r("p",{id:"ms-confirm-desc",className:"text-sm text-text-muted",style:{lineHeight:1.5},children:[I.length>0?r(K,{children:["The generation and its ",I.length===1?"Storage file":`${I.length} Storage files`," ",a("span",{className:"text-text",children:I.map((D)=>`#${D}`).join(", ")})," will be permanently deleted."]}):a(K,{children:"The generation record will be permanently deleted."})," ","This can't be undone."]}),o&&r("p",{className:"ms-confirm-error text-sm rounded",role:"alert",children:["Couldn't delete: ",o]})]})]}),r("div",{className:"ms-confirm-actions border-t border-border",children:[a("button",{ref:f,onClick:s,disabled:t,className:"px-4 py-2 text-sm border border-border rounded text-text hover:border-accent disabled:opacity-50",children:"Cancel"}),r("button",{onClick:l,disabled:t,className:"ms-btn-danger-solid ms-btn-icon px-4 py-2 text-sm rounded font-semibold",children:[t?a("span",{className:"ms-confirm-spinner","aria-hidden":"true"}):a(Pt,{size:14}),t?"Deleting…":o?"Try again":"Delete"]})]})]})})}export{Cs as default};

//# debugId=33F4D3D12E8D1DBD64756E2164756E21
