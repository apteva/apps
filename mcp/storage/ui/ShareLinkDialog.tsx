import { useEffect, useRef, useState } from "react";

export interface SharedLink { name: string; url: string; note: string }

const button = "rounded border border-border px-3 py-1.5 hover:bg-bg-input";

/** The link stays visible: clipboard access is missing on plain-http
 *  dashboards and can be refused by the browser. */
export function ShareLinkDialog({ link, onClose }: { link: SharedLink; onClose: () => void }) {
  const modal = useRef<HTMLDialogElement>(null);
  const field = useRef<HTMLInputElement>(null);
  const [copied, setCopied] = useState<boolean>();

  async function copy() {
    try {
      await navigator.clipboard.writeText(link.url);
      setCopied(true);
    } catch {
      field.current?.select();
      // Deprecated, but the only way to copy without a secure context.
      setCopied(document.execCommand("copy"));
    }
  }

  useEffect(() => {
    const element = modal.current;
    element?.showModal();
    void copy();
    return () => element?.close();
  }, []);

  return (
    <dialog ref={modal} aria-label="Share link" onCancel={(event) => { event.preventDefault(); onClose(); }}
      className="storage-bulk-dialog rounded-lg border border-border p-0 shadow-xl">
      <div className="space-y-4 p-4 sm:p-5">
        <div>
          <h2 className="text-base font-semibold">Share link</h2>
          <p className="break-all text-xs text-text-muted">{link.name}</p>
        </div>
        <input ref={field} readOnly aria-label="Link" value={link.url} onFocus={(event) => event.currentTarget.select()}
          className="w-full rounded border border-border bg-bg-input px-3 py-2 text-sm text-text" />
        <p className="text-sm text-text-muted">{link.note}</p>
        <footer className="flex flex-wrap items-center justify-end gap-2 text-sm">
          <span role="status" className="mr-auto text-xs text-text-muted">
            {copied === undefined ? "" : copied ? "Copied" : "Select the link and copy it manually."}
          </span>
          <button type="button" className={button} onClick={() => void copy()}>Copy</button>
          <button type="button" className={button} onClick={onClose}>Close</button>
        </footer>
      </div>
    </dialog>
  );
}
