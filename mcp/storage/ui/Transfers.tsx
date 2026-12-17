import { useEffect, useRef, useState } from "react";
import { abortUploadServer, simpleUploadCap, uploadResumable } from "./uploadResumable";
import { selectDropped, selectFiles, selectFolder, selectionNotice, type UploadSelection } from "./uploadSelection";

// The server runs four transfers at a time for everyone, so a folder of small
// files leaves one free. A large file sends its own parts in parallel and runs
// alone.
const maxParallelUploads = 3;
// Rendering every row of a very large folder would freeze the dialog.
const maxListedTransfers = 1000;
const publishInterval = 100;

declare module "react" {
  interface InputHTMLAttributes<T> {
    webkitdirectory?: string;
  }
}

type Status = "queued" | "active" | "completed" | "failed" | "cancelled";
type Phase = "checking" | "uploading" | "finalizing";

interface Transfer {
  id: number;
  name: string;
  folder: string;
  size: number;
  loaded: number;
  status: Status;
  phase?: Phase;
  speed?: number;
  error?: string;
  file?: File;
  controller?: AbortController;
  serverUploadId?: string;
}

const filters: {status: Status; label: string}[] = [
  { status: "active", label: "Active" },
  { status: "queued", label: "Queued" },
  { status: "failed", label: "Failed" },
  { status: "completed", label: "Completed" },
  { status: "cancelled", label: "Cancelled" },
];

export function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 ** 2) return `${(bytes / 1024).toFixed(1)} kB`;
  if (bytes < 1024 ** 3) return `${(bytes / 1024 ** 2).toFixed(1)} MB`;
  return `${(bytes / 1024 ** 3).toFixed(2)} GB`;
}

export function useTransfers(projectId: string, installId: number, onIdle: () => void) {
  const [jobs, setJobs] = useState<Transfer[]>([]);
  const queue = useRef(new Map<number, Transfer>());
  const nextId = useRef(0);
  const active = useRef(new Set<number>());
  const largeActive = useRef(false);
  const session = useRef(0);
  const publishTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [notice, setNotice] = useState<string>();
  const mounted = useRef(true);
  const onIdleRef = useRef(onIdle);
  onIdleRef.current = onIdle;
  const scope = { projectId, installId };

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      session.current++;
      if (publishTimer.current) clearTimeout(publishTimer.current);
      publishTimer.current = null;
      for (const job of queue.current.values()) {
        job.controller?.abort();
        if (job.serverUploadId) void abortUploadServer(job.serverUploadId, { projectId, installId });
      }
      queue.current.clear();
    };
  }, [projectId, installId]);

  function publish() {
    if (publishTimer.current) clearTimeout(publishTimer.current);
    publishTimer.current = null;
    if (mounted.current) setJobs(Array.from(queue.current.values()));
  }

  function update(id: number, patch: Partial<Transfer>) {
    const job = queue.current.get(id);
    if (!job) return;
    queue.current.set(id, { ...job, ...patch });
    // Parallel uploads report progress constantly; render them in batches.
    publishTimer.current ??= setTimeout(publish, publishInterval);
  }

  async function upload(job: Transfer, file: File) {
    const controller = new AbortController();
    update(job.id, { status: "active", phase: "checking", controller });
    let sampleAt = performance.now();
    let sampleBytes = 0;
    let speed = 0;
    let baseline = true;
    try {
      await uploadResumable(file, {
        ...scope,
        folder: job.folder,
        signal: controller.signal,
        onPhase: (phase) => update(job.id, { phase, speed: undefined }),
        onUploadIdAssigned: (serverUploadId) => update(job.id, { serverUploadId }),
        onProgress: (loaded) => {
          if (controller.signal.aborted) return;
          const now = performance.now();
          const elapsed = (now - sampleAt) / 1000;
          if (baseline) {
            baseline = false;
            sampleAt = now;
            sampleBytes = loaded;
          } else if (elapsed >= 0.25 && loaded > sampleBytes) {
            const measured = (loaded - sampleBytes) / elapsed;
            speed = speed ? speed * 0.75 + measured * 0.25 : measured;
            sampleAt = now;
            sampleBytes = loaded;
          }
          update(job.id, { loaded, speed });
        },
      });
      update(job.id, { status: "completed", loaded: job.size, file: undefined, serverUploadId: undefined, controller: undefined });
    } catch (error) {
      if (controller.signal.aborted || (error as Error).name === "AbortError") {
        update(job.id, { status: "cancelled", file: undefined, serverUploadId: undefined, controller: undefined });
      } else {
        // Keep the original File and its session so Retry can resume confirmed parts.
        update(job.id, { status: "failed", error: (error as Error).message, controller: undefined });
      }
    }
  }

  function drain() {
    for (const job of queue.current.values()) {
      if (job.status !== "queued" || !job.file || active.current.has(job.id)) continue;
      const limit = job.size > simpleUploadCap || largeActive.current ? 1 : maxParallelUploads;
      if (active.current.size >= limit) break;
      largeActive.current = job.size > simpleUploadCap;
      active.current.add(job.id);
      void upload(job, job.file).finally(() => {
        active.current.delete(job.id);
        if (!active.current.size) largeActive.current = false;
        if (!mounted.current) return;
        drain();
        if (!active.current.size) onIdleRef.current();
      });
    }
  }

  function add(selection: UploadSelection) {
    setNotice(selectionNotice(selection));
    for (const { file, folder } of selection.items) {
      const id = ++nextId.current;
      queue.current.set(id, { id, file, name: file.name, size: file.size, loaded: 0, folder, status: "queued" });
    }
    publish();
    drain();
  }

  /** Must run inside the drop handler; see selectDropped. */
  function addDropped(data: DataTransfer, folder: string) {
    const current = session.current;
    const selection = selectDropped(data, folder);
    setNotice("Reading dropped items…");
    void selection.then((result) => {
      // The panel may have moved to another project while folders were read.
      if (mounted.current && current === session.current) add(result);
    });
  }

  function retry(id?: number) {
    for (const job of queue.current.values()) {
      if (job.status === "failed" && (id === undefined || job.id === id)) {
        queue.current.set(job.id, { ...job, status: "queued", loaded: 0, speed: undefined, error: undefined });
      }
    }
    publish();
    drain();
  }

  function cancel(job: Transfer) {
    const current = queue.current.get(job.id);
    if (current?.status === "queued") {
      if (current.serverUploadId) void abortUploadServer(current.serverUploadId, scope);
      update(job.id, { status: "cancelled", file: undefined, serverUploadId: undefined });
    } else if (current?.status === "active") {
      current.controller?.abort();
      // The helper uses its own request to clean up an aborted multipart session.
      publish();
    }
  }

  function clear(status: "completed" | "cancelled") {
    for (const job of queue.current.values()) {
      if (job.status === status) queue.current.delete(job.id);
    }
    publish();
  }

  function dismissFailed(id: number) {
    const job = queue.current.get(id);
    if (job?.status !== "failed") return;
    if (job.serverUploadId) void abortUploadServer(job.serverUploadId, scope);
    queue.current.delete(id);
    publish();
  }

  return { jobs, notice, add, addDropped, retry, cancel, clear, dismissFailed };
}

export type TransferQueue = ReturnType<typeof useTransfers>;

const transferButton = "rounded border border-border px-3 py-1.5 hover:bg-bg-input focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent";

export function TransfersDialog({ queue, folder, onClose }: {
  queue: TransferQueue;
  folder: string;
  onClose: () => void;
}) {
  const modal = useRef<HTMLDialogElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const folderPicker = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const [filter, setFilter] = useState<Status | "all">("all");
  const [dragging, setDragging] = useState(false);
  const counts = { active: 0, queued: 0, completed: 0, failed: 0, cancelled: 0 };
  let total = 0;
  let loaded = 0;
  let speed = 0;
  for (const job of queue.jobs) {
    counts[job.status]++;
    if (job.status !== "cancelled") {
      total += job.size;
      loaded += Math.min(job.size, job.loaded);
    }
    if (job.status === "active" && job.phase === "uploading") speed += job.speed ?? 0;
  }
  const visible = filter === "all" ? queue.jobs : queue.jobs.filter((job) => job.status === filter);
  const pct = total > 0 ? Math.floor(100 * loaded / total) : counts.completed > 0 && !counts.queued && !counts.active ? 100 : 0;
  const remaining = Math.max(0, total - loaded);
  const eta = speed && !counts.failed && remaining > 0 ? Math.ceil(remaining / speed) : 0;

  useEffect(() => {
    const element = modal.current;
    element?.showModal();
    return () => element?.close();
  }, []);

  function add(selection: UploadSelection) {
    queue.add(selection);
    setFilter("all");
  }

  return (
    <dialog
      ref={modal}
      aria-label="Uploads"
      onCancel={(event) => { event.preventDefault(); onClose(); }}
      className="storage-transfers rounded-lg border border-border bg-bg-card p-0 text-text shadow-xl"
    >
      <div className="space-y-4 p-4 sm:p-5">
        <header className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <h2 className="text-base font-semibold">Uploads</h2>
            <p className="break-all text-xs text-text-muted">Destination {folder}</p>
          </div>
          <button type="button" className={transferButton} onClick={onClose}>Hide</button>
        </header>
        <div
          className={`flex flex-wrap items-center justify-between gap-2 rounded border border-dashed px-3 py-3 text-sm ${dragging ? "border-accent" : "border-border"}`}
          onDragOver={(event) => { event.preventDefault(); setDragging(true); }}
          onDragLeave={() => setDragging(false)}
          onDrop={(event) => { event.preventDefault(); setDragging(false); queue.addDropped(event.dataTransfer, folder); setFilter("all"); }}
        >
          <span className="text-text-muted">Drop files or folders here</span>
          <div className="flex flex-wrap gap-2">
            <button type="button" className={transferButton} onClick={() => picker.current?.click()}>Choose files</button>
            <button type="button" className={transferButton} onClick={() => folderPicker.current?.click()}>Choose folder</button>
          </div>
          <input ref={picker} type="file" multiple aria-label="Choose files to upload" className="hidden"
            onChange={(event) => { add(selectFiles(event.currentTarget.files ?? [], folder)); event.currentTarget.value = ""; }} />
          <input ref={folderPicker} type="file" multiple webkitdirectory="" aria-label="Choose a folder to upload" className="hidden"
            onChange={(event) => { add(selectFolder(event.currentTarget.files ?? [], folder)); event.currentTarget.value = ""; }} />
        </div>
        {queue.notice && <p role="status" aria-label="Upload notice" className="break-words text-xs text-text-muted">{queue.notice}</p>}
        {queue.jobs.length > 0 && <>
          <div className="space-y-1">
            <div className="flex flex-wrap justify-between gap-x-3 text-sm">
              <span role="status">{counts.completed} of {queue.jobs.length - counts.cancelled} files uploaded{counts.cancelled > 0 && ` · ${counts.cancelled} cancelled`}</span>
              <span className="text-text-muted">{speed ? `${formatSize(speed)}/s` : formatSize(loaded)}{eta > 0 && ` · ~${eta < 60 ? `${eta}s` : `${Math.ceil(eta / 60)} min`} left`}</span>
            </div>
            <progress aria-label="Upload bytes transferred" className="block h-2 w-full accent-accent" value={pct} max={100} />
          </div>
          <div className="flex flex-wrap items-center gap-1 text-xs" role="group" aria-label="Transfer status">
            <button type="button" className={transferButton} aria-pressed={filter === "all"}
              onClick={() => { setFilter("all"); if (list.current) list.current.scrollTop = 0; }}>All {queue.jobs.length}</button>
            {filters.map(({status, label}) => (
              <button type="button" key={status} aria-pressed={filter === status}
                className={`${transferButton} ${filter === status ? "border-accent text-accent" : ""}`}
                onClick={() => { setFilter(status); if (list.current) list.current.scrollTop = 0; }}>{label} {counts[status]}</button>
            ))}
          </div>
          <ul ref={list} aria-label="Files in transfer queue" className="storage-transfer-list divide-y divide-border rounded border border-border">
            {visible.length === 0 && <li className="px-3 py-4 text-sm text-text-muted">No files in this status.</li>}
            {visible.slice(0, maxListedTransfers).map((job) => (
              <li key={job.id} className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-3 py-2 text-xs">
                <div className="min-w-0 flex-1">
                  <div className="break-all text-sm">{job.name}</div>
                  <div className="break-all text-text-muted">{job.folder}</div>
                  {job.status === "failed" && <div className="break-words text-red">{job.error}</div>}
                </div>
                <span className={job.status === "failed" ? "text-red" : "text-text-muted"}>{transferStatus(job)}</span>
                {(job.status === "active" || job.status === "queued") && <button type="button" className={transferButton}
                  aria-label={`Cancel ${job.name}`} disabled={job.controller?.signal.aborted}
                  onClick={() => queue.cancel(job)}>Cancel</button>}
                {job.status === "failed" && <>
                  <button type="button" className={transferButton} aria-label={`Retry ${job.name}`}
                    onClick={() => { queue.retry(job.id); setFilter("active"); }}>Retry</button>
                  <button type="button" className={transferButton} aria-label={`Dismiss ${job.name}`}
                    onClick={() => queue.dismissFailed(job.id)}>Dismiss</button>
                </>}
              </li>
            ))}
            {visible.length > maxListedTransfers && <li className="px-3 py-2 text-xs text-text-muted">
              Showing the first {maxListedTransfers.toLocaleString()} of {visible.length.toLocaleString()} files.
            </li>}
          </ul>
          <footer className="flex flex-wrap justify-end gap-2 text-xs">
            {counts.cancelled > 0 && <button type="button" className={transferButton} onClick={() => queue.clear("cancelled")}>Clear cancelled</button>}
            {counts.completed > 0 && <button type="button" className={transferButton} onClick={() => queue.clear("completed")}>Clear completed</button>}
            {counts.failed > 0 && <button type="button" className={transferButton} onClick={() => { queue.retry(); setFilter("all"); }}>Retry failed</button>}
          </footer>
        </>}
      </div>
    </dialog>
  );
}

function transferStatus(job: Transfer): string {
  switch (job.status) {
    case "queued": return "Queued";
    case "completed": return "Uploaded";
    case "failed": return "Failed";
    case "cancelled": return "Cancelled";
    case "active":
      if (job.controller?.signal.aborted) return "Cancelling…";
      if (job.phase === "checking") return "Checking…";
      if (job.phase === "finalizing") return "Finalizing…";
      return job.size ? `Uploading · ${Math.min(100, Math.floor(100 * job.loaded / job.size))}%` : "Uploading…";
  }
}
