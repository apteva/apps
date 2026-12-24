// CampaignsPanel — bulk-send orchestrator UI.
//
// Three views, switched by selection state:
//   • list view (left rail) — every campaign, with status + audience
//     summary
//   • detail view (right pane) — selected campaign, with progress
//     bar + recipient table + lifecycle buttons
//   • editor — modal-style form for create + edit
//
// Talks to /api/apps/campaigns/* directly. Pulls audience options
// (lists + segments) from /api/apps/crm/* for the editor's audience
// picker.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";

interface AppEventEnvelope<T = unknown> {
  topic: string;
  app: string;
  project_id: string;
  install_id: number;
  seq: number;
  time: string;
  data: T;
}
function useAppEvents<T = unknown>(
  app: string,
  projectId: string | undefined | null,
  onEvent: (ev: AppEventEnvelope<T>) => void,
) {
  const handlerRef = useRef(onEvent);
  handlerRef.current = onEvent;
  useEffect(() => {
    if (!app || !projectId) return;
    const handler = (ev: AppEventEnvelope<T>) => handlerRef.current(ev);
    const bridge = (window as unknown as {
      __aptevaAppEvents?: {
        subscribe(
          app: string,
          projectId: string,
          fn: (ev: AppEventEnvelope<T>) => void,
        ): () => void;
      };
    }).__aptevaAppEvents;
    if (bridge) {
      return bridge.subscribe(app, projectId, handler);
    }
    let lastSeq = 0;
    let es: EventSource | null = null;
    let cancelled = false;
    let reconnectTimer: number | null = null;
    const connect = () => {
      if (cancelled) return;
      const url =
        `/api/app-events/${encodeURIComponent(app)}` +
        `?project_id=${encodeURIComponent(projectId)}` +
        (lastSeq > 0 ? `&since=${lastSeq}` : "");
      es = new EventSource(url, { withCredentials: true });
      es.onmessage = (e) => {
        try {
          const ev = JSON.parse(e.data) as AppEventEnvelope<T>;
          if (ev.seq <= lastSeq) return;
          lastSeq = ev.seq;
          handlerRef.current(ev);
        } catch {}
      };
      es.onerror = () => {
        if (es && es.readyState === EventSource.CLOSED) {
          if (reconnectTimer) window.clearTimeout(reconnectTimer);
          reconnectTimer = window.setTimeout(connect, 2000);
        }
      };
    };
    connect();
    return () => {
      cancelled = true;
      if (reconnectTimer) window.clearTimeout(reconnectTimer);
      if (es) es.close();
    };
  }, [app, projectId]);
}

function eventCampaignId(ev: AppEventEnvelope<unknown>): number | null {
  const data = ev.data && typeof ev.data === "object" ? ev.data as Record<string, unknown> : {};
  const raw = data.campaign_id ?? data.id;
  const id = typeof raw === "number" ? raw : typeof raw === "string" ? Number(raw) : NaN;
  return Number.isFinite(id) && id > 0 ? id : null;
}

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}

interface Campaign {
  id: number;
  name: string;
  description?: string;
  status: string;
  channel: string;
  sender_address?: string;
  subject?: string;
  body_text?: string;
  body_html?: string;
  template_name?: string;
  list_id?: number | null;
  segment_id?: number | null;
  schedule_kind: string;
  scheduled_at?: string;
  batch_size?: number;
  tick_interval_seconds?: number;
  job_ids?: string;
  created_at?: string;
  updated_at?: string;
  started_at?: string;
  completed_at?: string;
  archived_at?: string;
  error?: string;
  stats?: Record<string, number>;
  audience?: AudienceInfo;
}

interface AudienceInfo {
  kind?: string;
  id?: number;
  count?: number;
  raw_count?: number;
  eligible_count?: number;
  excluded_count?: number;
  excluded_by_reason?: Record<string, number>;
  contact_ids?: number[];
  recipients?: Array<{ contact_id: number; address: string }>;
  error?: string;
}

interface Recipient {
  id: number;
  campaign_id: number;
  contact_id: number;
  address: string;
  status: string;
  messaging_id?: number;
  attempt_count: number;
  sent_at?: string;
  error?: string;
}

interface List { id: number; name: string; slug: string; default_sender_email?: string; default_sender_phone?: string; }
interface Segment { id: number; name: string; kind: string; cached_count?: number; list_id?: number | null; }
interface CRMContact { id: number; display_name?: string; company?: string; primary_email?: string; primary_phone?: string; }

const API = "/api/apps/campaigns";
const CRM_API = "/api/apps/crm";

const STATUS_COLORS: Record<string, string> = {
  draft: "border-border text-text-muted",
  scheduled: "border-accent/40 text-accent",
  materialising: "border-warn/40 text-warn",
  sending: "border-warn/40 text-warn",
  paused: "border-warn/40 text-warn",
  sent: "border-accent/60 text-accent bg-accent/10",
  cancelled: "border-red/40 text-red",
  failed: "border-red/40 text-red",
};

const STATUS_LABELS: Record<string, string> = { materialising: "preparing" };

// Page size of the recipient table.
const PAGE = 100;

function fmt(s: string | undefined) {
  if (!s) return "";
  try { return new Date(s).toLocaleString(); } catch { return s; }
}

export default function CampaignsPanel({ projectId, installId }: NativePanelProps) {
  const [campaigns, setCampaigns] = useState<Campaign[]>([]);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [detail, setDetail] = useState<Campaign | null>(null);
  const [recipients, setRecipients] = useState<Recipient[]>([]);
  const [recipientFilter, setRecipientFilter] = useState<string>("");
  const [editorOpen, setEditorOpen] = useState<"new" | number | null>(null);
  const [scheduleOpen, setScheduleOpen] = useState(false);
  const [testOpen, setTestOpen] = useState(false);
  const [confirmDialog, setConfirmDialog] = useState<{ title: string; message: string; confirmLabel: string; destructive?: boolean; onConfirm: () => void | Promise<void> } | null>(null);
  const [errorToast, setErrorToast] = useState<string | null>(null);
  const [lists, setLists] = useState<List[]>([]);
  const [segments, setSegments] = useState<Segment[]>([]);
  const [status, setStatus] = useState("");
  const [notice, setNotice] = useState<string | null>(null);
  const [recipientTotal, setRecipientTotal] = useState(0);
  const [recipientOffset, setRecipientOffset] = useState(0);

  useEffect(() => {
    if (!notice) return;
    const id = window.setTimeout(() => setNotice(null), 5000);
    return () => window.clearTimeout(id);
  }, [notice]);

  useEffect(() => {
    if (!errorToast) return;
    const id = window.setTimeout(() => setErrorToast(null), 5000);
    return () => window.clearTimeout(id);
  }, [errorToast]);

  const params = useCallback((extra: Record<string, string> = {}, includeInstallId = true) => {
    const values: Record<string, string> = { project_id: projectId, ...extra };
    if (includeInstallId) values.install_id = String(installId);
    return new URLSearchParams(values).toString();
  }, [projectId, installId]);

  const api = useCallback(async <T,>(method: string, path: string, body?: unknown, prefix: string = API, query: Record<string, string> = {}): Promise<T> => {
    const res = await fetch(`${prefix}${path}?${params(query, prefix === API)}`, {
      method,
      credentials: "same-origin",
      headers: body ? { "Content-Type": "application/json" } : {},
      body: body ? JSON.stringify(body) : undefined,
    });
    if (!res.ok) throw new Error(await errorText(res));
    return res.json();
  }, [params]);

  const loadList = useCallback(async () => {
    try {
      const r = await api<{ campaigns?: Campaign[] }>("GET", "/campaigns");
      setCampaigns(r.campaigns || []);
      setStatus(`${(r.campaigns || []).length} campaign${(r.campaigns || []).length === 1 ? "" : "s"}`);
    } catch (e) {
      setStatus("Error: " + (e as Error).message);
    }
  }, [api]);

  const loadAudienceOptions = useCallback(async () => {
    try {
      const [ls, sg] = await Promise.all([
        api<{ lists?: List[] }>("GET", "/lists", undefined, CRM_API),
        api<{ segments?: Segment[] }>("GET", "/segments", undefined, CRM_API),
      ]);
      setLists(ls.lists || []);
      setSegments(sg.segments || []);
    } catch (e) {
      // CRM might not be installed; the audience picker handles empty.
    }
  }, [api]);

  useEffect(() => { loadList(); }, [loadList]);
  useEffect(() => { loadAudienceOptions(); }, [loadAudienceOptions]);

  // Only the newest request may write: a slow answer for the previous
  // campaign, filter or page must not replace the current one.
  const requestRef = useRef(0);
  const loadDetail = useCallback(async (id: number) => {
    const request = ++requestRef.current;
    const query: Record<string, string> = { limit: String(PAGE), offset: String(recipientOffset) };
    if (recipientFilter) query.status = recipientFilter;
    try {
      const [c, rs] = await Promise.all([
        api<{ campaign: Campaign }>("GET", `/campaigns/${id}`),
        api<{ recipients?: Recipient[]; total?: number }>("GET", `/campaigns/${id}/recipients`, undefined, API, query),
      ]);
      if (request !== requestRef.current) return;
      setDetail(c.campaign);
      setRecipients(rs.recipients || []);
      setRecipientTotal(rs.total ?? (rs.recipients || []).length);
    } catch (e) {
      if (request === requestRef.current) setErrorToast("Could not load the campaign: " + (e as Error).message);
    }
  }, [api, recipientFilter, recipientOffset]);

  useEffect(() => {
    if (selectedId != null) loadDetail(selectedId);
  }, [selectedId, loadDetail]);

  const select = (id: number | null) => {
    if (id === selectedId) return;
    requestRef.current++;
    setSelectedId(id);
    setDetail(null);
    setRecipients([]);
    setRecipientTotal(0);
    setRecipientFilter("");
    setRecipientOffset(0);
  };

  // A send produces several events per recipient, so refreshes are grouped.
  const refreshRef = useRef<{ timer: number | null; list: boolean; detail: boolean }>({ timer: null, list: false, detail: false });
  const refreshNow = useRef(() => {});
  refreshNow.current = () => {
    const due = refreshRef.current;
    refreshRef.current = { timer: null, list: false, detail: false };
    if (due.list) loadList();
    if (due.detail && selectedId != null) loadDetail(selectedId);
  };
  useEffect(() => () => {
    if (refreshRef.current.timer != null) window.clearTimeout(refreshRef.current.timer);
    refreshRef.current.timer = null;
  }, []);

  useAppEvents("campaigns", projectId, (ev) => {
    if (!ev.topic.startsWith("campaign.")) return;
    const quiet = ["campaign.recipient_updated", "campaign.unsubscribed", "campaign.audience_changed", "campaign.reconciled"].includes(ev.topic);
    const pending = refreshRef.current;
    if (!quiet) pending.list = true;
    if (selectedId != null && eventCampaignId(ev) === selectedId) pending.detail = true;
    if ((pending.list || pending.detail) && pending.timer == null) {
      pending.timer = window.setTimeout(() => refreshNow.current(), quiet ? 2000 : 300);
    }
  });

  // ─── Lifecycle handlers ───────────────────────────────────────

  const lifecycleAction = async <T,>(id: number, action: string, label: string, body?: unknown): Promise<T | null> => {
    try {
      const result = await api<T>("POST", `/campaigns/${id}/${action}`, body || {});
      await Promise.all([loadList(), selectedId === id ? loadDetail(id) : Promise.resolve()]);
      return result;
    } catch (e) {
      setErrorToast(`${label} failed: ` + (e as Error).message);
      // A failed start can still have changed the campaign.
      await Promise.all([loadList(), selectedId === id ? loadDetail(id) : Promise.resolve()]);
      return null;
    }
  };

  const clone = async (c: Campaign) => {
    const result = await lifecycleAction<{ campaign?: Campaign }>(c.id, "clone", "Duplicate");
    if (result?.campaign) select(result.campaign.id);
  };

  const refreshStatuses = async (c: Campaign) => {
    if (await lifecycleAction(c.id, "reconcile", "Status check")) setNotice("Statuses checked against Messaging.");
  };

  const startNow = (c: Campaign) => {
    const count = c.audience?.eligible_count ?? c.audience?.count;
    const who = typeof count === "number" && !c.audience?.error
      ? `${count.toLocaleString()} contact${count === 1 ? "" : "s"}`
      : "its whole audience";
    setConfirmDialog({
      title: "Start sending",
      message: `Send "${c.name}" by ${c.channel === "email" ? "email" : channelLabel(c.channel)} to ${who} now? Messages already sent cannot be recalled.`,
      confirmLabel: "Start sending",
      onConfirm: async () => { await lifecycleAction(c.id, "start_now", "Start"); },
    });
  };

  const archive = (c: Campaign) => setConfirmDialog({
    title: "Archive campaign",
    message: ["scheduled", "materialising", "sending", "paused"].includes(c.status)
      ? `Archive "${c.name}"? It has not finished, so it will be cancelled and nothing more will be sent.`
      : `Archive "${c.name}"? It disappears from this list. Its delivery history is kept.`,
    confirmLabel: "Archive",
    destructive: true,
    onConfirm: async () => {
      try {
        await api("DELETE", `/campaigns/${c.id}`);
        await loadList();
        if (selectedId === c.id) select(null);
      } catch (e) {
        setErrorToast("Archive failed: " + (e as Error).message);
      }
    },
  });

  const cancelCampaign = (c: Campaign) => setConfirmDialog({
    title: "Cancel campaign",
    message: `Cancel "${c.name}"? Nobody else will receive it, and it cannot be restarted.`,
    confirmLabel: "Stop campaign",
    destructive: true,
    onConfirm: async () => { await lifecycleAction(c.id, "cancel", "Cancel"); },
  });

  const handleSaveCampaign = async (which: "new" | number, body: Partial<Campaign>) => {
    try {
      if (which === "new") {
        const r = await api<{ campaign: Campaign }>("POST", "/campaigns", body);
        await loadList();
        select(r.campaign.id);
      } else {
        await api("PATCH", `/campaigns/${which}`, body);
        await loadList();
        if (selectedId === which) await loadDetail(which);
      }
      setEditorOpen(null);
    } catch (e) {
      setErrorToast("Save failed: " + (e as Error).message);
    }
  };

  // ─── Render ───────────────────────────────────────────────────

  return (
    <div className="h-full flex relative">
      {/* Left rail */}
      <aside className={`${selectedId != null ? "hidden sm:flex" : "flex"} w-full sm:w-80 shrink-0 border-r border-border flex-col`}>
        <div className="p-3 border-b border-border flex items-center gap-2">
          <h1 className="text-sm text-text font-semibold flex-1">Campaigns</h1>
          <button
            type="button"
            onClick={() => setEditorOpen("new")}
            className="px-2 py-1 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg"
          >+ New</button>
        </div>
        <div className="flex-1 overflow-auto">
          {campaigns.length === 0 ? (
            <div className="p-4 text-text-muted text-xs">
              No campaigns yet. Create one targeting a CRM segment to send a broadcast.
            </div>
          ) : (
            <ul>
              {campaigns.map((c) => (
                <li key={c.id}>
                <button
                  type="button"
                  onClick={() => select(c.id)}
                  aria-current={c.id === selectedId}
                  className={`w-full text-left px-3 py-2 border-b border-border hover:bg-bg-hover ${
                    c.id === selectedId ? "bg-bg-input" : ""
                  }`}
                >
                  <div className="flex items-center gap-2">
                    <span className="text-sm text-text font-medium truncate flex-1">{c.name}</span>
                    <StatusPill status={c.status} />
                  </div>
                  <div className="text-xs text-text-muted truncate">
                    {channelLabel(c.channel)} · {campaignWhen(c)}
                  </div>
                </button>
                </li>
              ))}
            </ul>
          )}
        </div>
        <div className="p-2 text-xs text-text-dim border-t border-border">{status}</div>
      </aside>

      {/* Detail */}
      <main className={`${selectedId == null ? "hidden sm:block" : ""} flex-1 min-w-0 overflow-auto p-4`}>
        {selectedId != null && (
          <button type="button" onClick={() => select(null)} className="sm:hidden mb-3 text-sm text-text-muted hover:text-text">Back to campaigns</button>
        )}
        {!detail ? (
          <div className="text-text-muted text-sm text-center mt-12">
            {selectedId ? "Loading…" : "Pick a campaign to see details, or create a new one."}
          </div>
        ) : (
          <div className="w-full space-y-6">
            <header className="flex flex-wrap items-start justify-between gap-3">
              <div className="min-w-0">
                <h1 className="text-xl text-text font-semibold flex items-center gap-2">
                  {detail.name}
                  <StatusPill status={detail.status} />
                </h1>
                <p className="text-text-muted text-sm">
                  {channelLabel(detail.channel)}
                  {detail.scheduled_at ? ` · scheduled ${fmt(detail.scheduled_at)}` : ""}
                  {detail.started_at ? ` · started ${fmt(detail.started_at)}` : ""}
                  {detail.completed_at ? ` · completed ${fmt(detail.completed_at)}` : ""}
                </p>
                {detail.error && (
                  <p className={`text-sm mt-1 ${detail.status === "failed" ? "text-red" : "text-text"}`}>{detail.error}</p>
                )}
              </div>
              <div className="flex flex-wrap gap-2">
                <CampaignActions
                  c={detail}
                  onEdit={() => setEditorOpen(detail.id)}
                  onClone={() => clone(detail)}
                  onSchedule={() => setScheduleOpen(true)}
                  onStartNow={() => startNow(detail)}
                  onPause={() => lifecycleAction(detail.id, "pause", "Pause")}
                  onResume={() => lifecycleAction(detail.id, "resume", "Resume")}
                  onCancel={() => cancelCampaign(detail)}
                  onSendTest={() => setTestOpen(true)}
                  onReconcile={() => refreshStatuses(detail)}
                  onArchive={() => archive(detail)}
                />
              </div>
            </header>

            <StatsCard stats={detail.stats || {}} channel={detail.channel} />

            {(recipientTotal > 0 || recipientFilter) && <section>
              <div className="flex items-center justify-between mb-2">
                <h2 className="text-xs uppercase tracking-wide text-text-dim">Recipients ({recipientTotal.toLocaleString()})</h2>
                <select
                  value={recipientFilter}
                  onChange={(e) => { setRecipientFilter(e.target.value); setRecipientOffset(0); }}
                  aria-label="Filter recipients by status"
                  className="bg-bg-input border border-border rounded text-xs px-2 py-1"
                >
                  <option value="">all</option>
                  {["pending", "sending", "sent", "delivered", "opened", "clicked", "bounced", "complained", "failed", "skipped", "unsubscribed"].map((s) => (
                    <option key={s} value={s}>{s}</option>
                  ))}
                </select>
              </div>
              {recipients.length === 0 ? (
                <p className="text-text-muted text-sm">No recipients with this status.</p>
              ) : (
                <ul className="border border-border rounded divide-y divide-border text-sm max-h-96 overflow-auto">
                  {recipients.map((r) => (
                    <li key={r.id} className="px-2 py-1 flex items-center gap-2">
                      <span className={`text-xs px-1.5 py-0.5 rounded ${recipientStatusClass(r.status)}`}>{r.status}</span>
                      <span className="text-text truncate flex-1" title={r.address}>{r.address || `Contact #${r.contact_id}`}</span>
                      {r.attempt_count > 1 && (
                        <span className="text-xs text-text-dim">attempt {r.attempt_count}</span>
                      )}
                      {r.error && (
                        <span className={`text-xs truncate max-w-sm ${r.status === "failed" || r.status === "bounced" ? "text-red" : "text-text-muted"}`} title={r.error}>{recipientReason(r.error)}</span>
                      )}
                    </li>
                  ))}
                </ul>
              )}
              {recipientTotal > PAGE && (
                <div className="flex items-center gap-2 mt-2 text-xs text-text-muted">
                  <span className="flex-1">{recipientOffset + 1}–{Math.min(recipientOffset + PAGE, recipientTotal)} of {recipientTotal.toLocaleString()}</span>
                  <ActBtn disabled={recipientOffset === 0} onClick={() => setRecipientOffset(Math.max(0, recipientOffset - PAGE))}>Previous</ActBtn>
                  <ActBtn disabled={recipientOffset + PAGE >= recipientTotal} onClick={() => setRecipientOffset(recipientOffset + PAGE)}>Next</ActBtn>
                </div>
              )}
            </section>}

            <section>
              <h2 className="text-xs uppercase tracking-wide text-text-dim mb-2">Message</h2>
              <div className="border border-border rounded p-3 space-y-2 text-sm">
                <div><span className="text-text-muted">From: </span><span className="text-text">{detail.sender_address || <span className="text-text-dim">default sender</span>}</span></div>
                {detail.channel === "email" && detail.subject && <div><span className="text-text-muted">Subject: </span><span className="text-text">{detail.subject}</span></div>}
                {detail.template_name && <div><span className="text-text-muted">Template: </span><span className="text-text">{detail.template_name}</span></div>}
                {(detail.body_html || detail.body_text) && <MessagePreview text={detail.body_text} html={detail.channel === "email" ? detail.body_html : ""} />}
                {!detail.body_html && !detail.body_text && !detail.template_name && <div className="text-text-dim">No message written yet.</div>}
              </div>
            </section>

            <section>
              <h2 className="text-xs uppercase tracking-wide text-text-dim mb-2">Audience</h2>
              <div className="border border-border rounded p-3 text-sm space-y-3">
                {detail.segment_id != null && (
                  <AudienceSummary
                    label="Segment"
                    name={segments.find((s) => s.id === detail.segment_id)?.name || `#${detail.segment_id}`}
                    audience={detail.audience}
                  />
                )}
                {detail.list_id != null && (
                  <AudienceSummary
                    label="List"
                    name={lists.find((l) => l.id === detail.list_id)?.name || `#${detail.list_id}`}
                    audience={detail.audience}
                  />
                )}
                {detail.segment_id == null && detail.list_id == null && (
                  <span className="text-text-dim">No audience selected. Edit the campaign to choose a CRM list or segment.</span>
                )}
              </div>
            </section>
          </div>
        )}
      </main>

      {(editorOpen === "new" || (editorOpen !== null && detail?.id === editorOpen)) && (
        <CampaignEditorModal
          editing={editorOpen === "new" ? null : detail}
          lists={lists}
          segments={segments}
          resolveAudience={async (channel, kind, id) => {
            const query = { channel, [kind === "segment" ? "segment_id" : "list_id"]: String(id) };
            const result = await api<{ audience: AudienceInfo }>("GET", "/audience", undefined, API, query);
            return result.audience;
          }}
          onCancel={() => setEditorOpen(null)}
          onSubmit={(body) => handleSaveCampaign(editorOpen, body)}
        />
      )}

      {scheduleOpen && detail && (
        <ScheduleModal
          campaign={detail}
          onCancel={() => setScheduleOpen(false)}
          onSubmit={async (when) => {
            if (await lifecycleAction(detail.id, "schedule", "Schedule", { scheduled_at: when })) setScheduleOpen(false);
          }}
        />
      )}

      {testOpen && detail && (
        <SendTestModal
          campaign={detail}
          onCancel={() => setTestOpen(false)}
          searchContacts={async (q) => (await api<{ contacts?: CRMContact[] }>("GET", "/contacts", undefined, CRM_API, { q, limit: "20" })).contacts || []}
          onSubmit={async (contact) => {
            if (await lifecycleAction(detail.id, "send_test", "Test", { contact_id: contact.id })) {
              setTestOpen(false);
              setNotice(`Test sent to ${contactAddress(contact, detail.channel)}.`);
            }
          }}
        />
      )}

      {confirmDialog && (
        <ConfirmDialog
          state={confirmDialog}
          onClose={() => setConfirmDialog(null)}
        />
      )}

      {errorToast
        ? <Toast error message={errorToast} onDismiss={() => setErrorToast(null)} />
        : notice && <Toast message={notice} onDismiss={() => setNotice(null)} />}
    </div>
  );
}

// ─── Status pill + per-recipient class ─────────────────────────────

function StatusPill({ status }: { status: string }) {
  const cls = STATUS_COLORS[status] || "border-border text-text-muted";
  return <span className={`text-xs px-1.5 py-0.5 rounded border whitespace-nowrap font-normal ${cls}`}>{STATUS_LABELS[status] || status}</span>;
}

function recipientStatusClass(s: string) {
  if (s === "sent" || s === "delivered" || s === "opened" || s === "clicked") return "bg-accent/10 text-accent";
  if (s === "bounced" || s === "complained" || s === "failed") return "bg-red/15 text-red";
  if (s === "unsubscribed") return "bg-warn/15 text-warn";
  if (s === "skipped") return "bg-border text-text-dim";
  if (s === "sending") return "bg-warn/15 text-warn";
  return "bg-border text-text-muted";
}

// ─── Stats card ────────────────────────────────────────────────────

function StatsCard({ stats, channel }: { stats: Record<string, number>; channel: string }) {
  const n = (...keys: string[]) => keys.reduce((sum, key) => sum + (stats[key] || 0), 0);
  const total = Object.values(stats).reduce((a, b) => a + b, 0);
  if (total === 0) return null;
  // Each recipient has one status, the furthest it reached, so the wider
  // groups add up the narrower ones.
  const delivered = n("delivered", "opened", "clicked", "unsubscribed", "complained");
  const accepted = delivered + n("sent", "bounced");
  const opened = n("opened", "clicked");
  const bounced = n("bounced");
  const waiting = n("pending", "sending");
  const undelivered = n("failed", "skipped");
  const rate = (part: number, whole: number) => whole ? `${((part / whole) * 100).toFixed(part && part / whole < 0.1 ? 1 : 0)}%` : "–";
  const bar = [
    { label: "Delivered", value: delivered, cls: "bg-accent" },
    { label: "Sent, not confirmed", value: n("sent"), cls: "bg-accent/40" },
    { label: "Bounced or failed", value: bounced + n("failed"), cls: "bg-red" },
    { label: "Skipped", value: n("skipped"), cls: "bg-text-dim" },
    { label: "Waiting", value: waiting, cls: "bg-border" },
  ].filter((part) => part.value > 0);
  return (
    <section className="border border-border rounded p-3 space-y-3">
      <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
        <Stat label="Sent" value={accepted.toLocaleString()} note={`of ${total.toLocaleString()}`} />
        <Stat label="Delivered" value={rate(delivered, accepted)} note={delivered.toLocaleString()} />
        {channel === "email" && <Stat label="Opened" value={rate(opened, delivered)} note={opened.toLocaleString()} />}
        {channel === "email" && <Stat label="Clicked" value={rate(n("clicked"), delivered)} note={n("clicked").toLocaleString()} />}
        <Stat label="Bounced" value={rate(bounced, accepted)} note={bounced.toLocaleString()} alert={bounced > 0 && bounced / accepted >= 0.05} />
        {channel === "email" && <Stat label="Unsubscribed" value={rate(n("unsubscribed"), delivered)} note={n("unsubscribed").toLocaleString()} />}
        {channel === "email" && <Stat label="Spam reports" value={rate(n("complained"), delivered)} note={n("complained").toLocaleString()} alert={n("complained") > 0} />}
        <Stat label="Not sent" value={undelivered.toLocaleString()} note={`${n("failed").toLocaleString()} failed, ${n("skipped").toLocaleString()} skipped`} />
      </div>
      <div className="h-1.5 rounded overflow-hidden flex gap-px">
        {bar.map((part) => (
          <div key={part.label} className={part.cls} style={{ width: `${(part.value / total) * 100}%`, minWidth: 2 }} title={`${part.label}: ${part.value.toLocaleString()}`} />
        ))}
      </div>
      <div className="flex flex-wrap gap-3 text-xs text-text-muted">
        {bar.map((part) => (
          <span key={part.label} className="flex items-center gap-1.5">
            <span className={`w-2 h-2 rounded ${part.cls}`} />{part.label} {part.value.toLocaleString()}
          </span>
        ))}
      </div>
    </section>
  );
}

function Stat({ label, value, note, alert }: { label: string; value: string; note: string; alert?: boolean }) {
  return (
    <div>
      <div className="text-xs text-text-muted">{label}</div>
      <div className={`text-lg font-semibold ${alert ? "text-red" : "text-text"}`}>{value}</div>
      <div className="text-xs text-text-dim">{note}</div>
    </div>
  );
}

// The email is untrusted markup: the empty sandbox blocks scripts, forms and
// access to the dashboard.
function MessagePreview({ text, html }: { text?: string; html?: string }) {
  const [view, setView] = useState<"html" | "text">("html");
  const showHTML = !!html && (view === "html" || !text);
  return (
    <div className="space-y-2">
      {!!html && !!text && (
        <div className="flex gap-2">
          <ActBtn primary={showHTML} onClick={() => setView("html")}>Email</ActBtn>
          <ActBtn primary={!showHTML} onClick={() => setView("text")}>Plain text</ActBtn>
        </div>
      )}
      {showHTML
        ? <iframe title="Email preview" sandbox="" srcDoc={html} className="w-full bg-white border border-border rounded" style={{ height: 420 }} />
        : <pre className="whitespace-pre-wrap font-sans text-sm text-text bg-bg-input rounded p-3 max-h-96 overflow-auto">{text}</pre>}
    </div>
  );
}

function AudienceSummary({ label, name, audience: apiAudience }: { label: string; name: string; audience?: AudienceInfo }) {
  const eligible = apiAudience?.eligible_count ?? apiAudience?.count;
  const raw = apiAudience?.raw_count;
  const excluded = apiAudience?.excluded_count;
  const contacts = apiAudience?.recipients || [];
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <div>
          <span className="text-text-muted">{label}: </span>
          <span className="text-text">{name}</span>
        </div>
        {typeof eligible === "number" && !apiAudience?.error && (
          <span className="text-xs text-text">{eligible.toLocaleString()} will receive it</span>
        )}
        {typeof raw === "number" && !apiAudience?.error && <span className="text-xs text-text-muted">of {raw.toLocaleString()} members</span>}
        {!!excluded && <span className="text-xs text-text-muted">{excluded.toLocaleString()} excluded</span>}
      </div>
      {apiAudience?.error && (
        <div className="text-xs text-red">Audience check failed: {apiAudience.error}</div>
      )}
      {apiAudience?.excluded_by_reason && Object.keys(apiAudience.excluded_by_reason).length > 0 && (
        <div className="flex flex-wrap gap-1.5 text-xs text-text-dim">
          {Object.entries(apiAudience.excluded_by_reason).map(([reason, value]) => (
            <span key={reason} className="border border-border rounded px-1.5 py-0.5">{reason.replaceAll("_", " ")}: {value}</span>
          ))}
        </div>
      )}
      {contacts.length > 0 && (
        <ul className="divide-y divide-border border border-border rounded">
          {contacts.map((c) => (
            <li key={c.contact_id} className="px-2 py-1.5 text-text truncate">{c.address}</li>
          ))}
        </ul>
      )}
      {typeof eligible === "number" && contacts.length > 0 && eligible > contacts.length && (
        <div className="text-xs text-text-dim">Showing the first {contacts.length} of {eligible.toLocaleString()}.</div>
      )}
    </div>
  );
}

// ─── Campaign actions ──────────────────────────────────────────────

function CampaignActions({ c, onEdit, onClone, onSchedule, onStartNow, onPause, onResume, onCancel, onSendTest, onReconcile, onArchive }: {
  c: Campaign;
  onEdit: () => void;
  onClone: () => void;
  onSchedule: () => void;
  onStartNow: () => void;
  onPause: () => void;
  onResume: () => void;
  onCancel: () => void;
  onSendTest: () => void;
  onReconcile: () => void;
  onArchive: () => void;
}) {
  const editable = c.status === "draft" || c.status === "paused" || c.status === "failed";
  const cancellable = ["scheduled", "materialising", "sending", "paused"].includes(c.status);
  const startable = c.status === "draft" || c.status === "scheduled" || c.status === "failed";
  const checkable = ["sending", "paused", "sent", "cancelled"].includes(c.status);
  return (
    <>
      {editable && <ActBtn onClick={onEdit}>Edit</ActBtn>}
      <ActBtn onClick={onClone}>Duplicate</ActBtn>
      <ActBtn onClick={onSendTest}>Send test</ActBtn>
      {checkable && <ActBtn onClick={onReconcile}>Refresh statuses</ActBtn>}
      {c.status === "draft" && <ActBtn onClick={onSchedule}>Schedule</ActBtn>}
      {startable && <ActBtn primary onClick={onStartNow}>Start now</ActBtn>}
      {c.status === "sending" && <ActBtn onClick={onPause}>Pause</ActBtn>}
      {c.status === "paused" && <ActBtn primary onClick={onResume}>Resume</ActBtn>}
      {cancellable && <ActBtn destructive onClick={onCancel}>Cancel</ActBtn>}
      <ActBtn destructive onClick={onArchive}>Archive</ActBtn>
    </>
  );
}

function ActBtn({ children, onClick, primary, destructive, disabled }: { children: React.ReactNode; onClick: () => void; primary?: boolean; destructive?: boolean; disabled?: boolean }) {
  const cls = primary
    ? "border-accent text-accent hover:bg-accent hover:text-bg"
    : destructive
    ? "border-red/50 text-red hover:bg-red/10"
    : "border-border text-text-muted hover:bg-bg-hover";
  return (
    <button type="button" onClick={onClick} disabled={disabled} className={`text-xs px-2 py-1 border rounded disabled:opacity-50 ${cls}`}>{children}</button>
  );
}

// ─── Editor modal ──────────────────────────────────────────────────

function CampaignEditorModal({ editing, lists, segments, resolveAudience, onCancel, onSubmit }: {
  editing?: Campaign | null;
  lists: List[];
  segments: Segment[];
  resolveAudience: (channel: string, kind: "segment" | "list", id: number) => Promise<AudienceInfo>;
  onCancel: () => void;
  onSubmit: (body: Partial<Campaign>) => void | Promise<void>;
}) {
  const isEdit = !!editing;
  const [name, setName] = useState(editing?.name || "");
  const [description, setDescription] = useState(editing?.description || "");
  const [channel, setChannel] = useState<string>(editing?.channel || "email");
  const [sender, setSender] = useState(editing?.sender_address || "");
  const [subject, setSubject] = useState(editing?.subject || "");
  const [body, setBody] = useState(editing?.body_text || "");
  const [bodyHTML, setBodyHTML] = useState(editing?.body_html || "");
  const [audienceKind, setAudienceKind] = useState<"segment" | "list">(editing?.segment_id || (!editing?.list_id && segments.length > 0) ? "segment" : "list");
  const [segmentID, setSegmentID] = useState<number | "">(editing?.segment_id ?? "");
  const [listID, setListID] = useState<number | "">(editing?.list_id ?? "");
  const [batchSize, setBatchSize] = useState<string>(editing?.batch_size ? String(editing.batch_size) : "");
  const [tickInterval, setTickInterval] = useState<string>(editing?.tick_interval_seconds ? String(editing.tick_interval_seconds) : "");
  const [busy, setBusy] = useState(false);
  const [audienceInfo, setAudienceInfo] = useState<AudienceInfo | null>(null);
  const [audienceBusy, setAudienceBusy] = useState(false);

  useEffect(() => {
    const id = audienceKind === "segment" ? segmentID : listID;
    if (!id) {
      setAudienceInfo(null);
      return;
    }
    let cancelled = false;
    const timer = window.setTimeout(async () => {
      setAudienceBusy(true);
      try {
        const info = await resolveAudience(channel, audienceKind, Number(id));
        if (!cancelled) setAudienceInfo(info);
      } catch (error) {
        if (!cancelled) setAudienceInfo({ error: (error as Error).message });
      } finally {
        if (!cancelled) setAudienceBusy(false);
      }
    }, 150);
    return () => { cancelled = true; window.clearTimeout(timer); };
  }, [audienceKind, channel, listID, segmentID, resolveAudience]);

  const submit = async () => {
    if (!name.trim()) return;
    setBusy(true);
    try {
      const payload: Partial<Campaign> = {
        name: name.trim(),
        description: description.trim(),
        channel,
        sender_address: sender.trim(),
        subject: subject.trim(),
        body_text: body,
        body_html: bodyHTML.trim(),
        list_id: audienceKind === "list" && listID ? Number(listID) : null,
        segment_id: audienceKind === "segment" && segmentID ? Number(segmentID) : null,
      };
      if (batchSize) payload.batch_size = Number(batchSize);
      if (tickInterval) payload.tick_interval_seconds = Number(tickInterval);
      await onSubmit(payload);
    } finally { setBusy(false); }
  };

  return (
    <ModalShell
      title={isEdit ? `Edit — ${editing!.name}` : "New campaign"}
      onCancel={onCancel}
      footer={
        <>
          <button
            type="button"
            onClick={submit}
            disabled={busy || !name.trim()}
            className="px-3 py-1 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg disabled:opacity-50"
          >{busy ? "Saving…" : (isEdit ? "Save" : "Create")}</button>
          <button type="button" onClick={onCancel} disabled={busy}
            className="px-3 py-1 text-sm border border-border rounded hover:bg-bg-input disabled:opacity-50">
            Cancel
          </button>
        </>
      }
    >
      <div className="grid gap-2 items-center" style={{ gridTemplateColumns: "7rem minmax(0, 1fr)" }}>
        <label className="text-text-muted">Name</label>
        <input type="text" value={name} onChange={(e) => setName(e.target.value)} autoFocus
          className="bg-bg-input border border-border rounded px-2 py-1" placeholder="July product update" />
        <label className="text-text-muted">Description</label>
        <input type="text" value={description} onChange={(e) => setDescription(e.target.value)}
          className="bg-bg-input border border-border rounded px-2 py-1" />
        <label className="text-text-muted">Channel</label>
        <select value={channel} onChange={(e) => setChannel(e.target.value)}
          className="bg-bg-input border border-border rounded px-2 py-1">
          {["email", "sms", "whatsapp"].map((c) => <option key={c} value={c}>{c}</option>)}
        </select>
        <label className="text-text-muted">From</label>
        <input type="text" value={sender} onChange={(e) => setSender(e.target.value)}
          placeholder={channel === "email" ? "hello@example.com" : "+15551234567"}
          className="bg-bg-input border border-border rounded px-2 py-1" />
        {channel === "email" && (
          <>
            <label className="text-text-muted">Subject</label>
            <input type="text" value={subject} onChange={(e) => setSubject(e.target.value)}
              className="bg-bg-input border border-border rounded px-2 py-1" />
          </>
        )}
        <label className="text-text-muted self-start mt-1">Body</label>
        <textarea value={body} onChange={(e) => setBody(e.target.value)} rows={6}
          className="bg-bg-input border border-border rounded px-2 py-1 font-mono text-xs" />
        {channel === "email" && (
          <>
            <label className="text-text-muted self-start mt-1">HTML</label>
            <textarea value={bodyHTML} onChange={(e) => setBodyHTML(e.target.value)} rows={4}
              placeholder="Optional. Leave empty to send the plain text above."
              className="bg-bg-input border border-border rounded px-2 py-1 font-mono text-xs" />
          </>
        )}
      </div>
      <hr className="border-border my-3" />
      <div className="space-y-2">
        <h3 className="text-xs uppercase tracking-wide text-text-dim">Audience</h3>
        <div className="flex items-center gap-2 text-xs">
          <label className="flex items-center gap-1.5">
            <input type="radio" checked={audienceKind === "segment"} onChange={() => setAudienceKind("segment")} /> Segment
          </label>
          <label className="flex items-center gap-1.5">
            <input type="radio" checked={audienceKind === "list"} onChange={() => setAudienceKind("list")} /> List
          </label>
        </div>
        {audienceKind === "segment" ? (
          <select value={segmentID === "" ? "" : String(segmentID)}
            onChange={(e) => setSegmentID(e.target.value === "" ? "" : Number(e.target.value))}
            className="bg-bg-input border border-border rounded px-2 py-1 w-full text-sm">
            <option value="">— pick a segment —</option>
            {segments.map((s) => (
              <option key={s.id} value={s.id}>
                {s.name} ({s.kind}{typeof s.cached_count === "number" ? `, ~${s.cached_count}` : ""})
              </option>
            ))}
          </select>
        ) : (
          <select value={listID === "" ? "" : String(listID)}
            onChange={(e) => setListID(e.target.value === "" ? "" : Number(e.target.value))}
            className="bg-bg-input border border-border rounded px-2 py-1 w-full text-sm">
            <option value="">— pick a list —</option>
            {lists.map((l) => (
              <option key={l.id} value={l.id}>{l.name}</option>
            ))}
          </select>
        )}
        {audienceBusy && <div className="text-xs text-text-dim">Checking {channel} eligibility…</div>}
        {!audienceBusy && audienceInfo && !audienceInfo.error && (
          <div className="text-xs flex flex-wrap gap-2">
            <span className="text-accent">{audienceInfo.eligible_count ?? audienceInfo.count ?? 0} will receive it</span>
            <span className="text-text-muted">of {audienceInfo.raw_count ?? 0} members</span>
            {!!audienceInfo.excluded_count && <span className="text-text-muted">{audienceInfo.excluded_count} excluded</span>}
          </div>
        )}
        {audienceInfo?.error && <div className="text-xs text-red">Audience check failed: {audienceInfo.error}</div>}
      </div>
      <hr className="border-border my-3" />
      <div className="grid gap-2 items-center text-xs" style={{ gridTemplateColumns: "7rem minmax(0, 1fr)" }}>
        <label className="text-text-muted">Messages per run</label>
        <input type="number" min={1} value={batchSize} onChange={(e) => setBatchSize(e.target.value)}
          placeholder="default 100" className="bg-bg-input border border-border rounded px-2 py-1" />
        <label className="text-text-muted">Seconds between</label>
        <input type="number" min={1} value={tickInterval} onChange={(e) => setTickInterval(e.target.value)}
          placeholder="default 60" className="bg-bg-input border border-border rounded px-2 py-1" />
      </div>
    </ModalShell>
  );
}

// ─── Schedule modal ───────────────────────────────────────────────

function ScheduleModal({ campaign, onCancel, onSubmit }: {
  campaign: Campaign;
  onCancel: () => void;
  onSubmit: (when: string) => void | Promise<void>;
}) {
  const def = useMemo(() => {
    // Default to 5 minutes from now, rounded up to the next minute.
    const t = new Date(Date.now() + 5 * 60 * 1000);
    t.setSeconds(0, 0);
    return new Date(t.getTime() - t.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
  }, []);
  const [when, setWhen] = useState(def);
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    if (!when) return;
    setBusy(true);
    try {
      await onSubmit(new Date(when).toISOString());
    } finally { setBusy(false); }
  };
  return (
    <ModalShell
      title={`Schedule "${campaign.name}"`}
      onCancel={onCancel}
      footer={
        <>
          <button type="button" onClick={submit} disabled={busy}
            className="px-3 py-1 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg disabled:opacity-50">
            {busy ? "Scheduling…" : "Schedule"}
          </button>
          <button type="button" onClick={onCancel} disabled={busy}
            className="px-3 py-1 text-sm border border-border rounded hover:bg-bg-input disabled:opacity-50">
            Cancel
          </button>
        </>
      }
    >
      <div className="flex items-center gap-2">
        <label className="text-text-muted w-20">Send at</label>
        <input type="datetime-local" value={when} onChange={(e) => setWhen(e.target.value)} autoFocus
          className="flex-1 bg-bg-input border border-border rounded px-2 py-1" />
      </div>
      <p className="text-text-dim text-xs">
        Your local time. The audience is read when sending starts, so contacts added before then are included.
      </p>
    </ModalShell>
  );
}

// ─── Send-test modal ──────────────────────────────────────────────

function SendTestModal({ campaign, searchContacts, onCancel, onSubmit }: {
  campaign: Campaign;
  searchContacts: (q: string) => Promise<CRMContact[]>;
  onCancel: () => void;
  onSubmit: (contact: CRMContact) => void | Promise<void>;
}) {
  const [query, setQuery] = useState("");
  const [results, setResults] = useState<CRMContact[] | null>(null);
  const [error, setError] = useState("");
  const [picked, setPicked] = useState<CRMContact | null>(null);
  const [busy, setBusy] = useState(false);
  const searchRef = useRef(searchContacts);
  searchRef.current = searchContacts;
  useEffect(() => {
    let stale = false;
    const timer = window.setTimeout(async () => {
      try {
        const found = await searchRef.current(query.trim());
        if (!stale) { setResults(found.filter((c) => contactAddress(c, campaign.channel))); setError(""); }
      } catch (e) {
        if (!stale) setError((e as Error).message);
      }
    }, 250);
    return () => { stale = true; window.clearTimeout(timer); };
  }, [query, campaign.channel]);
  const submit = async () => {
    if (!picked) return;
    setBusy(true);
    try { await onSubmit(picked); }
    finally { setBusy(false); }
  };
  return (
    <ModalShell
      title={`Send a test of "${campaign.name}"`}
      onCancel={onCancel}
      footer={
        <>
          <button type="button" onClick={submit} disabled={busy || !picked}
            className="px-3 py-1 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg disabled:opacity-50">
            {busy ? "Sending…" : picked ? `Send to ${contactAddress(picked, campaign.channel)}` : "Send test"}
          </button>
          <button type="button" onClick={onCancel} disabled={busy}
            className="px-3 py-1 text-sm border border-border rounded hover:bg-bg-hover disabled:opacity-50">
            Cancel
          </button>
        </>
      }
    >
      <input type="search" value={query} onChange={(e) => { setQuery(e.target.value); setPicked(null); }} autoFocus
        placeholder="Search contacts by name or address" aria-label="Search contacts"
        className="w-full bg-bg-input border border-border rounded px-2 py-1" />
      {error && <p className="text-red text-xs">Could not search CRM contacts: {error}</p>}
      {results && results.length === 0 && !error && <p className="text-text-muted">No contact found with {campaign.channel === "email" ? "an email address" : "a phone number"}.</p>}
      {results && results.length > 0 && (
        <ul className="border border-border rounded divide-y divide-border max-h-60 overflow-auto">
          {results.map((c) => (
            <li key={c.id}>
              <button type="button" onClick={() => setPicked(c)} aria-pressed={picked?.id === c.id}
                className={`w-full text-left px-2 py-1.5 flex gap-2 hover:bg-bg-hover ${picked?.id === c.id ? "bg-accent/10" : ""}`}>
                <span className="text-text truncate flex-1">{c.display_name || c.company || "Unnamed contact"}</span>
                <span className="text-text-muted truncate">{contactAddress(c, campaign.channel)}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <p className="text-text-dim text-xs">The test is recorded in the contact's CRM history. It has no unsubscribe link.</p>
    </ModalShell>
  );
}

// ─── Generic modal shell + confirm dialog + toast ─────────────────

function ModalShell({ title, onCancel, children, footer }: {
  title: string;
  onCancel: () => void;
  children: React.ReactNode;
  footer: React.ReactNode;
}) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onCancel(); };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onCancel]);
  return (
    <div role="dialog" aria-modal="true" aria-label={title} className="absolute inset-0 bg-black/40 flex items-center justify-center pointer-events-auto z-10">
      <div className="bg-bg border border-border rounded-lg shadow-lg w-full max-w-2xl mx-4">
        <header className="flex items-center justify-between px-4 py-2 border-b border-border">
          <div className="text-sm text-text font-medium">{title}</div>
          <button type="button" onClick={onCancel} aria-label="Close" className="text-text-dim hover:text-text px-2"><CloseIcon /></button>
        </header>
        <div className="p-4 space-y-3 text-sm max-h-[70vh] overflow-auto">{children}</div>
        <footer className="flex items-center gap-2 px-4 py-3 border-t border-border">{footer}</footer>
      </div>
    </div>
  );
}

interface ConfirmState { title: string; message: string; confirmLabel: string; destructive?: boolean; onConfirm: () => void | Promise<void>; }
function ConfirmDialog({ state, onClose }: { state: ConfirmState; onClose: () => void }) {
  const [busy, setBusy] = useState(false);
  const handleConfirm = async () => {
    setBusy(true);
    try { await state.onConfirm(); }
    finally { setBusy(false); onClose(); }
  };
  return (
    <ModalShell title={state.title} onCancel={onClose}
      footer={
        <>
          <button type="button" onClick={handleConfirm} disabled={busy}
            className={`px-3 py-1 text-sm rounded disabled:opacity-50 ${state.destructive ? "border border-red/50 text-red hover:bg-red/10" : "border border-accent text-accent hover:bg-accent hover:text-bg"}`}>
            {busy ? "Working…" : state.confirmLabel}
          </button>
          <button type="button" onClick={onClose} disabled={busy}
            className="px-3 py-1 text-sm border border-border rounded hover:bg-bg-input disabled:opacity-50">Not now</button>
        </>
      }>
      <p className="text-text">{state.message}</p>
    </ModalShell>
  );
}

function Toast({ message, error, onDismiss }: { message: string; error?: boolean; onDismiss: () => void }) {
  return (
    <div role={error ? "alert" : "status"} className={`absolute bottom-4 right-4 z-20 max-w-sm border bg-bg-card text-text rounded shadow-lg flex items-start gap-2 p-3 text-sm ${error ? "border-red/50" : "border-border"}`}>
      <span className="flex-1 break-words">{message}</span>
      <button type="button" onClick={onDismiss} aria-label="Dismiss" className="text-text-dim hover:text-text shrink-0"><CloseIcon /></button>
    </div>
  );
}

function CloseIcon() {
  return <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18" /></svg>;
}

// ─── Wording ──────────────────────────────────────────────────────

async function errorText(res: Response): Promise<string> {
  const raw = await res.text().catch(() => "");
  try {
    const parsed = JSON.parse(raw);
    const message = parsed?.error?.message ?? parsed?.error ?? parsed?.message;
    if (typeof message === "string" && message) return message;
  } catch {}
  return raw || `the server answered ${res.status}`;
}

function channelLabel(channel: string) {
  return ({ email: "Email", sms: "SMS", whatsapp: "WhatsApp" } as Record<string, string>)[channel] || channel;
}

function campaignWhen(c: Campaign) {
  if (c.status === "scheduled" && c.scheduled_at) return `scheduled for ${fmt(c.scheduled_at)}`;
  if (c.completed_at) return `finished ${fmt(c.completed_at)}`;
  if (c.started_at) return `started ${fmt(c.started_at)}`;
  return `created ${fmt(c.created_at)}`;
}

function contactAddress(c: CRMContact, channel: string) {
  return (channel === "email" ? c.primary_email : c.primary_phone) || "";
}

function recipientReason(error: string) {
  if (error === "messaging suppression" || error === "crm: suppressed") return "On the suppression list";
  return error.replace(/^crm: /, "Excluded by CRM: ").replaceAll("_", " ");
}
