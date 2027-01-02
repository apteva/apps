import {useEffect, useState} from "react";
import {type ApiCall, fmtMoney} from "../shared";
import type {RevenueResponse, RevenueStats} from "../revenue";
import {Stat} from "./Stat";

export function InvoiceSummary({apiCall, revision}: {apiCall: ApiCall; revision: number}) {
    const [stats, setStats] = useState<RevenueStats>();
    const [currency, setCurrency] = useState("");
    const [error, setError] = useState("");
    const [retry, setRetry] = useState(0);
    useEffect(() => {
        let active = true;
        setError("");
        apiCall<RevenueResponse>("GET", "/stats", undefined, {months: "6", currency})
            .then(data => { if (active) setStats(data.stats); })
            .catch(e => { if (active) setError(e.message); });
        return () => { active = false; };
    }, [apiCall, currency, revision, retry]);
    if (error) return <p role="alert" className="p-2 text-sm">{error} <button onClick={() => setRetry(n => n + 1)}>Retry summary</button></p>;
    if (!stats) return null;
    return <section aria-label="Invoice summary" className="billing-summary">
        <Stat label={"Revenue this month · " + stats.currency} value={fmtMoney(stats.this_month_revenue_cents, stats.currency)}/>
        <Stat label={"Outstanding · " + stats.open_invoices} value={fmtMoney(stats.outstanding_cents, stats.currency)}/>
        <Stat label={"Overdue · " + stats.overdue_invoices} value={fmtMoney(stats.overdue_cents, stats.currency)}/>
        <Stat label="Invoices paid this month" value={String(stats.paid_invoices_this_month)}/>
        {stats.currencies.length > 1 && <select aria-label="Summary currency" value={stats.currency} onChange={e => setCurrency(e.target.value)} className="bg-bg-input text-sm">
            {stats.currencies.map(c => <option key={c}>{c}</option>)}
        </select>}
    </section>;
}
