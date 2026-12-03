import { useEffect, useState } from "react";
import { corsCredentialsFrom, corsEnabledFrom, corsOriginsFrom, parseJSON, updatedAuth, updatedCORS } from "../policy";
import type { TabProps } from "./types";
import { Button, Confirm, Field, KeyValue, ListEditor, Pill, Section, Toggle, errorText, grid, inputCls, monoInputCls } from "./ui";
import { AuthEditor } from "./auth";
import { useCatalog } from "./catalog";
import { authKind } from "./format";

export function SettingsTab({ data, call, reload, notify, projectId, onDeleted }: TabProps & { onDeleted(): Promise<void> }) {
  const api = data.api;
  const [name, setName] = useState(api.name);
  const [description, setDescription] = useState(api.description || "");
  const [status, setStatus] = useState(api.status || "active");
  const [hostname, setHostname] = useState(api.hostname || "");
  const [dnsMode, setDNSMode] = useState(api.dns_mode || "manual");
  const [allowHTTP, setAllowHTTP] = useState(!!api.allow_http);
  const [authK, setAuthK] = useState(authKind(api.auth_json) || "public");
  const [authV, setAuthV] = useState<Record<string, unknown>>(parseJSON(api.auth_json));
  const [corsOn, setCorsOn] = useState(corsEnabledFrom(api.cors_json));
  const [origins, setOrigins] = useState<string[]>(corsOriginsFrom(api.cors_json));
  const [credentials, setCredentials] = useState(corsCredentialsFrom(api.cors_json));
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [deleting, setDeleting] = useState(false);
  const catalog = useCatalog(projectId);

  useEffect(() => {
    setName(api.name); setDescription(api.description || ""); setStatus(api.status || "active");
    setHostname(api.hostname || ""); setDNSMode(api.dns_mode || "manual"); setAllowHTTP(!!api.allow_http);
    setAuthK(authKind(api.auth_json) || "public"); setAuthV(parseJSON(api.auth_json));
    setCorsOn(corsEnabledFrom(api.cors_json)); setOrigins(corsOriginsFrom(api.cors_json)); setCredentials(corsCredentialsFrom(api.cors_json));
  }, [api.id, api.updated_at]); // eslint-disable-line react-hooks/exhaustive-deps

  const save = async () => {
    setBusy(true); setErr("");
    try {
      await call("api_update", {
        id: api.id, name: name.trim(), description, status, hostname: hostname.trim(), dns_mode: dnsMode, allow_http: allowHTTP,
        auth: updatedAuth(authK, authV),
        cors: updatedCORS(api.cors_json, corsOn, origins.join("\n"), credentials),
      });
      await reload();
      notify("Settings saved");
    } catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
  };

  return (
    <div className="space-y-4">
      <div style={grid("repeat(auto-fit, minmax(420px, 1fr))", 16)}>
      <div className="space-y-4">
      <Section title="General">
        <div className="space-y-4">
          <div style={grid("minmax(0, 2fr) minmax(0, 1fr)")}>
            <Field label="Name"><input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} /></Field>
            <Field label="Status" hint="A disabled API refuses every request.">
              <select className={inputCls} value={status} onChange={(e) => setStatus(e.target.value)}>
                <option value="active">Active</option>
                <option value="disabled">Disabled</option>
              </select>
            </Field>
          </div>
          <Field label="Description"><textarea className={inputCls} rows={2} value={description} onChange={(e) => setDescription(e.target.value)} /></Field>
          <KeyValue rows={[["Slug", <span className="font-mono">{api.slug}</span>], ["Gateway path", <span className="font-mono">/api/apps/api/gw/{api.slug}</span>]]} />
        </div>
      </Section>

      <Section title="Address" description="The live API's own hostname. Stages have their own hostnames in Stages.">
        <div className="space-y-4">
          <div style={grid("minmax(0, 2fr) minmax(0, 1fr)")}>
            <Field label="Hostname" hint="Optional"><input className={monoInputCls} value={hostname} onChange={(e) => setHostname(e.target.value)} placeholder="api.example.com" /></Field>
            <Field label="DNS">
              <select className={inputCls} value={dnsMode} onChange={(e) => setDNSMode(e.target.value)}>
                <option value="domains">Managed by Domains app</option>
                <option value="manual">I manage DNS</option>
                <option value="skipped">No DNS</option>
              </select>
            </Field>
          </div>
          {api.hostname && (
            <div className="flex items-center gap-2 text-xs">
              <span className="text-text-dim">Status</span>
              <Pill tone={api.dns_status === "ok" || api.dns_status === "ready" ? "ok" : "muted"}>DNS {api.dns_status || "unknown"}</Pill>
              <Pill tone={api.ingress_status === "ok" || api.ingress_status === "ready" ? "ok" : "muted"}>TLS {api.ingress_status || "unknown"}</Pill>
            </div>
          )}
          <Toggle checked={allowHTTP} onChange={setAllowHTTP} label="Also serve plain HTTP" hint="Only for local testing. Keys sent over HTTP can be read in transit." />
        </div>
      </Section>

      </div>
      <div className="space-y-4">
      <Section title="Default access" description="Used by routes that don't set their own. Each route can override it.">
        <AuthEditor kind={authK} value={authV} onKind={setAuthK} onChange={setAuthV} catalog={catalog} />
      </Section>

      <Section title="Browser access (CORS)" description="Lets web pages on other domains call this API.">
        <div className="space-y-4">
          <Toggle checked={corsOn} onChange={setCorsOn} label="Allow calls from browsers on other origins" />
          {corsOn && <>
            <Field label="Allowed origins" hint="Scheme and host, such as https://app.example.com. Press Enter to add.">
              <ListEditor values={origins} onChange={setOrigins} placeholder="https://app.example.com" />
            </Field>
            <Toggle checked={credentials} onChange={setCredentials} label="Allow cookies and credentials" hint="Browsers send cookies and Authorization headers. Needs explicit origins." />
          </>}
        </div>
      </Section>
      </div>
      </div>

      <div className="flex items-center justify-end gap-3">
        {err && <span className="text-sm text-red mr-auto">{err}</span>}
        <Button tone="primary" disabled={busy || (corsOn && origins.length === 0)} onClick={save}>{busy ? "Saving…" : "Save settings"}</Button>
      </div>

      <section className="border border-red/30 rounded">
        <div className="px-4 py-3 flex items-center gap-3">
          <div className="flex-1">
            <div className="text-sm font-semibold text-text">Delete this API</div>
            <div className="text-xs text-text-dim">Removes its routes, keys, templates, usage plans, configurations, stages and logs. Callers get 404 right away.</div>
          </div>
          <Button tone="danger" onClick={() => setDeleting(true)}>Delete API</Button>
        </div>
      </section>

      {deleting && (
        <Confirm title="Delete API" danger confirmLabel="Delete API" typeToConfirm={api.slug} onClose={() => setDeleting(false)}
          message={<>This permanently deletes <span className="text-text">{api.name || api.slug}</span> and everything in it. It can't be undone.</>}
          onConfirm={async () => {
            try { await call("api_delete", { id: api.id }); notify("API deleted"); await onDeleted(); }
            catch (e) { notify(errorText(e), "error"); }
          }} />
      )}
    </div>
  );
}
