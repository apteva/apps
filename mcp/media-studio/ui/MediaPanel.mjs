import{useCallback as Pe,useEffect as N,useId as Dt,useRef as X,useState as p}from"react";import{forwardRef as ns,createElement as fs}from"react";var _o=(e)=>e.replace(/([a-z0-9])([A-Z])/g,"$1-$2").toLowerCase(),Aa=(...e)=>e.filter((t,o,s)=>Boolean(t)&&s.indexOf(t)===o).join(" ");import{forwardRef as us,createElement as Eo}from"react";var No={xmlns:"http://www.w3.org/2000/svg",width:24,height:24,viewBox:"0 0 24 24",fill:"none",stroke:"currentColor",strokeWidth:2,strokeLinecap:"round",strokeLinejoin:"round"};var Uo=us(({color:e="currentColor",size:t=24,strokeWidth:o=2,absoluteStrokeWidth:s,className:i="",children:d,iconNode:n,...c},x)=>Eo("svg",{ref:x,...No,width:t,height:t,stroke:e,strokeWidth:s?Number(o)*24/Number(t):o,className:Aa("lucide",i),...c},[...n.map(([b,C])=>Eo(b,C)),...Array.isArray(d)?d:[d]]));var U=(e,t)=>{let o=ns(({className:s,...i},d)=>fs(Uo,{ref:d,iconNode:t,className:Aa(`lucide-${_o(e)}`,s),...i}));return o.displayName=`${e}`,o};var je=U("AudioLines",[["path",{d:"M2 10v3",key:"1fnikh"}],["path",{d:"M6 6v11",key:"11sgs0"}],["path",{d:"M10 3v18",key:"yhl04a"}],["path",{d:"M14 8v7",key:"3a1oy3"}],["path",{d:"M18 5v13",key:"123xd1"}],["path",{d:"M22 10v3",key:"154ddg"}]]);var Je=U("Maximize2",[["polyline",{points:"15 3 21 3 21 9",key:"mznyad"}],["polyline",{points:"9 21 3 21 3 15",key:"1avn1i"}],["line",{x1:"21",x2:"14",y1:"3",y2:"10",key:"ota7mn"}],["line",{x1:"3",x2:"10",y1:"21",y2:"14",key:"1atl0r"}]]);var Ze=U("Pause",[["rect",{x:"14",y:"4",width:"4",height:"16",rx:"1",key:"zuxfzm"}],["rect",{x:"6",y:"4",width:"4",height:"16",rx:"1",key:"1okwgv"}]]);var Ne=U("Play",[["polygon",{points:"6 3 20 12 6 21 6 3",key:"1oa8hb"}]]);var Qe=U("Plus",[["path",{d:"M5 12h14",key:"1ays0h"}],["path",{d:"M12 5v14",key:"s699le"}]]);var Ye=U("Upload",[["path",{d:"M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4",key:"ih7n3h"}],["polyline",{points:"17 8 12 3 7 8",key:"t8dd8p"}],["line",{x1:"12",x2:"12",y1:"3",y2:"15",key:"widbto"}]]);var ea=U("Volume2",[["polygon",{points:"11 5 6 9 2 9 2 15 6 15 11 19 11 5",key:"16drj5"}],["path",{d:"M15.54 8.46a5 5 0 0 1 0 7.07",key:"ltjumu"}],["path",{d:"M19.07 4.93a10 10 0 0 1 0 14.14",key:"1kegas"}]]);var aa=U("VolumeX",[["polygon",{points:"11 5 6 9 2 9 2 15 6 15 11 19 11 5",key:"16drj5"}],["line",{x1:"22",x2:"16",y1:"9",y2:"15",key:"1ewh16"}],["line",{x1:"16",x2:"22",y1:"9",y2:"15",key:"5ykzw1"}]]);var ta=U("X",[["path",{d:"M18 6 6 18",key:"1bl5f8"}],["path",{d:"m6 6 12 12",key:"d8bk6v"}]]);var Ho="jpeg";var cs={video:{min:1,max:60},audio_sfx:{min:1,max:30},music:{min:3,max:600}};function Vo(e,t){let o=cs[e];if(!Number.isFinite(t))return o.min;return Math.min(o.max,Math.max(o.min,t))}function ge(e){let t=e.indexOf(":");return t>0?e.slice(0,t):""}function Go(e,t,o){return e||ge(t)||o}function zo(e,t,o,s,i){let d={safe_mode:i};if(!e||e==="openai-api"||e==="openai-codex"){if(t!=="dall-e-2")d.quality=o;if(t.startsWith("gpt-image"))d.output_format=s}else if(e==="venice-ai")d.output_format=s;return d}function Wo(e,t){return`/api/apps/storage/files/${encodeURIComponent(e)}/content?project_id=${encodeURIComponent(t)}`}function $o(e,t){let o=String(e||"").toLowerCase(),s=t.toLowerCase();return o==="image-to-video"||s.includes("image-to-video")||s.includes("reference-to-video")}function oa(e){return e.toLowerCase().includes("reference-to-video")}function ht(e,t="reference"){let o=e.toLowerCase();if(o.startsWith("kling-"))return t==="identity"?4:7;if(o.startsWith("grok-imagine-"))return 7;return 9}function Ko(e,t,o){if(!oa(e)||o<=0)return[];let s=e.toLowerCase();if(s.startsWith("kling-")&&t==="identity")return[{token:"@Element1",label:"Subject"}];return Array.from({length:o},(i,d)=>{let n=d+1;if(s.startsWith("happyhorse-1-0-"))return{token:`character${n}`,label:`Reference ${n}`};if(s.startsWith("happyhorse-"))return{token:`[Image ${n}]`,label:`Reference ${n}`};return{token:`@Image${n}`,label:t==="identity"?`Identity photo ${n}`:`Reference ${n}`}})}function Xo(e,t,o,s){let i=Math.max(0,Math.min(o,e.length)),d=Math.max(i,Math.min(s,e.length)),n=e.slice(0,i),c=e.slice(d),x=n.length>0&&!/\s$/.test(n)?" ":"",b=c.length>0&&!/^\s/.test(c)?" ":"",C=x+t+b;return{value:n+C+c,cursor:n.length+x.length+t.length}}function jo(e,t,o){if(o.length===0)return{};if(oa(e))return{reference_groups:[{role:t,images:o}]};return{source_image:o[0]}}function It(e,t){return!t||!!e?.length}function Ma(e){return e!=="deepgram"}function Da(e){if(e==="deepgram")return["mp3","wav","opus","flac","aac"];if(e==="fish-audio")return["mp3","wav","opus","pcm"];if(e==="cartesia")return["mp3","wav","pcm"];if(e==="minimax-audio")return["mp3","wav","flac","pcm"];return[]}function Ee(e){return e==="elevenlabs"||e==="minimax-audio"}function Ra(e){return e==="elevenlabs"||e==="fish-audio"||e==="cartesia"||e==="minimax-audio"}function Jo(e,t){return t.filter((o)=>(o.provider||ge(o.id)||e)===e)}function Zo(e,t,o){let s=[...t,...o];return!s.includes(e)&&(!!e||s.length>0)}function bt(e){if(!Number.isFinite(e)||e<0)return"0:00";let t=Math.floor(e),o=Math.floor(t/3600),s=Math.floor(t%3600/60),i=t%60;if(o>0)return`${o}:${String(s).padStart(2,"0")}:${String(i).padStart(2,"0")}`;return`${s}:${String(i).padStart(2,"0")}`}function te(e,t){return e===t}function Qo(e,t,o){if(!o)return t;let s=new Set(e.map((i)=>i.id));return[...e,...t.filter((i)=>!s.has(i.id))]}function Yo(e){let t=e.trim().toLowerCase();return t.startsWith("storage:")||t.startsWith("http://")||t.startsWith("https://")}function er(e,t,o,s){return e===t&&o===s}function Fa(e,t){let o=`${t}/`;if(!e.type.startsWith(o))return`Choose a valid ${t} file.`;let s=t==="image"?20971520:26214400;if(e.size>s)return`${t==="image"?"Image":"Audio"} files must be ${s/1048576} MB or smaller.`;return""}var ra={"heygen-avatar-6":{label:"Avatar 6",usdPerMinute:{"1080p":6,"2k":8.7},resolutions:["1080p","2k"],motionPrompt:!0,maxMotionPromptChars:1200,expressiveness:"engine",requiresAdvertised:!0},"heygen-avatar-6-turbo":{label:"Avatar 6 Turbo",usdPerMinute:{"1080p":3,"2k":5.25},resolutions:["1080p","2k"],motionPrompt:!0,maxMotionPromptChars:1200,expressiveness:"engine",requiresAdvertised:!0},avatar_v:{label:"Avatar V",motionPrompt:!1,expressiveness:"",requiresAdvertised:!0},avatar_iv:{label:"Avatar IV",motionPrompt:!0,expressiveness:"top",requiresAdvertised:!1},avatar_iii:{label:"Avatar III",motionPrompt:!1,expressiveness:"",requiresAdvertised:!1}},ps=["1080p","720p","2k","4k"],Oo=["1080p","720p","4k"];function Ba(e){if(e==="auto")return"Auto";return ra[e]?.label||e}function Ct(e){let t=["auto"],o=e?.supported_api_engines||[];if(e&&o.length>0){for(let s of o)if(s&&!t.includes(s))t.push(s);return t}for(let[s,i]of Object.entries(ra)){if(e&&i.requiresAdvertised)continue;t.push(s)}return t}function ar(e){if(e==="auto")return Oo;let t=ra[e];if(!t)return ps;return t.resolutions||Oo}function tr(e){return e==="2k"||e==="4k"?e.toUpperCase():e}function Ta(e){if(e==="auto")return{prompt:!1,expressiveness:""};let t=ra[e];if(!t)return{prompt:!0,expressiveness:"top"};return{prompt:t.motionPrompt,maxChars:t.maxMotionPromptChars,expressiveness:t.expressiveness}}function St(e){if(e==="engine")return["default","less"];if(e==="top")return["high","medium","low"];return[]}function yt(e,t){if(e==="auto"||!t)return!1;return!Ct(t).includes(e)}function qa(e){return e==="heygen-avatar-6"||e==="heygen-avatar-6-turbo"}function or(e,t,o,s=!1){let i={};if(e==="auto")return i;if(i.engine={type:e},s&&qa(e))i.service_tier="fast";let d=Ta(e),n=t.trim();if(d.prompt&&n)i.motion_prompt=n;if(o&&St(d.expressiveness).includes(o))if(d.expressiveness==="engine")i.motion_expressiveness=o;else i.expressiveness=o;return i}function rr(e,t,o,s,i=!1){if(e<=0)return 0;let d=s.toLowerCase(),n=ra[t]?.usdPerMinute;if(n)return e*(n[d]??0)*(i&&qa(t)?2:1)/60;if(!["auto","avatar_iii","avatar_iv","avatar_v"].includes(t))return 0;let c=o||"photo_avatar",x=c==="studio_avatar"||c==="digital_twin"?.0667:.05;if(d==="4k")x=c==="photo_avatar"?.0667:.0833;return e*x}function wt(e){if(!e)return 0;let t=e.trim();if(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}(:\d{2}(\.\d+)?)?$/.test(t))t=t.replace(" ","T")+"Z";let o=Date.parse(t);return Number.isFinite(o)?o:0}var sa={instrumental:!0,lyrics:"",style:"",title:"",plan:"",seed:"",editId:0,audioRef:"",wav:!1};function kt(e){switch(ge(e)){case"mureka":return{min:120,max:300};case"gemini":return{min:45,max:300};case"elevenlabs":return{min:3,max:600};default:return{min:0,max:0}}}function sr(e,t,o,s=!1){let i=ge(e),{min:d,max:n}=kt(e),c={},x={model:e,options:c};if(n&&!o.editId)x.duration=Math.max(d,Math.min(n,t));if(i==="elevenlabs"&&o.plan.trim()){let b=JSON.parse(o.plan);if(!Array.isArray(e.endsWith(":music_v1")?b?.sections:b?.chunks))throw Error("Check the plan format for this model.");if(!s){if(c.composition_plan=b,delete x.duration,o.seed!=="")c.seed=Number(o.seed);return x}c.source_composition_plan=b}if(s)c.create_plan=!0;if(i==="gemini"){if(o.wav)c.output_format="wav";if(!o.editId&&o.audioRef.trim())c.source_audio="storage:"+o.audioRef.trim();if(o.editId)return c.edit_generation_id=o.editId,x}if(o.style.trim())c.style=o.style.trim();if(i==="suno"&&o.title.trim())c.title=o.title.trim();if(c.instrumental=o.instrumental,!o.instrumental&&o.lyrics.trim())c.lyrics=o.lyrics.trim();return x}import{jsx as a,jsxs as r,Fragment as K}from"react/jsx-runtime";function ms(e,t,o){let s=X(o);s.current=o,N(()=>{if(!e||!t)return;let i=(M)=>s.current(M),d=window.__aptevaAppEvents;if(d)return d.subscribe(e,t,i);let n=0,c=null,x=!1,b=null,C=()=>{if(x)return;let M=`/api/app-events/${encodeURIComponent(e)}?project_id=${encodeURIComponent(t)}`+(n>0?`&since=${n}`:"");c=new EventSource(M,{withCredentials:!0}),c.onmessage=(D)=>{try{let A=JSON.parse(D.data);if(A.seq<=n)return;n=A.seq,s.current(A)}catch{}},c.onerror=()=>{if(c&&c.readyState===EventSource.CLOSED){if(b)window.clearTimeout(b);b=window.setTimeout(C,2e3)}}};return C(),()=>{if(x=!0,b)window.clearTimeout(b);if(c)c.close()}},[e,t])}function ee(e){if(!e||e<=0)return"";if(e>=.01)return"$"+e.toFixed(2);if(e>=.001)return"$"+e.toFixed(4);return"$"+e.toFixed(6)}var V="/api/apps/media-studio",gs=24,dr={image:"Images",video:"Videos",audio_tts:"Audio",music:"Music",avatar:"Avatar"},Pt={image:"image",video:"video",audio_tts:"voiceover",audio_sfx:"sound effect",music:"music track",avatar:"avatar video"},xs={"gpt-image-2":"GPT Image 2 (current)","gpt-image-1.5":"GPT Image 1.5","gpt-image-1":"GPT Image 1","gpt-image-1-mini":"GPT Image 1 Mini","dall-e-3":"DALL·E 3 (legacy)","dall-e-2":"DALL·E 2 (legacy)"},Ls=["gpt-image-2","gpt-image-1.5","gpt-image-1","gpt-image-1-mini","dall-e-3","dall-e-2"],nr={"gpt-image-2":["1024x1024","1024x1536","1536x1024","2048x2048","3840x2160"],"gpt-image-1.5":["1024x1024","1024x1536","1536x1024"],"gpt-image-1":["1024x1024","1024x1536","1536x1024"],"gpt-image-1-mini":["1024x1024","1024x1536","1536x1024"],"dall-e-3":["1024x1024","1792x1024","1024x1792"],"dall-e-2":["256x256","512x512","1024x1024"]},fr=["auto","low","medium","high"],cr=["standard","hd"];function pr(e){return e.startsWith("gpt-image")}function vs(e){let t=[e.label||e.id];if(e.model_type==="image-to-video")t.push("img→vid");if(e.size_modes&&e.size_modes.length>0)t.push(e.size_modes.join("+"));let o=ee(e.price_usd||0);if(o)t.push(o);return t.join(" · ")}function da(e){if(e==="fish-audio")return"Fish Audio";if(e==="elevenlabs")return"ElevenLabs";if(e==="deepgram")return"Deepgram";if(e==="cartesia")return"Cartesia";if(e==="minimax-audio")return"MiniMax";return e}var hs=["firered-image-edit","qwen-edit","grok-imagine-edit","flux-2-max-edit","gpt-image-2-edit"],Is={"firered-image-edit":3,"qwen-edit":3,"grok-imagine-edit":3,"flux-2-max-edit":3,"gpt-image-2-edit":3};function bs(){return r("svg",{"aria-hidden":"true",width:"14",height:"14",viewBox:"0 0 16 16",fill:"none",stroke:"currentColor",strokeWidth:"1.5",children:[a("rect",{x:"1.5",y:"2.5",width:"13",height:"11",rx:"1"}),a("circle",{cx:"5.5",cy:"6",r:"1"}),a("path",{d:"M2 12l3.5-3.5 3 3L11 7l3 3"})]})}function Cs(){return r("svg",{"aria-hidden":"true",width:"14",height:"14",viewBox:"0 0 16 16",fill:"none",stroke:"currentColor",strokeWidth:"1.5",children:[a("rect",{x:"1.5",y:"3.5",width:"10",height:"9",rx:"1"}),a("path",{d:"M11.5 7l3-2v6l-3-2z"})]})}function Ss(){return r("svg",{"aria-hidden":"true",width:"14",height:"14",viewBox:"0 0 16 16",fill:"none",stroke:"currentColor",strokeWidth:"1.5",children:[a("path",{d:"M3 6v4h2l3 2.5v-9L5 6H3z"}),a("path",{d:"M10 5.5a3 3 0 010 5"}),a("path",{d:"M12 3.5a6 6 0 010 9"})]})}function ys(){return r("svg",{"aria-hidden":"true",width:"14",height:"14",viewBox:"0 0 16 16",fill:"none",stroke:"currentColor",strokeWidth:"1.5",children:[a("path",{d:"M6 12V3l7-1.5v9"}),a("circle",{cx:"4.5",cy:"12",r:"1.5"}),a("circle",{cx:"11.5",cy:"10.5",r:"1.5"})]})}function Rt(e){if(e.storage_urls&&e.storage_urls.length>0)return e.storage_urls[0];if(e.local_cache_url)return e.local_cache_url;if(e.thumbnail_b64)return`data:image/jpeg;base64,${e.thumbnail_b64}`;return""}function ws({projectId:e}){let[t,o]=p("image"),[s,i]=p("audio_tts"),d=t==="audio"?s:t,[n,c]=p([]),[x,b]=p(""),[C,M]=p(!1),[D,A]=p(!1),[L,h]=p(!1),[y,I]=p(null),[B,m]=p(""),[_,v]=p(!1),[E,S]=p(null),[le,ie]=p(!1),[ia,Oe]=p(null),[O,ae]=p(null),[fe,Ae]=p(null),[Oa,Ie]=p(""),[j,F]=p(null);N(()=>{F((l)=>l&&l.kind!==d?null:l)},[d]);let[re,G]=p(null),[Me,ue]=p(!1),[z,ua]=p(""),[se,Bt]=p("gpt-image-2"),[na,Tt]=p("1024x1024"),[fa,qt]=p("1K"),[He,Ha]=p("auto"),[ca,Ir]=p(Ho),[_t,br]=p({video:5,audio_sfx:5,music:30}),[De,Va]=p("16:9"),[Ga,Cr]=p(!1),[pa,Nt]=p("720p"),[be,Sr]=p("identity"),[xe,ma]=p(""),[W,Et]=p(""),[Le,za]=p(""),[Ce,Ut]=p(""),[ce,Wa]=p(""),[Se,Re]=p(sa),[yr,Ot]=p(!1);N(()=>{Re(sa),Wa(""),Ot(!1)},[e]);let Ht=(l)=>{Wa(l),Re((u)=>({...u,editId:0,plan:"",seed:""}))},[ga,wr]=p(!1),[Vt,kr]=p([]),[ye,Gt]=p(""),[$a,Pr]=p("avatar_v"),[Ka,zt]=p(!1),[Xa,Ar]=p("1080p"),[ja,Mr]=p("16:9"),[Ja,Dr]=p(""),[Za,Rr]=p(""),[Qa,Fr]=p(null),[Br,Tr]=p([]),[qr,_r]=p(!1),[Wt,$t]=p(""),[pe,Kt]=p("photo"),[xa,Xt]=p(""),[Ya,jt]=p(""),[Jt,Zt]=p(!1),[et,Nr]=p([]),[at,Er]=p([]),[Ur,Qt]=p(!1),[Yt,eo]=p(""),[ao,Or]=p(""),[to,Hr]=p("prompt"),[oo,ro]=p(""),[so,Vr]=p("eleven_ttv_v3"),[Fe,lo]=p(""),[Be,Gr]=p(!0),[tt,io]=p(""),[ot,uo]=p(""),[rt,no]=p(""),[fo,co]=p("en"),[po,mo]=p(!1),[ve,go]=p("mp3"),[Ve,zr]=p(1),[J,st]=p([]),[he,xo]=p("firered-image-edit"),ne=d==="image"&&J.length>0,[La,va]=p(null),[Lo,Ge]=p(null),[vo,dt]=p(""),[ho,lt]=p(!1),[Wr,ha]=p(!1),[$r,Ia]=p([]),[Io,ba]=p(null),[Kr,Ca]=p(!1),[Xr,jr]=p({image:"",video:"",audio_tts:"",audio_sfx:"",music:"",avatar:""}),[Jr,it]=p([]),Z=X(d),bo=X(z),ut=X(null),ze=X(0);Z.current=d,bo.current=z;let We=d==="video"||d==="audio_sfx"||d==="music"?d:null,Te=We?_t[We]:_t.video,Co=(l)=>{if(!We)return;br((u)=>({...u,[We]:Vo(We,l)}))},we=Xr[d]||"",Zr=(l)=>jr((u)=>({...u,[d]:l})),So=Pe(async()=>{try{let l=await fetch(`${V}/bindings?project_id=${encodeURIComponent(e)}`,{credentials:"same-origin"});if(!l.ok)return;let u=await l.json();I(u)}catch{}},[e]),me=Pe(async(l="")=>{let u=d,f=++ze.current,g=l!=="";if(g)h(!0);else A(!0);try{let w=new URLSearchParams({project_id:e,kind:d,limit:String(gs)});if(l)w.set("cursor",l);let k=await fetch(`${V}/generations?${w.toString()}`,{credentials:"same-origin"});if(f!==ze.current||!te(u,Z.current))return;if(!k.ok){m(`Error: ${k.status}`);return}let R=await k.json();if(f!==ze.current||!te(u,Z.current))return;let T=Array.isArray(R.generations)?R.generations:[];c((q)=>Qo(q,T,g)),b(String(R.next_cursor||"")),M(Boolean(R.has_more)),m("")}catch(w){if(f===ze.current&&te(u,Z.current))m("Error: "+w.message)}finally{if(f===ze.current&&te(u,Z.current))A(!1),h(!1)}},[e,d]),$e=Pe(async()=>{try{let l=await fetch(`${V}/avatars?project_id=${encodeURIComponent(e)}`,{credentials:"same-origin"});if(!l.ok)return;let u=await l.json(),f=Array.isArray(u.avatars)?u.avatars:[];if(kr(f),f.length>0&&!f.some((g)=>g.id===ye))Gt(f[0].id)}catch{}},[e,ye]),nt=Pe(async()=>{try{let l=await fetch(`${V}/avatar-create-jobs?project_id=${encodeURIComponent(e)}`,{credentials:"same-origin"});if(!l.ok)return[];let u=await l.json(),f=Array.isArray(u.jobs)?u.jobs:[];return Tr(f),f}catch{return[]}},[e]),yo=Pe(async()=>{try{let l=await fetch(`${V}/avatar-capabilities?project_id=${encodeURIComponent(e)}`,{credentials:"same-origin"});if(!l.ok)return;let u=await l.json();Fr({bound:!!u.bound,provider:u.provider||"",source_types:Array.isArray(u.source_types)?u.source_types:[],notes:u.notes||""})}catch{}},[e]),ft=Pe(async()=>{try{let l=await fetch(`${V}/identities?project_id=${encodeURIComponent(e)}&kind=voice`,{credentials:"same-origin"});if(!l.ok)return;let u=await l.json();Er(Array.isArray(u.identities)?u.identities:[])}catch{}},[e]),ct=Pe(async()=>{let l=d;try{let u=await fetch(`${V}/voices?project_id=${encodeURIComponent(e)}&kind=${encodeURIComponent(d)}`,{credentials:"same-origin"});if(!te(l,Z.current))return;if(!u.ok)return;let f=await u.json();if(!te(l,Z.current))return;let g=Array.isArray(f.voices)?f.voices:[];Nr(g)}catch{}},[d,e]);N(()=>{So()},[So]),N(()=>{c([]),b(""),M(!1),me()},[me]),N(()=>{if(!y?.storage?.bound){it([]);return}let l=!1,u=window.setTimeout(()=>{let f=new URLSearchParams({project_id:e,folder:"/",recursive:"true",limit:"240"});if(we.trim())f.set("q",we.trim());fetch(`${V}/storage-files?${f.toString()}`,{credentials:"same-origin"}).then((g)=>g.ok?g.json():null).then((g)=>{if(l||!g)return;it(Zs(g.files||[]))}).catch(()=>{if(!l)it([])})},250);return()=>{l=!0,window.clearTimeout(u)}},[y?.storage?.bound,e,we]),N(()=>{let l=Qa?.source_types||[];if(l.length>0&&!l.includes(pe)){let u=l.find((f)=>f==="photo"||f==="prompt"||f==="video");if(u)Kt(u)}},[Qa,pe]),N(()=>{if(d!=="video"&&d!=="avatar"&&d!=="music")return;let l=!1,u=new Set,f=()=>{fetch(`${V}/video-jobs?project_id=${encodeURIComponent(e)}`,{credentials:"same-origin"}).then((w)=>w.ok?w.json():null).then((w)=>{if(l||!w)return;let k=Array.isArray(w.jobs)?w.jobs:[];Ia(k);let R=new Set(k.filter((q)=>q.status==="queued"||q.status==="polling"||q.status==="finalizing").map((q)=>q.id)),T=!1;for(let q of u)if(!R.has(q))T=!0;if(T)me();u=R}).catch(()=>{})};f();let g=window.setInterval(f,5e3);return()=>{l=!0,window.clearInterval(g)}},[d,e,me]),N(()=>{if(!B.startsWith("Error")&&!B.startsWith("Delete failed"))return;let l=B,u=window.setTimeout(()=>{m((f)=>f===l?"":f)},12e3);return()=>window.clearTimeout(u)},[B]),N(()=>{if(d!=="avatar")return;let l=!1,u=new Set,f=async()=>{let w=await nt();if(l)return;let k=new Set(w.filter((T)=>T.status==="queued"||T.status==="training").map((T)=>T.id)),R=!1;for(let T of u)if(!k.has(T))R=!0;if(R)$e();u=k};yo(),f();let g=window.setInterval(f,5e3);return()=>{l=!0,window.clearInterval(g)}},[d,yo,nt,$e]),N(()=>{if(d!=="avatar"&&d!=="audio_tts")return;if(d==="avatar")$e();if(ct(),d==="audio_tts")ft()},[d,y,$e,ft,ct,e]),N(()=>{if(!y?.[d]?.slug){va(null),Ge(null),dt(""),lt(!1),ha(!1);return}let u=!1;if(va(null),dt(""),lt(!0),fetch(`${V}/models?project_id=${encodeURIComponent(e)}&kind=${encodeURIComponent(d)}`,{credentials:"same-origin"}).then((f)=>f.ok?f.json():null).then((f)=>{if(u||!f)return;if(Array.isArray(f.models)){if(va(f.models),dt(String(f.provider||"")),d==="music")Ot(!!f.unavailable?.includes("suno"));if(f.models.length>0){if(d==="image"){if(!f.models.some((w)=>w.id===se))Bt(f.models[0].id)}else if(d==="video"){if(!f.models.some((w)=>w.id===W))Et(f.models[0].id)}else if(d==="audio_tts"){if(!f.models.some((w)=>w.id===Le))za(f.models[0].id)}else if(d==="audio_sfx"){if(!f.models.some((w)=>w.id===Ce))Ut(f.models[0].id)}else if(d==="music"){if(!f.models.some((w)=>w.id===ce))Ht(f.models[0].id)}}}}).catch(()=>{if(!u)va(null)}).finally(()=>{if(!u)lt(!1)}),d==="image")Ge(null),ha(!0),fetch(`${V}/models?project_id=${encodeURIComponent(e)}&kind=image&capability=image.edit`,{credentials:"same-origin"}).then((f)=>f.ok?f.json():null).then((f)=>{if(u||!f)return;let g=Array.isArray(f.models)?f.models:[];if(Ge(g),g.length>0&&!g.some((w)=>w.id===he))xo(g[0].id)}).catch(()=>{if(!u)Ge(null)}).finally(()=>{if(!u)ha(!1)});else Ge(null),ha(!1);return()=>{u=!0}},[d,y,e]),ms("media-studio",e,(l)=>{if(l.topic==="media.generated"){if(l.data?.kind===d)me()}});let Sa=y?y[d]:null,qe=!!Sa?.bound,wo=d==="image"?ne?he:se:d==="video"?W:d==="audio_tts"?Le:d==="audio_sfx"?Ce:d==="music"?ce:"",P=(d==="image"&&ne?Lo:La)?.find((l)=>l.id===wo),Ke=Go(P?.provider,se,vo),ya=y?.audio_tts.providers?.length?y.audio_tts.providers:y?.audio_tts.slug?[{connection_id:0,slug:y.audio_tts.slug,default:!0}]:[],ko=ya.filter((l)=>Ra(l.slug)).length,Q=P?.provider||ge(Le)||ya[0]?.slug||"";N(()=>{if(d!=="audio_tts"||!Q)return;let l=et.filter((f)=>!f.provider||f.provider===Q),u=at.filter((f)=>f.status==="ready"&&f.provider===Q).map((f)=>ko>1?`${f.provider}:${f.provider_identity_id}`:f.provider_identity_id);if(Zo(xe,l.map((f)=>f.id),u))ma(l[0]?.id||u[0]||"")},[d,Q,at,ko,et,xe]),N(()=>{let l=Da(Q);if(l.length>0&&!l.includes(ve))go(l[0])},[Q,ve]);let pt=Array.from(z).length,wa=P?.prompt_char_limit||(d==="video"&&Sa?.slug==="venice-ai"?2500:0),ka=wa>0&&pt>wa,Po=d==="image"?ne?he:se:d==="video"?W:d==="audio_tts"?Le:d==="audio_sfx"?Ce:d==="music"?ce:ye,Ao=d==="video"||d==="avatar"||d==="music"?$r.filter((l)=>(l.kind||"video")===d&&(l.status==="queued"||l.status==="polling"||l.status==="finalizing")):[],Mo=d==="video"&&$o(P?.model_type,W),Pa=d==="video"&&(!!P?.supports_image_to_video||Mo),Do=d==="video"&&oa(W),Ro=Mo&&J.length===0,Fo=J.some((l)=>!Yo(l.value)),Xe=d==="image"?P?.max_source_images||Is[he]||1:1,mt=d==="video"&&Pa?oa(W)?Math.min(P?.max_source_images||ht(W,be),ht(W,be)):P?.max_source_images||1:1,gt=d==="image"?Xe:mt,Qr=Do?Ko(W,be,J.length):[],xt=(l,u)=>{let f=l.trim();if(!f)return;st((g)=>[...g.filter((k)=>k.value!==f),{value:f,label:u}].slice(0,gt))},Yr=(l)=>{st((u)=>u.filter((f,g)=>g!==l))},es=(l)=>{let u=ut.current,f=u?.selectionStart??z.length,g=u?.selectionEnd??f,w=Xo(z,l,f,g);ua(w.value),window.requestAnimationFrame(()=>{let k=ut.current;if(!k)return;k.focus(),k.setSelectionRange(w.cursor,w.cursor)})};N(()=>{if(!P)return;if(d==="image"&&!ne){let l=P.pixel_sizes&&P.pixel_sizes.length>0?P.pixel_sizes:nr[se]||[];if(l.length>0&&!l.includes(na))Tt(l[0]);if(P.resolutions&&P.resolutions.length>0&&!P.resolutions.includes(fa))qt(P.default_resolution||P.resolutions[0]);if(P.aspect_ratios&&P.aspect_ratios.length>0&&!P.aspect_ratios.includes(De))Va(P.default_aspect_ratio||P.aspect_ratios[0]);if(!Ke||Ke==="openai-api"||Ke==="openai-codex"){if(pr(se)&&!fr.includes(He))Ha("auto");else if(se==="dall-e-3"&&!cr.includes(He))Ha("standard")}}if(P.aspect_ratios&&P.aspect_ratios.length>0&&!P.aspect_ratios.includes(De))Va(P.default_aspect_ratio||P.aspect_ratios[0]);if(d==="video"&&P.resolutions&&P.resolutions.length>0&&!P.resolutions.includes(pa))Nt(P.default_resolution||P.resolutions[0]);if(P.durations&&P.durations.length>0){let l=`${Te}s`;if(!P.durations.includes(l)){let u=P.durations[0],f=parseInt(u.replace(/[^\d]/g,""),10);if(!isNaN(f))Co(f)}}},[wo,d,ne]);let as=async()=>{if(Jt)return;let l="avatar",u=(g)=>{if(te(l,Z.current))m(g)},f=Wt.trim();if(!f){m("Avatar name required.");return}if(pe==="photo"&&!xa.trim()){m("Photo avatar source required.");return}if(pe==="prompt"&&!Ya.trim()){m("Prompt avatar text required.");return}Zt(!0),m("Creating avatar…");try{let g={project_id:e,name:f,source_type:pe};if(pe==="photo")g.source_image=xa.trim();if(pe==="prompt")g.prompt=Ya.trim();if(pe==="video")g.source_video=xa.trim();let w=await fetch(`${V}/avatar-create?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify(g)}),k=await w.text();if(!w.ok){u(`Error ${w.status}: ${k.slice(0,300)}`);return}let R={};try{R=JSON.parse(k)}catch{}if(R.isError){let T=R.content?.find((q)=>q.type==="text")?.text||"avatar creation failed";u(`Error: ${T}`);return}u(R._meta?.status==="completed"?"Avatar created.":"Avatar creation started."),$t(""),Xt(""),jt(""),await nt(),await $e()}catch(g){u("Error: "+g.message)}finally{Zt(!1)}},ts=async()=>{if(po)return;let l="audio_tts",u=(T)=>{if(te(l,Z.current))m(T)},f=Yt.trim(),g=oo.trim(),w=ya.filter((T)=>Ra(T.slug)),k=ao||w.find((T)=>T.slug===Q)?.slug||w[0]?.slug,R=Ee(k)?to:"audio";if(!f){m("Voice name required.");return}if(!k){m("Voice provider required.");return}if(R==="prompt"&&g.length<20){m("Voice description must be at least 20 characters.");return}if(R==="audio"&&!tt.trim()){m("Voice audio sample required.");return}mo(!0),m("Creating voice…");try{let T=R==="prompt"?k==="minimax-audio"?{preview_text:Fe.trim()||"Hello, this is a preview of my new voice."}:{model_id:so,auto_generate_text:!Fe.trim(),should_enhance:Be,quality:.9,loudness:.5,output_format:"mp3_44100_128"}:k==="fish-audio"?{visibility:"private",enhance_audio_quality:Be,generate_sample:!0}:k==="minimax-audio"?{need_noise_reduction:Be,need_volume_normalization:Be,language_boost:"auto"}:k==="elevenlabs"?{remove_background_noise:Be}:{};if(R==="prompt"&&k==="elevenlabs"&&Fe.trim())T.text=Fe.trim();let q={project_id:e,kind:"voice",provider:k,name:f,source_type:R,voice_description:g,preview_text:Fe.trim(),language:fo.trim()||"en",labels:{created_in:"media-studio"},options:T};if(R==="audio"){if(q.source_audio=tt.trim(),ot.trim())q.source_audio_filename=ot.trim();if(rt.trim())q.transcripts=[rt.trim()]}let H=await fetch(`${V}/identity-create?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify(q)}),de=await H.text();if(!H.ok){u(`Error ${H.status}: ${de.slice(0,300)}`);return}let Y={};try{Y=JSON.parse(de)}catch{}if(Y.isError){let vt=Y.content?.find((is)=>is.type==="text")?.text||"voice creation failed";u(`Error: ${vt}`);return}let ke=Y._meta?.provider_identity_id||Y._meta?.identity?.provider_identity_id||"",_e=ke&&w.length>1?`${k}:${ke}`:ke,qo=La?.find((vt)=>vt.provider===k);if(qo)za(qo.id);if(_e)ma(_e);if(eo(""),ro(""),lo(""),io(""),uo(""),no(""),co("en"),Qt(!1),u("Voice created."),await ft(),await ct(),_e)ma(_e)}catch(T){u("Error: "+T.message)}finally{mo(!1)}},Bo=(l="estimate")=>{let u={kind:d,prompt:z,project_id:e};if(we.trim())u.storage_folder=we.trim();if(d==="image")if(ne){if(J.length>Xe)return m(`Error: ${he} supports at most ${Xe} source image${Xe===1?"":"s"}.`),null;if(u.model=he,J.length===1)u.source_image=J[0].value;else u.source_images=J.map((f)=>f.value);u.options={output_format:ca,safe_mode:ga}}else{u.model=se;let f=!!P?.aspect_ratios?.length,g=!!P?.resolutions?.length;if(!f||!!P?.pixel_sizes?.length)u.size=na;if(f)u.aspect=De;if(g)u.resolution=fa;u.options=zo(Ke,se,He,ca,ga)}else if(d==="video"){if(W)u.model=W;if(u.duration=Te,It(P?.aspect_ratios,!!P))u.aspect=De;let f={};if(P?.resolutions?.length)f.resolution=pa;if(Ga)f.audio=!1;if(Object.keys(f).length>0)u.options=f;if(Pa&&J.length>0){if(J.length>mt)return m(`Error: ${W} supports at most ${mt} ${be==="identity"?"identity":"reference"} images.`),null;Object.assign(u,jo(W,be,J.map((g)=>g.value)))}}else if(d==="audio_tts"){if(Le)u.model=Le;if(xe&&Ma(Q))u.voice=xe;if(Q==="fish-audio")u.options={output_format:ve,prosody:{speed:Ve,normalize_loudness:!0}};else if(Q==="deepgram")u.options={output_format:ve};else if(Q==="cartesia")u.options={output_format:ve,generation_config:{speed:Ve}};else if(Q==="minimax-audio")u.options={output_format:ve,voice_setting:{speed:Ve}}}else if(d==="audio_sfx"){if(Ce)u.model=Ce;u.duration=Te}else if(d==="music"){if(!P||!ce)return null;try{Object.assign(u,sr(ce,Te,Se,l==="plan"))}catch{if(l!=="estimate")m("Error: check the composition plan JSON and selected model.");return null}}else if(d==="avatar"){if(u.avatar=ye,xe)u.voice=xe;if(Sa?.slug==="heygen"){let f=Vt.find((w)=>w.id===ye),g={resolution:Xa,aspect:ja,estimated_duration_seconds:xr(z)};if(Object.assign(g,or($a,Ja,Za,Ka)),f?.avatar_type)g.avatar_type=f.avatar_type;u.options=g}}return u};N(()=>{if(!z.trim()||!qe||ka){ba(null),Ca(!1);return}let l=Bo();if(!l){ba(null),Ca(!1);return}let u=!1;Ca(!0);let f=window.setTimeout(()=>{fetch(`${V}/estimate?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify(l)}).then((g)=>g.ok?g.json():null).then((g)=>{if(u)return;ba(g||null)}).catch(()=>{if(!u)ba(null)}).finally(()=>{if(!u)Ca(!1)})},350);return()=>{u=!0,window.clearTimeout(f)}},[e,z,ka,qe,d,ne,se,he,na,fa,He,ca,ga,W,Te,De,Ga,pa,be,Le,ve,Ve,Q,Ce,ce,Se,xe,ye,$a,Ka,Xa,ja,Ja,Za,we,J]);let Lt=async(l)=>{if(!z.trim()||_||le)return!1;if(ka)return m(`Error: prompt is ${pt} characters; this model allows ${wa}.`),!1;if(Ro)return m("Error: the selected video model requires at least one source image."),!1;if(l==="draft"&&Fo)return m("Error: drafts require Storage references or HTTP(S) source URLs."),!1;if(d==="music"&&(!P||ho||!ce))return!1;if(d==="music"&&ce.startsWith("mureka:")&&!Se.instrumental&&!Se.lyrics.trim())return m("Error: add lyrics for Mureka vocals."),!1;let u=d,f=z,g=(k)=>{if(te(u,Z.current))m(k)},w=()=>{if(er(u,Z.current,f,bo.current))ua("")};if(l!=="draft")v(!0),S({kind:u,prompt:f,model:Po,costUSD:Io?.cost_usd||0}),m("Generating…");else ie(!0),m("Saving draft…");try{let k=Bo(l==="plan"?"plan":"generate");if(!k)return!1;if(l==="draft")k.mode="draft";let R=await fetch(`${V}/generate?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify(k)}),T=await R.text();if(!R.ok)return g(`Error ${R.status}: ${T.slice(0,300)}`),!1;let q={};try{q=JSON.parse(T)}catch{}if(q.isError){let de=q.content?.find((Y)=>Y.type==="text")?.text||"generation failed";return g(`Error: ${de}`),!1}let H=q._meta;if(l==="plan"){let de=q._meta?.composition_plan;if(!de)return g("Error: no composition plan returned."),!1;return Re((Y)=>Y===Se?{...Y,plan:JSON.stringify(de,null,2)}:Y),g("Review your plan before generating audio."),!0}if(H?.status==="draft"){w();let de=H.cost_usd?` · est. ${ee(H.cost_usd)}`:"";return g(`Draft saved.${de}`),me(),!0}if(H?.status==="queued"){let de=f;w();let Y=H.cost_usd?` · est. ${ee(H.cost_usd)}`:"";if(g(`Generating…${Y}`),H.job_id&&(u==="video"||u==="avatar"||u==="music"))Ia((ke)=>{if(ke.some((_e)=>_e.id===H.job_id))return ke;return[{id:H.job_id||0,kind:u,queue_id:"",model:Po,prompt:de,status:"queued",error:"",generation_id:H.generation_id||0,cost_usd:H.cost_usd||0},...ke]});return!0}return w(),g("Done."),me(),!0}catch(k){return g("Error: "+k.message),!1}finally{v(!1),S(null),ie(!1)}},os=async()=>{if(await Lt("generate")){if(d==="music")Re((l)=>l===Se?sa:l);ue(!1)}},rs=async()=>{if(await Lt("draft"))ue(!1)},ss=async(l)=>{if(ia||l.status!=="draft")return;let u=l.kind,f=(g)=>{if(te(u,Z.current))m(g)};Oe(l.id),m("Generating draft…");try{let g=await fetch(`${V}/generate?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify({generation_id:l.id,project_id:e})}),w=await g.text();if(!g.ok){f(`Error ${g.status}: ${w.slice(0,300)}`);return}let k={};try{k=JSON.parse(w)}catch{}if(k.isError){let T=k.content?.find((q)=>q.type==="text")?.text||"generation failed";f(`Error: ${T}`);return}let R=k._meta;if(R?.status==="queued"){let T=R.cost_usd?` · est. ${ee(R.cost_usd)}`:"";if(f(`Generating…${T}`),R.job_id&&(l.kind==="video"||l.kind==="avatar"||l.kind==="music"))Ia((q)=>{if(q.some((H)=>H.id===R.job_id))return q;return[{id:R.job_id||0,kind:l.kind,queue_id:"",model:l.model,prompt:l.prompt,status:"queued",error:"",generation_id:R.generation_id||l.id,cost_usd:R.cost_usd||l.cost_usd||0},...q]})}else f("Done.");me()}catch(g){f("Error: "+g.message)}finally{Oe(null)}},ds=(l)=>{if(O)return;Ie(""),Ae(l)},ls=async(l)=>{if(O)return;let u=l.kind,f=(g)=>{if(te(u,Z.current))m(g)};ae(l.id),Ie("");try{let g=await fetch(`${V}/delete?project_id=${encodeURIComponent(e)}`,{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify({id:l.id,delete_storage:!0})}),w=await g.json().catch(()=>({}));if(!g.ok||w.error){Ie(String(w.error||`The server returned ${g.status}.`));return}Ae(null),c((k)=>k.filter((R)=>R.id!==l.id)),F((k)=>k?.id===l.id?null:k),G((k)=>k?.id===l.id?null:k),Ia((k)=>k.filter((R)=>R.generation_id!==l.id)),f("Deleted.")}catch(g){Ie(g.message||"Network error.")}finally{ae(null)}},To=`${n.length}${C?"+":""} generation${n.length===1&&!C?"":"s"}`;return r("div",{className:"h-full flex flex-col",children:[a("style",{children:`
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
      `}),a("nav",{className:"ms-kind-tabs flex items-center flex-shrink-0 overflow-x-auto border-b border-border px-2 sm:px-4",role:"tablist","aria-label":"Media type",children:Object.keys(dr).map((l)=>{let u=l==="audio_tts"?"audio":l,f=t===u,w=y?y[l]?.bound:!1;return r("button",{onClick:()=>o(u),role:"tab","aria-selected":f,"aria-controls":"media-studio-panel",className:"flex flex-shrink-0 items-center gap-1.5 px-3 py-2.5 text-sm border-b-2 transition-colors "+(f?"border-accent text-text":"border-transparent text-text-muted hover:text-text"),children:[a(mr,{kind:l}),dr[l],a(gr,{bound:w})]},u)})}),t==="audio"&&r("div",{className:"flex items-center gap-1 px-4 py-1.5 border-b border-border bg-bg-card",role:"tablist","aria-label":"Audio type",children:[a(lr,{label:"TTS",active:s==="audio_tts",onClick:()=>i("audio_tts"),bound:!!y?.audio_tts.bound}),a(lr,{label:"SFX",active:s==="audio_sfx",onClick:()=>i("audio_sfx"),bound:!!y?.audio_sfx.bound})]}),y&&!qe&&r("div",{className:"px-4 py-2 text-xs text-text-muted bg-bg-card border-b border-border",children:["No provider bound for ",a("strong",{className:"text-text",children:d}),". Open the app settings to pick one."]}),r("div",{className:"ms-media-main flex-1 flex min-h-0",children:[r("div",{id:"media-studio-panel",role:"tabpanel",className:"ms-media-content flex-1 flex flex-col gap-4 min-w-0 min-h-0",children:[r("div",{className:"flex items-center justify-between gap-3 flex-wrap",children:[r("div",{className:"min-w-0",children:[a("div",{className:"text-sm font-medium text-text",children:To}),B&&B!==To&&r("div",{role:B.startsWith("Error")||B.startsWith("Delete failed")?"alert":"status",className:"flex items-center gap-1 text-xs text-text-dim min-w-0",children:[a("span",{className:"truncate",title:B,children:B}),(B.startsWith("Error")||B.startsWith("Delete failed"))&&a("button",{type:"button",onClick:()=>m(""),className:"flex-shrink-0 px-1 text-text-muted hover:text-text","aria-label":"Dismiss error",title:"Dismiss",children:"×"})]})]}),r("button",{onClick:()=>{m(""),ue(!0)},disabled:!qe,className:"flex items-center gap-2 px-3 py-2 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50",title:qe?`Create a new ${Pt[d]}`:"Bind a provider first",children:[a("span",{"aria-hidden":"true",className:"text-base leading-none",children:"+"}),"New ",Pt[d]]})]}),Me&&r(ks,{title:ne?"Edit image":`Create ${Pt[d]}`,onClose:()=>ue(!1),children:[(d==="image"||Pa)&&a(zs,{projectId:e,sources:J,maxSources:gt,onAdd:xt,onRemove:Yr,onClear:()=>st([]),onError:m,referencePurpose:Do?be:void 0,onReferencePurposeChange:Sr,promptReferences:Qr,onInsertPromptReference:es,hint:Pa?gt>1?"Reference images for this video model":"Source image for the image-to-video model (required)":void 0}),a(Ms,{kind:d,prompt:z,setPrompt:ua,promptInputRef:ut,promptLength:pt,promptLimit:wa,promptTooLong:ka,generate:os,createDraft:rs,generating:_,creatingDraft:le,disabled:!qe||ho||d==="music"&&!P||ne&&Wr,isEditMode:ne,liveModels:La,liveProvider:vo,imageProvider:Ke,imageModel:se,setImageModel:Bt,imageSize:na,setImageSize:Tt,imageResolution:fa,setImageResolution:qt,imageQuality:He,setImageQuality:Ha,imageFormat:ca,setImageFormat:Ir,editModel:he,setEditModel:xo,editSourceLimit:Xe,editModels:Lo||La?.filter((l)=>l.supports_image_edit)||[],videoModel:W,setVideoModel:Et,audioModel:Le,setAudioModel:za,sfxModel:Ce,setSfxModel:Ut,musicModel:ce,setMusicModel:Ht,music:Se,setMusic:Re,sunoUnavailable:yr,createPlan:()=>Lt("plan"),currentModel:P,safeMode:ga,setSafeMode:wr,duration:Te,setDuration:Co,aspect:De,setAspect:Va,videoNoSound:Ga,setVideoNoSound:Cr,videoResolution:pa,setVideoResolution:Nt,voice:xe,setVoice:ma,avatars:Vt,selectedAvatar:ye,setSelectedAvatar:Gt,avatarCaps:Qa,avatarCreateJobs:Br,avatarCreateOpen:qr,setAvatarCreateOpen:_r,avatarCreateName:Wt,setAvatarCreateName:$t,avatarCreateSourceType:pe,setAvatarCreateSourceType:Kt,avatarCreateSource:xa,setAvatarCreateSource:Xt,avatarCreatePrompt:Ya,setAvatarCreatePrompt:jt,avatarCreating:Jt,createAvatar:as,avatarProvider:Sa?.slug||"",avatarEngine:$a,setAvatarEngine:(l)=>{Pr(l),zt(!1)},avatarFast:Ka,setAvatarFast:zt,avatarResolution:Xa,setAvatarResolution:Ar,avatarAspect:ja,setAvatarAspect:Mr,avatarMotionPrompt:Ja,setAvatarMotionPrompt:Dr,avatarExpressiveness:Za,setAvatarExpressiveness:Rr,voices:et,voiceIdentities:at,voiceCreateOpen:Ur,setVoiceCreateOpen:Qt,voiceCreateName:Yt,setVoiceCreateName:eo,voiceCreateProvider:ao,setVoiceCreateProvider:Or,voiceCreateSourceType:to,setVoiceCreateSourceType:Hr,voiceCreateDescription:oo,setVoiceCreateDescription:ro,voiceCreateModel:so,setVoiceCreateModel:Vr,voiceCreatePreviewText:Fe,setVoiceCreatePreviewText:lo,voiceCreateEnhance:Be,setVoiceCreateEnhance:Gr,voiceCreateAudio:tt,setVoiceCreateAudio:io,voiceCreateAudioFilename:ot,setVoiceCreateAudioFilename:uo,voiceCreateTranscript:rt,setVoiceCreateTranscript:no,voiceCreateLanguage:fo,setVoiceCreateLanguage:co,voiceCreating:po,createVoice:ts,onError:m,audioProviders:ya,audioFormat:ve,setAudioFormat:go,audioSpeed:Ve,setAudioSpeed:zr,storageBound:!!y?.storage?.bound,storageFolder:we,setStorageFolder:Zr,storageFolderDefault:Js(d),folderSuggestions:Jr,estimate:Io,estimateLoading:Kr,sourceRequiredMissing:Ro,draftBlocked:Fo})]}),a("div",{className:"flex-1 overflow-auto border border-border rounded",children:n.length===0&&!(E&&E.kind===d)&&Ao.length===0?a("div",{className:"py-12 px-6 text-center text-text-muted text-sm",children:D?"Loading…":B||"No generations yet for this kind."}):r(K,{children:[a(ed,{kind:d,items:n,selectedId:j?.id??null,onSelect:F,onOpenLightbox:G,onGenerateDraft:ss,generating:!!E&&E.kind===d,generatingPrompt:E?.prompt||"",generatingModel:E?.model||"",generatingCostUSD:E?.costUSD||0,pendingJobs:Ao,generatingDraftId:ia}),C&&x&&a("div",{className:"flex justify-center px-3 py-4 border-t border-border",children:a("button",{onClick:()=>me(x),disabled:L,className:"px-4 py-2 text-sm border border-border rounded text-text hover:border-accent disabled:opacity-50",children:L?"Loading…":"Load more"})})]})})]}),j&&a(td,{onEditMusic:j.kind==="music"&&j.provider==="gemini"?()=>{Wa("gemini:lyria-4"),Re({...sa,editId:j.id}),ua(""),F(null),ue(!0)}:void 0,selected:j,onClose:()=>F(null),deleting:O===j.id,onDelete:()=>ds(j),onUseAsReference:j.kind==="image"&&j.storage_ids.length>0?()=>{let l=j.storage_ids[0];xt(`storage:${l}`,`Storage #${l}`),F(null),o("image"),ue(!0)}:void 0})]}),fe&&a(id,{generation:fe,busy:O===fe.id,error:Oa,onCancel:()=>{if(O)return;Ae(null),Ie("")},onConfirm:()=>ls(fe)}),re&&a(rd,{item:re,onClose:()=>G(null),onUseAsReference:re.kind==="image"&&re.storage_ids.length>0?()=>{let l=re.storage_ids[0];xt(`storage:${l}`,`Storage #${l}`),G(null),o("image"),ue(!0)}:void 0})]})}function ks({title:e,onClose:t,children:o}){let s=X(null),i=X(t);return i.current=t,N(()=>{let d=document.activeElement instanceof HTMLElement?document.activeElement:null,n=(c)=>{if(s.current?.querySelector('[role="dialog"][aria-modal="true"]'))return;if(c.key==="Escape"){i.current();return}if(c.key!=="Tab"||!s.current)return;let b=Array.from(s.current.querySelectorAll("button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), a[href]"));if(b.length===0)return;let C=b[0],M=b[b.length-1];if(c.shiftKey&&document.activeElement===C)c.preventDefault(),M.focus();else if(!c.shiftKey&&document.activeElement===M)c.preventDefault(),C.focus()};return window.addEventListener("keydown",n),s.current?.querySelector("textarea")?.focus(),()=>{window.removeEventListener("keydown",n),d?.focus()}},[]),a("div",{className:"ms-create-backdrop",onMouseDown:t,children:r("div",{ref:s,role:"dialog","aria-modal":"true","aria-labelledby":"media-create-title",className:"ms-create-dialog border border-border rounded bg-bg-card",onMouseDown:(d)=>d.stopPropagation(),children:[r("header",{className:"flex items-center justify-between gap-4 px-5 py-4 border-b border-border flex-shrink-0",children:[a("h2",{id:"media-create-title",className:"text-base font-semibold text-text",children:e}),a("button",{onClick:t,"aria-label":"Close creation dialog",className:"text-text-muted hover:text-text leading-none px-2 py-1",style:{fontSize:22},children:"×"})]}),a("div",{className:"ms-create-body",children:o})]})})}function mr({kind:e}){if(e==="image")return a(bs,{});if(e==="video")return a(Cs,{});if(e==="music")return a(ys,{});if(e==="avatar")return a(Ps,{});return a(Ss,{})}function Ps(){return r("svg",{"aria-hidden":"true",width:"14",height:"14",viewBox:"0 0 16 16",fill:"none",stroke:"currentColor",strokeWidth:"1.5",children:[a("circle",{cx:"8",cy:"5.5",r:"2.5"}),a("path",{d:"M3 13.5c0-2.8 2.2-4.5 5-4.5s5 1.7 5 4.5"})]})}function gr({bound:e}){return a("span",{"aria-hidden":"true",className:"rounded-full ml-1",style:{width:6,height:6,background:e?"var(--apteva-accent, #4ade80)":"var(--apteva-text-dim, #555)"}})}function lr({label:e,active:t,bound:o,onClick:s}){return r("button",{onClick:s,role:"tab","aria-selected":t,className:"flex items-center gap-1.5 px-2.5 py-1 text-xs rounded transition-colors "+(t?"bg-bg-input text-text":"text-text-muted hover:text-text"),children:[e,a(gr,{bound:o})]})}function As({p:e}){let t=ge(e.musicModel),o=kt(e.musicModel),s=e.music,i=(n)=>e.setMusic({...s,...n}),d="block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text";return r(K,{children:[e.sunoUnavailable&&a("p",{className:"w-full text-xs text-text-muted",children:"Suno tools unavailable. Check the OAuth connection and server version."}),s.editId>0?r("div",{className:"text-sm",children:["Editing track #",s.editId," · Each edit is billed separately.",a("button",{type:"button",className:"ml-2 text-accent",onClick:()=>i({editId:0}),children:"Cancel edit"})]}):t&&r(K,{children:[!s.plan&&r(K,{children:[r("label",{className:"text-xs text-text-muted",children:["Arrangement",r("select",{className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",value:s.instrumental?"instrumental":"vocals",onChange:(n)=>i({instrumental:n.target.value==="instrumental"}),children:[a("option",{value:"instrumental",children:"Instrumental"}),a("option",{value:"vocals",children:"Vocals"})]})]}),o.max>0&&a(Ea,{label:t==="gemini"?"Target length (s)":"Duration (s)",value:Math.min(o.max,Math.max(o.min,e.duration)),onChange:e.setDuration,min:o.min,max:o.max}),t==="suno"&&r("label",{className:"text-xs text-text-muted",children:["Title",a("input",{className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",value:s.title,onChange:(n)=>i({title:n.target.value})})]}),r("label",{className:"text-xs text-text-muted grow",children:["Style",a("input",{className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",placeholder:"Genre, tempo, instruments",value:s.style,onChange:(n)=>i({style:n.target.value})})]}),!s.instrumental&&r("label",{className:"w-full text-xs text-text-muted",children:[t==="mureka"?"Lyrics (required)":"Lyrics (optional)",a("textarea",{className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",rows:4,maxLength:5e3,value:s.lyrics,onChange:(n)=>i({lyrics:n.target.value})})]})]}),t==="elevenlabs"&&r(K,{children:[a("button",{type:"button",className:"text-sm text-accent disabled:opacity-50",disabled:e.disabled||!e.prompt.trim()||e.generating||e.creatingDraft,onClick:e.createPlan,children:s.plan?"Revise plan":"Create plan"}),s.plan&&r(K,{children:[a("button",{type:"button",className:"text-sm",onClick:()=>i({plan:"",seed:""}),children:"Discard plan"}),r("label",{className:"w-full text-xs text-text-muted",children:["Composition plan · Generate uses this plan. To change it with the prompt, choose Revise plan.",a("textarea",{rows:7,className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text font-mono",value:s.plan,onChange:(n)=>i({plan:n.target.value})})]}),r("label",{className:"text-xs text-text-muted",children:["Seed (optional)",a("input",{type:"number",min:0,max:2147483647,className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",value:s.seed,onChange:(n)=>i({seed:n.target.value})})]})]})]})]}),t==="gemini"&&!s.editId&&r("label",{className:"text-xs text-text-muted",children:["Instrumental reference (optional)",a("input",{type:"number",min:1,placeholder:"Storage file ID",className:"block w-full mt-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text",value:s.audioRef,onChange:(n)=>i({audioRef:n.target.value})})]}),t==="gemini"&&r("label",{className:"text-sm",children:[a("input",{type:"checkbox",checked:s.wav,onChange:(n)=>i({wav:n.target.checked})})," WAV"]})]})}function Ms(e){let t=e.isEditMode?"Edit instruction — 'remove the tree', 'change sky to sunset'":e.kind==="avatar"?"Script the avatar will speak…":e.kind==="audio_tts"?"Text to speak":e.kind==="music"?e.music.editId?"Describe the changes to this track":"A jazzy lo-fi loop with piano":e.kind==="video"?"A cat walking through a sunlit garden":e.kind==="audio_sfx"?"A door creaking open":"a cat in a hat",o=e.avatars.find((I)=>I.id===e.selectedAvatar),s=e.currentModel?.provider||ge(e.audioModel)||e.audioProviders[0]?.slug||"",i=e.audioProviders.filter((I)=>I.slug==="elevenlabs"||I.slug==="fish-audio"||I.slug==="cartesia"||I.slug==="minimax-audio"),d=i.some((I)=>I.slug===e.voiceCreateProvider)?e.voiceCreateProvider:i.some((I)=>I.slug===s)?s:i[0]?.slug||"",n=i.length>1,c=e.voiceIdentities.filter((I)=>I.status==="ready"&&I.provider_identity_id).map((I)=>({id:n?`${I.provider}:${I.provider_identity_id}`:I.provider_identity_id,name:I.name||I.provider_identity_id,provider:I.provider,preview:I.preview_url})),x=new Set(e.voices.map((I)=>I.id)),b=[...e.voices,...c.filter((I)=>!x.has(I.id))],C=Jo(s,b),M=(I)=>{e.setVoice(I)},D=()=>{let I=Ra(s)?s:d;if(e.setVoiceCreateProvider(I),!Ee(I))e.setVoiceCreateSourceType("audio");e.setVoiceCreateOpen(!0)},A=e.kind==="avatar"&&e.avatarProvider==="heygen"&&yt(e.avatarEngine,o),L=Ta(e.avatarEngine).maxChars,h=e.kind==="avatar"&&e.avatarProvider==="heygen"&&!!L&&e.avatarMotionPrompt.length>L,y=e.kind==="audio_tts"&&Ma(s)&&!e.voice;return r("div",{className:"ms-composer",children:[r("div",{children:[r("label",{className:"text-text-muted text-xs flex items-center justify-between gap-2",children:[a("span",{children:"Prompt"}),e.promptLimit>0&&r("span",{className:e.promptTooLong?"text-red":"text-text-dim",children:[e.promptLength,"/",e.promptLimit]})]}),a("textarea",{ref:e.promptInputRef,rows:7,value:e.prompt,onChange:(I)=>e.setPrompt(I.target.value),onKeyDown:(I)=>{if(I.key==="Enter"&&(I.metaKey||I.ctrlKey))e.generate()},placeholder:t,autoFocus:!0,className:`ms-prompt-input w-full bg-bg-input border rounded px-3 py-2.5 text-sm resize-y ${e.promptTooLong?"border-red":"border-border"}`})]}),r("div",{className:"ms-composer-options",children:[e.kind==="image"&&e.isEditMode&&a(Gs,{model:e.editModel,setModel:e.setEditModel,format:e.imageFormat,setFormat:e.setImageFormat,maxSources:e.editSourceLimit,liveModels:e.editModels,liveProvider:e.liveProvider}),e.kind==="image"&&!e.isEditMode&&a(Ws,{model:e.imageModel,setModel:e.setImageModel,size:e.imageSize,setSize:e.setImageSize,imageResolution:e.imageResolution,setImageResolution:e.setImageResolution,quality:e.imageQuality,setQuality:e.setImageQuality,format:e.imageFormat,setFormat:e.setImageFormat,liveModels:e.liveModels,liveProvider:e.liveProvider,selectedProvider:e.imageProvider,currentModel:e.currentModel,aspect:e.aspect,setAspect:e.setAspect}),e.kind==="video"&&r(K,{children:[a(_a,{model:e.videoModel,setModel:e.setVideoModel,liveModels:e.liveModels,liveProvider:e.liveProvider}),a(Xs,{durations:e.currentModel?.durations,value:e.duration,onChange:e.setDuration}),a(Lr,{aspects:e.currentModel?.aspect_ratios,value:e.aspect,onChange:e.setAspect,disabledHint:e.currentModel&&!It(e.currentModel.aspect_ratios,!0)?e.currentModel.model_type==="image-to-video"?"Inherited from source image":"Not supported by this model":void 0}),e.currentModel?.resolutions&&e.currentModel.resolutions.length>0&&a(vr,{resolutions:e.currentModel.resolutions,value:e.videoResolution,onChange:e.setVideoResolution}),a(Vs,{value:e.videoNoSound,onChange:e.setVideoNoSound,configurable:e.currentModel?.audio_configurable})]}),e.kind==="audio_tts"&&r("div",{className:"ms-tts-settings",children:[r("div",{className:"ms-tts-controls",children:[a(_a,{model:e.audioModel,setModel:e.setAudioModel,liveModels:e.liveModels,liveProvider:e.liveProvider,label:s==="deepgram"?"Voice model":"Provider & model"}),Da(s).length>0&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Format"}),a("select",{value:e.audioFormat,onChange:(I)=>e.setAudioFormat(I.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:Da(s).map((I)=>a("option",{value:I,children:I.toUpperCase()},I))})]}),(s==="fish-audio"||s==="cartesia"||s==="minimax-audio")&&a(Ea,{label:"Speed",value:e.audioSpeed,onChange:e.setAudioSpeed,min:.5,max:2,step:.1})]}),Ma(s)&&a($s,{voice:e.voice,provider:s,voices:C,onChange:M,canCreate:i.length>0,onCreate:D}),i.length>0&&a(Rs,{providers:i,provider:d,setProvider:e.setVoiceCreateProvider,sourceType:e.voiceCreateSourceType,setSourceType:e.setVoiceCreateSourceType,open:e.voiceCreateOpen,setOpen:e.setVoiceCreateOpen,name:e.voiceCreateName,setName:e.setVoiceCreateName,description:e.voiceCreateDescription,setDescription:e.setVoiceCreateDescription,model:e.voiceCreateModel,setModel:e.setVoiceCreateModel,previewText:e.voiceCreatePreviewText,setPreviewText:e.setVoiceCreatePreviewText,enhance:e.voiceCreateEnhance,setEnhance:e.setVoiceCreateEnhance,audio:e.voiceCreateAudio,setAudio:e.setVoiceCreateAudio,audioFilename:e.voiceCreateAudioFilename,setAudioFilename:e.setVoiceCreateAudioFilename,transcript:e.voiceCreateTranscript,setTranscript:e.setVoiceCreateTranscript,language:e.voiceCreateLanguage,setLanguage:e.setVoiceCreateLanguage,creating:e.voiceCreating,createVoice:e.createVoice,onError:e.onError})]}),e.kind==="audio_sfx"&&r(K,{children:[a(_a,{model:e.sfxModel,setModel:e.setSfxModel,liveModels:e.liveModels,liveProvider:e.liveProvider}),a(Ea,{label:"Duration (s)",value:e.duration,onChange:e.setDuration,min:1,max:30})]}),e.kind==="music"&&r(K,{children:[a(_a,{model:e.musicModel,setModel:e.setMusicModel,liveModels:e.liveModels,liveProvider:e.liveProvider}),a(As,{p:e})]}),e.kind==="avatar"&&a(Fs,{provider:e.avatarProvider,caps:e.avatarCaps,jobs:e.avatarCreateJobs,open:e.avatarCreateOpen,setOpen:e.setAvatarCreateOpen,name:e.avatarCreateName,setName:e.setAvatarCreateName,sourceType:e.avatarCreateSourceType,setSourceType:e.setAvatarCreateSourceType,source:e.avatarCreateSource,setSource:e.setAvatarCreateSource,prompt:e.avatarCreatePrompt,setPrompt:e.setAvatarCreatePrompt,creating:e.avatarCreating,createAvatar:e.createAvatar,onError:e.onError}),e.kind==="avatar"&&a(Ts,{avatars:e.avatars,selected:e.selectedAvatar,setSelected:e.setSelectedAvatar}),e.kind==="avatar"&&e.avatarProvider==="heygen"&&a(Os,{prompt:e.prompt,selectedAvatar:o,engine:e.avatarEngine,setEngine:e.setAvatarEngine,fast:e.avatarFast,setFast:e.setAvatarFast,resolution:e.avatarResolution,setResolution:e.setAvatarResolution,aspect:e.avatarAspect,setAspect:e.setAvatarAspect,motionPrompt:e.avatarMotionPrompt,setMotionPrompt:e.setAvatarMotionPrompt,expressiveness:e.avatarExpressiveness,setExpressiveness:e.setAvatarExpressiveness}),e.kind==="avatar"&&e.voices.length>0&&a(Ks,{voice:e.voice,setVoice:e.setVoice,voices:e.voices}),e.kind==="image"&&a(Hs,{value:e.safeMode,onChange:e.setSafeMode}),e.storageBound&&a(js,{value:e.storageFolder,onChange:e.setStorageFolder,placeholder:e.storageFolderDefault,suggestions:e.folderSuggestions})]}),r("div",{className:"ms-composer-footer border-border",children:[a(Ds,{estimate:e.estimate,loading:e.estimateLoading}),r("div",{className:"ms-composer-actions flex items-center gap-2",children:[a("button",{onClick:e.createDraft,disabled:!e.prompt.trim()||e.promptTooLong||e.generating||e.creatingDraft||e.disabled||e.sourceRequiredMissing||e.draftBlocked,title:e.sourceRequiredMissing?"The selected video model requires a source image":e.draftBlocked?"Drafts require Storage references or HTTP(S) source URLs":void 0,className:"px-3 py-2 text-sm border border-border rounded text-text-muted hover:text-text hover:border-accent disabled:opacity-50",children:e.creatingDraft?"Saving…":"Save draft"}),a("button",{onClick:e.generate,disabled:!e.prompt.trim()||e.promptTooLong||e.generating||e.creatingDraft||e.disabled||A||h||e.sourceRequiredMissing||y,className:"px-4 py-2 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50",title:A?`Selected avatar does not support ${Ba(e.avatarEngine)}`:h?`Motion prompt is limited to ${L} characters`:e.sourceRequiredMissing?"The selected video model requires a source image":y?"Select a voice":void 0,children:e.generating?"Generating…":e.isEditMode?"Generate edit":e.kind==="avatar"?"Generate video":"Generate"})]})]})]})}function Ds({estimate:e,loading:t}){let o=ee(e?.cost_usd||0),s=t?"estimating":o?`est. ${o}`:e&&!e.available?"cost unavailable":"";if(!s)return null;return a("div",{className:"px-2 py-1 rounded border border-border bg-bg-card text-xs text-text-muted",title:e?.source||"estimate",children:s})}function Rs({providers:e,provider:t,setProvider:o,sourceType:s,setSourceType:i,open:d,setOpen:n,name:c,setName:x,description:b,setDescription:C,model:M,setModel:D,previewText:A,setPreviewText:L,enhance:h,setEnhance:y,audio:I,setAudio:B,audioFilename:m,setAudioFilename:_,transcript:v,setTranscript:E,language:S,setLanguage:le,creating:ie,createVoice:ia,onError:Oe}){let O=t||e[0]?.slug||"",ae=Ee(O)?s:"audio",fe=X(null),Ae=Dt();N(()=>{if(!d)return;let F=document.activeElement instanceof HTMLElement?document.activeElement:null,re=(G)=>{if(G.key==="Escape"&&!ie){n(!1);return}if(G.key!=="Tab"||!fe.current)return;let Me=Array.from(fe.current.querySelectorAll("button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled])"));if(Me.length===0)return;let ue=Me[0],z=Me[Me.length-1];if(G.shiftKey&&document.activeElement===ue)G.preventDefault(),z.focus();else if(!G.shiftKey&&document.activeElement===z)G.preventDefault(),ue.focus()};return window.addEventListener("keydown",re),window.setTimeout(()=>{fe.current?.querySelector('input[type="text"]')?.focus()},0),()=>{window.removeEventListener("keydown",re),F?.focus()}},[d,ie,n]);let Oa=!!I.trim(),Ie=b.trim().length>=20,j=(F)=>{if(!F)return;let re=Fa(F,"audio");if(re){Oe(re);return}let G=new FileReader;G.onload=()=>{B(String(G.result||"")),_(F.name)},G.onerror=()=>Oe(`Could not read ${F.name}.`),G.readAsDataURL(F)};if(!d)return null;return a("div",{className:"ms-voice-backdrop",onMouseDown:()=>!ie&&n(!1),children:r("div",{ref:fe,role:"dialog","aria-modal":"true","aria-labelledby":Ae,className:"ms-voice-dialog",onMouseDown:(F)=>F.stopPropagation(),children:[r("header",{className:"flex items-center justify-between gap-4 px-5 py-4 border-b border-border flex-shrink-0",children:[r("div",{className:"min-w-0",children:[a("h3",{id:Ae,className:"text-base font-semibold text-text",children:"New custom voice"}),a("span",{className:"text-text-dim text-xs",children:da(O)})]}),a("button",{type:"button",onClick:()=>n(!1),disabled:ie,"aria-label":"Close custom voice dialog",title:"Close",className:"p-2 text-text-muted hover:text-text disabled:opacity-50",children:a(ta,{size:18})})]}),r("div",{className:"ms-voice-dialog-body",children:[r("div",{className:"ms-voice-form-grid",children:[r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Provider"}),a("select",{value:O,onChange:(F)=>{if(o(F.target.value),!Ee(F.target.value))i("audio")},className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:e.map((F)=>a("option",{value:F.slug,children:da(F.slug)},F.slug))})]}),a(Ue,{label:"Voice name",value:c,onChange:x,placeholder:"Narrator"})]}),Ee(O)&&r("div",{children:[a("label",{className:"text-text-muted text-xs block mb-1",children:"Method"}),r("div",{className:"ms-voice-mode",role:"group","aria-label":"Voice creation method",children:[a("button",{type:"button","data-active":ae==="audio",onClick:()=>i("audio"),children:"Clone audio"}),a("button",{type:"button","data-active":ae==="prompt",onClick:()=>i("prompt"),children:"Design voice"})]})]}),ae==="prompt"&&O==="elevenlabs"&&a("div",{className:"ms-voice-form-grid",children:r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Design model"}),r("select",{value:M,onChange:(F)=>D(F.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:[a("option",{value:"eleven_ttv_v3",children:"Eleven v3"}),a("option",{value:"eleven_multilingual_ttv_v2",children:"Multilingual v2"})]})]})}),ae==="audio"&&r("div",{className:"ms-voice-form-grid",children:[r("div",{style:{gridColumn:"1 / -1"},children:[a("label",{className:"text-text-muted text-xs block",children:"Audio sample"}),r("div",{className:"flex items-stretch gap-2",children:[r("label",{className:"inline-flex items-center justify-center gap-2 px-3 py-2 border border-border rounded text-accent text-xs cursor-pointer hover:border-accent flex-shrink-0",children:[a(Ye,{size:14}),m||"Choose audio",a("input",{type:"file",accept:"audio/*",className:"hidden",onChange:(F)=>j(F.target.files?.[0])})]}),a("input",{type:"text",value:I.startsWith("data:")?"":I,onChange:(F)=>{B(F.target.value),_("")},placeholder:"storage:123 or https://...",className:"flex-1 bg-bg-input border border-border rounded px-3 py-2 text-sm min-w-0"})]})]}),O==="cartesia"&&a(Ue,{label:"Language",value:S,onChange:le,placeholder:"en"}),r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Transcript"}),a("textarea",{value:v,onChange:(F)=>E(F.target.value),rows:2,className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]})]}),ae==="prompt"&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Voice description"}),a("textarea",{value:b,onChange:(F)=>C(F.target.value),placeholder:"Warm, composed narrator with clear pacing and a polished studio tone.",rows:4,className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]}),ae==="prompt"&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Preview text"}),a("textarea",{value:A,onChange:(F)=>L(F.target.value),placeholder:O==="minimax-audio"?"Text for the MiniMax voice preview.":"Optional. Leave empty to let ElevenLabs generate preview text.",rows:2,className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]})]}),r("footer",{className:"ms-voice-dialog-footer",children:[O!=="cartesia"?r("label",{className:"inline-flex items-center gap-2 text-xs text-text-muted cursor-pointer select-none",children:[a("input",{type:"checkbox",checked:h,onChange:(F)=>y(F.target.checked),style:{accentColor:"var(--accent)"}}),ae==="audio"?O==="elevenlabs"?"Clean audio":O==="minimax-audio"?"Clean and normalize":"Enhance audio":"Enhance description"]}):a("span",{className:"text-text-dim text-xs",children:"Audio clone · Cartesia"}),r("div",{className:"flex items-center justify-end gap-2",children:[a("button",{type:"button",onClick:()=>n(!1),disabled:ie,className:"px-3 py-2 text-sm border border-border rounded text-text-muted hover:text-text disabled:opacity-50",children:"Cancel"}),a("button",{type:"button",onClick:ia,disabled:ie||!c.trim()||!O||(ae==="audio"?!Oa:!Ie),className:"px-4 py-2 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50",children:ie?"Creating...":ae==="audio"?"Clone voice":"Create voice"})]})]})]})})}function Fs({provider:e,caps:t,jobs:o,open:s,setOpen:i,name:d,setName:n,sourceType:c,setSourceType:x,source:b,setSource:C,prompt:M,setPrompt:D,creating:A,createAvatar:L,onError:h}){let y=(t?.source_types||["photo"]).filter((v)=>v==="photo"||v==="prompt"||v==="video"),I=y.length>0?y:["photo"],B=o.filter((v)=>v.status==="queued"||v.status==="training"),m=o.filter((v)=>v.status==="failed"),_=(v)=>{let E=Fa(v,"image");if(E){h(E);return}let S=new FileReader;S.onload=()=>C(String(S.result||"")),S.onerror=()=>h(`Could not read ${v.name}.`),S.readAsDataURL(v)};return r("div",{style:{flexBasis:"100%"},className:"ms-option-wide border border-border rounded p-2 bg-bg-card",children:[r("div",{className:"flex items-center gap-2",children:[a("button",{onClick:()=>i(!s),className:"text-xs px-2 py-1 border border-border rounded text-accent hover:border-accent",disabled:!e,children:s?"Close avatar creator":"Create avatar"}),B.length>0&&r("span",{className:"text-text-dim",style:{fontSize:10},children:[B.length," creating"]}),m.length>0&&r("span",{style:{fontSize:10,color:"var(--apteva-danger, #ef4444)"},children:[m.length," failed"]})]}),s&&r("div",{className:"flex items-end gap-2 flex-wrap mt-2",children:[a(Ue,{label:"Name",value:d,onChange:n,placeholder:"Avatar name"}),r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Source"}),a("select",{value:c,onChange:(v)=>x(v.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:I.map((v)=>a("option",{value:v,children:v==="photo"?"Photo":v==="prompt"?"Prompt":"Video"},v))})]}),c==="photo"&&r(K,{children:[r("div",{className:"flex-1",style:{minWidth:220},children:[a("label",{className:"text-text-muted text-xs block",children:"Photo"}),a("input",{type:"text",value:b,onChange:(v)=>C(v.target.value),placeholder:"storage:123 or https://...",className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]}),r("label",{className:"text-xs px-2 py-1.5 border border-border rounded text-text hover:border-accent cursor-pointer",children:["Upload",a("input",{type:"file",accept:"image/*",onChange:(v)=>{let E=v.target.files?.[0];if(E)_(E);v.currentTarget.value=""},style:{display:"none"}})]})]}),c==="prompt"&&r("div",{className:"flex-1",style:{minWidth:260},children:[a("label",{className:"text-text-muted text-xs block",children:"Prompt"}),a("input",{type:"text",value:M,onChange:(v)=>D(v.target.value),className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]}),c==="video"&&r("div",{className:"flex-1",style:{minWidth:260},children:[a("label",{className:"text-text-muted text-xs block",children:"Video URL"}),a("input",{type:"text",value:b,onChange:(v)=>C(v.target.value),placeholder:"https://...",className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]}),a("button",{onClick:L,disabled:A||!d.trim()||(c==="photo"||c==="video")&&!b.trim()||c==="prompt"&&!M.trim(),className:"px-3 py-1.5 text-sm bg-accent text-bg rounded font-bold disabled:opacity-50",children:A?"…":"Create"})]}),o.length>0&&a("div",{className:"flex gap-2 flex-wrap mt-2",children:o.slice(0,6).map((v)=>a(Bs,{job:v},v.id))})]})}function Bs({job:e}){let t=e.status==="failed",o=e.status==="completed";return r("div",{className:"border rounded px-2 py-1 bg-bg-input",style:{borderColor:t?"var(--apteva-danger, #ef4444)":o?"var(--apteva-accent, #4ade80)":"var(--apteva-border, #333)",fontSize:10,maxWidth:180},title:e.error||e.provider_avatar_id||e.name,children:[a("span",{className:"text-text truncate block",children:e.name||`#${e.id}`}),r("span",{className:"text-text-dim truncate block",children:["#",e.id," · ",e.provider," · ",e.status]})]})}function Ts({avatars:e,selected:t,setSelected:o}){if(e.length===0)return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Avatar"}),a("div",{className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text-dim",style:{minWidth:200},children:"no replicas — train one in your provider"})]});let s=Ns(e);return r("div",{className:"ms-option-wide",style:{flexBasis:"100%"},children:[r("label",{className:"text-text-muted text-xs block mb-1",children:["Avatar / replica (",e.length,")"]}),a("div",{className:"flex flex-col gap-2",style:{maxHeight:324,overflow:"auto",paddingRight:4},children:s.map((i)=>r("div",{children:[r("div",{className:"text-text-dim mb-1",style:{fontSize:10},children:[i.label," (",i.items.length,")"]}),a("div",{className:"flex gap-2 flex-wrap",children:i.items.map((d)=>a(qs,{avatar:d,selected:d.id===t,onSelect:()=>o(d.id)},d.id))})]},i.key))})]})}function qs({avatar:e,selected:t,onSelect:o}){let s=[e.name||e.id,e.status?`(${e.status})`:"",e.avatar_type?e.avatar_type.replace(/_/g," "):""].filter(Boolean);return r("button",{onClick:o,title:s.join(" "),className:"border rounded overflow-hidden text-left bg-bg-card "+(t?"border-accent":"border-border hover:border-accent"),style:{width:96},children:[a(_s,{avatar:e}),a("div",{className:"text-text truncate px-1 pt-0.5",style:{fontSize:10},children:e.name||e.id}),a("div",{className:"text-text-dim truncate px-1 pb-0.5",style:{fontSize:9},children:Es(e)})]})}function _s({avatar:e}){if(!e.thumbnail)return a("div",{className:"flex items-center justify-center text-text-dim",style:{width:96,height:96,background:"var(--apteva-bg-input, #222)",fontSize:10},children:e.name||e.id});if(e.thumbnail_type==="image"||Us(e.thumbnail))return a("img",{src:e.thumbnail,alt:"",loading:"lazy",style:{width:96,height:96,objectFit:"cover",display:"block"}});return a("video",{src:e.thumbnail,muted:!0,loop:!0,playsInline:!0,onMouseEnter:(t)=>t.currentTarget.play(),onMouseLeave:(t)=>t.currentTarget.pause(),style:{width:96,height:96,objectFit:"cover",display:"block"}})}function Ns(e){let t=(i)=>i.ownership==="private",o=(i)=>i.ownership!=="private";return[{key:"mine",label:"My avatars",items:e.filter(t)},{key:"photo",label:"Photo avatars",items:e.filter((i)=>o(i)&&i.avatar_type==="photo_avatar")},{key:"studio",label:"Studio avatars",items:e.filter((i)=>o(i)&&(i.avatar_type==="studio_avatar"||i.avatar_type==="digital_twin"))},{key:"library",label:"Library",items:e.filter((i)=>o(i)&&i.avatar_type!=="photo_avatar"&&i.avatar_type!=="studio_avatar"&&i.avatar_type!=="digital_twin")}].filter((i)=>i.items.length>0)}function Es(e){if(e.ownership==="private")return"mine";if(!e.avatar_type)return e.ownership==="public"?"library":"";return e.avatar_type.replace(/_/g," ")}function Us(e){let t=e.split("?",1)[0].toLowerCase();return t.endsWith(".png")||t.endsWith(".jpg")||t.endsWith(".jpeg")||t.endsWith(".webp")}function Os({prompt:e,selectedAvatar:t,engine:o,setEngine:s,fast:i,setFast:d,resolution:n,setResolution:c,aspect:x,setAspect:b,motionPrompt:C,setMotionPrompt:M,expressiveness:D,setExpressiveness:A}){let L=Ct(t),h=ar(o),y=Ta(o),I=St(y.expressiveness),B=yt(o,t);N(()=>{if(!L.includes(o))s("auto")},[L.join("|"),o]),N(()=>{if(!h.includes(n))c(h[0])},[h.join("|"),n]),N(()=>{if(D&&!I.includes(D))A("")},[I.join("|"),D]);let m=rr(xr(e),o,t?.avatar_type,n,i),_=!!y.maxChars&&C.length>y.maxChars;return r(K,{children:[r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Engine"}),a("select",{value:L.includes(o)?o:"auto",onChange:(v)=>s(v.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:L.map((v)=>a("option",{value:v,children:Ba(v)},v))})]}),r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Resolution"}),a("select",{value:h.includes(n)?n:h[0],onChange:(v)=>c(v.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:h.map((v)=>a("option",{value:v,children:tr(v)},v))})]}),r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Aspect"}),r("select",{value:x,onChange:(v)=>b(v.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:[a("option",{value:"16:9",children:"16:9"}),a("option",{value:"9:16",children:"9:16"})]})]}),I.length>0&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Expressiveness"}),r("select",{value:D,onChange:(v)=>A(v.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:[a("option",{value:"",children:"Engine default"}),I.map((v)=>a("option",{value:v,children:v.charAt(0).toUpperCase()+v.slice(1)},v))]})]}),qa(o)&&r("label",{className:"text-text-muted text-xs flex items-center gap-2 pb-1",children:[a("input",{type:"checkbox",checked:i,onChange:(v)=>d(v.target.checked)}),"Fast (2× cost)"]}),a("div",{className:"text-text-dim text-xs pb-1",children:B?`${Ba(o)} unavailable for this avatar`:m?`est. ${ee(m)} API`:e.trim()?"no published rate":"est. after script"}),y.prompt&&r("div",{className:"ms-option-wide",children:[r("label",{className:"text-text-muted text-xs flex items-center justify-between gap-2",children:[a("span",{children:"Motion prompt (optional)"}),y.maxChars?r("span",{className:_?"text-red":"text-text-dim",children:[C.length,"/",y.maxChars]}):null]}),a("textarea",{value:C,onChange:(v)=>M(v.target.value),rows:2,placeholder:"Gestures, expression and posture, e.g. calm, open hand gestures, nods while listening",className:"w-full bg-bg-input border border-border rounded px-2 py-1.5 text-sm"})]})]})}function xr(e){let t=e.trim().split(/\s+/).filter(Boolean).length;if(t===0)return 0;return Math.max(5,t/2.5)}function Hs({value:e,onChange:t}){return r("label",{className:"ms-option-check flex items-center gap-1.5 text-xs text-text-muted cursor-pointer select-none",title:"When on, Venice blurs adult-classified output. Off = pass-through (default).",children:[a("input",{type:"checkbox",checked:e,onChange:(o)=>t(o.target.checked),style:{accentColor:"var(--apteva-accent, #4ade80)"}}),"Safe mode"]})}function Vs({value:e,onChange:t,configurable:o}){return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Audio"}),r("select",{value:e?"silent":"default",onChange:(s)=>t(s.target.value==="silent"),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",title:o===!1?"This model does not advertise configurable audio; silent output may already be its default.":"No sound sends audio=false to Venice video models that support generated audio.",children:[a("option",{value:"default",children:"Default"}),a("option",{value:"silent",children:"No sound"})]})]})}function Gs({model:e,setModel:t,format:o,setFormat:s,maxSources:i,liveModels:d,liveProvider:n}){let c=d.length>0?d:hs.map((x)=>({id:x,label:x}));return r(K,{children:[r("div",{children:[r("label",{className:"text-text-muted text-xs block",children:["Edit model",r("span",{className:"text-text-dim ml-1",style:{fontSize:10},children:["· max ",i," ref",i===1?"":"s"]})]}),a("select",{value:e,onChange:(x)=>t(x.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",title:d.length>0?`${d.length} models from ${n}`:void 0,children:c.map((x)=>a("option",{value:x.id,children:x.label},x.id))})]}),r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Format"}),r("select",{value:o,onChange:(x)=>s(x.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:[a("option",{value:"png",children:"PNG"}),a("option",{value:"jpeg",children:"JPEG"}),a("option",{value:"webp",children:"WebP"})]})]})]})}function zs({projectId:e,sources:t,maxSources:o,onAdd:s,onRemove:i,onClear:d,onError:n,hint:c,referencePurpose:x,onReferencePurposeChange:b,promptReferences:C,onInsertPromptReference:M}){let[D,A]=p(""),L=X(null),h=t.length>=o,y=(m)=>{let _=Fa(m,"image");if(_){n(_);return}let v=new FileReader;v.onload=()=>{let E=String(v.result||"");s(E,`Upload (${m.name})`)},v.onerror=()=>n(`Could not read ${m.name}.`),v.readAsDataURL(m)},I=(m)=>{m.preventDefault(),Array.from(m.dataTransfer.files||[]).slice(0,Math.max(0,o-t.length)).forEach(y)},B=()=>{let m=D.trim();if(!m||h)return;s(m,m.length>40?m.slice(0,37)+"...":m),A("")};return r("div",{onDrop:I,onDragOver:(m)=>m.preventDefault(),className:"flex flex-col gap-2 p-2 rounded bg-bg-card "+(t.length>0?"border border-accent":"border border-dashed border-border"),children:[x&&b&&r("div",{className:"flex items-center justify-between gap-3 flex-wrap",children:[a("span",{className:"text-text-muted text-xs font-medium",children:"Reference use"}),a("div",{role:"group","aria-label":"Reference use",className:"inline-flex border border-border rounded overflow-hidden",children:[["identity","Subject identity"],["reference","General reference"]].map(([m,_])=>a("button",{type:"button","aria-pressed":x===m,onClick:()=>b(m),className:"px-2.5 py-1.5 text-xs border-0 "+(x===m?"bg-accent text-bg font-bold":"bg-bg-input text-text-muted hover:text-text"),children:_},m))})]}),C&&C.length>0&&M&&r("div",{className:"flex items-start gap-2 flex-wrap",children:[a("span",{className:"text-text-muted text-xs font-medium py-1",children:"Prompt references"}),a("div",{className:"flex items-center gap-1.5 flex-wrap min-w-0",children:C.map((m)=>r("button",{type:"button",onClick:()=>M(m.token),className:"flex items-center gap-1.5 max-w-full px-2 py-1 text-xs border border-border rounded bg-bg-input text-text hover:border-accent",title:`Insert ${m.token} at the prompt cursor`,children:[a("span",{className:"text-text-dim truncate",children:m.label}),a("code",{className:"text-accent flex-shrink-0",children:m.token})]},m.token))})]}),t.length>0&&a("div",{className:"flex gap-2 overflow-x-auto pb-1",children:t.map((m,_)=>{let v=od(m.value,e),E=x==="identity"?_===0?"Primary identity":`Identity angle ${_+1}`:`Reference ${_+1}`;return r("div",{className:"flex items-center gap-2 border border-border rounded p-1.5 bg-bg",style:{minWidth:180,maxWidth:240},children:[v?a("img",{src:v,alt:"",style:{width:44,height:44,objectFit:"cover",borderRadius:4,flexShrink:0}}):a("div",{style:{width:44,height:44,borderRadius:4,background:"var(--apteva-bg-input, #222)",flexShrink:0},className:"flex items-center justify-center text-text-dim text-xs",children:"ref"}),r("div",{className:"min-w-0 flex-1",children:[a("div",{className:"text-text-dim",style:{fontSize:10},children:E}),a("div",{className:"text-xs text-text truncate",title:m.label,children:m.label||"(set)"})]}),a("button",{onClick:()=>i(_),"aria-label":`Remove ${E.toLowerCase()}`,className:"text-text-muted hover:text-text text-xs px-1.5 py-0.5 border border-border rounded",title:"Remove reference",children:"x"})]},`${m.value}-${_}`)})}),r("div",{className:"flex items-center justify-between gap-3 flex-wrap",children:[r("span",{className:"text-text-muted text-xs font-medium",children:[c||"Reference images",r("span",{className:"text-text-dim",children:[" · ",t.length,"/",o]})]}),r("div",{className:"flex items-center gap-2",children:[t.length>0&&a("button",{onClick:d,className:"text-text-muted hover:text-text text-xs px-2 py-1 border border-border rounded",children:"Clear"}),a("button",{disabled:h,onClick:()=>L.current?.click(),className:"text-xs px-2 py-1 border border-border rounded text-text hover:border-accent disabled:opacity-50",children:"Upload"})]}),a("input",{ref:L,type:"file",accept:"image/*",multiple:!0,onChange:(m)=>{Array.from(m.target.files||[]).slice(0,Math.max(0,o-t.length)).forEach(y),m.target.value=""},style:{display:"none"}})]}),r("div",{className:"flex items-end gap-2",children:[r("label",{className:"flex-1 min-w-0 text-text-muted text-xs",children:["Image URL",a("input",{type:"text",value:D,disabled:h,onChange:(m)=>A(m.target.value),onKeyDown:(m)=>{if(m.key==="Enter")B()},placeholder:h?"reference limit reached":"https://...",className:"block w-full mt-1 bg-bg-input border border-border rounded px-2 py-1.5 text-sm disabled:opacity-50"})]}),a("button",{onClick:B,disabled:h||!D.trim(),className:"px-3 py-1.5 text-sm border border-border rounded text-text hover:border-accent disabled:opacity-50",children:"Add"})]})]})}function Ws({model:e,setModel:t,size:o,setSize:s,imageResolution:i,setImageResolution:d,quality:n,setQuality:c,format:x,setFormat:b,liveModels:C,liveProvider:M,selectedProvider:D,currentModel:A,aspect:L,setAspect:h}){let y=C&&C.length>0,I=A?.pixel_sizes&&A.pixel_sizes.length>0?A.pixel_sizes:y?[]:nr[e]||["1024x1024"],B=!y||!A?.aspect_ratios?.length||!!A?.pixel_sizes?.length,m=!!A?.aspect_ratios?.length,_=!!A?.resolutions?.length,v=!y||D==="openai-api"||D==="openai-codex",E=!y||D==="openai-api"||D==="openai-codex"||D==="venice-ai";return r(K,{children:[r("div",{children:[r("label",{className:"text-text-muted text-xs block",children:["Model",y&&r("span",{className:"text-text-dim ml-1",style:{fontSize:10},children:["· ",M," (",C.length,")"]})]}),a("select",{value:e,onChange:(S)=>t(S.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:y?C.map((S)=>a("option",{value:S.id,children:vs(S)},S.id)):Ls.map((S)=>a("option",{value:S,children:xs[S]},S))})]}),B&&(I.length>0?r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Size"}),a("select",{value:o,onChange:(S)=>s(S.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:I.map((S)=>a("option",{value:S,children:S},S))})]}):a(Ue,{label:"Size",value:o,onChange:s,placeholder:"720x1280"})),m&&a(Lr,{aspects:A?.aspect_ratios,value:L,onChange:h}),_&&a(vr,{resolutions:A?.resolutions,value:i,onChange:d}),v&&e!=="dall-e-2"&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Quality"}),a("select",{value:n,onChange:(S)=>c(S.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:(pr(e)?fr:cr).map((S)=>a("option",{value:S,children:S},S))})]}),E&&r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Format"}),r("select",{value:x,onChange:(S)=>b(S.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:[a("option",{value:"png",children:"PNG"}),a("option",{value:"jpeg",children:"JPEG"}),a("option",{value:"webp",children:"WebP"})]})]})]})}function _a({model:e,setModel:t,liveModels:o,liveProvider:s,label:i="Model"}){let d=o||[];if(d.length===0)return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:i}),a("div",{className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text-dim",style:{minWidth:200},children:s?`loading ${s}…`:"no provider bound"})]});return r("div",{children:[r("label",{className:"text-text-muted text-xs block",children:[i,r("span",{className:"text-text-dim ml-1",style:{fontSize:10},children:["· ",s," (",d.length,")"]})]}),a("select",{value:e,onChange:(n)=>t(n.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",style:{maxWidth:280},children:d.map((n)=>{let c=n.model_type==="image-to-video"?" · img→vid":"",x=ee(n.price_usd||0),b=[c,x?` ${x}`:""].filter(Boolean).join("");return r("option",{value:n.id,children:[n.label||n.id,b]},n.id)})})]})}function $s({voice:e,provider:t,voices:o,onChange:s,canCreate:i,onCreate:d}){let n=Dt(),c=new Map;for(let x of o){let b=x.provider||ge(x.id)||t,C=c.get(b)||[];C.push(x),c.set(b,C)}return r("div",{className:"ms-voice-picker",children:[a("div",{className:"ms-voice-picker-header",children:r("div",{className:"flex items-center gap-2 min-w-0",children:[a("label",{className:"text-text-muted text-xs font-semibold",htmlFor:n,children:"Voice"}),t&&a("span",{className:"ms-provider-label",children:da(t)})]})}),r("div",{className:"ms-voice-picker-row",children:[r("select",{id:n,value:o.some((x)=>x.id===e)?e:"",onChange:(x)=>s(x.target.value),className:"bg-bg-input border border-border rounded px-3 py-2 text-sm",children:[a("option",{value:"",children:o.length>0?"Select a voice":`No ${da(t)} voices available`}),Array.from(c.entries()).map(([x,b])=>a("optgroup",{label:da(x),children:b.map((C)=>{let M=[C.language,C.gender].filter(Boolean).join(" · ");return r("option",{value:C.id,children:[C.name||C.id,M?` · ${M}`:""]},C.id)})},x))]}),i&&r("button",{type:"button",onClick:d,className:"inline-flex items-center gap-2 px-3 py-2 border border-border rounded text-accent text-xs font-semibold hover:border-accent",children:[a(Qe,{size:14}),"New custom voice"]})]})]})}function Ks({voice:e,setVoice:t,voices:o}){return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Voice"}),a("select",{value:e,onChange:(s)=>t(s.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",style:{maxWidth:260},children:o.map((s)=>r("option",{value:s.id,children:[s.name||s.id,s.language?` · ${s.language}`:"",s.gender?` · ${s.gender}`:""]},s.id))})]})}function Xs({durations:e,value:t,onChange:o}){if(!e||e.length===0)return a(Ea,{label:"Duration (s)",value:t,onChange:o,min:1,max:60});return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Duration"}),a("select",{value:`${t}s`,onChange:(s)=>{let i=parseInt(s.target.value.replace(/[^\d]/g,""),10);if(!isNaN(i))o(i)},className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:e.map((s)=>a("option",{value:s,children:s},s))})]})}function Lr({aspects:e,value:t,onChange:o,disabledHint:s}){if(s)return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Aspect"}),a("div",{className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm text-text-dim",style:{minWidth:160},title:s,children:s})]});if(!e||e.length===0)return a(Ue,{label:"Aspect",value:t,onChange:o});return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Aspect"}),a("select",{value:t,onChange:(i)=>o(i.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:e.map((i)=>a("option",{value:i,children:i},i))})]})}function vr({resolutions:e,value:t,onChange:o}){if(!e||e.length===0)return a(Ue,{label:"Resolution",value:t,onChange:o});return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Resolution"}),a("select",{value:t,onChange:(s)=>o(s.target.value),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",children:e.map((s)=>a("option",{value:s,children:s},s))})]})}function Ea({label:e,value:t,onChange:o,min:s,max:i,step:d}){return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:e}),a("input",{type:"number",value:t,min:s,max:i,step:d,onChange:(n)=>o(Number(n.target.value)||0),className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",style:{width:96}})]})}function Ue({label:e,value:t,onChange:o,placeholder:s}){return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:e}),a("input",{type:"text",value:t,onChange:(i)=>o(i.target.value),placeholder:s,className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",style:{width:140}})]})}function js({value:e,onChange:t,placeholder:o,suggestions:s}){return r("div",{children:[a("label",{className:"text-text-muted text-xs block",children:"Output folder"}),a("input",{type:"text",value:e,onChange:(i)=>t(i.target.value),placeholder:o,list:"media-storage-folder-suggestions",className:"bg-bg-input border border-border rounded px-2 py-1.5 text-sm",title:"Storage folder for generated output. Leave empty for the default."}),a("datalist",{id:"media-storage-folder-suggestions",children:s.map((i)=>a("option",{value:i},i))})]})}function Js(e){if(e==="image")return"/.generated/images/";if(e==="video")return"/.generated/videos/";if(e==="music")return"/.generated/music/";if(e==="avatar")return"/.generated/avatars/";return"/.generated/audio/"}function Ft(e){if(e==="music")return"Music";if(e==="audio_sfx")return"Sound effect";if(e==="audio_tts")return"Voiceover";if(e==="avatar")return"Avatar video";return"Video"}function Ua(e){return e.thumbnail_b64?`data:image/jpeg;base64,${e.thumbnail_b64}`:void 0}function Zs(e){let t=new Set;for(let o of e||[]){let s=Qs(o.folder||"");if(s&&!Ys(s))t.add(s)}return Array.from(t).sort().slice(0,40)}function Qs(e){let t=String(e||"").trim();if(!t)return"";let o=t.startsWith("/")?t:`/${t}`;return o.endsWith("/")?o:`${o}/`}function Ys(e){return e.split("/").some((t)=>t.startsWith("."))}var At="media-studio:player-play";function la({src:e,mediaType:t,label:o,durationSeconds:s=0,poster:i,variant:d="card"}){let n=Dt(),c=X(null),x=X(null),[b,C]=p(!1),[M,D]=p(!1),[A,L]=p(0),[h,y]=p(s>0?s:0);N(()=>{let S=(le)=>{if(le.detail!==n)c.current?.pause()};return window.addEventListener(At,S),()=>window.removeEventListener(At,S)},[n]),N(()=>{C(!1),L(0),y(s>0?s:0)},[e,s]);let I=()=>{window.dispatchEvent(new CustomEvent(At,{detail:n}))},B=()=>{let S=c.current;if(!S)return;if(S.paused)I(),S.play().catch(()=>C(!1));else S.pause()},m=()=>{let S=c.current;if(!S)return;S.muted=!S.muted,D(S.muted)},_=()=>{let S=x.current;if(S?.requestFullscreen){S.requestFullscreen();return}c.current?.webkitEnterFullscreen?.()},v=()=>{let S=c.current?.duration||0;if(Number.isFinite(S)&&S>0)y(S)},E=r("div",{className:"ms-player-controls",children:[a("button",{type:"button",className:"ms-player-button",onClick:B,"aria-label":b?`Pause ${o}`:`Play ${o}`,title:b?"Pause":"Play",children:b?a(Ze,{size:16,strokeWidth:1.8}):a(Ne,{size:16,strokeWidth:1.8,fill:"currentColor"})}),a("input",{type:"range",className:"ms-player-range",min:0,max:Math.max(h,.01),step:.01,value:Math.min(A,Math.max(h,.01)),onChange:(S)=>{let le=Number(S.currentTarget.value);if(c.current)c.current.currentTime=le;L(le)},"aria-label":`Seek ${o}`}),r("span",{className:"ms-player-time",children:[bt(A)," / ",bt(h)]}),a("button",{type:"button",className:"ms-player-button",onClick:m,"aria-label":M?`Unmute ${o}`:`Mute ${o}`,title:M?"Unmute":"Mute",children:M?a(aa,{size:16,strokeWidth:1.8}):a(ea,{size:16,strokeWidth:1.8})}),t==="video"&&a("button",{type:"button",className:"ms-player-button",onClick:_,"aria-label":`View ${o} fullscreen`,title:"Fullscreen",children:a(Je,{size:16,strokeWidth:1.8})})]});if(t==="audio")return r("div",{className:`ms-audio-player ms-player-${d}`,children:[a("div",{className:"ms-audio-mark","aria-hidden":"true",children:a(je,{size:22,strokeWidth:1.7})}),r("div",{className:"ms-audio-content",children:[a("div",{className:"ms-audio-kicker",children:o}),a("audio",{ref:(S)=>{c.current=S},src:e,preload:"metadata",onLoadedMetadata:v,onDurationChange:v,onTimeUpdate:()=>L(c.current?.currentTime||0),onPlay:()=>{I(),C(!0)},onPause:()=>C(!1),onEnded:()=>C(!1),onVolumeChange:()=>D(Boolean(c.current?.muted))}),E]})]});return r("div",{ref:x,className:`ms-video-player ms-player-${d}`,children:[a("video",{ref:(S)=>{c.current=S},src:e,poster:i,preload:"metadata",playsInline:!0,onClick:B,onLoadedMetadata:v,onDurationChange:v,onTimeUpdate:()=>L(c.current?.currentTime||0),onPlay:()=>{I(),C(!0)},onPause:()=>C(!1),onEnded:()=>C(!1),onVolumeChange:()=>D(Boolean(c.current?.muted))}),!b&&a("button",{type:"button",className:"ms-video-play-overlay",onClick:B,"aria-label":`Play ${o}`,title:"Play",children:a(Ne,{size:20,strokeWidth:1.8,fill:"currentColor"})}),E]})}function ed({kind:e,items:t,onSelect:o,onOpenLightbox:s,onGenerateDraft:i,generating:d,generatingPrompt:n,generatingModel:c,generatingCostUSD:x,pendingJobs:b,generatingDraftId:C,selectedId:M}){if(e==="image")return r("div",{style:{display:"grid",gridTemplateColumns:"repeat(auto-fill, minmax(min(280px, 100%), 1fr))",gap:8,padding:8,alignItems:"start",alignContent:"start"},children:[d&&a(Na,{prompt:n,model:c,costUSD:x,kind:"image"}),t.map((L)=>{let h=Rt(L),y=L.status==="draft";return r("div",{className:"ms-image-card border rounded overflow-hidden hover:border-accent transition-colors "+(M===L.id?"border-accent ms-card-selected":"border-border"),children:[y?a(ir,{generation:L,busy:C===L.id,onGenerate:i}):h?a("button",{onClick:()=>s(L),className:"ms-tile-media bg-bg-input",title:"Open full size","aria-label":`Open ${L.prompt||"image"} full size`,children:a("img",{src:h,alt:"",loading:"lazy"})}):r("div",{className:`ms-tile-media ms-tile-empty bg-bg-input ${L.status==="failed"?"ms-tile-failed":"text-text-muted"}`,children:[a(dd,{failed:L.status==="failed"}),a("span",{children:L.status==="failed"?"Generation failed":"No preview"})]}),a("button",{onClick:()=>o(L),className:"block w-full text-left",title:"Show details","aria-pressed":M===L.id,children:a(ur,{g:L})})]},L.id)})]});let D=e==="video"||e==="avatar",A=Ft(e);return r("div",{className:`ms-gallery-grid ${D?"ms-gallery-video":"ms-gallery-audio"}`,children:[d&&a(Na,{prompt:n,model:c,costUSD:x,kind:e}),(e==="video"||e==="avatar"||e==="music")&&b.map((L)=>a(Na,{prompt:L.prompt,model:L.model?`#${L.id} · ${L.model}`:`#${L.id}`,costUSD:L.cost_usd||0,kind:e,status:L.status,estimatedSeconds:L.estimated_duration_seconds||0,startedAt:wt(L.created_at)},`job-${L.id}`)),(()=>{let L=new Set(b.map((h)=>h.generation_id||0).filter((h)=>h>0));return t.map((h)=>{let y=h.storage_urls?.[0]||h.local_cache_url||h.upstream_urls?.[0]||"",I=(e==="video"||e==="avatar"||e==="music")&&(h.status==="queued"||h.status==="generating")&&!y;if(I&&L.has(h.id))return null;if(I)return a(Na,{prompt:h.prompt,model:h.model?`#${h.id} · ${h.model}`:`#${h.id}`,costUSD:h.cost_usd||0,kind:e,status:h.status,startedAt:wt(h.created_at)},h.id);let B=h.status==="draft";return r("div",{className:M===h.id?"ms-media-card ms-card-selected":"ms-media-card",children:[B?a(ir,{generation:h,busy:C===h.id,onGenerate:i}):y?a(la,{src:y,mediaType:D?"video":"audio",label:A,durationSeconds:h.duration_ms>0?h.duration_ms/1e3:0,poster:Ua(h)}):a("div",{className:"bg-bg-input py-6 text-center text-text-muted text-xs",children:"no source"}),a("button",{onClick:()=>o(h),className:"block w-full text-left",title:"Show details","aria-pressed":M===h.id,children:a(ur,{g:h})})]},h.id)})})()]})}function ir({generation:e,busy:t,onGenerate:o}){let s=ee(e.cost_usd);return r("div",{className:"bg-bg-input flex flex-col items-center justify-center text-center px-4 py-8",style:{minHeight:160},children:[a("div",{className:"text-xs uppercase text-text-dim",children:"Draft"}),a("div",{className:"mt-2 text-sm text-text",style:{maxWidth:280},children:e.prompt.length>90?e.prompt.slice(0,87)+"…":e.prompt}),s&&r("div",{className:"mt-2 text-accent",style:{fontSize:10},children:["est. ",s]}),a("button",{type:"button",disabled:t,onClick:(i)=>{i.stopPropagation(),o(e)},className:"mt-4 px-3 py-1.5 text-xs bg-accent text-bg rounded font-bold disabled:opacity-50",children:t?"Generating…":"Generate"})]})}function Na({prompt:e,model:t,costUSD:o=0,kind:s="image",status:i="",estimatedSeconds:d=0,startedAt:n=0}){let c=ee(o),[x]=p(()=>Date.now()),b=n>0&&n<=x+5e3&&x-n<864e5?Math.min(n,x):x,[C,M]=p(()=>Date.now());N(()=>{let I=setInterval(()=>M(Date.now()),1e3);return()=>clearInterval(I)},[]);let D=Math.max(0,Math.floor((C-b)/1e3)),A=i==="queued"||i==="pending",L=A?"Queued":s==="image"?"Generating":"Rendering",h=d>0&&!A?Math.min(.95,D/d):0,y=s==="image"?"ms-gen-stage-square":s==="video"||s==="avatar"?"ms-gen-stage-wide":"ms-gen-stage-short";return r("div",{className:"ms-gen-card rounded overflow-hidden",role:"status","aria-live":"polite","aria-label":`${L}: ${e}`,children:[r("div",{className:`ms-gen-stage ${y}`,children:[r("div",{className:"ms-gen-center",children:[r("div",{className:"ms-gen-dots","aria-hidden":"true",children:[a("span",{}),a("span",{}),a("span",{})]}),r("div",{className:"ms-gen-label",children:[L,a("span",{className:"ms-gen-time",children:ad(D)})]})]}),h>0&&a("div",{className:"ms-gen-progress","aria-hidden":"true",children:a("div",{className:"ms-gen-progress-fill",style:{width:`${Math.round(h*100)}%`}})})]}),r("div",{className:"ms-gen-meta",children:[e&&a("div",{className:"ms-gen-prompt",title:e,children:e}),r("div",{className:"ms-gen-facts",children:[t&&a("span",{className:"truncate",children:t}),c&&r("span",{className:"ms-gen-cost",children:["est. ",c]})]})]})]})}function ad(e){if(e<60)return`${e}s`;let t=Math.floor(e/60),o=e%60;return`${t}:${String(o).padStart(2,"0")}`}function ur({g:e}){let t=ee(e.cost_usd),o=e.status&&e.status!=="ready"?e.status:"";return r("div",{className:"ms-card-meta p-2",children:[r("div",{className:"text-text text-xs truncate flex items-center gap-1.5",children:[o&&a("span",{className:"text-[10px] px-1.5 py-0.5 rounded bg-border text-text-muted uppercase",children:o}),a("span",{className:"truncate",children:e.prompt})]}),r("div",{className:"ms-card-facts text-text-dim mt-1",style:{fontSize:10},children:[r("span",{className:"truncate",title:`${e.provider} · ${e.model||e.size||"—"}`,children:[e.provider," · ",e.model||e.size||"—"]}),r("span",{className:"flex items-center gap-1.5 whitespace-nowrap",children:[a("span",{children:new Date(e.created_at).toLocaleString()}),t&&r("span",{className:"text-accent",children:["· ",t]})]})]})]})}function td({onEditMusic:e,selected:t,onClose:o,deleting:s,onDelete:i,onUseAsReference:d}){let n=t.storage_urls?.[0]||t.local_cache_url||t.upstream_urls?.[0]||"",c=Ft(t.kind);return r("aside",{className:"ms-media-detail flex-shrink-0 border-border bg-bg-card flex flex-col",children:[r("header",{className:"ms-detail-header border-b border-border",children:[r("div",{className:"flex items-start gap-3",children:[a("h3",{className:"ms-detail-title text-text font-medium",title:t.prompt,children:t.prompt||"Untitled generation"}),a("button",{onClick:o,"aria-label":"Close details",title:"Close details",className:"ms-detail-close text-text-muted hover:text-text",children:a(hr,{})})]}),r("div",{className:"flex flex-wrap items-center gap-2",children:[e&&a("button",{type:"button",className:"text-sm text-accent",onClick:e,children:"Edit track"}),d&&a("button",{onClick:d,className:"text-xs px-2.5 py-1.5 border border-border rounded text-accent hover:border-accent",title:"Use this image as the reference for an edit",children:"Use as reference"}),r("button",{onClick:i,disabled:s,className:"ms-btn-danger ms-btn-icon text-xs px-2.5 py-1.5 rounded",title:"Delete this generation and its linked Storage files",children:[a(Mt,{size:13}),s?"Deleting…":"Delete"]})]})]}),r("div",{className:"flex-1 overflow-auto",children:[n&&t.kind==="image"&&a("img",{src:n,alt:"",className:"w-full"}),n&&(t.kind==="video"||t.kind==="avatar")&&a(la,{src:n,mediaType:"video",label:c,durationSeconds:t.duration_ms>0?t.duration_ms/1e3:0,poster:Ua(t),variant:"detail"}),n&&(t.kind==="audio_tts"||t.kind==="audio_sfx"||t.kind==="music")&&a(la,{src:n,mediaType:"audio",label:c,durationSeconds:t.duration_ms>0?t.duration_ms/1e3:0,variant:"detail"}),r("dl",{className:"px-4 py-3 text-xs flex flex-col gap-2",children:[t.prompt&&a(oe,{label:"Prompt",value:t.prompt,wrap:!0}),a(oe,{label:"Kind",value:t.kind}),t.status&&a(oe,{label:"Status",value:t.status}),a(oe,{label:"Provider",value:t.provider}),a(oe,{label:"Model",value:t.model||"—"}),t.size&&a(oe,{label:"Size",value:t.size}),t.duration_ms>0&&a(oe,{label:"Duration",value:`${(t.duration_ms/1e3).toFixed(1)}s`}),a(oe,{label:"Count",value:String(t.count)}),ee(t.cost_usd)&&a(oe,{label:"Cost",value:ee(t.cost_usd)}),a(oe,{label:"Created",value:new Date(t.created_at).toLocaleString()}),t.revised_prompt&&a(oe,{label:"Revised",value:t.revised_prompt,wrap:!0}),t.storage_ids.length>0&&a(oe,{label:"Storage IDs",value:t.storage_ids.map((x)=>`#${x}`).join(", ")})]}),t.request_json&&r("details",{className:"ms-detail-request mx-4 mb-3 border border-border rounded",children:[a("summary",{className:"text-xs text-text-muted",children:"Request details"}),a("pre",{className:"text-text",children:sd(t.request_json)})]}),t.storage_urls&&t.storage_urls.length>0&&a("div",{className:"px-4 pb-3 flex flex-col gap-1",children:t.storage_urls.map((x,b)=>r("a",{href:x,target:"_blank",rel:"noopener",className:"text-accent text-xs hover:underline",children:["Open #",t.storage_ids[b]," →"]},b))})]})]})}function od(e,t){let o=e.trim();if(!o)return"";if(o.startsWith("storage:")){let s=o.slice(8);return Wo(s,t)}if(o.startsWith("http://")||o.startsWith("https://")||o.startsWith("data:"))return o;return`data:image/png;base64,${o}`}function rd({item:e,onClose:t,onUseAsReference:o}){let s=e.storage_urls?.[0]||e.local_cache_url||e.upstream_urls?.[0]||Rt(e),i=Ft(e.kind),d=X(null);N(()=>{let L=document.activeElement instanceof HTMLElement?document.activeElement:null,h=(y)=>{if(y.key==="Escape")t()};return window.addEventListener("keydown",h),d.current?.focus(),()=>{window.removeEventListener("keydown",h),L?.focus()}},[t]);let n=e.prompt||"",c=n.length>220||n.includes(`
`),[x,b]=p(!1),[C,M]=p(!1),D=async()=>{try{await navigator.clipboard.writeText(n),M(!0),setTimeout(()=>M(!1),1500)}catch{}},A=ee(e.cost_usd);return r("div",{ref:d,role:"dialog","aria-modal":"true","aria-label":`${e.kind} preview`,tabIndex:-1,onClick:t,className:"ms-lightbox",children:[a("button",{type:"button",className:"ms-lightbox-close",onClick:t,"aria-label":"Close preview",title:"Close (Esc)",children:a(hr,{})}),r("div",{className:"ms-lightbox-media",children:[s&&e.kind==="image"&&a("img",{src:s,alt:"",onClick:(L)=>L.stopPropagation()}),s&&(e.kind==="video"||e.kind==="avatar")&&a("div",{onClick:(L)=>L.stopPropagation(),children:a(la,{src:s,mediaType:"video",label:i,durationSeconds:e.duration_ms>0?e.duration_ms/1e3:0,poster:Ua(e),variant:"lightbox"})}),s&&(e.kind==="audio_tts"||e.kind==="audio_sfx"||e.kind==="music")&&a("div",{onClick:(L)=>L.stopPropagation(),children:a(la,{src:s,mediaType:"audio",label:i,durationSeconds:e.duration_ms>0?e.duration_ms/1e3:0,variant:"lightbox"})})]}),r("div",{className:"ms-lightbox-info",onClick:(L)=>L.stopPropagation(),children:[n&&a("div",{className:`ms-lightbox-prompt ${x?"is-open":""}`,title:x?void 0:n,children:n}),r("div",{className:"ms-lightbox-bar",children:[r("div",{className:"ms-lightbox-meta",children:[r("span",{className:"truncate",children:[e.provider," · ",e.model||e.size||"—"]}),a("span",{children:new Date(e.created_at).toLocaleString()}),A&&a("span",{className:"text-accent",children:A})]}),r("div",{className:"ms-lightbox-actions",children:[c&&a("button",{type:"button",onClick:()=>b((L)=>!L),"aria-expanded":x,children:x?"Show less":"Show full prompt"}),n&&a("button",{type:"button",onClick:D,children:C?"Copied":"Copy prompt"}),o&&a("button",{type:"button",onClick:o,children:"Use as reference"}),s&&a("a",{href:s,target:"_blank",rel:"noopener",children:"Open original"})]})]})]})]})}function oe({label:e,value:t,wrap:o}){return r("div",{className:"flex gap-2",children:[a("span",{className:"text-text-dim flex-shrink-0",style:{width:80},children:e}),a("span",{className:"flex-1 min-w-0 text-text "+(o?"break-words":"break-all"),style:o?{whiteSpace:"pre-wrap",lineHeight:1.5}:void 0,title:o?void 0:t,children:t})]})}function sd(e){try{return JSON.stringify(JSON.parse(e),null,2)}catch{return e}}function Mt({size:e=14}){return r("svg",{width:e,height:e,viewBox:"0 0 24 24",fill:"none",stroke:"currentColor",strokeWidth:"2",strokeLinecap:"round",strokeLinejoin:"round","aria-hidden":"true",children:[a("path",{d:"M3 6h18"}),a("path",{d:"M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"}),a("path",{d:"M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"}),a("path",{d:"M10 11v6M14 11v6"})]})}function hr(){return a("svg",{width:"16",height:"16",viewBox:"0 0 24 24",fill:"none",stroke:"currentColor",strokeWidth:"2",strokeLinecap:"round","aria-hidden":"true",children:a("path",{d:"M18 6 6 18M6 6l12 12"})})}function dd({failed:e}){return e?r("svg",{width:"22",height:"22",viewBox:"0 0 24 24",fill:"none",stroke:"currentColor",strokeWidth:"1.8",strokeLinecap:"round","aria-hidden":"true",children:[a("circle",{cx:"12",cy:"12",r:"9"}),a("path",{d:"M12 7.5v5.5M12 16.5h.01"})]}):r("svg",{width:"22",height:"22",viewBox:"0 0 24 24",fill:"none",stroke:"currentColor",strokeWidth:"1.8",strokeLinecap:"round",strokeLinejoin:"round","aria-hidden":"true",children:[a("rect",{x:"3",y:"3",width:"18",height:"18",rx:"2"}),a("circle",{cx:"9",cy:"9",r:"2"}),a("path",{d:"m21 15-3.1-3.1a2 2 0 0 0-2.8 0L6 21"})]})}var ld={image:"image",video:"video",audio_tts:"voiceover",audio_sfx:"sound effect",music:"track",avatar:"avatar video"};function id({generation:e,busy:t,error:o,onCancel:s,onConfirm:i}){let d=X(null),n=X(null),c=X(s);c.current=s,N(()=>{let D=document.activeElement instanceof HTMLElement?document.activeElement:null;n.current?.focus();let A=(L)=>{if(L.key==="Escape"){L.preventDefault(),L.stopImmediatePropagation(),c.current();return}if(L.key!=="Tab"||!d.current)return;let h=Array.from(d.current.querySelectorAll("button:not([disabled])"));if(h.length===0)return;let y=h[0],I=h[h.length-1];if(L.shiftKey&&document.activeElement===y)L.preventDefault(),I.focus();else if(!L.shiftKey&&document.activeElement===I)L.preventDefault(),y.focus()};return window.addEventListener("keydown",A,!0),()=>{window.removeEventListener("keydown",A,!0),D?.focus()}},[]);let x=ld[e.kind]||"generation",b=e.storage_ids||[],C=e.kind==="image"?Rt(e):Ua(e)||"",M=e.created_at?new Date(e.created_at).toLocaleString():"";return a("div",{className:"ms-confirm-backdrop",onMouseDown:()=>c.current(),children:r("div",{ref:d,role:"alertdialog","aria-modal":"true","aria-labelledby":"ms-confirm-title","aria-describedby":"ms-confirm-desc",className:"ms-confirm-dialog rounded",onMouseDown:(D)=>D.stopPropagation(),children:[r("div",{className:"ms-confirm-body",children:[a("div",{className:"ms-confirm-icon","aria-hidden":"true",children:a(Mt,{size:18})}),r("div",{className:"min-w-0 flex-1",children:[r("h2",{id:"ms-confirm-title",className:"text-base font-semibold text-text",children:["Delete this ",x,"?"]}),r("div",{className:"ms-confirm-item border border-border rounded bg-bg-input",children:[C?a("img",{src:C,alt:"",className:"ms-confirm-thumb"}):a("span",{className:"ms-confirm-thumb ms-confirm-thumb-icon text-text-muted",children:a(mr,{kind:e.kind})}),r("div",{className:"min-w-0",children:[a("p",{className:"ms-confirm-prompt text-sm text-text",children:e.prompt||"Untitled generation"}),a("p",{className:"text-xs text-text-dim truncate",children:[e.model,M].filter(Boolean).join(" · ")})]})]}),r("p",{id:"ms-confirm-desc",className:"text-sm text-text-muted",style:{lineHeight:1.5},children:[b.length>0?r(K,{children:["The generation and its ",b.length===1?"Storage file":`${b.length} Storage files`," ",a("span",{className:"text-text",children:b.map((D)=>`#${D}`).join(", ")})," will be permanently deleted."]}):a(K,{children:"The generation record will be permanently deleted."})," ","This can't be undone."]}),o&&r("p",{className:"ms-confirm-error text-sm rounded",role:"alert",children:["Couldn't delete: ",o]})]})]}),r("div",{className:"ms-confirm-actions border-t border-border",children:[a("button",{ref:n,onClick:s,disabled:t,className:"px-4 py-2 text-sm border border-border rounded text-text hover:border-accent disabled:opacity-50",children:"Cancel"}),r("button",{onClick:i,disabled:t,className:"ms-btn-danger-solid ms-btn-icon px-4 py-2 text-sm rounded font-semibold",children:[t?a("span",{className:"ms-confirm-spinner","aria-hidden":"true"}):a(Mt,{size:14}),t?"Deleting…":o?"Try again":"Delete"]})]})]})})}export{ws as default};

//# debugId=DC63E8A77B5F5C1B64756E2164756E21
