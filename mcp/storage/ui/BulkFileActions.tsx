import { useEffect, useRef, useState } from "react";

export type BulkAction =
  | { action: "delete" }
  | { action: "move"; folder: string }
  | { action: "visibility"; visibility: "private" | "public" };

export interface BulkFileResponse {
  results: { id: string; error?: string }[];
}

type Action = BulkAction["action"];
const button = "rounded border border-border px-3 py-1.5 hover:bg-bg-input disabled:opacity-40";

export function BulkFileDialog({ action, count, pending, processed, onCancel, onApply }: {
  action: Action;
  count: number;
  pending: boolean;
  processed: number;
  onCancel: () => void;
  onApply: (action: BulkAction) => void;
}) {
  const modal = useRef<HTMLDialogElement>(null);
  const [folder, setFolder] = useState("");
  const [visibility, setVisibility] = useState<"private" | "public">("private");
  const [valid, setValid] = useState(true);
  const names = { delete: "Delete files", move: "Move files", visibility: "Change visibility" };
  const fileLabel = `${count.toLocaleString()} ${count === 1 ? "file" : "files"}`;

  useEffect(() => {
    const element = modal.current;
    element?.showModal();
    return () => element?.close();
  }, []);

  function apply() {
    if (pending) return;
    switch (action) {
      case "delete":
        onApply({ action });
        break;
      case "move": {
        const path = folder.trim();
        if (!path.startsWith("/") || /[\u0000-\u001f\\]/.test(path) || path.split("/").some(part => part === "." || part === "..")) {
          setValid(false);
          return;
        }
        onApply({ action, folder: path });
        break;
      }
      case "visibility":
        onApply({ action, visibility });
        break;
    }
  }

  return (
    <dialog ref={modal} aria-label={names[action]}
      onCancel={(event) => { event.preventDefault(); if (!pending) onCancel(); }}
      className="storage-bulk-dialog rounded-lg border border-border p-0 shadow-xl">
      <form className="space-y-4 p-4 sm:p-5" onSubmit={(event) => { event.preventDefault(); apply(); }}>
        <h2 className="text-base font-semibold">{names[action]}</h2>
        {action === "delete" && <p className="text-sm">Permanently delete {fileLabel}? Existing links will stop working.</p>}
        {action === "move" && <label className="flex flex-col gap-1 text-sm">
          Destination folder for {fileLabel}
          <input value={folder} placeholder="/archive/" disabled={pending} aria-invalid={!valid}
            className="rounded border border-border bg-bg-input px-2 py-1.5 text-text"
            onChange={(event) => { setFolder(event.currentTarget.value); setValid(true); }} />
          {!valid && <span role="alert" className="text-red">Enter an absolute folder path, such as /archive/.</span>}
        </label>}
        {action === "visibility" && <>
          <label className="flex flex-col gap-1 text-sm">
            Visibility for {fileLabel}
            <select className="rounded border border-border bg-bg-input px-2 py-1.5 text-text"
              value={visibility} disabled={pending} onChange={(event) => setVisibility(event.currentTarget.value === "public" ? "public" : "private")}>
              <option value="private">Private</option>
              <option value="public">Public</option>
            </select>
          </label>
          <p className="text-xs text-text-muted">{visibility === "public"
            ? "Anyone with a file link will be able to access it."
            : "Public and signed links will stop working."}</p>
        </>}
        {pending && <p role="status" className="text-sm text-text-muted">Processed {processed.toLocaleString()} of {fileLabel}</p>}
        <div className="flex flex-wrap justify-end gap-2 text-sm">
          <button type="button" className={button} disabled={pending} onClick={onCancel} autoFocus>Cancel</button>
          <button type="submit" className={`${button} ${action === "delete" ? "text-red" : "text-accent"}`}
            disabled={pending || (action === "move" && !folder.trim())}>{names[action]}</button>
        </div>
      </form>
    </dialog>
  );
}
