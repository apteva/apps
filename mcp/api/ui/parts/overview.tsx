import type { ReactNode } from "react";
import { parseJSON } from "../policy";
import type { APIConfiguration, APIStage, TabProps } from "./types";
import { Button, CopyIcon, Dot, EmptyState, ExternalIcon, MethodBadge, Pill, Section, StatCard, grid, relTime } from "./ui";
import { TARGET_LABELS, authKind, authLabel, compactNumber, gatewayQuery, logStats, refusalCode, targetText } from "./format";

export function OverviewTab({ data, gatewayBase, projectId, installId, onOpenTab }: TabProps & { onOpenTab(tab: string): void }) {
  const { api, routes, keys, stages, configurations, logs } = data;
  const stats = logStats(logs);
  const latest = configurations.reduce<APIConfiguration | null>((m, c) => (!m || c.id > m.id ? c : m), null);
  const latestAt = latest?.created_at ? Date.parse(latest.created_at) : 0;
  const liveChanged = !!latest && routes.some((r) => r.updated_at && Date.parse(r.updated_at) > latestAt);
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

  return (
    <div className="space-y-4">
      {pending.length > 0 && (
        <Section title="Finish setting up" description={`${steps.length - pending.length} of ${steps.length} done`}>
          <div className="space-y-2">
            {steps.map((s) => (
              <div key={s.label} className="flex items-center gap-3 text-sm">
                <Dot tone={s.done ? "ok" : "muted"} />
                <span className={"flex-1 " + (s.done ? "text-text-dim" : "text-text")}>{s.label}</span>
                {!s.done && <Button small onClick={() => onOpenTab(s.tab)}>{s.action}</Button>}
              </div>
            ))}
          </div>
        </Section>
      )}

      <div style={grid("repeat(auto-fill, minmax(300px, 1fr))")}>
        <EndpointCard
          title="Live API"
          subtitle={liveChanged ? "Routes changed since the last configuration" : "Current routes, edited in Routes"}
          tone={liveChanged ? "warn" : "ok"}
          url={gatewayBase}
          query={gatewayQuery(api, projectId, installId)}
          specPath={specOn ? specPath : ""}
          footer={<>
            <Pill tone={api.status === "active" ? "ok" : "muted"}>{api.status}</Pill>
            {api.hostname && <Pill tone={api.dns_status === "ok" || api.dns_status === "ready" ? "ok" : "muted"}>DNS {api.dns_status || "pending"}</Pill>}
            {api.hostname && api.ingress_status && <Pill tone={api.ingress_status === "ok" || api.ingress_status === "ready" ? "ok" : "muted"}>TLS {api.ingress_status}</Pill>}
          </>}
          actions={<Button small onClick={() => onOpenTab("routes")}>Routes</Button>}
        />
        {stages.map((s) => (
          <StageCard key={s.id} stage={s} latest={latest} configurations={configurations} specOn={specOn} specPath={specPath} onOpen={() => onOpenTab("stages")} />
        ))}
      </div>

      <div style={grid("repeat(4, minmax(0, 1fr))")}>
        <StatCard label="Requests" value={compactNumber(stats.total)} hint={stats.windowLabel} />
        <StatCard label="Server errors" value={`${(stats.errorRate * 100).toFixed(stats.errorRate > 0 && stats.errorRate < 0.1 ? 1 : 0)}%`} tone={stats.errorRate > 0.05 ? "error" : stats.errorRate > 0 ? "warn" : undefined} hint="5xx responses" />
        <StatCard label="p95 latency" value={stats.total ? `${stats.p95} ms` : "—"} hint="excluding WebSockets" />
        <StatCard label="Refused" value={compactNumber(stats.refusals)} tone={stats.refusals > 0 ? "warn" : undefined} hint="401, 403 and 429" />
      </div>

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
                    {r && <span className="text-xs text-text-dim truncate" style={{ maxWidth: 160 }}>{TARGET_LABELS[r.target_kind] || r.target_kind} · {targetText(r)}</span>}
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

      <Section title="Access" description="Default policy for routes that don't set their own">
        <div className="flex items-center gap-3 flex-wrap text-sm">
          <Pill tone="accent">{authLabel(api.auth_json, "public")}</Pill>
          <span className="text-text-muted">{activeKeys} active key{activeKeys === 1 ? "" : "s"}</span>
          <span className="text-text-muted">{data.templates.length} template{data.templates.length === 1 ? "" : "s"}</span>
          <span className="text-text-muted">{data.plans.length} usage plan{data.plans.length === 1 ? "" : "s"}</span>
          <span className="ml-auto flex gap-2">
            <Button small onClick={() => onOpenTab("keys")}>Keys</Button>
            <Button small onClick={() => onOpenTab("settings")}>Settings</Button>
          </span>
        </div>
      </Section>
    </div>
  );
}

function EndpointCard({ title, subtitle, tone, url, query, specPath, footer, actions }: {
  title: ReactNode; subtitle: ReactNode; tone: "ok" | "warn" | "muted"; url: string; query: string; specPath: string; footer: ReactNode; actions: ReactNode;
}) {
  return (
    <div className="border border-border rounded bg-bg-card p-4 space-y-3 min-w-0">
      <div className="flex items-start gap-2">
        <Dot tone={tone} />
        <div className="min-w-0 flex-1" style={{ marginTop: -4 }}>
          <div className="text-sm font-semibold text-text">{title}</div>
          <div className={"text-xs " + (tone === "warn" ? "text-yellow" : "text-text-dim")}>{subtitle}</div>
        </div>
        <div className="flex gap-2">{actions}</div>
      </div>
      <div className="flex items-center gap-2 bg-bg-input border border-border rounded px-2 py-1">
        <span className="font-mono text-xs text-text truncate flex-1 min-w-0" title={url + query}>{url}</span>
        <CopyIcon value={url + query} />
      </div>
      <div className="flex items-center gap-2 flex-wrap">
        {footer}
        {specPath && <a className="ml-auto text-xs text-accent hover:underline inline-flex items-center gap-1" href={url + specPath + query} target="_blank" rel="noreferrer">OpenAPI <ExternalIcon /></a>}
      </div>
    </div>
  );
}

function StageCard({ stage, latest, configurations, specOn, specPath, onOpen }: {
  stage: APIStage; latest: APIConfiguration | null; configurations: APIConfiguration[]; specOn: boolean; specPath: string; onOpen(): void;
}) {
  const config = configurations.find((c) => c.id === stage.configuration_id);
  const behind = !!latest && latest.id !== stage.configuration_id;
  const stageSpec = parseJSON(config?.openapi_json);
  const stageSpecOn = config ? (stageSpec.mode === "generated" || stageSpec.mode === "document") : specOn;
  const url = stage.hostname ? `https://${stage.hostname}` : "";
  return (
    <EndpointCard
      title={<>Stage {stage.name}</>}
      subtitle={<>Configuration {config ? `v${config.version}${config.name ? ` · ${config.name}` : ""}` : `#${stage.configuration_id}`}{behind ? ` · v${latest!.version} available` : ""}</>}
      tone={stage.status !== "active" ? "muted" : behind ? "warn" : "ok"}
      url={url || "No hostname"}
      query=""
      specPath={url && stageSpecOn ? (typeof stageSpec.path === "string" && stageSpec.path ? stageSpec.path : specPath) : ""}
      footer={<>
        <Pill tone={stage.status === "active" ? "ok" : "muted"}>{stage.status}</Pill>
        <span className="text-xs text-text-dim">updated {relTime(stage.updated_at)}</span>
      </>}
      actions={<Button small onClick={onOpen}>{behind ? "Promote" : "Manage"}</Button>}
    />
  );
}
