import {useEffect,useState} from "react";

type API = <T>(method:string,path:string,params?:Record<string,string>,body?:unknown)=>Promise<T>;
type Rule = {id:number;name:string;status:string;version:number;definition:{program?:{symbols:string[];timeframe:string;timezone:string}}};
type Summary = {books:{book:string;strategy_id:number;version:number;status:string;spec:{symbol:string};last_bar:string;decision_at:string}[];issues:Record<string,string>};
const fields={multiplier:"Point value",currency_rate:"USD conversion",margin_fraction:"Margin fraction",tick:"Price tick",starting_cash:"Starting USD",max_contracts:"Contract cap",fee_per_side:"Fee per side",slippage_ticks:"Slippage ticks"};
const style="block w-full mt-1 text-sm px-2 py-1.5 bg-bg-input border border-border rounded text-text";
export function ContractAssignments({api}:{api:API}){
  const [list,setList]=useState<Rule[]>([]);
  const [id,choose]=useState("");
  const [summary,update]=useState<Summary>();
  const [busy,setBusy]=useState(false);
  const [err,fail]=useState("");
  const [revision,refresh]=useState(0);
  const p=list.find(s=>s.id===Number(id))?.definition.program;
  useEffect(()=>{
    let current=true;
    Promise.all([api<{strategies:Rule[]}>("GET","/strategies"),api<Summary>("GET","/contract-books")]).then(([a,b])=>{
      if(current){setList((a.strategies||[]).filter(s=>s.status!=="archived"&&s.definition.program?.symbols.length===1));update(b)}
    }).catch(e=>{if(current)fail(String(e))});
    return ()=>{current=false};
  },[api,revision]);
  return <section className="text-sm space-y-4">
    <div className="flex justify-between"><strong>Paper futures assignments</strong><button className="text-accent" onClick={()=>refresh(n=>n+1)}>Refresh</button></div>
    <p className="text-xs text-text-muted">Pin a saved single-symbol program to a separate simulation account. Trading manages exits, fills, and pause controls. No broker connection.</p>
    {err&&<p role="alert">{err}</p>}
    {summary?.books.map(b=><div className="rounded border border-border p-3" key={b.book}>
      <strong>{b.book} · {b.spec.symbol}</strong> · #{b.strategy_id} v{b.version} · {b.status}
      <p className="text-xs text-text-muted">{summary.issues[b.book]||(b.last_bar.startsWith("0001")?"Waiting for bars":"Last bar "+new Date(b.last_bar).toLocaleString())}</p>
    </div>)}
    <form className="rounded border border-border p-4 grid sm:grid-cols-2 gap-3 text-xs" onSubmit={async e=>{
      e.preventDefault();if(!p||busy)return;
      const data=new FormData(e.currentTarget);
      const spec={symbol:p.symbols[0],timeframe:p.timeframe,timezone:p.timezone,source:data.get("source"),session_start:data.get("session_start"),flatten_at:data.get("flatten_at"),expiry:data.get("expiry")||undefined,...Object.fromEntries(Object.keys(fields).map(k=>[k,Number(data.get(k))]))};
      setBusy(true);fail("");
      try{await api("POST","/contract-books",undefined,{strategy_id:Number(id),book:data.get("book"),spec});choose("");refresh(n=>n+1)}catch(e){fail(String(e))}finally{setBusy(false)}
    }}>
      <label>Strategy<select required value={id} onChange={e=>choose(e.target.value)} className={style}><option value="">Select a program</option>{list.map(s=><option key={s.id} value={s.id}>{s.name} v{s.version}</option>)}</select></label>
      <label>Account name<input className={style} name="book" required maxLength={100}/></label>
      {p&&<p className="sm:col-span-2">{p.symbols[0]} · {p.timeframe} · {p.timezone}</p>}
      <label>Data source<select name="source" className={style}><option value="stream">External quotes and bars</option><option disabled={p?.timeframe!=="5m"} value="yahoo_delayed">Yahoo delayed futures · 5m</option></select></label>
      <label>Expiry in UTC (optional)<input className={style} placeholder="YYYY-MM-DDT00:00:00Z" name="expiry"/></label>
      <label>Session start<input type="time" required className={style} name="session_start"/></label>
      <label>Flatten at<input type="time" required className={style} name="flatten_at"/></label>
      {Object.entries(fields).map(([k,v])=><label key={k}>{v}<input type="number" step={["max_contracts","slippage_ticks"].includes(k)?1:"any"} min="0" required name={k} className={style}/></label>)}
      <button className="rounded bg-accent text-bg px-3 py-2 font-semibold disabled:opacity-50" disabled={!p||busy}>Start paper assignment</button>
    </form>
  </section>
}
