import { useEffect, useState } from "react";
import type { Check } from "./types";

export function Metric({label,value}:{label:string;value:string}){return <div className="metric"><small>{label}</small><b>{value}</b></div>}
export function uniqueUIID(existing:string[],prefix:string){let index=1,id=`${prefix}${index}`;while(existing.includes(id)){index++;id=`${prefix}${index}`}return id}
export function Label({children}:{children:React.ReactNode}){return <div className="label">{children}</div>}
export function Section({title,children}:{title:string;children:React.ReactNode}){return <section><Label>{title}</Label>{children}</section>}
export function Row({label,value}:{label:string;value:string}){return <div className="row"><span>{label}</span><b>{value}</b></div>}
export function PCBMark(){return <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3.5" y="3.5" width="17" height="17" rx="3"/><circle cx="8" cy="8" r="1.25"/><circle cx="16" cy="16" r="1.25"/><path d="M9.25 8h3.1l2.15 2.15v4.6M8 9.25V16h6.75"/></svg>}

/** Text box that edits a local copy and commits on Enter or when it loses focus. */
export function Field({label,value,onCommit,numeric=false,disabled=false}:{label:string;value:string;onCommit:(value:string)=>void;numeric?:boolean;disabled?:boolean}){
  const [text,setText]=useState(value);
  useEffect(()=>setText(value),[value]);
  function commit(){const next=text.trim();if(next===value)return;if(numeric&&(next===""||!Number.isFinite(Number(next)))){setText(value);return}onCommit(next)}
  return <label className="field"><span>{label}</span><input value={text} disabled={disabled} inputMode={numeric?"decimal":undefined} onChange={e=>setText(e.target.value)} onBlur={commit} onKeyDown={e=>{if(e.key==="Enter")e.currentTarget.blur();if(e.key==="Escape")setText(value)}}/></label>
}

export function StatusLine({status,detail}:{status?:string;detail?:string}){
  const tone=!status?"idle":status==="blocked"?"failed":status==="ready_for_prototype"?"warning":status.startsWith("ready")?"passed":status;
  return <div className={`status ${tone}`}>{(status||"not run").replace(/_/g," ")}{detail&&` · ${detail}`}</div>;
}

/** Check results, worst first. Rows that name a board object select it. */
export function CheckList({checks,limit=12,onFocus}:{checks?:Check[];limit?:number;onFocus?:(ids:string[])=>void}){
  const [all,setAll]=useState(false);
  if(!checks?.length)return null;
  const rank=(c:Check)=>c.severity==="error"?0:c.severity==="warning"?1:2,sorted=[...checks].sort((a,b)=>rank(a)-rank(b)),shown=all?sorted:sorted.slice(0,limit);
  return <div className="checks">{shown.map((c,i)=>{const mark=c.severity==="error"?"×":c.severity==="warning"?"!":"i",ids=c.object_ids||[],body=<><b aria-label={c.severity}>{mark}</b><span>{c.message}<small>{c.code}{ids.length?` · ${ids.slice(0,3).join(", ")}`:""}</small></span></>;return onFocus&&ids.length?<button className="check" key={i} data-severity={c.severity} onClick={()=>onFocus(ids)}>{body}</button>:<div className="check" key={i} data-severity={c.severity}>{body}</div>})}{sorted.length>limit&&<button className="link" onClick={()=>setAll(!all)}>{all?"Show fewer":`Show all ${sorted.length}`}</button>}</div>;
}
