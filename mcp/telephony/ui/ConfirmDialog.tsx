import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";

export interface ConfirmRequest {
  title: string;
  /** Who else notices, in one or two sentences. */
  message: string;
  action: string;
}

/** Asks before something that affects other people. The dialog element traps
 * focus, closes on Escape and gives focus back to the button that opened it. */
export function useConfirm() {
  const [request, setRequest] = useState<ConfirmRequest | null>(null);
  const answer = useRef<((confirmed: boolean) => void) | undefined>(undefined);
  const settle = useCallback((confirmed: boolean) => {
    const done = answer.current;
    answer.current = undefined;
    setRequest(null);
    done?.(confirmed);
  }, []);
  const confirm = useCallback((next: ConfirmRequest) => new Promise<boolean>((resolve) => {
    answer.current?.(false);
    answer.current = resolve;
    setRequest(next);
  }), []);
  useEffect(() => () => answer.current?.(false), []);
  return { confirm, confirmDialog: request ? <ConfirmDialog request={request} settle={settle} /> : null };
}

function ConfirmDialog({ request, settle }: { request: ConfirmRequest; settle: (confirmed: boolean) => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const element = dialog.current;
    if (!element?.open) element?.showModal();
    return () => element?.close();
  }, []);
  return (
    <dialog
      ref={dialog}
      aria-labelledby="telephony-confirm-title"
      aria-describedby="telephony-confirm-message"
      onCancel={(event) => { event.preventDefault(); settle(false); }}
      className="rounded-lg border border-border bg-bg-card p-5 text-text backdrop:bg-bg-overlay"
      style={{ margin: "auto", width: "min(26rem, calc(100vw - 2rem))" }}
    >
      <h2 id="telephony-confirm-title" className="text-sm font-semibold">{request.title}</h2>
      <p id="telephony-confirm-message" className="mt-2 text-sm text-text-muted">{request.message}</p>
      <div className="mt-4 flex justify-end gap-2">
        <button type="button" onClick={() => settle(false)} className="h-9 rounded border border-border px-3 text-sm hover:bg-bg-hover">Cancel</button>
        <button type="button" onClick={() => settle(true)} className="h-9 rounded bg-error px-3 text-sm font-medium text-bg">{request.action}</button>
      </div>
    </dialog>
  );
}
