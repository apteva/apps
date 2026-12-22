import {useReplySuggestion} from "./replySuggestion";
import { QueuedMessages } from "./QueuedMessages";
import { useConversationHost, type ConversationHost } from "./hostUI";
import { voiceTranscriptMessages } from "./voiceTranscript";
import { ThreadActionRow } from "./threadActions";
import { MessageComponents } from "./messageComponents";
import {useAgentViewsChoice, useCardConversation, useCardWorkspaceLayout, WorkspaceRestoredCards} from "./cardWorkspace";
import {agentViewsEnabled} from "./cardWorkspaceModel";
export { ApprovalCard, ReportCard, AlertCard } from "./legacyCards";
import { GLYPH_APPROVAL, GLYPH_INFO } from "./legacyCards";
import { useComposerAttachments, type ComposerOptions } from "./composer";
import { UserMessageText } from "./pastedText";
import { errorText, isTooLarge, kilobytes, MESSAGE_TEXT_LIMIT, pastedBytes, textBytes, wasRefused } from "./pastedTextModel";
import type { SendMessage } from "./client";
import { splitActivityPaint } from "./toolActivityPaint";
import type { ResponseProgress } from "./types";
import { pendingResponsePhase, responseToolGroup, responseWaitingToolGroup, waitingText } from "./responseActivity";
import { ChatOpenHeading, ChatToolActivity } from "./ToolActivity";
import { spawnKey, workerUnfinished } from "./WorkerCard";
import { HelperDetail, HelperDetailContext, HelperGroup, TurnWorkFooter, turnWork, useHelperDetail, useHelperDetailHost, type HelperDetailHost } from "./HelperGroup";
import { AgentWorkSection } from "./AgentWork";
import { buildChatTimeline, isVisibleChatTool, type TimelineHeading, type ToolActivity as TimelineTool } from "./toolActivityModel";
import { toChatToolActivity, toTimelineHeading, useToolVisualRegistry } from "./toolActivityAdapter";
import { useCodeBlockLabels, useConversationLocalization, type ConversationLocalization, type ConversationMessageKey, type ConversationMessageParams } from "./i18n";
import { AttachmentContent, reportSectionsText } from "./messageContent";
// ConversationsPanel — chat + inbox for the conversations app.
//
// The chat column is a faithful port of the dashboard Chat page's UX:
// conversation sidebar with unread badges, transcript with typed cards
// (approval / report / alert), an idempotent composer, SSE live rows
// PLUS ephemeral streaming bubbles on the named `stream` SSE channel
// (token text when the platform's telemetry bridge is on, phase frames
// otherwise — the panel renders either without knowing which), and a
// 5s REST reconcile poll as the transport backstop.
//
// The inbox tab is the priority view over the same rows: approvals
// first, alerts by severity, then reports, plus the per-agent status
// strip. Acting on a card anywhere updates every surface — same row.
//
// House rules: dashboard theme tokens only (bg-bg / text-text-muted /
// border-border / …), inline SVG glyphs in currentColor, no emojis,
// no arbitrary Tailwind values. Built by
// `bun run scripts/build-panels.ts --app conversations`.

import { Fragment, forwardRef, useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type ComponentType, type ReactNode } from "react";
import { renderSafeMarkdown } from "./markdown";
import ConversationChatView from "./ConversationChatView";
import { VoiceControls } from "./voiceControls";
import { useHostPageContext } from "./context";
import { PageContextChip, useMessagePageContext } from "./pageContext";
import { isSoftBreakMetadata, softBreakMessageInput } from "./softBreak";
import { composerRequestId, type ComposerInsertOptions, type ComposerInsertResult, type ComposerSuggestion, type ConversationComposerHandle } from "./composerHost";

import { useConversationAPI } from "./context";
import type { ConversationsClient } from "./client";

// closeOpenMarkdown closes unterminated bold/inline-code/fence/link
// tokens so a partial mid-stream render doesn't flicker while the
// closing pair is still arriving (dashboard ChatPanel's guard).
function closeOpenMarkdown(s: string): string {
  const fence = (s.match(/```/g) || []).length;
  let out = s;
  if (fence % 2 === 1) return out + "\n```";
  const noFences = out.replace(/```[\s\S]*?```/g, "");
  const ticks = (noFences.match(/`/g) || []).length;
  if (ticks % 2 === 1) out += "`";
  const bold = (out.match(/\*\*/g) || []).length;
  if (bold % 2 === 1) out += "**";
  if (/\[[^\]]*\]\([^)]*$/.test(out)) out += ")";
  return out;
}

// ─── types (mirror the app's wire shapes) ────────────────────────────

export interface NativePanelProps extends ConversationLocalization {
  host?: ConversationHost;
  agentAvatars?: AgentAvatarMode;
 composer?:ComposerOptions;
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
  workspaceRail?: ComponentType<WorkspaceRailProps>;
  welcomeText?: string;
  suggestions?: ComposerSuggestion[];
  contextLabel?: string;
  onContextCleared?: (context: import("./pageContext").PageContext) => void;
}

export interface WorkspaceRailProps {
  projectId: string;
  agentId?: number;
  threadId?: string;
  context?: {
    app: string;
    kind: string;
    id: string;
  };
  children: ReactNode;
}

import { agentAvatarMode, showsAgentAvatar, ConversationIdentity, type AgentAvatarMode } from "./agentAppearance";
import { mergeMessageReceipts, messageStatusLine } from "./messageStatus";
import { CompactActivityBubble, CompactStepsLink, useDisplaySettings } from "./CompactActivity";
import { activityDisplayChoice, compactFocusTool, compactWorkRuns, resolveActivityDisplay, resolveCompactOptions, type ActivityDisplayChoice, type CompactActivityOptions, type CompactWorkRun } from "./compactActivityModel";
import type { Conversation, Message, StreamFrame, InboxPage, InboxItem, UnreadEntry, AgentInfo, ChangePage, MessageDelivery, MessageReceipt, ToolActivity, ConversationWorker, ActivityHeading } from "./types";
import { ConversationActivityIndicator, ConversationUnreadIndicator, shouldShowConversationUnreadIndicator, useConversationActivity } from "./conversationActivity";
export type { Conversation, Message } from "./types";

// Pickers only offer agents that hold this app's MCP — an unattached
// agent has no conversations_send and can never reply. When no agent
// reports attached (an older server without the binding annotation, or
// genuinely nothing bound) we cannot tell the two apart, so fall back
// to the full list and let the dialog show a caveat instead of a
// dead-end empty picker.
function selectableAgents(agents: AgentInfo[] | null): {
  list: AgentInfo[];
  bindingKnown: boolean;
} {
  const all = agents ?? [];
  const attached = all.filter((a) => a.attached);
  return attached.length > 0
    ? { list: attached, bindingKnown: true }
    : { list: all, bindingKnown: false };
}

interface AgentModelInfo {
  agent_id: number;
  // The thread this conversation is bound to for the agent: "main" or its
  // own chat-<id> thread. Empty before the first message reaches it.
  thread_id?: string;
  // The provider/model behind the agent's latest reply here that recorded one.
  last_reply?: { provider?: string; model: string };
  reply_thread_id?: string;
  replied_at?: string;
}

interface ParticipantsInfo {
  agent_ids: number[];
  lead_agent_id: number;
  agents?: AgentModelInfo[];
}

interface TelegramConnectionView {
  connection_id: number;
  name: string;
  status: string;
  project_id: string;
  enabled: boolean;
  bot_id?: string;
  bot_username?: string;
  webhook_url?: string;
  webhook_status?: "healthy" | "drifted" | "error";
  pending_update_count?: number;
  last_webhook_error?: string;
  original_bot_name?: string;
  auto_name_enabled: boolean;
  synced_agent_id?: number;
  synced_bot_name?: string;
  name_sync_error?: string;
  routed_agent_count: number;
  response_feedback: "live" | "typing" | "off";
}

interface TelegramBindingView {
  id: string;
  connection_id: number;
  project_id: string;
  conversation_id: string;
  conversation_title?: string;
  audience?: string;
  chat_id: string;
  chat_type?: string;
  chat_title?: string;
  chat_username?: string;
  require_mention: boolean;
  access_mode: string;
  allowed_user_ids: number[];
  created_at: string;
}

interface TelegramIntakePolicy {
  transport: string;
  connection_id: number;
  project_id: string;
  mode: "pairing" | "public" | "closed";
  default_agent_id: number;
  default_title: string;
  require_group_mention: boolean;
}

interface TelegramAccessRequest {
  id: string;
  connection_id: number;
  external_chat_id: string;
  external_user_id: string;
  chat_type: string;
  display_name: string;
  username?: string;
  chat_title?: string;
  pairing_code: string;
  expires_at: string;
}

// ─── fetch helpers ───────────────────────────────────────────────────

export function agentScopedPath(path: string, instanceId?: number): string {
  if (instanceId === undefined) return path;
  return `${path}${path.includes("?") ? "&" : "?"}agent_id=${encodeURIComponent(instanceId)}`;
}

// useMediaQuery mirrors the dashboard hook of the same name — the
// context column gates on JS matchMedia (1024px, the lg breakpoint)
// because the compiled stylesheet only carries the responsive classes
// the dashboard itself uses.
function useMediaQuery(query: string): boolean {
  const [matches, setMatches] = useState(
    () => typeof window !== "undefined" && window.matchMedia(query).matches,
  );
  useEffect(() => {
    const mql = window.matchMedia(query);
    const onChange = () => setMatches(mql.matches);
    mql.addEventListener("change", onChange);
    setMatches(mql.matches);
    return () => mql.removeEventListener("change", onChange);
  }, [query]);
  return matches;
}

function newClientMessageId(): string {
  return `panel-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}

function Glyph({ d, size = 16 }: { d: string; size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d={d} />
    </svg>
  );
}

const GLYPH_CHAT =
  "M21 11.5a8.38 8.38 0 0 1-.9 3.8 8.5 8.5 0 0 1-7.6 4.7 8.38 8.38 0 0 1-3.8-.9L3 21l1.9-5.7a8.38 8.38 0 0 1-.9-3.8 8.5 8.5 0 0 1 4.7-7.6 8.38 8.38 0 0 1 3.8-.9h.5a8.48 8.48 0 0 1 8 8v.5z";
const GLYPH_INBOX =
  "M22 12h-6l-2 3h-4l-2-3H2 M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z";
const GLYPH_ALERT =
  "M12 9v4 M12 17h.01 M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z";
const GLYPH_CHECK = "M20 6 9 17l-5-5";
const GLYPH_X = "M18 6 6 18 M6 6l12 12";
const GLYPH_REPORT =
  "M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z M14 2v6h6 M16 13H8 M16 17H8 M10 9H8";
const GLYPH_PLUS = "M12 5v14 M5 12h14";
const GLYPH_MORE = "M12 12h.01 M19 12h.01 M5 12h.01";
const GLYPH_ARCHIVE = "M21 8v13H3V8 M1 3h22v5H1z M10 12h4";
const GLYPH_TRASH =
  "M3 6h18 M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6 M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2";
const GLYPH_RESTORE = "M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8 M3 3v5h5";
const GLYPH_BACK = "M15 18l-6-6 6-6";

// PublicTag marks conversations whose human side is a product's end
// users (site chatbot visitors behind a gateway) rather than
// operators. Inbox items are structurally refused there.
function PublicTag() {
  const { t } = useConversationLocalization();
  return (
    <span className="px-1.5 py-0.5 rounded text-xs bg-accent/15 border border-accent/30 text-accent shrink-0">
      {t("chat.public")}
    </span>
  );
}

// ─── typed cards ─────────────────────────────────────────────────────

function MessageCards({message,onAction,projectId}: {message:Message;onAction:(id:number,action:string,note:string)=>Promise<void>;projectId?:string}) {
 return <MessageComponents message={message} onApprovalAction={onAction} projectId={projectId}/>;
}

// ─── streaming bubble + thinking (dashboard ChatPanel visuals) ───────

// StreamingBubble renders in-progress token text exactly like the
// dashboard: a full-width markdown message growing in place, with
// half-open markdown tokens closed so the render doesn't flicker.
function StreamingBubble({ text }: { text: string }) {
  const codeLabels = useCodeBlockLabels();
  const html = useMemo(() => renderSafeMarkdown(closeOpenMarkdown(text), codeLabels), [text, codeLabels]);
  return (
    <div className="min-w-0 shrink-0">
      <div
        className="chat-md text-text text-[15px] sm:text-sm break-words leading-relaxed"
        dangerouslySetInnerHTML={{ __html: html }}
      />
    </div>
  );
}

// ThinkingMessagePlaceholder is the dashboard's thinking row — the
// animated chat-thinking-dots (class from the dashboard stylesheet)
// with the label, occupying transcript space like a message.
function ThinkingMessagePlaceholder({ preparing = false, helpers = 0 }: { preparing?: boolean; helpers?: number }) {
  const { t } = useConversationLocalization();
  if (helpers > 0 && !preparing) return (
    <div
      className="grid min-h-[42px] min-w-0 shrink-0 grid-cols-[1.9rem_minmax(0,1fr)_auto] items-center gap-2 px-1 py-0.5"
      role="status"
      aria-live="polite"
      aria-label={t("worker.waitingHelpersLabel", { count: helpers })}
      data-waiting-helpers={helpers}
    >
      <span className="chat-thinking-dots inline-flex h-7 w-7 shrink-0 items-center justify-center gap-1" aria-hidden="true"><span /><span /><span /></span>
      <span className="text-[13px] leading-5 text-text-muted">{t("worker.waitingHelpers", { count: helpers })}</span>
      <span className="h-4 w-4 shrink-0" aria-hidden="true" />
    </div>
  );
  return (
    <div
      className="grid min-h-[42px] min-w-0 shrink-0 grid-cols-[1.9rem_minmax(0,1fr)_auto] items-center gap-2 px-1 py-0.5"
      role="status"
      aria-live="polite"
      aria-label={t(preparing ? "chat.panel.startingResponse" : "chat.thinkingLabel")}
    >
      <span
        className="chat-thinking-dots inline-flex h-7 w-7 shrink-0 items-center justify-center gap-1"
        aria-hidden="true"
      >
        <span />
        <span />
        <span />
      </span>
      <span className="text-[13px] leading-5 text-text-muted">{t(preparing ? "chat.panel.startingResponse" : "chat.thinking")}</span>
      <span className="h-4 w-4 shrink-0" aria-hidden="true" />
    </div>
  );
}

// The agent paced on a timer before its final reply, typically to let a
// background run finish: it is idle until wakeAt, then carries on here.
function WaitingMessagePlaceholder({ wakeAt }: { wakeAt: number }) {
  const { t } = useConversationLocalization();
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  const label = waitingText(wakeAt, now, t);
  return (
    <div
      className="grid min-h-[42px] min-w-0 shrink-0 grid-cols-[1.9rem_minmax(0,1fr)_auto] items-center gap-2 px-1 py-0.5"
      role="status"
      aria-live="off"
      aria-label={label}
      data-response-waiting=""
    >
      <span className="inline-flex h-7 w-7 shrink-0 items-center justify-center text-text-muted" aria-hidden="true">
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/></svg>
      </span>
      <span className="text-[13px] leading-5 text-text-muted">{label}</span>
      <span className="h-4 w-4 shrink-0" aria-hidden="true" />
    </div>
  );
}

// ─── dialogs ─────────────────────────────────────────────────────────

// Overlay is a lightweight port of the dashboard's Modal shell: same
// blurred backdrop and card, Escape + click-outside close, no portal
// (the panel already lives in the page document).
function Overlay({
  open,
  onClose,
  ariaLabel,
  children,
}: {
  open: boolean;
  onClose: () => void;
  ariaLabel: string;
  children: React.ReactNode;
}) {
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, onClose]);
  if (!open) return null;
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4" onClick={onClose}>
      <div className="absolute inset-0 bg-bg/80 backdrop-blur-sm" />
      <div
        role="dialog"
        aria-modal="true"
        aria-label={ariaLabel}
        className="relative bg-bg-card border border-border rounded-lg shadow-lg w-full max-w-md max-h-full overflow-hidden flex flex-col"
        onClick={(e) => e.stopPropagation()}
      >
        {children}
      </div>
    </div>
  );
}

// NewConversationDialog is the panel's port of the dashboard's
// NewConversationModal: agent multi-select with filter, lead radio when
// more than one, optional title.
export function NewConversationDialog({
  open,
  projectId,
  agents,
  agentsError,
  onClose,
  onCreated,
}: {
  open: boolean;
  projectId: string;
  agents: AgentInfo[] | null;
  agentsError: string;
  onClose: () => void;
  onCreated: (conversation: Conversation) => void;
}) {
  const { t } = useConversationLocalization();
  const { conversationsClient, apiGet, apiPost, apiPatch, apiDelete } = useConversationAPI();
  const [selected, setSelected] = useState<number[]>([]);
  const [leadId, setLeadId] = useState<number | null>(null);
  const [title, setTitle] = useState("");
  const [filter, setFilter] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const { list: selectable, bindingKnown } = useMemo(() => selectableAgents(agents), [agents]);
  const visible = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return q ? selectable.filter((a) => a.name.toLowerCase().includes(q)) : selectable;
  }, [selectable, filter]);

  const reset = () => {
    setSelected([]);
    setLeadId(null);
    setTitle("");
    setFilter("");
    setError("");
  };

  const close = () => {
    if (saving) return;
    reset();
    onClose();
  };

  const toggle = (agentId: number) => {
    setSelected((current) => {
      const next = current.includes(agentId)
        ? current.filter((id) => id !== agentId)
        : [...current, agentId];
      setLeadId((lead) => (next.length === 0 ? null : lead && next.includes(lead) ? lead : next[0]!));
      return next;
    });
  };

  const create = async () => {
    if (selected.length === 0 || saving) return;
    setSaving(true);
    setError("");
    try {
      const conversation = await apiPost<Conversation>("/chats", {
        agent_ids: selected,
        lead_agent_id: leadId ?? selected[0],
        title: title.trim() || undefined,
        audience: "operator",
        project_id: projectId,
      }, projectId);
      reset();
      onCreated(conversation);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Overlay open={open} onClose={close} ariaLabel={t("chat.new")}>
      <div className="flex items-center justify-between border-b border-border px-4 py-3">
        <h2 className="text-sm font-semibold text-text">{t("chat.new")}</h2>
        <button
          type="button"
          onClick={close}
          className="inline-flex h-8 w-8 items-center justify-center rounded text-text-muted hover:bg-bg-input hover:text-text"
          aria-label={t("common.close")}
        >
          <Glyph d={GLYPH_X} size={14} />
        </button>
      </div>
      <div className="space-y-4 overflow-auto p-4">
        <label className="block">
          <span className="mb-1 block text-xs uppercase text-text-muted">{t("common.title")}</span>
          <input
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            placeholder={t("common.optional")}
            className="w-full rounded border border-border bg-bg-input px-3 py-2 text-sm text-text focus:border-accent focus:outline-none"
          />
        </label>
        <div>
          <div className="mb-1 text-xs uppercase text-text-muted">{t("common.agents")}</div>
          {agents === null && !agentsError ? (
            <p className="text-xs text-text-dim">{t("chat.loadingAgents")}</p>
          ) : agentsError ? (
            <p className="text-xs text-error">{agentsError}</p>
          ) : selectable.length === 0 ? (
            <p className="text-xs text-text-dim">{t("chat.noAgents")}</p>
          ) : (
            <>
              {!bindingKnown && (
                <p className="mb-2 text-xs text-text-dim">
                  {t("chat.attachAppHint")}
                </p>
              )}
              <input
                value={filter}
                onChange={(e) => setFilter(e.target.value)}
                placeholder={t("chat.searchAgents")}
                className="mb-2 w-full rounded border border-border bg-bg-input px-3 py-2 text-sm text-text focus:border-accent focus:outline-none"
              />
              <div className="max-h-56 divide-y divide-border overflow-y-auto rounded border border-border">
                {visible.map((agent) => {
                  const checked = selected.includes(agent.id);
                  return (
                    <div key={agent.id} className="flex items-center gap-3 px-3 py-2 hover:bg-bg-input">
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => toggle(agent.id)}
                        className="h-4 w-4"
                        aria-label={agent.name}
                      />
                      <button type="button" onClick={() => toggle(agent.id)} className="min-w-0 flex-1 text-left">
                        <span className="block truncate text-sm text-text">{agent.name}</span>
                        <span className="block text-xs text-text-muted">#{agent.id} · {agent.status}</span>
                      </button>
                      {selected.length > 1 && checked && (
                        <label className="flex items-center gap-1 text-xs text-text-muted">
                          <input
                            type="radio"
                            name="conversations-lead-agent"
                            checked={leadId === agent.id}
                            onChange={() => setLeadId(agent.id)}
                          />
                          {t("chat.lead")}
                        </label>
                      )}
                    </div>
                  );
                })}
              </div>
            </>
          )}
        </div>
        {error && <p className="text-xs text-error">{error}</p>}
      </div>
      <div className="flex justify-end gap-2 border-t border-border px-4 py-3">
        <button
          type="button"
          onClick={close}
          className="rounded border border-border px-3 py-1.5 text-xs text-text-muted hover:bg-bg-input hover:text-text"
        >
          {t("common.cancel")}
        </button>
        <button
          type="button"
          onClick={create}
          disabled={selected.length === 0 || saving}
          className="rounded bg-accent px-3 py-1.5 text-xs font-semibold text-bg disabled:opacity-40"
        >
          {saving ? t("common.creating") : t("common.create")}
        </button>
      </div>
    </Overlay>
  );
}

// DetailsDialog ports the dashboard's ConversationDetails: rename,
// participant roster (lead fixed), archive, and delete behind an
// explicit confirm step.
export function DetailsDialog({
  open,
  conversation,
  agents,
  onClose,
  onChanged,
  onRemoved,
  emptyMessage,
  showAvatars = false,
}: {
  showAvatars?: boolean;
  open: boolean;
  conversation: Conversation;
  agents: AgentInfo[] | null;
  onClose: () => void;
  onChanged: () => void;
  onRemoved: () => void;
  emptyMessage?: string;
}) {
  const { t } = useConversationLocalization();
  const { conversationsClient, apiGet, apiPost, apiPatch, apiDelete } = useConversationAPI();
  const [title, setTitle] = useState(conversation.title);
  const [directive, setDirective] = useState(conversation.directive || "");
  const [activity, setActivity] = useState<string>(conversation.activity_display || "");
  const displaySettings = useDisplaySettings(conversationsClient);
  const installActivity = resolveActivityDisplay({ install: displaySettings?.activity?.display, audience: conversation.audience });
  const [participants, setParticipants] = useState<ParticipantsInfo | null>(null);
  const [addAgentId, setAddAgentId] = useState("");
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) return;
    setTitle(conversation.title);
    setDirective(conversation.directive || "");
    setActivity(conversation.activity_display || "");
    setAddAgentId("");
    setConfirmDelete(false);
    setError("");
    apiGet<ParticipantsInfo>(`/participants?id=${encodeURIComponent(conversation.id)}`, conversation.project_id).then(
      setParticipants,
      (err) => setError(err instanceof Error ? err.message : String(err)),
    );
  }, [open, conversation.id, conversation.title, conversation.directive, conversation.activity_display]);

  const agentName = (id: number) =>
    agents?.find((a) => a.id === id)?.name || t("chat.agentName", { id: String(id) });
  // Same scoping as the new-conversation picker: only agents holding
  // this app's MCP can participate usefully.
  const available = useMemo(
    () =>
      selectableAgents(agents).list.filter(
        (a) => !(participants?.agent_ids ?? []).includes(a.id),
      ),
    [agents, participants],
  );

  const run = async (operation: () => Promise<void>) => {
    if (saving) return;
    setSaving(true);
    setError("");
    try {
      await operation();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  const saveTitle = () => {
    const next = title.trim();
    if (!next || next === conversation.title) return;
    void run(async () => {
      await apiPatch(`/chats?id=${encodeURIComponent(conversation.id)}`, { title: next }, conversation.project_id);
      onChanged();
    });
  };

  const saveDirective = () => {
    const next = directive.trim();
    if (next === (conversation.directive || "")) return;
    void run(async () => {
      await apiPatch(`/chats?id=${encodeURIComponent(conversation.id)}`, { directive: next }, conversation.project_id);
      onChanged();
    });
  };

  const saveActivity = (next: string) => {
    const previous = activity;
    setActivity(next);
    void run(async () => {
      try {
        await apiPatch(`/chats?id=${encodeURIComponent(conversation.id)}`, { activity_display: next }, conversation.project_id);
      } catch (err) {
        setActivity(previous);
        throw err;
      }
      onChanged();
    });
  };

  const addParticipant = () => {
    const id = Number(addAgentId);
    if (!id) return;
    void run(async () => {
      const updated = await apiPost<ParticipantsInfo>(
        `/participants?id=${encodeURIComponent(conversation.id)}`,
        { agent_id: id },
        conversation.project_id,
      );
      setParticipants(updated);
      setAddAgentId("");
      onChanged();
    });
  };

  const removeParticipant = (id: number) => {
    void run(async () => {
      const updated = await apiDelete<ParticipantsInfo>(
        `/participants?id=${encodeURIComponent(conversation.id)}&agent_id=${id}`,
        conversation.project_id,
      );
      setParticipants(updated);
      onChanged();
    });
  };

  const archive = () => {
    void run(async () => {
      await apiPatch(`/chats?id=${encodeURIComponent(conversation.id)}`, { archived: true }, conversation.project_id);
      onClose();
      onRemoved();
    });
  };

  const remove = () => {
    void run(async () => {
      await apiDelete(`/chats?id=${encodeURIComponent(conversation.id)}`, conversation.project_id);
      onClose();
      onRemoved();
    });
  };

  return (
    <Overlay open={open} onClose={onClose} ariaLabel={t("chat.details")}>
      <div className="flex items-center justify-between border-b border-border px-4 py-3">
        <h2 className="text-sm font-semibold text-text">{t("chat.details")}</h2>
        <button
          type="button"
          onClick={onClose}
          className="inline-flex h-8 w-8 items-center justify-center rounded text-text-muted hover:bg-bg-input hover:text-text"
          aria-label={t("common.close")}
        >
          <Glyph d={GLYPH_X} size={14} />
        </button>
      </div>
      <div className="space-y-4 overflow-auto p-4">
        <div>
          <div className="mb-1 text-xs uppercase text-text-muted">{t("common.title")}</div>
          <div className="flex gap-2">
            <input
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") saveTitle();
              }}
              maxLength={120}
              className="min-w-0 flex-1 rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text focus:border-accent focus:outline-none"
            />
            <button
              type="button"
              onClick={saveTitle}
              disabled={saving || !title.trim() || title.trim() === conversation.title}
              className="rounded border border-border px-2.5 text-xs text-text-muted hover:text-text disabled:opacity-40"
            >
              {t("common.save")}
            </button>
          </div>
        </div>

        <div>
          <div className="mb-1 text-xs uppercase text-text-muted">{t("chat.instructions")}</div>
          <textarea
            value={directive}
            onChange={(e) => setDirective(e.target.value)}
            maxLength={8000}
            rows={4}
            placeholder={t("chat.instructionsPlaceholder")}
            className="w-full resize-y rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text focus:border-accent focus:outline-none"
          />
          <div className="mt-1 flex items-center justify-between gap-2">
            <span className="text-[11px] text-text-dim">{t("chat.policyHint")}</span>
            <button
              type="button"
              onClick={saveDirective}
              disabled={saving || directive.trim() === (conversation.directive || "")}
              className="rounded border border-border px-2.5 py-1 text-xs text-text-muted hover:text-text disabled:opacity-40"
            >
              {t("common.save")}
            </button>
          </div>
        </div>

        <div>
          <label htmlFor={`activity-${conversation.id}`} className="mb-1 block text-xs uppercase text-text-muted">{t("chat.activity")}</label>
          <select
            id={`activity-${conversation.id}`}
            value={activity}
            disabled={saving}
            onChange={(e) => saveActivity(e.target.value)}
            className="w-full rounded border border-border bg-bg-input px-2 py-1.5 text-sm text-text focus:border-accent focus:outline-none disabled:opacity-60"
          >
            <option value="">{t("chat.activityInstall", { mode: t(installActivity === "compact" ? "chat.activityCompact" : "chat.activityDetailed") })}</option>
            <option value="detailed">{t("chat.activityDetailed")}</option>
            <option value="compact">{t("chat.activityCompact")}</option>
          </select>
          <p className="mt-1 text-[11px] text-text-dim">{t("chat.activityHint")}</p>
        </div>

        <div>
          <div className="mb-2 text-xs uppercase text-text-muted">{t("chat.participants")}</div>
          {participants === null ? (
            <p className="text-xs text-text-dim">{t("common.loading")}</p>
          ) : (
            <div className="space-y-1.5">
              {participants.agent_ids.map((id) => (
                <div key={id} className="flex items-center gap-2 text-sm">
                  {showAvatars && <ConversationIdentity conversation={{kind:"direct",lead_agent_id:id}} agents={agents || []}/>}
                  <span className="min-w-0 flex-1 truncate text-text-muted">{agentName(id)}</span>
                  {id === participants.lead_agent_id ? (
                    <span className="text-xs uppercase text-accent">{t("chat.lead")}</span>
                  ) : (
                    <button
                      type="button"
                      onClick={() => removeParticipant(id)}
                      disabled={saving}
                      className="text-xs text-text-dim hover:text-error"
                    >
                      {t("common.remove")}
                    </button>
                  )}
                </div>
              ))}
            </div>
          )}
          {available.length > 0 && (
            <div className="mt-2 flex gap-2">
              <select
                value={addAgentId}
                onChange={(e) => setAddAgentId(e.target.value)}
                className="min-w-0 flex-1 rounded border border-border bg-bg-input px-2 py-1.5 text-xs text-text focus:border-accent focus:outline-none"
              >
                <option value="">{t("chat.addAgent")}</option>
                {available.map((a) => (
                  <option key={a.id} value={a.id}>
                    {a.name}
                  </option>
                ))}
              </select>
              <button
                type="button"
                onClick={addParticipant}
                disabled={!addAgentId || saving}
                className="rounded border border-border px-2.5 text-xs text-text-muted hover:text-text disabled:opacity-40"
              >
                {t("common.add")}
              </button>
            </div>
          )}
        </div>

        {error && <p className="text-xs text-error">{error}</p>}
      </div>
      <div className="flex items-center gap-2 border-t border-border px-4 py-3">
        <button
          type="button"
          onClick={archive}
          disabled={saving}
          className="inline-flex items-center gap-1.5 rounded border border-border px-2.5 py-1.5 text-xs text-text-muted hover:text-text disabled:opacity-40"
        >
          <Glyph d={GLYPH_ARCHIVE} size={13} />
          {t("common.archive")}
        </button>
        {confirmDelete ? (
          <span className="ml-auto flex items-center gap-2">
            <span className="text-xs text-text-muted">{t("chat.deletePermanently")}</span>
            <button
              type="button"
              onClick={remove}
              disabled={saving}
              className="rounded bg-error px-2.5 py-1.5 text-xs font-semibold text-bg disabled:opacity-40"
            >
              {saving ? t("common.deleting") : t("common.delete")}
            </button>
            <button
              type="button"
              onClick={() => setConfirmDelete(false)}
              disabled={saving}
              className="rounded border border-border px-2.5 py-1.5 text-xs text-text-muted hover:text-text"
            >
              {t("common.cancel")}
            </button>
          </span>
        ) : (
          <button
            type="button"
            onClick={() => setConfirmDelete(true)}
            disabled={saving}
            className="ml-auto inline-flex items-center gap-1.5 rounded border border-border px-2.5 py-1.5 text-xs text-error hover:bg-bg-input disabled:opacity-40"
          >
            <Glyph d={GLYPH_TRASH} size={13} />
            {t("common.delete")}
          </button>
        )}
      </div>
    </Overlay>
  );
}

// ─── context column ──────────────────────────────────────────────────

// ContextColumn is the panel's counterpart to the dashboard chat
// page's right-hand ConversationContextPanel — generic for now: the
// conversation's facts and its participant roster, with Manage opening
// the shared details dialog. App contributions / tool activity are the
// dashboard's later, richer fill.
function ContextColumn({
  conversation,
  agents,
  onEnsureAgents,
  onManage,
  onOpenConversation,
  refreshHold,
  embedded = false,
  showAvatars = false,
}: {
  showAvatars?: boolean;
  onOpenConversation?: (id: string) => void;
  conversation: Conversation;
  agents: AgentInfo[] | null;
  onEnsureAgents: () => void;
  onManage: () => void;
  // While the details dialog is open we hold refreshes; when it closes
  // the roster refetches so its edits show up immediately.
  refreshHold: boolean;
  embedded?: boolean;
}) {
  const { t, relativeTime, statusLabel } = useConversationLocalization();
  const { conversationsClient, apiGet, apiPost, apiPatch, apiDelete } = useConversationAPI();
  const [participants, setParticipants] = useState<ParticipantsInfo | null>(null);
  // An open helper fills the column; the chat renders it into this slot.
  const helperHost = useHelperDetailHost();
  const helperOpen = Boolean(helperHost?.columnVisible && helperHost.openId !== null);

  useEffect(() => {
    onEnsureAgents();
  }, [onEnsureAgents]);

  useEffect(() => {
    if (refreshHold) return;
    let cancelled = false;
    apiGet<ParticipantsInfo>(`/participants?id=${encodeURIComponent(conversation.id)}`, conversation.project_id).then(
      (info) => {
        if (!cancelled) setParticipants(info);
      },
      () => {},
    );
    return () => {
      cancelled = true;
    };
    // updated_at moves with every message, so a reply that lands while
    // Details is open refreshes the model it shows.
  }, [conversation.id, conversation.updated_at, refreshHold]);

  const agentName = (id: number) => agents?.find((a) => a.id === id)?.name || t("chat.agentName", { id: String(id) });
  const facts: Array<[string, string]> = [
    [t("chat.audience"), conversation.audience === "public" ? t("chat.publicVisitors") : t("chat.operator")],
    [t("chat.origin"), conversation.origin],
    [t("chat.type"), statusLabel(conversation.kind)],
    [t("common.created"), relativeTime(conversation.created_at) || "—"],
    [t("common.updated"), relativeTime(conversation.updated_at) || "—"],
  ];

  if (helperOpen) return <div ref={helperHost!.setSlot} className="flex h-full min-h-0 flex-col bg-bg" data-helper-detail-slot />;
  return (
    <div className="flex h-full min-h-0 flex-col bg-bg">
      {!embedded && (
        <div className="flex h-10 shrink-0 items-center border-b border-border px-4">
          <span className="text-xs font-semibold uppercase text-text-muted">{t("common.details")}</span>
        </div>
      )}
      <div className="flex-1 min-h-0 overflow-auto p-4 space-y-5">
        <div>
          <div className="mb-2 text-xs uppercase text-text-dim">{t("chat.conversation")}</div>
          <div className="space-y-1.5">
            {facts.map(([label, value]) => (
              <div key={label} className="flex items-center justify-between gap-2 text-xs">
                <span className="text-text-muted">{label}</span>
                <span className="text-text truncate">{value}</span>
              </div>
            ))}
          </div>
        </div>

        <div>
          <div className="mb-2 text-xs uppercase text-text-dim">{t("chat.participants")}</div>
          {participants === null ? (
            <p className="text-xs text-text-dim">{t("common.loading")}</p>
          ) : (
            <div className="space-y-1.5">
              {participants.agent_ids.map((id) => {
                const info = participants.agents?.find((a) => a.agent_id === id);
                const thread = info?.reply_thread_id || info?.thread_id || "";
                const model = info?.last_reply;
                return (
                  <div key={id} className="space-y-0.5" data-agent-model={id}>
                    <div className="flex items-center gap-2 text-xs">
                      {showAvatars && <ConversationIdentity conversation={{kind:"direct",lead_agent_id:id}} agents={agents || []}/>}
                      <span className="min-w-0 flex-1 truncate text-text-muted">{agentName(id)}</span>
                      {id === participants.lead_agent_id && (
                        <span className="uppercase text-accent">{t("chat.lead")}</span>
                      )}
                    </div>
                    {info && (
                      <div
                        className="chat-agent-model min-w-0 text-xs"
                        title={[
                          model?.model,
                          thread,
                          model && info.replied_at ? t("chat.modelLastReply", { time: relativeTime(info.replied_at) || info.replied_at }) : "",
                        ].filter(Boolean).join("\n")}
                      >
                        <div className="chat-agent-model-name truncate text-text-muted">
                          {model ? model.model : t("chat.modelUnknown")}
                        </div>
                        {(thread || model?.provider) && (
                          <div className="chat-agent-model-source truncate text-text-dim">
                            {[thread ? (thread === "main" ? t("chat.mainThread") : t("chat.chatThread")) : "", model?.provider || ""].filter(Boolean).join(" · ")}
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}
          <button
            type="button"
            onClick={onManage}
            className="mt-3 w-full rounded border border-border px-2 py-1.5 text-xs text-text-muted hover:text-text hover:bg-bg-input"
          >
            {t("chat.manage")}
          </button>
        </div>
        <AgentWorkSection conversation={conversation} agentName={agentName} onOpenConversation={onOpenConversation}
          onOpenHelper={helperHost ? id => helperHost.open(id) : undefined} />
      </div>
    </div>
  );
}

// ─── transcript ──────────────────────────────────────────────────────

// MessageRow uses the dashboard ChatPanel's role layouts:
//   user   — right-aligned accent-tinted bubble, plain text
//   agent  — full-width markdown (chat-md, the dashboard's own styles)
//   system — centered status line
// A note another agent left from a different conversation (kind=note).
function messageNote(message: Message): {title?: string} | null {
  const note = message.role === "agent" ? message.metadata?.note : undefined;
  if (!note || typeof note !== "object") return null;
  const title = (note as {from_conversation_title?: unknown}).from_conversation_title;
  return {title: typeof title === "string" && title.trim() ? title : undefined};
}
function MessageRow(props: {message:Message;agentName?:string;onAction:(id:number,action:string,note:string)=>Promise<void>}) {
 const user=props.message.role==="user";
 const voice=props.message.metadata?.source==="voice";
 const note=messageNote(props.message);
 const { t } = useConversationLocalization();
 const attachments=<AttachmentContent attachments={props.message.attachments} chatID={props.message.conversation_id} messageID={props.message.id}/>;
 return <div className={`min-w-0 shrink-0 flex flex-col gap-2 ${user?"chat-message-user":""}`}>
 {props.agentName ? <p className="text-[10px] font-semibold uppercase text-text-muted">{props.agentName}</p> : null}
 {note ? <span data-message-note="" className="inline-flex items-center gap-1 self-start text-[10px] text-text-muted"><svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M9 14 4 9l5-5"/><path d="M4 9h10.5a5.5 5.5 0 0 1 0 11H11"/></svg>{note.title ? t("message.noteFrom", {title: note.title}) : t("message.note")}</span> : null}
 {voice ? <span className={`inline-flex items-center gap-1 text-[10px] text-text-muted ${user?"self-end":"self-start"}`} title={t("voice.transcriptWarning")}><svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true"><path d="M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3ZM5 10v2a7 7 0 0 0 14 0v-2M12 19v3"/></svg>{t("voice.turn")}</span> : null}
 {user&&attachments}
 {(props.message.content?.trim() || props.message.component_kind) ? <MessageBody {...props}/> : null}
 {!user&&attachments}{!props.message.component_kind && <MessageCards message={props.message} onAction={props.onAction}/>}
 </div>;
}
function MessageBody({
  message,
  onAction,
}: {
  message: Message;
  onAction: (messageId: number, actionId: string, note: string) => Promise<void>;
}) {
  const { t, relativeTime } = useConversationLocalization();
  const codeLabels = useCodeBlockLabels();
  const isMarkdown = message.role !== "user" && message.role !== "system" && !message.component_kind;
  const html = useMemo(
    () => (isMarkdown ? renderSafeMarkdown(message.content, codeLabels) : ""),
    [isMarkdown, message.content, codeLabels],
  );

  if (message.component_kind) {
    return (
      <div className="w-full min-w-0 shrink-0">
        {message.component_kind === "interactive" && message.content && <div className="chat-md mb-2" dangerouslySetInnerHTML={{__html:renderSafeMarkdown(message.content, codeLabels)}}/>}
        <MessageCards message={message} onAction={onAction} />
      </div>
    );
  }
  if (message.role === "system") {
    return (
      <div className="shrink-0 text-center text-[10px] text-text-muted py-1 break-words">
        {message.content}
      </div>
    );
  }
  if (message.role === "user" && isSoftBreakMetadata(message.metadata)) {
    return (
      <div
        className="flex shrink-0 items-center gap-2 py-1 text-xs text-text-muted"
        role="status"
        title={`${message.content} · ${relativeTime(message.created_at)}`}
      >
        <span className="h-px flex-1 bg-border" />
        <span>{t("chat.breakRequested")}</span>
        <span className="h-px flex-1 bg-border" />
      </div>
    );
  }
  if (message.role === "user") {
    return (
      <div className="flex justify-end min-w-0 shrink-0">
        <div
          className="chat-message-user-bubble bg-accent/15 border border-accent/30 rounded-xl rounded-br-sm px-3 py-2 max-w-[92%] sm:max-w-[80%] min-w-0"
          title={relativeTime(message.created_at)}
        >
          <UserMessageText text={message.content} />
        </div>
      </div>
    );
  }
  return (
    <div className="min-w-0 shrink-0" title={relativeTime(message.created_at)}>
      <div
        className="chat-md text-text text-[15px] sm:text-sm break-words leading-relaxed"
        dangerouslySetInnerHTML={{ __html: html }}
      />
    </div>
  );
}

interface StreamBubbleState {
 done?: boolean;
 optimistic?: boolean;
 threadId?: string;
 createdAt?: number;
 afterMessageId?: number;
 runId?: string;
  callId: string;
  agentId?: number;
  text: string;
  phase?: string;
}

// Stream-frame lifecycle constants and helpers — a faithful port of
// the dashboard's chatConnections manager (state/chatConnections.ts):
// same TTLs, same normalization, same suppression rules.
const SETTLED_STREAM_TTL_MS = 30_000;
const STREAM_DONE_GRACE_MS = 1500;
const SETTLED_STREAM_MAX = 20;

function normalizeStreamText(value: string): string {
  return value.replace(/\r\n/g, "\n").trim();
}

type LiveResponseProgress = ResponseProgress & {agent_id?: number; thread_id?: string; updatedAt: number; sourceAt: number};

function useConversationTransport(conversationID: string, projectId: string) {
  const { conversationsClient, apiGet, apiPost, apiPatch, apiDelete } = useConversationAPI();
  const [messages, setMessages] = useState<Message[]>([]);
  const [progresses, setProgresses] = useState<LiveResponseProgress[]>([]);
  const [activities, setActivities] = useState<ToolActivity[]>([]);
  const mergeActivities = (incoming: ToolActivity[]) => setActivities(current => {
    const map = new Map(current.map(item => [item.id,item]));
    let changed = false;
    for (const item of incoming) if (item.chat_id === conversationID && (!map.has(item.id) || item.revision > map.get(item.id)!.revision)) {
      map.set(item.id,item); changed = true;
    }
    return changed ? [...map.values()] : current;
  });
  const [receipts, setReceipts] = useState<MessageReceipt[]>([]);
  const [receiptsEnabled, setReceiptsEnabled] = useState(false);
  const mergeReceipts = (incoming: MessageReceipt[]) => setReceipts(current => mergeMessageReceipts(current, incoming));
  const [headings, setHeadings] = useState<ActivityHeading[]>([]);
  const mergeHeadings = (incoming: ActivityHeading[]) => setHeadings(current => {
    const map = new Map(current.map(item => [item.id,item]));
    let changed = false;
    // A row without a title is not a heading (an older server's reply to an unknown route).
    for (const item of incoming) if (item.chat_id === conversationID && typeof item.title === "string" && item.title && typeof item.call_id === "string"
      && (!map.has(item.id) || item.revision > map.get(item.id)!.revision)) {
      map.set(item.id,item); changed = true;
    }
    return changed ? [...map.values()] : current;
  });
  const [workers, setWorkers] = useState<ConversationWorker[]>([]);
  const mergeWorkers = (incoming: ConversationWorker[]) => setWorkers(current => {
    const map = new Map(current.map(item => [item.id,item]));
    let changed = false;
    for (const item of incoming) if (item.chat_id === conversationID && (!map.has(item.id) || item.revision > map.get(item.id)!.revision)) {
      map.set(item.id,item); changed = true;
    }
    return changed ? [...map.values()].sort((a,b)=>a.id-b.id) : current;
  });
  const [bubbles, setBubbles] = useState<StreamBubbleState[]>([]);
  const [connected, setConnected] = useState(false);
  const [historyError, setHistoryError] = useState("");
  const [hasOlder, setHasOlder] = useState(false);
  const beforeRef = useRef(0);
  const generationRef = useRef(0);
  const loadingOlderRef = useRef(false);
  const lastUserIdRef=useRef(0);
  const messagesRef = useRef<Message[]>([]);
  const streamRef = useRef(new Map<string, StreamBubbleState & { updatedAt: number }>());
  const settledRef = useRef(new Map<string, number>());
  const publishBubbles = useCallback(() => setBubbles([...streamRef.current.values()]), []);
  const beginResponse = (agentId: number | undefined, afterMessageId: number) => {
    setProgresses(current=>current.filter(p=>p.agent_id!==agentId));
    const key = `local:${newClientMessageId()}`;
    const now = Date.now();
    streamRef.current.set(key, {callId:key,agentId,text:"",phase:"acknowledgement",optimistic:true,afterMessageId,createdAt:now,updatedAt:now});
    publishBubbles();
    // Only remove our optimistic indicator; a real response may already exist.
    return () => {streamRef.current.delete(key);publishBubbles();};
  };
  const mergeMessages = useCallback((incoming: Message[]) => {
    const valid = incoming.filter(m => m.conversation_id === conversationID);
    if (!valid.length) return;
    const known = new Map(messagesRef.current.map(m=>[m.id,m]));
    for (const m of valid) if ((m.revision ?? 0) >= (known.get(m.id)?.revision ?? 0)) known.set(m.id,m);
    messagesRef.current = [...known.values()];
    for(const m of valid)if(m.role==="user")lastUserIdRef.current=Math.max(lastUserIdRef.current,m.id);
    for (const m of valid) {
      // A new approval card also fulfils the pending response. Other cards
      // may arrive independently and must not dismiss an active reply.
      if (m.role !== "agent" || (m.component_kind && m.component_kind !== "approval" && m.component_kind !== "interactive")) continue;
      for (const [key, value] of streamRef.current) {
        if (value.agentId !== m.agent_id || m.id <= (value.afterMessageId ?? 0)) continue;
        if (value.phase === "acknowledgement" || (!m.component_kind && value.text && normalizeStreamText(m.content) === normalizeStreamText(value.text))) {
          settledRef.current.set(key, Date.now()); streamRef.current.delete(key);
        }
      }
    }
    publishBubbles();
    setMessages(current => {
      const byId = new Map(current.filter(m => m.conversation_id === conversationID).map(m => [m.id, m]));
      for (const m of valid) if ((m.revision ?? 0) >= (byId.get(m.id)?.revision ?? 0)) byId.set(m.id, m);
      return [...byId.values()].sort((a,b) => a.id-b.id);
    });
  }, [conversationID, publishBubbles]);
  const loadOlder = useCallback(async () => {
    if (loadingOlderRef.current || !beforeRef.current) return;
    loadingOlderRef.current = true;
    const generation = generationRef.current;
    try {
      const page = await conversationsClient.history(conversationID, { before: beforeRef.current, limit: 100 });
      if (generation !== generationRef.current) return;
      mergeMessages(page.messages); beforeRef.current = page.before; setHasOlder(page.has_more); setHistoryError("");
    } catch (err) { if (generation === generationRef.current) setHistoryError(String(err)); }
    finally { loadingOlderRef.current = false; }
  }, [conversationID, projectId, mergeMessages]);
  useEffect(() => {
    generationRef.current++;
    let cancelled = false, loading = false, initialized = false, cursor = 0, workersAvailable = true, headingsAvailable = true, receiptsAvailable = true;
    setMessages([]); setActivities([]); setHeadings([]); setWorkers([]); setReceipts([]); setReceiptsEnabled(false); setProgresses([]); setBubbles([]); setConnected(false); setHistoryError(""); setHasOlder(false);
    streamRef.current.clear(); settledRef.current.clear(); beforeRef.current = 0;lastUserIdRef.current=0;
    messagesRef.current=[];
    let paintHandle: number | undefined;
    let queuedActivities: ToolActivity[] = [];
    const flushActivities = () => {
      paintHandle = undefined;
      if (cancelled) return;
      const {paint,deferred} = splitActivityPaint(queuedActivities);
      queuedActivities = deferred;
      mergeActivities(paint);
      if (deferred.length) paintHandle = window.requestAnimationFrame(flushActivities);
    };
    const applyFrame = (frame: StreamFrame) => {
      if (cancelled || frame.chat_id !== conversationID) return;
      if (frame.snapshot) {
        // A snapshot cannot cancel a send still in flight or remove completed
        // text waiting on the separate durable-message queue.
        for (const [key,value] of streamRef.current) if (!value.optimistic && !(value.done && value.text)) streamRef.current.delete(key);
        setProgresses([]);
        for (const current of frame.frames ?? []) applyFrame(current);
        publishBubbles();
        return;
      }
      // Receipts say how far a person's message got; nothing about the response.
      if (frame.receipt) {
        mergeReceipts([frame.receipt]);
        return;
      }
      // Worker frames say nothing about the response itself.
      // Activity headings label tool calls; they say nothing about the response.
      if (frame.activity_heading) {
        mergeHeadings([frame.activity_heading]);
        return;
      }
      if (frame.worker) {
        mergeWorkers([frame.worker]);
        return;
      }
      if (frame.response_progress || (!frame.tool_activity && !frame.done)) {
        for (const [key,value] of streamRef.current) if (value.optimistic && value.agentId === frame.agent_id) streamRef.current.delete(key);
        publishBubbles();
      }
      if (frame.response_progress) {
        const progress = {...frame.response_progress,agent_id:frame.agent_id,thread_id:frame.thread_id,updatedAt:Date.now(),sourceAt:Date.parse(frame.created_at ?? "") || Date.now()};
        setProgresses(current => {
          const existing = current.find(p=>p.agent_id===progress.agent_id && p.thread_id===progress.thread_id);
          if (existing && existing.revision >= progress.revision) return current;
          // The server clears tool_name/call_id when a prepared call enters
          // execution. Keep the preparation identity through that tiny
          // handoff so the UI can keep rendering the pulsing tool row until
          // the durable tool_activity frame arrives. Without this, the
          // transient `running` progress frame falls through to generic
          // Thinking and fast calls can appear to skip their tool entirely.
          const carriedTool = progress.phase === "running" && existing?.phase === "preparing_tool"
            ? {
                tool_name: progress.tool_name || existing.tool_name,
                call_id: progress.call_id || existing.call_id,
                tool_started_at: progress.tool_started_at || existing.tool_started_at,
                tool_reason: progress.tool_reason || existing.tool_reason,
              }
            : {};
          return [...current.filter(p=>p!==existing), {...progress, ...carriedTool}];
        });
        if (progress.phase === "idle") {
          for (const [key,value] of streamRef.current) if (value.agentId===frame.agent_id && !value.text) {
            streamRef.current.delete(key);settledRef.current.set(key,Date.now());
          }
          publishBubbles();
        }
        return;
      }
      if (frame.tool_activity) {
        queuedActivities.push(frame.tool_activity);
        if (paintHandle === undefined) paintHandle = window.requestAnimationFrame(flushActivities);
        return;
      }
      const key = `${frame.agent_id ?? 0}:${frame.thread_id ?? ""}:${frame.call_id}:${frame.run_id ?? ""}`;
      if (frame.done) {
        settledRef.current.set(key, Date.now());
        for (const [k,v] of streamRef.current) if ((frame.run_id ? k === key : v.callId === frame.call_id) && (!frame.agent_id || v.agentId === frame.agent_id)) {
          // Completion and durable messages use independent SSE queues. Keep
          // the text until its replacement arrives, without hiding Thinking.
          if (v.text) streamRef.current.set(k,{...v,done:true});
          else streamRef.current.delete(k);
          settledRef.current.set(k, Date.now());
        }
      } else if (!settledRef.current.has(key)) {
        if (frame.phase === "acknowledgement") setProgresses(current=>current.filter(p=>p.agent_id!==frame.agent_id || p.run_id===frame.call_id));
        const afterMessageId=frame.after_message_id ?? Math.max(lastUserIdRef.current,...[...streamRef.current.values()].filter(v=>v.agentId===frame.agent_id).map(v=>v.afterMessageId ?? 0));
        if (frame.text && messagesRef.current.some(m=>m.role==="agent" && m.agent_id===frame.agent_id && m.id>afterMessageId && !m.component_kind && normalizeStreamText(m.content)===normalizeStreamText(frame.text))) {
          streamRef.current.delete(key); settledRef.current.set(key,Date.now()); publishBubbles(); return;
        }
        if (frame.phase !== "acknowledgement") for (const [k,v] of streamRef.current) {
          if (v.agentId === frame.agent_id && v.phase === "acknowledgement") streamRef.current.delete(k);
        }
        const previous = streamRef.current.get(key);
        if (previous?.text && previous.text.length > frame.text.length) return; // cumulative snapshot/live overlap
        streamRef.current.set(key, {threadId:frame.thread_id,createdAt:previous?.createdAt ?? (Date.parse(frame.created_at ?? "") || Date.now()),afterMessageId,runId:frame.run_id,callId: frame.call_id, agentId: frame.agent_id, text:frame.text, phase:frame.phase, updatedAt:Date.now()});
      }
      publishBubbles();
    };
    const load = async () => {
      if (loading || cancelled) return; loading = true;
      try {
        if (!initialized) {
          const page = await conversationsClient.history(conversationID, { limit: 100 });
          if (cancelled) return;
          mergeMessages(page.messages); cursor=page.cursor; beforeRef.current=page.before; setHasOlder(page.has_more); initialized=true;
        }
        // Only complete durable pages advance the replay cursor, never SSE.
        for (let n=0;n<10 && !cancelled;n++) {
          const page = await conversationsClient.changes(conversationID, cursor);
          if (cancelled) return;
          mergeMessages(page.messages); cursor=page.cursor;
          if (!page.has_more) break;
        }
        const activity = await conversationsClient.activity(conversationID);
        if (!Array.isArray(activity)) throw new Error("Invalid tool activity response");
        if (!cancelled) mergeActivities(activity);
        // Headings are optional: older app servers have none.
        if (headingsAvailable) {
          try {
            const rows = await conversationsClient.activityHeadings(conversationID);
            if (!cancelled && Array.isArray(rows)) mergeHeadings(rows);
          } catch { headingsAvailable = false; }
        }
        // Receipts are optional: older app servers have none.
        if (receiptsAvailable) {
          try {
            const page = await conversationsClient.receipts(conversationID);
            if (!cancelled && page && Array.isArray(page.items)) { setReceiptsEnabled(page.enabled !== false); mergeReceipts(page.items); }
          } catch { receiptsAvailable = false; }
        }
        // Workers are optional: older app servers and visitors have none.
        if (workersAvailable) {
          try {
            const rows = await conversationsClient.workers(conversationID);
            if (!cancelled && Array.isArray(rows)) mergeWorkers(rows);
          } catch { workersAvailable = false; }
        }
        setHistoryError("");
      } catch (err) { if (!cancelled) setHistoryError(String(err)); }
      finally { loading=false; }
    };
    const es = conversationsClient.subscribe(conversationID, {
      onMessage: message => { if (!cancelled) mergeMessages([message]); },
      onFrame: applyFrame,
      onResync: () => { void load(); },
      onOpen: () => { if (!cancelled) { setConnected(true); void load(); } },
      onError: () => { if (!cancelled) setConnected(false); },
    });
    void load();
    const poll = window.setInterval(() => {
      void load();
      for (const [k,v] of streamRef.current) if (Date.now()-v.updatedAt>90_000) streamRef.current.delete(k);
      for (const [k,t] of settledRef.current) if (Date.now()-t>SETTLED_STREAM_TTL_MS) settledRef.current.delete(k);
      setProgresses(current => current.filter(p=>Date.now()-p.updatedAt<=90_000));
      publishBubbles();
    }, 5000);
    return () => { cancelled=true; generationRef.current++; window.clearInterval(poll); if (paintHandle!==undefined) window.cancelAnimationFrame(paintHandle); es.close(); };
  }, [conversationID, projectId, mergeMessages, publishBubbles]);
  return { messages, activities, headings, workers, receipts, receiptsEnabled, progresses, beginResponse, bubbles, bubble:bubbles.find(b=>!b.done) ?? null, connected, mergeMessages, hasOlder, loadOlder, historyError };
}

// Refresh every loaded page so deleted/archived rows cannot linger behind page one.
export async function refreshConversationPage(path:string, conversations:ConversationsClient, count=100, selectedId="") {
 const { apiGet } = conversations; const projectId=conversations.projectId;
 const out:Conversation[]=[];let cursor="",nextCursor="";
 do {
  const page=await apiGet<{conversations:Conversation[];next_cursor:string}>(`${path}${path.includes("?")?"&":"?"}page=1&limit=100&cursor=${encodeURIComponent(cursor)}`,projectId);
  for(const row of page.conversations)if(!out.some(old=>old.id===row.id))out.push(row);
  if(!page.next_cursor||page.next_cursor===cursor){nextCursor="";break;}cursor=page.next_cursor;nextCursor=cursor;
 }while(out.length<Math.max(100,count));
 if(selectedId&&!out.some(row=>row.id===selectedId)) {
  try {const row=await apiGet<Conversation>(`/chats?id=${encodeURIComponent(selectedId)}`,projectId);if(Boolean(row.archived_at)===path.includes("archived=1"))out.unshift(row);}catch{}
 }
 return {rows:out,nextCursor};
}

export async function refreshConversationList(path:string, conversations:ConversationsClient, count=100, selectedId="") {
 return (await refreshConversationPage(path,conversations,count,selectedId)).rows;
}

export function MoreConversations({path,projectId,rows,cursor,onRows,onCursor}: {path:string;projectId:string;rows:Conversation[];cursor:string;onRows:(rows:Conversation[])=>void;onCursor:(cursor:string)=>void}) {
 const { t } = useConversationLocalization();
 const { apiGet } = useConversationAPI();
 const [busy,setBusy]=useState(false),[error,setError]=useState("");
 const scopeRef=useRef("");scopeRef.current=projectId+":"+path;
 const more=async()=>{if(busy||!cursor)return;const scope=scopeRef.current;setBusy(true);try{
  const page=await apiGet<{conversations:Conversation[];next_cursor:string}>(`${path}${path.includes("?")?"&":"?"}page=1&cursor=${encodeURIComponent(cursor)}`,projectId);
  if(scope!==scopeRef.current)return;
  onRows([...rows,...page.conversations.filter(c=>!rows.some(old=>old.id===c.id))]);onCursor(page.next_cursor && page.next_cursor!==cursor ? page.next_cursor : "");setError("");
 }catch(err){setError(String(err));}finally{setBusy(false)}};
 return <div className="p-2 text-center text-xs"><button type="button" disabled={busy||!cursor} className="text-accent" onClick={more}>{busy?t("common.loading"):t("chat.loadEarlier")}</button>{error&&<p role="status">{error}</p>}</div>;
}

export const ConversationChat = forwardRef<ConversationComposerHandle, {
  host?: ConversationHost;
  conversation: Conversation;
  archived: boolean;
  agentOnline?: boolean;
  agentAvatars?: AgentAvatarMode;
  emptyMessage?: string;
  welcomeText?: string;
  suggestions?: ComposerSuggestion[];
  showPageContext?: boolean;
  contextLabel?: string;
  onContextCleared?: (context: import("./pageContext").PageContext) => void;
  showToolCompletion?: boolean;
  showToolDuration?: boolean;
  /** Sent, delivered and read under people's messages. On unless the install turns it off. */
  showMessageStatus?: boolean;
  /** Agent activity: every step, or one compact bubble. Default follows the conversation, then the install. */
  activityDisplay?: ActivityDisplayChoice;
  /** Compact bubble details; unset fields follow the install. */
  compactActivity?: Partial<CompactActivityOptions>;
  /** @deprecated Start helper groups with every helper's row shown. Live groups show them already. */
  showHelperSteps?: boolean;
  onOpenDetails?: () => void;
  leadingAction?: ReactNode;
  headerActions?: ReactNode;
  onActed: () => void;
  onRemoved: () => void;
}>(({
  host,
  conversation,
  archived,
  agentOnline,
  agentAvatars = "hidden",
  emptyMessage,
  welcomeText,
  suggestions,
  showPageContext = true,
  contextLabel,
  onContextCleared,
  showToolCompletion = false,
  showToolDuration = false,
  showMessageStatus = true,
  activityDisplay = "default",
  compactActivity,
  showHelperSteps = false,
  onOpenDetails,
  leadingAction,
  headerActions,
  onActed,
  onRemoved,
}, ref) => {
  useConversationHost(host);
  const { t, dateTime } = useConversationLocalization();
  const toolVisualRegistry = useToolVisualRegistry();
  const { conversationsClient, legacyDrafts, replySuggestions, apiGet, apiPost, apiPatch, apiDelete } = useConversationAPI();
  const { messages, activities: storedActivities, headings, workers, receipts, receiptsEnabled, progresses, beginResponse, bubble, bubbles, connected, mergeMessages, hasOlder, loadOlder, historyError } = useConversationTransport(conversation.id, conversation.project_id);
  const helperDetail = useHelperDetail();
  const openHelper = helperDetail.open;
  const hostPage = useHostPageContext();
  const sharedPage = useMessagePageContext(hostPage?.project_id === conversation.project_id && conversation.audience !== "public" ? hostPage : undefined, onContextCleared);
  // Resolve display names only for a room or a transcript with multiple speakers.
  const activities = useMemo(() => storedActivities.filter(activity => isVisibleChatTool(activity.name)), [storedActivities]);
  const showAgentNames = useMemo(() => {
    if (conversation.kind === "room") return true;
    const speakerIds = new Set([
      conversation.lead_agent_id,
      ...messages.filter(message => message.role === "agent").map(message => message.agent_id),
      ...bubbles.map(bubble => bubble.agentId),
      ...activities.map(activity => activity.agent_id),
    ].filter(Boolean));
    return speakerIds.size > 1;
  }, [conversation.kind, conversation.lead_agent_id, messages, bubbles, activities]);
  const [agentNames, setAgentNames] = useState<Record<number, string>>({});
  const [agentDirectory, setAgentDirectory] = useState<AgentInfo[]>([]);
  useEffect(() => {
    setAgentNames({});
    setAgentDirectory([]);
    const abort = new AbortController();
    const loadAgents = () => {
      void conversationsClient.agents({ signal: abort.signal }).then(agents => {
        if (abort.signal.aborted) return;
        if (!Array.isArray(agents)) return;
        setAgentDirectory(agents);
        if (showAgentNames) setAgentNames(Object.fromEntries(agents.map(a => [a.id, a.name])));
      }).catch(() => {});
    };
    loadAgents();
    const timer = window.setInterval(loadAgents, 8000);
    return () => { abort.abort(); window.clearInterval(timer); };
  }, [conversationsClient, conversation.id, showAgentNames]);
  const directoryAgent = agentDirectory.find(agent => agent.id === conversation.lead_agent_id);
  const resolvedAgentOnline = agentOnline ?? (directoryAgent ? directoryAgent.status === "running" : undefined);
  const runningActivity = activities.find(item => item.status === "running");
  const awaitingProgressMessage = useCallback((p: ResponseProgress) => Boolean(p.completion_message_id && !messages.some(m => m.id === p.completion_message_id)), [messages]);
  // A waiting response's agent is asleep: the composer treats it as idle.
  const responseProgress = progresses.find(p=>(p.phase!=="idle" && p.phase!=="waiting") || awaitingProgressMessage(p));
  const activeResponse = bubble ?? (runningActivity ? {callId:runningActivity.call_id,agentId:runningActivity.agent_id} : responseProgress ? {callId:responseProgress.call_id || responseProgress.run_id,agentId:responseProgress.agent_id} : null);
  const queuedMessages = useMemo(() => archived ? [] : messages.filter(message=>message.conversation_id===conversation.id&&message.role==="user"&&message.queue_state==="queued")
    .sort((a,b)=>(a.queue_position||a.id)-(b.queue_position||b.id)||a.id-b.id), [archived, messages, conversation.id]);

  const displaySettings = useDisplaySettings(conversationsClient);
  // Views an agent asks to open beside this chat: saved per reader, honoured
  // for operators unless the install or the host says otherwise.
  const agentViewsChoice = useAgentViewsChoice();
  const agentViews = agentViewsEnabled({ choice: agentViewsChoice, install: displaySettings?.agent_views, audience: conversation.audience });
  const liveCards = useMemo(() => ({ client: conversationsClient, messages, agentViews }), [conversationsClient, messages, agentViews]);
  useCardConversation(conversation.project_id, conversation.id, false, liveCards);
  const activityMode = resolveActivityDisplay({ choice: activityDisplay, conversation: conversation.activity_display, install: displaySettings?.activity?.display, audience: conversation.audience });
  const compactKey = JSON.stringify(compactActivity ?? {});
  const compactOptions = useMemo(() => resolveCompactOptions(displaySettings?.activity, compactActivity), [displaySettings, compactKey]); // eslint-disable-line react-hooks/exhaustive-deps
  const [openCompactRuns, setOpenCompactRuns] = useState<Set<string>>(() => new Set());
  const toggleCompactRun = useCallback((key: string) => setOpenCompactRuns(current => {
    const next = new Set(current);
    if (next.has(key)) next.delete(key);
    else next.add(key);
    return next;
  }), []);
  const [expandedToolGroups,setExpandedToolGroups]=useState<Set<string>>(()=>new Set());
  const toggleToolGroup = useCallback((key: string) => setExpandedToolGroups(current => {
    const next = new Set(current);
    if (next.has(key)) next.delete(key);
    else next.add(key);
    return next;
  }), []);
  const storageKey = `conversations:draft:${conversationsClient.storageKey}:${conversation.id}`;
  const [draft, setDraft] = useState(() => { try {
    if (legacyDrafts) for (const suffix of ["", ":pending"]) {
      const oldKey = `conversations:draft:${conversation.project_id}:${conversation.id}${suffix}`;
      const oldValue = sessionStorage.getItem(oldKey);
      if (oldValue !== null && sessionStorage.getItem(storageKey+suffix) === null) {
        sessionStorage.setItem(storageKey+suffix,oldValue);sessionStorage.removeItem(oldKey);
      }
    }
    return sessionStorage.getItem(storageKey) ?? "";
  } catch { return ""; } });
  const putBackInInput = useCallback((text: string) => {
    setDraft(current => current.trim() ? `${current.trimEnd()}\n\n${text}` : text);
    window.requestAnimationFrame(() => inputRef.current?.focus());
  }, []);
  const attachments = useComposerAttachments(conversation.id,storageKey,{onPutBack:putBackInInput});
  const pendingSendRef = useRef<SendMessage | null>(null);
  const mountedRef = useRef(true);
  useEffect(() => { mountedRef.current=true; return () => {mountedRef.current=false;}; }, []);
  useEffect(() => {try {sessionStorage.setItem(storageKey,draft);} catch {}},[storageKey,draft]);
  const [sending, setSending] = useState(false);
  const [voiceActive, setVoiceActive] = useState(false);
  const [deliveries,setDeliveries]=useState<MessageDelivery[]>([]);
  const refreshDeliveries=useCallback(async()=>{try{setDeliveries(await conversationsClient.deliveries(conversation.id));}catch{}},[conversationsClient, conversation.id]);
  useEffect(()=>{void refreshDeliveries();const timer=window.setInterval(refreshDeliveries,5000);return ()=>window.clearInterval(timer);},[refreshDeliveries]);
  const retryDelivery = useCallback(async (delivery: MessageDelivery) => {
    try {
      await conversationsClient.retryDelivery(delivery.id);
      void refreshDeliveries();
    } catch (err) {
      setSendError(String(err));
    }
  }, [conversationsClient, refreshDeliveries]);

  const [breakBusy, setBreakBusy] = useState(false);
  const [breakRequested, setBreakRequested] = useState(false);
  const breakRequestRef = useRef<{ callId: string; agentId?: number; clientId: string } | null>(null);
  const [sendError, setSendError] = useState("");
  const [unconfirmedSendError, setUnconfirmedSendError] = useState("");
  // Too long for one message (size) or refused by the app (error). It goes
  // away with the first change to what was refused.
  const [refusedSend, setRefusedSend] = useState<{ size: number } | { error: string } | null>(null);
  useEffect(() => { setRefusedSend(null); }, [draft, attachments.items]);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [archiveBusy, setArchiveBusy] = useState(false);
  const bottomRef = useRef<HTMLDivElement | null>(null);
  const inputRef = useRef<HTMLTextAreaElement | null>(null);
  const appliedComposerRequests = useRef<Set<string>>(new Set());
  const nextReply=useReplySuggestion(messages,conversation.id,storageKey);
  const hasPendingSend=Boolean(pendingSendRef.current||(()=>{try{return sessionStorage.getItem(storageKey+":pending")}catch{return null}})());
  const waitingForInput = useMemo(() => messages.some(m => (m.components ?? []).some(c => Boolean(c.interaction?.blocking && c.interaction.status === "pending") || (c.app === "conversations" && c.name === "approval-card" && (c.props.status ?? "pending") === "pending"))), [messages]);
  const replySuggestion=replySuggestions!==false&&!waitingForInput&&!hasPendingSend&&!archived&&!sending&&!voiceActive&&resolvedAgentOnline!==false&&connected&&!activeResponse&&!draft.length&&!attachments.items.length&&!messages.some(m=>m.queue_state==="queued")?nextReply.suggestion:null;
  const acceptReplySuggestion=()=>{
    if(!replySuggestion||draft.length||inputRef.current?.value||attachments.items.length||voiceActive||sending||archived)return;
    nextReply.dismiss();
    setDraft(current=>current.length?current:replySuggestion.text);
    inputRef.current?.focus();
  };


  const insertText = useCallback(async (text: string, options: ComposerInsertOptions = {}): Promise<ComposerInsertResult> => {
    const requestId = options.requestId || composerRequestId();
    const result = (status: ComposerInsertResult["status"]): ComposerInsertResult => ({ requestId, status, conversationId: conversation.id });
    const clean = text.trim();
    if (!clean) return result("empty_text");
    if (options.projectId && options.projectId !== conversation.project_id) return result("wrong_project");
    if (options.agentId && options.agentId !== conversation.lead_agent_id) return result("wrong_agent");
    if (options.conversationId && options.conversationId !== conversation.id) return result("conversation_not_open");
    if (appliedComposerRequests.current.has(requestId)) return result("already_applied");
    if (archived) return result("archived");
    if (voiceActive) return result("voice_active");
    appliedComposerRequests.current.add(requestId);
    setDraft(current => current.trim() ? `${current.trimEnd()} ${clean}` : clean);
    if (options.focus !== false) {
      const focus = () => inputRef.current?.focus();
      if (typeof window !== "undefined" && typeof window.requestAnimationFrame === "function") window.requestAnimationFrame(focus);
      else focus();
    }
    return result("applied");
  }, [archived, conversation.id, conversation.lead_agent_id, conversation.project_id, voiceActive]);
  useImperativeHandle(ref, () => ({ insertText }), [insertText]);

  useEffect(() => {
    setConfirmDelete(false);
    breakRequestRef.current = null;
    setBreakBusy(false);
    setBreakRequested(false);
  }, [conversation.id]);

  useEffect(() => {
    if (activeResponse) return;
    breakRequestRef.current = null;
    setBreakBusy(false);
    setBreakRequested(false);
  }, [activeResponse]);

  const setArchived = async (next: boolean) => {
    if (archiveBusy) return;
    setArchiveBusy(true);
    try {
      await apiPatch(`/chats?id=${encodeURIComponent(conversation.id)}`, { archived: next }, conversation.project_id);
      onRemoved();
    } catch (err) {
      setSendError(String(err));
    } finally {
      setArchiveBusy(false);
    }
  };

  const deleteConversation = async () => {
    if (archiveBusy) return;
    setArchiveBusy(true);
    try {
      await apiDelete(`/chats?id=${encodeURIComponent(conversation.id)}`, conversation.project_id);
      onRemoved();
    } catch (err) {
      setSendError(String(err));
    } finally {
      setArchiveBusy(false);
    }
  };

  const nearBottomRef = useRef(true);
  const scrollToBottom = () => {
    const scroller = bottomRef.current?.parentElement;
    if (scroller) scroller.scrollTop = scroller.scrollHeight;
  };

  // Keep the transcript pinned only when the user was already near its end.
  // Scrolling the sentinel with scrollIntoView can also move an outer host
  // pane, which is what made late tool/progress frames feel like a jump.
  useLayoutEffect(() => {
    if (!nearBottomRef.current) return;
    scrollToBottom();
    // A progress row can settle its measured height one frame after React
    // commits (especially inside a constrained embed). Re-apply the anchor
    // after that layout pass without touching a transcript the user left.
    const frame = window.requestAnimationFrame(() => {
      if (nearBottomRef.current) scrollToBottom();
    });
    return () => window.cancelAnimationFrame(frame);
  }, [messages, activities, bubbles, progresses]);

  useEffect(() => {
    const bottom = bottomRef.current;
    const scroller = bottom?.parentElement;
    if (!bottom || !scroller) return;
    let lastMarked = 0;
    const update = () => {
      nearBottomRef.current = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 80;
      const latest = messages.at(-1)?.id ?? 0;
      if (!archived && scroller.clientHeight > 0 && bottom.getClientRects().length > 0 && bottom.getBoundingClientRect().top >= 0 && bottom.getBoundingClientRect().bottom <= window.innerHeight && nearBottomRef.current && document.visibilityState === "visible" && bottom.getBoundingClientRect().bottom <= scroller.getBoundingClientRect().bottom + 5 && latest > lastMarked) {
        lastMarked = latest;
        void conversationsClient.markSeen(conversation.id, latest).then(onActed, () => { lastMarked = 0; });
      }
    };
    update();
    scroller.addEventListener("scroll", update, { passive: true });
    document.addEventListener("visibilitychange", update);
    return () => {
      scroller.removeEventListener("scroll", update);
      document.removeEventListener("visibilitychange", update);
    };
  }, [messages, conversation.id, conversation.project_id, archived]);

  const send = async () => {
    const content=draft.trim(); if (voiceActive || resolvedAgentOnline === false || (!content && !attachments.items.length) || sending || attachments.items.some(i=>!i.attachment || i.busy || i.error)) return;
    const size=textBytes(content)+pastedBytes(attachments.items.map(i=>i.attachment));
    if(size>MESSAGE_TEXT_LIMIT){setSendError("");setUnconfirmedSendError("");setRefusedSend({size});return;}
    const compose=():SendMessage=>({content,client_message_id:newClientMessageId(),next_message_behavior:"queue",page_context:sharedPage.context,...(attachments.items.length?{attachments:attachments.items.map(i=>({id:i.attachment!.id,type:i.attachment!.type}))}:{})});
    const remember=(value:SendMessage|null)=>{pendingSendRef.current=value;try{if(value)sessionStorage.setItem(storageKey+":pending",JSON.stringify(value));else sessionStorage.removeItem(storageKey+":pending");}catch{}};
    const sameDraft=(value:SendMessage)=>value.content===content&&(value.attachments??[]).map(i=>i.id).join()===attachments.items.map(i=>i.attachment!.id).join();
    // A message whose outcome is unknown is sent again as it was, so it cannot
    // arrive twice. One the server refused is dropped: what is in the composer
    // now goes instead, or the person edits it and sends again.
    let request=pendingSendRef.current;
    if (!request) { try { request=JSON.parse(sessionStorage.getItem(storageKey+":pending") ?? "null"); } catch {} }
    let earlier=Boolean(request);
    const cancelOptimistic = activeResponse ? () => {} : beginResponse(conversation.lead_agent_id, Math.max(0,...messages.map(m=>m.id)));
    setSending(true);setSendError(""); setUnconfirmedSendError("");setRefusedSend(null);
    try {
      let row:Message;
      for(;;) {
        request??=compose();remember(request);
        try {row=await conversationsClient.send(conversation.id, request);break;}
        catch(err) {
          if(!wasRefused(err))throw err;
          remember(null);
          if(!earlier||sameDraft(request))throw err;
          earlier=false;request=null;
        }
      }
      const sent=request;
      remember(null);try {if ((sessionStorage.getItem(storageKey) ?? "").trim() === sent.content) sessionStorage.removeItem(storageKey);} catch {}
      attachments.clearSent(sent.attachments??[]);
      if (!mountedRef.current) return;
      mergeMessages([row]);setDraft(current => current.trim()===sent.content ? "" : current);
      inputRef.current?.focus();
    } catch(err) {if(mountedRef.current){
      cancelOptimistic();
      if(!wasRefused(err))setUnconfirmedSendError(String(err));
      else setRefusedSend(isTooLarge(err)?{size}:{error:errorText(err)});
    }}
    finally {if(mountedRef.current)setSending(false);}
  };

  const requestSoftBreak = async () => {
    if (!activeResponse || breakBusy || breakRequested) return;
    // Keep the complete first request stable across a lost HTTP response.
    // The visible stream may move from the synthetic ack id to a provider
    // call id while the retry is pending; changing the idempotency key or
    // target_call_id at that point could queue a duplicate break.
    const request = breakRequestRef.current ?? {
      callId: activeResponse.callId,
      agentId: activeResponse.agentId,
      clientId: newClientMessageId(),
    };
    breakRequestRef.current = request;
    setBreakBusy(true);
    setSendError(""); setUnconfirmedSendError("");
    try {
      const row = await apiPost<Message>(`/messages?chat_id=${encodeURIComponent(conversation.id)}`,
        softBreakMessageInput(conversation.lead_agent_id, {
          callId: request.callId,
          agentId: request.agentId,
        }, request.clientId),
        conversation.project_id,
      );
      mergeMessages([row]);
      setBreakRequested(true);
    } catch (err) {
      setSendError(err instanceof Error ? err.message : String(err));
    } finally {
      setBreakBusy(false);
    }
  };

  const onAction = useCallback(async (messageId: number, actionId: string, note: string) => {
    const result = await conversationsClient.act(messageId, actionId, note);
    mergeMessages([result.message]);
    onActed();
  }, [conversationsClient, mergeMessages, onActed]);
  const onQueueEdit = async (message: Message, content: string) => {
    const row=await conversationsClient.editQueued(conversation.id, message.id, content);
    if(mountedRef.current)mergeMessages([row]);
  };
  const onQueueRemove = async (message: Message) => {
    const row=await conversationsClient.removeQueued(conversation.id, message.id);
    if(mountedRef.current)mergeMessages([row]);
  };
  const onQueueSteer = async (message: Message) => {
    const row=await conversationsClient.steerQueued(conversation.id, message.id);
    if(mountedRef.current)mergeMessages([row]);
  };

  // Draft edits should leave the transcript and its message rows intact.
  const { messageNodes, streamNode, hasTranscript } = useMemo(() => {
    const agentName = (id?: number) => showAgentNames && id
      ? agentNames[id] || (id === conversation.lead_agent_id ? conversation.lead_agent_name : undefined) || t("common.agent")
      : undefined;
    // Calls still being written belong under the heading the model wrote
    // before them in the same response, until Core runs them.
    const liveRequest = (p: LiveResponseProgress) => p.activity_title
      && !headings.some(h => h.agent_id === p.agent_id && h.call_id === p.activity_call_id && h.request_id)
      ? {requestId:`live:${p.run_id}`} : {};
    const preparingTools: TimelineTool[] = progresses.flatMap(p => (p.phase === "preparing_tool" || p.phase === "running") && p.tool_name && isVisibleChatTool(p.tool_name)
      && !activities.some(tool=>tool.agent_id===p.agent_id && tool.thread_id===p.thread_id && tool.call_id===p.call_id)
      ? [{id:`preparing-${p.run_id}-${p.call_id}`,callId:p.call_id,agentId:p.agent_id ?? 0,threadId:p.thread_id ?? "",name:p.tool_name,reason:p.tool_reason ?? "",argBytes:p.phase === "preparing_tool" ? p.tool_arg_bytes : undefined,state:"preparing" as const,startedAt:Date.parse(p.tool_started_at ?? "") || p.sourceAt,...liveRequest(p)}]
      : []).concat(progresses.flatMap(p => p.phase === "idle" ? [] : (p.ready_tools ?? []).filter(r => r.call_id !== p.call_id && isVisibleChatTool(r.tool_name)
      && !activities.some(tool=>tool.agent_id===p.agent_id && tool.thread_id===p.thread_id && tool.call_id===r.call_id))
      .map(r => ({id:`preparing-${p.run_id}-${r.call_id}`,callId:r.call_id,agentId:p.agent_id ?? 0,threadId:p.thread_id ?? "",name:r.tool_name,reason:r.reason ?? "",argBytes:r.arg_bytes,state:"preparing" as const,ready:true,startedAt:Date.parse(r.started_at) || p.sourceAt,...liveRequest(p)}))));
    const timelineHeadings: TimelineHeading[] = [...headings.map(toTimelineHeading),
      ...progresses.flatMap(p => p.phase !== "idle" && liveRequest(p).requestId
        ? [{id:`live-heading-${p.run_id}`,agentId:p.agent_id ?? 0,threadId:p.thread_id ?? "",requestId:`live:${p.run_id}`,title:p.activity_title!,status:"running",startedAt:p.sourceAt,live:true}]
        : [])];
    const visibleMessages = voiceTranscriptMessages(messages.filter(message => message.queue_state !== "cancelled" && (archived || message.queue_state !== "queued")));
    // Sent, delivered and read: always under the person's latest message,
    // on hover or focus under earlier ones.
    const statusShown = showMessageStatus && receiptsEnabled && !archived;
    const latestUserMessageId = statusShown ? visibleMessages.reduce((id, m) => m.role === "user" && m.id > id ? m.id : id, 0) : 0;
    const receiptAgentName = (id: number) => agentNames[id] || (id === conversation.lead_agent_id ? conversation.lead_agent_name : undefined) || t("common.agent");
    const statusNow = Date.now();
    // A spawn row whose thread is linked to this conversation shows as a
    // worker card. Nested workers render inside their parent's card.
    const workerBySpawn = new Map<string, ConversationWorker>();
    for (const w of workers) if (w.spawn_call_id) {
      const key = spawnKey(w.agent_id, w.parent_thread_id, w.spawn_call_id);
      const previous = workerBySpawn.get(key);
      if (!previous || previous.id < w.id) workerBySpawn.set(key, w);
    }
    const workerFor = (tool: TimelineTool) => workerBySpawn.get(spawnKey(tool.agentId, tool.threadId, tool.callId));
    // Helpers this response is waiting on: unfinished workers its thread
    // spawned directly.
    const waitingHelpers = (agentId?: number, threadId?: string) => workers.filter(w => w.agent_id === agentId && w.spawn_call_id
      && (!threadId || w.parent_thread_id === threadId) && workerUnfinished(w)).length;
    // An open heading without calls stands alone only while the response
    // that wrote it is still running; a heading left open shows nothing.
    const responseSince = (afterMessageId: number | undefined, fallback?: number) => {
      const anchor = messages.find(message => message.id === afterMessageId);
      return anchor?.role === "user" ? Date.parse(anchor.created_at) : fallback ?? Infinity;
    };
    const openHeadingVisible = (heading: TimelineHeading) =>
      progresses.some(p => p.phase !== "idle" && p.agent_id === heading.agentId && (!p.thread_id || p.thread_id === heading.threadId)
        && heading.startedAt >= responseSince(p.after_message_id, Date.parse(p.started_at)))
      || bubbles.some(b => !b.done && b.agentId === heading.agentId && (!b.threadId || b.threadId === heading.threadId)
        && heading.startedAt >= responseSince(b.afterMessageId, b.createdAt));
    const timeline = buildChatTimeline(visibleMessages,[...activities.map(toChatToolActivity),...preparingTools],Date.now(),bubbles.filter(b=>b.text).map(b=>({id:`${b.agentId}:${b.callId}:${b.runId}`,text:b.text,agentId:b.agentId,startedAt:b.createdAt ?? Date.now()})),timelineHeadings,{openHeadingVisible}).filter(item => item.kind !== "day" && item.kind !== "time");
    const ownsToolGroup = (response: Parameters<typeof responseToolGroup>[0]) => Boolean(responseToolGroup(response,timeline,messages));
    const progressShowsThinking = (p: LiveResponseProgress) => {
      const belongsToResponse = (m: Message) => m.id > p.after_message_id
        && (p.after_message_id > 0 || Date.parse(m.created_at) >= Date.parse(p.started_at));
      if (messages.some(m => m.role === "agent" && !m.component_kind && m.phase === "final" && m.agent_id === p.agent_id && !m.metadata?.note && belongsToResponse(m))) return false;
      if (awaitingProgressMessage(p)) return true;
      if (p.phase === "waiting") return false;
      const approvalDelivered = messages.some(m => m.role === "agent" && m.component_kind === "approval" && m.agent_id === p.agent_id && belongsToResponse(m));
      return p.phase !== "idle" && !approvalDelivered
        && !ownsToolGroup({agentId:p.agent_id,threadId:p.thread_id,afterMessageId:p.after_message_id,createdAt:Date.parse(p.started_at)})
        && !bubbles.some(b=>b.agentId===p.agent_id && b.text && !b.done);
    };
    const waitingToolGroups = new Set<string>();
    for (const p of progresses) if (progressShowsThinking(p) && !awaitingProgressMessage(p)) {
      const key = responseWaitingToolGroup({agentId:p.agent_id,threadId:p.thread_id,afterMessageId:p.after_message_id,createdAt:Date.parse(p.started_at)},timeline,messages);
      if (key) waitingToolGroups.add(key);
    }
    for (const b of bubbles) if (!b.text && pendingResponsePhase(b, activities, messages) !== null && !progresses.some(p=>p.agent_id===b.agentId)) {
      const key = responseWaitingToolGroup(b,timeline,messages);
      if (key) waitingToolGroups.add(key);
    }
    const waitsInToolGroup = (response: Parameters<typeof responseToolGroup>[0]) => {
      const key = responseWaitingToolGroup(response,timeline,messages);
      return Boolean(key && waitingToolGroups.has(key));
    };
    // A timed wait before the final reply: when its next check is due, or NaN.
    const waitingWakeAt = (p: LiveResponseProgress) => {
      if (p.phase !== "waiting" || awaitingProgressMessage(p)) return NaN;
      const answered = messages.some(m => m.role === "agent" && !m.component_kind && m.phase === "final" && m.agent_id === p.agent_id
        && !m.metadata?.note && m.id > p.after_message_id);
      return answered ? NaN : Date.parse(p.wake_at ?? "");
    };
    // The wait shows on the response's last tool row, in place of its reason,
    // as Thinking does after a call. Only without such a row (an
    // acknowledgement alone, or calls that started helpers) does it get a row
    // of its own.
    const waitingUntilByToolGroup = new Map<string, number>();
    const waitsOnToolRow = new Set<LiveResponseProgress>();
    for (const p of progresses) {
      const wakeAt = waitingWakeAt(p);
      if (!Number.isFinite(wakeAt)) continue;
      const key = responseWaitingToolGroup({agentId:p.agent_id,threadId:p.thread_id,afterMessageId:p.after_message_id,createdAt:Date.parse(p.started_at)},timeline,messages);
      const item = key ? timeline.find(entry => entry.key === key) : undefined;
      const tools = item?.kind === "toolGroup" ? item.tools : item?.kind === "tool" ? [item.tool] : [];
      if (!key || !tools.length || tools.some(tool => workerFor(tool))) continue;
      waitingUntilByToolGroup.set(key, wakeAt);
      waitsOnToolRow.add(p);
    }

    type WorkTimelineItem = Extract<typeof timeline[number], { kind: "tool" | "toolGroup" | "heading" }>;
    const renderWorkItem = (item: WorkTimelineItem): ReactNode => {
      if (item.kind === "heading") return <ChatOpenHeading key={item.key} heading={item.heading} />;
      const tools = item.kind === "toolGroup" ? item.tools : [item.tool];
      const linked = tools.filter(tool => workerFor(tool));
      const plain = linked.length ? tools.filter(tool => !workerFor(tool)) : tools;
      const waiting = waitingToolGroups.has(item.key);
      const waitingUntil = waitingUntilByToolGroup.get(item.key);
      const owner = tools[tools.length - 1];
      const helpers = waiting && owner ? waitingHelpers(owner.agentId, owner.threadId) : 0;
      // The helpers these spawns started, newest incarnation once each.
      const group = [...new Map(linked.map(tool => [workerFor(tool)!.id, workerFor(tool)!])).values()];
      const spawnReasons = new Map(linked.map(tool => [workerFor(tool)!.id, tool.reason]));
      // The group line already says its own helpers are working.
      const waitingElsewhere = helpers - group.filter(workerUnfinished).length;
      return <Fragment key={item.key}>
        {plain.length > 0 && <ChatToolActivity
          tools={plain}
          parallel={item.kind === "toolGroup" && item.parallel && plain.length > 1}
          expanded={expandedToolGroups.has(item.key)}
          onToggle={() => toggleToolGroup(item.key)}
          waitingForModel={(waiting || waitingUntil !== undefined) && linked.length === 0}
          waitingLabel={helpers > 0 ? t("worker.waitingHelpers", { count: helpers }) : undefined}
          waitingUntil={waitingUntil}
          heading={item.kind === "toolGroup" ? item.heading : undefined}
          registry={toolVisualRegistry}
          detailsId={`tools-${conversation.id}-${item.key.replace(/[^a-zA-Z0-9_-]/g, "-")}`}
          showCompletion={showToolCompletion}
          showDuration={showToolDuration}
        />}
        {group.length > 0 && <HelperGroup
          key={`helpers-${group[0]!.id}`}
          workers={group}
          all={workers}
          registry={toolVisualRegistry}
          spawnReasons={spawnReasons}
          onOpen={worker => openHelper(worker.id)}
          defaultExpanded={showHelperSteps || undefined}
        />}
        {waiting && group.length > 0 && (helpers === 0 || waitingElsewhere > 0) && <ThinkingMessagePlaceholder helpers={helpers} />}
      </Fragment>;
    };
    // Compact activity folds each stretch of an agent's work into one bubble
    // while it is live; once done, an optional line goes under the reply.
    const compact = activityMode === "compact";
    const work = compact ? compactWorkRuns(timeline) : undefined;
    const runLive = (run: CompactWorkRun) => run.items.some(item => item.kind === "heading" || waitingToolGroups.has(item.key) || waitingUntilByToolGroup.has(item.key))
      || run.tools.some(tool => tool.state === "running" || tool.state === "preparing")
      // Helpers still working count until the agent replies.
      || (!run.replyKey && run.tools.some(tool => { const worker = workerFor(tool); return Boolean(worker && workerUnfinished(worker)); }));
    const compactAgent = (agentId?: number) => agentDirectory.find(agent => agent.id === agentId);
    const compactDetailsId = (key: string) => `steps-${conversation.id}-${key.replace(/[^a-zA-Z0-9_-]/g, "-")}`;
    const compactSteps = (run: CompactWorkRun) => openCompactRuns.has(run.key)
      ? <div id={compactDetailsId(run.key)} className="chat-compact-steps">{run.items.map(renderWorkItem)}</div> : null;
    const afterReply = (run: CompactWorkRun) => compactOptions.afterReply === "steps" && run.tools.length > 0 ? <div key={`after-${run.key}`} className="chat-compact-after">
      <CompactStepsLink count={run.tools.length} expanded={openCompactRuns.has(run.key)} onToggle={() => toggleCompactRun(run.key)} detailsId={compactDetailsId(run.key)} />
      {compactSteps(run)}
    </div> : null;
    const compactRun = (run: CompactWorkRun): ReactNode => {
      if (!runLive(run)) return run.replyKey ? null : afterReply(run);
      const expandable = compactOptions.expandable;
      return <Fragment key={run.key}>
        <CompactActivityBubble options={compactOptions} registry={toolVisualRegistry} tool={compactFocusTool(run.tools)} agent={compactAgent(run.agentId)} title={run.title}
          expanded={expandable && openCompactRuns.has(run.key)} onToggle={expandable ? () => toggleCompactRun(run.key) : undefined} detailsId={compactDetailsId(run.key)} />
        {expandable && compactSteps(run)}
      </Fragment>;
    };
    const repliedRuns = (key: string) => work?.runsByReply.get(key)?.filter(run => !runLive(run)).map(afterReply);
    const compactWait = (key: string, agentId?: number) => <CompactActivityBubble key={key} options={compactOptions} registry={toolVisualRegistry} agent={compactAgent(agentId)} />;
    const messageNodes = <>
      {hasOlder && <button type="button" className="text-sm text-accent" onClick={loadOlder}>{t("chat.loadEarlierMessages")}</button>}
      {timeline.map(item => {
        if (item.kind === "toolGroup" || item.kind === "tool" || item.kind === "heading") {
          if (!work) return renderWorkItem(item);
          const run = work.runByItem.get(item.key);
          return run && run.items[0] === item ? compactRun(run) : null;
        }
        if (item.kind === "stream") {
          const name = agentName(item.stream.agentId);
          return <div key={item.key}>
            {name && <p className="mb-2 text-[10px] font-semibold uppercase text-text-muted">{name}</p>}
            <StreamingBubble text={item.stream.text} />
            {repliedRuns(item.key)}
          </div>;
        }
        const message = item.message;
        return <div key={item.key} className="chat-message-entry">
          <fieldset disabled={archived} className="min-w-0">
            <MessageRow message={message} agentName={message.role === "agent" ? agentName(message.agent_id) : undefined} onAction={onAction} />
          </fieldset>
          {repliedRuns(item.key)}
          {message.role === "agent" && turnWork(message.metadata) && (!compact || compactOptions.afterReply === "work") && <div className="mt-1"><TurnWorkFooter work={turnWork(message.metadata)!} /></div>}
          {statusShown && message.role === "user" && (() => {
            if (deliveries.some(d => d.message_id === message.id && ["failed", "ambiguous"].includes(d.status))) return null;
            const line = messageStatusLine(receipts.filter(r => r.message_id === message.id), receiptAgentName, {t, dateTime}, statusNow);
            return line && <p className={`chat-message-status ${message.id === latestUserMessageId ? "" : "chat-message-status-earlier"}`} data-state={line.state} title={line.title}>{line.text}</p>;
          })()}
          {deliveries.filter(d => d.message_id === message.id && ["failed", "ambiguous"].includes(d.status)).map(d => (
            <div key={d.id} role="status" className={`mt-2 text-xs text-error ${message.role === "user" ? "text-right" : ""}`}>
              <span>{t(d.status === "ambiguous" ? "chat.deliveryUnconfirmed" : "chat.deliveryFailed")}</span>
              <button type="button" disabled={archived} className="ml-2 text-accent disabled:opacity-40" onClick={() => retryDelivery(d)}>{t(d.status === "ambiguous" ? "chat.retryDuplicate" : "chat.retryDelivery")}</button>
            </div>
          ))}
        </div>;
      })}
    </>;
    const streamNode = bubbles.length || progresses.some(p => p.phase !== "idle" || awaitingProgressMessage(p)) ? <>
      {bubbles.map(b => {
        const phase = pendingResponsePhase(b, activities, messages);
        if (b.text || phase === null || ownsToolGroup(b) || waitsInToolGroup(b) || progresses.some(p => p.agent_id === b.agentId)) return null;
        if (compact) return compactWait(`${b.agentId}:${b.callId}:${b.runId}`, b.agentId);
        return <ThinkingMessagePlaceholder key={`${b.agentId}:${b.callId}:${b.runId}`} preparing={b.optimistic} helpers={waitingHelpers(b.agentId, b.threadId)} />;
      })}
      {progresses.map(p => {
        if (p.phase === "waiting" && !awaitingProgressMessage(p)) {
          const wakeAt = waitingWakeAt(p);
          if (!Number.isFinite(wakeAt) || waitsOnToolRow.has(p)) return null;
          return compact ? compactWait(`waiting-${p.agent_id}`, p.agent_id) : <WaitingMessagePlaceholder key={`waiting-${p.agent_id}`} wakeAt={wakeAt} />;
        }
        if (!progressShowsThinking(p)) return null;
        if (!awaitingProgressMessage(p) && waitsInToolGroup({agentId:p.agent_id,threadId:p.thread_id,afterMessageId:p.after_message_id,createdAt:Date.parse(p.started_at)})) return null;
        if (compact) return compactWait(`progress-${p.agent_id}`, p.agent_id);
        return <ThinkingMessagePlaceholder key={`progress-${p.agent_id}`} helpers={waitingHelpers(p.agent_id, p.thread_id)} />;
      })}
    </> : null;
    return { messageNodes, streamNode, hasTranscript: timeline.length > 0 };
  }, [
    activities, agentNames, archived, awaitingProgressMessage, bubbles, conversation.id, headings,
    conversation.lead_agent_id, conversation.lead_agent_name, deliveries, expandedToolGroups,
    hasOlder, loadOlder, messages, onAction, progresses, retryDelivery, showAgentNames,
    showToolCompletion, showToolDuration, showHelperSteps, t, toggleToolGroup, toolVisualRegistry, workers, openHelper,
    receipts, receiptsEnabled, showMessageStatus, dateTime,
    activityMode, compactOptions, openCompactRuns, toggleCompactRun, agentDirectory,
  ]);
  const openWorker = helperDetail.openId === null ? undefined : workers.find(worker => worker.id === helperDetail.openId);
  const openWorkerParent = openWorker ? workers.filter(worker => worker.agent_id === openWorker.agent_id && worker.thread_id === openWorker.parent_thread_id).sort((a, b) => b.id - a.id)[0] : undefined;
  const openSpawnReason = openWorker?.spawn_call_id ? activities.find(tool => tool.agent_id === openWorker.agent_id && tool.thread_id === openWorker.parent_thread_id && tool.call_id === openWorker.spawn_call_id)?.reason : undefined;
  const helperDetailNode = openWorker ? <HelperDetail
    key={openWorker.id}
    worker={openWorker}
    all={workers}
    chatId={conversation.id}
    registry={toolVisualRegistry}
    spawnReason={openSpawnReason}
    canStop={!archived && conversation.audience !== "public"}
    parent={openWorkerParent}
    onOpen={worker => openHelper(worker.id)}
    onClose={() => openHelper(null)}
  /> : null;

  return (<>
    <ConversationChatView
      queuedMessages={<QueuedMessages key={conversation.id} messages={queuedMessages} canSteer={resolvedAgentOnline!==false&&connected&&!voiceActive} onEdit={onQueueEdit} onRemove={onQueueRemove} onSteer={onQueueSteer}/>}
      voiceControl={!archived && conversation.audience !== "public" && conversation.kind === "direct" ? <VoiceControls client={conversationsClient} chatId={conversation.id} disabled={Boolean(activeResponse) || sending} onActiveChange={setVoiceActive} onTranscript={text => setDraft(current => [current.trimEnd(), text].filter(Boolean).join(" "))}/> : undefined}
      voiceActive={voiceActive}
      contextChip={showPageContext ? <PageContextChip context={sharedPage.context} prefix={contextLabel || "Using context"} onRemove={sharedPage.dismiss} /> : undefined}
      attachments={attachments}
      agentIdentity={showsAgentAvatar(agentAvatars, "header") ? <ConversationIdentity conversation={conversation} agents={agentDirectory} size="md"/> : undefined}
      title={conversation.title}
      subtitle={`${conversation.lead_agent_name || t("chat.agentName", { id: String(conversation.lead_agent_id) })}${conversation.origin !== "web" ? t("chat.via", { origin: conversation.origin }) : ""}`}
      publicAudience={conversation.audience === "public"}
      connected={connected}
      archived={archived}
      agentOnline={resolvedAgentOnline}
      messageNodes={messageNodes}
      hasMessages={hasTranscript || queuedMessages.length > 0}
      streamNode={streamNode}
      emptyMessage={emptyMessage}
      welcomeText={welcomeText}
      suggestions={suggestions}
      replySuggestion={replySuggestion?.text}
      onAcceptReplySuggestion={acceptReplySuggestion}
      onDismissReplySuggestion={nextReply.dismiss}
      onSuggestion={(suggestion) => { void insertText(suggestion.text); }}
      leadingAction={leadingAction}
      headerActions={headerActions}
      bottomRef={bottomRef}
      inputRef={inputRef}
      draft={draft}
      sending={sending}
      responseActive={Boolean(activeResponse)}
      breakBusy={breakBusy}
      breakRequested={breakRequested}
      sendError={unconfirmedSendError ? t("chat.sendUnconfirmed", { error: unconfirmedSendError }) : refusedSend ? ("size" in refusedSend ? t("chat.messageTooLong", { size: kilobytes(refusedSend.size), limit: kilobytes(MESSAGE_TEXT_LIMIT) }) : t("chat.sendRefused", { error: refusedSend.error })) : sendError || (historyError ? t("chat.historyFailed", { error: historyError }) : "")}
      archiveBusy={archiveBusy}
      confirmDelete={confirmDelete}
      onDraftChange={(text)=>{if(text.length)nextReply.dismiss();setDraft(text)}}
      onComposerKeyDown={(event) => {
        if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing) {
          event.preventDefault();
          send();
        }
      }}
      onSend={send}
      onSoftBreak={requestSoftBreak}
      onOpenDetails={onOpenDetails}
      onUnarchive={() => setArchived(false)}
      onRequestDelete={() => setConfirmDelete(true)}
      onCancelDelete={() => setConfirmDelete(false)}
      onDelete={deleteConversation}
    />
    {helperDetail.place(helperDetailNode)}
    <WorkspaceRestoredCards project={conversation.project_id} conversation={conversation.id} messages={messages} />
  </>);
});

// ─── inbox tab ───────────────────────────────────────────────────────

function priorityBadge(item: InboxItem): { label: string; cls: string } {
  const kind = item.message.component_kind;
  const severity = item.message.severity;
  if (kind === "interactive") return {label:"question",cls:"bg-accent text-bg"};
  if (kind === "approval") return { label: "approval", cls: "bg-accent text-bg" };
  if (kind === "alert" && severity === "error") return { label: "error", cls: "bg-error text-bg" };
  if (kind === "alert" && severity === "warn") return { label: "warn", cls: "bg-warn text-bg" };
  if (kind === "alert") return { label: "alert", cls: "bg-bg-hover text-text-muted" };
  return { label: "report", cls: "bg-bg-hover text-text-muted" };
}

function InboxTab({
  onOpenConversation,
  projectId,
  instanceId,
  visible = true,
}: {
  onOpenConversation: (conversationID: string) => void;
  projectId: string;
  instanceId?: number;
  visible?: boolean;
}) {
  const { t, relativeTime, statusLabel } = useConversationLocalization();
  const { conversationsClient, apiGet, apiPost, apiPatch, apiDelete } = useConversationAPI();
  const [items, setItems] = useState<InboxItem[]>([]);
  const [note, setNote] = useState("");
 const [total, setTotal] = useState<number | null>(null);
  const [cursor,setCursor]=useState("");
  const expandedRef=useRef(false);
  const scrollRef=useRef<HTMLDivElement|null>(null);
  const scrollPositionRef=useRef(0);
  useLayoutEffect(() => {if(visible && scrollRef.current)scrollRef.current.scrollTop=scrollPositionRef.current;},[visible,items.length]);

  const load = useCallback(async () => {
    try {
      const inbox = await apiGet<InboxPage>(
        agentScopedPath("/inbox?page=1&limit=100", instanceId),
        projectId,
      );
      setItems(inbox.items);setCursor(inbox.next_cursor);expandedRef.current=false;
      setTotal(inbox.total); setNote("");
    } catch (err) {
      setNote(err instanceof Error ? err.message : String(err));
    }
  }, [projectId, instanceId]);

  useEffect(() => {
    load();
    const interval = window.setInterval(()=>{if(!expandedRef.current)void load();}, 15000);
    return () => window.clearInterval(interval);
  }, [load]);

  const loadMore=async()=>{try{const page=await apiGet<InboxPage>(agentScopedPath(`/inbox?page=1&limit=100&cursor=${encodeURIComponent(cursor)}`,instanceId),projectId);setItems(current=>[...current,...page.items.filter(i=>!current.some(old=>old.message.id===i.message.id))]);setCursor(page.next_cursor);expandedRef.current=true;}catch(err){setNote(String(err));}};
  const act = async (messageId: number, actionId: string, actionNote: string) => {
    await apiPost(`/message-action`, { message_id: messageId, action_id: actionId, note: actionNote }, projectId);
    load();
  };

  const dismiss = async (messageId: number) => {
    try {
      await apiPost(`/message-dismiss`, { message_id: messageId }, projectId);
      load();
    } catch (err) {
      setNote(err instanceof Error ? err.message : String(err));
    }
  };

  return (
    <div className="flex-1 min-h-0 flex flex-col">
      <div ref={scrollRef} onScroll={event=>{scrollPositionRef.current=event.currentTarget.scrollTop;}} className="flex-1 min-h-0 overflow-auto p-4 flex flex-col gap-3">
 <div className="flex gap-3 text-xs"><button className="text-accent" onClick={load}>{t("inbox.refresh")}</button>{cursor&&<button className="text-accent" onClick={loadMore}>{t("inbox.loadMore")}</button>}</div>
        {items.length === 0 ? (
          <div className="flex-1 flex flex-col items-center justify-center gap-3 text-text-muted">
            <span className="text-text-dim">
              <Glyph d={GLYPH_INBOX} size={32} />
            </span>
            <p className="text-sm">{t("inbox.empty")}</p>
            <p className="text-xs text-text-dim text-center">
              {t("inbox.priorityHint")}
            </p>
          </div>
        ) : (
          items.map((item) => {
            const badge = priorityBadge(item);
            return (
              <div key={item.message.id} className="rounded-md border border-border bg-bg p-0.5">
                <div className="flex items-center gap-2 px-2.5 pt-2 text-xs">
                  <span className={`px-1.5 py-0.5 rounded ${badge.cls}`}>{statusLabel(badge.label)}</span>
                  <span className="text-text-dim">{relativeTime(item.message.created_at)}</span>
                  <span className="ml-auto flex items-center gap-1">
                    <button
                      type="button"
                      onClick={() => onOpenConversation(item.message.conversation_id)}
                      className="px-1.5 py-0.5 rounded text-text-muted hover:text-text hover:bg-bg-input"
                      title={t("chat.open")}
                    >
                      <Glyph d={GLYPH_CHAT} size={13} />
                    </button>
                    {item.message.component_kind !== "approval" && item.message.component_kind !== "interactive" && (
                      <button
                        type="button"
                        onClick={() => dismiss(item.message.id)}
                        className="px-1.5 py-0.5 rounded text-text-muted hover:text-text hover:bg-bg-input"
                        title={t("common.dismiss")}
                      >
                        <Glyph d={GLYPH_X} size={13} />
                      </button>
                    )}
                  </span>
                </div>
                <div className="p-2">
                  <MessageCards message={item.message} onAction={act} projectId={item.project_id??projectId} />
                </div>
              </div>
            );
          })
        )}
      </div>
      <footer className="shrink-0 border-t border-border px-4 py-2 text-xs text-text-muted">
        {note || (total !== null ? t("inbox.count", { count: total }) : "")}
      </footer>
    </div>
  );
}

type LocalizedNotice = { key: ConversationMessageKey; params?: ConversationMessageParams };
const noticeMessage = (key: ConversationMessageKey, params?: ConversationMessageParams): LocalizedNotice => ({ key, params });

// ─── Telegram transport tab ─────────────────────────────────────────

function TelegramTab({ projectId, conversations }: { projectId: string; conversations: Conversation[] }) {
  const { t, dateTime, statusLabel } = useConversationLocalization();
  const { conversationsClient, apiGet, apiPost, apiPatch, apiDelete } = useConversationAPI();
  const [connections, setConnections] = useState<TelegramConnectionView[]>([]);
  const [bindings, setBindings] = useState<TelegramBindingView[]>([]);
  const [policies, setPolicies] = useState<TelegramIntakePolicy[]>([]);
  const [requests, setRequests] = useState<TelegramAccessRequest[]>([]);
  const [blockedRequests, setBlockedRequests] = useState<TelegramAccessRequest[]>([]);
  const [agents, setAgents] = useState<AgentInfo[]>([]);
  const [connectionId, setConnectionId] = useState("");
  const [mode, setMode] = useState<"pairing" | "public" | "closed">("pairing");
  const dirtyPolicyRef=useRef(false);
  const policyConnectionRef=useRef("");
  const [agentId, setAgentId] = useState("");
  const [defaultTitle, setDefaultTitle] = useState("Telegram conversation");
  const [requireMention, setRequireMention] = useState(true);
  const [inviteConversation, setInviteConversation] = useState("");
  const [inviteKind, setInviteKind] = useState<"private" | "group">("private");
  const [inviteURL, setInviteURL] = useState("");
  const [inviteExpiresAt, setInviteExpiresAt] = useState("");
  const [setupStep, setSetupStep] = useState<1 | 2 | 3>(1);
  const [requestTargets, setRequestTargets] = useState<Record<string, string>>({});
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [manualConversation, setManualConversation] = useState("");
  const [manualChat, setManualChat] = useState("");
  const [manualUsers, setManualUsers] = useState("");
  const [busy, setBusy] = useState("");
  const [notice, setNotice] = useState<string | LocalizedNotice>("");

  const load = useCallback(async () => {
    try {
      const [connectionData, bindingData, policyData, accessData, agentData] = await Promise.all([
        apiGet<{ connections: TelegramConnectionView[] }>("/telegram-connections", projectId),
        apiGet<{ bindings: TelegramBindingView[] }>("/telegram-bindings", projectId),
        apiGet<{ policies: TelegramIntakePolicy[] }>("/telegram-intake", projectId),
        apiGet<{ requests: TelegramAccessRequest[]; blocked: TelegramAccessRequest[] }>("/telegram-access", projectId),
        apiGet<AgentInfo[]>("/agents", projectId),
      ]);
      setConnections(connectionData.connections ?? []);
      setBindings(bindingData.bindings ?? []);
      setPolicies(policyData.policies ?? []);
      setRequests(accessData.requests ?? []);
      setBlockedRequests(accessData.blocked ?? []);
      setAgents(agentData ?? []);
      setConnectionId((current) => current && connectionData.connections.some((item) => String(item.connection_id) === current)
        ? current
        : String(connectionData.connections.find((item) => item.enabled)?.connection_id ?? connectionData.connections[0]?.connection_id ?? ""));
      setManualConversation((current) => current && conversations.some((item) => item.id === current) ? current : conversations[0]?.id ?? "");
    } catch (err) {
      setNotice(err instanceof Error ? err.message : String(err));
    }
  }, [projectId]);

  useEffect(() => { load(); }, [load]);

  const connection = connections.find((item) => String(item.connection_id) === connectionId) ?? null;
  const policy = policies.find((item) => String(item.connection_id) === connectionId) ?? null;
  const currentBindings = bindings.filter((item) => String(item.connection_id) === connectionId);
  const currentRequests = requests.filter((item) => String(item.connection_id) === connectionId);
  const currentBlocked = blockedRequests.filter((item) => String(item.connection_id) === connectionId);
  const selectableAgents = agents.filter((item) => item.attached !== false);

  useEffect(() => {
    if(policyConnectionRef.current!==connectionId){policyConnectionRef.current=connectionId;dirtyPolicyRef.current=false;}
    if(dirtyPolicyRef.current)return;
    if (policy) {
      setMode(policy.mode);
      setAgentId(String(policy.default_agent_id || ""));
      setDefaultTitle(policy.default_title || "Telegram conversation");
      setRequireMention(policy.require_group_mention);
    } else {
      setMode("pairing");
      setAgentId(String(selectableAgents[0]?.id ?? agents[0]?.id ?? ""));
      setDefaultTitle("Telegram conversation");
      setRequireMention(true);
    }
  }, [connectionId, Boolean(policy), agents.length === 0]);

  useEffect(() => {
    setInviteURL("");
    setInviteExpiresAt("");
  }, [connectionId, inviteConversation, inviteKind]);

  useEffect(() => {
    setSetupStep(!connection?.enabled ? 1 : !policy ? 2 : 3);
  }, [connectionId, connection?.enabled, policy?.connection_id]);

  const run = async (key: string, action: () => Promise<LocalizedNotice | void>, refresh = true) => {
    setBusy(key);
    setNotice("");
    try {
      const result = await action();
      if (result) setNotice(result);
      if (refresh) await load();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy("");
    }
  };

  const activate = () => connection && run("activate", async () => {
    const result = await apiPost<TelegramConnectionView>("/telegram-connections", { connection_id: connection.connection_id }, projectId);
    setSetupStep(2);
    return result.bot_username ? noticeMessage("telegram.namedConnected", { name: `@${result.bot_username}` }) : noticeMessage("telegram.connected");
  });

  const deactivate = () => connection && run("deactivate", async () => {
    if (!window.confirm(t("telegram.confirmDisconnectBot", { name: connection.bot_username ? `@${connection.bot_username}` : connection.name }))) return;
    await apiDelete(`/telegram-connections?id=${connection.connection_id}`, projectId);
    setInviteURL("");
    setInviteExpiresAt("");
    setSetupStep(1);
    return noticeMessage("telegram.disconnected");
  });

  const savePolicy = () => run("policy", async () => {
    await apiPost("/telegram-intake", {
      connection_id: Number(connectionId), mode,
      default_agent_id: Number(agentId),
      default_title: defaultTitle, require_group_mention: requireMention,
    }, projectId);
    dirtyPolicyRef.current=false;
    setSetupStep(3);
    return mode === "pairing" ? noticeMessage("telegram.pairingActive") : mode === "public" ? noticeMessage("telegram.publicActive") : noticeMessage("telegram.closed");
  });

  const setAutoName = (enabled: boolean) => connection && run("auto-name", async () => {
    await apiPatch<TelegramConnectionView>("/telegram-connections", {
      connection_id: connection.connection_id,
      auto_name_enabled: enabled,
    }, projectId);
    return enabled
      ? noticeMessage("telegram.soleNameHint")
      : noticeMessage("telegram.nameRestored", { name: connection.original_bot_name || t("telegram.originalName") });
  });

  const setResponseFeedback = (mode: "live" | "typing" | "off") => connection && run("response-feedback", async () => {
    await apiPatch<TelegramConnectionView>("/telegram-connections", {
      connection_id: connection.connection_id,
      response_feedback: mode,
    }, projectId);
    return mode === "live" ? noticeMessage("telegram.previewActive")
      : mode === "typing" ? noticeMessage("telegram.typingActive")
      : noticeMessage("telegram.feedbackOff");
  });

  const createInvite = () => run("invite", async () => {
    const result = await apiPost<{ invite_url: string; expires_at: string }>("/telegram-invites", {
      connection_id: Number(connectionId), conversation_id: inviteConversation, chat_type: inviteKind,
    }, projectId);
    setInviteURL(result.invite_url);
    setInviteExpiresAt(result.expires_at);
    return noticeMessage("telegram.inviteCreated");
  }, false);

  const resolveRequest = (request: TelegramAccessRequest, action: "approve" | "dismiss" | "block" | "unblock") => run(`${action}-${request.id}`, async () => {
    await apiPost("/telegram-access", { id: request.id, action, conversation_id: action === "approve" ? requestTargets[request.id] ?? "" : "" }, projectId);
    return action === "approve" ? noticeMessage("telegram.namedConnected", { name: request.display_name }) : action === "block" ? noticeMessage("telegram.namedBlocked", { name: request.display_name }) : action === "unblock" ? noticeMessage("telegram.canRequest", { name: request.display_name }) : noticeMessage("telegram.requestDismissed");
  });

  const removeBinding = (binding: TelegramBindingView) => run(`remove-${binding.id}`, async () => {
    if (!window.confirm(t("telegram.confirmDisconnectChat", { name: binding.chat_title || t("telegram.thisChat") }))) return;
    await apiDelete(`/telegram-bindings?id=${encodeURIComponent(binding.id)}`, projectId);
    return noticeMessage("telegram.namedDisconnected", { name: binding.chat_title || t("telegram.chat") });
  });

  const createManualBinding = (event: React.FormEvent) => {
    event.preventDefault();
    const allowed = manualUsers.split(",").map((item) => Number(item.trim())).filter((item) => Number.isSafeInteger(item) && item > 0);
    run("manual", async () => {
      await apiPost("/telegram-bindings", { connection_id: Number(connectionId), conversation_id: manualConversation, chat_id: manualChat.trim(), allowed_user_ids: allowed }, projectId);
      setManualChat("");
      setManualUsers("");
      return noticeMessage("telegram.routeCreated");
    });
  };

  const stepLabels = [t("telegram.connectStep"), t("telegram.accessStep"), t("telegram.inviteStep")] as const;

  return (
    <div className="flex-1 min-h-0 overflow-auto p-4">
      <div className="mx-auto max-w-4xl flex flex-col gap-4">
        <section className="rounded-md border border-border bg-bg-card p-4">
          <div className="flex gap-3">
            <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-accent text-bg"><Glyph d={GLYPH_CHAT} size={19} /></div>
            <div><h2 className="text-base font-semibold text-text">{t("telegram.title")}</h2><p className="mt-1 text-sm text-text-muted">{t("telegram.description")}</p><p className="mt-2 text-xs text-text-dim">{t("telegram.credentialsHint")}</p></div>
          </div>
          <div className="mt-4 flex items-center gap-3 rounded border border-border bg-bg px-3 py-2.5">
            <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full border border-accent text-xs font-semibold text-accent">{setupStep}</div>
            <div className="min-w-0"><p className="text-[10px] font-semibold uppercase tracking-wide text-text-dim">{t("telegram.stepCount", { step: setupStep, count: 3 })}</p><p className="text-sm font-medium text-text">{stepLabels[setupStep - 1]}</p></div>
            {setupStep > 1 && <button type="button" onClick={() => { setNotice(""); setSetupStep((setupStep - 1) as 1 | 2); }} disabled={busy !== ""} className="ml-auto rounded border border-border px-3 py-1.5 text-xs text-text-muted hover:bg-bg-input hover:text-text disabled:opacity-40">{t("common.back")}</button>}
          </div>
        </section>

        {setupStep === 1 && <section className="rounded-md border border-border bg-bg-card p-4">
          <div className="flex items-start gap-3"><div><h2 className="text-sm font-semibold text-text">{t("telegram.connection")}</h2><p className="mt-1 text-xs text-text-muted">{t("telegram.chooseConnection")}</p></div>{connection?.enabled && <span className={`ml-auto whitespace-nowrap rounded bg-bg-input px-2 py-1 text-xs ${connection.webhook_status === "healthy" ? "text-success" : "text-warn"}`}>{connection.webhook_status === "healthy" ? t("telegram.webhookHealthy") : connection.webhook_status === "drifted" ? t("telegram.webhookReplaced") : t("telegram.attention")}</span>}</div>
          {connections.length === 0 ? <div className="mt-4 rounded border border-border bg-bg px-3 py-3 text-xs text-text-muted">{t("telegram.noConnection")}</div> : <div className="mt-4 grid gap-3 sm:grid-cols-2"><label className="flex flex-col gap-1 text-xs text-text-muted">{t("telegram.bot")}<select value={connectionId} onChange={(event) => setConnectionId(event.target.value)} className="rounded border border-border bg-bg-input px-2.5 py-2 text-sm text-text">{connections.map((item) => <option key={item.connection_id} value={item.connection_id}>{item.bot_username ? `@${item.bot_username}` : item.name}</option>)}</select></label><div className="flex flex-wrap items-end gap-2"><button type="button" onClick={activate} disabled={busy !== ""} className="rounded bg-accent px-3 py-2 text-xs font-semibold text-bg disabled:opacity-40">{busy === "activate" ? t("common.connecting") : connection?.enabled ? t("telegram.reconnect") : t("telegram.activate")}</button>{connection?.bot_username && <a href={`https://t.me/${connection.bot_username}`} target="_blank" rel="noreferrer" className="rounded border border-border px-3 py-2 text-xs text-text-muted hover:bg-bg-input hover:text-text">{t("telegram.openBot")}</a>}{connection?.enabled && <button type="button" onClick={deactivate} disabled={busy !== ""} className="rounded px-2 py-2 text-xs text-error hover:bg-bg-input disabled:opacity-40">{busy === "deactivate" ? t("common.disconnecting") : t("common.disconnect")}</button>}</div></div>}
          {connection?.last_webhook_error && <p className="mt-3 text-xs text-error">{t("telegram.reports")} {connection.last_webhook_error}</p>}
          <p className="mt-3 text-xs text-text-dim">{t("telegram.activationHint")}</p>
          {connection?.enabled && <div className="mt-4 flex justify-end"><button type="button" onClick={() => { setNotice(""); setSetupStep(2); }} disabled={busy !== ""} className="rounded bg-accent px-3 py-2 text-xs font-semibold text-bg disabled:opacity-40">{t("common.continue")}</button></div>}
        </section>}

        {setupStep === 2 && connection?.enabled && <section className="rounded-md border border-border bg-bg-card p-4">
          <h2 className="text-sm font-semibold text-text">{t("telegram.chooseAccess")}</h2><p className="mt-1 text-xs text-text-muted">{t("telegram.policyHint")}</p>
          <div className="mt-4 grid gap-2 sm:grid-cols-3">{([ ["pairing", t("telegram.pairing"), t("telegram.pairingHint")], ["public", t("telegram.public"), t("telegram.publicHint")], ["closed", t("telegram.invitesOnly"), t("telegram.invitesOnlyHint")] ] as const).map(([value, title, description]) => <button key={value} type="button" aria-pressed={mode === value} onClick={() => {dirtyPolicyRef.current=true;setMode(value);}} className={`rounded border p-3 text-left ${mode === value ? "border-accent bg-bg-input" : "border-border bg-bg hover:bg-bg-input"}`}><span className="text-sm font-medium text-text">{title}</span><span className="mt-1 block text-xs leading-relaxed text-text-dim">{description}</span></button>)}</div>
          <div className="mt-4 grid gap-3 sm:grid-cols-2"><label className="flex flex-col gap-1 text-xs text-text-muted">{t("telegram.leadAgent")}<select value={agentId} onChange={(event) => {dirtyPolicyRef.current=true;setAgentId(event.target.value);}} className="rounded border border-border bg-bg-input px-2.5 py-2 text-sm text-text"><option value="">{t("telegram.selectAgent")}</option>{(selectableAgents.length ? selectableAgents : agents).map((agent) => <option key={agent.id} value={agent.id}>{agent.name}</option>)}</select></label><label className="flex flex-col gap-1 text-xs text-text-muted">{t("telegram.titlePrefix")}<input value={defaultTitle} onChange={(event) => {dirtyPolicyRef.current=true;setDefaultTitle(event.target.value);}} maxLength={120} className="rounded border border-border bg-bg-input px-2.5 py-2 text-sm text-text" /></label></div>
          <label className="mt-4 flex items-start gap-2 text-xs text-text-muted"><input type="checkbox" checked={requireMention} onChange={(event) => {dirtyPolicyRef.current=true;setRequireMention(event.target.checked);}} className="mt-0.5" /><span><span className="font-medium text-text">{t("telegram.requireMention")}</span><span className="mt-0.5 block text-text-dim">{t("telegram.mentionHint")}</span></span></label>
          <label className="mt-3 flex items-start gap-2 text-xs text-text-muted"><input type="checkbox" checked={connection.auto_name_enabled} onChange={(event) => setAutoName(event.target.checked)} disabled={busy !== ""} className="mt-0.5" /><span><span className="font-medium text-text">{t("telegram.soleName")}</span><span className="mt-0.5 block text-text-dim">{connection.name_sync_error ? t("telegram.nameError", { error: connection.name_sync_error }) : connection.synced_bot_name ? t("telegram.currentName", { name: connection.synced_bot_name }) : connection.routed_agent_count > 1 ? t("telegram.sharedName", { count: connection.routed_agent_count, name: connection.original_bot_name || connection.name }) : t("telegram.keepName")}</span></span></label>
          <label className="mt-3 grid gap-1 text-xs text-text-muted sm:max-w-md"><span className="font-medium text-text">{t("telegram.feedback")}</span><select value={connection.response_feedback || "live"} onChange={(event) => setResponseFeedback(event.target.value as "live" | "typing" | "off")} disabled={busy !== ""} className="rounded border border-border bg-bg-input px-2.5 py-2 text-sm text-text"><option value="live">{t("telegram.livePreview")}</option><option value="typing">{t("telegram.typingOnly")}</option><option value="off">{t("common.off")}</option></select><span className="text-text-dim">{t("telegram.previewHint")}</span></label>
          {mode === "public" && <div className="mt-4 rounded border border-warn bg-bg px-3 py-2 text-xs text-text-muted">{t("telegram.publicWarning")}</div>}
          <div className="mt-4 flex justify-end"><button type="button" onClick={savePolicy} disabled={busy !== "" || !agentId} className="rounded bg-accent px-3 py-2 text-xs font-semibold text-bg disabled:opacity-40">{busy === "policy" ? t("common.saving") : policy ? t("telegram.saveContinue") : t("common.continue")}</button></div>
        </section>}

        {setupStep === 3 && policy && <section className="rounded-md border border-border bg-bg-card p-4">
          <h2 className="text-sm font-semibold text-text">{t("telegram.inviteTitle")}</h2><p className="mt-1 text-xs text-text-muted">{t("telegram.identityHint")}</p>
          <div className="mt-4 grid gap-3 sm:grid-cols-3"><label className="flex flex-col gap-1 text-xs text-text-muted sm:col-span-2">{t("telegram.destination")}<select value={inviteConversation} onChange={(event) => setInviteConversation(event.target.value)} className="rounded border border-border bg-bg-input px-2.5 py-2 text-sm text-text"><option value="">{t("telegram.createOnOpen")}</option>{conversations.map((item) => <option key={item.id} value={item.id}>{item.title} ({statusLabel(item.audience || "operator")})</option>)}</select></label><label className="flex flex-col gap-1 text-xs text-text-muted">{t("telegram.inviteType")}<select value={inviteKind} onChange={(event) => setInviteKind(event.target.value as "private" | "group")} className="rounded border border-border bg-bg-input px-2.5 py-2 text-sm text-text"><option value="private">{t("telegram.person")}</option><option value="group">{t("telegram.group")}</option></select></label></div>
          <div className="mt-3"><button type="button" onClick={createInvite} disabled={busy !== ""} className="rounded bg-accent px-3 py-2 text-xs font-semibold text-bg disabled:opacity-40">{busy === "invite" ? t("common.creating") : inviteKind === "group" ? t("telegram.createGroupLink") : t("telegram.createInvite")}</button></div>
          {inviteURL ? <div className="mt-4 rounded border border-success bg-bg px-3 py-3" role="region" aria-label={t("telegram.inviteReadyLabel")}><div className="flex items-center gap-2"><span className="flex h-6 w-6 items-center justify-center rounded-full bg-success text-xs font-bold text-bg">✓</span><div><p className="text-sm font-medium text-text">{t("telegram.inviteReady")}</p><p className="text-xs text-text-dim">{t("telegram.inviteExpires", { expiry: inviteExpiresAt ? t("telegram.expiresAt", { time: dateTime(inviteExpiresAt, { hour: "2-digit", minute: "2-digit" }) }) : t("telegram.expiresLater") })}</p></div></div><input readOnly value={inviteURL} onFocus={(event) => event.currentTarget.select()} aria-label={t("telegram.inviteURL")} className="mt-3 w-full rounded border border-border bg-bg-input px-3 py-2 text-sm text-text" /><div className="mt-2 flex flex-wrap gap-2"><button type="button" onClick={() => navigator.clipboard.writeText(inviteURL).then(() => setNotice(noticeMessage("telegram.linkCopied")), () => setNotice(noticeMessage("telegram.copyManually")))} className="rounded border border-border px-3 py-2 text-xs text-text-muted hover:bg-bg-input hover:text-text">{t("common.copyLink")}</button><a href={inviteURL} target="_blank" rel="noreferrer" className="rounded border border-border px-3 py-2 text-xs text-accent hover:bg-bg-input">{t("telegram.open")}</a><button type="button" onClick={createInvite} disabled={busy !== ""} className="rounded px-3 py-2 text-xs text-text-muted hover:bg-bg-input disabled:opacity-40">{t("common.createAnother")}</button></div></div> : <p className="mt-2 text-xs text-text-dim">{t("telegram.linkHint")}</p>}
        </section>}

        {notice && <div className="rounded border border-border bg-bg px-3 py-2 text-xs text-text-muted" role="status">{typeof notice === "string" ? notice : t(notice.key, notice.params)}</div>}

        {currentRequests.length > 0 && <section className="rounded-md border border-accent bg-bg-card p-4">
          <div className="flex items-center gap-2"><span className="h-2 w-2 rounded-full bg-accent" /><h2 className="text-sm font-semibold text-text">{t("telegram.pendingRequests")}</h2><span className="rounded bg-bg-input px-1.5 py-0.5 text-xs text-text-muted">{currentRequests.length}</span></div><p className="mt-1 text-xs text-text-muted">{t("telegram.requestPrivacy")}</p>
          <div className="mt-3 flex flex-col gap-2">{currentRequests.map((request) => <div key={request.id} className="rounded border border-border bg-bg p-3"><div className="flex items-start gap-3"><div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full bg-bg-input text-sm font-semibold text-text">{request.display_name.slice(0, 1).toUpperCase()}</div><div className="min-w-0"><p className="text-sm font-medium text-text truncate">{request.chat_title || request.display_name}</p><p className="text-xs text-text-dim truncate">{request.username ? `@${request.username} · ` : ""}{statusLabel(request.chat_type || "private")} {t("telegram.request")} {request.pairing_code}</p></div></div><div className="mt-3 flex flex-col gap-2 sm:flex-row"><select value={requestTargets[request.id] ?? ""} onChange={(event) => setRequestTargets((current) => ({ ...current, [request.id]: event.target.value }))} className="min-w-0 flex-1 rounded border border-border bg-bg-input px-2.5 py-2 text-xs text-text"><option value="">{t("telegram.newOperator")}</option>{conversations.map((item) => <option key={item.id} value={item.id}>{t("telegram.bindTo")} {item.title}</option>)}</select><button type="button" onClick={() => resolveRequest(request, "approve")} disabled={busy !== ""} className="rounded bg-accent px-3 py-2 text-xs font-semibold text-bg disabled:opacity-40">{t("common.approve")}</button><button type="button" onClick={() => resolveRequest(request, "dismiss")} disabled={busy !== ""} className="rounded border border-border px-3 py-2 text-xs text-text-muted hover:bg-bg-input">{t("common.dismiss")}</button><button type="button" onClick={() => resolveRequest(request, "block")} disabled={busy !== ""} className="rounded px-2 py-2 text-xs text-error hover:bg-bg-input">{t("common.block")}</button></div></div>)}</div>
        </section>}

        {currentBlocked.length > 0 && <section className="rounded-md border border-border bg-bg-card p-4"><h2 className="text-sm font-semibold text-text">{t("telegram.blockedSenders")}</h2><p className="mt-1 text-xs text-text-muted">{t("telegram.blockedHint")}</p><div className="mt-3 flex flex-col gap-2">{currentBlocked.map((request) => <div key={request.id} className="flex items-center gap-3 rounded border border-border bg-bg px-3 py-2"><div className="min-w-0"><p className="text-sm text-text truncate">{request.chat_title || request.display_name}</p><p className="text-xs text-text-dim">{request.username ? `@${request.username} · ` : ""}{statusLabel(request.chat_type || "private")}</p></div><button type="button" onClick={() => resolveRequest(request, "unblock")} disabled={busy !== ""} className="ml-auto rounded border border-border px-3 py-1.5 text-xs text-text-muted hover:bg-bg-input hover:text-text">{t("telegram.allowRequests")}</button></div>)}</div></section>}

        <section className="rounded-md border border-border bg-bg-card p-4"><h2 className="text-sm font-semibold text-text">{t("telegram.connectedChats")}</h2><p className="mt-1 text-xs text-text-muted">{t("telegram.routesHint")}</p>{currentBindings.length === 0 ? <div className="mt-3 rounded border border-border bg-bg px-3 py-3 text-xs text-text-muted">{t("telegram.noChats")}</div> : <div className="mt-3 flex flex-col gap-2">{currentBindings.map((binding) => <div key={binding.id} className="flex items-center gap-3 rounded border border-border bg-bg px-3 py-2"><div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-bg-input text-accent"><Glyph d={GLYPH_CHAT} size={14} /></div><div className="min-w-0"><p className="text-sm text-text truncate">{binding.chat_title || (binding.chat_username ? `@${binding.chat_username}` : t("telegram.chat"))}</p><p className="text-xs text-text-dim truncate">{binding.conversation_title || binding.conversation_id} · {statusLabel(binding.audience || "operator")} · {statusLabel(binding.access_mode || "manual")}{binding.require_mention ? t("telegram.mentionOnly") : ""}</p></div><button type="button" onClick={() => removeBinding(binding)} disabled={busy !== ""} className="ml-auto inline-flex h-8 w-8 items-center justify-center rounded text-text-muted hover:bg-bg-input hover:text-error" aria-label={t("telegram.disconnectChat")}><Glyph d={GLYPH_TRASH} size={14} /></button></div>)}</div>}</section>

        {connection?.enabled && <section className="rounded-md border border-border bg-bg-card p-4"><button type="button" onClick={() => setAdvancedOpen((open) => !open)} className="flex w-full items-center justify-between text-left text-sm text-text-muted"><span>{t("telegram.advanced")}</span><span>{advancedOpen ? "−" : "+"}</span></button>{advancedOpen && <form onSubmit={createManualBinding} className="mt-4 grid gap-3 sm:grid-cols-2"><p className="text-xs text-text-dim sm:col-span-2">{t("telegram.advancedHint")}</p><label className="flex flex-col gap-1 text-xs text-text-muted">{t("chat.conversation")}<select value={manualConversation} onChange={(event) => setManualConversation(event.target.value)} className="rounded border border-border bg-bg-input px-2.5 py-2 text-sm text-text"><option value="">{t("telegram.selectConversation")}</option>{conversations.map((item) => <option key={item.id} value={item.id}>{item.title}</option>)}</select></label><label className="flex flex-col gap-1 text-xs text-text-muted">{t("telegram.chatID")}<input value={manualChat} onChange={(event) => setManualChat(event.target.value)} placeholder={t("telegram.chatIDPlaceholder")} className="rounded border border-border bg-bg-input px-2.5 py-2 text-sm text-text" /></label><label className="flex flex-col gap-1 text-xs text-text-muted sm:col-span-2">{t("telegram.allowedUsers")}<input value={manualUsers} onChange={(event) => setManualUsers(event.target.value)} placeholder={t("telegram.allowedUsersHint")} className="rounded border border-border bg-bg-input px-2.5 py-2 text-sm text-text" /></label><div className="sm:col-span-2 flex justify-end"><button type="submit" disabled={busy !== "" || !manualConversation || !manualChat.trim()} className="rounded border border-border px-3 py-2 text-xs text-text hover:bg-bg-input disabled:opacity-40">{busy === "manual" ? t("telegram.binding") : t("telegram.createRoute")}</button></div></form>}</section>}

      </div>
    </div>
  );
}

// ─── root panel ──────────────────────────────────────────────────────

const TOOL_DISPLAY_STORAGE_KEY = "conversations:tool-display:v1";
interface ToolDisplayPreferences {
  showCompletion: boolean;
  showDuration: boolean;
  /** Sent, delivered and read; on unless this person turned it off. */
  showMessageStatus: boolean;
  /** This person's agent activity choice; default follows each chat. */
  activityDisplay: ActivityDisplayChoice;
}
/** Width the list, the chat and the context column need side by side. */
const CONTEXT_COLUMN_ROOM = 1040;

function readToolDisplayPreferences(): ToolDisplayPreferences {
  const defaults: ToolDisplayPreferences = { showCompletion: false, showDuration: false, showMessageStatus: true, activityDisplay: "default" };
  try {
    const saved = JSON.parse(window.localStorage.getItem(TOOL_DISPLAY_STORAGE_KEY) || "null");
    if (!saved || typeof saved !== "object") return defaults;
    return { showCompletion: saved.showCompletion === true, showDuration: saved.showDuration === true, showMessageStatus: saved.showMessageStatus !== false, activityDisplay: activityDisplayChoice(saved.activityDisplay) };
  } catch { return defaults; }
}

export default function ConversationsPanel({ host, projectId, instanceId, workspaceRail: WorkspaceRail, agentAvatars: requestedAvatars }: NativePanelProps) {
  const agentAvatars = agentAvatarMode(requestedAvatars, "both");
  const { t, relativeTime } = useConversationLocalization();
  const { conversationsClient, apiGet, apiPost, apiPatch, apiDelete } = useConversationAPI();
  const [tab, setTab] = useState<"chats" | "inbox" | "telegram">("chats");
  const [conversations, setConversations] = useState<Conversation[]>([]);
  const [nextConversationCursor, setNextConversationCursor] = useState("");
  const [unread, setUnread] = useState<Map<string, UnreadEntry>>(new Map());
  const [selectedId, setSelectedId] = useState("");
  const [mobileDetail, setMobileDetail] = useState(false);
  const listScrollRef = useRef<HTMLDivElement | null>(null);
  const listScrollPositionRef = useRef(0);
  const mobileBackRef = useRef<HTMLButtonElement | null>(null);
  const returnFocusRef = useRef<HTMLElement | null>(null);
  const wasMobileDetailRef = useRef(false);
  const [showArchived, setShowArchived] = useState(false);
  const [listEventRevision, setListEventRevision] = useState(0);
  const activeConversations = useConversationActivity(projectId, instanceId, !showArchived, () => setListEventRevision(value => value + 1));
  const [newOpen, setNewOpen] = useState(false);
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [workspaceOpen, setWorkspaceOpen] = useState(false);
  const [helperOpenId, setHelperOpenId] = useState<number | null>(null);
  const [helperSlot, setHelperSlot] = useState<HTMLElement | null>(null);
  const [toolDisplay, setToolDisplay] = useState<ToolDisplayPreferences>(readToolDisplayPreferences);
  useEffect(() => {
    try { window.localStorage.setItem(TOOL_DISPLAY_STORAGE_KEY, JSON.stringify(toolDisplay)); } catch {}
  }, [toolDisplay]);
  const [agents, setAgents] = useState<AgentInfo[] | null>(null);
  const [agentsError, setAgentsError] = useState("");
  const [inboxItems, setInboxItems] = useState<InboxItem[]>([]);
 const [inboxTotal,setInboxTotal]=useState(0);
const [inboxAttention,setInboxAttention]=useState<Record<string,number>>({});
  // Same breakpoint the dashboard chat page uses for its right-hand
  // context column.
  // An app view docked beside the chat takes the room first: when list, chat
  // and this column no longer fit next to it, the column folds to the Details
  // button and comes back when the view closes.
  const wideEnough = useMediaQuery("(min-width: 1024px)");
  const cardWorkspace = useCardWorkspaceLayout();
  const foldedForViews = wideEnough && cardWorkspace.dockedWidth > 0 && cardWorkspace.boxWidth - cardWorkspace.dockedWidth < CONTEXT_COLUMN_ROOM;
  const hasContextColumn = wideEnough && !foldedForViews;
  const isMobile = useMediaQuery("(max-width: 767px)");
  const helperHost = useMemo<HelperDetailHost>(() => ({
    columnVisible: hasContextColumn,
    openId: helperOpenId,
    open: id => { setHelperOpenId(id); if (id !== null) setWorkspaceOpen(false); },
    slot: helperSlot,
    setSlot: setHelperSlot,
  }), [hasContextColumn, helperOpenId, helperSlot]);
  useEffect(() => { if (!isMobile) setMobileDetail(false); }, [isMobile]);
  useLayoutEffect(() => {
    if (isMobile && !mobileDetail && tab === "chats" && listScrollRef.current) listScrollRef.current.scrollTop = listScrollPositionRef.current;
  }, [isMobile, mobileDetail, tab, conversations.length]);
  useLayoutEffect(() => {
    if (!isMobile) { wasMobileDetailRef.current = false; return; }
    if (mobileDetail) mobileBackRef.current?.focus();
    else if (wasMobileDetailRef.current) {
      const row = Array.from(listScrollRef.current?.querySelectorAll<HTMLButtonElement>("button[data-conversation-id]") ?? []).find(button => button.dataset.conversationId === selectedId);
      (returnFocusRef.current?.isConnected ? returnFocusRef.current : row)?.focus();
    }
    wasMobileDetailRef.current = mobileDetail;
  }, [isMobile, mobileDetail, selectedId, tab]);

  useEffect(()=>{setConversations([]);setNextConversationCursor("");setSelectedId("");setMobileDetail(false);},[projectId,instanceId,showArchived]);
  const listStateRef=useRef({scope:"",count:0,selected:""});
  const listScope=`${projectId}:${instanceId}:${showArchived}`;
  listStateRef.current=listStateRef.current.scope===listScope ? {scope:listScope,count:conversations.length,selected:selectedId} : {scope:listScope,count:0,selected:""};
  const loadConversations = useCallback(async () => {
    const snapshot={...listStateRef.current};
    try {
      const [page, unreadEntries, inbox] = await Promise.all([
        refreshConversationPage(agentScopedPath(`/chats${showArchived ? "?archived=1" : ""}`, instanceId),conversationsClient,snapshot.count,snapshot.selected),
        apiGet<UnreadEntry[]>(agentScopedPath("/unread-summary", instanceId), projectId),
        apiGet<InboxPage>(agentScopedPath("/inbox?page=1&limit=100", instanceId), projectId),
      ]);
      if(snapshot.scope!==listStateRef.current.scope)return;
      const scoped = projectId
        ? page.rows.filter((c) => !c.project_id || c.project_id === projectId)
        : page.rows;
      if(listStateRef.current.count<=Math.max(100,snapshot.count)){setConversations(scoped);setNextConversationCursor(page.nextCursor);}
      setUnread(new Map(unreadEntries.map((e) => [e.conversation_id, e])));
      setInboxItems(inbox.items);setInboxTotal(inbox.total);setInboxAttention(inbox.attention ?? {});
      setSelectedId((current) =>
        (scoped.some(row=>row.id===current) ? current : isMobile ? "" : scoped[0]?.id) || "",
      );
    } catch {
      /* transient */
    }
  }, [projectId, instanceId, showArchived, isMobile]);

  useEffect(() => {
    loadConversations();
    const interval = window.setInterval(loadConversations, 8000);
    return () => window.clearInterval(interval);
  }, [loadConversations]);
  useEffect(() => { if (listEventRevision) void loadConversations(); }, [listEventRevision, loadConversations]);

  // Agent directory, fetched lazily the first time a dialog needs it.
  const ensureAgents = useCallback(() => {
    if (agents !== null) return;
    apiGet<AgentInfo[]>(`/agents`, projectId).then(
      (list) => {
        setAgents(list);
        setAgentsError("");
      },
      (err) => setAgentsError(err instanceof Error ? err.message : String(err)),
    );
  }, [agents, projectId]);

  // Icons also need the directory when no Details column is visible.
  useEffect(() => {
    if (!showsAgentAvatar(agentAvatars, "threads")) return;
    const abort = new AbortController();
    setAgents(null);
    const load = () => void conversationsClient.agents({signal: abort.signal}).then(list => {
      if (!abort.signal.aborted) { setAgents(list); setAgentsError(""); }
    }).catch(() => {});
    load();
    const timer = window.setInterval(load, 8000);
    return () => { abort.abort(); window.clearInterval(timer); };
  }, [conversationsClient, projectId, agentAvatars]);

  const selected = useMemo(
    () => conversations.find((c) => c.id === selectedId) ?? null,
    [conversations, selectedId],
  );
  useEffect(() => {
    if (isMobile && mobileDetail && !selected && !newOpen) setMobileDetail(false);
  }, [isMobile, mobileDetail, selected, newOpen]);

  // Pending inbox items become attention markers: a typed icon on
  // the conversation row and a count badge on the Inbox tab. Ranks:
  // error alert > warn alert > approval > info alert; reports count
  // in the badge but never earn an attention icon.
  const attentionByConv = useMemo(() => new Map(Object.entries(inboxAttention)), [inboxAttention]);
  const inboxHasError = Object.values(inboxAttention).some(rank => rank === 4);
  const attentionIconClass = (r: number) =>
    r >= 4 ? "text-error" : r === 3 ? "text-warn" : r === 2 ? "text-warn" : "text-info";

  // Selection moved on — close the details dialog so its state can
  // never be reused against the next conversation (the dashboard's
  // ChatMain guards the same way).
  useEffect(() => {
    setDetailsOpen(false);
    setWorkspaceOpen(false);
    setHelperOpenId(null);
  }, [selectedId]);

  const openDetails = () => {
    ensureAgents();
    if (WorkspaceRail && !hasContextColumn) {
      setWorkspaceOpen(true);
      return;
    }
    setDetailsOpen(true);
  };

  const openManage = () => {
    ensureAgents();
    setDetailsOpen(true);
  };
  const openConversationFromDetails = (id: string) => {
    setSelectedId(id);
    if (isMobile) setMobileDetail(true);
  };

  const openConversation = async (conversationID: string) => {
    try {
      if (isMobile) returnFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      const conv=await apiGet<Conversation>(`/chats?id=${encodeURIComponent(conversationID)}`,projectId);
      setConversations(current => current.some(c=>c.id===conv.id) ? current : [conv,...current]);
      if (!isMobile) setTab("chats");
      setSelectedId(conversationID);
      if (isMobile) setMobileDetail(true);
    } catch(err) {setAgentsError(String(err));}
  };

  return (
    <HelperDetailContext.Provider value={helperHost}>
    <div className="h-full min-h-0 flex flex-col bg-bg text-text">
      <header className={`${isMobile && mobileDetail ? "hidden" : "flex"} shrink-0 border-b border-border px-3 py-2 md:px-4 md:py-3 items-center gap-2 md:gap-3`}>
        {isMobile && tab === "telegram" && (
          <button type="button" onClick={() => setTab("chats")} className="inline-flex h-11 w-11 shrink-0 items-center justify-center rounded text-text-muted hover:bg-bg-input hover:text-text" aria-label={t("panel.backToChats")}>
            <Glyph d={GLYPH_BACK} size={18} />
          </button>
        )}
        <div className="min-w-0">
          <h1 className="text-sm font-semibold">{isMobile && tab === "telegram" ? t("panel.telegram") : t("panel.title")}</h1>
          <p className="hidden md:block text-xs text-text-muted">{t("panel.description")}</p>
        </div>
        {isMobile && tab === "chats" && !showArchived && (
          <button type="button" onClick={() => { ensureAgents(); setNewOpen(true); }} className="ml-auto inline-flex h-11 w-11 shrink-0 items-center justify-center rounded bg-accent text-bg" aria-label={t("chat.new")}>
            <Glyph d={GLYPH_PLUS} size={18} />
          </button>
        )}
        {isMobile && (
          <details className={`relative ${tab === "chats" ? "" : "ml-auto"}`}>
            <summary role="button" className="flex h-11 w-11 cursor-pointer list-none items-center justify-center rounded text-text-muted hover:bg-bg-input hover:text-text" aria-label={t("panel.moreOptions")}><Glyph d={GLYPH_MORE} size={18} /></summary>
            <div className="absolute right-0 top-full z-40 mt-2 min-w-52 rounded-md border border-border bg-bg-card p-1 shadow-lg">
              {tab !== "telegram" && <button type="button" onClick={event => { event.currentTarget.closest("details")!.open = false; setTab("telegram"); }} className="block w-full rounded px-3 py-2 text-left text-sm text-text hover:bg-bg-input">{t("panel.telegram")}</button>}
              <button type="button" onClick={event => { event.currentTarget.closest("details")!.open = false; setTab("chats"); setMobileDetail(false); setShowArchived(value => !value); }} className="block w-full rounded px-3 py-2 text-left text-sm text-text hover:bg-bg-input">{t(showArchived ? "chat.backToActive" : "chat.archivedTitle")}</button>
            </div>
          </details>
        )}
        <nav className="ml-auto hidden md:flex items-center gap-1">
          {(
            [
              { id: "chats", label: t("panel.chats"), glyph: GLYPH_CHAT },
              { id: "inbox", label: t("inbox.title"), glyph: GLYPH_INBOX },
              { id: "telegram", label: t("panel.telegram"), glyph: GLYPH_CHAT },
            ] as const
          ).map((entry) => (
            <button
              key={entry.id}
              type="button"
              onClick={() => setTab(entry.id)}
              className={`px-3 py-1.5 rounded text-xs inline-flex items-center gap-1.5 ${
                tab === entry.id
                  ? "bg-bg-input text-text"
                  : "text-text-muted hover:text-text hover:bg-bg-input"
              }`}
            >
              <Glyph d={entry.glyph} size={14} />
              {entry.label}
              {entry.id === "inbox" && inboxTotal > 0 && (
                <span
                  className={`text-xs px-1.5 py-0.5 rounded-full text-bg ${inboxHasError ? "bg-error" : "bg-accent"}`}
                >
                  {inboxTotal}
                </span>
              )}
            </button>
          ))}
        </nav>
      </header>

      {isMobile && tab !== "telegram" && !mobileDetail && (
        <nav className="flex shrink-0 border-b border-border" aria-label={t("panel.title")}>
          {(["chats", "inbox"] as const).map(entry => (
            <button key={entry} type="button" onClick={() => setTab(entry)} aria-current={tab === entry ? "page" : undefined} className={`flex min-h-11 flex-1 items-center justify-center gap-2 border-b-2 px-3 text-sm ${tab === entry ? "border-accent text-text" : "border-transparent text-text-muted"}`}>
              {entry === "chats" ? t("panel.chats") : t("inbox.title")}
              {entry === "inbox" && inboxTotal > 0 && <span className={`rounded-full px-1.5 py-0.5 text-xs text-bg ${inboxHasError ? "bg-error" : "bg-accent"}`}>{inboxTotal}</span>}
            </button>
          ))}
        </nav>
      )}

      {tab === "inbox" && (
        <div className={`${isMobile && mobileDetail ? "hidden" : "flex"} flex-1 min-h-0 flex-col`} aria-hidden={isMobile && mobileDetail}>
          <InboxTab
          onOpenConversation={openConversation}
          projectId={projectId}
          instanceId={instanceId}
          visible={!(isMobile && mobileDetail)}
        />
        </div>
      )}
      {tab === "telegram" && !mobileDetail && (
        <TelegramTab projectId={projectId} conversations={conversations.filter((item) => !item.project_id || item.project_id === projectId)} />
      )}
      {(tab === "chats" || (isMobile && mobileDetail)) && (
        <main
          className={`flex-1 min-h-0 grid grid-cols-1 md:grid-cols-[260px_minmax(0,1fr)] md:divide-x md:divide-border ${
            hasContextColumn && selected
              ? WorkspaceRail
                ? "lg:grid-cols-[260px_minmax(0,1fr)_320px]"
                : "lg:grid-cols-[260px_minmax(0,1fr)_280px]"
              : ""
          }`}
        >
          <aside className={`${isMobile && mobileDetail ? "hidden" : "flex"} min-h-0 flex-col`} aria-hidden={isMobile && mobileDetail}>
            <div className="hidden md:flex shrink-0 border-b border-border p-3 items-center gap-2">
              <button
                type="button"
                onClick={() => {
                  ensureAgents();
                  setNewOpen(true);
                }}
                className="inline-flex items-center gap-1.5 rounded bg-accent px-2.5 py-1.5 text-xs font-semibold text-bg"
              >
                <Glyph d={GLYPH_PLUS} size={13} />
                {t("chat.new")}
              </button>
              <button
                type="button"
                onClick={() => {
                  setShowArchived((v) => !v);
                  setSelectedId("");
                }}
                className={`ml-auto inline-flex h-8 w-8 items-center justify-center rounded ${
                  showArchived
                    ? "bg-bg-input text-text"
                    : "text-text-muted hover:bg-bg-input hover:text-text"
                }`}
                aria-label={t("chat.archivedTitle")}
                title={showArchived ? t("chat.backToActive") : t("chat.archivedTitle")}
              >
                <Glyph d={GLYPH_ARCHIVE} size={15} />
              </button>
            </div>
            {showArchived && (
              <div className="shrink-0 border-b border-border px-3 py-1.5 text-xs text-text-muted">
                {t("common.archived")}
              </div>
            )}
            <div ref={listScrollRef} onScroll={event=>{listScrollPositionRef.current=event.currentTarget.scrollTop;}} className="flex-1 min-h-0 overflow-auto">
            {conversations.length === 0 ? (
              <div className="p-6 text-sm text-text-muted flex flex-col items-center gap-3 text-center">
                <span className="text-text-dim">
                  <Glyph d={showArchived ? GLYPH_ARCHIVE : GLYPH_CHAT} size={28} />
                </span>
                <p>{showArchived ? t("chat.noArchived") : t("chat.noConversations")}</p>
                {!showArchived && (
                  <p className="text-xs text-text-dim">
                    {t("chat.createHint")}
                  </p>
                )}
              </div>
            ) : (
              <ul className="m-0 list-none divide-y divide-border p-0">
                {conversations.map((c) => {
                  const unreadCount = unread.get(c.id)?.unread ?? 0;
                  const attentionRank = attentionByConv.get(c.id) ?? 0;
                  const attentionLabel = t(attentionRank === 2 ? "approval.review" : "inbox.unreadAlert");
                  return (
                    <li key={c.id}>
                      <ThreadActionRow conversation={c} unread={unreadCount>0} latestId={unread.get(c.id)?.latest_id} onChanged={()=>void loadConversations()} renderDetails={close=><DetailsDialog open conversation={c} agents={agents} onClose={close} onChanged={()=>void loadConversations()} onRemoved={()=>{close();void loadConversations()}}/>}>
                      <button
                        type="button"
                        data-conversation-id={c.id}
                        onClick={event => { listScrollPositionRef.current=listScrollRef.current?.scrollTop ?? 0; returnFocusRef.current=event.currentTarget; setSelectedId(c.id); if (isMobile) setMobileDetail(true); }}
                        className={`w-full text-left px-4 py-3 border-l-2 transition-colors ${
                          c.id === selectedId
                            ? "border-accent bg-bg-hover"
                            : "border-transparent hover:bg-bg-hover"
                        }`}
                      >
                        <div className="thread-row-heading flex items-center gap-2">
                          {attentionRank > 0 && (
                            <span
                              className={`inline-flex shrink-0 ${attentionIconClass(attentionRank)}`}
                              role="img"
                              aria-label={attentionLabel}
                              title={attentionLabel}
                            >
                              <Glyph d={attentionRank === 2 ? GLYPH_APPROVAL : attentionRank === 1 ? GLYPH_INFO : GLYPH_ALERT} size={14} />
                            </span>
                          )}
                          {showsAgentAvatar(agentAvatars, "threads") && <ConversationIdentity conversation={c} agents={agents || []}/>}
                          <span className="min-w-0 flex-1 truncate text-sm font-medium text-text">{c.title}</span>
                          <ConversationActivityIndicator active={activeConversations.has(c.id)} />
                          {!(c.id === selectedId && (!isMobile || mobileDetail) && tab === "chats") && <ConversationUnreadIndicator unread={shouldShowConversationUnreadIndicator(unreadCount > 0, activeConversations.has(c.id))} />}
                        </div>
                        <div className="mt-1 flex items-center gap-2 text-xs text-text-dim">
                          <span className="truncate">
                            {c.lead_agent_name || t("chat.agentName", { id: String(c.lead_agent_id) })}
                          </span>
                          {c.audience === "public" && <PublicTag />}
                          {c.origin !== "web" && c.origin !== "app" && (
                            <span className="px-1.5 py-0.5 rounded bg-bg border border-border">
                              {c.origin}
                            </span>
                          )}
                          {c.kind === "room" && (
                            <span className="px-1.5 py-0.5 rounded bg-bg border border-border">{t("chat.room")}</span>
                          )}
                          <span className="ml-auto shrink-0">{relativeTime(c.updated_at)}</span>
                        </div>
                      </button>
                      </ThreadActionRow>
                    </li>
                  );
                })}
                {nextConversationCursor && <li><MoreConversations path={agentScopedPath(`/chats${showArchived?"?archived=1":""}`,instanceId)} projectId={projectId} rows={conversations} cursor={nextConversationCursor} onRows={setConversations} onCursor={setNextConversationCursor}/></li>}
              </ul>
            )}
            </div>
          </aside>
          {selected && (!isMobile || mobileDetail) ? (
            <ConversationChat key={`${selected.project_id}:${selected.id}`}
              host={host}
              conversation={selected}
              agentAvatars={agentAvatars}
              archived={showArchived}
              showToolCompletion={toolDisplay.showCompletion}
              showToolDuration={toolDisplay.showDuration}
              showMessageStatus={toolDisplay.showMessageStatus}
              activityDisplay={toolDisplay.activityDisplay}
              leadingAction={isMobile && <button ref={mobileBackRef} type="button" onClick={() => setMobileDetail(false)} className="inline-flex h-11 w-11 shrink-0 items-center justify-center rounded text-text-muted hover:bg-bg-input hover:text-text" aria-label={t(tab === "inbox" ? "panel.backToInbox" : "panel.backToChats")}><Glyph d={GLYPH_BACK} size={18} /></button>}
              headerActions={<details className="relative">
                <summary role="button" className={`flex cursor-pointer list-none items-center rounded text-xs text-text-muted hover:bg-bg-input hover:text-text ${isMobile ? "h-11 w-11 justify-center border border-border" : "border border-border px-2 py-1.5"}`} aria-label={isMobile ? t("panel.conversationOptions") : undefined}>{isMobile ? <Glyph d={GLYPH_MORE} size={16} /> : t("chat.display")}</summary>
                <div className="absolute right-0 top-full z-40 mt-1 min-w-52 rounded-md border border-border bg-bg-card p-3 shadow-lg">
                  {isMobile && <button type="button" onClick={event => { event.currentTarget.closest("details")!.open = false; openDetails(); }} className="mb-3 block w-full rounded py-1 text-left text-xs text-text hover:bg-bg-input">{WorkspaceRail ? t("panel.workspace") : t("common.details")}</button>}
                  {isMobile && <p className="mb-2 text-xs font-medium text-text-muted">{t("chat.display")}</p>}
                  <label className="flex cursor-pointer items-center gap-2 text-xs text-text">
                    <input type="checkbox" checked={toolDisplay.showCompletion} onChange={event => setToolDisplay(current => ({...current, showCompletion: event.target.checked}))} />
                    {t("chat.showToolCompletion")}
                  </label>
                  <label className="mt-3 flex cursor-pointer items-center gap-2 text-xs text-text">
                    <input type="checkbox" checked={toolDisplay.showDuration} onChange={event => setToolDisplay(current => ({...current, showDuration: event.target.checked}))} />
                    {t("chat.showToolDuration")}
                  </label>
                  <label className="mt-3 flex cursor-pointer items-center gap-2 text-xs text-text">
                    <input type="checkbox" checked={toolDisplay.showMessageStatus} onChange={event => setToolDisplay(current => ({...current, showMessageStatus: event.target.checked}))} />
                    {t("chat.showMessageStatus")}
                  </label>
                  <label className="mt-3 block text-xs text-text">
                    <span className="mb-1 block text-text-muted">{t("chat.activity")}</span>
                    <select value={toolDisplay.activityDisplay} onChange={event => setToolDisplay(current => ({...current, activityDisplay: activityDisplayChoice(event.target.value)}))}
                      className="w-full rounded border border-border bg-bg-input px-2 py-1 text-xs text-text focus:border-accent focus:outline-none">
                      <option value="default">{t("chat.activityChat")}</option>
                      <option value="detailed">{t("chat.activityDetailed")}</option>
                      <option value="compact">{t("chat.activityCompact")}</option>
                    </select>
                  </label>
                </div>
              </details>}
              onOpenDetails={isMobile ? undefined : openDetails}
              onActed={loadConversations}
              onRemoved={() => {
                setConversations(current=>current.filter(c=>c.id!==selectedId));
                setSelectedId("");
                setMobileDetail(false);
              }}
            />
          ) : !isMobile ? (
            <section className="flex-1 flex flex-col items-center justify-center gap-3 text-text-muted">
              <span className="text-text-dim">
                <Glyph d={GLYPH_CHECK} size={32} />
              </span>
              <p className="text-sm">{t("chat.select")}</p>
            </section>
          ) : null}
          {hasContextColumn && selected && (
            <div className="h-full min-h-0 overflow-hidden">
              {WorkspaceRail ? (
                <WorkspaceRail
                  projectId={selected.project_id || projectId}
                  agentId={selected.lead_agent_id}
                  threadId={selected.thread_id}
                  context={{ app: "conversations", kind: "conversation", id: selected.id }}
                >
                  <ContextColumn
                    showAvatars={agentAvatars !== "hidden"}
                    conversation={selected}
                    agents={agents}
                    onEnsureAgents={ensureAgents}
                    onManage={openManage}
                    onOpenConversation={openConversationFromDetails}
                    refreshHold={detailsOpen}
                    embedded
                  />
                </WorkspaceRail>
              ) : (
                <ContextColumn
                    showAvatars={agentAvatars !== "hidden"}
                  conversation={selected}
                  agents={agents}
                  onEnsureAgents={ensureAgents}
                  onManage={openManage}
                  onOpenConversation={openConversationFromDetails}
                  refreshHold={detailsOpen}
                />
              )}
            </div>
          )}
        </main>
      )}

      {WorkspaceRail && !hasContextColumn && selected && workspaceOpen && (
        <div className={`fixed inset-0 z-[90] ${foldedForViews ? "" : "lg:hidden"}`} data-context-drawer={foldedForViews ? "views" : "narrow"}>
          <button
            type="button"
            className="absolute inset-0 bg-black/65"
            onClick={() => setWorkspaceOpen(false)}
            aria-label={t("common.close")}
          />
          <aside
            className="absolute inset-y-0 right-0 flex w-[min(92vw,360px)] flex-col border-l border-border bg-bg shadow-2xl"
            role="dialog"
            aria-modal="true"
            aria-label={t("panel.workspace")}
          >
            <div className="flex h-10 shrink-0 items-center border-b border-border px-4">
              <span className="text-xs font-semibold uppercase text-text-muted">{t("panel.workspace")}</span>
              <button
                type="button"
                onClick={() => setWorkspaceOpen(false)}
                className="ml-auto inline-flex h-8 w-8 items-center justify-center rounded text-lg text-text-muted hover:bg-bg-input hover:text-text"
                aria-label={t("common.close")}
              >
                ×
              </button>
            </div>
            <div className="min-h-0 flex-1">
              <WorkspaceRail
                projectId={selected.project_id || projectId}
                agentId={selected.lead_agent_id}
                threadId={selected.thread_id}
                context={{ app: "conversations", kind: "conversation", id: selected.id }}
              >
                <ContextColumn
                    showAvatars={agentAvatars !== "hidden"}
                  conversation={selected}
                  agents={agents}
                  onEnsureAgents={ensureAgents}
                  onManage={openManage}
                  onOpenConversation={openConversationFromDetails}
                  refreshHold={detailsOpen}
                  embedded
                />
              </WorkspaceRail>
            </div>
          </aside>
        </div>
      )}

      <NewConversationDialog
        open={newOpen}
        projectId={projectId}
        agents={agents}
        agentsError={agentsError}
        onClose={() => setNewOpen(false)}
        onCreated={(conversation) => {
          setNewOpen(false);
          returnFocusRef.current = null;
          setConversations(current => [conversation, ...current.filter(item => item.id !== conversation.id)]);
          setSelectedId(conversation.id);
          if (isMobile) setMobileDetail(true);
          // Leaving archived view retriggers the load via the effect;
          // calling loadConversations here too would race the stale
          // archived query against the fresh one.
          if (showArchived) setShowArchived(false);
          else if (!isMobile) loadConversations();
        }}
      />

      {selected && (
        <DetailsDialog
          showAvatars={agentAvatars !== "hidden"}
          open={detailsOpen}
          conversation={selected}
          agents={agents}
          onClose={() => setDetailsOpen(false)}
          onChanged={loadConversations}
          onRemoved={() => {
            setConversations(current=>current.filter(c=>c.id!==selectedId));
            setSelectedId("");
          }}
        />
      )}
    </div>
    </HelperDetailContext.Provider>
  );
}
