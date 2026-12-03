import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { LatestRequest, fetchPanelRows } from "./policy";
import type { APIRecord, CallTool, GatewayData, NativePanelProps, TabProps } from "./parts/types";
import { Button, ChevronDown, Dot, EmptyState, Field, GatewayIcon, Modal, PlusIcon, RefreshIcon, SearchIcon, errorText, inputCls, monoInputCls } from "./parts/ui";
import { AUTH_LABELS, gatewayBaseURL } from "./parts/format";
import { OverviewTab } from "./parts/overview";
import { RoutesTab } from "./parts/routes";
import { StagesTab } from "./parts/stages";
import { KeysTab } from "./parts/keys";
import { OpenAPITab } from "./parts/openapi";
import { LogsTab } from "./parts/logs";
import { SettingsTab } from "./parts/settings";

const API = "/api/apps/api";

type Tab = "overview" | "routes" | "stages" | "keys" | "openapi" | "logs" | "settings";
const TABS: { id: Tab; label: string }[] = [
  { id: "overview", label: "Overview" },
  { id: "routes", label: "Routes" },
  { id: "stages", label: "Stages" },
  { id: "keys", label: "Keys" },
  { id: "openapi", label: "OpenAPI" },
  { id: "logs", label: "Logs" },
  { id: "settings", label: "Settings" },
];

export default function ApiPanel({ projectId, installId }: NativePanelProps) {
  const scope = `${projectId}:${installId}`;
  const storageKey = `api-gateway.selected.${scope}`;
  const [apis, setApis] = useState<APIRecord[] | null>(null);
  // Home widgets link here with ?api_id=&tab=; otherwise the last API viewed.
  const [initial] = useState(() => {
    const q = new URLSearchParams(typeof window === "undefined" ? "" : window.location.search);
    const t = q.get("tab") as Tab | null;
    return { apiId: Number(q.get("api_id")) || null, tab: t && TABS.some((x) => x.id === t) ? t : null };
  });
  const [selectedId, setSelectedId] = useState<number | null>(() => {
    if (initial.apiId) return initial.apiId;
    try { const v = localStorage.getItem(storageKey); return v ? Number(v) : null; } catch { return null; }
  });
  const [tab, setTab] = useState<Tab>(initial.tab || "overview");
  const [data, setData] = useState<GatewayData | null>(null);
  const [loading, setLoading] = useState(false);
  const [listError, setListError] = useState("");
  const [toast, setToast] = useState<{ text: string; tone: "ok" | "error" } | null>(null);
  const [creating, setCreating] = useState(false);
  const listReq = useRef(new LatestRequest());
  const dataReq = useRef(new LatestRequest());
  const currentScope = useRef(scope); currentScope.current = scope;

  const qs = useMemo(() => new URLSearchParams({ project_id: projectId, install_id: String(installId) }).toString(), [projectId, installId]);
  const url = useCallback((path: string, extra = "") => `${API}${path}?${qs}${extra}`, [qs]);

  const notify = useCallback((text: string, tone: "ok" | "error" = "ok") => {
    setToast({ text, tone });
    if (tone === "ok") setTimeout(() => setToast((t) => (t && t.text === text ? null : t)), 3500);
  }, []);

  const call: CallTool = useCallback(async (tool, args) => {
    const r = await fetch(url("/tools/call"), {
      method: "POST", credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ tool, args }),
    });
    if (!r.ok) throw new Error(`${r.status}: ${await r.text().catch(() => "")}`);
    const out = await r.json();
    if (currentScope.current !== scope) throw new Error("Project changed; refresh to see the result.");
    if (out && (out.browser_origins_synced === false || out.exposure_error)) {
      notify(out.browser_origins_error || out.exposure_error || "Browser origin sync is pending.", "error");
    }
    return out;
  }, [url, scope, notify]);

  const loadAPIs = useCallback(async () => {
    const req = listReq.current.begin();
    try {
      const rows = await fetchPanelRows(fetch, url("/apis"), "apis", req.signal) as APIRecord[];
      if (!req.current()) return;
      setApis(rows);
      setListError("");
      setSelectedId((cur) => (cur && rows.some((a) => a.id === cur) ? cur : rows[0]?.id ?? null));
    } catch (e) {
      if (req.current()) { setListError(errorText(e)); setApis([]); }
    }
  }, [url]);

  const selected = apis?.find((a) => a.id === selectedId) || null;

  const loadData = useCallback(async (api: APIRecord | null) => {
    const req = dataReq.current.begin();
    if (!api) { setData(null); return; }
    setLoading(true);
    const tool = async (name: string, field: string) => {
      try { const out = await call(name, { api_id: api.id }); return out?.[field] || []; } catch { return []; }
    };
    try {
      const [routes, keys, logs, stages, configurations, plans, templates] = await Promise.all([
        fetchPanelRows(fetch, url(`/apis/${api.id}/routes`), "routes", req.signal),
        fetchPanelRows(fetch, url(`/apis/${api.id}/keys`), "keys", req.signal),
        fetchPanelRows(fetch, url(`/apis/${api.id}/logs`, "&limit=500"), "logs", req.signal),
        tool("api_stage_list", "stages"),
        tool("api_config_list", "configurations"),
        tool("api_usage_plan_list", "usage_plans"),
        tool("api_key_template_list", "templates"),
      ]);
      if (!req.current()) return;
      setData({ api, routes, keys, logs, stages, configurations, plans, templates });
    } catch (e) {
      if (req.current()) notify(errorText(e), "error");
    } finally {
      if (req.current()) setLoading(false);
    }
  }, [call, url, notify]);

  useEffect(() => { setApis(null); setData(null); loadAPIs(); return () => { listReq.current.cancel(); dataReq.current.cancel(); }; }, [loadAPIs]);
  useEffect(() => { loadData(selected); }, [selected?.id, selected?.updated_at, loadData]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { try { if (selectedId) localStorage.setItem(storageKey, String(selectedId)); } catch { /* ignore */ } }, [selectedId, storageKey]);

  const reload = useCallback(async () => { await loadAPIs(); if (selected) await loadData(selected); }, [loadAPIs, loadData, selected]);

  const current = data && selected && data.api.id === selected.id ? { ...data, api: selected } : null;
  const counts: Partial<Record<Tab, number>> = current ? {
    routes: current.routes.length,
    stages: current.stages.length,
    keys: current.keys.filter((k) => k.status === "active").length,
  } : {};

  const tabProps: TabProps | null = current ? {
    data: current, call, reload, notify,
    gatewayBase: gatewayBaseURL(current.api, projectId, installId),
    projectId, installId,
  } : null;

  return (
    <div className="h-full flex flex-col bg-bg text-text">
      <header className="flex items-center gap-2 border-b border-border px-4 py-2 flex-wrap">
        <div className="flex items-center gap-2 mr-1 text-accent"><GatewayIcon /><span className="font-semibold text-text">API Gateway</span></div>
        <APISwitcher apis={apis || []} selected={selected} onSelect={(id) => { setSelectedId(id); }} onCreate={() => setCreating(true)} />
        {selected && <>
          <span className="bg-border mx-1" style={{ width: 1, height: 20 }} />
          <nav className="flex items-center gap-1 flex-wrap">
            {TABS.map((t) => (
              <button key={t.id} type="button" onClick={() => setTab(t.id)}
                className={"px-3 py-1 rounded text-sm flex items-center gap-1 transition-colors " +
                  (tab === t.id ? "bg-bg-card text-text font-medium" : "text-text-muted hover:text-text hover:bg-bg-hover")}>
                {t.label}
                {typeof counts[t.id] === "number" && <span className={"text-xs " + (tab === t.id ? "text-text-muted" : "text-text-dim")}>{counts[t.id]}</span>}
              </button>
            ))}
          </nav>
        </>}
        <div className="ml-auto flex items-center gap-2">
          {selected && <StatusBadge api={selected} />}
          <Button tone="ghost" small onClick={reload} disabled={loading} title="Refresh"><RefreshIcon />{loading ? "Loading" : "Refresh"}</Button>
        </div>
      </header>

      {toast && (
        <div className={"mx-4 mt-3 px-3 py-2 rounded border text-sm flex items-start gap-2 " + (toast.tone === "error" ? "border-red/30 bg-red/10 text-red" : "border-green/30 bg-green/10 text-green")}>
          <span className="flex-1 whitespace-pre-wrap">{toast.text}</span>
          <button type="button" className="text-xs underline" onClick={() => setToast(null)}>Dismiss</button>
        </div>
      )}
      {selected?.exposure_error && <Banner tone="error">Hostname setup failed: {selected.exposure_error}</Banner>}
      {selected?.browser_origins_pending && <Banner tone="warn">Browser origin sync pending: {selected.browser_origins_error || "retrying"}</Banner>}

      <div className="flex-1 min-h-0 overflow-auto">
        {apis === null ? (
          <div className="p-6 text-sm text-text-dim">Loading APIs…</div>
        ) : listError ? (
          <div className="p-6"><Banner tone="error">{listError}</Banner></div>
        ) : apis.length === 0 ? (
          <EmptyState icon={<GatewayIcon size={28} />} title="Create your first API"
            hint="An API gives Functions, apps and HTTP services one public address with keys, stages, rate limits and an OpenAPI spec."
            action={<Button tone="primary" onClick={() => setCreating(true)}><PlusIcon />New API</Button>} />
        ) : !tabProps ? (
          <div className="p-6 text-sm text-text-dim">Loading {selected?.name || selected?.slug}…</div>
        ) : (
          <div className="p-4">
            {tab === "overview" && <OverviewTab {...tabProps} onOpenTab={(t) => setTab(t as Tab)} />}
            {tab === "routes" && <RoutesTab {...tabProps} />}
            {tab === "stages" && <StagesTab {...tabProps} />}
            {tab === "keys" && <KeysTab {...tabProps} />}
            {tab === "openapi" && <OpenAPITab {...tabProps} />}
            {tab === "logs" && <LogsTab {...tabProps} />}
            {tab === "settings" && <SettingsTab {...tabProps} onDeleted={async () => { setSelectedId(null); setTab("overview"); await loadAPIs(); }} />}
          </div>
        )}
      </div>

      {creating && <CreateAPIModal call={call} onClose={() => setCreating(false)} onCreated={async (id) => { setCreating(false); await loadAPIs(); setSelectedId(id); setTab("overview"); notify("API created"); }} />}
    </div>
  );
}

function Banner({ tone, children }: { tone: "warn" | "error"; children: React.ReactNode }) {
  return <div className={"mx-4 mt-3 px-3 py-2 rounded border text-sm " + (tone === "error" ? "border-red/30 bg-red/10 text-red" : "border-yellow/30 bg-yellow/10 text-yellow")}>{children}</div>;
}

function StatusBadge({ api }: { api: APIRecord }) {
  const active = api.status === "active";
  return (
    <span className={"inline-flex items-center gap-2 text-xs px-2 py-1 rounded border " + (active ? "border-green/30 bg-green/10 text-green" : "border-border bg-bg-card text-text-muted")}>
      <Dot tone={active ? "ok" : "muted"} />{active ? "Active" : "Disabled"}
    </span>
  );
}

function APISwitcher({ apis, selected, onSelect, onCreate }: { apis: APIRecord[]; selected: APIRecord | null; onSelect(id: number): void; onCreate(): void }) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState("");
  const ref = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => { if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false); };
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") setOpen(false); };
    window.addEventListener("mousedown", onDown);
    window.addEventListener("keydown", onKey);
    return () => { window.removeEventListener("mousedown", onDown); window.removeEventListener("keydown", onKey); };
  }, [open]);
  const shown = apis.filter((a) => !q || `${a.name} ${a.slug} ${a.hostname || ""}`.toLowerCase().includes(q.toLowerCase()));
  return (
    <div className="relative" ref={ref}>
      <button type="button" onClick={() => setOpen((o) => !o)}
        className="flex items-center gap-2 px-2 py-1 rounded border border-border bg-bg-card hover:bg-bg-hover text-sm" style={{ maxWidth: 360 }}>
        {selected ? <>
          <span className="truncate font-medium">{selected.name || selected.slug}</span>
          <span className="text-xs text-text-dim font-mono truncate">/{selected.slug}</span>
        </> : <span className="text-text-muted">Select an API</span>}
        <ChevronDown />
      </button>
      {open && (
        <div className="absolute left-0 z-40 mt-1 bg-bg border border-border rounded shadow-lg" style={{ width: 380, top: "100%" }}>
          <div className="p-2 border-b border-border relative">
            <span className="absolute text-text-dim" style={{ left: 18, top: 16 }}><SearchIcon /></span>
            <input autoFocus className={inputCls} style={{ paddingLeft: 30 }} placeholder="Search APIs" value={q} onChange={(e) => setQ(e.target.value)} />
          </div>
          <div className="overflow-auto" style={{ maxHeight: 340 }}>
            {shown.map((a) => (
              <button key={a.id} type="button" onClick={() => { onSelect(a.id); setOpen(false); setQ(""); }}
                className={"w-full text-left px-3 py-2 flex items-center gap-3 hover:bg-bg-hover " + (selected?.id === a.id ? "bg-bg-card" : "")}>
                <Dot tone={a.status === "active" ? "ok" : "muted"} />
                <span className="min-w-0 flex-1">
                  <span className="block text-sm text-text truncate">{a.name || a.slug}</span>
                  <span className="block text-xs text-text-dim font-mono truncate">{a.hostname || `/${a.slug}`}</span>
                </span>
              </button>
            ))}
            {shown.length === 0 && <div className="px-3 py-4 text-sm text-text-dim">No matching APIs</div>}
          </div>
          <div className="p-2 border-t border-border">
            <Button tone="ghost" small className="w-full" onClick={() => { setOpen(false); onCreate(); }}><PlusIcon />New API</Button>
          </div>
        </div>
      )}
    </div>
  );
}

function CreateAPIModal({ call, onClose, onCreated }: { call: CallTool; onClose(): void; onCreated(id: number): void }) {
  const [name, setName] = useState("");
  const [slug, setSlug] = useState("");
  const [slugTouched, setSlugTouched] = useState(false);
  const [auth, setAuth] = useState("api_key");
  const [openapi, setOpenapi] = useState(true);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const autoSlug = name.toLowerCase().normalize("NFD").replace(/[̀-ͯ]/g, "").replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 60);
  const effectiveSlug = slugTouched ? slug : autoSlug;
  const submit = async () => {
    setBusy(true); setErr("");
    try {
      const out = await call("api_create", {
        name: name.trim() || effectiveSlug, slug: effectiveSlug, auth: { kind: auth }, cors: {},
        ...(openapi ? { openapi: { mode: "generated" } } : {}),
      });
      onCreated(out.api.id);
    } catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
  };
  return (
    <Modal title="New API" onClose={onClose} footer={<>
      <Button onClick={onClose}>Cancel</Button>
      <Button tone="primary" disabled={busy || !effectiveSlug} onClick={submit}>{busy ? "Creating…" : "Create API"}</Button>
    </>}>
      <div className="space-y-4">
        <Field label="Name"><input autoFocus className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="Partner API" /></Field>
        <Field label="Slug" hint={<>Used in the gateway address: <span className="font-mono">/gw/{effectiveSlug || "slug"}</span>. Lowercase letters, digits and dashes.</>}>
          <input className={monoInputCls} value={effectiveSlug} onChange={(e) => { setSlugTouched(true); setSlug(e.target.value); }} placeholder="partner-api" />
        </Field>
        <Field label="Default access" hint="You can change this later and override it per route.">
          <select className={inputCls} value={auth} onChange={(e) => setAuth(e.target.value)}>
            {["api_key", "public", "auth_jwt", "any_of"].map((k) => <option key={k} value={k}>{AUTH_LABELS[k]}</option>)}
          </select>
        </Field>
        <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={openapi} onChange={(e) => setOpenapi(e.target.checked)} />Publish an OpenAPI spec built from the routes</label>
        {err && <div className="text-sm text-red">{err}</div>}
      </div>
    </Modal>
  );
}
