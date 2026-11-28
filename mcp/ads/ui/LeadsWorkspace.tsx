import { useEffect, useState } from "react";

type Account = { id: number; platform: string };

type Lead = {
  id: number;
  submitted_at: string;
  form_name: string;
  campaign_name?: string;
  campaign_id?: string;
  ad_name?: string;
  status: "new" | "synced" | "sync_failed";
  crm_opportunity_id?: number | null;
  last_error?: string;
  is_test?: boolean;
};

type FormSync = {
  lead_form_resource_id?: number | null;
  form_name: string;
  enabled: boolean;
  last_poll_at?: string;
  last_error?: string;
  lead_count: number;
};

export const leadStatusLabel: Record<Lead["status"], string> = {
  new: "Stored",
  synced: "In CRM",
  sync_failed: "CRM retry",
};

const statusClass: Record<Lead["status"], string> = {
  new: "text-text-muted",
  synced: "text-green",
  sync_failed: "text-red",
};

export function leadCampaignLabel(lead: Pick<Lead, "campaign_name" | "campaign_id">): string {
  return lead.campaign_name || lead.campaign_id || "—";
}

export default function LeadsWorkspace({
  account,
  callTool,
  refreshKey,
}: {
  account: Account;
  callTool: (tool: string, args: Record<string, unknown>) => Promise<any>;
  refreshKey: number;
}) {
  const [leads, setLeads] = useState<Lead[]>([]);
  const [forms, setForms] = useState<FormSync[]>([]);
  const [available, setAvailable] = useState(true);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError("");
    Promise.all([
      callTool("lead_list", { ad_account_id: account.id, limit: 100 }),
      callTool("lead_sync_status", { ad_account_id: account.id }),
    ])
      .then(([list, status]) => {
        if (cancelled) return;
        setLeads(Array.isArray(list?.data) ? list.data : []);
        setForms(Array.isArray(status?.data) ? status.data : []);
        setAvailable(status?.lead_sync_available !== false);
      })
      .catch((err) => {
        if (!cancelled) setError(err instanceof Error ? err.message : String(err));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [account.id, callTool, refreshKey]);

  if (!available) {
    return <p className="px-4 py-8 text-center text-sm text-text-muted">Lead sync covers Meta instant forms and Google lead-form assets. This network is not supported yet.</p>;
  }
  if (loading && leads.length === 0) {
    return <p className="p-4 text-sm text-text-muted">Loading leads...</p>;
  }

  const syncing = forms.filter((form) => form.enabled);
  return (
    <div className={loading ? "opacity-70" : ""}>
      {error && <div role="alert" className="border-b border-red/30 bg-red/10 px-4 py-2 text-sm text-red">{error}</div>}
      <section className="border-b border-border px-4 py-3">
        <h3 className="text-xs font-medium uppercase text-text-dim">Synced forms</h3>
        {syncing.length === 0 ? (
          <p className="mt-1 text-xs text-text-muted">No lead form is synced yet. Forms created here sync automatically; other forms can be turned on with lead_sync_configure.</p>
        ) : (
          <ul className="mt-2 flex flex-wrap gap-2">
            {syncing.map((form) => (
              <li key={`${form.lead_form_resource_id}-${form.form_name}`} className="rounded border border-border px-2.5 py-1 text-xs" title={form.last_error || (form.last_poll_at ? `Last checked ${new Date(form.last_poll_at).toLocaleString()}` : "Not checked yet")}>
                <span className="text-text">{form.form_name || "Lead form"}</span>
                <span className="ml-2 text-text-muted">{form.lead_count}</span>
                {form.last_error && <span className="ml-2 text-red">error</span>}
              </li>
            ))}
          </ul>
        )}
      </section>
      {leads.length === 0 ? (
        <p className="px-4 py-8 text-center text-sm text-text-muted">No leads yet.</p>
      ) : (
        <table className="w-full text-left text-sm">
          <thead className="border-b border-border text-xs uppercase text-text-dim">
            <tr>
              <th className="px-4 py-2 font-medium">Received</th>
              <th className="px-4 py-2 font-medium">Form</th>
              <th className="px-4 py-2 font-medium">Campaign</th>
              <th className="px-4 py-2 font-medium">Status</th>
              <th className="px-4 py-2 font-medium">CRM</th>
            </tr>
          </thead>
          <tbody>
            {leads.map((lead) => (
              <tr key={lead.id} className="border-b border-border">
                <td className="whitespace-nowrap px-4 py-2 text-text-muted">{new Date(lead.submitted_at).toLocaleString()}</td>
                <td className="px-4 py-2 text-text">
                  {lead.form_name || "—"}
                  {lead.is_test && <span className="ml-2 rounded border border-border px-1.5 text-xs text-text-muted">test</span>}
                </td>
                <td className="px-4 py-2 text-text-muted" title={lead.ad_name || undefined}>{leadCampaignLabel(lead)}</td>
                <td className={`px-4 py-2 ${statusClass[lead.status] || "text-text-muted"}`} title={lead.last_error || undefined}>{leadStatusLabel[lead.status] || lead.status}</td>
                <td className="px-4 py-2 text-text-muted">{lead.crm_opportunity_id ? `Opportunity #${lead.crm_opportunity_id}` : "—"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}
