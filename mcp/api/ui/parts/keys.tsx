import { useState } from "react";
import type { APIKey, KeyLimits, KeyTemplate, TabProps, UsagePlan } from "./types";
import { Button, Confirm, CopyBox, Drawer, EmptyState, Field, FormBlock, KeyIcon, ListEditor, Modal, Pill, PlusIcon, Section, Segmented, Toggle, errorText, fullTime, grid, inputCls, monoInputCls, relTime } from "./ui";
import { gatewayQuery, keyState, limitBadges } from "./format";

type Mut = Pick<TabProps, "call" | "reload" | "notify">;

export function KeysTab(props: TabProps) {
  const { data, call, reload, notify } = props;
  const [filter, setFilter] = useState<"active" | "all">("active");
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<APIKey | null>(null);
  const [revoking, setRevoking] = useState<APIKey | null>(null);
  const [secret, setSecret] = useState<{ key: APIKey; secret: string; planError?: string } | null>(null);
  const [template, setTemplate] = useState<KeyTemplate | "new" | null>(null);
  const [plan, setPlan] = useState<UsagePlan | "new" | null>(null);
  const keys = data.keys.filter((k) => filter === "all" || k.status === "active");
  const templateName = (id?: number) => data.templates.find((t) => t.id === id)?.name;

  return (
    <div className="space-y-4">
      <Section title="API keys" description="Credentials for callers. Limits narrow what each key can do."
        actions={<>
          <Segmented<"active" | "all"> value={filter} onChange={setFilter} options={[{ value: "active", label: "Active" }, { value: "all", label: "All" }]} />
          <Button tone="primary" small onClick={() => setCreating(true)}><PlusIcon />Create key</Button>
        </>} flush>
        {keys.length === 0 ? (
          <EmptyState icon={<KeyIcon />} title={filter === "active" ? "Create your first key" : "No keys"} hint="Callers send a key in the X-API-Key header, or as Authorization: Bearer."
            action={<Button tone="primary" onClick={() => setCreating(true)}><PlusIcon />Create key</Button>} />
        ) : (
          <div>
            <div className="px-4 py-2 border-b border-border text-xs text-text-dim" style={grid("minmax(0, 1.6fr) minmax(0, 1.4fr) minmax(0, 2fr) 110px 110px 130px", 12)}>
              <span>Name</span><span>Scopes</span><span>Limits</span><span>Expires</span><span>Last used</span><span />
            </div>
            <div className="divide-y divide-border">
              {keys.map((k) => {
                const st = keyState(k);
                const badges = limitBadges(k.limits);
                return (
                  <div key={k.id} className={"px-4 py-2 text-sm items-center " + (k.status === "active" ? "hover:bg-bg-hover cursor-pointer" : "opacity-60")}
                    style={grid("minmax(0, 1.6fr) minmax(0, 1.4fr) minmax(0, 2fr) 110px 110px 130px", 12)}
                    onClick={() => k.status === "active" && setEditing(k)}>
                    <div className="min-w-0">
                      <div className="flex items-center gap-2"><span className="text-text truncate">{k.name}</span>{st.tone !== "ok" && <Pill tone={st.tone}>{st.label}</Pill>}</div>
                      <div className="text-xs text-text-dim font-mono truncate">{k.key_prefix}…{k.subject_type && k.subject_id ? ` · ${k.subject_type}:${k.subject_id}` : ""}{templateName(k.template_id) ? ` · ${templateName(k.template_id)}` : ""}</div>
                    </div>
                    <div className="flex flex-wrap gap-1 min-w-0">{k.scopes?.length ? k.scopes.map((s) => <Pill key={s} tone="accent">{s}</Pill>) : <span className="text-xs text-text-dim">any</span>}</div>
                    <div className="flex flex-wrap gap-1 min-w-0">{badges.length ? badges.map((b) => <Pill key={b} tone="info">{b}</Pill>) : <span className="text-xs text-text-dim">none</span>}</div>
                    <span className="text-xs text-text-muted" title={fullTime(k.expires_at)}>{k.expires_at ? relTime(k.expires_at) : "never"}</span>
                    <span className="text-xs text-text-muted" title={fullTime(k.last_used_at)}>{relTime(k.last_used_at)}</span>
                    <div className="flex justify-end gap-1" onClick={(e) => e.stopPropagation()}>
                      {k.status === "active" && <>
                        <Button tone="ghost" small onClick={() => setEditing(k)}>Edit</Button>
                        <Button tone="ghost" small className="hover:text-red" onClick={() => setRevoking(k)}>Revoke</Button>
                      </>}
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        )}
      </Section>

      <div style={grid("repeat(2, minmax(0, 1fr))")}>
        <Section title="Templates" description="Presets for new keys: scopes, limits, lifetime and usage plan" flush
          actions={<Button small onClick={() => setTemplate("new")}><PlusIcon />New template</Button>}>
          {data.templates.length === 0 ? <EmptyState title="No templates" hint="Save a preset such as a read-only partner key, then create keys from it in one step." /> : (
            <div className="divide-y divide-border">
              {data.templates.map((t) => (
                <button key={t.id} type="button" className="w-full text-left px-4 py-2 hover:bg-bg-hover flex items-center gap-2 text-sm" onClick={() => setTemplate(t)}>
                  <span className="font-mono text-text">{t.name}</span>
                  <span className="flex flex-wrap gap-1 flex-1 min-w-0">
                    {limitBadges(t.limits).map((b) => <Pill key={b} tone="info">{b}</Pill>)}
                    {t.ttl_seconds ? <Pill>{ttlLabel(t.ttl_seconds)}</Pill> : null}
                    {t.usage_plan_id ? <Pill>{data.plans.find((p) => p.id === t.usage_plan_id)?.name || "plan"}</Pill> : null}
                  </span>
                </button>
              ))}
            </div>
          )}
        </Section>
        <Section title="Usage plans" description="Rate limits you attach to keys" flush
          actions={<Button small onClick={() => setPlan("new")}><PlusIcon />New plan</Button>}>
          {data.plans.length === 0 ? <EmptyState title="No usage plans" hint="Keys without a plan are not rate limited by the gateway." /> : (
            <div className="divide-y divide-border">
              {data.plans.map((p) => (
                <button key={p.id} type="button" className="w-full text-left px-4 py-2 hover:bg-bg-hover flex items-center gap-2 text-sm" onClick={() => setPlan(p)}>
                  <span className="text-text flex-1">{p.name}</span>
                  <span className="text-xs text-text-muted">{p.rate_limit} per {intervalLabel(p.interval_seconds)}{p.burst ? ` · burst ${p.burst}` : ""}</span>
                </button>
              ))}
            </div>
          )}
        </Section>
      </div>

      {creating && <KeyDrawer {...props} onClose={() => setCreating(false)} onCreated={(s) => { setCreating(false); setSecret(s); }} />}
      {editing && <KeyDrawer {...props} keyRow={editing} onClose={() => setEditing(null)} onCreated={() => undefined} />}
      {revoking && (
        <Confirm title="Revoke key" danger confirmLabel="Revoke key" onClose={() => setRevoking(null)}
          message={<>Revoke <span className="text-text">{revoking.name}</span> (<span className="font-mono">{revoking.key_prefix}…</span>)? Requests with it fail right away and its open WebSockets close. This can't be undone.</>}
          onConfirm={async () => { try { await call("api_key_revoke", { id: revoking.id }); await reload(); notify("Key revoked"); } catch (e) { notify(errorText(e), "error"); } }} />
      )}
      {secret && <SecretModal keyRow={secret.key} secret={secret.secret} planError={secret.planError} example={exampleRequest(props, secret.secret)} onClose={() => setSecret(null)} />}
      {template && <TemplateDrawer {...props} template={template === "new" ? null : template} onClose={() => setTemplate(null)} />}
      {plan && <PlanModal {...{ call, reload, notify }} apiId={data.api.id} plan={plan === "new" ? null : plan} onClose={() => setPlan(null)} />}
    </div>
  );
}

function ttlLabel(s: number): string {
  if (s % 86400 === 0) return `${s / 86400} day${s === 86400 ? "" : "s"}`;
  if (s % 3600 === 0) return `${s / 3600} h`;
  return `${s} s`;
}

function intervalLabel(s: number): string {
  if (s === 1) return "second";
  if (s === 60) return "minute";
  if (s === 3600) return "hour";
  if (s === 86400) return "day";
  return `${s} s`;
}

function exampleRequest({ data, gatewayBase, projectId, installId }: TabProps, secret: string): string {
  const route = data.routes.find((r) => r.enabled && r.method !== "POST" && !r.path_pattern.includes("*")) || data.routes[0];
  const path = route ? route.path_pattern.replace(/:([a-zA-Z_]+)/g, "1") : "/";
  return `curl -H "X-API-Key: ${secret}" "${gatewayBase}${path}${gatewayQuery(data.api, projectId, installId)}"`;
}

function SecretModal({ keyRow: k, secret, planError, example, onClose }: { keyRow: APIKey; secret: string; planError?: string; example: string; onClose(): void }) {
  return (
    <Modal title={`Key ${k.name} created`} onClose={onClose} width={560} footer={<Button tone="primary" onClick={onClose}>Done</Button>}>
      <div className="space-y-4">
        <div className="px-3 py-2 rounded border border-yellow/30 bg-yellow/10 text-yellow text-sm">Copy the key now. It won't be shown again.</div>
        <CopyBox label="API key" value={secret} />
        <CopyBox label="Example request" value={example} />
        {planError && <div className="text-sm text-red">The key works, but its usage plan wasn't attached: {planError}</div>}
      </div>
    </Modal>
  );
}

// ─── Limits editor (shared by keys and templates) ──────────────────────

const LIMIT_METHODS = ["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"];

function LimitsEditor({ value, onChange, routes, stages }: { value: KeyLimits; onChange(v: KeyLimits): void; routes: string[]; stages: string[] }) {
  const set = (patch: Partial<KeyLimits>) => onChange({ ...value, ...patch });
  const toggleIn = (list: string[] | undefined, v: string) => (list || []).includes(v) ? (list || []).filter((x) => x !== v) : [...(list || []), v];
  return (
    <div className="space-y-4">
      <Toggle checked={!!value.read_only} onChange={(v) => set({ read_only: v })} label="Read-only" hint="Only GET, HEAD and OPTIONS requests." />
      {!value.read_only && (
        <Field label="Allowed methods" hint="None checked means any method.">
          <div className="flex flex-wrap gap-3 text-sm">
            {LIMIT_METHODS.map((m) => (
              <label key={m} className="flex items-center gap-1 font-mono text-xs"><input type="checkbox" checked={(value.allowed_methods || []).includes(m)} onChange={() => set({ allowed_methods: toggleIn(value.allowed_methods, m) })} />{m}</label>
            ))}
          </div>
        </Field>
      )}
      <Field label="Allowed routes" hint="Pick routes, or type a pattern such as GET /orders/:id or /reports/*. None means every route.">
        <div className="space-y-2">
          {routes.length > 0 && (
            <div className="border border-border rounded bg-bg-input overflow-auto" style={{ maxHeight: 160 }}>
              {routes.map((r) => (
                <label key={r} className="flex items-center gap-2 px-2 py-1 text-xs font-mono hover:bg-bg-hover">
                  <input type="checkbox" checked={(value.allowed_routes || []).includes(r)} onChange={() => set({ allowed_routes: toggleIn(value.allowed_routes, r) })} />{r}
                </label>
              ))}
            </div>
          )}
          <ListEditor values={(value.allowed_routes || []).filter((r) => !routes.includes(r))} placeholder="GET /reports/*"
            onChange={(custom) => set({ allowed_routes: [...(value.allowed_routes || []).filter((r) => routes.includes(r)), ...custom] })} />
        </div>
      </Field>
      <Field label="Allowed IP addresses" hint="Single IPs or CIDR ranges. Uses the client address signed by the platform; forwarded headers are ignored.">
        <ListEditor values={value.allowed_cidrs || []} placeholder="203.0.113.0/24" onChange={(v) => set({ allowed_cidrs: v })} />
      </Field>
      {stages.length > 0 && (
        <Field label="Allowed stages" hint="None checked means every stage and the live API. Checking any refuses the live API.">
          <div className="flex flex-wrap gap-3 text-sm">
            {stages.map((s) => <label key={s} className="flex items-center gap-1"><input type="checkbox" checked={(value.allowed_stages || []).includes(s)} onChange={() => set({ allowed_stages: toggleIn(value.allowed_stages, s) })} />{s}</label>)}
          </div>
        </Field>
      )}
    </div>
  );
}

function limitsArgs(l: KeyLimits): Record<string, unknown> {
  return {
    read_only: !!l.read_only,
    allowed_methods: l.read_only ? [] : (l.allowed_methods || []),
    allowed_routes: l.allowed_routes || [],
    allowed_cidrs: l.allowed_cidrs || [],
    allowed_stages: l.allowed_stages || [],
  };
}

function routeChoices(data: TabProps["data"]): string[] {
  return Array.from(new Set(data.routes.map((r) => `${r.method === "ANY" ? "" : r.method + " "}${r.path_pattern}`))).sort();
}

// ─── Create / edit key ─────────────────────────────────────────────────

const EXPIRY_PRESETS: { label: string; days: number }[] = [{ label: "Never", days: 0 }, { label: "30 days", days: 30 }, { label: "90 days", days: 90 }, { label: "1 year", days: 365 }];

function KeyDrawer({ data, call, reload, notify, keyRow, onClose, onCreated }: TabProps & { keyRow?: APIKey; onClose(): void; onCreated(s: { key: APIKey; secret: string; planError?: string }): void }) {
  const editing = !!keyRow;
  const [name, setName] = useState(keyRow?.name || "");
  const [templateId, setTemplateId] = useState("");
  const [scopes, setScopes] = useState<string[]>(keyRow?.scopes || []);
  const [limits, setLimits] = useState<KeyLimits>(keyRow?.limits || {});
  const [expiry, setExpiry] = useState(keyRow?.expires_at ? keyRow.expires_at.slice(0, 10) : "");
  const [planId, setPlanId] = useState("");
  const [subjectType, setSubjectType] = useState(keyRow?.subject_type || "");
  const [subjectId, setSubjectId] = useState(keyRow?.subject_id || "");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const tmpl = data.templates.find((t) => String(t.id) === templateId);

  const applyTemplate = (id: string) => {
    setTemplateId(id);
    const t = data.templates.find((x) => String(x.id) === id);
    if (!t) return;
    setScopes(t.scopes || []);
    setLimits(t.limits || {});
    if (t.ttl_seconds) setExpiry(new Date(Date.now() + t.ttl_seconds * 1000).toISOString().slice(0, 10));
    if (t.usage_plan_id) setPlanId(String(t.usage_plan_id));
  };

  const save = async () => {
    setBusy(true); setErr("");
    try {
      const expires_at = expiry ? new Date(`${expiry}T23:59:59Z`).toISOString().replace(/\.\d{3}Z$/, "Z") : "";
      if (editing) {
        const expiryChanged = expiry !== (keyRow!.expires_at ? keyRow!.expires_at.slice(0, 10) : "");
        const out = await call("api_key_update", { id: keyRow!.id, name: name.trim(), scopes, ...(expiryChanged ? { expires_at } : {}), limits: limitsArgs(limits), actor: "dashboard" });
        if (planId) await call("api_usage_plan_attach_key", { key_id: keyRow!.id, usage_plan_id: Number(planId) });
        await reload();
        notify(`Key saved${(out.updated || []).length ? `: ${(out.updated as string[]).join(", ")}` : ""}`);
        onClose();
        return;
      }
      const args: Record<string, unknown> = {
        api_id: data.api.id, name: name.trim() || "key", scopes,
        ...(expires_at ? { expires_at } : {}),
        ...limitsArgs(limits),
        ...(tmpl ? { template_id: tmpl.id } : {}),
        ...(subjectType.trim() && subjectId.trim() ? { subject_type: subjectType.trim(), subject_id: subjectId.trim() } : {}),
      };
      const out = await call("api_key_create", args);
      let planError = out.usage_plan_error as string | undefined;
      const planToAttach = planId && (!tmpl || Number(planId) !== tmpl.usage_plan_id) ? Number(planId) : 0;
      if (planToAttach) {
        try { await call("api_usage_plan_attach_key", { key_id: out.key.id, usage_plan_id: planToAttach }); } catch (e) { planError = errorText(e); }
      }
      await reload();
      onCreated({ key: out.key, secret: out.secret, planError });
    } catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
  };

  return (
    <Drawer title={editing ? `Edit key ${keyRow!.name}` : "Create API key"} subtitle={editing ? <span className="font-mono">{keyRow!.key_prefix}… · created {relTime(keyRow!.created_at)}</span> : "The key is shown once after you create it."}
      onClose={onClose} width={600} footer={<>
        {err && <span className="text-sm text-red mr-auto">{err}</span>}
        <Button onClick={onClose}>Cancel</Button>
        <Button tone="primary" disabled={busy} onClick={save}>{busy ? "Saving…" : editing ? "Save key" : "Create key"}</Button>
      </>}>
      {editing && <div className="px-3 py-2 rounded border border-yellow/30 bg-yellow/10 text-yellow text-xs">Saving closes this key's open WebSockets and event streams so they reconnect under the new rules.</div>}
      <FormBlock title="Key">
        <div style={grid(editing || data.templates.length === 0 ? "minmax(0, 1fr)" : "minmax(0, 1fr) minmax(0, 1fr)")}>
          <Field label="Name"><input autoFocus className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="Partner production" /></Field>
          {!editing && data.templates.length > 0 && (
            <Field label="Start from template">
              <select className={inputCls} value={templateId} onChange={(e) => applyTemplate(e.target.value)}>
                <option value="">No template</option>
                {data.templates.map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}
              </select>
            </Field>
          )}
        </div>
        <Field label="Scopes" hint="Routes can require scopes; a key needs all of a route's required scopes.">
          <ListEditor values={scopes} onChange={setScopes} placeholder="orders:read" />
        </Field>
        <Field label="Expires">
          <div className="flex items-center gap-2 flex-wrap">
            {EXPIRY_PRESETS.map((p) => (
              <Button key={p.label} small tone={(p.days === 0 && !expiry) ? "primary" : "secondary"}
                onClick={() => setExpiry(p.days ? new Date(Date.now() + p.days * 86400000).toISOString().slice(0, 10) : "")}>{p.label}</Button>
            ))}
            <input type="date" className={inputCls} style={{ width: 170 }} value={expiry} onChange={(e) => setExpiry(e.target.value)} />
          </div>
        </Field>
      </FormBlock>
      <FormBlock title="Limits" description="Each limit narrows the key further. Refused requests get a 403 with a code that says why.">
        <LimitsEditor value={limits} onChange={setLimits} routes={routeChoices(data)} stages={data.stages.map((s) => s.name)} />
      </FormBlock>
      <FormBlock title="Rate limit">
        <Field label="Usage plan" hint={editing ? "Choosing a plan attaches it to this key." : undefined}>
          <select className={inputCls} value={planId} onChange={(e) => setPlanId(e.target.value)}>
            <option value="">{editing ? "Keep current" : "No plan"}</option>
            {data.plans.map((p) => <option key={p.id} value={p.id}>{p.name} · {p.rate_limit}/{intervalLabel(p.interval_seconds)}</option>)}
          </select>
        </Field>
      </FormBlock>
      {!editing && (
        <FormBlock title="Owner" description="Optional. Lets you find and revoke all keys of one customer or user.">
          <div style={grid("minmax(0, 1fr) minmax(0, 1fr)")}>
            <Field label="Subject type"><input className={monoInputCls} value={subjectType} onChange={(e) => setSubjectType(e.target.value)} placeholder="partner" /></Field>
            <Field label="Subject ID"><input className={monoInputCls} value={subjectId} onChange={(e) => setSubjectId(e.target.value)} placeholder="acme" /></Field>
          </div>
        </FormBlock>
      )}
    </Drawer>
  );
}

// ─── Templates and plans ───────────────────────────────────────────────

function TemplateDrawer({ data, call, reload, notify, template, onClose }: TabProps & { template: KeyTemplate | null; onClose(): void }) {
  const [name, setName] = useState(template?.name || "");
  const [description, setDescription] = useState(template?.description || "");
  const [scopes, setScopes] = useState<string[]>(template?.scopes || []);
  const [limits, setLimits] = useState<KeyLimits>(template?.limits || {});
  const [ttlDays, setTtlDays] = useState(template?.ttl_seconds ? String(Math.round(template.ttl_seconds / 86400)) : "");
  const [planId, setPlanId] = useState(template?.usage_plan_id ? String(template.usage_plan_id) : "");
  const [deleting, setDeleting] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  return (
    <Drawer title={template ? `Template ${template.name}` : "New key template"} subtitle="Changing a template never changes keys already made from it." onClose={onClose} width={600}
      footer={<>
        {template && <Button tone="danger" onClick={() => setDeleting(true)}>Delete</Button>}
        {err && <span className="text-sm text-red mr-auto">{err}</span>}
        <span className="flex-1" />
        <Button onClick={onClose}>Cancel</Button>
        <Button tone="primary" disabled={busy || !name.trim()} onClick={async () => {
          setBusy(true); setErr("");
          try {
            await call("api_key_template_save", { api_id: data.api.id, name: name.trim(), description, scopes, ...limitsArgs(limits), ttl_seconds: Math.round(Number(ttlDays || 0) * 86400), usage_plan_id: Number(planId || 0) });
            await reload(); notify("Template saved"); onClose();
          } catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
        }}>{busy ? "Saving…" : "Save template"}</Button>
      </>}>
      <FormBlock title="Template">
        <Field label="Name" hint="Lowercase letters, digits and dashes."><input className={monoInputCls} value={name} disabled={!!template} onChange={(e) => setName(e.target.value)} placeholder="partner-read" /></Field>
        <Field label="Description"><input className={inputCls} value={description} onChange={(e) => setDescription(e.target.value)} placeholder="Read-only access for CRM partners" /></Field>
        <Field label="Scopes"><ListEditor values={scopes} onChange={setScopes} placeholder="orders:read" /></Field>
        <div style={grid("minmax(0, 1fr) minmax(0, 1fr)")}>
          <Field label="Key lifetime (days)" hint="Empty means keys don't expire."><input className={inputCls} type="number" min={0} value={ttlDays} onChange={(e) => setTtlDays(e.target.value)} /></Field>
          <Field label="Usage plan">
            <select className={inputCls} value={planId} onChange={(e) => setPlanId(e.target.value)}>
              <option value="">No plan</option>
              {data.plans.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
          </Field>
        </div>
      </FormBlock>
      <FormBlock title="Limits"><LimitsEditor value={limits} onChange={setLimits} routes={routeChoices(data)} stages={data.stages.map((s) => s.name)} /></FormBlock>
      {deleting && template && (
        <Confirm title="Delete template" danger confirmLabel="Delete template" onClose={() => setDeleting(false)}
          message={<>Delete <span className="font-mono text-text">{template.name}</span>? Keys made from it keep their scopes and limits.</>}
          onConfirm={async () => { try { await call("api_key_template_delete", { api_id: data.api.id, template_id: template.id }); await reload(); notify("Template deleted"); onClose(); } catch (e) { notify(errorText(e), "error"); } }} />
      )}
    </Drawer>
  );
}

function PlanModal({ call, reload, notify, apiId, plan, onClose }: Mut & { apiId: number; plan: UsagePlan | null; onClose(): void }) {
  const [name, setName] = useState(plan?.name || "");
  const [rate, setRate] = useState(String(plan?.rate_limit || 60));
  const [interval, setIntervalS] = useState(String(plan?.interval_seconds || 60));
  const [burst, setBurst] = useState(String(plan?.burst || ""));
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  return (
    <Modal title={plan ? `Usage plan ${plan.name}` : "New usage plan"} onClose={onClose} width={460} footer={<>
      <Button onClick={onClose}>Cancel</Button>
      <Button tone="primary" disabled={busy || !name.trim()} onClick={async () => {
        setBusy(true); setErr("");
        const args = { name: name.trim(), rate_limit: Number(rate), interval_seconds: Number(interval), ...(burst ? { burst: Number(burst) } : {}) };
        try {
          await call(plan ? "api_usage_plan_update" : "api_usage_plan_create", plan ? { id: plan.id, ...args } : { api_id: apiId, ...args });
          await reload(); notify("Usage plan saved"); onClose();
        } catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
      }}>{busy ? "Saving…" : "Save plan"}</Button>
    </>}>
      <div className="space-y-4">
        <Field label="Name"><input autoFocus className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="Partner standard" /></Field>
        <div style={grid("repeat(3, minmax(0, 1fr))")}>
          <Field label="Requests"><input className={inputCls} type="number" min={1} value={rate} onChange={(e) => setRate(e.target.value)} /></Field>
          <Field label="Per">
            <select className={inputCls} value={interval} onChange={(e) => setIntervalS(e.target.value)}>
              <option value="1">second</option><option value="60">minute</option><option value="3600">hour</option><option value="86400">day</option>
            </select>
          </Field>
          <Field label="Burst" hint="Optional"><input className={inputCls} type="number" min={1} value={burst} onChange={(e) => setBurst(e.target.value)} /></Field>
        </div>
        {err && <div className="text-sm text-red">{err}</div>}
      </div>
    </Modal>
  );
}
