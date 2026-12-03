import { authAlternativeMethods } from "../policy";
import { AUTH_LABELS } from "./format";
import { Field, inputCls, grid } from "./ui";

const AUTH_HELP: Record<string, string> = {
  default: "Use the API's default policy from Settings.",
  public: "Anyone can call it. No credential is checked.",
  api_key: "Callers send a key from the Keys tab in X-API-Key (or as a Bearer token).",
  auth_jwt: "Callers send a session token issued by the Auth app.",
  authorizer: "An installed app or Auth verifies the bearer token.",
  any_of: "Accepts either a signed-in user's token or an API key. One credential per request.",
};

export function AuthEditor({ kind, value, onKind, onChange, allowDefault, allowPublic = true }: {
  kind: string; value: Record<string, unknown>;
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
          <AuthorizerFields kind={kind} value={value} onChange={onChange} />
        </div>
      )}
    </div>
  );
}

function AuthorizerFields({ kind, value, onChange, nested = false }: {
  kind: string; value: Record<string, unknown>; onChange(value: Record<string, unknown>): void; nested?: boolean;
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
        <AuthorizerFields kind={String(bearer.kind)} value={bearer} onChange={(next) => update(next, apiKey)} nested />
        <AuthorizerFields kind="api_key" value={apiKey} onChange={(next) => update(bearer, next)} nested />
        <FunctionScopeFields value={value} onChange={onChange} />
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
          <Field label="Authorizer app"><input className={inputCls} value={String(value.app || "")} onChange={(e) => set("app", e.target.value)} placeholder="identity-provider" /></Field>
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
      {!nested && <FunctionScopeFields value={value} onChange={onChange} />}
    </div>
  );
}

function FunctionScopeFields({ value, onChange }: { value: Record<string, unknown>; onChange(value: Record<string, unknown>): void }) {
  return (
    <Field label="Permitted Function IDs" hint="Needed when routes call Functions: the destination ID and any nested Function IDs. Each Function must trust this API.">
      <input className={inputCls} value={Array.isArray(value.function_ids) ? value.function_ids.join(", ") : ""}
        onChange={(e) => onChange({ ...value, function_ids: e.target.value.split(",").map((s) => s.trim()) })} placeholder="12, 34" />
    </Field>
  );
}
