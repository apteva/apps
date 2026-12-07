import type { Message, ToolActivity } from "./types";
import type { ChatTimelineItem } from "./toolActivityModel";

export interface PendingResponse {
  optimistic?: boolean;
  agentId?: number;
  threadId?: string;
  afterMessageId?: number;
  createdAt?: number;
}

// An acknowledgement tracks the whole response, not an LLM phase. Keep it
// for pause/send controls, but let visible calls own the progress indicator.
export function pendingResponsePhase(bubble: PendingResponse, activities: ToolActivity[], messages: Message[]): "thinking" | "preparing" | null {
  const userMessage = messages.find(message => message.id === bubble.afterMessageId);
  const since = userMessage?.role === "user" ? Date.parse(userMessage.created_at) : bubble.createdAt ?? Infinity;
  const relevant = activities.filter(activity => activity.agent_id === bubble.agentId
    && (!bubble.threadId || activity.thread_id === bubble.threadId));
  if (relevant.some(activity => activity.status === "running" && Date.parse(activity.started_at) >= since)) return null;
  return relevant.some(activity => Date.parse(activity.started_at) >= since) ? "preparing" : "thinking";
}

// Only an executing call owns the response indicator. Once its result lands,
// the next model step gets a Thinking row instead of a pulsing completed call.
export function responseToolGroup(response: PendingResponse, timeline: ChatTimelineItem[], messages: Message[]): string | undefined {
  const anchor = messages.find(message => message.id === response.afterMessageId);
  const since = !response.optimistic && anchor?.role === "user" ? Date.parse(anchor.created_at) : response.createdAt ?? Infinity;
  for (let i = timeline.length - 1; i >= 0; i--) {
    const item = timeline[i]!;
    const tools = item.kind === "toolGroup" ? item.tools : item.kind === "tool" ? [item.tool] : [];
    if (tools.some(tool => (tool.state === "running" || tool.state === "preparing")
      && tool.agentId === response.agentId
      && (!response.threadId || tool.threadId === response.threadId) && tool.startedAt >= since)) return item.key;
  }
}

// Keep a model wait in the current batch, without changing completed tool
// states. Never borrow a group across a newer message/stream or another turn.
export function responseWaitingToolGroup(response: PendingResponse, timeline: ChatTimelineItem[], messages: Message[]): string | undefined {
  const item = timeline.at(-1);
  // An open heading with no calls yet is the wait itself: its row shows it.
  if (item?.kind === "heading") {
    const anchor = messages.find(message => message.id === response.afterMessageId);
    const since = !response.optimistic && anchor?.role === "user" ? Date.parse(anchor.created_at) : response.createdAt ?? Infinity;
    const { heading } = item;
    return heading.agentId === response.agentId && (!response.threadId || heading.threadId === response.threadId)
      && heading.startedAt >= since ? item.key : undefined;
  }
  const tools = item?.kind === "toolGroup" ? item.tools : item?.kind === "tool" ? [item.tool] : [];
  if (!tools.length || tools.some(tool => tool.state === "running" || tool.state === "preparing")) return;
  const anchor = messages.find(message => message.id === response.afterMessageId);
  const since = !response.optimistic && anchor?.role === "user" ? Date.parse(anchor.created_at) : response.createdAt ?? Infinity;
  if (tools.some(tool => tool.agentId === response.agentId && (!response.threadId || tool.threadId === response.threadId) && tool.startedAt >= since)) return item!.key;
}

// How a waiting response's next check reads: a countdown within the hour,
// a clock time beyond it, and "due" once the timer has passed.
export type WaitCountdown = { kind: "in" | "at"; text: string } | { kind: "due" };
export function waitCountdown(wakeAt: number, now: number, clock: (at: Date) => string): WaitCountdown {
  const left = Math.ceil((wakeAt - now) / 1000);
  if (!Number.isFinite(left) || left <= 0) return { kind: "due" };
  if (left >= 3600) return { kind: "at", text: clock(new Date(wakeAt)) };
  return { kind: "in", text: `${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}` };
}

type WaitingKey = "chat.waitingIn" | "chat.waitingAt" | "chat.waitingDue";
// The label a wait shows, on its tool row or on a row of its own.
export function waitingText(wakeAt: number, now: number, t: (key: WaitingKey, params?: { time: string }) => string): string {
  const left = waitCountdown(wakeAt, now, at => at.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }));
  return left.kind === "due" ? t("chat.waitingDue") : t(left.kind === "in" ? "chat.waitingIn" : "chat.waitingAt", { time: left.text });
}
