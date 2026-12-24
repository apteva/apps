// StoragePanel — native React port of the storage app's FilesPanel.
// Talks to the storage sidecar via /api/apps/storage/* (the platform
// proxy injects the per-install bearer token). Inherits the dashboard
// theme via Tailwind tokens.

import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { Download, File, FileAudio, FileImage, FileVideo, Folder, Pencil, Trash2 } from "lucide-react";
import { formatSize, TransfersDialog, useTransfers } from "./Transfers";
import { storageStyles } from "./storageStyles";
import { ConfirmDialog, DeleteFolderDialog, EditFileDialog, ShareFileDialog } from "./FileDialogs";
import { ShareLinkDialog, type SharedLink } from "./ShareLinkDialog";
import { BulkFileDialog, type BulkAction, type BulkFileResponse } from "./BulkFileActions";

// Inlined SDK app-event subscription. Panels are runtime-bundled
// standalone .mjs files and each app is independently installable
// from its own source — sharing across app directories would break
// the install when an app is cloned alone. The hook is small enough
// (~40 lines) that copy-and-paste is the right call until the SDK
// ships an official TS client bundle the importmap can resolve.
interface AppEventEnvelope<T = unknown> {
  topic: string;
  app: string;
  project_id: string;
  install_id: number;
  seq: number;
  time: string;
  data: T;
}
function useAppEvents<T = unknown>(
  app: string,
  projectId: string | undefined | null,
  onEvent: (ev: AppEventEnvelope<T>) => void,
) {
  const handlerRef = useRef(onEvent);
  handlerRef.current = onEvent;
  useEffect(() => {
    if (!app || !projectId) return;
    const handler = (ev: AppEventEnvelope<T>) => handlerRef.current(ev);
    // Cross-bundle multiplexer: the dashboard publishes a shared
    // (app, project) channel pool on window.__aptevaAppEvents. Every
    // panel mounted in the same realm reuses one EventSource per
    // (app, project) instead of opening its own. Without this, a few
    // panels mounted in the agent detail page burn the browser's
    // per-origin HTTP/1.1 connection budget and stuck POSTs follow.
    const bridge = (window as unknown as {
      __aptevaAppEvents?: {
        subscribe(
          app: string,
          projectId: string,
          fn: (ev: AppEventEnvelope<T>) => void,
        ): () => void;
      };
    }).__aptevaAppEvents;
    if (bridge) {
      return bridge.subscribe(app, projectId, handler);
    }
    // Fallback: panel running outside the dashboard (or before its
    // hook module loaded). Open an EventSource directly.
    let lastSeq = 0;
    let es: EventSource | null = null;
    let cancelled = false;
    let reconnectTimer: number | null = null;
    const connect = () => {
      if (cancelled) return;
      const url =
        `/api/app-events/${encodeURIComponent(app)}` +
        `?project_id=${encodeURIComponent(projectId)}` +
        (lastSeq > 0 ? `&since=${lastSeq}` : "");
      es = new EventSource(url, { withCredentials: true });
      es.onmessage = (e) => {
        try {
          const ev = JSON.parse(e.data) as AppEventEnvelope<T>;
          if (ev.seq <= lastSeq) return;
          lastSeq = ev.seq;
          handlerRef.current(ev);
        } catch {}
      };
      es.onerror = () => {
        if (es && es.readyState === EventSource.CLOSED) {
          if (reconnectTimer) window.clearTimeout(reconnectTimer);
          reconnectTimer = window.setTimeout(connect, 2000);
        }
      };
    };
    connect();
    return () => {
      cancelled = true;
      if (reconnectTimer) window.clearTimeout(reconnectTimer);
      if (es) es.close();
    };
  }, [app, projectId]);
}
interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}
interface FileRow {
  id: string;
  name: string;
  folder: string;
  size_bytes: number;
  content_type: string;
  visibility: "private" | "signed" | "public";
  sha256: string;
  created_at: string;
  updated_at?: string;
  has_thumbnail?: boolean;
  revision?: number;
  // Canonical absolute URL minted by storage. Same shape regardless
  // of visibility — what differs is whether the request needs auth.
  // For visibility=public, anyone with this URL can fetch; for
  // signed, append ?sig=&exp= via files_get_url; for private, only
  // authenticated requests succeed.
  url?: string;
}

interface FolderRow {
  name: string;
  path: string;
  created_at?: string;
  updated_at?: string;
  file_count?: number;
  size_bytes?: number;
}

interface BrowsePage {
  folders: FolderRow[];
  files: FileRow[];
  offset: number;
  total: number;
  total_files: number;
  total_folders: number;
}
type BrowseResponse = Omit<BrowsePage, "files"> & {
  files: (Omit<FileRow, "id"> & { id: string | number; id_string?: string })[];
};
const API = "/api/apps/storage";
type SortField = "name" | "size" | "modified";
type Sort = `${SortField}_${"asc" | "desc"}`;
interface Position { folder: string; query: string; offset: number; limit: number; sort: Sort }
const browseKey = ({ folder, query, offset, limit, sort }: Position) => JSON.stringify([folder, query, offset, limit, sort]);

// The open folder is part of the address on Storage's own page, so Back,
// Forward, reload and shared links work. Elsewhere the panel is only a guest.
const ownsAddress = () => /\/apps\/storage\/page\/?$/.test(window.location.pathname);
function folderFromAddress(scope: string): string {
  if (!ownsAddress()) return "/";
  // After a project switch the address still names the other project's folder.
  const owner = window.history.state?.storageScope;
  const value = owner && owner !== scope ? null : new URLSearchParams(window.location.search).get("folder");
  if (!value || /(^|\/)\.{1,2}(\/|$)/.test(value)) return "/";
  const path = value.split("/").filter(Boolean).join("/");
  return path ? `/${path}/` : "/";
}
function writeAddress(scope: string, folder: string, mode: "push" | "replace") {
  if (!ownsAddress()) return;
  const url = new URL(window.location.href);
  if ((url.searchParams.get("folder") ?? "/") === folder) return;
  if (folder === "/") url.searchParams.delete("folder");
  else url.searchParams.set("folder", folder);
  window.history[mode === "push" ? "pushState" : "replaceState"]({ ...window.history.state, storageScope: scope }, "", url);
}
const pageButton = "rounded border border-border px-2.5 py-1 hover:bg-bg-input disabled:opacity-40";
const bulkBatchSize = 50;

async function responseError(response: Response): Promise<string> {
  const text = await response.text().catch(() => "");
  try {
    const { error } = JSON.parse(text);
    if (typeof error === "string" && error) return error;
  } catch { /* not JSON */ }
  return `${response.status}${text ? `: ${text.slice(0, 200)}` : ""}`;
}

function formatDate(s?: string): string {
  if (!s) return "-";
  // Storage sends UTC as "2026-12-24 13:27:43"; without a zone the browser
  // would read it as local time.
  const d = new Date(/^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d$/.test(s) ? s.replace(" ", "T") + "Z" : s);
  if (Number.isNaN(d.getTime())) return s;
  return d.toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
}

function formatFolderCount(n?: number): string {
  if (n == null) return "-";
  return `${n} file${n === 1 ? "" : "s"}`;
}

export default function StoragePanel(props: NativePanelProps) {
  return <StoragePanelContent key={`${props.projectId}:${props.installId}`} {...props} />;
}
function StoragePanelContent({ projectId, installId }: NativePanelProps) {
  const scope = `${projectId}:${installId}`;
  const [position, setPosition] = useState<Position>(() => ({ folder: folderFromAddress(scope), query: "", offset: 0, limit: 25, sort: "name_asc" }));
  const { folder, query, offset, limit, sort } = position;
  const [search, setSearch] = useState("");
  const [listing, setListing] = useState<{ key: string; page: BrowsePage }>();
  const [loadError, setLoadError] = useState<{ key: string; message: string }>();
  const [loading, setLoading] = useState(true);
  const loadGeneration = useRef(0);
  const loadAbort = useRef<AbortController | null>(null);
  const refreshTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const refreshPending = useRef(false);
  const scroll = useRef<HTMLDivElement>(null);
  const [newFolder, setNewFolder] = useState("");
  const [renameFolder, setRenameFolder] = useState<string | null>(null);
  const [renameName, setRenameName] = useState("");
  const [renameError, setRenameError] = useState("");
  const [renameBusy, setRenameBusy] = useState(false);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const setSelected = (f: FileRow | null) => setSelectedId(f ? String(f.id) : null);
  const [showTransfers, setShowTransfers] = useState(false);
  const [bulkMode, setBulkMode] = useState(false);
  const [checked, setChecked] = useState(() => new Map<string, string>());
  const [bulkAction, setBulkAction] = useState<BulkAction["action"] | null>(null);
  const [bulkPending, setBulkPending] = useState(false);
  const [bulkProcessed, setBulkProcessed] = useState(0);
  const [bulkFeedback, setBulkFeedback] = useState<{ summary: string; failures: { name: string; error: string }[] }>();
  const [message, setMessage] = useState<{ text: string; failed?: boolean }>();
  const [dialog, setDialog] = useState<{ kind: "share" | "public" | "edit"; file: FileRow }>();
  const [deleteFolder, setDeleteFolder] = useState<FolderRow>();
  const [sharedLink, setSharedLink] = useState<SharedLink>();
  const allCheckbox = useRef<HTMLInputElement>(null);

  const withParams = useCallback((extra: Record<string, string>) => {
    const u = new URLSearchParams({ project_id: projectId, install_id: String(installId), ...extra });
    return u.toString();
  }, [projectId, installId]);

  const api = useCallback(async <T,>(method: string, path: string, params?: Record<string, string>, body?: any, signal?: AbortSignal): Promise<T> => {
    const opts: RequestInit = { method, signal, credentials: "same-origin", headers: {} };
    if (body && !(body instanceof FormData)) {
      (opts.headers as Record<string, string>)["Content-Type"] = "application/json";
      opts.body = JSON.stringify(body);
    } else if (body) {
      opts.body = body;
    }
    const qs = withParams(params || {});
    const res = await fetch(`${API}${path}?${qs}`, opts);
    if (!res.ok) throw new Error(await responseError(res));
    return res.json();
  }, [withParams]);

  const listingScope = browseKey(position);
  const currentListingScope = useRef(listingScope); currentListingScope.current = listingScope;
  const page = listing?.key === listingScope ? listing.page : undefined;
  const folders = page?.folders ?? [];
  const files = page?.files ?? [];
  const showBulkChecks = bulkMode && files.length > 0;
  const pageChecked = files.filter((file) => checked.has(String(file.id))).length;
  const wholePageChecked = files.length > 0 && pageChecked === files.length;
  const selected = files.find(f => String(f.id) === selectedId) || null;
  const error = loadError?.key === listingScope ? loadError.message : "";
  const load: (background?: boolean) => Promise<void> = useCallback(async (background = false) => {
    if (currentListingScope.current !== listingScope) return;
    if (background && loadAbort.current) {
      refreshPending.current = true;
      return;
    }
    const generation = ++loadGeneration.current;
    loadAbort.current?.abort();
    const controller = new AbortController();
    loadAbort.current = controller;
    if (!background) {
      setLoading(true);
      setLoadError(undefined);
    }
    try {
      const result = await api<BrowseResponse>("GET", "/browse", {
        folder, limit: String(limit), offset: String(offset), sort, ...(query ? { q: query } : {}),
      }, undefined, controller.signal);
      if (generation !== loadGeneration.current || currentListingScope.current !== listingScope) return;
      const files = result.files.map(({ id_string, ...file }) => ({ ...file, id: id_string ?? String(file.id) }));
      setListing({ key: browseKey({ folder, query, offset: result.offset, limit, sort }), page: { ...result, files } });
      setLoadError(undefined);
      if (result.offset !== offset) setPosition({ folder, query, offset: result.offset, limit, sort });
    } catch (e) {
      if (generation === loadGeneration.current && !controller.signal.aborted) {
        setLoadError({ key: listingScope, message: (e as Error).message });
      }
    } finally {
      if (generation === loadGeneration.current) {
        loadAbort.current = null;
        setLoading(false);
        if (refreshPending.current) {
          refreshPending.current = false;
          void load(true);
        }
      }
    }
  }, [folder, query, offset, limit, sort, api, listingScope]);

  useEffect(() => {
    void load();
    if (scroll.current) scroll.current.scrollTop = 0;
    return () => {
      loadGeneration.current++;
      loadAbort.current?.abort();
      refreshPending.current = false;
      if (refreshTimer.current) clearTimeout(refreshTimer.current);
      refreshTimer.current = null;
    };
  }, [load]);

  useEffect(() => {
    const syncAddress = () => {
      const next = folderFromAddress(scope);
      writeAddress(scope, next, "replace");
      return next;
    };
    syncAddress();
    const onPop = () => openFolder(syncAddress());
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  useEffect(() => {
    const next = search.trim();
    const timer = setTimeout(() => setPosition((current) => current.query === next ? current : { ...current, query: next, offset: 0 }), next ? 300 : 0);
    return () => clearTimeout(timer);
  }, [search]);

  useEffect(() => {
    if (allCheckbox.current) allCheckbox.current.indeterminate = pageChecked > 0 && !wholePageChecked;
  }, [pageChecked, wholePageChecked, showBulkChecks]);

  function scheduleRefresh() {
    if (refreshTimer.current) return;
    refreshTimer.current = setTimeout(() => {
      refreshTimer.current = null;
      void load(true);
    }, 500);
  }
  const transfers = useTransfers(projectId, installId, scheduleRefresh);
  const pendingTransfers = transfers.jobs.filter((job) => job.status === "queued" || job.status === "active").length;
  const failedTransfers = transfers.jobs.filter((job) => job.status === "failed").length;

  useAppEvents("storage", projectId, ev => {
    if (ev.install_id && ev.install_id !== installId) return;
    if (bulkPending) return;
    if (pendingTransfers && ev.topic === "file.added") return;
    if (["file.added", "file.deleted", "file.updated"].includes(ev.topic)) {
      scheduleRefresh();
    }
  });

  function show(change: Partial<Position>) {
    setSelected(null);
    setPosition((current) => ({ ...current, offset: 0, ...change }));
  }

  function openFolder(next: string) {
    setBulkMode(false);
    setChecked(new Map());
    setBulkFeedback(undefined);
    setMessage(undefined);
    setSearch("");
    show({ folder: next, query: "" });
  }

  function goTo(next: string) {
    writeAddress(scope, next, "push");
    openFolder(next);
  }

  function sortBy(field: SortField) {
    const [current, direction] = sort.split("_");
    // Names start at A; for size and date the largest and newest come first.
    const first = field === "name" ? "asc" : "desc";
    show({ sort: `${field}_${current !== field ? first : direction === "asc" ? "desc" : "asc"}` });
  }

  const failed = (action: string, error: unknown) =>
    setMessage({ text: `${action} failed: ${(error as Error).message}`, failed: true });

  function toggleBulkMode() {
    if (bulkMode) setChecked(new Map());
    else setSelected(null);
    setBulkMode(!bulkMode);
  }

  function checkFiles(nextFiles: FileRow[], value: boolean) {
    setChecked((previous) => {
      const next = new Map(previous);
      for (const file of nextFiles) {
        const id = String(file.id);
        if (value) next.set(id, file.name);
        else next.delete(id);
      }
      return next;
    });
  }

  async function applyBulk(action: BulkAction) {
    if (bulkPending || !checked.size) return;
    const ids = Array.from(checked.keys());
    const changed = new Set<string>();
    const failures: { name: string; error: string }[] = [];
    setBulkPending(true);
    setBulkProcessed(0);
    setBulkFeedback(undefined);
    try {
      for (let start = 0; start < ids.length; start += bulkBatchSize) {
        const batch = ids.slice(start, start + bulkBatchSize);
        const response = await api<BulkFileResponse>("POST", "/files/bulk", undefined, { ...action, ids: batch });
        const results = new Map(response.results.map((result) => [result.id, result]));
        for (const id of batch) {
          const result = results.get(id);
          if (result && !result.error) changed.add(id);
          else failures.push({ name: checked.get(id)!, error: result?.error ?? "Storage did not confirm this file" });
        }
        setBulkProcessed(start + batch.length);
      }
    } catch (error) {
      const message = (error as Error).message;
      for (const id of ids.slice(changed.size + failures.length)) {
        failures.push({ name: checked.get(id)!, error: message });
      }
    } finally {
      setChecked((previous) => new Map(Array.from(previous).filter(([id]) => !changed.has(id))));
      setSelectedId((id) => id && changed.has(id) && action.action !== "visibility" ? null : id);
      const verb = action.action === "delete" ? "deleted" : action.action === "move" ? "moved" : `set to ${action.visibility}`;
      setBulkFeedback({
        summary: `${changed.size.toLocaleString()} ${changed.size === 1 ? "file" : "files"} ${verb}${failures.length ? ` · ${failures.length.toLocaleString()} could not be confirmed` : ""}`,
        failures,
      });
      setBulkAction(null);
      setBulkPending(false);
      void load();
    }
  }

  const handleMakeFolder = async () => {
    const name = newFolder.trim();
    if (!name) return;
    // S3-style: a folder exists when a file does. Drop a placeholder.
    const fd = new FormData();
    fd.append("file", new Blob([""], { type: "text/plain" }), ".placeholder");
    fd.append("folder", folder + name + "/");
    try {
      const response = await fetch(`${API}/files?${withParams({})}`, {
        method: "POST", credentials: "same-origin", body: fd,
      });
      if (!response.ok) throw new Error(await responseError(response));
      setNewFolder("");
      load();
    } catch (e) {
      failed("Create folder", e);
    }
  };

  const openRenameFolder = (child: string) => {
    setRenameFolder(child);
    setRenameName(child);
    setRenameError("");
  };

  const closeRenameFolder = () => {
    if (renameBusy) return;
    setRenameFolder(null);
    setRenameName("");
    setRenameError("");
  };

  const submitRenameFolder = async () => {
    if (!renameFolder) return;
    const nextName = renameName.trim();
    if (!nextName) {
      setRenameError("Folder name is required.");
      return;
    }
    if (nextName.includes("/") || nextName.includes("\\")) {
      setRenameError("Folder name cannot contain slashes.");
      return;
    }
    if (nextName === renameFolder) {
      closeRenameFolder();
      return;
    }
    const from = folder + renameFolder + "/";
    const to = folder + nextName + "/";
    setRenameBusy(true);
    setRenameError("");
    try {
      await api("PATCH", "/folders", undefined, { from, to });
      setRenameFolder(null);
      setRenameName("");
      load();
    } catch (e) {
      setRenameError((e as Error).message);
    } finally {
      setRenameBusy(false);
    }
  };

  // Share never changes visibility: public files have a permanent link, others
  // get one that expires.
  const createLink = async (f: FileRow) => {
    const { url } = await api<{ url: string }>("POST", `/files/${f.id}/url`, undefined, { ttl_seconds: 86400, delivery: "proxy" });
    setDialog(undefined);
    setSharedLink({ name: f.name, url, note: "Anyone with this link can open the file for the next 24 hours." });
  };
  const handleShare = (f: FileRow) => {
    if (f.visibility !== "public") return setDialog({ kind: "share", file: f });
    if (!f.url) return setMessage({ text: "Storage has no public address for this file. Set the public URL in Settings, Server.", failed: true });
    setSharedLink({ name: f.name, url: f.url, note: "Anyone with this link can open the file." });
  };

  // Setting a file to private, even when it already is, ends its shared links.
  const setVisibility = async (f: FileRow, visibility: "public" | "private") => {
    await api("PATCH", `/files/${f.id}`, undefined, { visibility });
    setDialog(undefined);
    setMessage({ text: visibility === "public" ? `${f.name} is public` : f.visibility === "private" ? `Shared links to ${f.name} no longer work` : `${f.name} is private and its links no longer work` });
    void load();
  };

  const handleDelete = async (f: FileRow) => {
    try {
      await api("DELETE", `/files/${f.id}`);
      if (selected?.id === f.id) setSelected(null);
      setMessage({ text: `${f.name} deleted` });
      void load();
    } catch (e) {
      failed("Delete", e);
    }
  };

  const handleDownload = (f: FileRow) => {
    window.open(`${API}/files/${f.id}/download/${encodeURIComponent(f.name)}?${withParams({})}`, "_blank");
  };

  const saveFile = async (f: FileRow, change: { name?: string; folder?: string }) => {
    const { file } = await api<{ file: { name: string; folder: string } }>("PATCH", `/files/${f.id}`, undefined, change);
    setDialog(undefined);
    setMessage({ text: file.folder === f.folder ? `Renamed to ${file.name}` : `${file.name} is now in ${file.folder}` });
    void load();
  };

  const removeFolder = async (target: FolderRow) => {
    await api("DELETE", "/folders", { path: target.path });
    setDeleteFolder(undefined);
    setMessage({ text: `Folder ${target.name} deleted` });
    void load();
  };

  const contentURL = (f: FileRow) => `${API}/files/${f.id}/content?${withParams({})}`;
  const thumbnailURL = (f: FileRow) => `${API}/files/${f.id}/thumbnail?${withParams({ rev: String(f.revision ?? 0) })}`;

  const breadcrumbParts = folder.split("/").filter(Boolean);

  return (
    <div className="storage-panel">
    <style>{storageStyles}</style>
    <div className="storage-browser flex min-h-0 min-w-0 flex-1 flex-col gap-3 p-3 sm:p-5"
      onDragOver={(event) => {
        if (event.dataTransfer.types.includes("Files")) {
          event.preventDefault();
          event.dataTransfer.dropEffect = "copy";
        }
      }}
      onDrop={(event) => {
        if (!event.dataTransfer.files.length) return;
        event.preventDefault();
        transfers.addDropped(event.dataTransfer, folder);
        setShowTransfers(true);
      }}>
      <div className="flex items-center justify-between gap-4 flex-wrap">
        <nav className="flex flex-wrap items-center gap-1 text-sm" aria-label="Current folder">
          <button
            type="button"
            className="text-accent hover:underline"
            onClick={() => goTo("/")}
          >Storage</button>
          {breadcrumbParts.map((part, i) => {
            const target = "/" + breadcrumbParts.slice(0, i + 1).join("/") + "/";
            const last = i === breadcrumbParts.length - 1;
            return (
              <span key={target} className="flex items-center gap-1">
                <span className="text-text-dim">/</span>
                {last ? (
                  <span className="text-text" aria-current="location">{part}</span>
                ) : (
                  <button
                    type="button"
                    className="text-accent hover:underline"
                    onClick={() => goTo(target)}
                  >{part}</button>
                )}
              </span>
            );
          })}
        </nav>
        <div className="flex flex-wrap items-center gap-2">
          <input
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            onKeyDown={(e) => { if (e.key === "Escape") setSearch(""); }}
            placeholder={folder === "/" ? "Search files" : "Search this folder"}
            aria-label="Search files"
            className="storage-search bg-bg-input border border-border rounded px-2 py-1 text-sm"
          />
          <input
            type="text"
            value={newFolder}
            onChange={(e) => setNewFolder(e.target.value)}
            onKeyDown={(e) => { if (e.key === "Enter") handleMakeFolder(); }}
            placeholder="new folder…"
            aria-label="New folder name"
            className="storage-new-folder bg-bg-input border border-border rounded px-2 py-1 text-sm w-36"
          />
          <button
            type="button"
            onClick={handleMakeFolder}
            disabled={!newFolder.trim()}
            className="px-2 py-1 text-sm border border-border rounded hover:bg-bg-input disabled:opacity-50"
          >+ Folder</button>
          {(bulkMode || (page?.total_files ?? 0) > 0) && (
            <button type="button" className={`${pageButton} text-sm ${bulkMode ? "border-accent text-accent" : ""}`}
              onClick={toggleBulkMode}>{bulkMode ? "Done selecting" : "Select files"}</button>
          )}
          <button
            type="button"
            onClick={() => setShowTransfers(true)}
            className="px-3 py-1 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg disabled:opacity-50"
          >Upload</button>
        </div>
      </div>

      {bulkMode && checked.size > 0 && (
        <div className="storage-bulk-toolbar rounded border border-border bg-bg-card px-3 py-2 text-xs" role="group" aria-label="Bulk file actions">
          <strong role="status">{checked.size.toLocaleString()} selected</strong>
          <button type="button" className={pageButton} onClick={() => setBulkAction("move")}>Move</button>
          <button type="button" className={pageButton} onClick={() => setBulkAction("visibility")}>Visibility</button>
          <button type="button" className={`${pageButton} text-red`} onClick={() => setBulkAction("delete")}>Delete selected</button>
          <button type="button" className={pageButton} onClick={() => setChecked(new Map())}>Clear selection</button>
        </div>
      )}
      {bulkFeedback && (
        <div className="storage-bulk-feedback text-xs" role="status">
          <div className="storage-bulk-toolbar">
            <span>{bulkFeedback.summary}</span>
            <button type="button" className={pageButton} onClick={() => setBulkFeedback(undefined)}>Dismiss</button>
          </div>
          {bulkFeedback.failures.length > 0 && (
            <details>
              <summary>Show failed files</summary>
              <ul>{bulkFeedback.failures.map((entry, index) => <li key={index}>{entry.name} · {entry.error}</li>)}</ul>
            </details>
          )}
        </div>
      )}
      {message && (
        <div className={`storage-bulk-toolbar text-xs ${message.failed ? "text-red" : ""}`} role={message.failed ? "alert" : "status"}>
          <span className="min-w-0 break-words">{message.text}</span>
          <button type="button" className={pageButton} onClick={() => setMessage(undefined)}>Dismiss</button>
        </div>
      )}
      {error && <div role="alert" className="flex flex-wrap items-center gap-2 text-sm text-red">
        <span>Couldn’t load this folder. {error}</span>
        <button type="button" className={pageButton} onClick={() => void load()}>Retry</button>
      </div>}
      <div ref={scroll} aria-busy={loading} className="storage-scroll min-h-0 flex-1 overflow-auto rounded border border-border">
        {!page || page.total === 0 ? (
          <div className="py-12 px-6 text-center text-text-muted text-sm">
            {page ? query ? `No files match “${query}”.` : "Empty folder. Drop files or folders here." : error ? "" : "Loading…"}
          </div>
        ) : (
          <table className="storage-table w-full table-fixed text-sm">
            <thead className="bg-bg-card text-xs text-text-dim">
              <tr>
                {showBulkChecks && <th scope="col" className="storage-check-cell">
                  <input ref={allCheckbox} type="checkbox" aria-label="Select all files on this page"
                    checked={wholePageChecked} disabled={bulkPending}
                    onChange={(event) => checkFiles(files, event.currentTarget.checked)} />
                </th>}
                <SortHeader field="name" label="Name" sort={sort} onSort={sortBy} />
                <SortHeader field="size" label="Size" sort={sort} onSort={sortBy} className="storage-size" />
                <SortHeader field="modified" label="Modified" sort={sort} onSort={sortBy} className="storage-date" />
                <th scope="col" className="storage-visibility px-3 py-2 text-left font-medium">Visibility</th>
                <th scope="col" className="storage-actions px-3 py-2 text-right font-medium">Actions</th>
              </tr>
            </thead>
            <tbody>
              {folders.map((f) => (
                <tr key={`folder-${f.path}`} className="border-t border-border hover:bg-bg-input/30">
                  {showBulkChecks && <td className="storage-check-cell" />}
                  <td className="px-3 py-1.5">
                    <button
                      type="button"
                      onClick={() => goTo(f.path)}
                      className="flex w-full items-center gap-2 text-left text-accent hover:underline"
                    >
                      <FileTile kind="folder" />
                      <span className="truncate" title={f.name}>{f.name}</span>
                    </button>
                  </td>
                  <td className="storage-size px-3 py-1.5 text-text-dim">{formatFolderCount(f.file_count)}</td>
                  <td className="storage-date px-3 py-1.5 text-text-dim">{formatDate(f.updated_at || f.created_at)}</td>
                  <td className="storage-visibility px-3 py-1.5" />
                  <td className="storage-actions px-3 py-1.5"><div>
                    <IconButton label={`Rename ${f.name}`} onClick={() => openRenameFolder(f.name)}><Pencil size={15} /></IconButton>
                    <IconButton label={`Delete ${f.name}`} onClick={() => setDeleteFolder(f)}><Trash2 size={15} /></IconButton>
                  </div></td>
                </tr>
              ))}
              {files.map((f) => {
                const isSel = selected?.id === f.id;
                const isChecked = checked.has(String(f.id));
                const activate = () => bulkMode ? checkFiles([f], !isChecked) : setSelected(f);
                return (
                  <tr
                    key={f.id}
                    onClick={activate}
                    className={`cursor-pointer border-t border-border ${isSel || isChecked ? "bg-accent/10" : "hover:bg-bg-input/30"}`}
                  >
                    {showBulkChecks && <td className="storage-check-cell" onClick={(event) => event.stopPropagation()}>
                      <input type="checkbox" aria-label={`Select ${f.name}`} checked={isChecked} disabled={bulkPending}
                        onChange={(event) => checkFiles([f], event.currentTarget.checked)} />
                    </td>}
                    <td className="px-3 py-1.5">
                      <button type="button" aria-pressed={bulkMode ? isChecked : isSel} onClick={(event) => { event.stopPropagation(); activate(); }}
                        className="flex w-full items-center gap-2 text-left text-text">
                        <FileTile key={`${f.id}:${f.revision}`} kind={fileTileKind(f)} src={f.has_thumbnail ? thumbnailURL(f) : undefined} />
                        <span className="min-w-0 flex-1">
                          <span className="block truncate" title={f.name}>{f.name}</span>
                          {query && <span className="block truncate text-xs text-text-dim" title={f.folder}>{f.folder}</span>}
                        </span>
                      </button>
                    </td>
                    <td className="storage-size px-3 py-1.5 text-text-muted">{formatSize(f.size_bytes)}</td>
                    <td className="storage-date px-3 py-1.5 text-text-muted">{formatDate(f.updated_at || f.created_at)}</td>
                    <td className="storage-visibility px-3 py-1.5">
                      <VisibilityBadge value={f.visibility} />
                    </td>
                    <td className="storage-actions px-3 py-1.5"><div>
                      <IconButton label={`Rename or move ${f.name}`} onClick={() => setDialog({ kind: "edit", file: f })}><Pencil size={15} /></IconButton>
                      <IconButton label={`Download ${f.name}`} onClick={() => handleDownload(f)}><Download size={15} /></IconButton>
                    </div></td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>

      <footer className="flex shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-2 text-xs">
        <FolderPagination page={page} limit={limit} loading={loading}
          onPage={(next) => show({ offset: (next - 1) * limit })}
          onLimit={(next) => show({ limit: next })} />
        {transfers.jobs.length > 0 && (
          <button type="button" className={pageButton} onClick={() => setShowTransfers(true)}>
            Transfers{pendingTransfers ? ` · ${pendingTransfers} pending` : ""}{failedTransfers ? ` · ${failedTransfers} failed` : ""}
          </button>
        )}
      </footer>
    </div>
    {selected && (
      <FileDetail
        file={selected}
        contentURL={contentURL(selected)}
        onClose={() => setSelected(null)}
        onDownload={() => handleDownload(selected)}
        onShare={() => handleShare(selected)}
        onEdit={() => setDialog({ kind: "edit", file: selected })}
        onOpenFolder={query ? () => goTo(selected.folder) : undefined}
        onMakePublic={() => setDialog({ kind: "public", file: selected })}
        onMakePrivate={() => void setVisibility(selected, "private").catch((e) => failed("Make private", e))}
        onDelete={() => handleDelete(selected)}
      />
    )}
    {renameFolder && (
      <RenameFolderModal
        currentName={renameFolder}
        value={renameName}
        error={renameError}
        busy={renameBusy}
        onChange={setRenameName}
        onCancel={closeRenameFolder}
        onSubmit={submitRenameFolder}
      />
    )}
    {showTransfers && <TransfersDialog queue={transfers} folder={folder} onClose={() => setShowTransfers(false)} />}
    {dialog?.kind === "edit" && <EditFileDialog name={dialog.file.name} folder={dialog.file.folder}
      onClose={() => setDialog(undefined)} onSave={(change) => saveFile(dialog.file, change)} />}
    {dialog?.kind === "share" && <ShareFileDialog name={dialog.file.name} onClose={() => setDialog(undefined)}
      onCreate={() => createLink(dialog.file)}
      onRevoke={dialog.file.visibility === "private" ? () => setVisibility(dialog.file, "private") : undefined} />}
    {dialog?.kind === "public" && <ConfirmDialog title="Make public" confirm="Make public" onClose={() => setDialog(undefined)}
      onConfirm={() => setVisibility(dialog.file, "public")}>
      Anyone with the link will be able to open {dialog.file.name}, with no end date, until you make it private again.
    </ConfirmDialog>}
    {deleteFolder && <DeleteFolderDialog name={deleteFolder.name} count={deleteFolder.file_count ?? 0}
      onClose={() => setDeleteFolder(undefined)} onDelete={() => removeFolder(deleteFolder)} />}
    {sharedLink && <ShareLinkDialog link={sharedLink} onClose={() => setSharedLink(undefined)} />}
    {bulkAction && <BulkFileDialog action={bulkAction} count={checked.size} pending={bulkPending} processed={bulkProcessed}
      onCancel={() => setBulkAction(null)} onApply={(action) => void applyBulk(action)} />}
    </div>
  );
}

function SortHeader({ field, label, sort, onSort, className = "" }: {
  field: SortField;
  label: string;
  sort: Sort;
  onSort: (field: SortField) => void;
  className?: string;
}) {
  const [current, direction] = sort.split("_");
  const active = current === field;
  return (
    <th scope="col" aria-sort={active ? direction === "asc" ? "ascending" : "descending" : undefined}
      className={`${className} px-3 py-2 text-left font-medium`}>
      <button type="button" className="hover:text-text" onClick={() => onSort(field)}>
        {label}{active && <span aria-hidden="true"> {direction === "asc" ? "↑" : "↓"}</span>}
      </button>
    </th>
  );
}

function IconButton({ label, onClick, children }: { label: string; onClick: () => void; children: ReactNode }) {
  return (
    <button type="button" aria-label={label} title={label} className="storage-icon-button text-text-muted hover:bg-bg-input hover:text-text"
      onClick={(event) => { event.stopPropagation(); onClick(); }}>{children}</button>
  );
}

function FolderPagination({ page, limit, loading, onPage, onLimit }: {
  page?: BrowsePage;
  limit: number;
  loading: boolean;
  onPage: (page: number) => void;
  onLimit: (limit: number) => void;
}) {
  const nav = useRef<HTMLElement>(null);
  const focusPage = useRef(false);
  const total = page?.total ?? 0;
  const current = page ? Math.floor(page.offset / limit) + 1 : 1;
  const pages = Math.ceil(total / limit);
  const shown = pages <= 7
    ? Array.from({ length: pages }, (_, i) => i + 1)
    : Array.from(new Set([1, Math.max(2, current - 1), Math.max(2, current), Math.min(pages - 1, current + 1), pages])).sort((a, b) => a - b);
  const start = page && total ? page.offset + 1 : 0;
  const end = page ? page.offset + page.files.length + page.folders.length : 0;

  useEffect(() => {
    if (!loading && page && focusPage.current) {
      focusPage.current = false;
      nav.current?.querySelector<HTMLButtonElement>('[aria-current="page"]')?.focus();
    }
  }, [loading, page]);

  function go(next: number) {
    if (current === next) return;
    focusPage.current = true;
    onPage(next);
  }

  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-2">
      <span className="text-text-muted" role="status">
        {page && (total === 0 ? "0 files" : `${start}–${end} of ${total.toLocaleString()} ${page.total_folders ? "items" : "files"}`)}
      </span>
      {pages > 1 && <nav ref={nav} className="flex flex-wrap items-center gap-1" aria-label="Folder pages">
        <button type="button" className={pageButton} disabled={loading || current <= 1} onClick={() => go(current - 1)}>Previous</button>
        {shown.map((number, i) => (
          <span key={number} className="inline-flex items-center gap-1">
            {i > 0 && number - shown[i - 1] > 1 && <span aria-hidden="true">…</span>}
            <button type="button" aria-label={`Page ${number}`} aria-current={number === current ? "page" : undefined}
              disabled={loading && number !== current}
              className={`${pageButton} ${number === current ? "border-accent text-accent" : ""}`}
              onClick={() => { if (!loading) go(number); }}>{number}</button>
          </span>
        ))}
        <button type="button" className={pageButton} disabled={loading || current >= pages} onClick={() => go(current + 1)}>Next</button>
      </nav>}
      <label className="flex items-center gap-1.5 whitespace-nowrap text-text-muted">
        Rows per page
        <select value={limit} onChange={(event) => onLimit(Number(event.currentTarget.value))}
          className="rounded border border-border bg-bg-input px-1.5 py-1 text-text">
          {[25, 50, 100].map((size) => <option key={size} value={size}>{size}</option>)}
        </select>
      </label>
    </div>
  );
}

const tileIcons = { folder: Folder, image: FileImage, video: FileVideo, audio: FileAudio, file: File };
type TileKind = keyof typeof tileIcons;

function fileTileKind(file: FileRow): TileKind {
  const type = file.content_type || "";
  if (type.startsWith("image/") || /\.(jpe?g|png|gif|webp)$/i.test(file.name)) return "image";
  if (type.startsWith("video/") || /\.(mp4|m4v|mov|webm|3gp)$/i.test(file.name)) return "video";
  if (type.startsWith("audio/")) return "audio";
  return "file";
}

function FileTile({ kind, src }: { kind: TileKind; src?: string }) {
  const [failed, setFailed] = useState(false);
  const Icon = tileIcons[kind];
  return (
    <span aria-hidden="true" className="storage-tile rounded bg-bg-input text-text-muted">
      {src && !failed
        ? <img src={src} alt="" width={32} height={32} loading="lazy" decoding="async" draggable={false}
            className="h-full w-full object-contain" onError={() => setFailed(true)} />
        : <Icon size={16} />}
    </span>
  );
}

function RenameFolderModal({
  currentName, value, error, busy, onChange, onCancel, onSubmit,
}: {
  currentName: string;
  value: string;
  error: string;
  busy: boolean;
  onChange: (value: string) => void;
  onCancel: () => void;
  onSubmit: () => void;
}) {
  const trimmed = value.trim();
  const canSubmit = trimmed.length > 0 && trimmed !== currentName && !busy;

  useEffect(() => {
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") onCancel();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onCancel]);

  return (
    <div
      className="fixed inset-0 z-40 flex items-center justify-center bg-black/50 px-4"
      role="presentation"
      onMouseDown={onCancel}
    >
      <form
        className="w-full max-w-md rounded border border-border bg-bg-card shadow-xl"
        role="dialog"
        aria-modal="true"
        aria-labelledby="rename-folder-title"
        onMouseDown={(ev) => ev.stopPropagation()}
        onSubmit={(ev) => {
          ev.preventDefault();
          if (canSubmit) onSubmit();
        }}
      >
        <header className="px-4 py-3 border-b border-border">
          <h2 id="rename-folder-title" className="text-sm font-medium text-text">Rename folder</h2>
          <p className="mt-1 text-xs text-text-dim truncate" title={currentName}>
            Current name: {currentName}
          </p>
        </header>

        <div className="p-4 flex flex-col gap-2">
          <label className="text-xs text-text-muted" htmlFor="rename-folder-name">Folder name</label>
          <input
            id="rename-folder-name"
            autoFocus
            className="w-full rounded border border-border bg-bg-input px-3 py-2 text-sm text-text outline-none focus:border-accent"
            value={value}
            onChange={(ev) => onChange(ev.target.value)}
            disabled={busy}
            aria-invalid={error ? "true" : "false"}
          />
          {error && (
            <div className="text-xs text-red" role="alert">
              Rename failed: {error}
            </div>
          )}
        </div>

        <footer className="px-4 py-3 border-t border-border flex items-center justify-end gap-2">
          <button
            type="button"
            onClick={onCancel}
            disabled={busy}
            className="text-xs px-3 py-1.5 border border-border rounded hover:bg-bg-input disabled:opacity-50"
          >Cancel</button>
          <button
            type="submit"
            disabled={!canSubmit}
            className="text-xs px-3 py-1.5 rounded bg-accent text-bg disabled:opacity-50"
          >{busy ? "Renaming..." : "Rename"}</button>
        </footer>
      </form>
    </div>
  );
}

function FileDetail({
  file, contentURL, onClose, onEdit, onOpenFolder, onDownload, onShare, onMakePublic, onMakePrivate, onDelete,
}: {
  file: FileRow;
  contentURL: string;
  onClose: () => void;
  onEdit: () => void;
  onOpenFolder?: () => void;
  onDownload: () => void;
  onShare: () => void;
  onMakePublic: () => void;
  onMakePrivate: () => void;
  onDelete: () => void;
}) {
  const [confirmDelete, setConfirmDelete] = useState(false);
  // Reset the inline delete confirm when the user navigates to a
  // different file — otherwise the red bar carries over and the
  // operator could accidentally confirm a delete on a file they
  // didn't intend to act on.
  useEffect(() => { setConfirmDelete(false); }, [file.id]);

  return (
    <aside aria-label="File details" className="storage-details flex min-h-0 min-w-0 flex-col border-l border-border bg-bg-card">
      <header className="flex items-center gap-2 px-4 py-3 border-b border-border">
        <span className="text-text font-medium truncate flex-1" title={file.name}>{file.name}</span>
        <button
          type="button"
          onClick={onClose}
          className="text-text-muted hover:text-text text-lg leading-none px-1"
          aria-label="Close"
        >×</button>
      </header>

      <div className="flex-1 overflow-auto">
        <FilePreview file={file} contentURL={contentURL} />
        <dl className="px-4 py-3 text-xs flex flex-col gap-2">
          <MetaRow label="Size" value={formatSize(file.size_bytes)} />
          <MetaRow label="Type" value={file.content_type || "—"} />
          <MetaRow label="Folder" value={file.folder} />
          {onOpenFolder && <button type="button" onClick={onOpenFolder} className="self-start text-accent hover:underline">Open folder</button>}
          <div className="flex items-center gap-2">
            <span className="text-text-dim w-20 flex-shrink-0">Visibility</span>
            <VisibilityBadge value={file.visibility} />
          </div>
          <MetaRow label="Created" value={formatDate(file.created_at)} />
          <MetaRow label="SHA-256" value={file.sha256 || "—"} mono />
          <MetaRow label="ID" value={file.id} mono />
          {/* Public link surfacing — when visibility=public the
              file's URL works anonymously, so operators can copy it
              straight from the detail pane without going through
              Share. */}
          {file.visibility === "public" && file.url && (
            <div className="flex flex-col gap-1 mt-2 pt-2 border-t border-border">
              <span className="text-text-dim">Public link</span>
              <code
                className="text-[10px] text-accent break-all bg-bg-input/50 rounded px-2 py-1"
                title="Anyone with this URL can fetch the file."
              >{file.url}</code>
            </div>
          )}
        </dl>
      </div>

      <div className="px-3 py-2 border-t border-border flex items-center gap-2 text-xs">
        <span className="text-text-dim">Visibility:</span>
        {file.visibility !== "public" && (
          <button
            type="button"
            onClick={onMakePublic}
            className="px-2 py-1 border border-border rounded hover:bg-bg-input text-green"
          >Make public</button>
        )}
        {file.visibility !== "private" && (
          <button
            type="button"
            onClick={onMakePrivate}
            className="px-2 py-1 border border-border rounded hover:bg-bg-input"
          >Make private</button>
        )}
        <button
          type="button"
          onClick={onEdit}
          className="ml-auto px-2 py-1 border border-border rounded hover:bg-bg-input"
        >Rename or move</button>
      </div>

      <footer className="border-t border-border p-3">
        {confirmDelete ? (
          <div className="bg-red/10 border border-red/40 rounded p-2 flex items-center gap-2">
            <span className="text-xs text-red flex-1">Delete this file?</span>
            <button
              type="button"
              onClick={() => { setConfirmDelete(false); onDelete(); }}
              className="text-xs text-red font-medium hover:underline"
            >confirm</button>
            <button
              type="button"
              onClick={() => setConfirmDelete(false)}
              className="text-xs text-text-muted hover:text-text"
            >cancel</button>
          </div>
        ) : (
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={onDownload}
              className="flex-1 text-xs px-2 py-1 border border-border rounded hover:bg-bg-input"
            >Download</button>
            <button
              type="button"
              onClick={onShare}
              className="flex-1 text-xs px-2 py-1 border border-border rounded hover:bg-bg-input"
              title={
                file.visibility === "public"
                  ? "Copy the permanent public URL."
                  : file.visibility === "signed"
                  ? "Copy a fresh time-limited signed URL (24h)."
                  : "Generate a time-limited signed URL anyone with the link can use."
              }
            >{
              file.visibility === "public"
                ? "Copy link"
                : file.visibility === "signed"
                ? "Copy link"
                : "Share"
            }</button>
            <button
              type="button"
              onClick={() => setConfirmDelete(true)}
              className="text-xs px-2 py-1 text-red border border-red/40 rounded hover:bg-red/10"
              aria-label="Delete"
            >Delete</button>
          </div>
        )}
      </footer>
    </aside>
  );
}

function MetaRow({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="flex gap-2">
      <span className="text-text-dim w-20 flex-shrink-0">{label}</span>
      <span
        className={`flex-1 min-w-0 break-all ${mono ? "text-text-muted font-mono text-[10px]" : "text-text truncate"}`}
        title={value}
      >{value}</span>
    </div>
  );
}

function FilePreview({ file, contentURL }: { file: FileRow; contentURL: string }) {
  const ct = (file.content_type || "").toLowerCase();
  const TEXT_LIMIT = 256 * 1024;
  // Some uploads land with no content_type (browser couldn't sniff,
  // or the upload predates the platform's defaulting). Fall back to
  // the filename extension so video.mp4 / audio.mp3 still play.
  const ext = file.name.toLowerCase().split(".").pop() || "";
  const isVideo = ct.startsWith("video/") || ["mp4", "webm", "mov", "m4v", "ogv"].includes(ext);
  const isAudio = ct.startsWith("audio/") || ["mp3", "wav", "ogg", "m4a", "flac", "aac"].includes(ext);

  if (ct.startsWith("image/")) {
    return (
      <div className="bg-bg-input border-b border-border flex items-center justify-center" style={{ minHeight: "12rem", maxHeight: "20rem" }}>
        <img src={contentURL} alt={file.name} className="max-w-full" style={{ maxHeight: "20rem", objectFit: "contain" }} />
      </div>
    );
  }
  if (isVideo) {
    return (
      <div className="bg-black border-b border-border flex items-center justify-center" style={{ maxHeight: "24rem" }}>
        <video
          src={contentURL}
          controls
          preload="metadata"
          className="max-w-full"
          style={{ maxHeight: "24rem" }}
        >
          Your browser does not support inline video playback.
        </video>
      </div>
    );
  }
  if (isAudio) {
    return (
      <div className="bg-bg-input border-b border-border p-4">
        <audio src={contentURL} controls preload="metadata" className="w-full">
          Your browser does not support inline audio playback.
        </audio>
      </div>
    );
  }
  if (ct === "application/pdf") {
    return (
      <iframe
        src={contentURL}
        title={file.name}
        className="w-full border-b border-border bg-bg-input"
        style={{ height: "20rem" }}
      />
    );
  }
  const isText =
    ct.startsWith("text/") ||
    ct === "application/json" ||
    ct === "application/javascript" ||
    ct === "application/xml" ||
    ct === "application/x-yaml";
  if (isText && file.size_bytes <= TEXT_LIMIT) {
    return <TextPreview contentURL={contentURL} />;
  }

  // Generic placeholder — content type unknown or binary too large.
  return (
    <div className="bg-bg-input border-b border-border flex flex-col items-center justify-center text-text-dim text-xs" style={{ height: "8rem" }}>
      <File size={28} className="mb-2" aria-hidden />
      <div>No preview available</div>
    </div>
  );
}

// Defensive renderer for the visibility column. Older rows can land
// with empty visibility from the pre-fix chunked-upload path; treat
// those as "private" (which the column's default would have been
// without the explicit override) and label them so an operator can
// tell at a glance that they're falling back rather than inheriting
// a value.
function VisibilityBadge({ value }: { value: string | undefined | null }) {
  const v = value || "private";
  const cls =
    v === "public" ? "bg-green/15 text-green" :
    v === "signed" ? "bg-accent/15 text-accent" :
    "bg-border text-text-muted";
  return <span className={`text-[10px] px-1.5 py-0.5 rounded ${cls}`}>{v}</span>;
}

// One row in the upload-progress strip. Renders filename, a
// percentage bar, and human bytes/total. Errors swap the bar for a
// red error message + dismiss button.
function TextPreview({ contentURL }: { contentURL: string }) {
  const [text, setText] = useState<string | null>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    let alive = true;
    const controller = new AbortController(); setText(null); setErr("");
    fetch(contentURL, { credentials: "same-origin", signal: controller.signal })
      .then((r) => r.ok ? r.text() : Promise.reject(new Error(`${r.status}`)))
      .then((t) => { if (alive) setText(t); })
      .catch((e) => { if (alive) setErr(e.message); });
    return () => { alive = false; controller.abort(); };
  }, [contentURL]);
  if (err) {
    return <div className="bg-bg-input border-b border-border p-3 text-xs text-red">Preview failed: {err}</div>;
  }
  if (text === null) {
    return <div className="bg-bg-input border-b border-border p-3 text-xs text-text-muted">Loading preview…</div>;
  }
  return (
    <pre className="bg-bg-input border-b border-border p-3 text-[11px] text-text font-mono whitespace-pre-wrap break-all overflow-auto" style={{ maxHeight: "20rem" }}>
      {text}
    </pre>
  );
}
