import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { parseJSON } from "../policy";
import type { APIConfiguration, APIStage, TabProps } from "./types";
import { Button, Confirm, CopyIcon, Drawer, EmptyState, Field, KeyValue, LayersIcon, Modal, Pill, PlusIcon, Section, errorText, fullTime, grid, inputCls, monoInputCls, parseTime, relTime } from "./ui";

function specLabel(c?: APIConfiguration): string {
  const m = parseJSON(c?.openapi_json).mode;
  return m === "generated" ? "spec from routes" : m === "document" ? "uploaded spec" : "";
}

export function StagesTab({ data, call, reload, notify }: TabProps) {
  const { stages, configurations, routes } = data;
  const configs = [...configurations].sort((a, b) => b.id - a.id);
  const latest = configs[0] || null;
  const latestAt = latest?.created_at ? parseTime(latest.created_at) : 0;
  const liveChanged = !latest || routes.some((r) => r.updated_at && parseTime(r.updated_at) > latestAt);
  const [freezing, setFreezing] = useState(false);
  const [newStage, setNewStage] = useState(false);
  const [promote, setPromote] = useState<APIStage | null>(null);
  const [rollback, setRollback] = useState<APIStage | null>(null);
  const [editStage, setEditStage] = useState<APIStage | null>(null);
  const [diff, setDiff] = useState<[number, number] | null>(null);
  const byId = new Map(configurations.map((c) => [c.id, c]));
  const ver = (id: number) => { const c = byId.get(id); return c ? `v${c.version}` : `#${id}`; };

  return (
    <div className="space-y-4">
      <div className="border border-border rounded bg-bg-card px-4 py-3 text-sm text-text-muted flex items-center gap-3">
        <LayersIcon size={18} />
        <span className="flex-1">Routes are edited on the live API. Freeze them into a configuration, then point a stage at it. Promote and roll back move routes, auth, CORS and the OpenAPI spec together.</span>
      </div>

      <Section title="Stages" description="Published versions of this API, each on its own hostname"
        actions={<Button tone="primary" small onClick={() => setNewStage(true)}><PlusIcon />New stage</Button>}>
        {stages.length === 0 ? (
          <EmptyState title="No stages yet" hint="Without stages, callers use the live API directly. Add a stage such as staging or prod to publish frozen versions on their own hostnames." />
        ) : (
          <div style={grid("repeat(auto-fill, minmax(320px, 1fr))")}>
            {stages.map((s) => {
              const behind = latest && latest.id !== s.configuration_id;
              const vars = Object.entries(s.vars || {});
              return (
                <div key={s.id} className="border border-border rounded bg-bg p-4 space-y-3 min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="font-semibold text-text">{s.name}</span>
                    <Pill tone={s.status === "active" ? "ok" : "muted"}>{s.status}</Pill>
                    {behind && <Pill tone="warn">{latest ? `v${latest.version}` : ""} available</Pill>}
                    <span className="ml-auto text-xs text-text-dim">rev {s.rev}</span>
                  </div>
                  {s.hostname ? (
                    <div className="flex items-center gap-2 bg-bg-input border border-border rounded px-2 py-1">
                      <span className="font-mono text-xs truncate flex-1 min-w-0">https://{s.hostname}</span><CopyIcon value={`https://${s.hostname}`} />
                    </div>
                  ) : <div className="text-xs text-text-dim">No hostname. Set one to publish this stage.</div>}
                  <KeyValue rows={[
                    ["Configuration", <>{ver(s.configuration_id)} {byId.get(s.configuration_id)?.name ? <span className="text-text-dim">· {byId.get(s.configuration_id)!.name}</span> : null}</>],
                    ["Previous", s.previous_configuration_id ? ver(s.previous_configuration_id) : "—"],
                    ["Updated", <span title={fullTime(s.updated_at)}>{relTime(s.updated_at)}</span>],
                    ...(vars.length ? [["Variables", <span className="font-mono text-xs">{vars.map(([k, v]) => `${k}=${v}`).join("  ")}</span>] as [string, ReactNode]] : []),
                  ]} />
                  <div className="flex gap-2 flex-wrap">
                    <Button small tone={behind ? "primary" : "secondary"} disabled={!configs.length} onClick={() => setPromote(s)}>Promote</Button>
                    <Button small disabled={!s.previous_configuration_id} onClick={() => setRollback(s)}>Roll back</Button>
                    {behind && latest && <Button small onClick={() => setDiff([s.configuration_id, latest.id])}>What changed</Button>}
                    <Button small tone="ghost" onClick={() => setEditStage(s)}>Edit</Button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </Section>

      <Section title="Configurations" description="Frozen snapshots of the live API, newest first" flush
        actions={<Button small tone={liveChanged ? "primary" : "secondary"} onClick={() => setFreezing(true)}><PlusIcon />Freeze live API</Button>}>
        {liveChanged && latest && <div className="px-4 py-2 text-xs text-yellow border-b border-border">Live routes changed after v{latest.version}. Freeze a new configuration to publish them.</div>}
        {configs.length === 0 ? (
          <EmptyState title="No configurations yet" hint="Freeze the live API to create the first version you can publish on a stage." />
        ) : (
          <div className="divide-y divide-border">
            {configs.map((c, i) => {
              const on = stages.filter((s) => s.configuration_id === c.id);
              const prev = configs[i + 1];
              return (
                <div key={c.id} className="px-4 py-2 flex items-center gap-3 text-sm">
                  <span className="font-mono text-text" style={{ minWidth: 44 }}>v{c.version}</span>
                  <span className="text-text truncate flex-1 min-w-0">{c.name || <span className="text-text-dim">unnamed</span>}</span>
                  {specLabel(c) && <Pill>{specLabel(c)}</Pill>}
                  {on.map((s) => <Pill key={s.id} tone="accent">{s.name}</Pill>)}
                  <span className="text-xs text-text-dim" title={fullTime(c.created_at)} style={{ minWidth: 70, textAlign: "right" }}>{relTime(c.created_at)}</span>
                  {prev ? <Button tone="ghost" small onClick={() => setDiff([prev.id, c.id])}>Diff</Button> : <span style={{ width: 44 }} />}
                </div>
              );
            })}
          </div>
        )}
      </Section>

      {freezing && <FreezeModal {...{ call, reload, notify }} apiId={data.api.id} onClose={() => setFreezing(false)} />}
      {newStage && <NewStageModal {...{ call, reload, notify }} apiId={data.api.id} configs={configs} onClose={() => setNewStage(false)} />}
      {promote && <PromoteModal {...{ call, reload, notify }} stage={promote} configs={configs} onClose={() => setPromote(null)} onDiff={(a, b) => setDiff([a, b])} />}
      {rollback && (
        <Confirm title={`Roll back ${rollback.name}`} confirmLabel="Roll back" onClose={() => setRollback(null)}
          message={<>Move <span className="text-text">{rollback.name}</span> from {ver(rollback.configuration_id)} back to {ver(rollback.previous_configuration_id)}. Callers see the previous routes, auth and spec right away.</>}
          onConfirm={async () => {
            try { await call("api_stage_rollback", { stage_id: rollback.id, expected_rev: rollback.rev }); await reload(); notify(`${rollback.name} rolled back`); }
            catch (e) { notify(errorText(e), "error"); }
          }} />
      )}
      {editStage && <EditStageDrawer {...{ call, reload, notify }} stage={editStage} onClose={() => setEditStage(null)} />}
      {diff && <DiffModal call={call} left={diff[0]} right={diff[1]} label={(id) => ver(id)} onClose={() => setDiff(null)} />}
    </div>
  );
}

type Mut = Pick<TabProps, "call" | "reload" | "notify">;

function FreezeModal({ call, reload, notify, apiId, onClose }: Mut & { apiId: number; onClose(): void }) {
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  return (
    <Modal title="Freeze live API" onClose={onClose} width={460} footer={<>
      <Button onClick={onClose}>Cancel</Button>
      <Button tone="primary" disabled={busy} onClick={async () => {
        setBusy(true); setErr("");
        try {
          const out = await call("api_config_create", { api_id: apiId, ...(name.trim() ? { name: name.trim() } : {}) });
          await reload();
          const warnings: string[] = out.openapi_warnings || [];
          notify(`Configuration v${out.configuration?.version ?? ""} created${warnings.length ? `, ${warnings.length} OpenAPI warning${warnings.length > 1 ? "s" : ""}` : ""}`);
          onClose();
        } catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
      }}>{busy ? "Freezing…" : "Freeze"}</Button>
    </>}>
      <div className="space-y-3">
        <p className="text-sm text-text-muted">Saves the current routes, auth, CORS and OpenAPI settings as a new version. Nothing changes for callers until a stage is promoted to it.</p>
        <Field label="Name" hint="Optional"><input autoFocus className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="Add partner endpoints" /></Field>
        {err && <div className="text-sm text-red">{err}</div>}
      </div>
    </Modal>
  );
}

function NewStageModal({ call, reload, notify, apiId, configs, onClose }: Mut & { apiId: number; configs: APIConfiguration[]; onClose(): void }) {
  const [name, setName] = useState("");
  const [hostname, setHostname] = useState("");
  const [configId, setConfigId] = useState(configs[0] ? String(configs[0].id) : "new");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  return (
    <Modal title="New stage" onClose={onClose} footer={<>
      <Button onClick={onClose}>Cancel</Button>
      <Button tone="primary" disabled={busy || !name.trim()} onClick={async () => {
        setBusy(true); setErr("");
        try {
          await call("api_stage_create", { api_id: apiId, name: name.trim(), ...(hostname.trim() ? { hostname: hostname.trim() } : {}), ...(configId !== "new" ? { configuration_id: Number(configId) } : {}) });
          await reload(); notify(`Stage ${name.trim()} created`); onClose();
        } catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
      }}>{busy ? "Creating…" : "Create stage"}</Button>
    </>}>
      <div className="space-y-4">
        <Field label="Name"><input autoFocus className={monoInputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder="staging" /></Field>
        <Field label="Hostname" hint="The domain callers use for this stage. DNS and TLS are set up from the Domains app when available."><input className={monoInputCls} value={hostname} onChange={(e) => setHostname(e.target.value)} placeholder="api.test.example.com" /></Field>
        <Field label="Configuration">
          <select className={inputCls} value={configId} onChange={(e) => setConfigId(e.target.value)}>
            <option value="new">Freeze the live API now</option>
            {configs.map((c) => <option key={c.id} value={c.id}>v{c.version}{c.name ? ` · ${c.name}` : ""}</option>)}
          </select>
        </Field>
        {err && <div className="text-sm text-red">{err}</div>}
      </div>
    </Modal>
  );
}

function PromoteModal({ call, reload, notify, stage, configs, onClose, onDiff }: Mut & { stage: APIStage; configs: APIConfiguration[]; onClose(): void; onDiff(a: number, b: number): void }) {
  const [configId, setConfigId] = useState(String((configs.find((c) => c.id !== stage.configuration_id) || configs[0])?.id || ""));
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const same = Number(configId) === stage.configuration_id;
  return (
    <Modal title={`Promote ${stage.name}`} onClose={onClose} width={480} footer={<>
      <Button onClick={() => onDiff(stage.configuration_id, Number(configId))} disabled={same}>What changes</Button>
      <span className="flex-1" />
      <Button onClick={onClose}>Cancel</Button>
      <Button tone="primary" disabled={busy || same || !configId} onClick={async () => {
        setBusy(true); setErr("");
        try {
          await call("api_stage_promote", { stage_id: stage.id, configuration_id: Number(configId), expected_rev: stage.rev });
          await reload(); notify(`${stage.name} now serves the selected configuration`); onClose();
        } catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
      }}>{busy ? "Promoting…" : "Promote"}</Button>
    </>}>
      <div className="space-y-3">
        <p className="text-sm text-text-muted">Callers of {stage.hostname ? <span className="font-mono text-text">{stage.hostname}</span> : "this stage"} get the new routes, auth and spec right away. You can roll back to the current version.</p>
        <Field label="Configuration">
          <select className={inputCls} value={configId} onChange={(e) => setConfigId(e.target.value)}>
            {configs.map((c) => <option key={c.id} value={c.id}>v{c.version}{c.name ? ` · ${c.name}` : ""}{c.id === stage.configuration_id ? " (current)" : ""}</option>)}
          </select>
        </Field>
        {err && <div className="text-sm text-red">{err}</div>}
      </div>
    </Modal>
  );
}

function EditStageDrawer({ call, reload, notify, stage, onClose }: Mut & { stage: APIStage; onClose(): void }) {
  const [hostname, setHostname] = useState(stage.hostname || "");
  const [status, setStatus] = useState(stage.status);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  return (
    <Drawer title={`Stage ${stage.name}`} subtitle="Hostname and status. Routes come from its configuration." onClose={onClose} width={480} footer={<>
      {err && <span className="text-sm text-red mr-auto">{err}</span>}
      <Button onClick={onClose}>Cancel</Button>
      <Button tone="primary" disabled={busy} onClick={async () => {
        setBusy(true); setErr("");
        try { await call("api_stage_update", { stage_id: stage.id, hostname: hostname.trim(), status, expected_rev: stage.rev }); await reload(); notify("Stage saved"); onClose(); }
        catch (e) { setErr(errorText(e)); } finally { setBusy(false); }
      }}>{busy ? "Saving…" : "Save"}</Button>
    </>}>
      <Field label="Hostname"><input className={monoInputCls} value={hostname} onChange={(e) => setHostname(e.target.value)} placeholder="api.example.com" /></Field>
      <Field label="Status" hint="A disabled stage refuses all requests.">
        <select className={inputCls} value={status} onChange={(e) => setStatus(e.target.value)}>
          <option value="active">Active</option>
          <option value="disabled">Disabled</option>
        </select>
      </Field>
      {Object.keys(stage.vars || {}).length > 0 && (
        <Field label="Stage variables" hint="Set with the api_stage_update tool. Routes can use them as ${stageVariables.name}.">
          <KeyValue rows={Object.entries(stage.vars || {}).map(([k, v]) => [<span className="font-mono">{k}</span>, <span className="font-mono">{v}</span>])} />
        </Field>
      )}
    </Drawer>
  );
}

function DiffModal({ call, left, right, label, onClose }: { call: TabProps["call"]; left: number; right: number; label(id: number): string; onClose(): void }) {
  const [diff, setDiff] = useState<{ added?: string[]; removed?: string[]; changed?: string[] } | null>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    call("api_config_diff", { left_configuration_id: left, right_configuration_id: right }).then((out) => setDiff(out.diff || {})).catch((e) => setErr(errorText(e)));
  }, [call, left, right]);
  const block = (title: string, rows: string[] | undefined, tone: "ok" | "error" | "warn") => (
    <div>
      <div className="text-xs text-text-dim mb-1">{title} ({rows?.length || 0})</div>
      {rows?.length ? rows.map((r) => <div key={r} className="font-mono text-xs py-1 flex items-center gap-2"><Pill tone={tone}>{tone === "ok" ? "+" : tone === "error" ? "−" : "~"}</Pill>{r}</div>) : <div className="text-xs text-text-dim">None</div>}
    </div>
  );
  return (
    <Modal title={`Routes: ${label(left)} → ${label(right)}`} onClose={onClose} width={560}>
      {err ? <div className="text-sm text-red">{err}</div> : !diff ? <div className="text-sm text-text-dim">Comparing…</div> : (
        <div className="space-y-4">
          {block("Added", diff.added, "ok")}
          {block("Removed", diff.removed, "error")}
          {block("Changed", diff.changed, "warn")}
        </div>
      )}
    </Modal>
  );
}
