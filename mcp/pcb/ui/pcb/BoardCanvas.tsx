import { useEffect, useMemo, useRef, useState } from "react";
import { mm, type Definition, type Operation, type Point } from "./types";
import { uniqueUIID } from "./parts";

const LAYER_COLORS:Record<string,string>={"F.Cu":"#f97316","B.Cu":"#3b82f6","In1.Cu":"#22c55e","In2.Cu":"#c084fc"};
export const layerColor=(layer:string)=>LAYER_COLORS[layer]||"#eab308";

// Mirrors inferredBody in renderer.go: pad extent + 0.25 mm per side, centred
// on that extent rather than on the footprint origin (often pin 1).
function inferBody(pads:{x_nm:number;y_nm:number;width_nm:number;height_nm:number}[]){if(!pads.length)return{width_nm:3000000,height_nm:2000000,offset_x_nm:0,offset_y_nm:0};const x1=Math.min(...pads.map(p=>p.x_nm-p.width_nm/2)),x2=Math.max(...pads.map(p=>p.x_nm+p.width_nm/2)),y1=Math.min(...pads.map(p=>p.y_nm-p.height_nm/2)),y2=Math.max(...pads.map(p=>p.y_nm+p.height_nm/2));return{width_nm:Math.max(x2-x1+500000,1000000),height_nm:Math.max(y2-y1+500000,1000000),offset_x_nm:Math.round((x1+x2)/2),offset_y_nm:Math.round((y1+y2)/2)}}

interface View { x:number;y:number;w:number;h:number }
interface Props { definition:Definition;/** Finished copper per pour id, as path data in board millimetres. */pours?:Record<string,string>;selected?:string;onSelect?:(id:string)=>void;onChange?:(next:Definition,label:string)=>void;onOps?:(operations:Operation[],label:string)=>void;onUndo?:()=>void;onRedo?:()=>void;canUndo?:boolean;canRedo?:boolean }

export function BoardCanvas({definition:d,pours,selected="",onSelect,onChange,onOps,onUndo,onRedo,canUndo=false,canRedo=false}:Props){
  const editable=!!onChange,svgRef=useRef<SVGSVGElement|null>(null),select=(id:string)=>onSelect?.(id);
  const [hidden,setHidden]=useState<string[]>([]),[view,setView]=useState<View|null>(null),[size,setSize]=useState({w:800,h:600});
  const [mode,setMode]=useState<"select"|"trace"|"via">("select"),[activeNet,setActiveNet]=useState(d.nets[0]?.id||""),[activeLayer,setActiveLayer]=useState("F.Cu"),[gridNM,setGridNM]=useState(500000),[manualPoints,setManualPoints]=useState<Point[]>([]);
  const [drag,setDrag]=useState<{id:string;start:Point;origin:Point;at:Point}|null>(null),pan=useRef<{x:number;y:number;view:View;moved:boolean}|null>(null),skipClick=useRef(false);
  const w=mm(d.board.width_nm),h=mm(d.board.height_nm),copperLayers=d.board.layers.filter(l=>l.kind==="copper").map(l=>l.id);
  useEffect(()=>{setManualPoints([]);if(!d.nets.some(n=>n.id===activeNet))setActiveNet(d.nets[0]?.id||"")},[d]);
  const outline=d.board.outline?.length?d.board.outline:[{x_nm:0,y_nm:0},{x_nm:d.board.width_nm,y_nm:0},{x_nm:d.board.width_nm,y_nm:d.board.height_nm},{x_nm:0,y_nm:d.board.height_nm}];
  // Board frame is +Y up (matches Gerber and pick-and-place); SVG is +Y down,
  // so the board group is flipped about its top edge and text flipped back.
  const top=Math.max(h,...outline.map(p=>mm(p.y_nm)));
  const margin=Math.max(2,Math.max(w,h)*.06),fit:View={x:-margin,y:-margin,w:w+margin*2,h:h+margin*2},box=view||fit,pxPerMM=Math.min(size.w/box.w,size.h/box.h);
  useEffect(()=>setView(null),[w,h]);
  const boxRef=useRef(box);boxRef.current=box;const fitRef=useRef(fit);fitRef.current=fit;
  function zoomBy(factor:number,at?:{x:number;y:number}){const b=boxRef.current,f=fitRef.current,scale=Math.max(f.w/40,Math.min(f.w*4,b.w*factor))/b.w,c=at||{x:b.x+b.w/2,y:b.y+b.h/2};setView({x:c.x-(c.x-b.x)*scale,y:c.y-(c.y-b.y)*scale,w:b.w*scale,h:b.h*scale})}
  function local(event:{clientX:number;clientY:number}){const svg=svgRef.current,matrix=svg?.getScreenCTM();if(!svg||!matrix)return{x:0,y:0};const point=svg.createSVGPoint();point.x=event.clientX;point.y=event.clientY;return point.matrixTransform(matrix.inverse())}
  useEffect(()=>{const svg=svgRef.current;if(!svg)return;
    // React attaches wheel listeners as passive, which cannot stop page scroll.
    const wheel=(e:WheelEvent)=>{e.preventDefault();const p=local(e);zoomBy(Math.exp(Math.max(-60,Math.min(60,e.deltaY))*.004),{x:p.x,y:p.y})};
    svg.addEventListener("wheel",wheel,{passive:false});
    const observer=new ResizeObserver(([entry])=>setSize({w:entry.contentRect.width||1,h:entry.contentRect.height||1}));observer.observe(svg);
    return()=>{svg.removeEventListener("wheel",wheel);observer.disconnect()}},[]);
  const netNames=useMemo(()=>Object.fromEntries(d.nets.map(n=>[n.id,n.name||n.id])),[d.nets]);
  const pts=(p:Point[])=>p.map(v=>`${mm(v.x_nm)},${mm(v.y_nm)}`).join(" "),visible=(layer:string)=>!hidden.includes(layer),toggle=(key:string)=>setHidden(items=>items.includes(key)?items.filter(v=>v!==key):[...items,key]);
  const [kind,...rest]=selected.split(":"),selectedID=rest.join(":"),component=kind==="component"?d.components.find(c=>c.id===selectedID):undefined,trace=kind==="trace"?d.traces.find(t=>t.id===selectedID):undefined,via=kind==="via"?d.vias.find(v=>v.id===selectedID):undefined;
  const snap=(value:number)=>Math.round(value/gridNM)*gridNM,clampX=(v:number)=>Math.max(0,Math.min(d.board.width_nm,v)),clampY=(v:number)=>Math.max(0,Math.min(d.board.height_nm,v)),clone=()=>JSON.parse(JSON.stringify(d)) as Definition;
  const boardPoint=(event:{clientX:number;clientY:number}):Point=>{const p=local(event);return{x_nm:snap(clampX(Math.round(p.x*1e6))),y_nm:snap(clampY(Math.round((top-p.y)*1e6)))}};
  function beginDrag(event:React.PointerEvent<SVGGElement>,id:string){if(!editable||mode!=="select"||event.button!==0)return;event.stopPropagation();const c=d.components.find(v=>v.id===id);if(!c)return;select(`component:${id}`);const origin={x_nm:c.position.x_nm,y_nm:c.position.y_nm};svgRef.current?.setPointerCapture(event.pointerId);setDrag({id,start:boardPoint(event),origin,at:origin})}
  function pointerDown(event:React.PointerEvent<SVGSVGElement>){skipClick.current=false;if(mode!=="select"&&event.button!==1)return;pan.current={x:event.clientX,y:event.clientY,view:box,moved:false}}
  function pointerMove(event:React.PointerEvent<SVGSVGElement>){
    if(drag){const p=boardPoint(event);if(p.x_nm===drag.start.x_nm&&p.y_nm===drag.start.y_nm&&drag.at===drag.origin)return;setDrag({...drag,at:{x_nm:clampX(snap(drag.origin.x_nm+p.x_nm-drag.start.x_nm)),y_nm:clampY(snap(drag.origin.y_nm+p.y_nm-drag.start.y_nm))}});return}
    const p=pan.current;if(!p)return;const dx=event.clientX-p.x,dy=event.clientY-p.y;if(!p.moved&&Math.hypot(dx,dy)<4)return;p.moved=true;svgRef.current?.setPointerCapture(event.pointerId);setView({...p.view,x:p.view.x-dx/pxPerMM,y:p.view.y-dy/pxPerMM})}
  function pointerUp(){if(drag){skipClick.current=true;if(drag.at.x_nm!==drag.origin.x_nm||drag.at.y_nm!==drag.origin.y_nm){const next=clone(),c=next.components.find(v=>v.id===drag.id);if(c){c.position.x_nm=drag.at.x_nm;c.position.y_nm=drag.at.y_nm;onChange?.(next,`Move ${c.designator}`)}}setDrag(null)}else if(pan.current?.moved)skipClick.current=true;pan.current=null}
  function boardClick(event:React.MouseEvent<SVGSVGElement>){if(skipClick.current){skipClick.current=false;return}if(mode==="select"||!editable){select("");return}const point=boardPoint(event);
    if(mode==="trace"){setManualPoints(points=>points.length&&points[points.length-1].x_nm===point.x_nm&&points[points.length-1].y_nm===point.y_nm?points:[...points,point]);return}
    if(activeNet&&copperLayers.length>1){const next=clone(),rule=next.net_classes?.find(c=>c.net_ids.includes(activeNet));next.vias.push({id:uniqueUIID(next.vias.map(v=>v.id),`manual-${activeNet}-v`),net_id:activeNet,x_nm:point.x_nm,y_nm:point.y_nm,diameter_nm:rule?.via_diameter_nm||650000,drill_nm:rule?.via_drill_nm||300000,from_layer:copperLayers[0],to_layer:copperLayers[copperLayers.length-1]});onChange?.(next,`Place ${netNames[activeNet]} via`)}}
  function finishTrace(){if(!activeNet||manualPoints.length<2)return;const next=clone(),rule=next.net_classes?.find(c=>c.net_ids.includes(activeNet));next.traces.push({id:uniqueUIID(next.traces.map(t=>t.id),`manual-${activeNet}-t`),net_id:activeNet,layer:activeLayer,width_nm:rule?.trace_width_nm||next.rules.min_trace_width_nm,points:manualPoints});onChange?.(next,`Draw ${netNames[activeNet]} trace`);setManualPoints([])}
  function rotate(){if(!component)return;const next=clone(),c=next.components.find(v=>v.id===component.id)!;c.position.rotation_udeg=(c.position.rotation_udeg+90000000)%360000000;onChange?.(next,`Rotate ${c.designator}`)}
  function nudge(dx:number,dy:number){if(!component)return;const next=clone(),c=next.components.find(v=>v.id===component.id)!;c.position.x_nm=clampX(c.position.x_nm+dx*gridNM);c.position.y_nm=clampY(c.position.y_nm+dy*gridNM);onChange?.(next,`Nudge ${c.designator}`)}
  function remove(){if(component)onOps?.([{type:"component.remove",component_id:component.id}],`Remove ${component.designator}`);else if(trace)onOps?.([{type:"trace.remove",trace_id:trace.id}],`Delete ${netNames[trace.net_id]} trace`);else if(via)onOps?.([{type:"via.remove",via_id:via.id}],`Delete ${netNames[via.net_id]} via`);else return;select("")}
  function keyDown(event:React.KeyboardEvent<HTMLDivElement>){
    if(!editable||/^(INPUT|SELECT|TEXTAREA)$/.test((event.target as HTMLElement).tagName))return;
    const key=event.key,arrow=({ArrowLeft:[-1,0],ArrowRight:[1,0],ArrowUp:[0,1],ArrowDown:[0,-1]} as Record<string,[number,number]>)[key];
    if((event.metaKey||event.ctrlKey)&&key.toLowerCase()==="z"){event.preventDefault();event.shiftKey?onRedo?.():onUndo?.()}
    else if(event.metaKey||event.ctrlKey||event.altKey)return;
    else if(arrow&&component){event.preventDefault();nudge(...arrow)}
    else if(key.toLowerCase()==="r"&&component)rotate();
    else if((key==="Delete"||key==="Backspace")&&(component||trace||via)){event.preventDefault();remove()}
    else if(key==="Enter"&&mode==="trace"&&manualPoints.length>1){event.preventDefault();finishTrace()}
    else if(key==="Escape"){if(manualPoints.length)setManualPoints([]);else if(mode!=="select")setMode("select");else select("")}}
  const onObject=(id:string)=>(event:React.MouseEvent)=>{if(mode==="select"){event.stopPropagation();if(skipClick.current)skipClick.current=false;else select(id)}};
  // Labels keep a readable size on screen at any zoom, up to the size of the part.
  const label=11/pxPerMM,padLayer=(layers:string[])=>layers.find(l=>copperLayers.includes(l)&&visible(l));
  return <div className="viewport" tabIndex={0} onKeyDown={keyDown}>
    <div className="canvas-bar">
      {editable&&<><div className="tool-segment"><button data-active={mode==="select"} onClick={()=>{setMode("select");setManualPoints([])}}>Select</button><button data-active={mode==="trace"} disabled={!d.nets.length} title={d.nets.length?undefined:"Add a net first"} onClick={()=>setMode("trace")}>Trace</button><button data-active={mode==="via"} disabled={copperLayers.length<2||!d.nets.length} onClick={()=>{setMode("via");setManualPoints([])}}>Via</button></div>
      {mode!=="select"&&<select aria-label="Active net" value={activeNet} onChange={e=>setActiveNet(e.target.value)}>{d.nets.map(n=><option key={n.id} value={n.id}>{n.name||n.id}</option>)}</select>}
      {mode==="trace"&&<select aria-label="Active copper layer" value={activeLayer} onChange={e=>setActiveLayer(e.target.value)}>{copperLayers.map(layer=><option key={layer}>{layer}</option>)}</select>}
      <select aria-label="Editor grid" value={gridNM} onChange={e=>setGridNM(Number(e.target.value))}><option value={100000}>0.1 mm grid</option><option value={250000}>0.25 mm grid</option><option value={500000}>0.5 mm grid</option><option value={1000000}>1 mm grid</option></select>
      {mode==="trace"&&<><button className="primary" disabled={manualPoints.length<2} onClick={finishTrace}>Finish trace</button><button disabled={!manualPoints.length} onClick={()=>setManualPoints([])}>Clear</button></>}
      <button disabled={!canUndo} onClick={onUndo}>Undo</button><button disabled={!canRedo} onClick={onRedo}>Redo</button></>}
      <span className="grow"/>
      <div className="layer-toggles">{copperLayers.map(layer=><button key={layer} aria-pressed={visible(layer)} data-active={visible(layer)} onClick={()=>toggle(layer)}><i style={{background:layerColor(layer)}}/>{layer}</button>)}{!!d.zones?.length&&<button aria-pressed={visible("zones")} data-active={visible("zones")} onClick={()=>toggle("zones")}>Pours</button>}{!!d.keepouts?.length&&<button aria-pressed={visible("keepouts")} data-active={visible("keepouts")} onClick={()=>toggle("keepouts")}>Keepouts</button>}</div>
      <div className="tool-segment"><button aria-label="Zoom out" onClick={()=>zoomBy(1.25)}>−</button><button onClick={()=>setView(null)} title="Fit the board">{Math.round(fit.w/box.w*100)}%</button><button aria-label="Zoom in" onClick={()=>zoomBy(.8)}>+</button></div>
    </div>
    <svg ref={svgRef} aria-label="Board layout" data-mode={editable?mode:"view"} viewBox={`${box.x} ${box.y} ${box.w} ${box.h}`} onPointerDown={pointerDown} onPointerMove={pointerMove} onPointerUp={pointerUp} onPointerCancel={pointerUp} onClick={boardClick}>
      <defs><pattern id="ko" width="1.4" height="1.4" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><line y2="1.4" stroke="#fbbf24" strokeOpacity=".7" strokeWidth=".18"/></pattern></defs>
      <g transform={`matrix(1 0 0 -1 0 ${top})`}><polygon className="board" points={pts(outline)}/>
      {visible("zones")&&(d.zones||[]).filter(z=>visible(z.layer)).map(z=>{const copper=pours?.[z.id];return <g key={z.id}><polygon className="zone" data-selected={selected===`zone:${z.id}`} data-copper={copper!==undefined} points={pts(z.polygon)} fill={layerColor(z.layer)} stroke={layerColor(z.layer)}><title>{netNames[z.net_id]} pour · {z.layer}{copper===""?" · makes no copper":""}</title></polygon>{copper&&<path className="pour-copper" data-selected={selected===`zone:${z.id}`} d={copper} fill={layerColor(z.layer)} fillRule="evenodd"/>}</g>})}
      {visible("keepouts")&&(d.keepouts||[]).map(k=><polygon className="keepout" key={k.id} points={pts(k.polygon)}><title>{k.kind} keepout</title></polygon>)}
      {[...d.traces].sort((a,b)=>Number(a.layer==="F.Cu")-Number(b.layer==="F.Cu")).filter(t=>visible(t.layer)).map(t=><polyline key={t.id} className="trace" data-selected={selected===`trace:${t.id}`} onClick={onObject(`trace:${t.id}`)} points={pts(t.points)} fill="none" stroke={layerColor(t.layer)} strokeWidth={mm(t.width_nm)} strokeLinecap="round" strokeLinejoin="round"><title>{netNames[t.net_id]} · {t.layer} · {mm(t.width_nm)} mm</title></polyline>)}
      {(d.board.cutouts||[]).map(c=>{const cx=mm(c.x_nm||0),cy=mm(c.y_nm||0);return c.polygon?.length?<polygon className="hole" key={c.id} points={pts(c.polygon)}/>:c.diameter_nm?<circle className="hole" key={c.id} cx={cx} cy={cy} r={mm(c.diameter_nm)/2}/>:<rect className="hole" key={c.id} x={cx-mm(c.width_nm||0)/2} y={cy-mm(c.height_nm||0)/2} width={mm(c.width_nm||0)} height={mm(c.height_nm||0)} rx={c.kind==="slot"?Math.min(mm(c.width_nm||0),mm(c.height_nm||0))/2:0} transform={`rotate(${(c.rotation_udeg||0)/1e6} ${cx} ${cy})`}/>})}
      {(d.mechanical?.mounting_holes||[]).map(m=><circle className="hole" key={m.id} cx={mm(m.x_nm)} cy={mm(m.y_nm)} r={mm(m.diameter_nm)/2}><title>{m.id} · {mm(m.diameter_nm)} mm mounting hole</title></circle>)}
      {d.components.map(c=>{const body=c.body||inferBody(c.pads||[]),ox=mm(body.offset_x_nm||0),oy=mm(body.offset_y_nm||0),bw=mm(body.width_nm),bh=mm(body.height_nm),at=drag?.id===c.id?drag.at:c.position,angle=c.position.rotation_udeg/1e6,active=selected===`component:${c.id}`,size=Math.min(label,Math.max(bh*.8,.6)),showValue=pxPerMM>16&&(c.value||c.name);
        return <g className="footprint" role="button" tabIndex={editable?0:undefined} aria-label={`${c.designator} ${c.value||c.name}`} aria-pressed={active} data-side={c.position.side} data-selected={active} key={c.id} onPointerDown={event=>beginDrag(event,c.id)} onKeyDown={event=>{if(event.key==="Enter"||event.key===" "){event.preventDefault();select(`component:${c.id}`)}}} onClick={onObject(`component:${c.id}`)} transform={`translate(${mm(at.x_nm)} ${mm(at.y_nm)}) rotate(${angle})`}>
          <rect className="component" x={ox-bw/2} y={oy-bh/2} width={bw} height={bh} rx={Math.min(.25,bw/6)}/>
          {(c.pads||[]).map(p=>{const layer=padLayer(p.layers);if(!layer)return null;const pw=mm(p.width_nm),ph=mm(p.height_nm),px=mm(p.x_nm),py=mm(p.y_nm),name=<title>{c.designator} pad {p.id} · pin {p.pin_id}</title>;return p.shape==="circle"?<circle className="pad" fill={layerColor(layer)} key={p.id} cx={px} cy={py} r={Math.min(pw,ph)/2}>{name}</circle>:<rect className="pad" fill={layerColor(layer)} key={p.id} x={px-pw/2} y={py-ph/2} width={pw} height={ph} rx={p.shape==="rect"?0:p.shape==="oval"?Math.min(pw,ph)/2:Math.min(pw,ph)/4}>{name}</rect>})}
          {(c.pads||[]).filter(p=>p.drill_nm).map(p=><circle className="drill" key={`${p.id}-drill`} cx={mm(p.x_nm)} cy={mm(p.y_nm)} r={mm(p.drill_nm||0)/2}/>)}
          <g transform={`translate(${ox} ${oy}) rotate(${-angle}) scale(1 -1)`}><text fontSize={size} strokeWidth={size*.16} textAnchor="middle" dominantBaseline="central" y={showValue?-size*.55:0}>{c.designator}</text>{showValue&&<text className="value" fontSize={size*.8} strokeWidth={size*.13} textAnchor="middle" dominantBaseline="central" y={size*.55}>{(c.value||c.name).slice(0,18)}</text>}</g>
          <title>{c.designator} · {c.name} · {c.footprint}</title></g>})}
      {d.vias.map(v=><g className="via-object" data-selected={selected===`via:${v.id}`} key={v.id} onClick={onObject(`via:${v.id}`)}><circle cx={mm(v.x_nm)} cy={mm(v.y_nm)} r={mm(v.diameter_nm)/2}/><circle className="drill" cx={mm(v.x_nm)} cy={mm(v.y_nm)} r={mm(v.drill_nm)/2}/><title>{netNames[v.net_id]} via · drill {mm(v.drill_nm)} mm</title></g>)}
      {manualPoints.length>0&&<><polyline className="manual-preview" points={pts(manualPoints)} fill="none" strokeWidth={mm(d.net_classes?.find(c=>c.net_ids.includes(activeNet))?.trace_width_nm||d.rules.min_trace_width_nm)}/>{manualPoints.map((p,i)=><circle key={i} className="manual-point" cx={mm(p.x_nm)} cy={mm(p.y_nm)} r={3/pxPerMM}/>)}</>}
      </g>
    </svg>
    <div className="canvas-foot"><span>{w} × {h} mm · {d.components.length} parts · {d.traces.length} traces · {d.vias.length} vias</span>{(trace||via)&&<span className="picked"><b>{trace?"Trace":"Via"}</b> {netNames[(trace||via)!.net_id]} · {trace?`${trace.layer} · ${mm(trace.width_nm)} mm`:`${mm(via!.drill_nm)} mm drill`}{editable&&<button onClick={remove}>Delete</button>}</span>}{editable&&component&&<span className="picked"><b>{component.designator}</b><button onClick={rotate}>Rotate</button><button onClick={remove}>Remove</button><small>Arrow keys move it by one grid step</small></span>}</div>
  </div>;
}
