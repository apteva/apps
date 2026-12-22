import type { ChatTimelineItem, TimelineHeading, ToolActivity } from "./toolActivityModel";

// Compact activity: a reply's work (thinking, tool calls, headings, helpers,
// waits) shows as one bubble with the current tool's icon and dots, for
// people who only need to know the agent is working. Detailed is the default.

export type ActivityDisplay = "detailed" | "compact";
/** The install setting; auto is compact for public conversations. */
export type InstallActivityDisplay = ActivityDisplay | "auto";
/** A conversation, widget, prop or viewer choice; default defers to the next level. */
export type ActivityDisplayChoice = "default" | ActivityDisplay;

export type CompactIcon = "tool" | "agent" | "none";
export type CompactLabel = "none" | "title";
export type CompactAfterReply = "hidden" | "steps" | "work";

export interface CompactActivityOptions {
  /** The current tool's app icon, the agent's mark, or no icon. */
  icon: CompactIcon;
  /** Dots only, or the activity title the agent wrote. */
  label: CompactLabel;
  /** Under the reply: nothing, a Show steps link, or the time worked. */
  afterReply: CompactAfterReply;
  /** Tap the bubble while the agent works to see the steps. */
  expandable: boolean;
}

/** GET /display-settings. */
export interface DisplaySettings {
  /** Who gets views an agent asks to open beside the chat. Absent before 0.51.0. */
  agent_views?: "operator" | "all" | "off";
  /** Long pastes fold into a block. Absent on sidecars before 0.52.0. */
  pasted_text?: boolean;
  message_status: boolean;
  activity: {
    display: InstallActivityDisplay;
    icon: CompactIcon;
    label: CompactLabel;
    after_reply: CompactAfterReply;
    expandable: boolean;
  };
}

export const DEFAULT_COMPACT_ACTIVITY: CompactActivityOptions = { icon: "tool", label: "none", afterReply: "hidden", expandable: true };

function pick<T extends string>(value: unknown, allowed: readonly T[]): T | undefined {
  return typeof value === "string" && (allowed as readonly string[]).includes(value) ? value as T : undefined;
}

export function activityDisplayChoice(value: unknown): ActivityDisplayChoice {
  return pick(value, ["detailed", "compact"] as const) ?? "default";
}

/** Widget settings and props use snake_case or camelCase; unknown values fall back. */
export function compactActivityOverrides(value: unknown): Partial<CompactActivityOptions> {
  if (!value || typeof value !== "object") return {};
  const raw = value as Record<string, unknown>;
  const out: Partial<CompactActivityOptions> = {};
  const icon = pick(raw.icon ?? raw.compact_icon, ["tool", "agent", "none"] as const);
  const label = pick(raw.label ?? raw.compact_label, ["none", "title"] as const);
  const afterReply = pick(raw.afterReply ?? raw.after_reply ?? raw.compact_after_reply, ["hidden", "steps", "work"] as const);
  const expandable = raw.expandable ?? raw.compact_expandable;
  if (icon) out.icon = icon;
  if (label) out.label = label;
  if (afterReply) out.afterReply = afterReply;
  if (typeof expandable === "boolean") out.expandable = expandable;
  return out;
}

/**
 * Which display a chat uses. The first level that chooses wins: the viewer or
 * embed (widget setting, React prop, Display menu), then the conversation,
 * then the install, where auto is compact for public conversations.
 */
export function resolveActivityDisplay({ choice, conversation, install, audience }: {
  choice?: ActivityDisplayChoice;
  conversation?: string;
  install?: InstallActivityDisplay;
  audience?: string;
}): ActivityDisplay {
  if (choice === "detailed" || choice === "compact") return choice;
  if (conversation === "detailed" || conversation === "compact") return conversation;
  if (install === "compact") return "compact";
  if (install === "auto") return audience === "public" ? "compact" : "detailed";
  return "detailed";
}

/** Install defaults, then the embed's own fields. */
export function resolveCompactOptions(install?: DisplaySettings["activity"], overrides?: Partial<CompactActivityOptions>): CompactActivityOptions {
  return {
    ...DEFAULT_COMPACT_ACTIVITY,
    ...compactActivityOverrides(install ? { ...install, afterReply: install.after_reply } : undefined),
    ...compactActivityOverrides(overrides),
  };
}

type WorkItem = Extract<ChatTimelineItem, { kind: "tool" | "toolGroup" | "heading" }>;

/** One stretch of an agent's work between its messages. */
export interface CompactWorkRun {
  key: string;
  agentId: number;
  items: WorkItem[];
  tools: ToolActivity[];
  /** The newest activity title in the run. */
  title?: string;
  /** The agent's next message or live reply, where the after-reply line goes. */
  replyKey?: string;
}

function workAgent(item: WorkItem): number {
  if (item.kind === "heading") return item.heading.agentId;
  if (item.kind === "tool") return item.tool.agentId;
  return item.tools.at(-1)?.agentId ?? item.heading?.agentId ?? 0;
}

function workTitle(item: WorkItem): TimelineHeading | undefined {
  return item.kind === "heading" ? item.heading : item.kind === "toolGroup" ? item.heading : undefined;
}

/**
 * Folds consecutive tool, tool-group and heading items of one agent into runs.
 * A run's reply is the same agent's next message or live text, unless a
 * person writes first.
 */
export function compactWorkRuns(timeline: readonly ChatTimelineItem[]): {
  runs: CompactWorkRun[];
  runByItem: Map<string, CompactWorkRun>;
  runsByReply: Map<string, CompactWorkRun[]>;
} {
  const runs: CompactWorkRun[] = [];
  const runByItem = new Map<string, CompactWorkRun>();
  const runsByReply = new Map<string, CompactWorkRun[]>();
  let current: CompactWorkRun | undefined;
  const open: CompactWorkRun[] = [];
  for (const item of timeline) {
    if (item.kind === "tool" || item.kind === "toolGroup" || item.kind === "heading") {
      const agentId = workAgent(item);
      if (!current || current.agentId !== agentId) {
        current = { key: `compact-${item.key}`, agentId, items: [], tools: [] };
        runs.push(current);
        open.push(current);
      }
      current.items.push(item);
      if (item.kind === "tool") current.tools.push(item.tool);
      if (item.kind === "toolGroup") current.tools.push(...item.tools);
      const title = workTitle(item)?.title?.trim();
      if (title) current.title = title;
      runByItem.set(item.key, current);
      continue;
    }
    current = undefined;
    if (item.kind === "message" && item.message.role === "user") { open.length = 0; continue; }
    const speaker = item.kind === "message" ? (item.message.role === "agent" ? item.message.agent_id : undefined)
      : item.kind === "stream" ? item.stream.agentId : undefined;
    if (speaker === undefined) continue;
    for (let i = open.length - 1; i >= 0; i--) {
      const run = open[i]!;
      if (run.agentId !== speaker) continue;
      run.replyKey = item.key;
      runsByReply.set(item.key, [...runsByReply.get(item.key) ?? [], run]);
      open.splice(i, 1);
    }
  }
  return { runs, runByItem, runsByReply };
}

/** The tool whose icon the bubble shows: the newest running call, else the newest call. */
export function compactFocusTool(tools: readonly ToolActivity[]): ToolActivity | undefined {
  let focus: ToolActivity | undefined;
  for (const tool of tools) {
    const live = tool.state === "running" || tool.state === "preparing";
    const focusLive = focus && (focus.state === "running" || focus.state === "preparing");
    if (!focus || (live && !focusLive) || (live === Boolean(focusLive) && tool.startedAt >= focus.startedAt)) focus = tool;
  }
  return focus;
}
