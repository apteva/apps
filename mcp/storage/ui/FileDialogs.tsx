import { useEffect, useRef, useState, type ReactNode } from "react";

const button = "rounded border border-border px-3 py-1.5 hover:bg-bg-input disabled:opacity-40";
const primary = "rounded border border-accent px-3 py-1.5 text-accent hover:bg-bg-input disabled:opacity-40";
const danger = "rounded border border-red/40 px-3 py-1.5 text-red hover:bg-red/10 disabled:opacity-40";
const field = "w-full rounded border border-border bg-bg-input px-3 py-2 text-sm text-text";

/** Keeps a dialog open while its action runs, and shows why it failed. */
function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function run(action: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await action();
    } catch (cause) {
      setError((cause as Error).message);
      setBusy(false);
    }
  }
  return { busy, error, run };
}

function Frame({ title, error, busy, onClose, onSubmit, children, actions }: {
  title: string;
  error: string;
  busy: boolean;
  onClose: () => void;
  onSubmit: () => void;
  children: ReactNode;
  actions: ReactNode;
}) {
  const modal = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const element = modal.current;
    element?.showModal();
    return () => element?.close();
  }, []);
  return (
    <dialog ref={modal} aria-label={title} onCancel={(event) => { event.preventDefault(); if (!busy) onClose(); }}
      className="storage-bulk-dialog rounded-lg border border-border p-0 shadow-xl">
      <form className="space-y-4 p-4 sm:p-5" onSubmit={(event) => { event.preventDefault(); onSubmit(); }}>
        <h2 className="text-base font-semibold">{title}</h2>
        <div className="space-y-3 break-words text-sm text-text-muted">{children}</div>
        {error && <p role="alert" className="break-words text-sm text-red">{error}</p>}
        <footer className="flex flex-wrap justify-end gap-2 text-sm">
          <button type="button" className={button} disabled={busy} onClick={onClose}>Cancel</button>
          {actions}
        </footer>
      </form>
    </dialog>
  );
}

export function ConfirmDialog({ title, confirm, children, onClose, onConfirm }: {
  title: string;
  confirm: string;
  children: ReactNode;
  onClose: () => void;
  onConfirm: () => Promise<void>;
}) {
  const { busy, error, run } = useAction();
  return (
    <Frame title={title} error={error} busy={busy} onClose={onClose} onSubmit={() => void run(onConfirm)}
      actions={<button type="submit" className={primary} disabled={busy}>{confirm}</button>}>
      <p>{children}</p>
    </Frame>
  );
}

export function ShareFileDialog({ name, onClose, onCreate, onRevoke }: {
  name: string;
  onClose: () => void;
  onCreate: () => Promise<void>;
  /** Only for private files; "Make private" does this for the others. */
  onRevoke?: () => Promise<void>;
}) {
  const { busy, error, run } = useAction();
  return (
    <Frame title="Share file" error={error} busy={busy} onClose={onClose} onSubmit={() => void run(onCreate)}
      actions={<>
        {onRevoke && <button type="button" className={button} disabled={busy} onClick={() => void run(onRevoke)}>Revoke earlier links</button>}
        <button type="submit" className={primary} disabled={busy}>Create link</button>
      </>}>
      <p>Create a link to {name} that anyone can open for 24 hours.</p>
    </Frame>
  );
}

export function EditFileDialog({ name, folder, onClose, onSave }: {
  name: string;
  folder: string;
  onClose: () => void;
  onSave: (change: { name?: string; folder?: string }) => Promise<void>;
}) {
  const { busy, error, run } = useAction();
  const [nextName, setName] = useState(name);
  const [nextFolder, setFolder] = useState(folder);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => {
    // Select the name without its extension, as file managers do.
    const dot = name.lastIndexOf(".");
    input.current?.focus();
    input.current?.setSelectionRange(0, dot > 0 ? dot : name.length);
  }, []);

  const cleanName = nextName.trim();
  const cleanFolder = `/${nextFolder.trim().split("/").filter(Boolean).join("/")}/`.replace("//", "/");
  const change = {
    ...(cleanName !== name ? { name: cleanName } : {}),
    ...(cleanFolder !== folder ? { folder: cleanFolder } : {}),
  };
  const problem = !cleanName ? "Enter a name."
    : /[/\\]/.test(cleanName) ? "A name cannot contain slashes. Use Folder to move the file."
    : cleanFolder.split("/").some((part) => part === "." || part === "..") ? "A folder cannot contain . or .."
    : "";
  return (
    <Frame title="Rename or move" error={problem || error} busy={busy} onClose={onClose}
      onSubmit={() => { if (!problem && Object.keys(change).length) void run(() => onSave(change)); }}
      actions={<button type="submit" className={primary} disabled={busy || !!problem || !Object.keys(change).length}>Save</button>}>
      <label className="block space-y-1"><span>Name</span>
        <input ref={input} className={field} value={nextName} disabled={busy} onChange={(event) => setName(event.target.value)} /></label>
      <label className="block space-y-1"><span>Folder</span>
        <input className={field} value={nextFolder} disabled={busy} onChange={(event) => setFolder(event.target.value)} />
        <span className="block text-xs">A folder that does not exist yet is created.</span></label>
    </Frame>
  );
}

export function DeleteFolderDialog({ name, count, onClose, onDelete }: {
  name: string;
  count: number;
  onClose: () => void;
  onDelete: () => Promise<void>;
}) {
  const { busy, error, run } = useAction();
  const [typed, setTyped] = useState("");
  // Deleting many files at once cannot be undone, so it takes more than a click.
  const guarded = count >= 10;
  const ready = !guarded || typed.trim() === name;
  return (
    <Frame title="Delete folder" error={error} busy={busy} onClose={onClose} onSubmit={() => { if (ready) void run(onDelete); }}
      actions={<button type="submit" className={danger} disabled={busy || !ready}>{busy ? "Deleting…" : "Delete folder"}</button>}>
      <p>{count === 0 ? `${name} is empty.` : `This permanently deletes ${name} and the ${count === 1 ? "file" : `${count.toLocaleString()} files`} in it, including subfolders. You cannot undo it.`}</p>
      {guarded && <label className="block space-y-1"><span>Type {name} to confirm</span>
        <input className={field} value={typed} disabled={busy} autoComplete="off" onChange={(event) => setTyped(event.target.value)} /></label>}
    </Frame>
  );
}
