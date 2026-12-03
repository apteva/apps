import { useMemo, useState } from "react";
import type { ReactNode } from "react";
import { parseJSON, updatedAuth } from "../policy";
import type { APIRoute, TabProps } from "./types";
import { AppIcon, BoltIcon, Button, Picker, Confirm, Drawer, EmptyState, Field, FormBlock, GlobeIcon, MethodBadge, Pill, PlusIcon, RouteIcon, SearchIcon, SignalIcon, TicketIcon, Toggle, errorText, grid, inputCls, monoInputCls } from "./ui";
import { AuthEditor } from "./auth";
import { useCatalog } from "./catalog";
import { TARGET_LABELS, authKind, authLabel, eventTopics, isWebSocket, requiredScopes, splitList, targetText } from "./format";

const TARGET_ICONS: Record<string, ReactNode> = { function: <BoltIcon />, app: <AppIcon />, http: <GlobeIcon />, app_events: <SignalIcon />, ws_ticket: <TicketIcon /> };
const TARGET_CARDS: { kind: string; icon: ReactNode; title: string; detail: string }[] = [
  { kind: "function", icon: <BoltIcon size={18} />, title: "Function", detail: "Run one of your Functions" },
  { kind: "app", icon: <AppIcon size={18} />, title: "App", detail: "Forward to an installed app" },
  { kind: "http", icon: <GlobeIcon size={18} />, title: "HTTP origin", detail: "Proxy to an external URL" },
  { kind: "app_events", icon: <SignalIcon size={18} />, title: "Live events", detail: "Stream an app's events" },
  { kind: "ws_ticket", icon: <TicketIcon size={18} />, title: "WebSocket tickets", detail: "Issue browser tickets" },
];

export function RoutesTab({ data, call, reload, notify, gatewayBase, projectId }: TabProps) {
  const [q, setQ] = useState("");
  const [editing, setEditing] = useState<APIRoute | "new" | null>(null);
  const [deleting, setDeleting] = useState<APIRoute | null>(null);
  const routes = data.routes;

  const groups = useMemo(() => {
    const shown = routes.filter((r) => !q || `${r.method} ${r.path_pattern} ${r.target_kind} ${r.target_ref}`.toLowerCase().includes(q.toLowerCase()));
    const by = new Map<string, APIRoute[]>();
    for (const r of shown) {
      const seg = r.path_pattern.split("/").filter(Boolean)[0] || "";
      const key = seg.startsWith(":") || seg === "*" ? "" : seg;
      by.set(key, [...(by.get(key) || []), r]);
    }
    return Array.from(by.entries()).sort(([a], [b]) => a.localeCompare(b)).map(([k, rs]) => [k, rs.sort((a, b) => a.path_pattern.localeCompare(b.path_pattern) || a.method.localeCompare(b.method))] as const);
  }, [routes, q]);

  const toggle = async (r: APIRoute) => {
    try {
      await call("api_route_add", { ...routeArgs(r), enabled: !r.enabled });
      await reload();
      notify(r.enabled ? "Route disabled" : "Route enabled");
    } catch (e) { notify(errorText(e), "error"); }
  };

  return (
    <div className="space-y-4">
      <div className="flex items-center gap-2">
        <div className="relative flex-1" style={{ maxWidth: 420 }}>
          <span className="absolute text-text-dim" style={{ left: 10, top: 9 }}><SearchIcon /></span>
          <input className={inputCls} style={{ paddingLeft: 30 }} placeholder="Search path, method or target" value={q} onChange={(e) => setQ(e.target.value)} />
        </div>
        <span className="text-xs text-text-dim font-mono truncate flex-1 min-w-0" title={gatewayBase}>{gatewayBase}</span>
        <Button tone="primary" onClick={() => setEditing("new")}><PlusIcon />Add route</Button>
      </div>

      {routes.length === 0 ? (
        <div className="border border-border rounded bg-bg-card">
          <EmptyState icon={<RouteIcon />} title="Add your first route" hint="A route maps a method and path to a Function, an installed app, an HTTP service, or live app events."
            action={<Button tone="primary" onClick={() => setEditing("new")}><PlusIcon />Add route</Button>} />
        </div>
      ) : (
        <div className="border border-border rounded bg-bg-card overflow-hidden">
          <div className="px-4 py-2 border-b border-border text-xs text-text-dim" style={grid("70px minmax(0, 2fr) minmax(0, 2fr) minmax(0, 1.5fr) 150px", 12)}>
            <span>Method</span><span>Path</span><span>Target</span><span>Access</span><span />
          </div>
          {groups.map(([group, rs]) => (
            <div key={group}>
              {groups.length > 1 && <div className="px-4 py-1 text-xs text-text-dim bg-bg font-mono border-b border-border">/{group}</div>}
              {rs.map((r) => {
                const scopes = requiredScopes(r.auth_json || "") ;
                return (
                  <div key={r.id} className={"px-4 py-2 border-b border-border text-sm items-center hover:bg-bg-hover cursor-pointer " + (r.enabled ? "" : "opacity-50")}
                    style={grid("70px minmax(0, 2fr) minmax(0, 2fr) minmax(0, 1.5fr) 150px", 12)} onClick={() => setEditing(r)}>
                    <MethodBadge method={r.method} />
                    <div className="min-w-0">
                      <div className="font-mono truncate text-text">{r.path_pattern}</div>
                      <div className="flex gap-1 mt-1 flex-wrap">
                        {isWebSocket(r) && <Pill tone="info">WebSocket</Pill>}
                        {eventTopics(r).length > 0 && <Pill tone="info">{eventTopics(r).length} event topic{eventTopics(r).length > 1 ? "s" : ""}</Pill>}
                        {!r.enabled && <Pill>disabled</Pill>}
                        {r.timeout_ms && r.timeout_ms !== 30000 ? <Pill>{r.timeout_ms / 1000}s timeout</Pill> : null}
                      </div>
                    </div>
                    <div className="min-w-0 flex items-center gap-2 text-text-muted">
                      <span className="text-text-dim flex-shrink-0">{TARGET_ICONS[r.target_kind]}</span>
                      <span className="min-w-0">
                        <span className="block text-xs text-text-dim">{TARGET_LABELS[r.target_kind] || r.target_kind}</span>
                        <span className="block truncate font-mono text-xs text-text">{targetText(r)}</span>
                      </span>
                    </div>
                    <div className="min-w-0 flex flex-wrap gap-1 items-center">
                      <span className="text-xs text-text-muted">{authKind(r.auth_json) ? authLabel(r.auth_json) : "API default"}</span>
                      {scopes.map((s) => <Pill key={s} tone="accent">{s}</Pill>)}
                    </div>
                    <div className="flex justify-end gap-1" onClick={(e) => e.stopPropagation()}>
                      <Button tone="ghost" small onClick={() => toggle(r)}>{r.enabled ? "Disable" : "Enable"}</Button>
                      <Button tone="ghost" small className="hover:text-red" onClick={() => setDeleting(r)}>Delete</Button>
                    </div>
                  </div>
                );
              })}
            </div>
          ))}
          {groups.length === 0 && <div className="px-4 py-6 text-sm text-text-dim">No routes match “{q}”.</div>}
        </div>
      )}

      {editing && <RouteDrawer route={editing === "new" ? null : editing} {...{ data, call, reload, notify, projectId }} onClose={() => setEditing(null)} />}
      {deleting && (
        <Confirm title="Delete route" danger confirmLabel="Delete route" onClose={() => setDeleting(null)}
          message={<>Delete <span className="font-mono text-text">{deleting.method} {deleting.path_pattern}</span>? Callers get 404 right away on the live API. Stages keep serving their frozen configuration.</>}
          onConfirm={async () => {
            try { await call("api_route_delete", { id: deleting.id }); await reload(); notify("Route deleted"); }
            catch (e) { notify(errorText(e), "error"); }
          }} />
      )}
    </div>
  );
}

/** Arguments that recreate a route exactly as stored (for toggles). */
function routeArgs(r: APIRoute): Record<string, unknown> {
  const ws = parseJSON(r.websocket_json);
  return {
    api_id: r.api_id, method: r.method, path_pattern: r.path_pattern,
    target_kind: r.target_kind, target_ref: r.target_ref, target_path: r.target_path || "",
    ...(r.target_stage ? { stage: r.target_stage } : {}),
    auth: parseJSON(r.auth_json), cors: parseJSON(r.cors_json), events: parseJSON(r.events_json),
    ...(ws.enabled === true ? { websocket: ws } : {}),
    openapi: parseJSON(r.openapi_json),
    timeout_ms: r.timeout_ms || 30000, priority: r.priority, enabled: r.enabled,
  };
}

const METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE", "ANY"];

function RouteDrawer({ route, data, call, reload, notify, projectId, onClose }: Pick<TabProps, "data" | "call" | "reload" | "notify" | "projectId"> & { route: APIRoute | null; onClose(): void }) {
  const ev = parseJSON(route?.events_json);
  const ws = parseJSON(route?.websocket_json);
  const doc = parseJSON(route?.openapi_json);
  const matchEntry = Object.entries((ev.match as Record<string, unknown>) || {})[0];
  const [method, setMethod] = useState(route?.method || "GET");
  const [path, setPath] = useState(route?.path_pattern || "/");
  const [kind, setKind] = useState(route?.target_kind || "function");
  const [ref, setRef] = useState(route?.target_ref || "");
  const [targetPath, setTargetPath] = useState(route?.target_path || "");
  const [fnStage, setFnStage] = useState(route?.target_stage || "");
  const [authK, setAuthK] = useState(authKind(route?.auth_json) || "default");
  const [authV, setAuthV] = useState<Record<string, unknown>>(parseJSON(route?.auth_json));
  const [websocket, setWebsocket] = useState(ws.enabled === true);
  const [topics, setTopics] = useState(Array.isArray(ev.topics) ? (ev.topics as string[]).join(", ") : "");
  const [matchPath, setMatchPath] = useState(matchEntry ? matchEntry[0] : "");
  const [matchValue, setMatchValue] = useState(() => {
    if (!matchEntry) return "";
    const v = matchEntry[1] as unknown;
    if (v && typeof v === "object" && Array.isArray((v as { in?: unknown[] }).in)) return ((v as { in: string[] }).in).join(", ");
    return String(v ?? "");
  });
  const [resource, setResource] = useState(String(((ev.output as Record<string, unknown>) || {}).resource || ""));
  const [coalesce, setCoalesce] = useState(String(ev.coalesce_ms ?? 200));
  const [timeout, setTimeoutMs] = useState(String(route?.timeout_ms || 30000));
  const [enabled, setEnabled] = useState(route ? route.enabled : true);
  const [summary, setSummary] = useState(String(doc.summary || ""));
  const [description, setDescription] = useState(String(doc.description || ""));
  const [tags, setTags] = useState(Array.isArray(doc.tags) ? (doc.tags as string[]).join(", ") : "");
  const [reqSchema, setReqSchema] = useState(doc.request_schema ? JSON.stringify(doc.request_schema, null, 2) : "");
  const [resSchema, setResSchema] = useState(doc.response_schema ? JSON.stringify(doc.response_schema, null, 2) : "");
  const [deprecated, setDeprecated] = useState(doc.deprecated === true);
  const [advanced, setAdvanced] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  const catalog = useCatalog(projectId);
  const fn = kind === "function" ? catalog.functions.find((f) => f.name === ref.trim() || String(f.id) === ref.trim()) : undefined;
  const methodLocked = kind === "app_events" || websocket;
  const effectiveMethod = kind === "app_events" || websocket ? "GET" : kind === "ws_ticket" ? "POST" : method;

  const save = async () => {
    setBusy(true); setErr("");
    try {
      const parseSchema = (s: string, name: string) => { if (!s.trim()) return undefined; try { return JSON.parse(s); } catch { throw new Error(`${name} is not valid JSON`); } };
      const values = splitList(matchValue);
      const openapi: Record<string, unknown> = {
        ...(summary.trim() ? { summary: summary.trim() } : {}),
        ...(description.trim() ? { description: description.trim() } : {}),
        ...(tags.trim() ? { tags: splitList(tags) } : {}),
        ...(deprecated ? { deprecated: true } : {}),
        ...(doc.operation_id ? { operation_id: doc.operation_id } : {}),
      };
      const rq = parseSchema(reqSchema, "Request schema"); if (rq !== undefined) openapi.request_schema = rq;
      const rs = parseSchema(resSchema, "Response schema"); if (rs !== undefined) openapi.response_schema = rs;
      const args: Record<string, unknown> = {
        api_id: data.api.id, method: effectiveMethod, path_pattern: path.trim(),
        target_kind: kind, target_ref: kind === "ws_ticket" ? "gateway" : ref.trim(),
        target_path: kind === "app_events" || kind === "ws_ticket" ? "" : targetPath.trim(),
        ...(kind === "function" && fnStage.trim() ? { stage: fnStage.trim() } : {}),
        auth: updatedAuth(authK, authV),
        cors: parseJSON(route?.cors_json),
        events: kind === "app_events" ? {
          topics: splitList(topics),
          match: matchPath.trim() ? { [matchPath.trim()]: values.length > 1 ? { in: values } : values[0] || "" } : {},
          output: { type: "invalidate", resource: resource.trim() },
          coalesce_ms: Number(coalesce) || 0,
        } : {},
        ...(kind === "app" && websocket ? { websocket: ws.enabled === true ? ws : true } : {}),
        openapi,
        timeout_ms: Number(timeout) || 30000,
        enabled,
        ...(route ? { priority: route.priority } : {}),
      };
      await call("api_route_add", args);
      // Method and path identify a route: renaming adds the new one first.
      if (route && (route.method !== effectiveMethod || route.path_pattern !== path.trim())) {
        await call("api_route_delete", { id: route.id });
      }
      await reload();
      notify(route ? "Route saved" : "Route added");
      onClose();
    } catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
  };

  const refPlaceholder = { function: "function-name", app: "app-name", http: "https://origin.example.com", app_events: "tables", ws_ticket: "gateway" }[kind] || "";
  const refLabel = { function: "Function", app: "App", http: "Origin URL", app_events: "Source app", ws_ticket: "" }[kind] || "Target";

  return (
    <Drawer title={route ? "Edit route" : "Add route"} subtitle={route ? <span className="font-mono">{route.method} {route.path_pattern}</span> : "Changes apply to the live API right away. Stages change only when you promote."}
      onClose={onClose} width={720}
      footer={<>
        {err && <span className="text-sm text-red mr-auto">{err}</span>}
        <Button onClick={onClose}>Cancel</Button>
        <Button tone="primary" disabled={busy || !path.trim() || (kind !== "ws_ticket" && !ref.trim())} onClick={save}>{busy ? "Saving…" : route ? "Save route" : "Add route"}</Button>
      </>}>
      <FormBlock title="Request" description="Use :name for a path parameter and * for the rest of the path.">
        <div style={grid("130px minmax(0, 1fr)")}>
          <Field label="Method">
            <select className={inputCls} value={effectiveMethod} disabled={methodLocked || kind === "ws_ticket"} onChange={(e) => setMethod(e.target.value)}>
              {METHODS.map((m) => <option key={m}>{m}</option>)}
            </select>
          </Field>
          <Field label="Path"><input className={monoInputCls} value={path} onChange={(e) => setPath(e.target.value)} placeholder="/orders/:id" /></Field>
        </div>
      </FormBlock>

      <FormBlock title="Destination">
        <div style={grid("repeat(auto-fill, minmax(190px, 1fr))", 8)}>
          {TARGET_CARDS.map((c) => {
            const on = kind === c.kind;
            return (
              <button key={c.kind} type="button" onClick={() => { if (kind !== c.kind) setRef(""); setKind(c.kind); if (c.kind !== "app") setWebsocket(false); }}
                className={"flex items-center gap-3 px-3 py-3 rounded border text-left " + (on ? "border-accent bg-accent/10" : "border-border bg-bg-card hover:bg-bg-hover")}>
                <span className={"flex-shrink-0 inline-flex items-center justify-center rounded bg-bg-input " + (on ? "text-accent" : "text-text-muted")} style={{ width: 32, height: 32 }}>{c.icon}</span>
                <span className="min-w-0">
                  <span className={"block text-sm font-medium " + (on ? "text-text" : "text-text-muted")}>{c.title}</span>
                  <span className="block text-xs text-text-dim">{c.detail}</span>
                </span>
              </button>
            );
          })}
        </div>
        {kind !== "ws_ticket" && (
          <div style={grid(kind === "function" ? "minmax(0, 1.4fr) minmax(0, 1fr) 140px" : kind === "app_events" ? "minmax(0, 1fr)" : "minmax(0, 1fr) minmax(0, 1fr)")}>
            <Field label={refLabel} hint={kind === "function" && fn ? `#${fn.id} · ${fn.runtime || "function"}${fn.status && fn.status !== "active" ? ` · ${fn.status}` : ""}` : undefined}>
              {kind === "function" ? (
                <Picker value={ref} onChange={setRef} placeholder="Choose a Function" loading={catalog.loading} mono emptyText="No Functions in this project"
                  options={catalog.functions.map((f) => ({ value: f.name, label: f.name, detail: `#${f.id}${f.status && f.status !== "active" ? ` · ${f.status}` : ""}` }))} />
              ) : kind === "app" || kind === "app_events" ? (
                <Picker value={ref} onChange={setRef} placeholder="Choose an app" loading={catalog.loading} mono
                  options={catalog.apps.map((a) => ({ value: a.name, label: a.name, detail: a.display_name }))} />
              ) : (
                <input className={monoInputCls} value={ref} onChange={(e) => setRef(e.target.value)} placeholder={refPlaceholder} />
              )}
            </Field>
            {kind !== "app_events" && <Field label="Upstream path" hint="Optional. Defaults to the request path."><input className={monoInputCls} value={targetPath} onChange={(e) => setTargetPath(e.target.value)} placeholder="/v1/orders" /></Field>}
            {kind === "function" && <Field label="Function stage" hint="Optional"><input className={monoInputCls} value={fnStage} onChange={(e) => setFnStage(e.target.value)} placeholder="prod" /></Field>}
          </div>
        )}
        {kind === "ws_ticket" && <div className="text-xs text-text-dim">Callers POST here with their key and get a one-time ticket, valid 60 seconds, for opening a WebSocket from a browser.</div>}
        {kind === "app" && <Toggle checked={websocket} onChange={(v) => { setWebsocket(v); if (v) setMethod("GET"); }} label="Accept WebSocket connections" hint="Authenticated routes only. Browsers connect with a ticket from a WebSocket tickets route." />}
        {kind === "app_events" && (
          <div className="border border-border rounded p-3 space-y-3 bg-bg-card">
            <Field label="Topics" hint="Comma separated"><input className={monoInputCls} value={topics} onChange={(e) => setTopics(e.target.value)} placeholder="row.inserted, row.updated" /></Field>
            <div style={grid("repeat(2, minmax(0, 1fr))")}>
              <Field label="Only when field"><input className={monoInputCls} value={matchPath} onChange={(e) => setMatchPath(e.target.value)} placeholder="data.table" /></Field>
              <Field label="Equals one of"><input className={monoInputCls} value={matchValue} disabled={!matchPath.trim()} onChange={(e) => setMatchValue(e.target.value)} placeholder="calls, leads" /></Field>
              <Field label="Public resource" hint="Use $data.field to pass only that value."><input className={monoInputCls} value={resource} onChange={(e) => setResource(e.target.value)} placeholder="$data.table" /></Field>
              <Field label="Coalesce (ms)"><input className={inputCls} type="number" min={0} max={5000} value={coalesce} onChange={(e) => setCoalesce(e.target.value)} /></Field>
            </div>
          </div>
        )}
      </FormBlock>

      <FormBlock title="Access">
        <AuthEditor kind={authK} value={authV} onKind={setAuthK} onChange={setAuthV} allowDefault allowPublic={kind !== "app_events"} catalog={catalog} suggestFunction={fn?.id} />
      </FormBlock>

      <FormBlock title="Documentation" description="Shown in the OpenAPI spec when it is built from routes.">
        <Field label="Summary"><input className={inputCls} value={summary} onChange={(e) => setSummary(e.target.value)} placeholder="Read an order" /></Field>
        <div style={grid("minmax(0, 1fr) 160px")}>
          <Field label="Tags" hint="Comma separated"><input className={inputCls} value={tags} onChange={(e) => setTags(e.target.value)} placeholder="orders" /></Field>
          <div className="flex items-end pb-2"><Toggle checked={deprecated} onChange={setDeprecated} label="Deprecated" /></div>
        </div>
      </FormBlock>

      <div>
        <button type="button" className="text-sm text-accent hover:underline" onClick={() => setAdvanced((a) => !a)}>{advanced ? "Hide advanced" : "Show advanced"}</button>
      </div>
      {advanced && (
        <FormBlock title="Advanced">
          <div style={grid("repeat(2, minmax(0, 1fr))")}>
            <Field label="Timeout (ms)" hint="1 to 300000"><input className={inputCls} type="number" value={timeout} onChange={(e) => setTimeoutMs(e.target.value)} /></Field>
            <div className="flex items-end pb-2"><Toggle checked={enabled} onChange={setEnabled} label="Enabled" /></div>
          </div>
          <Field label="Description"><textarea className={inputCls} rows={3} value={description} onChange={(e) => setDescription(e.target.value)} /></Field>
          <Field label="Request body schema" hint="JSON Schema"><textarea className={monoInputCls} rows={5} value={reqSchema} onChange={(e) => setReqSchema(e.target.value)} placeholder='{"type": "object"}' /></Field>
          <Field label="Response schema" hint="JSON Schema"><textarea className={monoInputCls} rows={5} value={resSchema} onChange={(e) => setResSchema(e.target.value)} placeholder='{"type": "object"}' /></Field>
        </FormBlock>
      )}
    </Drawer>
  );
}
