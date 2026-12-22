import { useEffect, useLayoutEffect, useRef, useState, type SyntheticEvent } from "react";
import { useConversationLocalization } from "./i18n";
import { kilobytes, lineCount, textBytes } from "./pastedTextModel";
import type { Attachment } from "./types";

const icon = { viewBox: "0 0 24 24", fill: "none", stroke: "currentColor", strokeWidth: 1.7, strokeLinecap: "round", strokeLinejoin: "round", "aria-hidden": true } as const;
const PasteIcon = () => <svg {...icon} width="14" height="14"><path d="M9 4H6v17h12V4h-3"/><path d="M9 2.5h6v4H9zM9.5 11h5M9.5 15h5"/></svg>;
const CloseIcon = () => <svg {...icon} width="14" height="14"><path d="M6 6l12 12M18 6 6 18"/></svg>;

export function usePasteLines() {
  const { t } = useConversationLocalization();
  return (count: number) => t(count === 1 ? "paste.line" : "paste.lines", { count });
}

/** The block above the input, and above the message once it is sent. */
export function PastedTextCard({ preview = "", lines = 0, busy = false, error, onOpen, onRemove, onRetry }: {
  preview?: string; lines?: number; busy?: boolean; error?: string; onOpen: () => void; onRemove?: () => void; onRetry?: () => void;
}) {
  const { t } = useConversationLocalization();
  const pasteLines = usePasteLines();
  return <div className="chat-paste-card" data-error={error ? "" : undefined}>
    <button type="button" className="chat-paste-open" aria-label={t("paste.open", { lines: pasteLines(lines) })} aria-haspopup="dialog" onClick={onOpen}>
      <span className="chat-paste-preview" aria-hidden="true">{preview}</span>
      <span className="chat-paste-label"><PasteIcon/><span>{t("paste.title")}</span><small role={busy ? "status" : undefined}>{busy ? t("composer.uploading") : pasteLines(lines)}</small></span>
    </button>
    {error && onRetry && <button type="button" className="chat-paste-retry" title={error} onClick={onRetry}>{t("composer.retry")}</button>}
    {onRemove && <button type="button" className="chat-paste-remove" aria-label={t("paste.remove")} title={t("paste.remove")} onClick={onRemove}><CloseIcon/></button>}
  </div>;
}

/** Reads the whole paste. In the composer it can also go back into the input. */
export function PastedTextDialog({ name, load, close, onEdit }: { name: string; load: () => Promise<string>; close: () => void; onEdit?: (text: string) => void }) {
  const { t } = useConversationLocalization();
  const pasteLines = usePasteLines();
  const dialog = useRef<HTMLDialogElement>(null);
  const [text, setText] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [copied, setCopied] = useState<"" | "done" | "failed">("");
  const loadRef = useRef(load);
  useEffect(() => { dialog.current?.showModal?.(); }, []);
  useEffect(() => {
    let active = true;
    loadRef.current().then(value => { if (active) setText(value); }, () => { if (active) setError(t("paste.failed")); });
    return () => { active = false; };
  }, []); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(""), 1600);
    return () => window.clearTimeout(timer);
  }, [copied]);
  // Closing the native dialog first puts focus back where it was.
  const dismiss = () => { if (dialog.current?.open) dialog.current.close(); else close(); };
  const copy = async () => {
    try { await navigator.clipboard.writeText(text ?? ""); setCopied("done"); } catch { setCopied("failed"); }
  };
  const download = () => {
    const link = document.createElement("a");
    link.href = URL.createObjectURL(new Blob([text ?? ""], { type: "text/plain;charset=utf-8" }));
    link.download = name;
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  };
  // The dialog sits inside the composer form, which has its own paste, drop
  // and key handling.
  const own = (event: SyntheticEvent) => event.stopPropagation();
  return <dialog ref={dialog} className="chat-paste-dialog" aria-label={t("paste.title")} onClose={close} onPaste={own} onDrop={own} onDragOver={own} onKeyDown={own}
    onClick={event => { event.stopPropagation(); if (event.target === event.currentTarget) dismiss(); }}>
    <div className="chat-paste-dialog-body">
      <header><strong>{t("paste.title")}</strong>{text !== null && <small>{pasteLines(lineCount(text))} · {t("paste.size", { count: kilobytes(textBytes(text)) })}</small>}
        <button type="button" className="chat-paste-close" aria-label={t("common.close")} title={t("common.close")} onClick={dismiss}><CloseIcon/></button></header>
      {error ? <p role="alert" className="chat-attachment-error">{error}</p> : <pre tabIndex={0}>{text ?? t("paste.loading")}</pre>}
      <footer>
        {onEdit && <button type="button" disabled={text === null} onClick={() => { dismiss(); onEdit(text ?? ""); }}>{t("paste.edit")}</button>}
        <button type="button" disabled={text === null} onClick={download}>{t("composer.download")}</button>
        <button type="button" disabled={text === null} onClick={() => void copy()} aria-live="polite">{t(copied === "done" ? "code.copied" : copied === "failed" ? "code.copyFailed" : "code.copy")}</button>
      </footer>
    </div>
  </dialog>;
}

const FOLDED_LINES = 12;
const FOLD_FROM_LINES = 16;

/**
 * A person's own message, folded when it is long. It is measured, because a
 * short text can wrap to many lines in a narrow widget. A few lines past the
 * fold are shown rather than hidden behind a button.
 */
export function UserMessageText({ text }: { text: string }) {
  const { t } = useConversationLocalization();
  const candidate = text.length > 400 || lineCount(text) > FOLD_FROM_LINES;
  const body = useRef<HTMLParagraphElement>(null);
  const toggle = useRef<HTMLButtonElement>(null);
  const anchor = useRef<number | null>(null);
  const [long, setLong] = useState(candidate);
  const [open, setOpen] = useState(false);
  useLayoutEffect(() => {
    const element = body.current;
    if (!element || !candidate) { setLong(false); return; }
    const measure = () => setLong(element.scrollHeight > (parseFloat(getComputedStyle(element).lineHeight) || 22) * FOLD_FROM_LINES);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, [text, candidate]);
  useLayoutEffect(() => {
    if (anchor.current === null) return;
    const scroller = toggle.current?.closest<HTMLElement>(".chat-transcript");
    if (scroller) {
      // Folding keeps the button under the pointer; unfolding leaves the text
      // where it starts and tells the transcript it may no longer be at its end.
      if (!open) scroller.scrollTop += (toggle.current?.getBoundingClientRect().top ?? 0) - anchor.current;
      scroller.dispatchEvent(new Event("scroll"));
    }
    anchor.current = null;
  }, [open]);
  const folded = long && !open;
  return <>
    <p ref={body} className="chat-user-text text-text text-[15px] sm:text-sm leading-relaxed whitespace-pre-wrap break-words" data-folded={folded ? "" : undefined} style={folded ? { maxHeight: `calc(${FOLDED_LINES} * 1.625em)` } : undefined}>{text}</p>
    {long && <button ref={toggle} type="button" className="chat-user-text-toggle" aria-expanded={open} onClick={() => { anchor.current = toggle.current?.getBoundingClientRect().top ?? 0; setOpen(!open); }}>{t(open ? "code.showLess" : "message.showMore")}</button>}
  </>;
}

/** Names for lists of attachments: a paste has no file name worth showing. */
export function useAttachmentName() {
  const { t } = useConversationLocalization();
  const pasteLines = usePasteLines();
  return (item: Attachment) => item.pasted ? t("paste.name", { lines: pasteLines(item.lines ?? 0) }) : item.name || item.mime_type || t("queue.attachment");
}
