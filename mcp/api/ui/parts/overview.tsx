import type { ReactNode } from "react";
import { parseJSON } from "../policy";
import type { APIConfiguration, APIStage, TabProps } from "./types";
import { Button, CopyIcon, Dot, EmptyState, ExternalIcon, MethodBadge, Pill, Section, grid, parseTime, relTime } from "./ui";
import { TARGET_LABELS, authKind, authLabel, compactNumber, gatewayQuery, logStats, refusalCode, targetText } from "./format";

export function OverviewTab({ data, gatewayBase, projectId, installId, onOpenTab }: TabProps & { onOpenTab(tab: string): void }) {
  const { api, routes, keys, stages, configurations, logs } = data;
  const stats = logStats(logs);
  const latest = configurations.reduce<APIConfiguration | null>((m, c) => (!m || c.id > m.id ? c : m), null);
  const latestAt = latest?.created_at ? parseTime(latest.created_at) : 0;
  const liveChanged = !!latest && routes.some((r) => r.updated_at && parseTime(r.updated_at) > latestAt);
  const spec = parseJSON(api.openapi_json);
  const specOn = spec.mode === "generated" || spec.mode === "document";
  const specPath = typeof spec.path === "string" && spec.path ? spec.path : "/openapi.json";
  const routeById = new Map(routes.map((r) => [r.id, r]));
  const needsKeys = ["api_key", "any_of"].includes(authKind(api.auth_json)) || routes.some((r) => ["api_key", "any_of"].includes(authKind(r.auth_json)));
  const activeKeys = keys.filter((k) => k.status === "active").length;

  const steps: { done: boolean; label: string; tab: string; action: string }[] = [
    { done: routes.length > 0, label: "Add a route to a Function, app or HTTP service", tab: "routes", action: "Add route" },
    { done: !needsKeys || activeKeys > 0, label: "Create an API key for callers", tab: "keys", action: "Create key" },
    { done: stages.length > 0, label: "Freeze a configuration and publish it on a stage", tab: "stages", action: "Set up stages" },
  ];
  const pending = steps.filter((s) => !s.done);

  const next = pending[0];
  const errPct = `${(stats.errorRate * 100).toFixed(stats.errorRate > 0 && stats.errorRate < 0.1 ? 1 : 0)}%`;
  const query = gatewayQuery(api, projectId, installId);

  return (
    <div className="space-y-4">
      {next && (
        <div className="flex items-center gap-3 px-4 py-2 border border-border rounded bg-bg-card text-sm">
          <Dot tone="warn" />
          <span className="text-text-dim">Setup {steps.length - pending.length} of {steps.length}</span>
          <span className="text-text flex-1 min-w-0 truncate">Next: {next.label}</span>
          <Button small onClick={() => onOpenTab(next.tab)}>{next.action}</Button>
        </div>
      )}

      <section className="border border-border rounded bg-bg-card">
        <div className="divide-x divide-border" style={grid("repeat(5, minmax(0, 1fr))", 0)}>
          <Metric label="Requests" value={compactNumber(stats.total)} hint={stats.windowLabel} />
          <Metric label="Server errors" value={errPct} tone={stats.errorRate > 0.05 ? "error" : stats.errorRate > 0 ? "warn" : undefined} hint="5xx responses" />
          <Metric label="p95 latency" value={stats.total ? `${stats.p95} ms` : "—"} hint="excluding WebSockets" />
          <Metric label="Refused" value={compactNumber(stats.refusals)} tone={stats.refusals > 0 ? "warn" : undefined} hint="401, 403 and 429" />
          <Metric label="Default access" value={<span className="text-base">{authLabel(api.auth_json, "public")}</span>}
            hint={`${activeKeys} active key${activeKeys === 1 ? "" : "s"} · ${data.plans.length} usage plan${data.plans.length === 1 ? "" : "s"}`} />
        </div>
      </section>

      <Section title="Endpoints" description="The live API and each published stage" flush
        actions={<>
          <Button tone="ghost" small onClick={() => onOpenTab("routes")}>Routes</Button>
          <Button tone="ghost" small onClick={() => onOpenTab("stages")}>Stages</Button>
        </>}>
        <div className="divide-y divide-border">
          <EndpointRow
            name="Live API"
            detail={liveChanged ? "Routes changed since the last configuration" : `${routes.length} route${routes.length === 1 ? "" : "s"}, edited in Routes`}
            tone={liveChanged ? "warn" : api.status === "active" ? "ok" : "muted"}
            url={gatewayBase} query={query} specPath={specOn ? specPath : ""}
            pills={<>
              <Pill tone={api.status === "active" ? "ok" : "muted"}>{api.status}</Pill>
              {api.hostname && <Pill tone={api.dns_status === "ok" || api.dns_status === "ready" ? "ok" : "muted"}>DNS {api.dns_status || "pending"}</Pill>}
              {api.hostname && api.ingress_status && <Pill tone={api.ingress_status === "ok" || api.ingress_status === "ready" ? "ok" : "muted"}>TLS {api.ingress_status}</Pill>}
            </>}
          />
          {stages.map((s) => <StageRow key={s.id} stage={s} latest={latest} configurations={configurations} specOn={specOn} specPath={specPath} onOpen={() => onOpenTab("stages")} />)}
        </div>
      </Section>

      <div style={grid("minmax(0, 3fr) minmax(0, 2fr)")}>
        <Section title="Busiest routes" description={stats.windowLabel} flush actions={<Button tone="ghost" small onClick={() => onOpenTab("routes")}>All routes</Button>}>
          {stats.busiest.length === 0 ? (
            <EmptyState title="No traffic yet" hint="Requests through the gateway show up here." />
          ) : (
            <div className="divide-y divide-border">
              {stats.busiest.map((b) => {
                const r = routeById.get(b.routeId);
                return (
                  <div key={b.routeId} className="px-4 py-2 flex items-center gap-3 text-sm">
                    {r ? <MethodBadge method={r.method} /> : <span className="text-text-dim text-xs">#{b.routeId}</span>}
                    <span className="font-mono truncate flex-1 min-w-0">{r?.path_pattern || "deleted route"}</span>
                    {r && <span className="text-xs text-text-dim truncate" style={{ maxWidth: 260 }}>{TARGET_LABELS[r.target_kind] || r.target_kind} · {targetText(r)}</span>}
                    {b.errors > 0 && <Pill tone="warn">{b.errors} failed</Pill>}
                    <span className="text-text font-medium text-right" style={{ minWidth: 48 }}>{compactNumber(b.count)}</span>
                  </div>
                );
              })}
            </div>
          )}
        </Section>
        <Section title="Recent refusals" flush actions={<Button tone="ghost" small onClick={() => onOpenTab("logs")}>Logs</Button>}>
          {stats.recentRefusals.length === 0 ? (
            <EmptyState title="Nothing refused" hint="Requests refused by auth, key limits or rate limits show up here." />
          ) : (
            <div className="divide-y divide-border">
              {stats.recentRefusals.map((l) => (
                <div key={l.id} className="px-4 py-2 text-sm flex items-center gap-2">
                  <span className="text-red font-mono text-xs">{l.status_code}</span>
                  <span className="font-mono text-xs text-text truncate">{refusalCode(l)}</span>
                  <span className="text-xs text-text-dim truncate flex-1 min-w-0">{l.method} {l.path}</span>
                  <span className="text-xs text-text-dim flex-shrink-0">{relTime(l.created_at)}</span>
                </div>
              ))}
            </div>
          )}
        </Section>
      </div>
    </div>
  );
}

function Metric({ label, value, hint, tone }: { label: string; value: ReactNode; hint?: ReactNode; tone?: "ok" | "warn" | "error" }) {
  const color = tone === "warn" ? "text-yellow" : tone === "error" ? "text-red" : tone === "ok" ? "text-green" : "text-text";
  return (
    <div className="px-4 py-3 min-w-0">
      <div className="text-xs text-text-dim">{label}</div>
      <div className={"text-2xl font-semibold mt-1 truncate " + color}>{value}</div>
      {hint && <div className="text-xs text-text-dim mt-1 truncate">{hint}</div>}
    </div>
  );
}

function EndpointRow({ name, detail, tone, url, query, specPath, pills, actions }: {
  name: ReactNode; detail: ReactNode; tone: "ok" | "warn" | "muted"; url: string; query: string; specPath: string; pills: ReactNode; actions?: ReactNode;
}) {
  const real = url.startsWith("http");
  return (
    <div className="px-4 py-3 items-center text-sm" style={grid("minmax(0, 1.2fr) minmax(0, 2.5fr) minmax(0, 1fr) auto", 16)}>
      <div className="flex items-center gap-2 min-w-0">
        <Dot tone={tone} />
        <div className="min-w-0">
          <div className="font-semibold text-text truncate">{name}</div>
          <div className={"text-xs truncate " + (tone === "warn" ? "text-yellow" : "text-text-dim")}>{detail}</div>
        </div>
      </div>
      <div className="flex items-center gap-2 bg-bg-input border border-border rounded px-2 py-1 min-w-0">
        <span className={"font-mono text-xs truncate flex-1 min-w-0 " + (real ? "text-text" : "text-text-dim")} title={url + query}>{url}</span>
        {real && <CopyIcon value={url + query} />}
      </div>
      <div className="flex items-center gap-2 flex-wrap min-w-0">{pills}</div>
      <div className="flex items-center gap-3 justify-end">
        {specPath && real && <a className="text-xs text-accent hover:underline inline-flex items-center gap-1" href={url + specPath + query} target="_blank" rel="noreferrer">OpenAPI <ExternalIcon /></a>}
        {actions}
      </div>
    </div>
  );
}

function StageRow({ stage, latest, configurations, specOn, specPath, onOpen }: {
  stage: APIStage; latest: APIConfiguration | null; configurations: APIConfiguration[]; specOn: boolean; specPath: string; onOpen(): void;
}) {
  const config = configurations.find((c) => c.id === stage.configuration_id);
  const behind = !!latest && latest.id !== stage.configuration_id;
  const stageSpec = parseJSON(config?.openapi_json);
  const stageSpecOn = config ? (stageSpec.mode === "generated" || stageSpec.mode === "document") : specOn;
  const url = stage.hostname ? `https://${stage.hostname}` : "";
  return (
    <EndpointRow
      name={<>Stage {stage.name}</>}
      detail={<>Configuration {config ? `v${config.version}${config.name ? ` · ${config.name}` : ""}` : `#${stage.configuration_id}`}{behind ? ` · v${latest!.version} available` : ""}</>}
      tone={stage.status !== "active" ? "muted" : behind ? "warn" : "ok"}
      url={url || "No hostname"}
      query=""
      specPath={url && stageSpecOn ? (typeof stageSpec.path === "string" && stageSpec.path ? stageSpec.path : specPath) : ""}
      pills={<>
        <Pill tone={stage.status === "active" ? "ok" : "muted"}>{stage.status}</Pill>
        <span className="text-xs text-text-dim">updated {relTime(stage.updated_at)}</span>
      </>}
      actions={behind ? <Button small onClick={onOpen}>Promote</Button> : undefined}
    />
  );
}
