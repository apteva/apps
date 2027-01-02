import { Activity, Original, BillTable, billLabel } from "./ledger";
import { SpendChart } from "./trends";
import { useDialogs } from "./dialogs";
import { fmtMoney, precision as digitsFor, owed, type Totals } from "./money";
// BillsPanel — bills app's project.page panel. The AP mirror of
// billing's panel. Two tabs (Bills / Vendors), per-row detail with
// approve/reject/schedule/record-payment/void actions on the bill
// detail. Same money formatting + SSE pattern as billing's panel.

import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ChangeEvent as ReactChangeEvent,
  type DragEvent as ReactDragEvent,
} from "react";

import { useAppEvents } from "./events";
interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}

interface Vendor {
  id: number;
  name: string;
  email?: string;
  phone?: string;
  currency?: string;
  default_payment_method?: string;
  default_payment_terms_days?: number;
  w9_received_at?: string;
  external_id?: string;
}

interface LineItem {
  id?: number;
  description: string;
  quantity: number;
  unit_price_cents: number;
  amount_cents: number;
  tax_rate_bps: number;
}

interface Payment {
  id: number;
  bill_id?: number;
  vendor_id: number;
  amount_cents: number;
  currency: string;
  method: string;
  sent_at: string;
  notes?: string;
}

interface Audit {
  id: number;
  bill_id: number;
  actor: string;
  action: string;
  details?: unknown;
  created_at: string;
}

type BillStatus =
  | "received"
  | "approved"
  | "scheduled"
  | "paid"
  | "disputed"
  | "void";

export interface Bill {
  outstanding_minor?: number;
  adjustments?: {
    id: number;
    kind: string;
    reason: string;
    amount_minor: number;
    payment_id?: number;
    created_at: string;
  }[];
  id: number;
  vendor_id: number;
  vendor_name?: string;
  provider: "local" | "mercury" | "wise" | "bill_dot_com";
  vendor_invoice_number?: string;
  vendor_invoice_date?: string;
  status: BillStatus;
  currency: string;
  subtotal_cents: number;
  tax_cents: number;
  total_cents: number;
  amount_paid_cents: number;
  credit_minor?: number;
  source_key?: string;
  documents?: { file_id: number; label: string }[];
  due_date?: string;
  notes?: string;
  category?: string;
  gl_account?: string;
  attached_file_id?: number;
  approved_at?: string;
  approved_by?: string;
  scheduled_for?: string;
  scheduled_method?: string;
  paid_at?: string;
  voided_at?: string;
  disputed_at?: string;
  created_at?: string;
  updated_at?: string;
  line_items?: LineItem[];
  payments?: Payment[];
  audit_log?: Audit[];
}

function fmtDate(s?: string): string {
  if (!s) return "—";
  try {
    return new Date(s.slice(0, 10) + "T00:00:00").toLocaleDateString();
  } catch {
    return s;
  }
}

function fmtDateTime(s?: string): string {
  if (!s) return "—";
  try {
    return new Date(s).toLocaleString();
  } catch {
    return s;
  }
}

function dateOnly(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

const STATUS_TONE: Record<BillStatus, string> = {
  received: "bg-yellow-500/15 text-yellow-500",
  approved: "bg-accent/15 text-accent",
  scheduled: "bg-cyan-500/15 text-cyan-500",
  paid: "bg-green-500/15 text-green-500",
  disputed: "bg-orange-500/15 text-orange-500",
  void: "bg-text-dim/15 text-text-dim line-through",
};

const API = "/api/apps/bills";

export default function BillsPanel({ projectId, installId }: NativePanelProps) {
  const [tab, setTab] = useState<"bills" | "vendors">("bills");
  const queryString = useCallback(
    (extra: Record<string, string> = {}) =>
      new URLSearchParams({
        project_id: projectId,
        install_id: String(installId),
        ...extra,
      }).toString(),
    [projectId, installId],
  );
  const apiCall = useCallback(
    async <T,>(
      method: string,
      path: string,
      body?: unknown,
      query: Record<string, string> = {},
      signal?: AbortSignal,
    ): Promise<T> => {
      const r = await fetch(`${API}${path}?${queryString(query)}`, {
        method,
        signal,
        credentials: "same-origin",
        headers: body ? { "Content-Type": "application/json" } : {},
        body: body ? JSON.stringify(body) : undefined,
      });
      if (!r.ok)
        throw new Error(`${r.status}: ${await r.text().catch(() => "")}`);
      return r.json() as Promise<T>;
    },
    [queryString],
  );

  return (
    <div className="h-full flex flex-col">
      <nav className="flex gap-2 p-2 border-b border-border text-sm">
        <button
          type="button"
          onClick={() => setTab("bills")}
          className={`px-3 py-1 rounded ${
            tab === "bills" ? "bg-accent text-bg" : "hover:bg-bg-input/50"
          }`}
        >
          Bills
        </button>
        <button
          type="button"
          onClick={() => setTab("vendors")}
          className={`px-3 py-1 rounded ${
            tab === "vendors" ? "bg-accent text-bg" : "hover:bg-bg-input/50"
          }`}
        >
          Vendors
        </button>
      </nav>
      <div className="flex-1 overflow-hidden">
        {tab === "bills" ? (
          <BillsTab
            key={projectId + "-" + installId}
            projectId={projectId}
            installId={installId}
            apiCall={apiCall}
            queryString={queryString}
          />
        ) : (
          <VendorsTab
            key={projectId + "-" + installId}
            projectId={projectId}
            apiCall={apiCall}
          />
        )}
      </div>
    </div>
  );
}

export type ApiCall = <T>(
  method: string,
  path: string,
  body?: unknown,
  query?: Record<string, string>,
  signal?: AbortSignal,
) => Promise<T>;

// VendorPickModal — used by both "+ New" and the drop-on-list flow.
// Search + pick existing, or upsert a new one inline.
function VendorPickModal({
  apiCall,
  attachedFilename,
  onPick,
  onCancel,
}: {
  apiCall: ApiCall;
  attachedFilename?: string | null;
  onPick: (vendor: Vendor) => void;
  onCancel: () => void;
}) {
  const [q, setQ] = useState("");
  const [results, setResults] = useState<Vendor[]>([]);
  const [creating, setCreating] = useState(false);
  const [busy, setBusy] = useState(false);
  const [createEmail, setCreateEmail] = useState("");
  const [createName, setCreateName] = useState("");
  const [createError, setCreateError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    const t = setTimeout(async () => {
      try {
        const res = await apiCall<{ vendors: Vendor[] }>(
          "GET",
          "/vendors",
          undefined,
          q ? { q } : {},
        );
        if (!cancelled) setResults(res.vendors || []);
      } catch {
        /* swallow */
      }
    }, 200);
    return () => {
      cancelled = true;
      clearTimeout(t);
    };
  }, [q, apiCall]);

  const startCreate = () => {
    setCreateError(null);
    setCreateEmail(q.includes("@") ? q : "");
    setCreateName(q.includes("@") ? "" : q);
    setCreating(true);
  };

  const submitCreate = async () => {
    if (!createEmail.trim()) {
      setCreateError("Email is required.");
      return;
    }
    setBusy(true);
    setCreateError(null);
    try {
      const res = await apiCall<{ vendor: Vendor }>("POST", "/vendors", {
        email: createEmail,
        defaults: { name: createName || createEmail },
      });
      onPick(res.vendor);
    } catch (err) {
      setCreateError((err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="absolute inset-0 z-20 bg-bg/80 flex items-start justify-center pt-24 pointer-events-auto">
      <div className="bg-bg border border-border rounded shadow-lg w-96 max-h-[60vh] flex flex-col">
        <div className="p-3 border-b border-border">
          <h2 className="text-sm font-medium text-text">Pick a vendor</h2>
          {attachedFilename && (
            <p className="text-xs text-text-muted mt-1">
              Attaching <span className="text-accent">{attachedFilename}</span>
            </p>
          )}
          <input
            type="text"
            autoFocus
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder="Search by name or email…"
            className="w-full mt-2 bg-bg-input border border-border rounded px-2 py-1 text-sm"
          />
        </div>
        <div className="flex-1 overflow-auto">
          {creating ? (
            <div className="p-4 space-y-3">
              <div>
                <label className="block text-xs uppercase tracking-wide text-text-dim mb-1">
                  Email <span className="text-red">*</span>
                </label>
                <input
                  type="email"
                  autoFocus
                  value={createEmail}
                  onChange={(e) => setCreateEmail(e.target.value)}
                  placeholder="billing@vendor.com"
                  className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm"
                />
              </div>
              <div>
                <label className="block text-xs uppercase tracking-wide text-text-dim mb-1">
                  Name
                </label>
                <input
                  type="text"
                  value={createName}
                  onChange={(e) => setCreateName(e.target.value)}
                  placeholder="(defaults to email)"
                  className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm"
                />
              </div>
              {createError && <p className="text-xs text-red">{createError}</p>}
            </div>
          ) : results.length === 0 ? (
            <div className="p-4 text-text-muted text-xs">
              No vendors match. Use "+ Create new" below.
            </div>
          ) : (
            <ul>
              {results.map((v) => (
                <li
                  key={v.id}
                  onClick={() => onPick(v)}
                  className="px-3 py-2 cursor-pointer border-b border-border hover:bg-bg-input/50"
                >
                  <div className="text-sm text-text">{v.name}</div>
                  <div className="text-xs text-text-muted">
                    {v.email || "—"}
                  </div>
                </li>
              ))}
            </ul>
          )}
        </div>
        <div className="p-2 border-t border-border flex items-center gap-2">
          {creating ? (
            <>
              <button
                type="button"
                onClick={submitCreate}
                disabled={busy}
                className="px-3 py-1 text-sm bg-accent text-bg rounded hover:bg-accent/90 disabled:opacity-50"
              >
                Create vendor
              </button>
              <button
                type="button"
                onClick={() => {
                  setCreating(false);
                  setCreateError(null);
                }}
                disabled={busy}
                className="px-3 py-1 text-sm border border-border rounded hover:bg-bg-input"
              >
                Back
              </button>
            </>
          ) : (
            <button
              type="button"
              onClick={startCreate}
              disabled={busy}
              className="px-3 py-1 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg disabled:opacity-50"
            >
              + Create new
            </button>
          )}
          <button
            type="button"
            onClick={onCancel}
            disabled={busy}
            className="px-3 py-1 text-sm border border-border rounded hover:bg-bg-input ml-auto"
          >
            Cancel
          </button>
        </div>
      </div>
    </div>
  );
}

// ExtractedByOCRBanner — small inline notice when the bill was
// auto-filled by OCR. Reads the bill's audit log for an "extracted"
// entry; absent = silent. Rendered above the attached document
// section so the user sees the provenance before they look at the
// fields themselves.
function ExtractedByOCRBanner({ bill }: { bill: Bill }) {
  const entry = bill.audit_log?.find((a) => a.action === "extracted");
  if (!entry) return null;
  const details =
    (entry.details as
      | {
          provider?: string;
          fields_filled?: string[];
          vendor_resolved_via?: string;
        }
      | undefined) ?? {};
  const fields = details.fields_filled || [];
  return (
    <div className="border border-accent/30 bg-accent/5 rounded p-3 text-sm">
      <div className="flex items-center gap-2">
        <span className="text-[10px] uppercase tracking-wide text-accent font-semibold">
          Auto-filled by OCR
        </span>
        {details.provider && (
          <span className="text-[10px] uppercase text-text-dim">
            via {details.provider}
          </span>
        )}
      </div>
      <p className="text-text-muted text-xs mt-1">
        {fields.length > 0
          ? `Extraction filled: ${fields.join(", ")}`
          : "Extraction ran but nothing was missing."}
        {details.vendor_resolved_via && (
          <> · vendor resolved via {details.vendor_resolved_via}</>
        )}
      </p>
    </div>
  );
}

// AttachedDocumentSection — renders the bill's attached file, with
// open + replace + remove. When nothing is attached, shows a drop
// zone + "Upload" button. The replace flow uses a hidden <input
// type=file> we click programmatically.
function AttachedDocumentSection({
  bill,
  projectId,
  installId,
  onChanged,
}: {
  bill: Bill;
  projectId: string;
  installId: number;
  onChanged: () => void;
}) {
  const dialogs = useDialogs();
  const fileInputRef = useRef<HTMLInputElement>(null);
  const [busy, setBusy] = useState(false);
  const [dragOver, setDragOver] = useState(false);

  const queryString = () =>
    new URLSearchParams({
      project_id: projectId,
      install_id: String(installId),
    }).toString();

  const upload = async (f: File) => {
    setBusy(true);
    try {
      const fd = new FormData();
      fd.append("file", f);
      const r = await fetch(`${API}/bills/${bill.id}/attach?${queryString()}`, {
        method: "POST",
        credentials: "same-origin",
        body: fd,
      });
      if (!r.ok)
        throw new Error(`${r.status}: ${await r.text().catch(() => "")}`);
      onChanged();
    } catch (err) {
      dialogs.toast({
        message: `Attach failed: ${(err as Error).message}`,
        level: "error",
      });
    } finally {
      setBusy(false);
    }
  };

  const remove = async () => {
    const ok = await dialogs.confirm({
      title: "Detach the document?",
      body: "It stays in storage; this just unlinks it from the bill.",
      confirmLabel: "Detach",
      danger: true,
    });
    if (!ok) return;
    setBusy(true);
    try {
      const r = await fetch(`${API}/bills/${bill.id}/attach?${queryString()}`, {
        method: "DELETE",
        credentials: "same-origin",
      });
      if (!r.ok)
        throw new Error(`${r.status}: ${await r.text().catch(() => "")}`);
      onChanged();
    } catch (err) {
      dialogs.toast({
        message: `Detach failed: ${(err as Error).message}`,
        level: "error",
      });
    } finally {
      setBusy(false);
    }
  };

  const onFileChange = (e: ReactChangeEvent<HTMLInputElement>) => {
    const f = e.target.files?.[0];
    if (f) upload(f);
    // Allow re-uploading the same file later.
    e.target.value = "";
  };

  const onDrop = (e: ReactDragEvent) => {
    e.preventDefault();
    setDragOver(false);
    const f = e.dataTransfer.files?.[0];
    if (f) upload(f);
  };

  if (bill.attached_file_id) {
    const openHref =
      `/api/apps/storage/files/${bill.attached_file_id}/content` +
      `?project_id=${encodeURIComponent(projectId)}`;
    return (
      <section>
        {dialogs.element}
        <h2 className="text-xs uppercase tracking-wide text-text-dim mb-2">
          Original document
        </h2>
        <div className="border border-border rounded p-3 flex items-center justify-between gap-2">
          <span className="text-sm text-text inline-flex items-center gap-2">
            <svg
              xmlns="http://www.w3.org/2000/svg"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.5"
              strokeLinecap="round"
              strokeLinejoin="round"
              className="text-text-muted h-4 w-4"
              aria-hidden="true"
            >
              <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
              <polyline points="14 2 14 8 20 8" />
            </svg>
            Storage file #{bill.attached_file_id}
          </span>
          <div className="flex items-center gap-2">
            <a
              href={openHref}
              target="_blank"
              rel="noopener noreferrer"
              className="px-2 py-1 text-xs border border-border rounded hover:bg-bg-input"
            >
              Open
            </a>
            <button
              type="button"
              onClick={() => fileInputRef.current?.click()}
              disabled={busy}
              className="px-2 py-1 text-xs border border-border rounded hover:bg-bg-input disabled:opacity-50"
            >
              Replace
            </button>
            <button
              type="button"
              onClick={remove}
              disabled={busy}
              className="px-2 py-1 text-xs text-red border border-red/50 rounded hover:bg-red/10 disabled:opacity-50"
            >
              ×
            </button>
          </div>
        </div>
        <input
          ref={fileInputRef}
          type="file"
          accept="application/pdf,image/*"
          className="hidden"
          onChange={onFileChange}
        />
      </section>
    );
  }

  return (
    <section>
      {dialogs.element}
      <h2 className="text-xs uppercase tracking-wide text-text-dim mb-2">
        Original document
      </h2>
      <div
        onDragEnter={(e) => {
          e.preventDefault();
          setDragOver(true);
        }}
        onDragOver={(e) => e.preventDefault()}
        onDragLeave={() => setDragOver(false)}
        onDrop={onDrop}
        className={`border-2 border-dashed rounded p-6 text-center cursor-pointer transition-colors ${
          dragOver
            ? "border-accent bg-accent/10"
            : "border-border hover:bg-bg-input/30"
        }`}
        onClick={() => fileInputRef.current?.click()}
      >
        <p className="text-sm text-text-muted">
          {busy ? "Uploading…" : "Drop a PDF or image here, or click to browse"}
        </p>
      </div>
      <input
        ref={fileInputRef}
        type="file"
        accept="application/pdf,image/*"
        className="hidden"
        onChange={onFileChange}
      />
    </section>
  );
}

function BillsTab({
  projectId,
  installId,
  apiCall,
  queryString,
}: {
  projectId: string;
  installId: number;
  apiCall: ApiCall;
  queryString: (extra?: Record<string, string>) => string;
}) {
  const dialogs = useDialogs();
  const [list, setList] = useState<Bill[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(0);
  const [statusFilter, setStatusFilter] = useState("");
  const [dateRange, setDateRange] = useState("");
  // searchInput is bound to the field; `search` is the debounced value
  // actually sent to the server (search is server-side now so paging
  // stays correct across the whole result set, not just one page).
  const [searchInput, setSearchInput] = useState("");
  const [search, setSearch] = useState("");
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [detail, setDetail] = useState<Bill | null>(null);
  const [status, setStatus] = useState("");
  const PAGE_SIZE = 50;
  const [sort, setSort] = useState("");
  const [quick, setQuick] = useState("");
  const [checked, check] = useState<number[]>([]);
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(true);
  const [detailError, setDetailError] = useState("");
  const [revision, refresh] = useState(0);
  const active = useRef<number | null>(null);
  const locked = useRef(false);
  const listReq = useRef<AbortController | null>(null);
  const detailReq = useRef<AbortController | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  // Drop-to-create-bill flow: stash the dropped file, prompt for
  // vendor, then submit multipart to /bills/from-file.
  const [pendingFile, setPendingFile] = useState<File | null>(null);
  const [vendorPickOpen, setVendorPickOpen] = useState(false);
  const [dragOver, setDragOver] = useState(false);
  const [uploading, setUploading] = useState(false);
  // "Already paid" toggle near Upload — when on, after a file is
  // picked we collect (paid_at, method, reference) via a modal and
  // POST the bill with a `paid` block so it lands directly in 'paid'.
  const [uploadAsPaid, setUploadAsPaid] = useState(false);
  // Hidden <input type="file"> for the click-to-upload affordance on
  // the empty-state drop zone — gives users a way in besides drag-drop.
  const bareFileInputRef = useRef<HTMLInputElement>(null);

  const loadList = useCallback(async () => {
    listReq.current?.abort();
    const ctrl = (listReq.current = new AbortController());
    setLoading(true);
    setStatus("Loading…");
    try {
      const query: Record<string, string> = {
        limit: String(PAGE_SIZE),
        offset: String(page * PAGE_SIZE),
      };
      if (sort) {
        query.sort = sort.replace(/^-/, "");
        query.direction = sort.startsWith("-") ? "desc" : "asc";
      }
      if (quick) query.quick = quick;
      if (statusFilter) query.status = statusFilter;
      if (search) query.q = search;
      if (dateRange) {
        const now = new Date();
        const since = new Date(now);
        if (dateRange !== "ytd") {
          since.setMonth(now.getMonth() - parseInt(dateRange), 1);
          since.setDate(
            Math.min(
              now.getDate(),
              new Date(since.getFullYear(), since.getMonth() + 1, 0).getDate(),
            ),
          );
        } else {
          since.setMonth(0, 1);
        }
        query.since = dateOnly(since);
      }
      const res = await apiCall<{ bills: Bill[]; total: number }>(
        "GET",
        "/bills",
        undefined,
        query,
        ctrl.signal,
      );
      if (ctrl.signal.aborted) return;
      const items = res.bills || [];
      const count = res.total ?? items.length;
      if (!items.length && page > 0) {
        setPage(Math.max(0, Math.ceil(count / PAGE_SIZE) - 1));
        return;
      }
      setList(items);
      setTotal(count);
      setStatus(
        count
          ? page * PAGE_SIZE +
              1 +
              "–" +
              (page * PAGE_SIZE + items.length) +
              " of " +
              count
          : "No bills",
      );
    } catch (err) {
      if (!ctrl.signal.aborted) {
        setList([]);
        setTotal(0);
        setStatus("Error: " + (err as Error).message);
      }
    } finally {
      if (!ctrl.signal.aborted) setLoading(false);
    }
  }, [apiCall, statusFilter, dateRange, search, page, sort, quick]);

  // Debounce the search field into `search`, and reset to the first
  // page whenever the query text changes.
  useEffect(() => {
    const t = setTimeout(() => {
      setSearch(searchInput.trim());
      setPage(0);
    }, 250);
    return () => clearTimeout(t);
  }, [searchInput]);

  useEffect(() => {
    check([]);
    loadList();
    return () => listReq.current?.abort();
  }, [loadList]);
  useEffect(
    () => () => {
      detailReq.current?.abort();
      clearTimeout(timer.current);
    },
    [],
  );
  const pageCount = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const loadDetail = useCallback(
    async (id: number) => {
      if (active.current !== id) return;
      detailReq.current?.abort();
      const ctrl = (detailReq.current = new AbortController());
      setDetailError("");
      try {
        const res = await apiCall<{ bill: Bill }>(
          "GET",
          "/bills/" + id,
          undefined,
          {},
          ctrl.signal,
        );
        if (ctrl.signal.aborted || active.current !== id) return;
        if (res.bill?.id !== id)
          throw Error("Invoice response did not match selection");
        // Older sidecars ignore offset. Stop if a page contains no new IDs.
        const payments = res.bill.payments ?? [];
        if (payments.length === 200) {
          const seen = new Set(payments.map((p) => p.id));
          for (let offset = 200; !ctrl.signal.aborted; offset += 100) {
            const page = await apiCall<{ payments: Payment[] }>(
              "GET",
              "/bills/" + id + "/payments",
              undefined,
              { offset: String(offset) },
              ctrl.signal,
            );
            if (ctrl.signal.aborted || active.current !== id) return;
            const more = (page.payments || []).filter((p) => !seen.has(p.id));
            if (!more.length) break;
            for (const p of more) {
              seen.add(p.id);
              payments.push(p);
            }
            if (page.payments.length < 100) break;
          }
        }
        setDetail(res.bill);
      } catch (err) {
        if (!ctrl.signal.aborted && active.current === id) {
          setDetail(null);
          setDetailError((err as Error).message);
        }
      }
    },
    [apiCall],
  );
  const select = (id: number | null) => {
    if (locked.current) return;
    detailReq.current?.abort();
    active.current = id;
    setSelectedId(id);
    setDetail(null);
    setDetailError("");
    check([]);
    if (id !== null) loadDetail(id);
  };
  const reload = useRef(() => {});
  reload.current = () => {
    loadList();
    if (active.current !== null) loadDetail(active.current);
    else refresh((n) => n + 1);
  };
  const queueRefresh = () => {
    clearTimeout(timer.current);
    timer.current = setTimeout(() => {
      if (!locked.current) reload.current();
    }, 120);
  };
  useAppEvents("bills", projectId, () => {
    if (!locked.current && !uploading) queueRefresh();
  });

  const run = async (action: () => Promise<void>) => {
    if (locked.current || uploading) return;
    locked.current = true;
    setBusy(true);
    try {
      await action();
    } catch (err) {
      dialogs.toast({ message: (err as Error).message, level: "error" });
    } finally {
      clearTimeout(timer.current);
      if (active.current !== null)
        await Promise.all([loadList(), loadDetail(active.current)]);
      else {
        await loadList();
        refresh((n) => n + 1);
      }
      locked.current = false;
      setBusy(false);
    }
  };
  const selected = list.filter((b) => checked.includes(b.id) && owed(b) > 0);
  const bulk = async (schedule: boolean) => {
    const targets = selected.filter(
      (b) => b.status === (schedule ? "approved" : "received"),
    );
    if (!targets.length) return;
    const body = targets.map(billLabel).join("\n");
    let payload: Record<string, string> | undefined;
    if (schedule) {
      const form = await dialogs.form({
        title: "Schedule " + targets.length + " approved bills",
        body,
        fields: [
          {
            name: "scheduled_for",
            type: "date",
            label: "Payment date",
            initialValue: new Date().toISOString().slice(0, 10),
            required: true,
          },
          {
            name: "method",
            label: "Method",
            type: "select",
            initialValue: "wire",
            options: ["wire", "ach", "card", "check", "cash", "other"].map(
              (value) => ({ value, label: value }),
            ),
          },
        ],
        submitLabel: "Schedule",
      });
      if (!form) return;
      payload = form;
    } else if (
      !(await dialogs.confirm({
        title: "Approve " + targets.length + " received bills?",
        body,
        confirmLabel: "Approve selected",
      }))
    )
      return;
    const failed: number[] = [];
    for (const b of targets) {
      try {
        await apiCall(
          "POST",
          "/bills/" + b.id + (schedule ? "/schedule" : "/approve"),
          payload,
        );
      } catch (err) {
        failed.push(b.id);
        dialogs.toast({
          message: billLabel(b) + " · " + (err as Error).message,
          level: "error",
        });
      }
    }
    check(failed);
    dialogs.toast({
      message:
        targets.length -
        failed.length +
        " of " +
        targets.length +
        (schedule ? " scheduled" : " approved"),
      level: failed.length ? "error" : "info",
    });
  };
  const approve = async () => {
    if (!detail) return;
    const ok = await dialogs.confirm({
      title: "Approve this bill?",
      body: billLabel(detail) + "\nThis makes the bill eligible for payment.",
      confirmLabel: "Approve",
    });
    if (!ok) return;
    try {
      await apiCall("POST", `/bills/${detail.id}/approve`);
    } catch (err) {
      dialogs.toast({
        message: `Approve failed: ${(err as Error).message}`,
        level: "error",
      });
    }
  };

  const reject = async () => {
    if (!detail) return;
    const reason = await dialogs.text({
      title: "Reject bill",
      body:
        billLabel(detail) +
        "\nThe vendor will need to send a corrected invoice.",
      label: "Reason",
      multiline: true,
      required: true,
      submitLabel: "Reject",
    });
    if (!reason) return;
    try {
      await apiCall("POST", `/bills/${detail.id}/reject`, { reason });
    } catch (err) {
      dialogs.toast({
        message: `Reject failed: ${(err as Error).message}`,
        level: "error",
      });
    }
  };

  const schedule = async () => {
    if (!detail) return;
    const result = await dialogs.form({
      title: "Schedule payment",
      body: billLabel(detail),
      fields: [
        {
          name: "scheduled_for",
          label: "Date",
          type: "date",
          initialValue: new Date().toISOString().slice(0, 10),
          required: true,
        },
        {
          name: "method",
          label: "Method",
          type: "select",
          initialValue: "wire",
          options: [
            { value: "wire", label: "Wire" },
            { value: "check", label: "Check" },
            { value: "ach", label: "ACH" },
            { value: "card", label: "Card" },
            { value: "other", label: "Other" },
          ],
        },
      ],
      submitLabel: "Schedule",
    });
    if (!result) return;
    try {
      await apiCall("POST", `/bills/${detail.id}/schedule`, {
        scheduled_for: result.scheduled_for,
        method: result.method,
        request_key: crypto.randomUUID(),
      });
    } catch (err) {
      dialogs.toast({
        message: `Schedule failed: ${(err as Error).message}`,
        level: "error",
      });
    }
  };

  const pendingRequest = (body: unknown) => {
    const storageKey = `bills:pending:${installId}:${projectId}:${JSON.stringify(body)}`;
    const key = sessionStorage.getItem(storageKey) || crypto.randomUUID();
    sessionStorage.setItem(storageKey, key);
    return { key, clear: () => sessionStorage.removeItem(storageKey) };
  };
  const recordPayment = async () => {
    if (!detail) return;
    const remaining = owed(detail);
    const precision = digitsFor(detail.currency);
    const result = await dialogs.form({
      title: "Record outbound payment",
      body: billLabel(detail),
      fields: [
        {
          name: "amount",
          label: `Amount (${detail.currency})`,
          type: "text",
          initialValue: String(remaining / 10 ** precision),
          required: true,
        },
        {
          name: "method",
          label: "Method",
          type: "select",
          initialValue: detail.scheduled_method || "wire",
          options: [
            { value: "wire", label: "Wire" },
            { value: "check", label: "Check" },
            { value: "cash", label: "Cash" },
            { value: "ach", label: "ACH" },
            { value: "card", label: "Card" },
            { value: "other", label: "Other" },
          ],
        },
      ],
      submitLabel: "Record payment",
    });
    if (!result) return;
    const rawAmount = Number(result.amount) * 10 ** precision;
    const amount = Math.round(rawAmount);
    if (amount > remaining) {
      dialogs.toast({
        message: "Payment exceeds the outstanding balance.",
        level: "error",
      });
      return;
    }
    if (
      !Number.isSafeInteger(amount) ||
      Math.abs(rawAmount - amount) > 0.000001 ||
      amount <= 0
    ) {
      dialogs.toast({
        message: "Enter a positive amount using the currency’s precision.",
        level: "error",
      });
      return;
    }
    const request = pendingRequest({
      bill_id: detail.id,
      amount,
      method: result.method,
    });
    try {
      await apiCall("POST", "/payments", {
        bill_id: detail.id,
        amount_cents: amount,
        method: result.method,
        request_key: request.key,
      });

      request.clear();
    } catch (err) {
      dialogs.toast({
        message: `Record payment failed: ${(err as Error).message}`,
        level: "error",
      });
    }
  };

  const recordAdjustment = async () => {
    if (!detail) return;
    const result = await dialogs.form({
      title: "Record bill adjustment",
      body: billLabel(detail),
      fields: [
        {
          name: "kind",
          label: "Adjustment",
          type: "select",
          initialValue: "credit",
          options: [
            { value: "credit", label: "Supplier credit (reduce amount owed)" },
            { value: "refund", label: "Refund received" },
            { value: "reversal", label: "Reverse incorrect payment record" },
          ],
        },
        { name: "amount", label: `Amount (${detail.currency})`, type: "text" },
        {
          name: "reason",
          label: "Reason / supporting reference",
          type: "text",
        },
      ],
      submitLabel: "Record adjustment",
    });
    if (!result) return;
    const digits = digitsFor(detail.currency);
    const n = Number(result.amount) * 10 ** digits;
    if (
      !result.reason?.trim() ||
      !Number.isSafeInteger(Math.round(n)) ||
      n <= 0 ||
      Math.abs(n - Math.round(n)) > 0.000001
    ) {
      dialogs.toast({
        message: "Enter a positive amount and a reason.",
        level: "error",
      });
      return;
    }
    const request = pendingRequest({
      bill_id: detail.id,
      kind: result.kind,
      amount: n,
      reason: result.reason,
    });
    try {
      await apiCall("POST", `/bills/${detail.id}/adjustments`, {
        kind: result.kind,
        amount_minor: Math.round(n),
        reason: result.reason,
        request_key: request.key,
      });
      request.clear();
    } catch (err) {
      dialogs.toast({ message: (err as Error).message, level: "error" });
    }
  };

  // The persistent "+ New" button reuses the hidden file input from
  // the empty-state drop zone — same OCR flow, vendor pick is the
  // fallback only when the backend can't resolve a vendor.
  const newBill = () => {
    setPendingFile(null);
    bareFileInputRef.current?.click();
  };

  // submitFromFile uploads a file to /bills/from-file with the
  // optional bill_json envelope (typically {} on first try, then
  // {vendor_id} on the fallback retry after a vendor-pick prompt).
  // Returns the new bill id on success.
  const submitFromFile = async (
    f: File,
    body: Record<string, unknown> = {},
  ): Promise<number> => {
    const fd = new FormData();
    fd.append("file", f);
    fd.append("bill_json", JSON.stringify(body));
    const r = await fetch(`${API}/bills/from-file?${queryString()}`, {
      method: "POST",
      credentials: "same-origin",
      body: fd,
    });
    if (!r.ok) {
      const text = await r.text().catch(() => "");
      let message = text || `Upload failed (${r.status})`;
      try {
        const error = JSON.parse(text).error;
        if (typeof error === "string") message = error;
      } catch {
        // Non-JSON gateway errors already have a readable body.
      }
      const err = new Error(message);
      // Tag the error so onDrop can decide whether to fall back to a
      // vendor pick (the backend tells us when vendor_id is the gap).
      (err as Error & { vendorRequired?: boolean }).vendorRequired =
        message.includes("vendor_id required");
      throw err;
    }
    const j = await r.json();
    return j.bill.id;
  };

  // collectPaidBlock asks the user for the payment details to attach
  // to an "already paid" upload. Returns the paid block to send in
  // the bill_json envelope, or null if the user cancelled.
  //
  // We deliberately do NOT ask for paid_at here — the backend defaults
  // it to the OCR-extracted invoice date (which is almost always the
  // right answer for an already-paid receipt: you scan a receipt the
  // day you got it, the date on the receipt IS the payment date). On
  // invoices where OCR can't find a date, the backend falls back to
  // "now". Asking the user before we've OCR'd would force them to
  // type a date they don't know yet.
  const collectPaidBlock = async (): Promise<Record<string, string> | null> => {
    const result = await dialogs.form({
      title: "Mark as already paid",
      body:
        "Records the payment up-front and lands the bill directly in 'paid' state, skipping approve + schedule. " +
        "The payment date defaults to the invoice date (or today if not extracted).",
      fields: [
        {
          name: "method",
          label: "Method",
          type: "select",
          initialValue: "card",
          options: [
            { value: "card", label: "Card" },
            { value: "wire", label: "Wire" },
            { value: "check", label: "Check" },
            { value: "cash", label: "Cash" },
            { value: "ach", label: "ACH" },
            { value: "other", label: "Other" },
          ],
        },
        {
          name: "reference",
          label: "Reference (optional)",
          type: "text",
          placeholder: "txn id / check #",
        },
      ],
      submitLabel: "Continue & upload",
    });
    return result;
  };

  // Carries the paid block across the vendor-pick fallback round-trip
  // when the OCR path can't resolve a vendor. Module-scoped via a ref
  // so the picked-vendor handler can read it without a re-render.
  const pendingPaidRef = useRef<Record<string, string> | null>(null);

  // Bridges the VendorPickModal back to the awaiting uploadOne promise
  // so multi-file uploads can serialise over the modal correctly. When
  // a file needs vendor pick, uploadOne stashes a resolver here and
  // awaits; onVendorPicked / cancel resolves it with the picked vendor
  // or null. Without this bridge a multi-file batch would race ahead
  // and start uploading the next file while the modal is still open.
  const vendorPickResolverRef = useRef<((v: Vendor | null) => void) | null>(
    null,
  );

  // Batch progress state — null when not uploading. Drives the
  // "Uploading 2 of 5…" text in the sidebar status line.
  const [batchProgress, setBatchProgress] = useState<{
    current: number;
    total: number;
  } | null>(null);

  // uploadOne runs the OCR-first happy path for one file and falls
  // back to the vendor-pick modal when the backend tags the response
  // with vendor_id-required. Returns when the file is FULLY handled
  // (a bill was created, or the user cancelled the vendor pick) so
  // the multi-file driver can sequence the next one.
  //
  // paidBlock is supplied by the caller — for batch uploads it's
  // collected ONCE before the batch starts and reused for every file.
  const uploadOne = async (
    f: File,
    paidBlock: Record<string, string> | null,
  ): Promise<number | null> => {
    const body: Record<string, unknown> = {};
    if (paidBlock) {
      // No paid_at — backend defaults to vendor_invoice_date (then now).
      body.paid = {
        method: paidBlock.method,
        ...(paidBlock.reference ? { reference: paidBlock.reference } : {}),
      };
    }
    try {
      return await submitFromFile(f, body);
    } catch (err) {
      const e2 = err as Error & { vendorRequired?: boolean };
      if (!e2.vendorRequired) {
        throw err;
      }
      // Vendor pick fallback. Open the modal and await the user's
      // choice via the resolver bridge before retrying the submit.
      setPendingFile(f);
      if (paidBlock) pendingPaidRef.current = paidBlock;
      setVendorPickOpen(true);
      const vendor = await new Promise<Vendor | null>((resolve) => {
        vendorPickResolverRef.current = resolve;
      });
      if (!vendor) return null; // cancelled
      const retryBody: Record<string, unknown> = {
        vendor_id: vendor.id,
        ...body,
      };
      return await submitFromFile(f, retryBody);
    }
  };

  // uploadMany processes a batch of files sequentially. The "Already
  // paid" flag, if set, prompts ONCE up-front and applies to every
  // file in the batch. Per-file failures are toasted but don't stop
  // the batch — that way one bad PDF doesn't kill an evening of
  // expense scanning.
  const uploadMany = async (files: File[]) => {
    if (locked.current || uploading || files.length === 0) return;
    let paidBlock: Record<string, string> | null = null;
    if (uploadAsPaid) {
      paidBlock = await collectPaidBlock();
      if (!paidBlock) return; // user cancelled before uploading
    }
    setUploading(true);
    setBatchProgress({ current: 0, total: files.length });
    let lastBillId: number | null = null;
    let succeeded = 0;
    let failed = 0;
    let cancelled = 0;
    for (let i = 0; i < files.length; i++) {
      setBatchProgress({ current: i + 1, total: files.length });
      try {
        const id = await uploadOne(files[i], paidBlock);
        if (id == null) {
          cancelled++;
        } else {
          succeeded++;
          lastBillId = id;
        }
      } catch (err) {
        failed++;
        dialogs.toast({
          message: `${files[i].name}: ${(err as Error).message}`,
          level: "error",
        });
      }
    }
    setBatchProgress(null);
    setUploading(false);
    await loadList();
    if (lastBillId != null) select(lastBillId);
    else refresh((n) => n + 1);
    if (files.length > 1) {
      const parts = [`${succeeded} uploaded`];
      if (failed > 0) parts.push(`${failed} failed`);
      if (cancelled > 0) parts.push(`${cancelled} cancelled`);
      dialogs.toast({
        message: parts.join(", "),
        level: failed > 0 ? "error" : "info",
      });
    }
  };

  const onDrop = async (e: ReactDragEvent) => {
    e.preventDefault();
    setDragOver(false);
    const files = Array.from(e.dataTransfer.files ?? []);
    if (files.length > 0 && active.current === null) await uploadMany(files);
  };

  const onFilePicked = async (e: ReactChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files ?? []);
    // Reset the input first so re-picking the same file works.
    e.target.value = "";
    if (files.length > 0 && active.current === null) await uploadMany(files);
  };

  const onVendorPicked = async (vendor: Vendor) => {
    setVendorPickOpen(false);
    setPendingFile(null);
    pendingPaidRef.current = null;
    // If a batch upload is awaiting, hand the vendor to the resolver
    // so the loop can continue. Otherwise it's the legacy "+ New
    // empty" flow — create a vendor-only bill the way it used to.
    if (vendorPickResolverRef.current) {
      const resolve = vendorPickResolverRef.current;
      vendorPickResolverRef.current = null;
      resolve(vendor);
      return;
    }
    try {
      const j = await apiCall<{ bill: Bill }>("POST", "/bills", {
        vendor_id: vendor.id,
      });
      await loadList();
      select(j.bill.id);
    } catch (err) {
      dialogs.toast({
        message: `Create failed: ${(err as Error).message}`,
        level: "error",
      });
    }
  };

  const onVendorPickCancel = () => {
    setVendorPickOpen(false);
    setPendingFile(null);
    pendingPaidRef.current = null;
    if (vendorPickResolverRef.current) {
      const resolve = vendorPickResolverRef.current;
      vendorPickResolverRef.current = null;
      resolve(null);
    }
  };

  const voidIt = async () => {
    if (!detail) return;
    const display = `${detail.vendor_invoice_number || `#${detail.id}`} (${fmtMoney(
      detail.total_cents,
      detail.currency,
    )})`;
    const reason = await dialogs.text({
      title: `Void ${display}?`,
      body:
        "This is silent — the vendor won't know.\n" +
        "Use 'reject' instead if you want them to issue a corrected invoice.",
      label: "Optional reason",
      multiline: true,
      submitLabel: "Void bill",
    });
    if (reason === null) return;
    try {
      await apiCall("POST", `/bills/${detail.id}/void`, { reason });
    } catch (err) {
      dialogs.toast({
        message: `Void failed: ${(err as Error).message}`,
        level: "error",
      });
    }
  };

  return (
    <div
      className="h-full overflow-auto relative p-3 md:p-5"
      key={selectedId ?? "dashboard"}
      onDragEnter={(e) => {
        e.preventDefault();
        if (active.current === null) setDragOver(true);
      }}
      onDragOver={(e) => e.preventDefault()}
      onDragLeave={(e) => {
        // Only clear when leaving the outermost element.
        if (e.currentTarget === e.target) setDragOver(false);
      }}
      onDrop={onDrop}
    >
      {dialogs.element}
      {/* Always-mounted file input so the "+ New" button works even
          when the bills list is non-empty (the empty-state drop zone
          unmounts once any bill exists). */}
      <input
        ref={bareFileInputRef}
        type="file"
        accept="application/pdf,image/*"
        multiple
        className="hidden"
        onChange={onFilePicked}
      />
      {dragOver && (
        <div className="absolute inset-0 z-10 bg-accent/10 border-4 border-dashed border-accent flex items-center justify-center pointer-events-none">
          <div className="text-accent text-lg font-medium">
            Drop one or more PDFs / images
          </div>
        </div>
      )}
      {vendorPickOpen && (
        <VendorPickModal
          apiCall={apiCall}
          attachedFilename={pendingFile?.name}
          onPick={onVendorPicked}
          onCancel={onVendorPickCancel}
        />
      )}
      {selectedId === null ? (
        <div className="space-y-5 max-w-7xl mx-auto">
          <SpendChart apiCall={apiCall} select={select} revision={revision} />
          <section className="rounded-lg border border-border overflow-hidden">
            <fieldset disabled={busy || uploading} className="min-w-0">
              <div className="flex flex-wrap gap-2 p-2 text-sm">
                <h2 className="font-semibold mr-auto">Bills</h2>
                {[
                  ["", "All"],
                  ["open", "Outstanding"],
                  ["overdue", "Overdue"],
                  ["week", "Due this week"],
                ].map(([value, label]) => (
                  <button
                    type="button"
                    className={
                      quick === value
                        ? "rounded bg-accent text-bg px-2"
                        : "rounded border border-border px-2"
                    }
                    aria-pressed={quick === value}
                    key={value}
                    onClick={() => {
                      setQuick(value);
                      setStatusFilter("");
                      setPage(0);
                    }}
                  >
                    {label}
                  </button>
                ))}
                {sort && (
                  <button
                    className="underline"
                    onClick={() => {
                      setSort("");
                      setPage(0);
                    }}
                  >
                    Reset order
                  </button>
                )}
              </div>
              <div className="p-2 border-b border-border space-y-2">
                <div className="flex items-center gap-2">
                  <input
                    type="text"
                    value={searchInput}
                    onChange={(e) => setSearchInput(e.target.value)}
                    aria-label="Search bills"
                    placeholder="Search invoice, vendor or category…"
                    style={{ minWidth: 0 }}
                    className="flex-1 bg-bg-input border border-border rounded px-2 py-1 text-sm"
                  />
                  <button
                    type="button"
                    onClick={newBill}
                    disabled={uploading}
                    className="px-2.5 py-1 text-sm bg-accent text-bg rounded hover:bg-accent/90 disabled:opacity-50 whitespace-nowrap inline-flex items-center gap-1.5"
                    title="Upload one or more PDFs / images to draft new bills"
                  >
                    <svg
                      xmlns="http://www.w3.org/2000/svg"
                      viewBox="0 0 24 24"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="2"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      className="h-3.5 w-3.5"
                      aria-hidden="true"
                    >
                      <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
                      <polyline points="17 8 12 3 7 8" />
                      <line x1="12" y1="3" x2="12" y2="15" />
                    </svg>
                    {uploading
                      ? batchProgress
                        ? `${batchProgress.current}/${batchProgress.total}…`
                        : "Uploading…"
                      : "Upload"}
                  </button>
                </div>
                <label className="flex items-center gap-2 text-xs text-text-muted cursor-pointer select-none">
                  <input
                    type="checkbox"
                    checked={uploadAsPaid}
                    onChange={(e) => setUploadAsPaid(e.target.checked)}
                    className="accent-accent"
                  />
                  <span>Already paid (skip approve / schedule)</span>
                </label>
                <select
                  aria-label="Filter by status"
                  value={statusFilter}
                  onChange={(e) => {
                    setStatusFilter(e.target.value);
                    setQuick("");
                    setPage(0);
                  }}
                  className="mr-2 bg-bg-input border border-border rounded px-2 py-1 text-sm"
                >
                  <option value="">All statuses</option>
                  <option value="received">Received</option>
                  <option value="approved">Approved</option>
                  <option value="scheduled">Scheduled</option>
                  <option value="paid">Paid</option>
                  <option value="disputed">Disputed</option>
                  <option value="void">Void</option>
                </select>
                <select
                  value={dateRange}
                  onChange={(e) => {
                    setDateRange(e.target.value);
                    setPage(0);
                  }}
                  className="bg-bg-input border border-border rounded px-2 py-1 text-sm"
                  title="Filter by bill date"
                >
                  <option value="">All bill dates</option>
                  <option value="1m">Past month</option>
                  <option value="3m">Last 3 months</option>
                  <option value="6m">Last 6 months</option>
                  <option value="ytd">This year</option>
                </select>
              </div>
            </fieldset>
            {checked.length > 0 && (
              <div className="flex gap-3 p-3 text-sm flex-wrap">
                <span>{checked.length} selected</span>
                <button
                  className="text-accent disabled:opacity-40"
                  disabled={
                    busy ||
                    uploading ||
                    loading ||
                    !selected.some((b) => b.status === "received")
                  }
                  onClick={() => run(() => bulk(false))}
                >
                  Approve received
                </button>
                <button
                  className="text-accent disabled:opacity-40"
                  disabled={
                    busy ||
                    uploading ||
                    loading ||
                    !selected.some((b) => b.status === "approved")
                  }
                  onClick={() => run(() => bulk(true))}
                >
                  Schedule approved
                </button>
              </div>
            )}
            {loading && (
              <p role="status" className="p-3 text-sm">
                Loading bills…
              </p>
            )}
            {list.length ? (
              <BillTable
                rows={list}
                checked={checked}
                check={check}
                disabled={loading || busy || uploading}
                sort={sort}
                changeSort={(v) => {
                  setSort(v);
                  setPage(0);
                }}
                select={select}
              />
            ) : (
              !loading && (
                <p className="text-center p-5 text-sm">
                  {search || statusFilter || dateRange || quick
                    ? "No matching bills"
                    : "Drop PDFs or images here, or use Upload."}
                </p>
              )
            )}
            <div className="p-2 text-xs border-t border-border flex items-center justify-between gap-2">
              {batchProgress ? (
                <span className="text-accent">
                  Uploading {batchProgress.current} of {batchProgress.total}…
                </span>
              ) : (
                <span className="text-text-dim truncate">{status}</span>
              )}
              {total > PAGE_SIZE && (
                <div className="flex items-center gap-1 shrink-0">
                  <button
                    type="button"
                    onClick={() => setPage((p) => Math.max(0, p - 1))}
                    disabled={busy || loading || page === 0}
                    className="px-2 py-0.5 rounded border border-border hover:bg-bg-input/50 disabled:opacity-40 disabled:cursor-default"
                    title="Previous page"
                  >
                    Prev
                  </button>
                  <span className="text-text-dim tabular-nums">
                    {page + 1}/{pageCount}
                  </span>
                  <button
                    type="button"
                    onClick={() =>
                      setPage((p) => Math.min(pageCount - 1, p + 1))
                    }
                    disabled={busy || loading || page >= pageCount - 1}
                    className="px-2 py-0.5 rounded border border-border hover:bg-bg-input/50 disabled:opacity-40 disabled:cursor-default"
                    title="Next page"
                  >
                    Next
                  </button>
                </div>
              )}
            </div>
          </section>
        </div>
      ) : (
        <main className="space-y-4">
          <button
            disabled={busy}
            className="text-accent text-sm"
            onClick={() => select(null)}
          >
            ← Dashboard and bills
          </button>
          {detailError ? (
            <p role="alert">
              {detailError}{" "}
              <button
                className="underline"
                onClick={() => loadDetail(selectedId)}
              >
                Retry
              </button>
            </p>
          ) : !detail || detail.id !== selectedId ? (
            <p role="status">Loading bill…</p>
          ) : (
            <fieldset disabled={busy} className="min-w-0">
              <BillDetail
                key={detail.id}
                bill={detail}
                projectId={projectId}
                installId={installId}
                onApprove={() => run(approve)}
                onReject={() => run(reject)}
                onSchedule={() => run(schedule)}
                onRecordPayment={() => run(recordPayment)}
                onAdjustment={() => run(recordAdjustment)}
                onVoid={() => run(voidIt)}
                onAttachmentChanged={queueRefresh}
              />
            </fieldset>
          )}
        </main>
      )}
    </div>
  );
}

function BillDetail({
  bill,
  projectId,
  installId,
  onApprove,
  onReject,
  onSchedule,
  onRecordPayment,
  onAdjustment,
  onVoid,
  onAttachmentChanged,
}: {
  bill: Bill;
  projectId: string;
  installId: number;
  onApprove: () => void;
  onReject: () => void;
  onSchedule: () => void;
  onRecordPayment: () => void;
  onAdjustment: () => void;
  onVoid: () => void;
  onAttachmentChanged: () => void;
}) {
  const remaining = owed(bill);
  const pdfHref = `/api/apps/bills/bills/${bill.id}/pdf?project_id=${encodeURIComponent(projectId)}`;
  const printHref = `/api/apps/bills/bills/${bill.id}/print?project_id=${encodeURIComponent(projectId)}`;

  return (
    <div className={bill.attached_file_id ? "grid gap-5 lg:grid-cols-2" : ""}>
      {bill.attached_file_id && (
        <Original
          key={bill.attached_file_id}
          file={bill.attached_file_id}
          project={projectId}
        />
      )}
      <div className="max-w-3xl space-y-6 min-w-0 overflow-auto">
        <header className="flex items-start justify-between gap-4">
          <div>
            <h1 className="text-xl text-text font-semibold flex items-center gap-2">
              {bill.vendor_invoice_number || `Bill #${bill.id}`}
              <span
                className={`text-[11px] px-1.5 py-0.5 rounded ${STATUS_TONE[bill.status]}`}
              >
                {bill.status}
              </span>
              <span className="text-[10px] uppercase text-text-dim">
                {bill.provider}
              </span>
            </h1>
            <p className="text-text-muted text-sm mt-1">
              {bill.vendor_name || `Vendor #${bill.vendor_id}`}
              {bill.vendor_invoice_date
                ? ` · issued ${fmtDate(bill.vendor_invoice_date)}`
                : ""}
              {bill.due_date ? ` · due ${fmtDate(bill.due_date)}` : ""}
              {bill.paid_at ? ` · paid ${fmtDate(bill.paid_at)}` : ""}
              {bill.category ? ` · ${bill.category}` : ""}
            </p>
          </div>
          <div className="text-right">
            <div className="text-2xl text-text font-semibold">
              {fmtMoney(bill.total_cents, bill.currency)}
            </div>
            {bill.amount_paid_cents > 0 && (
              <div className="text-xs text-text-muted">
                Paid {fmtMoney(bill.amount_paid_cents, bill.currency)} · owed{" "}
                {fmtMoney(Math.max(0, remaining), bill.currency)}
              </div>
            )}
          </div>
        </header>

        {(bill.credit_minor || 0) > 0 && (
          <p className="text-sm">
            Supplier credits: {fmtMoney(bill.credit_minor || 0, bill.currency)}{" "}
            · Remaining: {fmtMoney(remaining, bill.currency)}
          </p>
        )}
        {bill.source_key && (
          <p className="text-xs text-text-muted">
            Linked source obligation: {bill.source_key}. Changes require an
            explicit adjustment.
          </p>
        )}
        {bill.status !== "void" && (
          <button
            className="rounded border border-border px-3 py-2 text-sm"
            onClick={onAdjustment}
          >
            Record credit, refund or reversal
          </button>
        )}
        {(bill.documents || []).length > 0 && (
          <div className="text-sm space-y-1">
            <p>Supporting documents</p>
            {bill.documents!.map((d) => (
              <a
                key={d.file_id}
                className="block text-accent underline"
                href={`/api/apps/storage/files/${d.file_id}/content?project_id=${encodeURIComponent(projectId)}`}
                target="_blank"
                rel="noreferrer"
              >
                {d.label} #{d.file_id}
              </a>
            ))}
          </div>
        )}

        {bill.line_items && bill.line_items.length > 0 && (
          <section>
            <h2 className="text-xs uppercase tracking-wide text-text-dim mb-2">
              Line items
            </h2>
            <table className="w-full text-sm">
              <thead className="text-text-dim text-xs">
                <tr className="border-b border-border">
                  <th className="text-left font-normal py-1">Description</th>
                  <th className="text-right font-normal py-1 w-16">Qty</th>
                  <th className="text-right font-normal py-1 w-28">Unit</th>
                  <th className="text-right font-normal py-1 w-20">Tax</th>
                  <th className="text-right font-normal py-1 w-32">Amount</th>
                </tr>
              </thead>
              <tbody>
                {bill.line_items.map((li, i) => (
                  <tr key={li.id ?? i} className="border-b border-border/50">
                    <td className="py-1 text-text">{li.description}</td>
                    <td className="py-1 text-right text-text-muted">
                      {li.quantity}
                    </td>
                    <td className="py-1 text-right text-text-muted">
                      {fmtMoney(li.unit_price_cents, bill.currency)}
                    </td>
                    <td className="py-1 text-right text-text-muted">
                      {(li.tax_rate_bps / 100).toFixed(2)}%
                    </td>
                    <td className="py-1 text-right text-text">
                      {fmtMoney(li.amount_cents, bill.currency)}
                    </td>
                  </tr>
                ))}
              </tbody>
              <tfoot className="text-text">
                <tr>
                  <td colSpan={4} className="text-right py-1 text-text-muted">
                    Subtotal
                  </td>
                  <td className="text-right py-1">
                    {fmtMoney(bill.subtotal_cents, bill.currency)}
                  </td>
                </tr>
                <tr>
                  <td colSpan={4} className="text-right py-1 text-text-muted">
                    Input tax
                  </td>
                  <td className="text-right py-1">
                    {fmtMoney(bill.tax_cents, bill.currency)}
                  </td>
                </tr>
                <tr className="font-medium">
                  <td colSpan={4} className="text-right py-1">
                    Total
                  </td>
                  <td className="text-right py-1">
                    {fmtMoney(bill.total_cents, bill.currency)}
                  </td>
                </tr>
              </tfoot>
            </table>
          </section>
        )}

        {(bill.approved_at || bill.scheduled_for) && (
          <section>
            <h2 className="text-xs uppercase tracking-wide text-text-dim mb-2">
              Workflow
            </h2>
            <ul className="space-y-1 text-sm text-text-muted">
              {bill.approved_at && (
                <li>
                  Approved {fmtDateTime(bill.approved_at)}
                  {bill.approved_by ? ` by ${bill.approved_by}` : ""}
                </li>
              )}
              {bill.scheduled_for && (
                <li>
                  Scheduled for {fmtDate(bill.scheduled_for)}
                  {bill.scheduled_method ? ` (${bill.scheduled_method})` : ""}
                </li>
              )}
              {bill.disputed_at && (
                <li>Disputed {fmtDateTime(bill.disputed_at)}</li>
              )}
              {bill.voided_at && <li>Voided {fmtDateTime(bill.voided_at)}</li>}
            </ul>
          </section>
        )}

        <ExtractedByOCRBanner bill={bill} />

        {bill.status !== "void" && (
          <AttachedDocumentSection
            bill={bill}
            projectId={projectId}
            installId={installId}
            onChanged={onAttachmentChanged}
          />
        )}

        {bill.notes && (
          <section>
            <h2 className="text-xs uppercase tracking-wide text-text-dim mb-1">
              Notes
            </h2>
            <p className="text-sm text-text whitespace-pre-wrap">
              {bill.notes}
            </p>
          </section>
        )}

        <Activity bill={bill} />
        <div className="flex flex-wrap items-center gap-2 pt-2 border-t border-border">
          {remaining > 0 && bill.status === "received" && (
            <>
              <button
                type="button"
                onClick={onApprove}
                className="px-3 py-1 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg"
              >
                Approve
              </button>
              <button
                type="button"
                onClick={onReject}
                className="px-3 py-1 text-sm text-orange-500 border border-orange-500/50 rounded hover:bg-orange-500/10"
              >
                Reject
              </button>
            </>
          )}
          {remaining > 0 && bill.status === "approved" && (
            <button
              type="button"
              onClick={onSchedule}
              className="px-3 py-1 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg"
            >
              Schedule payment
            </button>
          )}
          {remaining > 0 &&
            (bill.status === "approved" || bill.status === "scheduled") && (
              <button
                type="button"
                onClick={onRecordPayment}
                className="px-3 py-1 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg"
              >
                Record payment
              </button>
            )}
          {bill.status !== "received" && bill.status !== "void" && (
            <>
              <a
                href={printHref}
                target="_blank"
                rel="noopener noreferrer"
                className="px-3 py-1 text-sm border border-border rounded hover:bg-bg-input"
              >
                Print
              </a>
              <a
                href={pdfHref}
                target="_blank"
                rel="noopener noreferrer"
                className="px-3 py-1 text-sm border border-border rounded hover:bg-bg-input"
              >
                PDF
              </a>
            </>
          )}
          {!bill.amount_paid_cents &&
            bill.status !== "paid" &&
            bill.status !== "void" && (
              <button
                type="button"
                onClick={onVoid}
                className="px-3 py-1 text-sm text-red border border-red/50 rounded hover:bg-red/10 ml-auto"
              >
                Void
              </button>
            )}
        </div>
      </div>
    </div>
  );
}

function VendorsTab({
  projectId,
  apiCall,
}: {
  projectId: string;
  apiCall: ApiCall;
}) {
  const dialogs = useDialogs();
  const [list, setList] = useState<Vendor[]>([]);
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState<Vendor | null>(null);
  const [openBills, setOpenBills] = useState<Bill[]>([]);
  const [recentPayments, setRecentPayments] = useState<Payment[]>([]);
  const [lifetime, setLifetime] = useState<Totals | null>(null);
  const [status, setStatus] = useState("");

  const request = useRef<AbortController | null>(null);
  const vendorRequest = useRef<AbortController | null>(null);
  const [loading, setLoading] = useState(false);
  const load = useCallback(
    async (q = "") => {
      request.current?.abort();
      const ctrl = (request.current = new AbortController());
      setStatus("Loading…");
      try {
        const res = await apiCall<{ vendors: Vendor[] }>(
          "GET",
          "/vendors",
          undefined,
          q ? { q } : {},
          ctrl.signal,
        );
        if (ctrl.signal.aborted) return;
        setList(res.vendors || []);
        setStatus(
          `${(res.vendors || []).length} vendor${
            (res.vendors || []).length === 1 ? "" : "s"
          }`,
        );
      } catch (err) {
        if (!ctrl.signal.aborted) setStatus(`Error: ${(err as Error).message}`);
      }
    },
    [apiCall],
  );

  useEffect(() => {
    return () => {
      request.current?.abort();
      vendorRequest.current?.abort();
    };
  }, [load]);

  useEffect(() => {
    if (!search) {
      load("");
      return;
    }
    const t = setTimeout(() => load(search.trim()), 250);
    return () => clearTimeout(t);
  }, [search, load]);

  useAppEvents("bills", projectId, (ev) => {
    if (ev.topic.startsWith("vendor.")) {
      load(search.trim());
    }
  });

  const select = async (v: Vendor) => {
    vendorRequest.current?.abort();
    const ctrl = (vendorRequest.current = new AbortController());
    setLoading(true);
    setSelected(v);
    setOpenBills([]);
    setRecentPayments([]);
    setLifetime(null);
    try {
      const res = await apiCall<{
        open_bills: Bill[];
        recent_payments: Payment[];
        lifetime: Totals;
      }>("GET", `/vendors/${v.id}/context`, undefined, {}, ctrl.signal);
      if (ctrl.signal.aborted) return;
      setOpenBills(res.open_bills || []);
      setRecentPayments(res.recent_payments || []);
      setLifetime(res.lifetime || null);
    } catch (err) {
      if (!ctrl.signal.aborted)
        setStatus(`Detail error: ${(err as Error).message}`);
    } finally {
      if (!ctrl.signal.aborted) setLoading(false);
    }
  };

  const create = async () => {
    const result = await dialogs.form({
      title: "New vendor",
      fields: [
        {
          name: "email",
          label: "Email",
          type: "text",
          placeholder: "billing@vendor.com",
          required: true,
        },
        {
          name: "name",
          label: "Name (optional)",
          type: "text",
          placeholder: "(defaults to email)",
        },
      ],
      submitLabel: "Create vendor",
    });
    if (!result) return;
    const email = result.email.trim();
    const name = result.name.trim() || email;
    try {
      const res = await apiCall<{ vendor: Vendor }>("POST", "/vendors", {
        email,
        defaults: { name },
      });
      await load("");
      select(res.vendor);
    } catch (err) {
      dialogs.toast({
        message: `Create failed: ${(err as Error).message}`,
        level: "error",
      });
    }
  };

  const currency = selected?.currency || "USD";

  return (
    <div className="h-full flex">
      {dialogs.element}
      <aside
        className={
          (selected ? "hidden md:flex" : "flex") +
          " w-full md:w-80 border-r border-border flex-col"
        }
      >
        <div className="p-2 border-b border-border flex items-center gap-2">
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search vendors…"
            className="flex-1 bg-bg-input border border-border rounded px-2 py-1 text-sm"
          />
          <button
            type="button"
            onClick={create}
            className="px-2 py-1 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg"
          >
            + New
          </button>
        </div>
        <div className="flex-1 overflow-auto">
          {list.length === 0 ? (
            <div className="p-4 text-text-muted text-xs">No vendors.</div>
          ) : (
            <ul>
              {list.map((v) => (
                <li
                  key={v.id}
                  role="button"
                  tabIndex={0}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      select(v);
                    }
                  }}
                  onClick={() => select(v)}
                  className={`px-3 py-2 cursor-pointer border-b border-border hover:bg-bg-input/50 ${
                    selected?.id === v.id ? "bg-bg-input" : ""
                  }`}
                >
                  <div className="text-sm text-text font-medium truncate">
                    {v.name}
                  </div>
                  <div className="text-xs text-text-muted truncate">
                    {v.email || "—"}
                    {v.w9_received_at && (
                      <span className="ml-2 text-[10px] px-1 rounded bg-green-500/15 text-green-500">
                        W-9
                      </span>
                    )}
                  </div>
                </li>
              ))}
            </ul>
          )}
        </div>
        <div className="p-2 text-xs text-text-dim border-t border-border">
          {status}
        </div>
      </aside>

      <main
        className={
          (selected ? "block" : "hidden md:block") + " flex-1 overflow-auto p-4"
        }
      >
        {selected && (
          <button
            className="md:hidden text-accent"
            onClick={() => {
              vendorRequest.current?.abort();
              setSelected(null);
            }}
          >
            ← Vendors
          </button>
        )}
        {loading && <p role="status">Loading vendor…</p>}
        {!selected ? (
          <div className="text-text-muted text-sm text-center mt-12">
            Select a vendor to see open bills + payment history.
          </div>
        ) : (
          <div className="max-w-2xl space-y-6">
            <header>
              <h1 className="text-xl text-text font-semibold">
                {selected.name}
              </h1>
              <p className="text-text-muted text-sm">
                {selected.email || "—"}
                {selected.phone ? ` · ${selected.phone}` : ""}
                {selected.currency ? ` · ${selected.currency}` : ""}
                {selected.default_payment_method
                  ? ` · pays via ${selected.default_payment_method}`
                  : ""}
                {selected.default_payment_terms_days
                  ? ` · Net ${selected.default_payment_terms_days}`
                  : ""}
              </p>
              {!selected.w9_received_at && (
                <div className="mt-2 text-xs text-yellow-500 inline-flex items-center gap-1.5">
                  <svg
                    xmlns="http://www.w3.org/2000/svg"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.5"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                    className="h-3.5 w-3.5"
                    aria-hidden="true"
                  >
                    <path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z" />
                    <line x1="12" y1="9" x2="12" y2="13" />
                    <line x1="12" y1="17" x2="12.01" y2="17" />
                  </svg>
                  No W-9 on file (1099 prerequisite when enabled)
                </div>
              )}
            </header>

            {lifetime &&
              (lifetime.by_currency?.length
                ? lifetime.by_currency
                : [lifetime]
              ).map((t) => (
                <section key={t.currency || currency}>
                  <h2 className="text-sm mb-2">
                    {t.currency || currency} · {t.bill_count || 0} bills
                  </h2>
                  <div className="grid gap-2 sm:grid-cols-3">
                    <Stat
                      label="Billed"
                      value={fmtMoney(
                        t.billed_cents || 0,
                        t.currency || currency,
                      )}
                    />
                    <Stat
                      label="Paid"
                      value={fmtMoney(
                        t.paid_cents || 0,
                        t.currency || currency,
                      )}
                    />
                    <Stat
                      label="Owed"
                      value={fmtMoney(
                        t.outstanding_cents || 0,
                        t.currency || currency,
                      )}
                    />
                  </div>
                </section>
              ))}
            <section>
              <h2 className="text-xs uppercase tracking-wide text-text-dim mb-2">
                Open bills ({openBills.length})
              </h2>
              {openBills.length === 0 ? (
                <p className="text-text-muted text-sm">None.</p>
              ) : (
                <ul className="space-y-1">
                  {openBills.map((b) => (
                    <li
                      key={b.id}
                      className="flex items-center justify-between border border-border rounded px-2 py-1 text-sm"
                    >
                      <span className="flex items-center gap-2">
                        <span
                          className={`text-[10px] px-1 py-0.5 rounded ${STATUS_TONE[b.status]}`}
                        >
                          {b.status}
                        </span>
                        <span>{b.vendor_invoice_number || `#${b.id}`}</span>
                      </span>
                      <span className="text-text-muted">
                        {fmtMoney(owed(b), b.currency)}
                      </span>
                    </li>
                  ))}
                </ul>
              )}
            </section>

            <section>
              <h2 className="text-xs uppercase tracking-wide text-text-dim mb-2">
                Recent payments ({recentPayments.length})
              </h2>
              {recentPayments.length === 0 ? (
                <p className="text-text-muted text-sm">None.</p>
              ) : (
                <ul className="space-y-1">
                  {recentPayments.map((p) => (
                    <li
                      key={p.id}
                      className="flex items-center justify-between border border-border rounded px-2 py-1 text-sm"
                    >
                      <span className="flex items-center gap-2">
                        <span className="text-[10px] uppercase text-text-dim">
                          {p.method}
                        </span>
                        {fmtDateTime(p.sent_at)}
                      </span>
                      <span>{fmtMoney(p.amount_cents, p.currency)}</span>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          </div>
        )}
      </main>
    </div>
  );
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="border border-border rounded p-2">
      <div className="text-[10px] uppercase tracking-wide text-text-dim">
        {label}
      </div>
      <div className="text-sm text-text mt-0.5">{value}</div>
    </div>
  );
}
