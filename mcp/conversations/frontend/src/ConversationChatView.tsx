import { ComposerAttachments, ComposerMenu, resizeComposerInput, type ComposerController } from "./composer";
import type { ComposerSuggestion } from "./composerHost";
import { useConversationLocalization } from "./i18n";
import { useLayoutEffect, useRef, type KeyboardEvent, type ReactNode, type RefObject } from "react";

export interface ConversationChatViewProps {
  queuedMessages?: ReactNode;
  contextChip?: ReactNode;
  voiceControl?: ReactNode;
  voiceActive?: boolean;
  attachments:ComposerController;
  title: string;
  subtitle: string;
  publicAudience: boolean;
  connected: boolean;
  agentOnline?: boolean;
  archived: boolean;
  messageNodes: ReactNode;
  hasMessages: boolean;
  streamNode: ReactNode;
  emptyMessage?: string;
  welcomeText?: string;
  suggestions?: ComposerSuggestion[];
  replySuggestion?:string;
  onAcceptReplySuggestion?:()=>void;
  onDismissReplySuggestion?:()=>void;
  onSuggestion?: (suggestion: ComposerSuggestion) => void;
  leadingAction?: ReactNode;
  agentIdentity?: ReactNode;
  headerActions?: ReactNode;
  bottomRef: RefObject<HTMLDivElement | null>;
  inputRef: RefObject<HTMLTextAreaElement | null>;
  draft: string;
  sending: boolean;
  responseActive: boolean;
  breakBusy: boolean;
  breakRequested: boolean;
  sendError: string;
  archiveBusy: boolean;
  confirmDelete: boolean;
  onDraftChange: (value: string, element: HTMLTextAreaElement) => void;
  onComposerKeyDown: (event: KeyboardEvent<HTMLTextAreaElement>) => void;
  onSend: () => void;
  onSoftBreak: () => void;
  onOpenDetails?: () => void;
  onUnarchive: () => void;
  onRequestDelete: () => void;
  onCancelDelete: () => void;
  onDelete: () => void;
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
const GLYPH_MORE = "M12 12h.01 M19 12h.01 M5 12h.01";
const GLYPH_RESTORE = "M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8 M3 3v5h5";
const GLYPH_TRASH =
  "M3 6h18 M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6 M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2";
const GLYPH_PAUSE = "M9 5v14 M15 5v14";

/**
 * Shared durable-chat surface used by the full Conversations panel and every
 * focused Conversations widget. Transport and persistence remain in the
 * Conversations controller; this component is the single transcript,
 * streaming slot, and composer implementation.
 */
export default function ConversationChatView(props: ConversationChatViewProps) {
  const { t } = useConversationLocalization();
  const layout = props.attachments.options.layout ?? "auto";
  if (!["auto", "compact", "expanded", "single-line"].includes(layout)) {
    throw new Error(`Unsupported Conversations composer layout: ${layout}`);
  }
  const { archived, draft, inputRef } = props;
  // The browser does not say how a paste was asked for, so remember the keys:
  // paste as plain text (with Shift) always goes into the input.
  const plainPasteAt = useRef(0);
  useLayoutEffect(() => {
    const input = inputRef.current;
    if (!input) return;
    if (layout === "single-line") input.style.height = "";
    else resizeComposerInput(input);
  }, [draft, inputRef, layout, archived]);

  // Keep the width observer attached as the draft changes.
  useLayoutEffect(() => {
    const input = inputRef.current;
    if (!input || layout === "single-line" || typeof ResizeObserver === "undefined") return;
    let width = input.getBoundingClientRect().width;
    const observer = new ResizeObserver(() => {
      const nextWidth = input.getBoundingClientRect().width;
      if (nextWidth === width) return;
      width = nextWidth;
      resizeComposerInput(input);
    });
    observer.observe(input);
    return () => observer.disconnect();
  }, [inputRef, layout, archived]);
  const hasDraft = Boolean(props.draft.trim()) || props.attachments.items.length>0;
  const showSuggestions = !props.hasMessages && !props.streamNode && !hasDraft && !props.archived && Boolean(props.suggestions?.length);
  const showBreak = props.responseActive && !hasDraft;
  const agentOffline = props.agentOnline === false;
  const ghost=props.replySuggestion&&!props.draft.length&&!props.voiceActive&&!props.archived&&!props.sending&&!props.responseActive&&!agentOffline&&!props.attachments.items.length?props.replySuggestion:undefined;
  const statusLabel = t(agentOffline ? "chat.agentOffline" : props.connected ? "chat.live" : "chat.reconnectingHistory");
  const breakLabel = t(props.breakRequested ? "chat.breakRequested" : props.breakBusy ? "chat.breakRequesting" : "chat.breakLabel");
  return (
    <section className="min-h-0 flex-1 flex flex-col">
      <div className="shrink-0 border-b border-border px-4 py-3 flex flex-wrap items-center gap-3">
        {props.leadingAction}
        {props.agentIdentity}
        <div className="min-w-0 flex-1 basis-32">
          <div className="flex items-center gap-2 min-w-0">
            <h2 className="text-sm font-semibold text-text truncate">{props.title}</h2>
            {props.publicAudience && (
              <span className="px-1.5 py-0.5 rounded text-xs bg-accent/15 border border-accent/30 text-accent shrink-0">
                {t("chat.public")}
              </span>
            )}
        <span
          className={`shrink-0 w-2 h-2 rounded-full ${agentOffline ? "bg-error" : props.connected ? "bg-success" : "bg-border"}`}
          role="img"
          aria-label={statusLabel}
          title={statusLabel}
        />
          </div>
            <p className="text-xs text-text-muted truncate">{props.subtitle}</p>
        </div>
        {props.headerActions && (
          <div data-chat-header-actions className="ml-auto flex shrink-0 items-center gap-1">{props.headerActions}</div>
        )}
        {!props.archived && props.onOpenDetails && (
          <button
            type="button"
            onClick={props.onOpenDetails}
            className="shrink-0 inline-flex h-8 w-8 items-center justify-center rounded text-text-muted hover:bg-bg-input hover:text-text"
            aria-label={t("chat.details")}
            title={t("common.details")}
          >
            <Glyph d={GLYPH_MORE} size={16} />
          </button>
        )}
      </div>

      <div className="chat-transcript flex-1 min-h-0 overflow-auto p-4 flex flex-col gap-4">
        {!props.hasMessages && !props.streamNode ? (
          <div className="flex-1 flex flex-col items-center justify-center gap-3 text-text-muted">
            <span className="text-text-dim">
              <Glyph d={GLYPH_CHAT} size={32} />
            </span>
            {(props.welcomeText || props.emptyMessage) && <p className="text-sm text-center">{props.welcomeText || props.emptyMessage}</p>}
            {!props.welcomeText && !props.emptyMessage && !showSuggestions && <p className="text-sm text-center">{t("chat.empty")}</p>}
            {showSuggestions && (
              <div className="flex max-w-xl flex-wrap justify-center gap-2">
                {props.suggestions!.map((suggestion) => (
                  <button
                    key={suggestion.id}
                    type="button"
                    className="rounded-full border border-border px-3 py-1.5 text-xs text-text-muted hover:border-accent hover:text-text"
                    onClick={() => props.onSuggestion?.(suggestion)}
                  >
                    {suggestion.label}
                  </button>
                ))}
              </div>
            )}
          </div>
        ) : (
          <>
            {props.messageNodes}
            {props.streamNode}
          </>
        )}
        <div ref={props.bottomRef} />
      </div>

      {props.archived ? (
        <footer className="shrink-0 border-t border-border p-3 flex items-center gap-2">
          <span className="text-xs text-text-muted">{t("chat.archivedReadOnly")}</span>
          <span className="ml-auto flex items-center gap-2">
            <button
              type="button"
              onClick={props.onUnarchive}
              disabled={props.archiveBusy}
              className="inline-flex items-center gap-1.5 rounded border border-border px-2.5 py-1.5 text-xs text-text-muted hover:text-text disabled:opacity-40"
            >
              <Glyph d={GLYPH_RESTORE} size={13} />
              {t("common.unarchive")}
            </button>
            {props.confirmDelete ? (
              <>
                <button
                  type="button"
                  onClick={props.onDelete}
                  disabled={props.archiveBusy}
                  className="rounded bg-error px-2.5 py-1.5 text-xs font-semibold text-bg disabled:opacity-40"
                >
                  {t("common.confirmDelete")}
                </button>
                <button
                  type="button"
                  onClick={props.onCancelDelete}
                  disabled={props.archiveBusy}
                  className="rounded border border-border px-2.5 py-1.5 text-xs text-text-muted hover:text-text"
                >
                  {t("common.cancel")}
                </button>
              </>
            ) : (
              <button
                type="button"
                onClick={props.onRequestDelete}
                disabled={props.archiveBusy}
                className="inline-flex items-center gap-1.5 rounded border border-border px-2.5 py-1.5 text-xs text-error hover:bg-bg-input disabled:opacity-40"
              >
                <Glyph d={GLYPH_TRASH} size={13} />
                {t("common.delete")}
              </button>
            )}
          </span>
        </footer>
      ) : (
        <footer className="chat-composer-safe shrink-0 px-2 pt-2 sm:px-5">
          {props.sendError && <p className="mx-1 mb-1 text-xs text-error">{props.sendError}</p>}
          {props.contextChip}
          {props.queuedMessages}
          <form
            onDragOver={event=>{if(props.attachments.options.files!==false)event.preventDefault()}}
            onDrop={event=>{if(props.attachments.options.files!==false){event.preventDefault();void props.attachments.add(Array.from(event.dataTransfer.files));}}}
            onPaste={event=>{if(props.attachments.options.files!==false&&event.clipboardData.files.length){event.preventDefault();void props.attachments.add(Array.from(event.clipboardData.files));return}
              const plain=Date.now()-plainPasteAt.current<1000;plainPasteAt.current=0;
              if(!plain&&props.attachments.paste(event.clipboardData.getData("text/plain")))event.preventDefault();
            }}
            onSubmit={(event) => {
              event.preventDefault();
              if (hasDraft && !props.sending && !props.voiceActive) props.onSend();
            }}
            className="chat-composer-box"
            data-layout={layout}
          >
            <ComposerAttachments controller={props.attachments}/>
            <div className="chat-composer-entry" onMouseDown={event=>{if(event.target===event.currentTarget){event.preventDefault();props.inputRef.current?.focus()}}}>
            <textarea
              ref={props.inputRef}
              value={props.draft}
              disabled={props.voiceActive}
              onChange={(event) => props.onDraftChange(event.target.value, event.target)}
              aria-description={ghost?t("replySuggestion.description",{text:ghost}):undefined}
              onKeyDown={event=>{
                if((event.code==="KeyV"||event.key.toLowerCase()==="v")&&event.shiftKey&&(event.metaKey||event.ctrlKey))plainPasteAt.current=Date.now();
                if(ghost&&!event.nativeEvent.isComposing&&!event.shiftKey&&!event.altKey&&!event.ctrlKey&&!event.metaKey){
                  if(event.key==="Tab"){event.preventDefault();props.onAcceptReplySuggestion?.();return}
                  if(event.key==="Escape"){event.preventDefault();event.stopPropagation();props.onDismissReplySuggestion?.();return}
                }
                props.onComposerKeyDown(event);
              }}
              rows={1}
              placeholder={ghost?"":props.voiceActive ? t("voice.endToType") : agentOffline ? t("chat.agentOfflinePlaceholder") : props.connected ? t("chat.placeholder") : t("chat.reconnectingPlaceholder")}
              className="chat-composer-input"
              autoFocus={
                typeof window !== "undefined" &&
                window.matchMedia("(hover: hover) and (pointer: fine)").matches
              }
            />
            {ghost&&<button type="button" className="chat-composer-ghost" aria-label={t("replySuggestion.use")} onClick={()=>props.onAcceptReplySuggestion?.()} onKeyDown={event=>{if(event.key==="Escape"){event.preventDefault();event.stopPropagation();props.onDismissReplySuggestion?.();props.inputRef.current?.focus()}}}>
              <span className="chat-composer-ghost-text">{ghost}</span><span className="chat-composer-ghost-hint">{t("replySuggestion.hint")}</span>
            </button>}
            </div>
            <div className="chat-composer-toolbar">{!props.voiceActive && <ComposerMenu controller={props.attachments}/>}{props.voiceControl}
            <button
              type={showBreak ? "button" : "submit"}
              onClick={showBreak ? props.onSoftBreak : undefined}
              disabled={agentOffline || props.voiceActive || (showBreak ? props.breakBusy || props.breakRequested : props.sending || !hasDraft || props.attachments.items.some(i=>!i.attachment || i.busy || i.error))}
              className="chat-composer-send"
              aria-label={showBreak ? breakLabel : t("chat.send")}
              aria-busy={showBreak && props.breakBusy ? true : undefined}
              title={showBreak ? (props.breakBusy || props.breakRequested ? breakLabel : t("chat.breakHint")) : t("chat.sendHint")}
            >
              {showBreak ? <Glyph d={GLYPH_PAUSE} size={20} /> : <svg
                viewBox="0 0 24 24"
                width="20" height="20" aria-hidden="true"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.8"
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                <path d="M12 19V5 M5 12l7-7 7 7" />
              </svg>}
            </button>
            </div>
          </form>
        </footer>
      )}
    </section>
  );
}
