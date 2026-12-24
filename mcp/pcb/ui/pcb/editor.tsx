import { useEffect, useRef, useState } from "react";
import { mm, post, request, type Definition, type LibraryPart, type Operation, type Revision, type TemplateItem } from "./types";
import { Field, Label, Row, Section, uniqueUIID } from "./parts";

type Ops=(operations:Operation[],label:string)=>void;
const nm=(value:string)=>Math.round(Number(value)*1e6);
/** IDs allow letters, digits and _ . : - after a leading letter or digit. */
const slug=(name:string)=>name.toLowerCase().replace(/[^a-z0-9]+/g,"-").replace(/^-+|-+$/g,"")||"net";

export function EditPanel({definition:d,projectId,selected,onSelect,onOps,onError,disabled}:{definition:Definition;projectId:string;selected:string;onSelect:(id:string)=>void;onOps:Ops;onError:(message:string)=>void;disabled:boolean}){
  const component=selected.startsWith("component:")?d.components.find(c=>c.id===selected.slice(10)):undefined;
  return <>
    {component&&<PartEditor key={component.id} definition={d} component={component} onOps={onOps} onSelect={onSelect} disabled={disabled}/>}
    <AddPart definition={d} projectId={projectId} onOps={onOps} onSelect={onSelect} onError={onError} disabled={disabled}/>
    <Section title={`Parts (${d.components.length})`}><div className="list">{d.components.map(c=><button key={c.id} data-active={selected===`component:${c.id}`} onClick={()=>onSelect(`component:${c.id}`)}><b>{c.designator}</b><span>{c.value||c.name}</span></button>)}{!d.components.length&&<p className="muted">Search the library above to place the first part.</p>}</div></Section>
    <Nets definition={d} onOps={onOps} disabled={disabled}/>
    <Pours definition={d} onOps={onOps} selected={selected} onSelect={onSelect} disabled={disabled}/>
    <BoardSize definition={d} onOps={onOps} disabled={disabled}/>
  </>;
}

function PartEditor({definition:d,component:c,onOps,onSelect,disabled}:{definition:Definition;component:Definition["components"][number];onOps:Ops;onSelect:(id:string)=>void;disabled:boolean}){
  const replace=(change:Partial<typeof c>,label:string)=>onOps([{type:"component.replace",component:{...c,...change}}],label);
  const place=(change:Partial<typeof c.position>,label:string)=>onOps([{type:"placement.set",component_id:c.id,position:{...c.position,...change}}],label);
  const netOf=(pin:string)=>d.nets.find(n=>n.nodes?.some(v=>v.component_id===c.id&&v.pin_id===pin))?.id||"";
  function connect(pin:string,name:string,next:string){const node={component_id:c.id,pin_id:pin},old=netOf(pin),ops:Operation[]=[];if(old)ops.push({type:"net.disconnect",net_id:old,node});if(next)ops.push({type:"net.connect",net_id:next,node});if(ops.length)onOps(ops,next?`Connect ${c.designator} ${name} to ${d.nets.find(n=>n.id===next)?.name||next}`:`Disconnect ${c.designator} ${name}`)}
  return <Section title={`${c.designator} · ${c.name}`}>
    <div className="field-grid">
      <Field label="Designator" value={c.designator} disabled={disabled} onCommit={v=>v&&replace({designator:v},`Rename ${c.designator} to ${v}`)}/>
      <Field label="Value" value={c.value||""} disabled={disabled} onCommit={v=>replace({value:v},`Set ${c.designator} value to ${v||"empty"}`)}/>
      <Field label="X (mm)" numeric value={String(mm(c.position.x_nm))} disabled={disabled} onCommit={v=>place({x_nm:nm(v)},`Move ${c.designator}`)}/>
      <Field label="Y (mm)" numeric value={String(mm(c.position.y_nm))} disabled={disabled} onCommit={v=>place({y_nm:nm(v)},`Move ${c.designator}`)}/>
      <Field label="Rotation (°)" numeric value={String(c.position.rotation_udeg/1e6)} disabled={disabled} onCommit={v=>place({rotation_udeg:((nm(v)%360000000)+360000000)%360000000},`Rotate ${c.designator}`)}/>
      <label className="field"><span>Side</span><select value={c.position.side||"front"} disabled={disabled} onChange={e=>place({side:e.target.value},`Move ${c.designator} to the ${e.target.value}`)}><option value="front">Top</option><option value="back">Bottom</option></select></label>
    </div>
    <Field label="Manufacturer part number" value={c.mpn||""} disabled={disabled} onCommit={v=>replace({mpn:v},`Set ${c.designator} part number`)}/>
    {!!c.pins?.length&&<><Label>Pins</Label><div className="pins">{c.pins.map(p=>{const name=p.name||p.number||p.id;return <label key={p.id}><span><b>{p.number||p.id}</b> {name}</span><select aria-label={`Net for ${c.designator} ${name}`} disabled={disabled} value={netOf(p.id)} onChange={e=>connect(p.id,name,e.target.value)}><option value="">Not connected</option>{d.nets.map(n=><option key={n.id} value={n.id}>{n.name||n.id}</option>)}</select></label>})}</div></>}
    <button className="wide danger" disabled={disabled} onClick={()=>{onOps([{type:"component.remove",component_id:c.id}],`Remove ${c.designator}`);onSelect("")}}>Remove {c.designator}</button>
  </Section>;
}

function AddPart({definition:d,projectId,onOps,onSelect,onError,disabled}:{definition:Definition;projectId:string;onOps:Ops;onSelect:(id:string)=>void;onError:(message:string)=>void;disabled:boolean}){
  const [query,setQuery]=useState(""),[open,setOpen]=useState(false),[parts,setParts]=useState<LibraryPart[]>([]),[refresh,setRefresh]=useState(0),file=useRef<HTMLInputElement>(null);
  useEffect(()=>{if(!open)return;let live=true;const timer=setTimeout(()=>{request(`/library?limit=60&q=${encodeURIComponent(query.trim())}`,projectId).then(body=>{if(live)setParts(body.parts||[])}).catch(e=>{if(live)onError(e.message)})},180);return()=>{live=false;clearTimeout(timer)}},[query,open,projectId,refresh]);
  function add(part:LibraryPart){
    // First free 6 mm slot, scanning out from the middle of the board.
    const step=6000000,cx=d.board.width_nm/2,cy=d.board.height_nm/2,slots:{x:number;y:number}[]=[];
    for(let x=step/2;x<d.board.width_nm;x+=step)for(let y=step/2;y<d.board.height_nm;y+=step)slots.push({x,y});
    slots.sort((a,b)=>Math.hypot(a.x-cx,a.y-cy)-Math.hypot(b.x-cx,b.y-cy));
    const slot=slots.find(s=>d.components.every(c=>Math.hypot(c.position.x_nm-s.x,c.position.y_nm-s.y)>=step))||{x:cx,y:cy};
    const id=uniqueUIID(d.components.map(c=>c.id),`${slug(part.id).slice(0,40)}-`);
    onOps([{type:"component.add_from_library",library_part_id:part.id,component:{id},position:{x_nm:Math.round(slot.x),y_nm:Math.round(slot.y),rotation_udeg:0,side:"front"}}],`Add ${part.name}`);onSelect(`component:${id}`)}
  async function importFootprint(f:File){try{const body=await post("/library/import-kicad",projectId,{content:await f.text()});setQuery(body.part?.name||"");setOpen(true);setRefresh(n=>n+1)}catch(e){onError((e as Error).message)}}
  return <Section title="Add a part"><input type="search" aria-label="Search the parts library" placeholder="Search the library, e.g. usb-c or 0603" value={query} onFocus={()=>setOpen(true)} onChange={e=>{setQuery(e.target.value);setOpen(true)}}/>
    {open&&<><div className="list library-results">{parts.map(p=><button key={p.id} disabled={disabled} title={p.description} onClick={()=>add(p)}><b>{p.name}</b><span>{p.category} · {p.pad_count} pads{p.mpn?` · ${p.mpn}`:""}</span></button>)}{!parts.length&&<p className="muted">No library part matches. Import a KiCad footprint to add your own.</p>}</div><div className="button-row"><button onClick={()=>file.current?.click()} disabled={disabled}>Import KiCad footprint</button><button onClick={()=>setOpen(false)}>Close</button></div></>}
    <input ref={file} type="file" accept=".kicad_mod" hidden onChange={e=>{const f=e.target.files?.[0];if(f)importFootprint(f);e.target.value=""}}/></Section>;
}

function Nets({definition:d,onOps,disabled}:{definition:Definition;onOps:Ops;disabled:boolean}){
  const [name,setName]=useState("");
  function add(){const label=name.trim();if(!label)return;const base=slug(label),id=d.nets.some(n=>n.id===base)?uniqueUIID(d.nets.map(n=>n.id),`${base}-`):base;onOps([{type:"net.add",net:{id,name:label,nodes:[]}}],`Add net ${label}`);setName("")}
  return <Section title={`Nets (${d.nets.length})`}><form className="button-row" onSubmit={e=>{e.preventDefault();add()}}><input aria-label="New net name" placeholder="New net, e.g. 3V3" value={name} onChange={e=>setName(e.target.value)}/><button disabled={disabled||!name.trim()}>Add</button></form>
    <div className="list nets">{d.nets.map(n=><div key={n.id}><Field label={`${n.nodes?.length||0} pins`} value={n.name||n.id} disabled={disabled} onCommit={v=>v&&onOps([{type:"net.replace",net:{...n,name:v}}],`Rename net ${n.name} to ${v}`)}/><button disabled={disabled} title="Also removes its traces, vias and pours" onClick={()=>onOps([{type:"net.remove",net_id:n.id}],`Remove net ${n.name||n.id}`)}>Remove</button></div>)}</div></Section>;
}

function Pours({definition:d,onOps,selected,onSelect,disabled}:{definition:Definition;onOps:Ops;selected:string;onSelect:(id:string)=>void;disabled:boolean}){
  const copper=d.board.layers.filter(l=>l.kind==="copper").map(l=>l.id),ground=d.nets.find(n=>/^(gnd|ground|vss)$/i.test(n.name||n.id))?.id,[net,setNet]=useState(""),[layer,setLayer]=useState("B.Cu"),pick=d.nets.some(n=>n.id===net)?net:ground||d.nets[0]?.id||"";
  function add(){const e=d.rules.min_edge_clearance_nm,xs=d.board.outline?.length?d.board.outline.map(p=>p.x_nm):[0,d.board.width_nm],ys=d.board.outline?.length?d.board.outline.map(p=>p.y_nm):[0,d.board.height_nm],x1=Math.min(...xs)+e,x2=Math.max(...xs)-e,y1=Math.min(...ys)+e,y2=Math.max(...ys)-e;onOps([{type:"zone.add",zone:{id:uniqueUIID((d.zones||[]).map(z=>z.id),"pour-"),net_id:pick,layer,polygon:[{x_nm:x1,y_nm:y1},{x_nm:x2,y_nm:y1},{x_nm:x2,y_nm:y2},{x_nm:x1,y_nm:y2}]}}],`Pour ${d.nets.find(n=>n.id===pick)?.name} on ${layer}`)}
  return <Section title="Copper pours">{(d.zones||[]).map(z=><div className="line" key={z.id} data-active={selected===`zone:${z.id}`}><button className="link" onClick={()=>onSelect(`zone:${z.id}`)}>{d.nets.find(n=>n.id===z.net_id)?.name||z.net_id} on {z.layer}</button><button disabled={disabled} onClick={()=>onOps([{type:"zone.remove",zone_id:z.id}],`Remove pour ${z.id}`)}>Remove</button></div>)}
    {d.nets.length?<div className="button-row"><select aria-label="Pour net" value={pick} onChange={e=>setNet(e.target.value)}>{d.nets.map(n=><option key={n.id} value={n.id}>{n.name||n.id}</option>)}</select><select aria-label="Pour layer" value={layer} onChange={e=>setLayer(e.target.value)}>{copper.map(l=><option key={l}>{l}</option>)}</select><button disabled={disabled} onClick={add}>Fill board</button></div>:<p className="muted">Add a net first.</p>}</Section>;
}

function BoardSize({definition:d,onOps,disabled}:{definition:Definition;onOps:Ops;disabled:boolean}){
  const set=(change:Partial<Definition["board"]>)=>onOps([{type:"board.set",board:{...d.board,...change}}],"Resize board");
  return <Section title="Board">{d.board.outline?.length?<Row label="Custom outline" value={`${mm(d.board.width_nm)} × ${mm(d.board.height_nm)} mm`}/>:<div className="field-grid"><Field label="Width (mm)" numeric value={String(mm(d.board.width_nm))} disabled={disabled} onCommit={v=>set({width_nm:nm(v)})}/><Field label="Height (mm)" numeric value={String(mm(d.board.height_nm))} disabled={disabled} onCommit={v=>set({height_nm:nm(v)})}/></div>}
    <Row label="Copper layers" value={String(d.board.layers.filter(l=>l.kind==="copper").length)}/><Row label="Net classes" value={String(d.net_classes?.length||0)}/><Row label="Keepouts" value={String(d.keepouts?.length||0)}/><Row label="Differential pairs" value={String(d.differential_pairs?.length||0)}/></Section>;
}

export function HistoryPanel({designId,currentId,projectId,onRestore,onError,disabled}:{designId:number;currentId:number;projectId:string;onRestore:(revision:Revision)=>void;onError:(message:string)=>void;disabled:boolean}){
  const [items,setItems]=useState<Revision[]|null>(null);
  useEffect(()=>{let live=true;setItems(null);request(`/designs/${designId}/revisions`,projectId).then(body=>{if(live)setItems(body.revisions||[])}).catch(e=>{if(live){setItems([]);onError(e.message)}});return()=>{live=false}},[designId,currentId,projectId]);
  async function open(id:number){try{onRestore((await request(`/revisions/${id}`,projectId)).revision)}catch(e){onError((e as Error).message)}}
  return <Section title="Revisions"><p className="muted">Every save is kept. Open an older one to look at it, then save to restore it as a new revision.</p>{!items&&<p className="muted">Loading…</p>}<div className="history">{items?.map(r=><div key={r.id} data-active={r.id===currentId}><div><b>Revision {r.number}</b><span>{r.note||"No note"}</span><small>{[r.author?.startsWith("agent:")?`Agent ${r.author.slice(6)}`:"",r.created_at&&new Date(r.created_at.includes("T")?r.created_at:`${r.created_at.replace(" ","T")}Z`).toLocaleString()].filter(Boolean).join(" · ")}</small></div>{r.id===currentId?<small>Current</small>:<button disabled={disabled} onClick={()=>open(r.id)}>Open</button>}</div>)}</div></Section>;
}

const RULES={min_clearance_nm:200000,min_trace_width_nm:200000,min_edge_clearance_nm:250000,min_drill_nm:200000,min_annular_ring_nm:125000};
export function blankDefinition(name:string,width:number,height:number,layers:number):Definition{
  const copper=layers===4?["F.Cu","In1.Cu","In2.Cu","B.Cu"]:["F.Cu","B.Cu"];
  return {schema:"apteva-pcb/v1",name,board:{width_nm:Math.round(width*1e6),height_nm:Math.round(height*1e6),layers:[...copper.map((id,order)=>({id,kind:"copper",order})),{id:"F.SilkS",kind:"silkscreen",order:copper.length}]},rules:RULES,components:[],nets:[],traces:[],vias:[],zones:[],keepouts:[],differential_pairs:[]};
}

export function NewDesign({templates,busy,onBlank,onTemplate,onExample,onImport,onCancel}:{templates:TemplateItem[];busy:boolean;onBlank:(name:string,definition:Definition)=>void;onTemplate:(item:TemplateItem,name:string)=>void;onExample:(kind:"dht"|"pi"|"arduino")=>void;onImport:(file:File,name:string)=>void;onCancel?:()=>void}){
  const [name,setName]=useState(""),[width,setWidth]=useState("50"),[height,setHeight]=useState("30"),[layers,setLayers]=useState(2),file=useRef<HTMLInputElement>(null),w=Number(width),h=Number(height),valid=w>=1&&h>=1&&w<=1000&&h<=1000;
  return <div className="new-design"><div className="new-head"><h2>New design</h2><span className="grow"/>{onCancel&&<button onClick={onCancel}>Cancel</button>}</div>
    <form className="new-card" onSubmit={e=>{e.preventDefault();if(valid&&name.trim())onBlank(name.trim(),blankDefinition(name.trim(),w,h,layers))}}><h3>Blank board</h3>
      <label className="field"><span>Name</span><input autoFocus value={name} placeholder="Controller board" onChange={e=>setName(e.target.value)}/></label>
      <div className="field-grid three"><label className="field"><span>Width (mm)</span><input inputMode="decimal" value={width} onChange={e=>setWidth(e.target.value)}/></label><label className="field"><span>Height (mm)</span><input inputMode="decimal" value={height} onChange={e=>setHeight(e.target.value)}/></label><label className="field"><span>Copper layers</span><select value={layers} onChange={e=>setLayers(Number(e.target.value))}><option value={2}>2</option><option value={4}>4</option></select></label></div>
      <div className="button-row"><button className="primary" disabled={busy||!valid||!name.trim()}>Create board</button><button type="button" disabled={busy} onClick={()=>file.current?.click()}>Import KiCad board</button></div>
      <input ref={file} type="file" accept=".kicad_pcb" hidden onChange={e=>{const f=e.target.files?.[0];if(f)onImport(f,name.trim()||f.name.replace(/\.kicad_pcb$/,""));e.target.value=""}}/></form>
    {!!templates.length&&<><Label>Your templates</Label><div className="starters">{templates.map(t=><button key={t.design_id} disabled={busy} onClick={()=>onTemplate(t,name.trim()||`${t.name} block`)}><b>{t.name}</b><small>{t.board_mm.map(v=>v.toFixed(1)).join(" × ")} mm · {t.fixed_components} fixed parts</small></button>)}</div></>}
    <Label>Examples</Label><div className="starters"><button disabled={busy} onClick={()=>onExample("dht")}><b>DHT22 sensor node</b><small>ESP32-C3, USB-C and JST on a routed board</small></button><button disabled={busy} onClick={()=>onExample("pi")}><b>Raspberry Pi 4</b><small>Mechanical outline for enclosure work</small></button><button disabled={busy} onClick={()=>onExample("arduino")}><b>Arduino Uno and LED</b><small>Breadboard tutorial with a sketch</small></button></div>
  </div>;
}
