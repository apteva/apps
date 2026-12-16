import { useCallback, useEffect, useMemo, useState, useRef } from "react";

interface NativePanelProps { appName: string; installId: number; projectId: string }
interface CatalogApp { install_id: number; name: string; display_name?: string; description?: string; icon?: string; integration_roles?: IntegrationRole[] }
interface IntegrationRole { role: string; kind?: string; required?: boolean; compatible_slugs?: string[]; label?: string }
interface Connection { id: number; app_slug: string; name: string; status: string }
interface ConnectionBinding { app: string; role: string; connection_id: number }
interface Integration { slug: string; name: string; description?: string; logo?: string; tool_count: number }
interface ManagedMCP { id: number; name: string; description?: string; revision?: string; status: string; tool_count: number }
interface RuntimeManagedMCP { source_id: number; name: string; description?: string; revision?: string; status: string; tool_count: number }
interface Tool { name: string; description?: string; inputSchema?: Record<string, any> }
interface Seed { app: string; tool: string; input: Record<string, any> }
interface WebScenario { id: string; name: string; description: string }
interface SeedField { name: string; label: string; description?: string; default?: any; required?: boolean }
interface WebFixtureCatalog { id: string; name: string; description: string; version: string; scenarios: WebScenario[]; seed_fields?: SeedField[] }
interface WebFixtureSpec { id: string; pack: string; version: string; scenario: string; strict: boolean; seed?: Record<string, any> }
interface WebFixtureRun { run_id: string; id: string; pack: string; version: string; scenario: string; status: string; preview_path: string; test_url: string; state?: Record<string, any> }
interface ProtocolFixtureCatalog { id: string; name: string; description: string; version: string; protocol: string; target_app: string }
interface ProtocolFixtureSpec { id: string; pack: string; version: string; target_app: string; config?: Record<string, any> }
interface ProtocolFixtureRun { run_id: string; id: string; pack: string; version: string; protocol: string; target_app: string; status: string }
interface RealtimeProvider { name: string; models?: Record<string, string>; default_voice?: string }
interface VoiceCall {
  id: string;
  status: string;
  error?: string;
  spec: { caller_goal: string; target_agent?: string; transport?: string; protocol_fixture?: string };
  transcript: { speaker: string; text: string; at_ms: number }[];
  metrics: { duration_ms: number; first_response_ms?: number; average_response_ms?: number; tool_calls: number; interruptions: number; realtime_errors: number; ended_by: string };
  protocol_events?: any[];
}
interface NamedApp { name: string; version?: string }
interface Spec { apps?: NamedApp[]; version: number; ttl_seconds: number; app_install_ids: number[]; connection_ids: number[]; connection_bindings: ConnectionBinding[]; mcp_server_ids: number[]; network_mode: string; integration_mode: string; integration_bindings: any[]; seeds: Seed[]; web_fixtures: WebFixtureSpec[]; protocol_fixtures: ProtocolFixtureSpec[]; snapshot_id?: string }
interface Run { id: string; runtime_id: string; status: string; started_at: string; error?: string; web_fixtures?: WebFixtureRun[]; protocol_fixtures?: ProtocolFixtureRun[] }
interface EnvironmentSummary { updated_at?: string; spec_digest?: string; id: string; name: string; desired_state: string; reconcile_status: string; active_run?: { id: string; runtime_id: string; status: string } | null }
interface EnvironmentPage { items: EnvironmentSummary[]; next_cursor: string | null; has_more: boolean }
interface Environment { id: string; name: string; description?: string; desired_state: string; spec: Spec; reconcile_status: string; reconcile_failures: number; reconcile_error?: string; reconcile_next_at?: string; degraded_at?: string; active_run?: Run; runtime?: { status: string; apps: any[]; managed_mcps: RuntimeManagedMCP[]; agents: any[]; expires_at: string } }
interface Catalog { apps: CatalogApp[]; connections: Connection[]; integrations: Integration[]; managed_mcps: ManagedMCP[]; web_fixtures: WebFixtureCatalog[]; protocol_fixtures: ProtocolFixtureCatalog[]; realtime_providers: RealtimeProvider[]; agents: any[]; snapshots: any[] }

const API = "/api/apps/environments/api";
let activeInstallId = 0;
let activeProjectId = "";

const emptySpec = (): Spec => ({ version: 1, ttl_seconds: 3600, app_install_ids: [], connection_ids: [], connection_bindings: [], mcp_server_ids: [], network_mode: "block", integration_mode: "mock", integration_bindings: [], seeds: [], web_fixtures: [], protocol_fixtures: [] });

function compatibleConnectionTargets(connection: Connection, apps: CatalogApp[]) {
  return apps.flatMap(app => (app.integration_roles || [])
    .filter(role => (role.kind || "integration") !== "app" && (!(role.compatible_slugs || []).length || (role.compatible_slugs || []).includes(connection.app_slug)))
    .map(role => ({ app: app.name, appLabel: app.display_name || app.name, role: role.role, roleLabel: role.label || role.role })));
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const url = new URL(API + path, window.location.origin);
  if (activeInstallId) url.searchParams.set("install_id", String(activeInstallId));
  if (activeProjectId) url.searchParams.set("project_id", activeProjectId);
  const response = await fetch(url.pathname + url.search, { ...init, headers: { "Content-Type": "application/json", ...(init?.headers || {}) } });
  if (!response.ok) {
    const body = await response.json().catch(() => ({ error: response.statusText }));
    throw new Error(body.error || response.statusText);
  }
  return response.json();
}

function appURL(path: string) {
  const url = new URL(API + path, window.location.origin);
  if (activeInstallId) url.searchParams.set("install_id", String(activeInstallId));
  if (activeProjectId) url.searchParams.set("project_id", activeProjectId);
  return url.pathname + url.search;
}

function SearchPicker<T>({ label, placeholder, items, selected, keyOf, titleOf, detailOf, onToggle }: { label: string; placeholder: string; items: T[]; selected: Set<string>; keyOf: (item: T) => string; titleOf: (item: T) => string; detailOf: (item: T) => string; onToggle: (item: T) => void }) {
  const [query, setQuery] = useState("");
  const [open, setOpen] = useState(false);
  const filtered = useMemo(() => items.filter(item => (titleOf(item) + " " + detailOf(item)).toLowerCase().includes(query.toLowerCase())).slice(0, 8), [items, query, titleOf, detailOf]);
  return <div className="space-y-2">
    <label className="text-[11px] font-semibold uppercase text-text-dim">{label}</label>
    <div className="relative">
      <input value={query} onFocus={() => setOpen(true)} onChange={event => { setQuery(event.target.value); setOpen(true) }} placeholder={placeholder} className="w-full rounded-md border border-border bg-bg px-3 py-2 text-sm text-text outline-none focus:border-accent" />
      {query && <button onClick={() => setQuery("")} className="absolute right-2 top-1.5 h-6 w-6 text-text-dim hover:text-text" title="Clear search">x</button>}
      {open && <div className="absolute z-20 mt-1 max-h-60 w-full overflow-auto rounded-md border border-border bg-surface shadow-xl">
        {filtered.length === 0 ? <p className="p-3 text-xs text-text-dim">No matches</p> : filtered.map(item => {
          const key = keyOf(item); const active = selected.has(key);
          return <button key={key} onClick={() => { onToggle(item); setQuery(""); setOpen(false) }} className="flex w-full items-center gap-3 border-b border-border px-3 py-2 text-left last:border-0 hover:bg-surface-hover">
            <span className={`flex h-4 w-4 shrink-0 items-center justify-center rounded border text-[10px] ${active ? "border-accent bg-accent text-bg" : "border-border"}`}>{active ? "OK" : ""}</span>
            <span className="min-w-0"><span className="block truncate text-sm text-text">{titleOf(item)}</span><span className="block truncate text-xs text-text-dim">{detailOf(item)}</span></span>
          </button>;
        })}
      </div>}
    </div>
  </div>;
}

function Chips<T>({ items, keyOf, labelOf, onRemove }: { items: T[]; keyOf: (item: T) => string; labelOf: (item: T) => string; onRemove: (item: T) => void }) {
  return <div className="flex min-h-8 flex-wrap gap-1.5">{items.length === 0 ? <span className="py-1 text-xs text-text-dim">Nothing selected</span> : items.map(item => <span key={keyOf(item)} className="inline-flex max-w-full items-center gap-1 rounded border border-border bg-surface px-2 py-1 text-xs text-text"><span className="truncate">{labelOf(item)}</span><button onClick={() => onRemove(item)} className="text-text-dim hover:text-red" title="Remove">x</button></span>)}</div>;
}

// Removing an earlier step must not silently retarget later references.
function shiftReferences(value: any, removed: number): any {
  if (Array.isArray(value)) return value.map(item => shiftReferences(item, removed));
  if (!value || typeof value !== "object") return value;
  if (typeof value.$ref === "string") {
    const [head, ...parts] = value.$ref.split(".");
    const index = Number(head);
    if (index === removed) throw new Error(`Step ${removed} is still referenced. Update the dependent steps first.`);
    if (index > removed) return { ...value, $ref: [index - 1, ...parts].join(".") };
  }
  return Object.fromEntries(Object.entries(value).map(([key, item]) => [key, shiftReferences(item, removed)]));
}

function SeedEditor({ app, seed, index, onValidity, onChange, onRemove }: { index: number; onValidity: (valid: boolean) => void; app: CatalogApp; seed: Seed; onChange: (seed: Seed) => void; onRemove: () => void }) {
  const [tools, setTools] = useState<Tool[]>([]);
  const [advanced, setAdvanced] = useState(false);
  const [raw, setRaw] = useState(JSON.stringify(seed.input || {}, null, 2));
  const [parseError, setParseError] = useState("");
  useEffect(() => {
    if (!app.install_id) return;
    let cancelled = false;
    request<Tool[]>(`/catalog/apps/${app.install_id}/tools`).then(list => {
      if (!cancelled) setTools(list || []);
    }).catch(() => { if (!cancelled) setTools([]) });
    return () => { cancelled = true };
  }, [app.install_id]);
  const changeTool = (tool: string) => {
    setRaw("{}"); setParseError(""); onValidity(true);
    onChange({ ...seed, tool, input: {} });
  };
  const changeRaw = (text: string) => {
    setRaw(text);
    try {
      const input = JSON.parse(text);
      if (!input || Array.isArray(input) || typeof input !== "object") throw new Error("Expected an object");
      onChange({ ...seed, input });
      setParseError(""); onValidity(true);
    } catch {
      setParseError("Enter a valid JSON object before saving."); onValidity(false);
    }
  };
  const tool = tools.find(item => item.name === seed.tool);
  const schema = tool?.inputSchema || {};
  const props = schema.properties || {};
  const required: string[] = schema.required || [];
  const fields = Object.keys(props).sort((a, b) => Number(required.includes(b)) - Number(required.includes(a)) || a.localeCompare(b));
  const setField = (key: string, value: string) => {
    const type = props[key]?.type;
    let parsed: any = value;
    if (type === "number" || type === "integer") parsed = value === "" ? undefined : Number(value);
    if (type === "boolean") parsed = value === "true";
    const next = { ...seed.input };
    if (parsed === undefined || parsed === "") delete next[key]; else next[key] = parsed;
    setParseError(""); onValidity(true); onChange({ ...seed, input: next }); setRaw(JSON.stringify(next, null, 2));
  };
  return <div className="rounded-md border border-border bg-bg">
    <div className="flex items-center gap-2 border-b border-border px-3 py-2"><span className="text-xs font-semibold text-text">Step {index} · {app.display_name || app.name}</span>{tools.length ? <select value={seed.tool} onChange={event => changeTool(event.target.value)} className="min-w-0 flex-1 bg-transparent text-xs text-text outline-none"><option value="">Select seed tool</option>{seed.tool && !tool && <option value={seed.tool}>{seed.tool}</option>}{tools.map(item => <option key={item.name} value={item.name}>{item.name}</option>)}</select> : <input aria-label="Seed tool" placeholder="Tool name" value={seed.tool} onChange={event => changeTool(event.target.value)} className="min-w-0 flex-1 bg-transparent text-xs" />}<button onClick={onRemove} className="h-6 w-6 text-text-dim hover:text-red" title="Remove seed">x</button></div>
    {seed.tool && <div className="space-y-3 p-3">{tool?.description && <p className="text-xs text-text-dim">{tool.description}</p>}<div className="grid gap-2 sm:grid-cols-2">{fields.filter(field => advanced || required.includes(field)).map(field => <label key={field} className="space-y-1"><span className="text-[11px] text-text-dim">{field}{required.includes(field) && <span className="text-red"> *</span>}</span>{props[field]?.type === "boolean" ? <select value={String(seed.input?.[field] ?? false)} onChange={event => setField(field, event.target.value)} className="w-full rounded border border-border bg-surface px-2 py-1.5 text-xs"><option value="false">False</option><option value="true">True</option></select> : <input value={typeof seed.input?.[field] === "object" ? JSON.stringify(seed.input[field]) : String(seed.input?.[field] ?? "")} onChange={event => setField(field, event.target.value)} placeholder={props[field]?.description || props[field]?.type || "value"} className="w-full rounded border border-border bg-surface px-2 py-1.5 text-xs text-text outline-none focus:border-accent" />}</label>)}</div><div className="flex gap-3"><button disabled={!!parseError} onClick={() => setAdvanced(!advanced)} className="text-xs text-accent hover:underline">{advanced ? "Required fields only" : "Show optional fields"}</button><button onClick={() => setAdvanced(true)} className="text-xs text-text-dim hover:text-text">Raw JSON</button></div>{parseError && <p role="alert" className="text-xs text-red">{parseError}</p>}{(advanced || !tool) && <textarea aria-label="Seed input JSON" aria-invalid={!!parseError} value={raw} onChange={event => changeRaw(event.target.value)} rows={4} className="w-full rounded border border-border bg-surface p-2 font-mono text-xs text-text outline-none focus:border-accent" />}</div>}
  </div>;
}

function WebsiteEditor({ catalog, value, onChange, onRemove }: { catalog: WebFixtureCatalog; value: WebFixtureSpec; onChange: (value: WebFixtureSpec) => void; onRemove: () => void }) {
  return <div className="rounded-md border border-border bg-bg">
    <div className="flex items-start justify-between gap-3 border-b border-border px-3 py-2"><div className="min-w-0"><div className="text-sm font-semibold text-text">{catalog.name}</div><div className="truncate text-xs text-text-dim">{catalog.description}</div></div><button onClick={onRemove} className="h-7 w-7 shrink-0 text-text-dim hover:text-red" title="Remove website">x</button></div>
    <div className="grid gap-3 p-3 sm:grid-cols-2">
      <label className="space-y-1"><span className="text-[11px] font-semibold uppercase text-text-dim">Scenario</span><select value={value.scenario} onChange={event => onChange({ ...value, scenario: event.target.value })} className="w-full rounded border border-border bg-surface px-2 py-2 text-sm text-text">{catalog.scenarios.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select><span className="block text-xs text-text-dim">{catalog.scenarios.find(item => item.id === value.scenario)?.description}</span></label>
      <div className="grid gap-2 sm:grid-cols-2">{(catalog.seed_fields || []).map(field => <label key={field.name} className="space-y-1"><span className="text-[11px] text-text-dim">{field.label}{field.required && <span className="text-red"> *</span>}</span><input value={String(value.seed?.[field.name] ?? field.default ?? "")} onChange={event => onChange({ ...value, seed: { ...value.seed, [field.name]: event.target.value } })} className="w-full rounded border border-border bg-surface px-2 py-1.5 text-xs text-text outline-none focus:border-accent" /></label>)}</div>
    </div>
  </div>;
}

function Builder({ initial, catalog, onClose, onSaved }: { initial?: Environment; catalog: Catalog; onClose: () => void; onSaved: () => void }) {
  const [name, setName] = useState(initial?.name || "");
  const [description, setDescription] = useState(initial?.description || "");
  const [spec, setSpec] = useState<Spec>({ ...emptySpec(), ...(initial?.spec || {}), connection_bindings: initial?.spec.connection_bindings || [], mcp_server_ids: initial?.spec.mcp_server_ids || [], web_fixtures: initial?.spec.web_fixtures || [], protocol_fixtures: initial?.spec.protocol_fixtures || [] });
  const [definition, setDefinition] = useState(initial);
  const [startFailure, setStartFailure] = useState("");
  const [invalidSteps, setInvalidSteps] = useState<number[]>([]);
  const [previousModes, setPreviousModes] = useState<Pick<Spec,"network_mode" | "integration_mode"> | null>(null);
  const [appName, setAppName] = useState("");
  const [version, setVersion] = useState("");
  const [seedApp, setSeedApp] = useState("");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const selectedApps = catalog.apps.filter(item => spec.app_install_ids.includes(item.install_id));
  const selectedConnections = catalog.connections.filter(item => spec.connection_ids.includes(item.id));
  const selectedMCPs = (catalog.managed_mcps || []).filter(item => spec.mcp_server_ids.includes(item.id));
  const fakeSlugs = new Set(spec.integration_bindings.filter(item => item.expose_to_agents).map(item => item.slug));
  const selectedFakes = catalog.integrations.filter(item => fakeSlugs.has(item.slug));
  const selectedWebPacks = new Set(spec.web_fixtures.map(item => item.pack));
  const selectedProtocolPacks = new Set(spec.protocol_fixtures.map(item => item.pack));
  const suggested = useMemo(() => { const slugs = new Set<string>(); selectedApps.forEach(app => (app.integration_roles || []).forEach(role => (role.compatible_slugs || []).forEach(slug => slugs.add(slug)))); return catalog.integrations.filter(item => slugs.has(item.slug)) }, [selectedApps, catalog.integrations]);
  const toggleApp = (item: CatalogApp) => setSpec(value => {
    const removing = value.app_install_ids.includes(item.install_id);
    const appInstallIDs = removing ? value.app_install_ids.filter(id => id !== item.install_id) : [...value.app_install_ids, item.install_id];
    const apps = catalog.apps.filter(app => appInstallIDs.includes(app.install_id));
    let connectionBindings = value.connection_bindings.filter(binding => apps.some(app => app.name === binding.app));
    for (const connection of catalog.connections.filter(candidate => value.connection_ids.includes(candidate.id))) {
      if (connectionBindings.some(binding => binding.connection_id === connection.id)) continue;
      const matches = compatibleConnectionTargets(connection, apps);
      if (matches.length === 1) connectionBindings = [...connectionBindings, { app: matches[0].app, role: matches[0].role, connection_id: connection.id }];
    }
    return { ...value, app_install_ids: appInstallIDs, connection_bindings: connectionBindings };
  });
  const toggleConnection = (item: Connection) => {
    if (!spec.connection_ids.length && !previousModes) {
      setPreviousModes({ network_mode: spec.network_mode, integration_mode: spec.integration_mode });
    }
    setSpec(value => {
      if (value.connection_ids.includes(item.id)) return { ...value, connection_ids: value.connection_ids.filter(id => id !== item.id), connection_bindings: value.connection_bindings.filter(binding => binding.connection_id !== item.id) };
      const matches = compatibleConnectionTargets(item, selectedApps);
      return { ...value, connection_ids: [...value.connection_ids, item.id], connection_bindings: matches.length === 1 ? [...value.connection_bindings, { app: matches[0].app, role: matches[0].role, connection_id: item.id }] : value.connection_bindings, integration_mode: "real", network_mode: value.network_mode === "block" ? "passthrough" : value.network_mode };
    });
  };
  const setConnectionTarget = (connection: Connection, target: string) => setSpec(value => {
    const remaining = value.connection_bindings.filter(binding => binding.connection_id !== connection.id);
    if (!target) return { ...value, connection_bindings: remaining };
    const [app, role] = target.split("\u0000");
    return { ...value, connection_bindings: [...remaining, { app, role, connection_id: connection.id }] };
  });
  const toggleMCP = (item: ManagedMCP) => setSpec(value => ({ ...value, mcp_server_ids: value.mcp_server_ids.includes(item.id) ? value.mcp_server_ids.filter(id => id !== item.id) : [...value.mcp_server_ids, item.id] }));
  const toggleFake = (item: Integration) => setSpec(value => { if (fakeSlugs.has(item.slug)) return { ...value, integration_bindings: value.integration_bindings.filter(binding => binding.slug !== item.slug) }; const roleBindings = selectedApps.flatMap(app => (app.integration_roles || []).filter(role => (role.kind || "integration") !== "app" && (role.compatible_slugs || []).includes(item.slug)).map(role => ({ app: app.name, role: role.role, slug: item.slug, name: `Mock ${item.name}` }))); return { ...value, integration_bindings: [...value.integration_bindings, { slug: item.slug, expose_to_agents: true, name: `Mock ${item.name}` }, ...roleBindings] } });
  const toggleWebsite = (item: WebFixtureCatalog) => setSpec(value => selectedWebPacks.has(item.id) ? { ...value, web_fixtures: value.web_fixtures.filter(fixture => fixture.pack !== item.id) } : { ...value, web_fixtures: [...value.web_fixtures, { id: item.id, pack: item.id, version: item.version, scenario: item.scenarios[0]?.id || "default", strict: true, seed: Object.fromEntries((item.seed_fields || []).map(field => [field.name, field.default])) }] });
  const toggleProtocol = (item: ProtocolFixtureCatalog) => setSpec(value => {
    if (selectedProtocolPacks.has(item.id)) return { ...value, protocol_fixtures: value.protocol_fixtures.filter(fixture => fixture.pack !== item.id) };
    const target = catalog.apps.find(app => app.name === item.target_app);
    return { ...value, app_install_ids: target && !value.apps?.some(app => app.name === target.name) && !value.app_install_ids.includes(target.install_id) ? [...value.app_install_ids, target.install_id] : value.app_install_ids, protocol_fixtures: [...value.protocol_fixtures, { id: item.id, pack: item.id, version: item.version, target_app: item.target_app }] };
  });
  const save = async (action: "save" | "start" | "restart") => {
    if (action === "restart" && !window.confirm("Restart this environment? The current runtime and unsaved runtime data will be destroyed.")) return;
    setSaving(true); setError(""); setStartFailure("");
    try {
      const saved = await request<Environment>(definition ? `/environments/${definition.id}` : "/environments", {
        method: definition ? "PUT" : "POST", body: JSON.stringify({ name, description, spec })
      });
      setDefinition(saved);
      if (action !== "save") {
        try {
          await request(`/environments/${saved.id}/${action}`, { method: "POST" });
          onSaved();
        } catch (caught: any) {
          setStartFailure(`Saved, ${action} failed. ${caught.message}`);
          onSaved();
          const current = await request<Environment>(`/environments/${saved.id}`).catch(() => null);
          if (current?.id === saved.id) setDefinition(current);
          return;
        }
      }
      if (action === "save") onSaved();
      onClose();
    } catch (caught: any) { setError(caught.message) }
    finally { setSaving(false) }
  };
  const named = spec.apps || [];
  const addNamed = () => {
    const trimmed = appName.trim().toLowerCase();
    if (!trimmed) return;
    if (named.some(app => app.name.toLowerCase() === trimmed) || selectedApps.some(app => app.name === trimmed)) {
      setError("This app is already selected."); return;
    }
    setSpec({ ...spec, apps: [...named, { name: trimmed, version: version.trim() || undefined }] });
    setAppName(""); setVersion(""); setError("");
  };
  const availableSeedApps = [...selectedApps, ...named.map(({ name }) => ({ name, install_id: 0, display_name: name }))];
  const removeSeed = (index: number) => {
    try {
      if (invalidSteps.some(step => step !== index)) throw new Error("Correct invalid JSON before removing other steps.");
      const seeds = spec.seeds.filter((_, i) => i !== index).map(seed => ({ ...seed, input: shiftReferences(seed.input, index) }));
      setSpec({ ...spec, seeds }); setInvalidSteps([]); setError("");
    } catch (caught: any) { setError(caught.message) }
  };
  const running = definition?.active_run?.status === "running";
  const transitioning = definition?.active_run && !running;
  const disabled = saving || !name.trim() || invalidSteps.length > 0 || !!appName.trim() || !!version.trim() || spec.seeds.some(seed => !seed.tool.trim()) || named.length + spec.app_install_ids.length > 16;
  return <div className="fixed inset-0 z-40 flex justify-end bg-black/40"><div className="flex h-full w-full max-w-3xl flex-col border-l border-border bg-bg shadow-2xl">
    <header className="flex h-14 items-center justify-between border-b border-border px-5"><div><h2 className="text-sm font-semibold text-text">{definition ? "Edit environment" : "New environment"}</h2><p className="text-xs text-text-dim">{definition?.id || "Isolated project runtime"}</p></div><button onClick={onClose} className="h-8 w-8 text-lg text-text-dim hover:text-text" title="Close">x</button></header>
    <div className="flex-1 space-y-6 overflow-y-auto p-5">
      <section className="grid gap-3 sm:grid-cols-2"><label className="space-y-1"><span className="text-[11px] font-semibold uppercase text-text-dim">Name</span><input value={name} onChange={event => setName(event.target.value)} autoFocus className="w-full rounded-md border border-border bg-surface px-3 py-2 text-sm text-text outline-none focus:border-accent" /></label><label className="space-y-1"><span className="text-[11px] font-semibold uppercase text-text-dim">TTL</span><select value={spec.ttl_seconds} onChange={event => setSpec({ ...spec, ttl_seconds: Number(event.target.value) })} className="w-full rounded-md border border-border bg-surface px-3 py-2 text-sm"><option value={900}>15 minutes</option><option value={3600}>1 hour</option><option value={14400}>4 hours</option><option value={86400}>24 hours</option></select></label><label className="space-y-1 sm:col-span-2"><span className="text-[11px] font-semibold uppercase text-text-dim">Description</span><input value={description} onChange={event => setDescription(event.target.value)} className="w-full rounded-md border border-border bg-surface px-3 py-2 text-sm text-text outline-none focus:border-accent" /></label></section>
      <section className="space-y-3"><SearchPicker label="Apps" placeholder="Search installed apps" items={catalog.apps.filter(app => !named.some(item => item.name === app.name))} selected={new Set(spec.app_install_ids.map(String))} keyOf={item => String(item.install_id)} titleOf={item => item.display_name || item.name} detailOf={item => item.description || item.name} onToggle={toggleApp} /><Chips items={selectedApps} keyOf={item => String(item.install_id)} labelOf={item => item.display_name || item.name} onRemove={toggleApp} />
        <div className="rounded-md border border-border p-3 space-y-2">
          <h3 className="text-xs font-semibold">Run an app by name</h3>
          <p className="text-xs text-text-dim">Use a registry app without installing it in the project. Named apps use simulated integrations.</p>
          <div className="flex flex-col gap-2 sm:flex-row">
            <input aria-label="App name" placeholder="App name" value={appName} onChange={event => setAppName(event.target.value)} className="min-w-0 flex-1 rounded border border-border bg-surface px-2 py-1.5 text-sm" />
            <input aria-label="Version constraint" placeholder="Version (optional)" value={version} onChange={event => setVersion(event.target.value)} className="min-w-0 flex-1 rounded border border-border bg-surface px-2 py-1.5 text-sm" />
            <button disabled={!appName.trim() || named.length + spec.app_install_ids.length >= 16} onClick={addNamed} className="rounded border border-border px-3 py-2 text-xs disabled:opacity-40">Add app</button>
          </div>
          {named.length > 0 && <Chips items={named} keyOf={item => item.name} labelOf={item => [item.name, item.version].filter(Boolean).join(" ")} onRemove={item => setSpec({ ...spec, apps: named.filter(app => app !== item) })} />}
          {(appName.trim() || version.trim()) && <p className="text-xs text-text-dim">Add the app or clear the fields before saving.</p>}
          {named.length + spec.app_install_ids.length > 16 && <p role="alert" className="text-xs text-red">Select up to 16 apps.</p>}
        </div></section>
      <section className="space-y-3"><SearchPicker label="Managed MCP servers" placeholder="Search project MCP servers" items={catalog.managed_mcps || []} selected={new Set(spec.mcp_server_ids.map(String))} keyOf={item => String(item.id)} titleOf={item => item.name} detailOf={item => item.description || `${item.tool_count} tools`} onToggle={toggleMCP} /><Chips items={selectedMCPs} keyOf={item => String(item.id)} labelOf={item => `${item.name} - ${item.tool_count} tools`} onRemove={toggleMCP} /></section>
      <section className="space-y-3"><SearchPicker label="Existing connections" placeholder="Search project connections" items={catalog.connections} selected={new Set(spec.connection_ids.map(String))} keyOf={item => String(item.id)} titleOf={item => item.name} detailOf={item => item.app_slug} onToggle={toggleConnection} />
        {previousModes && (previousModes.network_mode !== spec.network_mode || previousModes.integration_mode !== spec.integration_mode) && <div className="rounded border border-accent/40 bg-accent/10 p-3 text-xs">
          <p>{spec.connection_ids.length ? "Selecting a connection changed the runtime settings." : "All connections removed. The changed settings are still active."} Network {spec.network_mode === "passthrough" ? "allowed" : spec.network_mode} · {spec.integration_mode} integrations.</p>
          <button className="mt-2 text-accent underline" onClick={() => { setSpec({ ...spec, ...previousModes }); setPreviousModes(null) }}>Restore previous settings</button>
        </div>}
        <div className="space-y-2">{selectedConnections.map(connection => { const targets = compatibleConnectionTargets(connection, selectedApps); const binding = spec.connection_bindings.find(item => item.connection_id === connection.id); const value = binding ? `${binding.app}\u0000${binding.role}` : ""; const selectedTarget = targets.find(target => target.app === binding?.app && target.role === binding?.role); return <div key={connection.id} className="flex flex-col gap-2 rounded-md border border-border bg-bg px-3 py-2 sm:flex-row sm:items-center"><div className="min-w-0 flex-1"><div className="truncate text-sm font-medium">{connection.name}</div><div className="truncate text-xs text-text-dim">{selectedTarget ? `${connection.app_slug} -> ${selectedTarget.appLabel} / ${selectedTarget.roleLabel}` : `${connection.app_slug} -> agent tools only`}</div></div><select value={value} onChange={event => setConnectionTarget(connection, event.target.value)} className="min-w-0 rounded border border-border bg-surface px-2 py-1.5 text-xs sm:w-56"><option value="">Agent tools only</option>{targets.map(target => <option key={`${target.app}-${target.role}`} value={`${target.app}\u0000${target.role}`}>{target.appLabel} / {target.roleLabel}</option>)}</select><button onClick={() => toggleConnection(connection)} className="h-7 w-7 text-text-dim hover:text-red" title="Remove connection">x</button></div> })}</div></section>
      <section className="space-y-3"><SearchPicker label="Fake connections" placeholder="Search integration catalog" items={catalog.integrations} selected={fakeSlugs} keyOf={item => item.slug} titleOf={item => item.name} detailOf={item => item.description || `${item.tool_count} tools`} onToggle={toggleFake} />{suggested.length > 0 && <div className="flex flex-wrap items-center gap-1.5"><span className="text-xs text-text-dim">Suggested:</span>{suggested.filter(item => !fakeSlugs.has(item.slug)).slice(0, 6).map(item => <button key={item.slug} onClick={() => toggleFake(item)} className="rounded border border-border px-2 py-1 text-xs text-text hover:border-accent">+ {item.name}</button>)}</div>}<Chips items={selectedFakes} keyOf={item => item.slug} labelOf={item => `Mock ${item.name}`} onRemove={toggleFake} /></section>
      <section className="space-y-3"><SearchPicker label="Websites" placeholder="Search simulated websites" items={catalog.web_fixtures || []} selected={selectedWebPacks} keyOf={item => item.id} titleOf={item => item.name} detailOf={item => item.description} onToggle={toggleWebsite} /><div className="space-y-2">{spec.web_fixtures.map((fixture, index) => { const item = catalog.web_fixtures?.find(candidate => candidate.id === fixture.pack); return item ? <WebsiteEditor key={fixture.id} catalog={item} value={fixture} onChange={next => setSpec(value => ({ ...value, web_fixtures: value.web_fixtures.map((current, currentIndex) => currentIndex === index ? next : current) }))} onRemove={() => toggleWebsite(item)} /> : null })}</div></section>
      <section className="space-y-3"><SearchPicker label="Protocol fixtures" placeholder="Search simulated protocols" items={catalog.protocol_fixtures || []} selected={selectedProtocolPacks} keyOf={item => item.id} titleOf={item => item.name} detailOf={item => item.description} onToggle={toggleProtocol} /><div className="space-y-2">{spec.protocol_fixtures.map(fixture => { const item = catalog.protocol_fixtures?.find(candidate => candidate.id === fixture.pack); return item ? <div key={fixture.id} className="flex items-center justify-between rounded-md border border-border bg-bg px-3 py-2"><div className="min-w-0"><div className="text-sm font-semibold">{item.name}</div><div className="truncate text-xs text-text-dim">{item.protocol} through {item.target_app}</div></div><button onClick={() => toggleProtocol(item)} className="h-7 w-7 text-text-dim hover:text-red" title="Remove protocol fixture">x</button></div> : null })}</div></section>
      <section className="space-y-3"><div className="flex items-center justify-between"><h3 className="text-[11px] font-semibold uppercase text-text-dim">Seed plan</h3><select disabled={invalidSteps.length > 0} value={seedApp} onChange={event => { const app = availableSeedApps.find(item => item.name === event.target.value); if (app) { setSpec(value => ({ ...value, seeds: [...value.seeds, { app: app.name, tool: "", input: {} }] })); setSeedApp("") } }} className="rounded border border-border bg-surface px-2 py-1.5 text-xs"><option value="">Add seed step</option>{availableSeedApps.map(app => <option key={app.name} value={app.name}>{app.display_name || app.name}</option>)}</select></div><div className="space-y-2">{spec.seeds.length === 0 ? <div className="rounded-md border border-dashed border-border p-4 text-center text-xs text-text-dim">No seed steps</div> : spec.seeds.map((seed, index) => { const app = availableSeedApps.find(item => item.name === seed.app) || { name: seed.app, install_id: 0 }; return <SeedEditor index={index} onValidity={valid => setInvalidSteps(previous => [...previous.filter(step => step !== index), ...(valid ? [] : [index])])} key={`${seed.app}-${index}-${spec.seeds.length}`} app={app} seed={seed} onChange={next => setSpec(value => ({ ...value, seeds: value.seeds.map((current, currentIndex) => currentIndex === index ? next : current) }))} onRemove={() => removeSeed(index)} /> })}</div></section>
      <section className="grid gap-3 sm:grid-cols-2"><label className="space-y-1"><span className="text-[11px] font-semibold uppercase text-text-dim">Network</span><select value={spec.network_mode} onChange={event => setSpec({ ...spec, network_mode: event.target.value })} className="w-full rounded border border-border bg-surface px-2 py-2 text-sm"><option value="block">Block external network</option><option value="record">Record traffic</option><option value="replay">Replay cassette</option><option value="passthrough">Allow network</option></select></label><label className="space-y-1"><span className="text-[11px] font-semibold uppercase text-text-dim">Integrations</span><select value={spec.integration_mode} onChange={event => setSpec({ ...spec, integration_mode: event.target.value })} className="w-full rounded border border-border bg-surface px-2 py-2 text-sm"><option value="mock">Fake responses</option><option value="real">Real connections</option></select></label></section>
    </div>
    {error && <p role="alert" className="border-t border-border bg-red/10 px-5 py-3 text-xs text-red">{error}</p>}
    {startFailure && <div role="alert" className="border-t border-border px-5 py-3 text-xs text-red">{startFailure}
      {definition?.reconcile_next_at && <p>Automatic retry scheduled for {new Date(definition.reconcile_next_at).toLocaleString()}.</p>}
    </div>}
    <footer className="flex flex-wrap items-center justify-end gap-2 border-t border-border px-5 py-3">
      <button onClick={onClose} disabled={saving} className="rounded-md border border-border px-4 py-2 text-sm hover:bg-surface">Cancel</button>
      <button disabled={disabled} onClick={() => save("save")} className="rounded-md border border-border px-4 py-2 text-sm hover:bg-surface disabled:opacity-40">{running ? "Save for next start" : "Save"}</button>
      <button disabled={disabled || !!transitioning} onClick={() => save(running ? "restart" : "start")} className="rounded-md bg-accent px-4 py-2 text-sm font-semibold text-bg hover:bg-accent-hover disabled:opacity-40">{running ? "Save and restart" : startFailure ? "Retry start" : "Save and start"}</button>
    </footer>
  </div></div>;
}

function Metric({ label, value }: { label: string; value: string }) { return <div className="rounded border border-border bg-surface p-3"><span className="block text-[11px] uppercase text-text-dim">{label}</span><span className="mt-1 block truncate text-sm font-semibold">{value}</span></div> }
function CompactList({ rows, empty }: { rows: { title: string; detail: string; code?: string }[]; empty: string }) { if (rows.length === 0) return <p className="py-8 text-center text-xs text-text-dim">{empty}</p>; return <div className="divide-y divide-border">{rows.map((item, index) => <div key={`${item.title}-${index}`} className="py-2 first:pt-0 last:pb-0"><div className="text-xs font-medium text-text">{item.title}</div><div className="text-xs text-text-dim">{item.detail}</div>{item.code && <pre className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap rounded bg-bg p-2 text-[10px] text-text-dim">{item.code}</pre>}</div>)}</div> }

function WebsiteInspector({ run, fixtures }: { run: Run; fixtures: WebFixtureRun[] }) {
  const [selected, setSelected] = useState(fixtures[0]?.id || "");
  const [detail, setDetail] = useState<any>(null);
  const [error, setError] = useState("");
  const generation = useRef(0);
  const load = useCallback(async (id: string, reset = false) => {
    const current = ++generation.current;
    if (!id) return;
    try {
      const result = await request(`/runs/${run.id}/fixtures/${id}${reset ? "/reset" : ""}`, reset ? { method: "POST" } : undefined);
      if (current === generation.current) { setDetail(result); setError("") }
    } catch (caught: any) { if (current === generation.current) setError(caught.message) }
  }, [run.id]);
  useEffect(() => { if (!fixtures.some(item => item.id === selected)) setSelected(fixtures[0]?.id || "") }, [fixtures, selected]);
  useEffect(() => {
    setDetail(null); setError(""); load(selected);
    return () => { generation.current++ };
  }, [load, selected]);
  const current = fixtures.find(item => item.id === selected);
  const reset = () => load(selected, true);
  if (fixtures.length === 0) return <p className="py-8 text-center text-xs text-text-dim">No websites in this environment</p>;
  return <div className="grid gap-4 lg:grid-cols-[260px_minmax(0,1fr)]">
    <div className="overflow-hidden rounded-md border border-border">{fixtures.map(item => <button key={item.id} onClick={() => setSelected(item.id)} className={`block w-full border-b border-border px-3 py-3 text-left last:border-0 ${selected === item.id ? "bg-surface" : "hover:bg-surface/50"}`}><span className="block text-sm font-medium capitalize">{item.pack}</span><span className="block text-xs text-text-dim">{item.scenario}</span></button>)}</div>
    <div className="min-w-0 space-y-3">{current && <div className="flex flex-wrap items-center justify-between gap-2"><div><h3 className="text-sm font-semibold capitalize">{current.pack}</h3><p className="font-mono text-xs text-text-dim">{current.id}</p></div><div className="flex gap-2"><button onClick={() => window.open(current.preview_path, "_blank", "noopener,noreferrer")} className="rounded-md bg-accent px-3 py-1.5 text-xs font-semibold text-bg">Open preview</button><button onClick={() => navigator.clipboard.writeText(new URL(current.preview_path, window.location.origin).toString())} className="rounded-md border border-border px-3 py-1.5 text-xs hover:bg-surface">Copy URL</button><button onClick={reset} className="rounded-md border border-border px-3 py-1.5 text-xs hover:border-red hover:text-red">Reset</button></div></div>}
      {error && <p className="rounded border border-red/40 bg-red/10 p-2 text-xs text-red">{error}</p>}
      {detail && <div className="grid gap-3 xl:grid-cols-2"><section><h4 className="mb-2 text-[11px] font-semibold uppercase text-text-dim">State</h4><pre className="max-h-96 overflow-auto rounded-md border border-border bg-bg p-3 text-[11px] text-text">{JSON.stringify(detail.state, null, 2)}</pre></section><section><h4 className="mb-2 text-[11px] font-semibold uppercase text-text-dim">Events</h4><div className="max-h-96 overflow-auto rounded-md border border-border px-3">{detail.events?.length ? detail.events.map((event: any) => <div key={event.id} className="border-b border-border py-3 last:border-0"><div className="text-xs font-semibold text-text">{event.type}</div><div className="mt-1 text-[11px] text-text-dim">{new Date(event.created_at).toLocaleString()}</div><pre className="mt-1 whitespace-pre-wrap text-[10px] text-text-dim">{JSON.stringify(event.data, null, 2)}</pre></div>) : <p className="py-8 text-center text-xs text-text-dim">No events yet</p>}</div></section></div>}
    </div>
  </div>;
}

function ProtocolInspector({ run, fixtures }: { run: Run; fixtures: ProtocolFixtureRun[] }) {
  const [selected, setSelected] = useState(fixtures[0]?.id || "");
  const [detail, setDetail] = useState<any>(null);
  const [error, setError] = useState("");
  useEffect(() => { if (!fixtures.some(item => item.id === selected)) setSelected(fixtures[0]?.id || "") }, [fixtures, selected]);
  useEffect(() => {
    setDetail(null); setError("");
    if (!selected) return;
    let cancelled = false;
    let after = 0;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const { events } = await request<{ events: {id:number}[] }>(`/runs/${run.id}/protocol-fixtures/${selected}?after=${after}`);
        if (cancelled) return;
        if (events.length) {
          after = events[events.length - 1].id;
          setDetail((current: any) => ({ events: [...(current?.events || []), ...events].slice(-200) }));
        } else setDetail((current: any) => current || { events: [] });
        setError("");
      } catch (caught: any) { if (!cancelled) setError(caught.message) }
      if (!cancelled) timer = setTimeout(poll, 2000);
    };
    poll();
    return () => { cancelled = true; clearTimeout(timer) };
  }, [run.id, selected]);
  if (fixtures.length === 0) return <p className="py-8 text-center text-xs text-text-dim">No protocol fixtures in this environment</p>;
  return <div className="grid gap-4 lg:grid-cols-[260px_minmax(0,1fr)]"><div className="overflow-hidden rounded-md border border-border">{fixtures.map(item => <button key={item.id} onClick={() => setSelected(item.id)} className={`block w-full border-b border-border px-3 py-3 text-left last:border-0 ${selected === item.id ? "bg-surface" : "hover:bg-surface/50"}`}><span className="block text-sm font-medium">{item.pack}</span><span className="block text-xs text-text-dim">{item.protocol} - {item.status}</span></button>)}</div><div className="min-w-0">{error && <p className="mb-3 rounded border border-red/40 bg-red/10 p-2 text-xs text-red">{error}</p>}{detail && <div className="overflow-hidden rounded-md border border-border"><div className="border-b border-border bg-surface px-3 py-2 text-[11px] font-semibold uppercase text-text-dim">Recent protocol events · last 200</div>{detail.events?.length ? detail.events.slice().reverse().map((event: any) => <div key={event.id} className="border-b border-border p-3 last:border-0"><div className="flex items-center justify-between gap-3"><span className="text-xs font-semibold">{event.type}</span><span className="text-[10px] text-text-dim">{event.direction}</span></div><div className="mt-1 text-[10px] text-text-dim">{new Date(event.created_at).toLocaleString()}</div><pre className="mt-2 overflow-auto whitespace-pre-wrap text-[10px] text-text-dim">{JSON.stringify(event.data, null, 2)}</pre></div>) : <p className="p-8 text-center text-xs text-text-dim">No protocol traffic yet</p>}</div>}</div></div>;
}

function VoiceInspector({ run, agents, providers, protocolFixtures }: { run: Run; agents: any[]; providers: RealtimeProvider[]; protocolFixtures: ProtocolFixtureRun[] }) {
  type Summary = { id: string; status: string; caller_goal: string; duration_ms: number };
  const [calls, setCalls] = useState<Summary[]>([]);
  const [call, setCall] = useState<VoiceCall | null>(null);
  const [next, setNext] = useState("");
  const [loading, setLoading] = useState(false);
  const generation = useRef(0);
  const [selected, setSelected] = useState("");
  const [agent, setAgent] = useState(agents[0]?.alias || "");
  const [goal, setGoal] = useState("");
  const [provider, setProvider] = useState(providers[0]?.name || "");
  const [voice, setVoice] = useState(providers[0]?.default_voice || "");
  const [transport, setTransport] = useState<"direct" | "carrier">(protocolFixtures.length ? "carrier" : "direct");
  const [protocolFixture, setProtocolFixture] = useState(protocolFixtures[0]?.id || "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const load = useCallback(async (before = "") => {
    const current = ++generation.current;
    setLoading(true);
    try {
      const page = await request<{items: Summary[]; next?: string}>(`/runs/${run.id}/voice-calls?view=summary&before=${encodeURIComponent(before)}`);
      if (current !== generation.current) return;
      setCalls(rows => before ? [...rows, ...page.items] : page.items);
      setNext(page.next || "");
      setSelected(id => id || page.items[0]?.id || "");
    } catch (caught: any) { if (current === generation.current) setError(caught.message) }
    finally { if (current === generation.current) setLoading(false) }
  }, [run.id]);
  useEffect(() => { load(); return () => { generation.current++ } }, [load]);
  useEffect(() => {
    if (!selected || call?.id === selected) return;
    let cancelled = false;
    request<VoiceCall>(`/runs/${run.id}/voice-calls/${selected}`).then(value => {
      if (!cancelled) setCall(value);
    }).catch(caught => { if (!cancelled) setError(caught.message) });
    return () => { cancelled = true };
  }, [run.id, selected]);
  useEffect(() => { if (!agents.some(item => item.alias === agent)) setAgent(agents[0]?.alias || "") }, [agents, agent]);
  const start = async () => {
    setBusy(true);
    setError("");
    try {
      const call = await request<VoiceCall>(`/runs/${run.id}/voice-calls`, { method: "POST", body: JSON.stringify({ caller_goal: goal.trim(), caller_persona: "A natural, concise customer", caller_behavior: "Ask follow-up questions when needed. End the call once the goal is resolved or clearly cannot be resolved.", target_agent: agent, provider, caller_provider: provider, voice, caller_voice: voice, timeout_seconds: 90, transport, protocol_fixture: transport === "carrier" ? protocolFixture : undefined }) });
      setCall(call);
      setCalls(current => [{ id: call.id, status: call.status, caller_goal: call.spec.caller_goal, duration_ms: call.metrics.duration_ms }, ...current.filter(item => item.id !== call.id)]);
      setSelected(call.id);
      setGoal("");
    } catch (caught: any) {
      setError(caught.message);
      await load();
    } finally {
      setBusy(false);
    }
  };

  if (agents.length === 0) return <p className="py-8 text-center text-xs text-text-dim">This runtime has no agents. Add an agent to the environment or launch the call from Evals.</p>;
  return <div className="grid gap-4 lg:grid-cols-[300px_minmax(0,1fr)]">
    <div className="space-y-3">
      <div className="space-y-3 rounded-md border border-border bg-surface p-3">
        <label className="block space-y-1"><span className="text-[11px] font-semibold uppercase text-text-dim">Receptionist</span><select value={agent} onChange={event => setAgent(event.target.value)} className="w-full rounded border border-border bg-bg px-2 py-2 text-sm">{agents.map(item => <option key={item.alias} value={item.alias}>{item.alias || item.name}</option>)}</select></label>
        <label className="block space-y-1"><span className="text-[11px] font-semibold uppercase text-text-dim">Call path</span><select value={transport} onChange={event => setTransport(event.target.value as "direct" | "carrier")} className="w-full rounded border border-border bg-bg px-2 py-2 text-sm"><option value="direct">Direct audio bridge</option>{protocolFixtures.length > 0 && <option value="carrier">Through Telephony carrier</option>}</select></label>
        {transport === "carrier" && <label className="block space-y-1"><span className="text-[11px] font-semibold uppercase text-text-dim">Carrier fixture</span><select value={protocolFixture} onChange={event => setProtocolFixture(event.target.value)} className="w-full rounded border border-border bg-bg px-2 py-2 text-sm">{protocolFixtures.map(item => <option key={item.id} value={item.id}>{item.id} - {item.protocol}</option>)}</select></label>}
        <label className="block space-y-1"><span className="text-[11px] font-semibold uppercase text-text-dim">What does the caller need?</span><textarea rows={4} value={goal} onChange={event => setGoal(event.target.value)} placeholder="Book an appointment for tomorrow afternoon." className="w-full resize-y rounded border border-border bg-bg p-2 text-sm outline-none focus:border-accent" /></label>
        <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-1 xl:grid-cols-2"><label className="space-y-1"><span className="text-[11px] text-text-dim">Provider</span><select value={provider} onChange={event => { const next = providers.find(item => item.name === event.target.value); setProvider(event.target.value); setVoice(next?.default_voice || "") }} className="w-full rounded border border-border bg-bg px-2 py-2 text-xs">{providers.map(item => <option key={item.name} value={item.name}>{item.name}</option>)}</select></label><label className="space-y-1"><span className="text-[11px] text-text-dim">Voice</span><input value={voice} onChange={event => setVoice(event.target.value)} placeholder="Default" className="w-full rounded border border-border bg-bg px-2 py-2 text-xs" /></label></div>
        {providers.length === 0 && <p className="text-xs text-red">No realtime voice provider is configured.</p>}
        <button disabled={busy || !goal.trim() || !agent || !provider || (transport === "carrier" && !protocolFixture)} onClick={start} className="w-full rounded bg-accent px-3 py-2 text-sm font-semibold text-bg disabled:opacity-40">{busy ? "Call in progress..." : "Start simulated call"}</button>
        {error && <p className="text-xs text-red">{error}</p>}
      </div>
      <div className="overflow-hidden rounded-md border border-border">{calls.length === 0 ? <p className="p-4 text-center text-xs text-text-dim">No calls yet</p> : calls.map(item => <button key={item.id} onClick={() => setSelected(item.id)} className={`block w-full border-b border-border p-3 text-left last:border-0 ${selected === item.id ? "bg-surface" : "hover:bg-surface/50"}`}><span className="block truncate text-xs font-medium">{item.caller_goal}</span><span className="mt-1 block text-[11px] text-text-dim">{item.status} - {(item.duration_ms / 1000).toFixed(1)}s</span></button>)}</div>
      {next && <button className="text-xs text-accent" disabled={loading} onClick={() => load(next)}>Load older calls</button>}
    </div>
    <div className="min-w-0">{call && call.id === selected ? <div className="space-y-3">
      <div className="grid gap-2 sm:grid-cols-3 xl:grid-cols-6"><Metric label="Status" value={call.status} /><Metric label="Duration" value={`${(call.metrics.duration_ms / 1000).toFixed(1)}s`} /><Metric label="First response" value={call.metrics.first_response_ms ? `${call.metrics.first_response_ms}ms` : "-"} /><Metric label="Average response" value={call.metrics.average_response_ms ? `${call.metrics.average_response_ms}ms` : "-"} /><Metric label="Tool calls" value={String(call.metrics.tool_calls)} /><Metric label="Audio errors" value={String(call.metrics.realtime_errors)} /></div>
      {call.error && <p className="rounded border border-red/40 bg-red/10 p-2 text-xs text-red">{call.error}</p>}
      <div className="text-xs text-text-dim">Path: <b className="text-text">{call.spec.transport === "carrier" ? `Telephony via ${call.spec.protocol_fixture}` : "Direct audio"}</b></div>
      <div className="grid gap-3 sm:grid-cols-2"><label><span className="mb-1 block text-[11px] uppercase text-text-dim">Receptionist recording</span><audio controls preload="none" src={appURL(`/voice-recordings/${call.id}/receptionist.wav`)} className="h-9 w-full" /></label><label><span className="mb-1 block text-[11px] uppercase text-text-dim">Caller recording</span><audio controls preload="none" src={appURL(`/voice-recordings/${call.id}/caller.wav`)} className="h-9 w-full" /></label></div>
      <div className="overflow-hidden rounded-md border border-border">{call.transcript.length === 0 ? <p className="p-6 text-center text-xs text-text-dim">No transcript recorded</p> : call.transcript.map((turn, index) => <div key={`${turn.at_ms}-${index}`} className="border-b border-border p-3 last:border-0"><div className="text-[10px] font-semibold uppercase text-text-dim">{turn.speaker} - {(turn.at_ms / 1000).toFixed(1)}s</div><p className="mt-1 whitespace-pre-wrap text-sm text-text">{turn.text}</p></div>)}</div>
    </div> : <p className="py-8 text-center text-xs text-text-dim">Start or select a call to inspect it.</p>}</div>
  </div>;
}

function Detail({ environment, catalog, onEdit, onRefresh }: { environment: Environment; catalog: Catalog; onEdit: () => void; onRefresh: () => void }) {
  const tabs = ["Overview", "Websites", "Protocols", "Voice calls", "Apps", "MCP servers", "Agents", "Activity", "Network", "Snapshots"];
  const [tab, setTab] = useState("Overview");
  const [inspect, setInspect] = useState<any>(null);
  const generation = useRef(0);
  const [error, setError] = useState("");
  const run = environment.active_run;
  const agent = inspect?.runtime?.agents?.[0]?.alias || environment.runtime?.agents?.[0]?.alias || "";
  const view = tab === "Activity" ? "activity" : tab === "Network" ? "network" : "overview";
  const configured = [
    ...(environment.spec.app_install_ids || []).map(id => {
      const app = catalog.apps.find(item => item.install_id === id);
      return { title: app?.display_name || app?.name || `Install #${id}`, detail: `Project install #${id}` };
    }),
    ...(environment.spec.apps || []).map(app => ({ title: app.name, detail: `By name · ${app.version || "default version"}` })),
  ];
  const load = useCallback(async () => {
    const current = ++generation.current;
    if (!run) { setInspect(null); return; }
    try {
      const result = await request<any>(`/runs/${run.id}/inspect?view=${view}${view === "activity" && agent ? `&agent=${encodeURIComponent(agent)}` : ""}`);
      if (current === generation.current) { setInspect(result); setError(""); }
    } catch (caught: any) { if (current === generation.current) setError(caught.message); }
  }, [run?.id, view, view === "activity" ? agent : ""]);
  useEffect(() => {
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => { await load(); if (!stopped && run) timer = setTimeout(poll, 5000); };
    poll();
    return () => { stopped = true; clearTimeout(timer); generation.current++; };
  }, [load, run?.id]);
  const issue = error || inspect?.runtime_error || (view === "network" && inspect?.edge_error) || (view === "activity" && inspect?.telemetry_error);
  const runtime = inspect?.runtime_state === "unavailable" ? null : inspect?.runtime || environment.runtime;
  const edge: any[] = inspect?.edge_calls || [];
  const telemetry: any[] = inspect?.telemetry || [];
  const fixtures: WebFixtureRun[] = inspect?.web_fixtures || run?.web_fixtures || [];
  const protocolFixtures: ProtocolFixtureRun[] = inspect?.protocol_fixtures || run?.protocol_fixtures || [];
  const displayStatus = environment.reconcile_status === "degraded" ? "degraded" : (run?.status || (environment.reconcile_status === "retrying" ? "retrying" : "stopped"));
  const snapshot = async () => { try { await request(`/environments/${environment.id}/snapshot`, { method: "POST", body: JSON.stringify({ description: `${environment.name} snapshot` }) }); onRefresh() } catch (caught: any) { setError(caught.message) } };
  return <section className="mt-4 overflow-hidden rounded-md border border-border">
    <header className="flex items-center justify-between border-b border-border bg-surface px-4 py-3"><div><h2 className="text-sm font-semibold">{environment.name}</h2><p className="font-mono text-xs text-text-dim">{run?.runtime_id || environment.id}</p></div><button onClick={onEdit} className="rounded border border-border px-3 py-1.5 text-xs hover:bg-bg">Edit definition</button></header>
    {environment.reconcile_status === "degraded" && <div className="border-b border-red/40 bg-red/10 px-4 py-3 text-xs text-red"><strong>Automatic reconciliation stopped after {environment.reconcile_failures} failures.</strong><span className="ml-1">{environment.reconcile_error} Edit the definition or press Retry to try explicitly.</span></div>}
    {environment.reconcile_status === "retrying" && <div className="border-b border-accent/40 bg-accent/10 px-4 py-3 text-xs text-text"><strong>{environment.desired_state === "stopped" ? "Cleanup" : "Provisioning"} retry {environment.reconcile_failures} is scheduled.</strong><span className="ml-1">Next attempt: {environment.reconcile_next_at ? new Date(environment.reconcile_next_at).toLocaleString() : "pending"}. {environment.reconcile_error}</span></div>}
    <nav className="flex overflow-x-auto border-b border-border px-2">{tabs.map(item => <button key={item} onClick={() => setTab(item)} className={`border-b-2 px-3 py-2 text-xs ${tab === item ? "border-accent text-text" : "border-transparent text-text-dim hover:text-text"}`}>{item}</button>)}</nav>
    {issue && <div role="alert" className="flex items-center justify-between border-b border-border bg-red/10 px-4 py-2 text-xs text-red"><span>{issue}</span><button className="underline" onClick={load}>Retry inspection</button></div>}
    <div className="min-h-44 p-4">
      {tab === "Overview" && <div className="grid gap-3 sm:grid-cols-3 xl:grid-cols-6"><Metric label="Status" value={displayStatus} /><Metric label={run ? "Running apps" : "Configured apps"} value={String(run ? runtime?.apps?.length || 0 : configured.length)} /><Metric label="MCP servers" value={String(runtime?.managed_mcps?.length || 0)} /><Metric label="Websites" value={String(fixtures.length)} /><Metric label="Protocols" value={String(protocolFixtures.length)} /><Metric label="Agents" value={String(runtime?.agents?.length || 0)} /><div className="grid gap-2 text-xs text-text-dim sm:col-span-3 sm:grid-cols-3 xl:col-span-6"><span>Network: <b className="text-text">{environment.spec.network_mode}</b></span><span>Integrations: <b className="text-text">{environment.spec.integration_mode}</b></span><span>Expires: <b className="text-text">{runtime?.expires_at ? new Date(runtime.expires_at).toLocaleString() : "-"}</b></span></div></div>}
      {tab === "Websites" && (run ? <WebsiteInspector run={run} fixtures={fixtures} /> : <p className="py-8 text-center text-xs text-text-dim">Start the environment to open its websites</p>)}
      {tab === "Protocols" && (run ? <ProtocolInspector run={run} fixtures={protocolFixtures} /> : <p className="py-8 text-center text-xs text-text-dim">Start the environment to inspect protocol fixtures</p>)}
      {tab === "Voice calls" && (run ? <VoiceInspector run={run} agents={runtime?.agents || []} providers={catalog.realtime_providers || []} protocolFixtures={protocolFixtures} /> : <p className="py-8 text-center text-xs text-text-dim">Start the environment to run a voice call</p>)}
      {tab === "Apps" && <div className="grid gap-4 md:grid-cols-2">
        <section><h3 className="text-xs font-semibold">Configured apps</h3><CompactList empty="No apps configured" rows={configured} /></section>
        {run && <section><h3 className="text-xs font-semibold">Running apps</h3><CompactList empty="No apps running" rows={(runtime?.apps || []).map((item: any) => ({ title: item.name, detail: `${item.status || "running"} · ${item.kind || "app"}` }))} /></section>}
      </div>}
      {tab === "MCP servers" && <CompactList empty="No managed MCP servers" rows={(runtime?.managed_mcps || []).map((item: RuntimeManagedMCP) => ({ title: item.name, detail: `${item.status || "unknown"} - ${item.tool_count || 0} tools${item.revision ? ` - ${item.revision}` : ""}` }))} />}
      {tab === "Agents" && <CompactList empty="No agents" rows={(runtime?.agents || []).map((item: any) => ({ title: item.alias || item.name, detail: `${item.status || "unknown"}${item.model ? ` - ${item.model}` : ""}` }))} />}
      {tab === "Activity" && !issue && <CompactList empty="No telemetry" rows={telemetry.slice().reverse().map((item: any) => ({ title: item.type, detail: item.time ? new Date(item.time).toLocaleString() : "", code: JSON.stringify(item.data, null, 2) }))} />}
      {tab === "Network" && !issue && <CompactList empty="No edge calls" rows={edge.slice().reverse().map((item: any) => ({ title: `${item.method} ${item.host}${item.path}`, detail: `${item.status || "-"} - ${item.mocked ? "mocked" : item.blocked ? "blocked" : item.allowed ? "allowed" : "observed"}` }))} />}
      {tab === "Snapshots" && <div className="flex items-center justify-between"><p className="text-xs text-text-dim">Snapshot runtime apps and website state.</p><button disabled={!run} onClick={snapshot} className="rounded bg-accent px-3 py-1.5 text-xs font-semibold text-bg disabled:opacity-40">Create snapshot</button></div>}
    </div>
  </section>;
}

export default function EnvironmentsPanel({ installId, projectId }: NativePanelProps) {
  activeInstallId = installId;
  activeProjectId = projectId;
  const [rows, setRows] = useState<EnvironmentSummary[]>([]);
  const [catalog, setCatalog] = useState<Catalog>({ apps: [], connections: [], integrations: [], managed_mcps: [], web_fixtures: [], protocol_fixtures: [], realtime_providers: [], agents: [], snapshots: [] });
  const [builder, setBuilder] = useState<Environment | true | null>(null);
  const [selectedID, setSelectedID] = useState("");
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [cursors, setCursors] = useState<(string | null)[]>([null]);
  const [loading, setLoading] = useState(true);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [detail, setDetail] = useState<Environment | null>(null);
  const [detailError, setDetailError] = useState("");
  const cursor = cursors[cursors.length - 1];
  const summary = rows.find(row => row.id === selectedID);
  const revision = JSON.stringify([summary?.updated_at, summary?.spec_digest, summary?.desired_state, summary?.reconcile_status, summary?.active_run?.id, summary?.active_run?.status]);
  const [refresh, setRefresh] = useState(0);
  const listGeneration = useRef(0);
  const load = useCallback(async () => {
    const generation = ++listGeneration.current;
    setLoading(true);
    try {
      const page = await request<EnvironmentPage>(`/environments?limit=50${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`);
      if (generation !== listGeneration.current) return;
      setRows(page.items); setNextCursor(page.next_cursor); setError("");
    } catch (caught: any) { if (generation === listGeneration.current) setError(caught.message); }
    finally { if (generation === listGeneration.current) setLoading(false); }
  }, [installId, projectId, cursor]);
  useEffect(() => { setCursors([null]); setSelectedID(""); setRows([]); setDetail(null); setBuilder(null); }, [installId, projectId]);
  useEffect(() => {
    let stopped = false;
    setDetailError("");
    if (!selectedID) { setDetail(null); return; }
    request<Environment>(`/environments/${encodeURIComponent(selectedID)}`).then(value => {
      if (!stopped) setDetail(value);
    }).catch(caught => { if (!stopped) setDetailError(caught.message); });
    return () => { stopped = true; };
  }, [selectedID, revision, refresh, installId, projectId]);
  useEffect(() => {
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => { await load(); if (!stopped) timer = setTimeout(poll, 5000); };
    poll();
    return () => { stopped = true; ++listGeneration.current; clearTimeout(timer); };
  }, [load]);
  useEffect(() => {
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try { const next = await request<Catalog>("/catalog"); if (!stopped) setCatalog(next); }
      catch (caught: any) { if (!stopped) setError(caught.message); }
      if (!stopped) timer = setTimeout(poll, 60000);
    };
    poll();
    return () => { stopped = true; clearTimeout(timer); };
  }, [installId, projectId]);
  const act = async (id: string, action: string) => { setBusy(id + action); try { await request(`/environments/${id}/${action}`, { method: "POST" }); await load() } catch (caught: any) { setError(caught.message) } finally { setBusy("") } };
  const refreshAfterSave = () => { setRefresh(value => value + 1); load() };
  const selected = detail?.id === selectedID ? detail : null;
  return <div className="h-full overflow-auto bg-bg text-text"><div className="w-full p-5">
    <header className="mb-5 flex flex-col items-start gap-3 sm:flex-row sm:items-center sm:justify-between"><div><h1 className="text-xl font-semibold">Environments</h1><p className="text-sm text-text-dim">Apps, MCP servers, agents, websites, and protocol fixtures in isolated runtimes.</p></div><button onClick={() => setBuilder(true)} className="rounded-md bg-accent px-3 py-2 text-sm font-semibold text-bg hover:bg-accent-hover">New environment</button></header>
    {error && <div className="mb-4 flex items-center justify-between rounded-md border border-red/40 bg-red/10 px-3 py-2 text-xs text-red"><span>{error}</span><button onClick={() => setError("")} title="Dismiss">x</button></div>}
    <div className="overflow-hidden rounded-md border border-border">
      <div className="hidden gap-3 border-b border-border bg-surface px-4 py-2 text-[11px] font-semibold uppercase text-text-dim sm:flex"><span className="flex-1">Environment</span><span className="w-24">Status</span><span className="w-40 text-right">Actions</span></div>
      {rows.length === 0 ? <p className="p-10 text-center text-sm text-text-muted">{loading ? "Loading environments..." : "No environments on this page."}</p> : rows.map(row => {
        const running = row.active_run?.status === "running";
        const status = row.reconcile_status === "degraded" ? "degraded" : row.active_run?.status || (row.reconcile_status === "retrying" ? "retrying" : "stopped");
        const retryStop = row.desired_state === "stopped" && row.reconcile_status === "degraded";
        const transition = row.active_run?.status === "starting" || row.active_run?.status === "stopping";
        return <div key={row.id} className={`flex flex-col gap-3 border-b border-border px-4 py-3 last:border-0 sm:flex-row sm:items-center ${selectedID === row.id ? "bg-surface" : ""}`}>
          <button onClick={() => { if (selectedID !== row.id) { setDetail(null); setSelectedID(row.id); } }} className="min-w-0 flex-1 text-left"><span className="block truncate text-sm font-medium">{row.name}</span><span className="block truncate text-xs text-text-dim">{row.id}</span></button>
          <span className={`w-24 text-xs font-medium ${running ? "text-green" : status === "degraded" ? "text-red" : "text-text-dim"}`}>{status}</span>
          <div className="flex w-40 justify-start gap-1 sm:justify-end">{retryStop ? <button disabled={!!busy} onClick={() => act(row.id, "stop")} className="rounded border border-border px-3 py-1 text-xs">Retry stop</button> : running ? <><button onClick={() => act(row.id, "snapshot")} disabled={!!busy} className="rounded border border-border px-2 py-1 text-xs">Snapshot</button><button onClick={() => act(row.id, "stop")} disabled={!!busy} className="rounded border border-border px-2 py-1 text-xs">Stop</button></> : <button onClick={() => act(row.id, "start")} disabled={!!busy || (transition && status !== "degraded")} className="rounded bg-accent px-3 py-1 text-xs font-semibold text-bg">{status === "degraded" ? "Retry start" : transition ? "Please wait" : "Start"}</button>}</div>
        </div>;
      })}
    </div>
    <nav aria-label="Environment pages" className="my-3 flex items-center gap-3 text-xs">
      <button className="text-accent disabled:opacity-40" disabled={loading || cursors.length === 1} onClick={() => { setRows([]); setSelectedID(""); setCursors(values => values.slice(0,-1)); }}>Previous page</button>
      <span>Page {cursors.length}</span>
      <button className="text-accent disabled:opacity-40" disabled={loading || !nextCursor} onClick={() => { if (nextCursor) { setRows([]); setSelectedID(""); setCursors(values => [...values,nextCursor]); } }}>Next page</button>
    </nav>
    {detailError && <p role="alert" className="text-sm text-red">{detailError} <button className="underline" onClick={() => setRefresh(value => value + 1)}>Retry details</button></p>}
    {selected && <Detail key={`${projectId}:${installId}:${selected.id}:${selected.active_run?.id || "stopped"}`} environment={selected} catalog={catalog} onEdit={() => setBuilder(selected)} onRefresh={load} />}
  </div>{builder && <Builder initial={builder === true ? undefined : builder} catalog={catalog} onClose={() => setBuilder(null)} onSaved={refreshAfterSave} />}</div>;
}
