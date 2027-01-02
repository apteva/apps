import {useCallback,useEffect,useMemo,useRef,useState} from "react";
import {type NativePanelProps} from "../shared";
import {API} from "../shared";
import {InvoicesTab} from "./InvoicesTab";
import {CustomersTab} from "./CustomersTab";
import {PaymentMethodsTab} from "./PaymentMethodsTab";
import {SettingsTab} from "./SettingsTab";

export function BillingWorkspace({ projectId, installId }: NativePanelProps) {
    const [tab, setTab] = useState<"invoices" | "customers" | "payment_methods" | "settings">("invoices");
    const queryString = useCallback((extra: Record<string, string> = {}) => new URLSearchParams({
        project_id: projectId,
        install_id: String(installId),
        ...extra,
    }).toString(), [projectId, installId]);
    const apiCall = useCallback(async <T,>(method: string, path: string, body?: unknown, query: Record<string, string> = {}): Promise<T> => {
        const r = await fetch(`${API}${path}?${queryString(query)}`, {
            method,
            credentials: "same-origin",
            cache: "no-store", // never serve a cached list/detail after a mutation
            headers: body ? { "Content-Type": "application/json" } : {},
            body: body ? JSON.stringify(body) : undefined,
        }).catch(() => { throw new Error("Connection interrupted. Check your connection and retry."); });
        if (!r.ok) {
            const data = await r.json().catch(() => null);
            if (r.status === 403) throw new Error("You need permission to access billing in this project.");
            if (r.status >= 500) throw new Error("Billing is temporarily unavailable. Please retry.");
            throw new Error(data?.error || "Check the entered values and try again.");
        }
        return r.json() as Promise<T>;
    }, [queryString]);
    return (<div className="billing-workspace h-full flex flex-col">
      <style>{`
        .billing-workspace {container-type:inline-size}
        .billing-workspace nav {overflow-x:auto;white-space:nowrap;flex-shrink:0}
        .billing-workspace main, .billing-workspace input {min-width:0}
        .billing-workspace [role=button]:focus-visible {outline:2px solid currentColor;outline-offset:-2px}
        .billing-summary {display:grid;grid-template-columns:repeat(4,minmax(0,1fr)) auto;gap:.5rem;padding:.5rem;overflow-wrap:anywhere}
        .billing-dialog {background:transparent;color:inherit;padding:1rem;border:none;margin:auto;width:100%;max-width:100%;max-height:100%;overflow:auto}
        .billing-dialog::backdrop {background:rgb(0 0 0 / .55)}
        .billing-dialog > div {margin:auto}
        @container (max-width: 760px) {
          .billing-workspace .billing-hide-narrow {display:none}
          .billing-workspace nav {flex-wrap:wrap;gap:.25rem}
          .billing-workspace nav button {padding:.375rem;font-size:.75rem}
          .billing-workspace .billing-summary {grid-template-columns:repeat(2,minmax(0,1fr))}
          .billing-workspace .billing-split > aside {width:100%;border:0}
          .billing-workspace .billing-split[data-detail=true] > aside,
          .billing-workspace .billing-split[data-detail=false] > main {display:none}
          .billing-workspace .billing-split > main {padding:.75rem}
          .billing-workspace .billing-back {display:block;margin-bottom:.75rem}
          .billing-workspace .billing-dialog .grid {grid-template-columns:minmax(0,1fr)}
          .billing-workspace .billing-dialog .grid > * {grid-column:auto}
          .billing-workspace .billing-dialog footer {flex-wrap:wrap}
        }
      `}</style>
      <nav className="flex gap-2 p-2 border-b border-border text-sm">
        <button type="button" onClick={() => setTab("invoices")} className={`px-3 py-1 rounded ${tab === "invoices" ? "bg-accent text-bg" : "hover:bg-bg-input/50"}`}>
          Invoices
        </button>
        <button type="button" onClick={() => setTab("customers")} className={`px-3 py-1 rounded ${tab === "customers" ? "bg-accent text-bg" : "hover:bg-bg-input/50"}`}>
          Customers
        </button>
        <button type="button" onClick={() => setTab("payment_methods")} className={`px-3 py-1 rounded ${tab === "payment_methods" ? "bg-accent text-bg" : "hover:bg-bg-input/50"}`}>
          Payment methods
        </button>
        <button type="button" onClick={() => setTab("settings")} className={`px-3 py-1 rounded ml-auto ${tab === "settings" ? "bg-accent text-bg" : "hover:bg-bg-input/50"}`}>
          Settings
        </button>
      </nav>

      <div className="flex-1 overflow-hidden">
        {tab === "invoices" && (<InvoicesTab installId={installId} projectId={projectId} apiCall={apiCall}/>)}
        {tab === "customers" && (<CustomersTab projectId={projectId} apiCall={apiCall}/>)}
        {tab === "payment_methods" && (<PaymentMethodsTab projectId={projectId} apiCall={apiCall}/>)}
        {tab === "settings" && <SettingsTab apiCall={apiCall}/>}
      </div>
    </div>);
}
