// Conversations tool activity presentation, adapted from the dashboard chat.
import { useEffect, useMemo, useState } from "react";
import { useToolTranslation as useTranslation } from "./toolActivityAdapter";
import { AppIcon } from "./toolAppIcon";
import { groupToolsByReason, toolDurationMs, toolGroupDurationMs, type ReasonGroup, type TimelineHeading, type ToolActivity } from "./toolActivityModel";
import { waitingText } from "./responseActivity";
import {
  COMPACTION_ACTIVITY,
  resolveToolVisual,
  type ToolGlyph,
  type ToolVisual,
  type ToolVisualRegistry,
} from "./toolVisuals";

interface ToolActivityProps {
  tools: ToolActivity[];
  parallel?: boolean;
  expanded?: boolean;
  onToggle?: () => void;
  registry: ToolVisualRegistry;
  detailsId?: string;
  showCompletion?: boolean;
  showDuration?: boolean;
  waitingForModel?: boolean;
  /** Replaces "Thinking…" while the response waits, such as on helpers. */
  waitingLabel?: string;
  /** The agent paced on a timer after these calls: counts down to its next check. */
  waitingUntil?: number;
  /** The agent's own heading over these calls, in place of one call's reason. */
  heading?: TimelineHeading;
}

type VisualState = "preparing" | "ready" | "running" | "done" | "failed" | "interrupted";

function visualState(tool: ToolActivity): VisualState {
  if (tool.state === "preparing" && tool.ready) return "ready";
  if (tool.state !== "done") return tool.state;
  return tool.success === false ? "failed" : "done";
}

/** Argument size while writing; small arguments need no counter. */
export function argSizeLabel(bytes?: number): string {
  if (!bytes || bytes < 1024) return "";
  return `${(bytes / 1024).toFixed(1)} KB`;
}

export function durationLabel(milliseconds?: number): string {
  if (milliseconds === undefined || milliseconds < 0) return "";
  return milliseconds >= 1000 ? `${(milliseconds / 1000).toFixed(1)}s` : `${milliseconds}ms`;
}

function stateLabel(tool: ToolActivity, t: (key: string, options?: Record<string, unknown>) => string): string {
  const state = visualState(tool);
  if (state === "interrupted") return t("tool.interrupted");
  if (state === "preparing") {
    // The model is writing the call's arguments; a size shows that a long
    // write (a message, a directive) is moving.
    const size = argSizeLabel(tool.argBytes);
    return size ? `${t("chat.panel.toolPreparing")} · ${size}` : t("chat.panel.toolPreparing");
  }
  if (state === "ready") return t("chat.panel.toolReady");
  if (state === "running") return t("chat.panel.toolRunning");
  if (state === "failed") return t("chat.panel.toolFailed");
  return t("chat.panel.toolDone");
}

// Core's context compaction is shown with its own localized wording; the row's
// reason holds only the language-neutral sizes ("77k → 24k").
function compactionLabel(tool: ToolActivity, t: (key: string, options?: Record<string, unknown>) => string): string {
  const state = visualState(tool);
  if (state === "running" || state === "preparing" || state === "ready") return t("compaction.running");
  if (state === "failed") return t("compaction.failed");
  if (state === "interrupted") return t("compaction.interrupted");
  return t("compaction.done");
}

function reasonTitle(tool: ToolActivity, t: (key: string, options?: Record<string, unknown>) => string): string {
  if (tool.name !== COMPACTION_ACTIVITY) return reasonLabel(tool, t);
  const sizes = tool.reason.trim();
  return [t("compaction.about"), sizes ? t("compaction.sizes", { sizes }) : ""].filter(Boolean).join("\n");
}

function reasonLabel(tool: ToolActivity, t: (key: string, options?: Record<string, unknown>) => string): string {
  if (tool.name === COMPACTION_ACTIVITY) return compactionLabel(tool, t);
  if (tool.reason.trim()) return tool.reason.trim();
  const state = visualState(tool);
  if (state === "interrupted") return t("tool.interrupted");
  if (state === "preparing") return t("chat.panel.toolReasonPreparing");
  if (state === "ready") return t("chat.panel.toolReasonReady");
  if (state === "running") return t("chat.panel.toolReasonRunning");
  if (state === "failed") return t("chat.panel.toolReasonFailed");
  return t("chat.panel.toolReasonDone");
}

function aggregateStatus(
  tools: ToolActivity[],
  t: (key: string, options?: Record<string, unknown>) => string,
): { text: string; state: VisualState } {
  const counts = { preparing: 0, ready: 0, running: 0, done: 0, failed: 0, interrupted: 0 };
  for (const tool of tools) counts[visualState(tool)] += 1;
  const parts = [
    counts.interrupted ? t("tool.interrupted") : "",
    counts.preparing ? t("chat.panel.toolsPreparingCount", { count: counts.preparing }) : "",
    counts.ready ? t("chat.panel.toolsReadyCount", { count: counts.ready }) : "",
    counts.running ? t("chat.panel.toolsRunningCount", { count: counts.running }) : "",
    counts.failed ? t("chat.panel.toolsFailedCount", { count: counts.failed }) : "",
  ].filter(Boolean);
  if (parts.length === 0) parts.push(t("chat.panel.toolsCompleted"));
  const state: VisualState = counts.running || counts.preparing || counts.ready
    ? "running"
    : counts.failed
      ? "failed"
      : counts.interrupted ? "interrupted" : "done";
  return { text: parts.join(" · "), state };
}

function summaryFocusTool(tools: ToolActivity[]): ToolActivity {
  const active = tools.filter((tool) => tool.state === "preparing" || tool.state === "running");
  const candidates = active.length > 0 ? active : tools;
  return candidates.reduce((latest, tool) => {
    const latestTime = active.length > 0
      ? latest.startedAt
      : latest.finishedAt ?? latest.startedAt;
    const toolTime = active.length > 0
      ? tool.startedAt
      : tool.finishedAt ?? tool.startedAt;
    // Prefer the later item on a timestamp tie: the array order is the
    // stable arrival order, so it best represents what the operator saw last.
    return toolTime >= latestTime ? tool : latest;
  });
}

export function ChatToolActivity({
  tools,
  parallel = false,
  expanded = false,
  onToggle,
  registry,
  detailsId,
  showCompletion = false,
  showDuration = false,
  waitingForModel = false,
  waitingLabel,
  waitingUntil,
  heading,
}: ToolActivityProps) {
  const { t } = useTranslation();
  // Compaction always shows how long it took: that wait is why the row exists.
  const compactionFocus = tools.length > 0 && summaryFocusTool(tools).name === COMPACTION_ACTIVITY;
  const running = (showDuration || compactionFocus) && tools.some(tool => tool.state === "running");
  const ticking = running || waitingUntil !== undefined;
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!ticking) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [ticking]);
  if (tools.length === 0) return null;
  const modelWaitLabel = waitingUntil !== undefined ? waitingText(waitingUntil, now, t) : waitingLabel;
  const duration = showDuration
    ? durationLabel(toolGroupDurationMs(tools, now))
    : compactionFocus ? durationLabel(toolDurationMs(summaryFocusTool(tools), now)) : "";

  const grouped = tools.length > 1 || Boolean(heading);
  const status = grouped
    ? aggregateStatus(tools, t)
    : { text: stateLabel(tools[0]!, t), state: visualState(tools[0]!) };
  const focusTool = summaryFocusTool(tools);
  // The agent's heading names the whole run; once it closed the heading, its
  // result replaces the present-tense title.
  const headingText = heading
    ? (heading.status === "done" || heading.status === "failed") && heading.result ? heading.result : heading.title
    : "";
  const headingFailed = heading?.status === "failed";
  const title = heading
    ? headingText
    : grouped
      ? parallel
        ? t("chat.panel.parallelToolCalls", { count: tools.length })
        : t("chat.panel.toolCalls", { count: tools.length })
      : reasonLabel(tools[0]!, t);
  const focusReason = heading ? headingText : reasonLabel(focusTool, t);
  const focusTitle = heading ? headingText : reasonTitle(focusTool, t);
  const copyIsActive = status.state === "preparing" || status.state === "running";
  const timedWait = waitingForModel && waitingUntil !== undefined && !copyIsActive;
  const focusSize = focusTool.state === "preparing" ? argSizeLabel(focusTool.argBytes) : "";
  const failedCount = tools.filter((tool) => visualState(tool) === "failed").length;
  const visibleFailure = failedCount > 0
    ? grouped
      ? t("chat.panel.toolsFailedCount", { count: failedCount })
      : stateLabel(tools[0]!, t)
    : "";
  const allSucceeded = tools.every((tool) => visualState(tool) === "done");
  const remainingCount = heading ? 0 : tools.length - 1;
  const reasonGroups = grouped && expanded ? groupToolsByReason(tools) : [];
  const resolvedDetailsId = detailsId || `chat-tool-details-${tools[0]!.id.replace(/[^a-zA-Z0-9_-]/g, "-")}`;
  const accessibleSummary = `${title}, ${focusReason}, ${status.text}${waitingForModel ? `, ${modelWaitLabel || t("chat.thinkingLabel")}` : ""}`;

  return (
    <section
      className="chat-tool-activity min-w-0 shrink-0"
      aria-label={accessibleSummary}
      data-response-waiting={waitingForModel || undefined}
    >
      <button
        type="button"
        className={`grid min-h-9 w-full min-w-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-2 rounded-lg px-1 text-left ${
          grouped
            ? "hover:bg-bg-hover/60 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent"
            : "cursor-default"
        }`}
        aria-expanded={grouped ? expanded : undefined}
        aria-controls={grouped ? resolvedDetailsId : undefined}
        aria-disabled={grouped ? undefined : true}
        aria-busy={copyIsActive || undefined}
        tabIndex={grouped ? 0 : -1}
        onClick={grouped ? onToggle : undefined}
        title={grouped ? `${title} · ${expanded ? t("chat.panel.hideToolCalls") : t("chat.panel.showToolCalls")}` : focusTitle}
      >
        <ToolIconStack tools={tools} focusTool={focusTool} registry={registry} />
        <span className="flex min-w-0 flex-col gap-0.5 sm:flex-row sm:items-center sm:gap-2">
          <span className="flex min-w-0 items-center gap-1.5">
            {waitingForModel && !copyIsActive && !timedWait ? <span role="status" aria-live="polite" aria-label={modelWaitLabel || t("chat.thinkingLabel")}
              className="chat-tool-copy chat-tool-copy-continuing truncate text-[13px] font-medium leading-5">
              {modelWaitLabel || t("chat.thinking")}
            </span> : <span
              className={`chat-tool-copy truncate text-[13px] font-medium leading-5 ${copyIsActive ? "chat-tool-copy-running" : ""}`}
              title={focusTitle}
            >
              {focusReason}
            </span>}
            {remainingCount > 0 && (
              <span className="shrink-0 text-[11px] font-medium text-text-muted sm:text-xs">+{remainingCount}</span>
            )}
            {/* The calls returned; the agent waits on what they started. The
                call stays still, as finished, and only the wait is live. */}
            {timedWait && <span className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap text-[12px] font-medium leading-5 tabular-nums">
              <span className="text-text-dim" aria-hidden="true">·</span>
              <svg className="chat-tool-copy chat-tool-copy-continuing" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor"
                strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/></svg>
              <span role="status" aria-live="off" aria-label={modelWaitLabel} className="chat-tool-copy chat-tool-copy-continuing"
                data-tool-waiting-until={waitingUntil}>{modelWaitLabel}</span>
            </span>}
          </span>
          {visibleFailure ? (
            <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-[10px] font-medium uppercase tracking-wide chat-tool-failed-text sm:text-[11px]">
              <FailureIcon />
              <span>{visibleFailure}</span>
            </span>
          ) : showCompletion && allSucceeded && !heading ? (
            <span
              className="inline-flex shrink-0 items-center text-green"
              title={status.text}
              aria-hidden="true"
            >
              <CheckIcon />
            </span>
          ) : null}
        </span>
        <span className="inline-flex shrink-0 items-center gap-2">
          {/* The count sits apart from the heading so it never reads as part of the result. */}
          {heading && !visibleFailure && (
            <span className={`inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-[11px] font-medium tabular-nums sm:text-xs ${headingFailed ? "chat-tool-failed-text" : "text-text-muted"}`} data-heading-status>
              {headingFailed && <FailureIcon />}
              <span>{status.state === "done" ? t("chat.panel.toolsDoneCount", { count: tools.length }) : status.text}</span>
            </span>
          )}
          {focusSize && <span className="text-[11px] tabular-nums text-text-dim" data-tool-arg-size>{focusSize}</span>}
          {duration && <span className="text-[11px] tabular-nums text-text-dim" title={t("tool.executionTime")}>{duration}</span>}
          {grouped && <ChevronIcon expanded={expanded} />}
        </span>
      </button>
      {grouped && expanded && (
        <div id={resolvedDetailsId} className="mt-1 grid min-w-0 sm:pl-9">
          {reasonGroups.length === 1
            // One reason for every call: no second row repeating the one
            // above; each call says what it did to which item.
            ? tools.map((tool) => <ToolCallRow key={tool.id} tool={tool} registry={registry} now={now} showCompletion={showCompletion} showDuration={showDuration} />)
            : reasonGroups.flatMap((group) => group.tools.length < REASON_GROUP_MIN
              ? group.tools.map((tool) => <ToolCallRow key={tool.id} tool={tool} registry={registry} now={now} showCompletion={showCompletion} showDuration={showDuration} />)
              : [<ReasonGroupRow key={group.key} group={group} registry={registry} now={now} showCompletion={showCompletion} showDuration={showDuration} />])}
        </div>
      )}
    </section>
  );
}

/** An open heading whose calls the model is still writing: it names the work
 * and how long the model has been at it, until its first call arrives. */
export function ChatOpenHeading({ heading }: { heading: TimelineHeading }) {
  const { t } = useTranslation();
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  return (
    <section
      className="chat-tool-activity min-w-0 shrink-0"
      role="status"
      aria-live="polite"
      aria-label={`${heading.title}, ${t("chat.thinkingLabel")}`}
      data-open-heading
    >
      <div className="grid min-h-9 w-full min-w-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-2 rounded-lg px-1">
        <span className="chat-thinking-dots inline-flex h-8 w-8 shrink-0 items-center justify-center gap-1" aria-hidden="true"><span /><span /><span /></span>
        <span className="chat-tool-copy chat-tool-copy-running truncate text-[13px] font-medium leading-5" title={heading.title}>{heading.title}</span>
        <span className="text-[11px] tabular-nums text-text-dim" title={t("chat.thinkingLabel")}>{durationLabel(Math.max(0, now - heading.startedAt))}</span>
      </div>
    </section>
  );
}

function ToolIconStack({
  tools,
  focusTool,
  registry,
}: {
  tools: ToolActivity[];
  focusTool: ToolActivity;
  registry: ToolVisualRegistry;
}) {
  const primary = resolveToolVisual(focusTool.name, registry);
  const otherTools = tools.filter((tool) => resolveToolVisual(tool.name, registry).key !== primary.key);
  const secondaryTool = otherTools.length ? summaryFocusTool(otherTools) : null;
  const secondary = secondaryTool ? resolveToolVisual(secondaryTool.name, registry) : null;
  return (
    <span
      className="relative inline-flex h-8 shrink-0 items-center pl-0.5"
      aria-hidden="true"
    >
      {secondaryTool && secondary && (
        <span className="relative z-0 rounded-md opacity-65">
          <ToolSourceIcon tool={secondaryTool} visual={secondary} />
        </span>
      )}
      <span className={`relative z-10 rounded-md ring-2 ring-bg ${secondary ? "-ml-3" : ""}`}>
        <ToolSourceIcon tool={focusTool} visual={primary} />
      </span>
    </span>
  );
}

function ToolCallRow({
  tool,
  registry,
  standalone = false,
  now,
  showCompletion,
  showDuration,
}: {
  tool: ToolActivity;
  registry: ToolVisualRegistry;
  standalone?: boolean;
  now: number;
  showCompletion: boolean;
  showDuration: boolean;
}) {
  const { t } = useTranslation();
  const visual = useMemo(() => resolveToolVisual(tool.name, registry), [tool.name, registry]);
  const state = visualState(tool);
  const duration = showDuration || tool.name === COMPACTION_ACTIVITY ? durationLabel(toolDurationMs(tool, now)) : "";
  const stateText = stateLabel(tool, t);
  const reason = reasonLabel(tool, t);
  // A reason that already names the item ("Creating todo Buy milk") needs no "· Buy milk".
  const showSubject = Boolean(tool.subject) && !reason.toLowerCase().includes(tool.subject!.trim().toLowerCase());
  return (
    <div
      title={tool.name === COMPACTION_ACTIVITY ? reasonTitle(tool, t) : undefined}
      className={`grid min-h-10 min-w-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-2 py-0.5 ${
        standalone ? "chat-tool-activity px-1" : "border-t border-border/60 first:border-t-0"
      }`}
      aria-label={`${reason}, ${stateText}${duration ? `, ${duration}` : ""}`}
    >
      <ToolSourceIcon tool={tool} visual={visual} />
      <span className={`chat-tool-copy min-w-0 [overflow-wrap:anywhere] text-[13px] font-medium leading-5 ${
        state === "preparing" || state === "running" ? "chat-tool-copy-running" : ""
      }`}>
        {reason}
        {showSubject && <span className="font-normal text-text-muted" data-tool-subject> · {tool.subject}</span>}
      </span>
      <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-[10px] font-medium uppercase tracking-wide sm:text-[11px]">
        {showCompletion && state === "done" && (
          <span className="inline-flex text-green" title={stateText} aria-hidden="true">
            <CheckIcon />
          </span>
        )}
        {state === "failed" && (
          <span className="inline-flex items-center gap-1 chat-tool-failed-text">
            <FailureIcon />
            <span>{stateText}</span>
          </span>
        )}
        {state === "preparing" && argSizeLabel(tool.argBytes) && <span className="normal-case tabular-nums text-text-dim" data-tool-arg-size>{argSizeLabel(tool.argBytes)}</span>}
        {duration && <span className="text-text-dim">{duration}</span>}
      </span>
    </div>
  );
}

// Calls of one tool with the same reason ("Moving to today" ×25) fold into one
// row with a count; it opens to the items they acted on. One or two such calls
// stay as their own rows.
const REASON_GROUP_MIN = 3;
function ReasonGroupRow({
  group,
  registry,
  now,
  showCompletion,
  showDuration,
}: {
  group: ReasonGroup;
  registry: ToolVisualRegistry;
  now: number;
  showCompletion: boolean;
  showDuration: boolean;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const first = group.tools[0]!;
  const visual = useMemo(() => resolveToolVisual(first.name, registry), [first.name, registry]);
  const status = aggregateStatus(group.tools, t);
  const failed = group.tools.filter((tool) => visualState(tool) === "failed").length;
  const active = status.state === "running";
  const label = reasonLabel(first, t);
  return (
    <div className="border-t border-border/60 first:border-t-0" data-reason-group>
      <button
        type="button"
        className="grid min-h-10 w-full min-w-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-2 py-0.5 text-left hover:bg-bg-hover/60 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent"
        aria-expanded={open}
        onClick={() => setOpen((value) => !value)}
        aria-label={`${label}, ${group.tools.length}, ${status.text}`}
      >
        <ToolVisualIcon visual={visual} running={active} />
        <span className="flex min-w-0 items-center gap-2">
          <span className={`chat-tool-copy truncate text-[13px] font-medium leading-5 ${active ? "chat-tool-copy-running" : ""}`}>{label}</span>
          <span className="shrink-0 rounded-md bg-bg-hover px-1.5 text-[11px] font-medium tabular-nums text-text-muted" data-reason-count>{group.tools.length}</span>
        </span>
        <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-[10px] font-medium uppercase tracking-wide sm:text-[11px]">
          {failed > 0 && <span className="inline-flex items-center gap-1 chat-tool-failed-text"><FailureIcon /><span>{t("chat.panel.toolsFailedCount", { count: failed })}</span></span>}
          <ChevronIcon expanded={open} />
        </span>
      </button>
      {open && (
        <div className="grid min-w-0 pb-1 pl-9">
          {group.tools.map((tool) => tool.subject
            ? <SubjectRow key={tool.id} tool={tool} />
            : <ToolCallRow key={tool.id} tool={tool} registry={registry} now={now} showCompletion={showCompletion} showDuration={showDuration} />)}
        </div>
      )}
    </div>
  );
}

// One item a call acted on ("Pay rent"), listed under the row naming the run.
function SubjectRow({ tool }: { tool: ToolActivity }) {
  return (
    <div className="flex min-w-0 items-center gap-2 py-0.5 text-xs text-text-muted" data-tool-subject>
      <span className="min-w-0 truncate">{tool.subject}</span>
      {visualState(tool) === "failed" && <span className="inline-flex shrink-0 chat-tool-failed-text"><FailureIcon /></span>}
    </div>
  );
}

function ToolSourceIcon({
  tool,
  visual,
}: {
  tool: ToolActivity;
  visual: ToolVisual;
}) {
  const state = visualState(tool);
  return <ToolVisualIcon visual={visual} running={state === "running" || state === "preparing"} />;
}

export function ToolVisualIcon({ visual, running = false }: { visual: ToolVisual; running?: boolean }) {
  const canRenderImage = !!visual.iconUrl && /^(https?:|data:|\/)/.test(visual.iconUrl);
  return (
    <span
      className={`chat-tool-icon relative inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md bg-bg-hover text-text-muted ${running ? "chat-tool-icon-running" : ""}`}
      title={visual.label}
      aria-hidden="true"
    >
      {canRenderImage ? (
        <AppIcon
          src={visual.iconUrl}
          iconStyle={visual.iconStyle}
          name={visual.label}
          size="sm"
          framed={false}
          className="text-accent"
        />
      ) : (
        <ToolGlyphIcon glyph={visual.glyph} />
      )}
    </span>
  );
}

function ToolGlyphIcon({ glyph }: { glyph: ToolGlyph }) {
  const common = {
    viewBox: "0 0 24 24",
    width: 16,
    height: 16,
    fill: "none",
    stroke: "currentColor",
    strokeWidth: 1.8,
    strokeLinecap: "round" as const,
    strokeLinejoin: "round" as const,
  };
  if (glyph === "agent") return <svg {...common}><circle cx="12" cy="8" r="3"/><path d="M6.5 19c.8-3.4 2.6-5 5.5-5s4.7 1.6 5.5 5"/><path d="M18 6h3m-1.5-1.5v3"/></svg>;
  if (glyph === "chart") return <svg {...common}><path d="M4 19V9m6 10V5m6 14v-7m4 7H2"/></svg>;
  if (glyph === "document") return <svg {...common}><path d="M6 3h8l4 4v14H6z"/><path d="M14 3v5h5M9 13h6m-6 4h6"/></svg>;
  if (glyph === "globe") return <svg {...common}><circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c3 3.2 3 14.8 0 18M12 3c-3 3.2-3 14.8 0 18"/></svg>;
  if (glyph === "memory") return <svg {...common}><path d="M9 5a3 3 0 0 0-5 2.2A3.5 3.5 0 0 0 5 14v2a3 3 0 0 0 4 2.8M15 5a3 3 0 0 1 5 2.2A3.5 3.5 0 0 1 19 14v2a3 3 0 0 1-4 2.8M9 4v16m6-16v16M9 9h6m-6 6h6"/></svg>;
  if (glyph === "message") return <svg {...common}><path d="M4 5h16v11H9l-5 4z"/><path d="M8 9h8m-8 3h5"/></svg>;
  if (glyph === "search") return <svg {...common}><circle cx="10.5" cy="10.5" r="6.5"/><path d="m16 16 5 5"/></svg>;
  if (glyph === "compress") return <svg {...common}><path d="M4 9h16M4 15h16"/><path d="m9 3 3 3 3-3M9 21l3-3 3 3"/></svg>;
  if (glyph === "table") return <svg {...common}><rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 9h18M9 9v11"/></svg>;
  return <svg {...common}><path d="M14.7 6.3a4 4 0 0 0-5 5L4 17l3 3 5.7-5.7a4 4 0 0 0 5-5l-2.4 2.4-3-3z"/></svg>;
}

export function ChevronIcon({ expanded }: { expanded: boolean }) {
  return (
    <svg viewBox="0 0 20 20" className={`h-4 w-4 shrink-0 text-text-muted transition-transform ${expanded ? "rotate-180" : ""}`} fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true">
      <path d="m5 7.5 5 5 5-5" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export function CheckIcon() {
  return <svg viewBox="0 0 16 16" className="h-3.5 w-3.5" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><path d="m3 8.5 3 3 7-7" strokeLinecap="round" strokeLinejoin="round" /></svg>;
}

export function FailureIcon() {
  return <svg viewBox="0 0 16 16" className="h-3.5 w-3.5" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true"><path d="m4 4 8 8m0-8-8 8" strokeLinecap="round" /></svg>;
}
