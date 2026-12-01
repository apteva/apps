// Timeline grouping ported from the dashboard toolActivityModel.
import type { Message as ChatMessageRow } from "./types";
export type ToolActivityState = "preparing" | "running" | "done" | "interrupted";

export interface ToolActivity {
  /** Stable first-seen UI identity. Never replaced when the core later
   * supplies a provider call id. */
  id: string;
  /** Provider/core correlation id, when available. */
  callId?: string;
  /** Agent/core that emitted the event. Required because room participants
   * can use the same thread name and provider call ID independently. */
  agentId: number;
  threadId: string;
  name: string;
  reason: string;
  state: ToolActivityState;
  /** Argument bytes written so far while the call is being prepared. */
  argBytes?: number;
  /** A preparing call whose arguments are complete; it runs when the model
   * finishes writing its other calls. */
  ready?: boolean;
  success?: boolean;
  durationMs?: number;
  startedAt: number;
  finishedAt?: number;
  /** The model response the call came from (live: the response being written). */
  requestId?: string;
  /** The item the call acted on, from its result. */
  subject?: string;
}

/** A heading the agent wrote over a run of its calls ("Rescheduling 81 todos"). */
export interface TimelineHeading {
  id: string;
  agentId: number;
  threadId: string;
  /** Calls from this model response belong under it. */
  requestId?: string;
  title: string;
  /** The agent's past-tense outcome, once it closed the heading. */
  result?: string;
  status: string;
  startedAt: number;
  finishedAt?: number;
  /** Read from the arguments the model is still writing. */
  live?: boolean;
}

// A heading recorded before Core reported its response id claims calls that
// started this long before it: Core dispatches the calls of one response
// together, and the heading's own record can land a moment after them.
const HEADING_START_SLACK_MS = 2000;

/** The heading a call belongs under: the one from its own model response,
 * else a heading of its thread that was open when the call started. */
export function headingForTool(tool: ToolActivity, headings: TimelineHeading[]): TimelineHeading | undefined {
  if (tool.requestId) {
    const own = headings.find(heading => heading.agentId === tool.agentId && heading.requestId === tool.requestId);
    if (own) return own;
  }
  let open: TimelineHeading | undefined;
  for (const heading of headings) {
    if (heading.live || heading.agentId !== tool.agentId || heading.threadId !== tool.threadId) continue;
    const slack = heading.requestId ? 0 : HEADING_START_SLACK_MS;
    if (tool.startedAt < heading.startedAt - slack) continue;
    if (heading.finishedAt !== undefined && tool.startedAt > heading.finishedAt) continue;
    if (!open || heading.startedAt >= open.startedAt) open = heading;
  }
  return open;
}

export interface ReasonGroup { key: string; reason: string; tools: ToolActivity[] }

/** Calls of one tool with the same reason ("Moving to today") form one group,
 * in the order the first of each appeared. */
export function groupToolsByReason(tools: ToolActivity[]): ReasonGroup[] {
  const groups = new Map<string, ReasonGroup>();
  for (const tool of tools) {
    const reason = tool.reason.trim();
    const key = `${tool.name}\u0000${reason}`;
    const group = groups.get(key);
    if (group) group.tools.push(tool);
    else groups.set(key, { key, reason, tools: [tool] });
  }
  return [...groups.values()];
}


export const MESSAGE_GROUP_GAP_MS = 5 * 60_000;
export const TIME_MARKER_GAP_MS = 15 * 60_000;
export interface TimelineStream { id: string; text: string; agentId?: number; startedAt: number }
export type ChatTimelineItem =
  | { kind: "stream"; key: string; ts: number; endTs: number; stream: TimelineStream }
  | { kind: "message"; key: string; ts: number; endTs: number; message: ChatMessageRow; compactBefore: boolean }
  | { kind: "tool"; key: string; ts: number; endTs: number; tool: ToolActivity }
  | { kind: "toolGroup"; key: string; ts: number; endTs: number; tools: ToolActivity[]; parallel: boolean; heading?: TimelineHeading }
  /** An open heading none of whose calls has arrived yet. */
  | { kind: "heading"; key: string; ts: number; endTs: number; heading: TimelineHeading }
  | { kind: "day"; key: string; ts: number }
  | { kind: "time"; key: string; ts: number };

type ContentTimelineItem = Exclude<ChatTimelineItem, { kind: "day" | "time" }>;

function localDayKey(timestamp: number): string {
  const date = new Date(timestamp);
  return `${date.getFullYear()}-${date.getMonth()}-${date.getDate()}`;
}

function toolsOverlap(tools: ToolActivity[]): boolean {
  if (tools.length < 2) return false;
  const sorted = [...tools].sort((a, b) => a.startedAt - b.startedAt);
  let latestFinish = sorted[0]!.finishedAt ?? Number.POSITIVE_INFINITY;
  for (let index = 1; index < sorted.length; index += 1) {
    const tool = sorted[index]!;
    if (tool.startedAt <= latestFinish) return true;
    latestFinish = Math.max(latestFinish, tool.finishedAt ?? Number.POSITIVE_INFINITY);
  }
  return false;
}

function headingOpen(heading: TimelineHeading): boolean {
  return heading.finishedAt === undefined && heading.status !== "done" && heading.status !== "failed";
}

// A model can write a heading and then spend a long time writing the calls
// under it: some providers send a response's calls only once it ends. The
// newest open heading of a thread with no calls yet stands as its own row
// until they arrive; the caller says which headings still have a live response.
function unclaimedOpenHeadings(tools: ToolActivity[], headings: TimelineHeading[], visible: (heading: TimelineHeading) => boolean): TimelineHeading[] {
  const claimed = new Set<string>();
  for (const tool of tools) {
    const heading = headingForTool(tool, headings);
    if (heading) claimed.add(heading.id);
  }
  const newest = new Map<string, TimelineHeading>();
  for (const heading of headings) {
    if (claimed.has(heading.id) || !headingOpen(heading) || !visible(heading)) continue;
    const key = `${heading.agentId}\u0000${heading.threadId}`;
    const current = newest.get(key);
    // The title read from the stream and the stored heading are one heading.
    const same = current && current.title === heading.title && current.live !== heading.live;
    if (!current || (same ? !heading.live : heading.startedAt > current.startedAt)) newest.set(key, heading);
  }
  return [...newest.values()];
}

export function buildChatTimeline(
  messages: ChatMessageRow[],
  tools: Iterable<ToolActivity>,
  now = Date.now(),
  streams: TimelineStream[] = [],
  headings: TimelineHeading[] = [],
  options: { openHeadingVisible?: (heading: TimelineHeading) => boolean } = {},
): ChatTimelineItem[] {
  type RawItem =
    | { kind: "stream"; ts: number; stream: TimelineStream }
    | { kind: "message"; ts: number; message: ChatMessageRow }
    | { kind: "tool"; ts: number; tool: ToolActivity }
    | { kind: "heading"; ts: number; heading: TimelineHeading };
  const toolList = [...tools];
  const openHeadings = options.openHeadingVisible && headings.length
    ? unclaimedOpenHeadings(toolList, headings, options.openHeadingVisible) : [];
  // A released queued message is shown just after the message that was last
  // when it reached the agent (placed_after), not when it was typed: the
  // reply it waited behind was saved later. Anchors may be placed too. Rows
  // are not cached by id: voice captions split one message into several rows.
  const byId = new Map<number, ChatMessageRow>();
  for (const message of messages) if (!byId.has(message.id)) byId.set(message.id, message);
  const messageTime = (message: ChatMessageRow, depth = 0): number => {
    const ts = message.presentation_at ?? (Date.parse(message.created_at) || 0);
    const anchor = message.placed_after ? byId.get(message.placed_after) : undefined;
    return anchor && depth < 32 ? Math.max(ts, messageTime(anchor, depth + 1) + 1) : ts;
  };
  const raw: RawItem[] = [
    ...streams.map(stream => ({kind: "stream" as const, ts: stream.startedAt, stream})),
    ...messages.map((message) => ({
      kind: "message" as const,
      ts: messageTime(message),
      message,
    })),
    ...toolList.map((tool) => ({ kind: "tool" as const, ts: tool.startedAt, tool })),
    ...openHeadings.map((heading) => ({ kind: "heading" as const, ts: heading.startedAt, heading })),
  ];
  raw.sort((a, b) => {
    if (a.ts !== b.ts) return a.ts - b.ts;
    if (a.kind !== b.kind) return a.kind === "message" ? -1 : 1;
    if (a.kind === "message" && b.kind === "message") return a.message.id - b.message.id;
    if (a.kind === "tool" && b.kind === "tool") return a.tool.id.localeCompare(b.tool.id);
    return 0;
  });

  const content: ContentTimelineItem[] = [];
  let pendingTools: ToolActivity[] = [];
  let pendingHeading: TimelineHeading | undefined;
  const flushTools = () => {
    if (pendingTools.length === 0) return;
    const first = pendingTools[0]!;
    content.push({
      kind: "toolGroup",
      key: `tool-group:${first.id}:${first.startedAt}`,
      ts: first.startedAt,
      endTs: Math.max(...pendingTools.map((tool) => tool.finishedAt || tool.startedAt)),
      tools: pendingTools,
      parallel: toolsOverlap(pendingTools),
      ...(pendingHeading ? { heading: pendingHeading } : {}),
    });
    pendingTools = [];
    pendingHeading = undefined;
  };

  for (const item of raw) {
    if (item.kind === "heading") {
      flushTools();
      content.push({kind:"heading", key:`open-heading:${item.heading.id}`, ts:item.ts, endTs:item.ts, heading:item.heading});
      continue;
    }
    if (item.kind === "stream") {
      flushTools();
      content.push({kind:"stream", key:`stream:${item.stream.id}`, ts:item.ts, endTs:item.ts, stream:item.stream});
      continue;
    }
    if (item.kind === "message") {
      flushTools();
      const previous = content[content.length - 1];
      const compactBefore =
        previous?.kind === "message" &&
        previous.message.role === item.message.role &&
        item.ts - previous.ts <= MESSAGE_GROUP_GAP_MS &&
        !previous.message.components?.length &&
        !item.message.components?.length;
      content.push({
        kind: "message",
        key: item.message.presentation_key ?? `message:${item.message.id}`,
        ts: item.ts,
        endTs: item.ts,
        message: item.message,
        compactBefore,
      });
      continue;
    }
    // Messages delimit tool groups: one round of calls between two messages
    // is one row. Time spent thinking or executing must not split it, and
    // neither does an activity heading: the heading labels the row, the
    // latest one when the round has several.
    const heading = headings.length ? headingForTool(item.tool, headings) : undefined;
    if (heading) pendingHeading = heading;
    pendingTools.push(item.tool);
  }
  flushTools();

  if (content.length === 0) return [];
  const dayKeys = new Set(content.map((item) => localDayKey(item.ts)));
  const showDayMarkers = dayKeys.size > 1 || !dayKeys.has(localDayKey(now));
  const timeline: ChatTimelineItem[] = [];
  let previousContent: ContentTimelineItem | undefined;
  for (const item of content) {
    const dayChanged = !previousContent || localDayKey(previousContent.ts) !== localDayKey(item.ts);
    if (dayChanged && showDayMarkers) {
      timeline.push({ kind: "day", key: `day:${localDayKey(item.ts)}`, ts: item.ts });
    } else if (previousContent && item.ts - previousContent.endTs >= TIME_MARKER_GAP_MS) {
      timeline.push({ kind: "time", key: `time:${item.key}`, ts: item.ts });
    }
    timeline.push(item);
    previousContent = item;
  }
  return timeline;
}

// Execution time excludes model preparation and freezes as soon as a result arrives.
export function toolDurationMs(tool: ToolActivity, now: number): number | undefined {
  if (tool.state === "running") return Math.max(0, now - tool.startedAt);
  if (Number.isFinite(tool.durationMs) && tool.durationMs! >= 0) return tool.durationMs;
  return tool.finishedAt !== undefined && Number.isFinite(tool.finishedAt)
    ? Math.max(0, tool.finishedAt - tool.startedAt) : undefined;
}

// Union the execution intervals: parallel calls must not double-count elapsed
// time, and gaps spent preparing subsequent calls are not tool execution.
export function toolGroupDurationMs(tools: ToolActivity[], now: number): number | undefined {
  const intervals = tools.flatMap(tool => {
    const duration = toolDurationMs(tool, now);
    return duration === undefined ? [] : [[tool.startedAt, tool.startedAt + duration]];
  }).sort((a, b) => a[0]! - b[0]!);
  if (!intervals.length) return undefined;
  let total = 0, end = -Infinity;
  for (const [start, finish] of intervals) {
    total += Math.max(0, finish! - Math.max(start!, end));
    end = Math.max(end, finish!);
  }
  return total;
}

export function isApprovalRequestTool(name: string): boolean {
  const normalized = name.trim().toLowerCase();
  return normalized === "conversations_request_approval" || normalized.endsWith("_conversations_request_approval");
}

// Also filter stored rows from older app versions that recorded internal tools.
export function isVisibleChatTool(name: string): boolean {
  const normalized = name.trim().toLowerCase();
  if (["", "search_tools", "send", "pace", "done", "wait", "think"].includes(normalized)) return false;
  // An activity heading is drawn as the heading over its calls, not as a row.
  if (normalized === "conversations_activity" || normalized.endsWith("_conversations_activity")) return false;
  // Naming the conversation shows as its new name in the sidebar and header.
  if (normalized === "conversations_update" || normalized.endsWith("_conversations_update")) return false;
  // Approval requests are represented by the durable approval card. Showing
  // their internal tool activity as a second transcript row duplicates the
  // decision UI and exposes an implementation detail to the operator.
  if (isApprovalRequestTool(normalized)) return false;
  // Core send reports between threads; reply sends and alerts already produce
  // a message or card. Other Conversations tools
  // (including attachment reads) belong in the shared activity timeline.
  return !["conversations_send", "conversations_alert", "channels_send", "channels_respond"].some(base =>
    normalized === base || normalized.endsWith(`_${base}`));
}
