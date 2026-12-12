import {useEffect, useState} from "react";

type Book = {
  book: string; status: string; strategy_id: number; version: number;
  spec: {symbol: string; source: string; starting_cash: number; timezone: string; flatten_at: string};
  equity: number; margin_used: number; last_bar: string; note?: string;
  pending?: {qty:number; side:string}; closing?:boolean;
  lots?: {qty:number; price:number; stop:number; target:number}[];
  recent_fills?: {at:string; qty:number; price:number; fee:number; net_change:number; reason:string}[];
};
type API = <T>(method:string,path:string,params?:Record<string,string>,body?:unknown)=>Promise<T>;
const money = new Intl.NumberFormat("en-US",{style:"currency",currency:"USD"});
export function ContractBooks({api}:{api:API}) {
  const [books,setBooks]=useState<Book[]>([]);
  const [selected,select]=useState("");
  const [detail,show]=useState<Book>();
  const [error,fail]=useState("");
  const [revision,refresh]=useState(0);
  useEffect(()=>{
    let current=true;
    async function read(){
      try {
        const {books}=await api<{books:Book[]}>("GET","/contract-books");
        const item=selected ? await api<Book>("GET","/contract-books",{book:selected}) : undefined;
        if(current){setBooks(books);show(item);fail("")}
      }catch(e){if(current)fail(String(e))}
    }
    read();const timer=setInterval(read,15000);
    return ()=>{current=false;clearInterval(timer)};
  },[api,selected,revision]);
  async function control(book:string,action:string){
    try{await api("POST","/contract-books",undefined,{book,action});refresh(n=>n+1)}catch(e){fail(String(e))}
  }
  return <section className="space-y-4 text-sm">
    <div><h2 className="font-semibold">Paper futures</h2>
      <p className="text-xs text-text-muted">Isolated simulations · Create assignments in Strategies. Pausing cancels pending entries and flattens at the next available price.</p></div>
    {error && <p role="alert">{error}</p>}
    {!books.length && !error && <p className="text-text-muted">No paper contract accounts yet.</p>}
    {books.map(b=><div key={b.book} className="rounded border border-border p-3 space-y-3">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <button className="text-accent font-semibold" onClick={()=>select(selected===b.book?"":b.book)}>{b.spec.symbol} · {b.book}</button>
        <span className="text-xs">{b.status} · {b.spec.source==="stream"?"Stream":"Delayed bar simulation"}</span>
        {b.status!=="expired" && <button className="border border-border rounded px-2 py-1 text-xs" onClick={()=>control(b.book,b.status==="active"?"pause":"resume")}>{b.status==="active"?"Pause and flatten":"Resume"}</button>}
      </div>
      <dl className="grid grid-cols-2 sm:grid-cols-4 gap-3 tabular-nums">
        {Object.entries({"Equity":money.format(b.equity),"Net P&L":money.format(b.equity-b.spec.starting_cash),"Margin":money.format(b.margin_used),"Contracts":b.lots?.reduce((q,l)=>q+l.qty,0)||0}).map(([k,v])=><div key={k}><dt className="text-xs text-text-muted">{k}</dt><dd>{v}</dd></div>)}
      </dl>
      <div className="text-xs text-text-muted">Strategy #{b.strategy_id} v{b.version} · {b.last_bar.startsWith("0001")?"Waiting for data":new Date(b.last_bar).toLocaleString()} · Flat by {b.spec.flatten_at} {b.spec.timezone}</div>
      {b.closing && <p>Awaiting an exit fill</p>}
      {b.pending && <p>Pending {b.pending.side} × {b.pending.qty}</p>}
      {b.note && <p className="text-xs">{b.note}</p>}
      {b.lots?.map((l,i)=><div key={i}>{l.qty} @ {l.price} · Stop {l.stop||"—"} · Target {l.target||"—"}</div>)}
      {selected===b.book && detail?.book===selected && <div className="text-xs space-y-1">
        <strong>Recent fills</strong>
        {!detail.recent_fills?.length && <p>No fills yet.</p>}
        {detail.recent_fills?.slice().reverse().map((f,i)=><div key={i}>{new Date(f.at).toLocaleString()} · {f.reason} · {f.qty} @ {f.price} · {money.format(f.net_change)} net</div>)}
      </div>}
    </div>)}
  </section>
}
