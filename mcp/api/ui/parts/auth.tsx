import { authAlternativeMethods } from "../policy";
import { AUTH_LABELS } from "./format";
import { Field, MultiPicker, Picker, inputCls, grid } from "./ui";
import type { Catalog } from "./catalog";

const AUTH_HELP: Record<string, string> = {
  default: "Use the API's default policy from Settings.",
  public: "Anyone can call it. No credential is checked.",
  api_key: "Callers send a key from the Keys tab in X-API-Key (or as a Bearer token).",
  auth_jwt: "Callers send a session token issued by the Auth app.",
  authorizer: "An installed app or Auth verifies the bearer token.",
  any_of: "Accepts either a signed-in user's token or an API key. One credential per request.",
};

export function AuthEditor({ kind, value, onKind, onChange, allowDefault, allowPublic = true, catalog, suggestFunction }: {
  kind: string; value: Record<string, unknown>; catalog?: Catalog; suggestFunction?: number;
  onKind(kind: string): void; onChange(value: Record<string, unknown>): void;
  allowDefault?: boolean; allowPublic?: boolean;
}) {
  const kinds = [...(allowDefault ? ["default"] : []), ...(allowPublic ? ["public"] : []), "api_key", "auth_jwt", "any_of", "authorizer"];
  return (
    <div className="space-y-3">
      <Field label="Who can call it" hint={AUTH_HELP[kind]}>
        <select className={inputCls} value={kind} onChange={(e) => onKind(e.target.value)}>
          {kinds.map((k) => <option key={k} value={k}>{AUTH_LABELS[k]}</option>)}
        </select>
      </Field>
      {(kind === "api_key" || kind === "auth_jwt" || kind === "authorizer" || kind === "any_of") && (
        <div className="border border-border rounded p-3 bg-bg-card">
          <AuthorizerFields kind={kind} value={value} onChange={onChange} catalog={catalog} suggestFunction={suggestFunction} />
        </div>
      )}
    </div>
  );
}

function AuthorizerFields({ kind, value, onChange, nested = false, catalog, suggestFunction }: {
  kind: string; value: Record<string, unknown>; onChange(value: Record<string, unknown>): void; nested?: boolean; catalog?: Catalog; suggestFunction?: number;
}) {
  if (kind === "any_of") {
    const [bearer, apiKey] = authAlternativeMethods(value);
    const update = (b: Record<string, unknown>, k: Record<string, unknown>) => onChange({ ...value, methods: [b, k] });
    return (
      <div className="space-y-3">
        <Field label="User token checked by">
          <select className={inputCls} value={String(bearer.kind)} onChange={(e) => update({ ...bearer, kind: e.target.value }, apiKey)}>
            <option value="auth_jwt">Auth app</option>
            <option value="authorizer">Custom authorizer</option>
          </select>
        </Field>
        <AuthorizerFields kind={String(bearer.kind)} value={bearer} onChange={(next) => update(next, apiKey)} nested catalog={catalog} />
        <AuthorizerFields kind="api_key" value={apiKey} onChange={(next) => update(bearer, next)} nested />
        <FunctionScopeFields value={value} onChange={onChange} catalog={catalog} suggestFunction={suggestFunction} />
      </div>
    );
  }
  const provider = kind === "auth_jwt" ? "auth" : value.provider === "app" ? "app" : "auth";
  const usesTool = typeof value.tool === "string";
  const set = (name: string, v: unknown) => onChange({ ...value, [name]: v });
  const list = (v: unknown) => Array.isArray(v) ? v.join(", ") : "";
  return (
    <div className="space-y-3">
      <div style={grid("repeat(2, minmax(0, 1fr))")}>
        {kind === "authorizer" && (
          <Field label="Provider">
            <select className={inputCls} value={provider} onChange={(e) => set("provider", e.target.value)}>
              <option value="auth">Auth app</option>
              <option value="app">Installed authorizer app</option>
            </select>
          </Field>
        )}
        {kind !== "api_key" && provider === "app" && <>
          <Field label="Authorizer app"><Picker value={String(value.app || "")} onChange={(v) => set("app", v)} placeholder="Choose an app" loading={catalog?.loading} mono
            options={(catalog?.apps || []).map((a) => ({ value: a.name, label: a.name, detail: a.display_name }))} /></Field>
          <Field label="Check with">
            <select className={inputCls} value={usesTool ? "tool" : "path"} onChange={(e) => onChange({ ...value, tool: e.target.value === "tool" ? "" : undefined })}>
              <option value="path">HTTP endpoint</option>
              <option value="tool">MCP tool</option>
            </select>
          </Field>
          {usesTool
            ? <Field label="Tool"><input className={inputCls} value={String(value.tool)} onChange={(e) => set("tool", e.target.value)} placeholder="verify_bearer" /></Field>
            : <Field label="Endpoint"><input className={inputCls} value={String(value.path || "/authorize")} onChange={(e) => set("path", e.target.value)} placeholder="/authorize" /></Field>}
          <Field label="Expected issuer"><input className={inputCls} value={String(value.issuer || "")} onChange={(e) => set("issuer", e.target.value)} placeholder="https://identity.example.com" /></Field>
        </>}
        {kind !== "api_key" && <>
          <Field label="Required tenant" hint="Optional. Accept only this tenant."><input className={inputCls} value={String(value.tenant_id || "")} onChange={(e) => set("tenant_id", e.target.value)} placeholder="tenant-a" /></Field>
          <Field label="Claims passed to Functions" hint="Comma separated. None by default."><input className={inputCls} value={list(value.claims)} onChange={(e) => set("claims", e.target.value.split(",").map((s) => s.trim()))} placeholder="roles, permissions" /></Field>
        </>}
        {kind === "api_key" && (
          <Field label="Required key scopes" hint="Keys need all of these. Leave empty to accept any key of this API.">
            <input className={inputCls} value={list(value.required_scopes)} onChange={(e) => set("required_scopes", e.target.value.split(",").map((s) => s.trim()).filter(Boolean))} placeholder="orders:read" />
          </Field>
        )}
      </div>
      {!nested && <FunctionScopeFields value={value} onChange={onChange} catalog={catalog} suggestFunction={suggestFunction} />}
    </div>
  );
}

function FunctionScopeFields({ value, onChange, catalog, suggestFunction }: { value: Record<string, unknown>; onChange(value: Record<string, unknown>): void; catalog?: Catalog; suggestFunction?: number }) {
  const ids = (Array.isArray(value.function_ids) ? value.function_ids : []).map((v) => String(v).trim()).filter(Boolean);
  const byId = new Map((catalog?.functions || []).map((f) => [String(f.id), f]));
  const set = (next: string[]) => onChange({ ...value, function_ids: next.map((v) => (/^\d+$/.test(v) ? Number(v) : v)) });
  const missing = suggestFunction && !ids.includes(String(suggestFunction)) ? byId.get(String(suggestFunction)) : undefined;
  return (
    <Field label="Functions allowed to receive the caller" hint="The destination Function and any Functions it calls. Each one must also trust this API.">
      <div className="space-y-2">
        <MultiPicker values={ids} onChange={set} placeholder="Add a Function" loading={catalog?.loading}
          options={(catalog?.functions || []).map((f) => ({ value: String(f.id), label: f.name, detail: `#${f.id}` }))}
          labelFor={(v) => { const f = byId.get(v); return f ? <><span className="font-mono">{f.name}</span><span className="text-text-dim">#{v}</span></> : <span className="font-mono">#{v}</span>; }} />
        {missing && (
          <div className="flex items-center gap-2 text-xs text-yellow">
            <span className="flex-1">The destination <span className="font-mono">{missing.name}</span> is not in this list yet.</span>
            <button type="button" className="text-accent hover:underline" onClick={() => set([...ids, String(missing.id)])}>Add it</button>
          </div>
        )}
      </div>
    </Field>
  );
}
