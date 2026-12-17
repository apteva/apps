// Rules for the views kept beside a chat. Pure data in, pure data out: the
// component in cardWorkspace.tsx owns the DOM and the sidecar owns storage.
//
// One state per reader and conversation. It names views by opaque key and
// points at the message that carries each card. It never holds card props.

import type { Message } from "./types";

export type WorkspaceMode = "side-panel" | "floating";
export interface WorkspaceTab { key: string; message_id: number; index: number; by: "agent" | "user"; pinned?: boolean }
export interface WorkspaceState {
  tabs: WorkspaceTab[];
  active: string;
  mode: WorkspaceMode;
  /** Views the reader closed. An agent's request does not reopen them. */
  closed: string[];
  /** Agent requests already handled, as "<message id>:<component index>". */
  seen: string[];
}
/** What the sidecar returns: the saved state and the messages behind its tabs. */
export interface WorkspaceDocument { revision: number; state: unknown; messages?: Message[] }
/** An agent's request, read from components[].workspace on a message. */
export interface WorkspaceRequest { key: string; message_id: number; index: number; focus: boolean }
export type RequestOutcome = "ignored" | "focused" | "background" | "full";

/** Tabs an agent may fill. A reader can go past it by opening views by hand. */
export const TAB_LIMIT = 8;
const HARD_LIMIT = 32, CLOSED_LIMIT = 64, SEEN_LIMIT = 256;
const keyPattern = /^[0-9a-f]{64}$/, seenPattern = /^[0-9]{1,15}:[0-9]{1,2}$/;

export const emptyWorkspace = (): WorkspaceState => ({ tabs: [], active: "", mode: "side-panel", closed: [], seen: [] });
export const requestId = (messageId: number, index: number) => `${messageId}:${index}`;
export const hasTab = (state: WorkspaceState, key: string) => state.tabs.some(tab => tab.key === key);

/** Accepts whatever storage returns and keeps only what the rules allow. */
export function normalizeWorkspace(value: unknown): WorkspaceState {
  const out = emptyWorkspace();
  if (!value || typeof value !== "object") return out;
  const raw = value as Partial<Record<keyof WorkspaceState, unknown>>;
  const keys = new Set<string>();
  for (const tab of Array.isArray(raw.tabs) ? raw.tabs.slice(0, HARD_LIMIT) : []) {
    if (!tab || typeof tab !== "object") continue;
    const { key, message_id, index, by, pinned } = tab as Record<string, unknown>;
    if (typeof key !== "string" || !keyPattern.test(key) || keys.has(key)) continue;
    if (!Number.isSafeInteger(message_id) || (message_id as number) <= 0) continue;
    const position = Number.isSafeInteger(index) && (index as number) >= 0 && (index as number) < 20 ? index as number : 0;
    keys.add(key);
    out.tabs.push({ key, message_id: message_id as number, index: position, by: by === "agent" ? "agent" : "user", ...(pinned === true ? { pinned: true } : {}) });
  }
  out.active = typeof raw.active === "string" && keys.has(raw.active) ? raw.active : out.tabs[0]?.key ?? "";
  out.mode = raw.mode === "floating" ? "floating" : "side-panel";
  out.closed = (Array.isArray(raw.closed) ? raw.closed : []).filter((key): key is string => typeof key === "string" && keyPattern.test(key) && !keys.has(key)).slice(-CLOSED_LIMIT);
  out.seen = (Array.isArray(raw.seen) ? raw.seen : []).filter((id): id is string => typeof id === "string" && seenPattern.test(id)).slice(-SEEN_LIMIT);
  return out;
}

/** The reader acted before their saved views arrived: what they just did
 * stands, and the saved tabs they did not touch stay open behind it. */
export function mergeLoaded(local: WorkspaceState, saved: WorkspaceState): WorkspaceState {
  const open = new Set(local.tabs.map(tab => tab.key)), closed = new Set(local.closed);
  // When both together pass the limit, the saved tabs give way, oldest first.
  const kept = saved.tabs.filter(tab => !open.has(tab.key) && !closed.has(tab.key));
  const room = Math.max(0, HARD_LIMIT - local.tabs.length);
  return normalizeWorkspace({
    tabs: [...kept.slice(kept.length - Math.min(room, kept.length)), ...local.tabs],
    active: local.active || saved.active,
    mode: local.mode,
    closed: [...new Set([...saved.closed, ...local.closed])],
    seen: [...new Set([...saved.seen, ...local.seen])],
  });
}

/** Oldest first: an unpinned tab the agent opened, then (for the reader's own
 * opens only) an unpinned tab the reader opened. The front tab is never taken. */
function evictable(state: WorkspaceState, keep: string, forReader: boolean): string {
  const free = state.tabs.filter(tab => !tab.pinned && tab.key !== keep && tab.key !== state.active);
  return (free.find(tab => tab.by === "agent") ?? (forReader ? free[0] : undefined))?.key ?? "";
}
const without = (state: WorkspaceState, key: string) => state.tabs.filter(tab => tab.key !== key);

/** The reader opens a view by hand, or brings its tab to the front. */
export function openByUser(state: WorkspaceState, source: { key: string; message_id: number; index: number }, mode?: WorkspaceMode): WorkspaceState {
  let tabs = state.tabs;
  if (!hasTab(state, source.key)) {
    if (tabs.length >= TAB_LIMIT) {
      const drop = evictable(state, source.key, true) || (tabs.length >= HARD_LIMIT ? tabs[0].key : "");
      if (drop) tabs = tabs.filter(tab => tab.key !== drop);
    }
    tabs = [...tabs, { key: source.key, message_id: source.message_id, index: source.index, by: "user" }];
  }
  return { ...state, tabs, active: source.key, mode: mode ?? state.mode, closed: state.closed.filter(key => key !== source.key) };
}

export function selectTab(state: WorkspaceState, key: string): WorkspaceState {
  return hasTab(state, key) && state.active !== key ? { ...state, active: key } : state;
}

/** The reader closes a tab. The agent cannot open it again; the reader can. */
export function closeTab(state: WorkspaceState, key: string): WorkspaceState {
  const at = state.tabs.findIndex(tab => tab.key === key);
  if (at < 0) return state;
  const tabs = without(state, key);
  const active = state.active === key ? (tabs[at] ?? tabs[at - 1])?.key ?? "" : state.active;
  return { ...state, tabs, active, closed: [...state.closed.filter(item => item !== key), key].slice(-CLOSED_LIMIT) };
}

/** A pinned tab is never closed to make room for another. */
export function setPinned(state: WorkspaceState, key: string, pinned: boolean): WorkspaceState {
  return { ...state, tabs: state.tabs.map(tab => tab.key === key ? (pinned ? { ...tab, pinned: true } : { key: tab.key, message_id: tab.message_id, index: tab.index, by: tab.by }) : tab) };
}

export function setMode(state: WorkspaceState, mode: WorkspaceMode): WorkspaceState {
  return state.mode === mode ? state : { ...state, mode };
}

/** An agent asked for a view to open. Each request is handled once per reader.
 * focusAllowed is false while the reader's own tab choice still stands. */
export function applyRequest(state: WorkspaceState, request: WorkspaceRequest, focusAllowed: boolean): { state: WorkspaceState; outcome: RequestOutcome } {
  const id = requestId(request.message_id, request.index);
  if (state.seen.includes(id)) return { state, outcome: "ignored" };
  const seen = [...state.seen, id].slice(-SEEN_LIMIT);
  if (state.closed.includes(request.key)) return { state: { ...state, seen }, outcome: "ignored" };
  const front = request.focus && focusAllowed;
  if (hasTab(state, request.key)) {
    const active = front ? request.key : state.active;
    return { state: { ...state, seen, active }, outcome: active === request.key ? "focused" : "background" };
  }
  let tabs = state.tabs;
  if (tabs.length >= TAB_LIMIT) {
    const drop = evictable(state, request.key, false);
    if (!drop) return { state: { ...state, seen }, outcome: "full" };
    tabs = tabs.filter(tab => tab.key !== drop);
  }
  tabs = [...tabs, { key: request.key, message_id: request.message_id, index: request.index, by: "agent" }];
  const active = front || !state.active ? request.key : state.active;
  return { state: { ...state, tabs, active, seen }, outcome: active === request.key ? "focused" : "background" };
}

/** Who gets agent-opened views. The install decides; a host may force it. */
export type AgentViewsChoice = "default" | "on" | "off";
export function agentViewsEnabled(input: { choice?: AgentViewsChoice; install?: string; audience?: string }): boolean {
  if (input.choice === "on") return true;
  if (input.choice === "off") return false;
  if (input.install === "off") return false;
  if (input.install === "all") return true;
  return input.audience !== "public";
}
