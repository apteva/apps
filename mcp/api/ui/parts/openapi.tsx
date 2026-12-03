import { useCallback, useEffect, useState } from "react";
import { parseJSON } from "../policy";
import type { TabProps } from "./types";
import { Button, CopyBox, DocIcon, EmptyState, Field, MethodBadge, Pill, Section, Segmented, errorText, grid, inputCls, monoInputCls } from "./ui";
import { gatewayQuery } from "./format";

type Mode = "off" | "generated" | "document";

export function OpenAPITab({ data, call, reload, notify, projectId, installId }: TabProps) {
  const { api, stages } = data;
  const s = parseJSON(api.openapi_json);
  const str = (v: unknown) => (typeof v === "string" ? v : "");
  const [mode, setMode] = useState<Mode>((["generated", "document"].includes(str(s.mode)) ? s.mode : "off") as Mode);
  const [visibility, setVisibility] = useState(str(s.visibility) || "public");
  const [path, setPath] = useState(str(s.path) || "/openapi.json");
  const [basePath, setBasePath] = useState(str(s.base_path));
  const [title, setTitle] = useState(str(s.title));
  const [version, setVersion] = useState(str(s.version));
  const [description, setDescription] = useState(str(s.description));
  const [doc, setDoc] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const storedMode = str(s.mode) || "off";

  const save = async () => {
    setBusy(true); setErr("");
    try {
      const settings = mode === "off" ? { mode: "off" } : {
        mode, visibility, path: path.trim() || "/openapi.json",
        ...(basePath.trim() ? { base_path: basePath.trim() } : {}),
        ...(title.trim() ? { title: title.trim() } : {}),
        ...(version.trim() ? { version: version.trim() } : {}),
        ...(description.trim() ? { description: description.trim() } : {}),
      };
      const args: Record<string, unknown> = { id: api.id, openapi: settings };
      if (mode === "document" && doc.trim()) args.openapi_document = doc.trim();
      await call("api_update", args);
      setDoc("");
      await reload();
      notify(mode === "off" ? "OpenAPI spec turned off" : "OpenAPI settings saved. Freeze and promote to publish them on stages.");
    } catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
  };

  return (
    <div style={grid("minmax(0, 2fr) minmax(0, 3fr)", 16)}>
      <div className="space-y-4">
        <Section title="Spec settings" description="Saved on the live API and copied into each configuration">
          <div className="space-y-4">
            <Field label="Source">
              <Segmented<Mode> value={mode} onChange={setMode} options={[{ value: "off", label: "Off" }, { value: "generated", label: "From routes" }, { value: "document", label: "Uploaded" }]} />
            </Field>
            {mode === "off" ? (
              <p className="text-sm text-text-dim">No spec is served. The spec path is routed like any other path.</p>
            ) : <>
              <div style={grid("repeat(2, minmax(0, 1fr))")}>
                <Field label="Who can read it">
                  <select className={inputCls} value={visibility} onChange={(e) => setVisibility(e.target.value)}>
                    <option value="public">Anyone</option>
                    <option value="authenticated">Callers with a key or session</option>
                  </select>
                </Field>
                <Field label="Served at"><input className={monoInputCls} value={path} onChange={(e) => setPath(e.target.value)} placeholder="/openapi.json" /></Field>
                <Field label="Title" hint="Defaults to the API name"><input className={inputCls} value={title} onChange={(e) => setTitle(e.target.value)} placeholder={api.name} /></Field>
                <Field label="Version" hint="Defaults to the configuration version"><input className={inputCls} value={version} onChange={(e) => setVersion(e.target.value)} placeholder="1.0" /></Field>
              </div>
              <Field label="Base path" hint="Appended to the server URL; routes outside it are left out."><input className={monoInputCls} value={basePath} onChange={(e) => setBasePath(e.target.value)} placeholder="/v1" /></Field>
              <Field label="Description"><textarea className={inputCls} rows={3} value={description} onChange={(e) => setDescription(e.target.value)} /></Field>
              {mode === "document" && (
                <Field label="OpenAPI 3.1 document" hint={storedMode === "document" ? "Leave empty to keep the stored document. Your info, security and scopes are kept; the gateway fills only what is missing." : "JSON, up to 2 MiB."}>
                  <div className="space-y-2">
                    <textarea className={monoInputCls} rows={10} value={doc} onChange={(e) => setDoc(e.target.value)} placeholder='{"openapi": "3.1.0", "info": {...}, "paths": {...}}' />
                    <label className="inline-flex items-center gap-2 text-xs text-accent cursor-pointer hover:underline">
                      <input type="file" accept=".json,application/json" className="hidden" onChange={async (e) => { const f = e.target.files?.[0]; if (f) setDoc(await f.text()); e.target.value = ""; }} />
                      Load from file
                    </label>
                  </div>
                </Field>
              )}
            </>}
            {err && <div className="text-sm text-red">{err}</div>}
            <div className="flex justify-end"><Button tone="primary" disabled={busy || (mode === "document" && storedMode !== "document" && !doc.trim())} onClick={save}>{busy ? "Saving…" : "Save"}</Button></div>
          </div>
        </Section>
      </div>
      <Preview {...{ data, call, projectId, installId }} stages={stages} enabled={storedMode !== "off"} />
    </div>
  );
}

interface Rendered { enabled: boolean; url?: string; warnings?: string[]; document?: Record<string, unknown>; configuration_id?: number }

function Preview({ data, call, stages, enabled, projectId, installId }: Pick<TabProps, "data" | "call" | "projectId" | "installId"> & { stages: TabProps["data"]["stages"]; enabled: boolean }) {
  const [source, setSource] = useState("live");
  const [out, setOut] = useState<Rendered | null>(null);
  const [err, setErr] = useState("");
  const [raw, setRaw] = useState(false);

  const load = useCallback(async () => {
    setErr("");
    try {
      const args: Record<string, unknown> = { api_id: data.api.id };
      if (source !== "live") args.stage_id = Number(source);
      setOut(await call("api_openapi_get", args));
    } catch (e) { setErr(errorText(e)); setOut(null); }
  }, [call, data.api.id, source, data.api.openapi_json, data.api.updated_at]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { load(); }, [load]);

  const doc = out?.document;
  const paths = (doc?.paths as Record<string, Record<string, Record<string, unknown>>>) || {};
  const ops: { method: string; path: string; summary: string; deprecated: boolean }[] = [];
  for (const [p, item] of Object.entries(paths)) {
    for (const [m, op] of Object.entries(item || {})) {
      if (!["get", "put", "post", "delete", "patch", "head", "options", "trace"].includes(m)) continue;
      ops.push({ method: m.toUpperCase(), path: p, summary: typeof op?.summary === "string" ? op.summary : "", deprecated: op?.deprecated === true });
    }
  }
  ops.sort((a, b) => a.path.localeCompare(b.path) || a.method.localeCompare(b.method));
  const fullUrl = out?.url ? (out.url.startsWith("/") ? window.location.origin + out.url + gatewayQuery(data.api, projectId, installId) : out.url) : "";
  const download = () => {
    const blob = new Blob([JSON.stringify(doc, null, 2)], { type: "application/json" });
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = `${data.api.slug}${source === "live" ? "" : "-" + (stages.find((s) => String(s.id) === source)?.name || "stage")}.openapi.json`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  };

  return (
    <Section title="Preview" description="What callers download"
      actions={<>
        <select className={inputCls} style={{ width: 180 }} value={source} onChange={(e) => setSource(e.target.value)}>
          <option value="live">Live API</option>
          {stages.map((s) => <option key={s.id} value={s.id}>Stage {s.name}</option>)}
        </select>
        {doc && <Button small onClick={download}>Download</Button>}
      </>}>
      {err ? <div className="text-sm text-red">{err}</div> : !out ? <div className="text-sm text-text-dim">Rendering…</div> : !out.enabled ? (
        <EmptyState icon={<DocIcon />} title={enabled && source !== "live" ? "Not published on this stage yet" : "Spec is off"} hint={enabled && source !== "live" ? "Freeze the live API and promote this stage to publish the spec." : "Choose From routes or Uploaded to publish an OpenAPI 3.1 document."} />
      ) : (
        <div className="space-y-4">
          {fullUrl && <CopyBox label="Spec URL" value={fullUrl} />}
          {(out.warnings || []).length > 0 && (
            <div className="border border-yellow/30 bg-yellow/10 rounded px-3 py-2 space-y-1">
              <div className="text-xs font-medium text-yellow">{out.warnings!.length} warning{out.warnings!.length > 1 ? "s" : ""}</div>
              {out.warnings!.map((w) => <div key={w} className="text-xs text-text-muted font-mono">{w}</div>)}
            </div>
          )}
          <div className="flex items-center gap-2 text-sm">
            <span className="text-text font-medium">{String((doc?.info as Record<string, unknown>)?.title || "")}</span>
            <Pill>{String((doc?.info as Record<string, unknown>)?.version || "")}</Pill>
            <span className="text-xs text-text-dim">{ops.length} operation{ops.length === 1 ? "" : "s"}</span>
            <button type="button" className="ml-auto text-xs text-accent hover:underline" onClick={() => setRaw((r) => !r)}>{raw ? "Show operations" : "Show JSON"}</button>
          </div>
          {raw ? (
            <pre className="text-xs font-mono bg-bg-input border border-border rounded p-3 overflow-auto text-text" style={{ maxHeight: 520 }}>{JSON.stringify(doc, null, 2)}</pre>
          ) : (
            <div className="border border-border rounded divide-y divide-border">
              {ops.map((o) => (
                <div key={o.method + o.path} className="px-3 py-2 flex items-center gap-3 text-sm">
                  <MethodBadge method={o.method} />
                  <span className={"font-mono truncate " + (o.deprecated ? "text-text-dim line-through" : "text-text")}>{o.path}</span>
                  <span className="text-xs text-text-dim truncate flex-1 min-w-0">{o.summary}</span>
                </div>
              ))}
              {ops.length === 0 && <div className="px-3 py-4 text-sm text-text-dim">No operations</div>}
            </div>
          )}
        </div>
      )}
    </Section>
  );
}
