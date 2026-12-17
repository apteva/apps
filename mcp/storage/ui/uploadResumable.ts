// Resumable parallel-chunk uploader for the storage app's /uploads
// HTTP routes. Mirrors the S3 multipart-upload pattern omnikit uses:
// each part is an independent PUT, parts run concurrently up to a
// configurable parallelism, complete() concatenates server-side.
//
// Behavior:
//   - File <= simpleUploadCap → single multipart POST /files
//     (less overhead, no parallel benefit anyway).
//   - Larger → init / parallel-PUT-parts / complete.
//   - On per-part error, retry that part with exponential backoff
//     (max 5). Other parts continue uninflueced — that's the
//     point of parts vs offset.
//
// Start transferring immediately. S3 parts go directly to the bucket; disk
// parts use the app endpoint. If direct transfer fails, stream S3 parts through
// the same-origin app endpoint. Never read the whole file before uploading.

const STORAGE_API = "/api/apps/storage";
export const simpleUploadCap = 25 * 1024 * 1024;
const defaultPartSize = 5 * 1024 * 1024;
const defaultParallel = 4;
const maxRetriesPerPart = 5;

export interface UploadedFile {
  id: number;
  name: string;
  folder: string;
  storage_key: string;
  content_type: string;
  size_bytes: number;
  sha256: string;
  visibility: string;
}

export interface UploadResumableOptions {
  folder?: string;
  tags?: string[];
  visibility?: "private" | "signed" | "public";
  /** Pre-computed SHA-256 hex string. If supplied AND the server
   *  already holds matching bytes, the upload is skipped entirely. */
  sha256?: string;
  /** Fired with cumulative bytes observed in flight or confirmed. */
  onProgress?: (bytesUploaded: number, total: number) => void;
  onPhase?: (phase: "checking" | "uploading" | "finalizing") => void;
  /** Override the parallelism. Default 4. */
  parallel?: number;
  signal?: AbortSignal;
  /** Notified once the server has issued an upload_id, so the UI can
   *  surface a Cancel button + later trigger DELETE /uploads/<id> if
   *  the user tears the row down out-of-band. */
  onUploadIdAssigned?: (id: string) => void;
  /** Project + install IDs threaded onto every URL the uploader
   *  builds (POST /files, POST /uploads init, PUT parts, complete,
   *  DELETE). Required for global installs: the storage sidecar
   *  reads project_id from query when APTEVA_PROJECT_ID is empty,
   *  and refuses with 400 if neither is present. Before v0.10.1
   *  this was missing — every other panel fetch went through api()
   *  / withParams() which appended these automatically, but the
   *  upload path bypassed the wrapper. Latent bug, only surfaced
   *  once anyone moved storage to global scope. */
  projectId?: string;
  installId?: number;
}

/** Build "?project_id=…&install_id=…" if either is set. Empty when
 *  both are absent (matches pre-global-install behaviour for
 *  project-scoped sidecars whose APTEVA_PROJECT_ID env supplies
 *  the value). The same URL serves project + global installs —
 *  storage's resolver prefers the env, falls back to the query. */
function scopeQS(opts: UploadResumableOptions): string {
  const parts: string[] = [];
  if (opts.projectId) parts.push(`project_id=${encodeURIComponent(opts.projectId)}`);
  if (opts.installId != null) parts.push(`install_id=${opts.installId}`);
  return parts.length === 0 ? "" : "?" + parts.join("&");
}

export async function uploadResumable(
  file: File,
  opts: UploadResumableOptions = {},
): Promise<UploadedFile> {
  if (file.size <= simpleUploadCap && !opts.sha256) {
    return uploadSimple(file, opts);
  }
  return uploadChunked(file, opts);
}

// ─── single-shot path ─────────────────────────────────────────────

async function uploadSimple(
  file: File,
  opts: UploadResumableOptions,
): Promise<UploadedFile> {
  opts.onPhase?.("uploading");
  const fd = new FormData();
  // A file from a chosen folder would otherwise send its relative path as name.
  fd.append("file", file, file.name);
  fd.append("folder", opts.folder ?? "/");
  if (opts.visibility) fd.append("visibility", opts.visibility);
  if (opts.tags?.length) fd.append("tags", JSON.stringify(opts.tags));

  const res = await requestWithProgress(
    "POST",
    `${STORAGE_API}/files${scopeQS(opts)}`,
    {},
    fd,
    true,
    opts.signal,
    (loaded, total) => {
      // XHR reports the encoded multipart body, which includes boundaries and
      // form fields. Convert that transport progress back to logical file bytes
      // so every upload path shows a consistent file-sized progress bar.
      const bytes = total > 0
        ? Math.round(file.size * Math.min(1, loaded / total))
        : Math.min(file.size, loaded);
      opts.onProgress?.(bytes, file.size);
    },
  );
  if (res.status < 200 || res.status >= 300) {
    throw new Error(`upload failed (HTTP ${res.status}): ${res.body}`);
  }
  const data = JSON.parse(res.body) as Record<string, unknown>;
  opts.onProgress?.(file.size, file.size);
  return (typeof data?.id === "number" ? data : (data?.file as Record<string, unknown>)) as unknown as UploadedFile;
}

// ─── parts-based parallel path ────────────────────────────────────

interface InitResponse {
  upload_id?: string;
  part_size?: number;
  max_parallel?: number;
  max_parts?: number;
  expires_at?: string;
  mode?: "s3_multipart" | "s3_relay";
  relay_supported?: boolean;
  // Pre-dedup short-circuit shape:
  file?: UploadedFile;
  was_existing?: boolean;
}

// Only reuse sessions for the same immutable File object. Name/size/mtime
// alone cannot prove identical bytes after a reload or another file selection.
const fileSessions = new WeakMap<File, Map<string, InitResponse>>();

async function uploadChunked(
  file: File,
  opts: UploadResumableOptions,
): Promise<UploadedFile> {
  opts.onPhase?.("checking");
  const limitsResponse = await fetch(`${STORAGE_API}/uploads${scopeQS(opts)}`, { credentials: "same-origin", signal: opts.signal });
  // Older installed backends do not expose the read-only limits endpoint.
  if (limitsResponse.status !== 405) {
    if (!limitsResponse.ok) throw new Error(`Cannot check upload limits (HTTP ${limitsResponse.status}): ${await limitsResponse.text()}`);
    const limits = await limitsResponse.json();
    if (file.size > limits.max_file_bytes) throw new Error(`File exceeds Storage's file limit (${Math.floor(limits.max_file_bytes / 1048576)} MiB). Adjust max_upload_size_mb in Storage settings.`);
    if (file.size > limits.max_pending_bytes) throw new Error(`File exceeds Storage's pending-upload allowance (${Math.floor(limits.max_pending_bytes / 1048576)} MiB). Adjust max_pending_upload_mb in Storage settings.`);
  }
  const sha256 = opts.sha256;
  const resumeKey = JSON.stringify([opts.projectId, opts.installId, opts.folder || "/", opts.visibility, opts.tags, sha256]);
  let sessions = fileSessions.get(file);
  if (!sessions) { sessions = new Map(); fileSessions.set(file, sessions); }
  let init: InitResponse | undefined;
  let confirmed: { n: number; size: number }[] = [];
  const saved = sessions.get(resumeKey);
  if (saved?.upload_id) {
    const response = await fetch(`${STORAGE_API}/uploads/${saved.upload_id}${scopeQS(opts)}`, { credentials: "same-origin", signal: opts.signal });
    if (response.ok) {
      const status = await response.json();
      if (status.declared_size === file.size) { init = saved; confirmed = status.parts || []; }
    } else if (response.status !== 404 && response.status !== 403) {
      throw new Error(`Resume failed: ${response.status}`);
    }
  }
  if (!init) {
  init = (await jsonFetch<InitResponse>("POST", `${STORAGE_API}/uploads${scopeQS(opts)}`, {
    body: {
      filename: file.name,
      size: file.size,
      content_type: file.type || "application/octet-stream",
      folder: opts.folder ?? "/",
      tags: opts.tags,
      visibility: opts.visibility,
      sha256,
      direct: !sha256,
    },
    signal: opts.signal,
  })).body;

    sessions.set(resumeKey, init);
  }

  if (init.was_existing && init.file) {
    opts.onProgress?.(file.size, file.size);
    sessions.delete(resumeKey);
    return init.file;
  }
  if (!init.upload_id) {
    throw new Error("init returned no upload_id");
  }
  const id = init.upload_id;
  // Side-channel for the panel: tell the caller the upload-id as
  // soon as we have one, so a Cancel button can call DELETE even
  // if the AbortController is later misplaced. Best-effort.
  opts.onUploadIdAssigned?.(id);
  const partSize = init.part_size ?? defaultPartSize;
  if (!Number.isInteger(partSize) || partSize <= 0) throw new Error("Invalid upload part size");
  const parallel = Math.min(8, Math.max(1, opts.parallel ?? init.max_parallel ?? defaultParallel));

  // Build the parts queue (1-indexed, S3-style). Each entry is
  // {n, start, end} so workers can slice without recomputing.
  const totalParts = Math.ceil(file.size / partSize);
  if (init.max_parts && totalParts > init.max_parts) {
    throw new Error(
      `file too large: needs ${totalParts} parts but server caps at ${init.max_parts}`,
    );
  }
  type Part = { n: number; start: number; end: number };
  const queue: Part[] = [];
  const confirmedSizes = new Map(confirmed.map(p => [p.n, p.size]));
  for (let n = 1; n <= totalParts; n++) {
    const start = (n - 1) * partSize;
    const end = Math.min(start + partSize, file.size);
    if (confirmedSizes.get(n) !== end - start) queue.push({ n, start, end });
  }

  // Track confirmed and currently transmitting bytes separately. Browser fetch
  // does not expose upload progress, so part PUTs use XMLHttpRequest below.
  // This lets the panel move continuously while all workers are active instead
  // of sitting at zero until one or more complete parts render together.
  const partBytes = new Map<number, number>(confirmed.map(p => [p.n, p.size]));
  const inFlightBytes = new Map<number, number>();
  let confirmedBytes = [...partBytes.values()].reduce((a,b) => a+b, 0);
  let lastReportedBytes = confirmedBytes;
  let lastReportedAt = 0;
  const reportProgress = (force = false) => {
    const observed = confirmedBytes + [...inFlightBytes.values()].reduce((a, b) => a + b, 0);
    // Retries can discard bytes already sent for a failed part. Keep the visual
    // progress monotonic while the replacement PUT catches up.
    const bytes = Math.min(file.size, Math.max(lastReportedBytes, observed));
    const now = performance.now();
    if (!force && bytes < file.size && now - lastReportedAt < 100) return;
    lastReportedBytes = bytes;
    lastReportedAt = now;
    opts.onProgress?.(bytes, file.size);
  };
  opts.onPhase?.("uploading");
  reportProgress(true);

  // Worker drains the queue. On error we retry with exp backoff;
  // after maxRetriesPerPart we let the error bubble up and the
  // overall upload aborts.
  let firstErr: Error | null = null;
  let nextPart = 0;
  let useRelay = init.mode === "s3_relay";
  const work = async () => {
    while (nextPart < queue.length) {
      if (opts.signal?.aborted) return;
      if (firstErr) return; // sibling worker tripped; bail
      const part = queue[nextPart++];
      if (!part) return;
      let attempt = 0;
      while (attempt < maxRetriesPerPart) {
        let directAttempt = false;
        try {
          const timeout = AbortSignal.timeout(5 * 60 * 1000);
          const signal = opts.signal ? AbortSignal.any([opts.signal, timeout]) : timeout;
          const blob = file.slice(part.start, part.end);
          const partURL = `${STORAGE_API}/uploads/${id}/parts/${part.n}${scopeQS(opts)}`;
          let target = partURL;
          let headers: Record<string, string> = { "Content-Type": "application/octet-stream" };
          if (init.mode === "s3_multipart" && !useRelay) {
            const signed = (await jsonFetch<{ url: string; headers: Record<string, string> }>("GET", partURL, { signal })).body;
            target = signed.url;
            headers = signed.headers;
            directAttempt = true;
          }
          inFlightBytes.set(part.n, 0);
          const res = await requestWithProgress(
            "PUT",
            target,
            headers,
            blob,
            !directAttempt,
            signal,
            (loaded) => {
              inFlightBytes.set(part.n, Math.min(blob.size, loaded));
              reportProgress();
            },
          );
          if (res.status < 200 || res.status >= 300) {
            // Do not include presigned URLs (credentials) in errors.
            throw new Error(`PUT part ${part.n} → ${res.status}: ${res.body}`);
          }
          const j = directAttempt ? { size: blob.size } : JSON.parse(res.body) as { size: number };
          inFlightBytes.delete(part.n);
          confirmedBytes += j.size - (partBytes.get(part.n) || 0);
          partBytes.set(part.n, j.size);
          reportProgress(true);
          break;
        } catch (e) {
          inFlightBytes.delete(part.n);
          reportProgress(true);
          if (opts.signal?.aborted) return;
          if (directAttempt && init.relay_supported) {
            // Keep the same upload ID and confirmed parts. New work uses the
            // same-origin streaming route; in-flight direct parts may finish.
            useRelay = true;
            init.mode = "s3_relay";
            continue;
          }
          attempt += 1;
          if (attempt >= maxRetriesPerPart) {
            firstErr = new Error(
              `part ${part.n} failed after ${maxRetriesPerPart} attempts: ${(e as Error).message}${init.mode === "s3_multipart" && e instanceof TypeError ? ". Check the connection and bucket CORS: allow this dashboard origin to PUT objects." : ""}`,
            );
            return;
          }
          await sleep(250 * Math.pow(2, attempt - 1));
        }
      }
    }
  };

  const workers: Promise<void>[] = [];
  for (let i = 0; i < parallel; i++) workers.push(work());

  try {
    await Promise.all(workers);
    if (firstErr) throw firstErr;
    if (opts.signal?.aborted) {
      throw new DOMException("upload aborted", "AbortError");
    }
    // All parts are on the server. Complete.
    opts.onPhase?.("finalizing");
    const completion = (await jsonFetch<{ file: UploadedFile; was_existing: boolean }>(
      "POST",
      `${STORAGE_API}/uploads/${id}/complete${scopeQS(opts)}`,
      { body: {}, signal: opts.signal },
    )).body;
    sessions.delete(resumeKey);
    return completion.file;
  } catch (e) {
    // Explicit cancellation aborts the provider session. Other errors allow
    // callers retaining this File object to resume verified parts.
    if (opts.signal?.aborted || (e as DOMException).name === "AbortError") {
      sessions.delete(resumeKey);
      await abortServerSession(id, opts);
    }
    throw e;
  }
}

/** Cancel a multipart upload server-side. Idempotent. The panel
 *  calls this from its per-row Cancel button after aborting the
 *  in-flight AbortController. Pass the same project/install IDs the
 *  upload was started with — required for global installs where the
 *  sidecar reads scope from the query string. */
export async function abortUploadServer(
  uploadId: string,
  opts: { projectId?: string; installId?: number } = {},
): Promise<void> {
  return abortServerSession(uploadId, opts);
}

async function abortServerSession(
  id: string,
  opts: { projectId?: string; installId?: number },
): Promise<void> {
  try {
    await fetch(`${STORAGE_API}/uploads/${id}${scopeQS(opts)}`, {
      method: "DELETE",
      credentials: "same-origin",
      signal: AbortSignal.timeout(30_000),
      // Use an independent deadline: the user's already-aborted signal
      // would short-circuit cleanup.
    });
  } catch {
    // Network failure during cleanup is logged-and-forgotten —
    // the sweeper will eventually reclaim the session.
  }
}

// ─── helpers ─────────────────────────────────────────────────────

async function jsonFetch<T>(
  method: string,
  url: string,
  opts: { body?: unknown; signal?: AbortSignal } = {},
): Promise<{ status: number; body: T }> {
  const init: RequestInit = {
    method,
    credentials: "same-origin",
    headers: opts.body ? { "Content-Type": "application/json" } : undefined,
    signal: opts.signal,
  };
  if (opts.body !== undefined) init.body = JSON.stringify(opts.body);
  const res = await fetch(url, init);
  if (!res.ok) {
    throw new Error(`${method} ${url} → ${res.status}: ${await res.text()}`);
  }
  return { status: res.status, body: (await res.json()) as T };
}

function sleep(ms: number): Promise<void> {
  return new Promise((r) => setTimeout(r, ms));
}

interface UploadResponse {
  status: number;
  body: string;
}

/** Send an upload body while exposing bytes accepted by the browser's network
 * stack. Metadata, signing, and completion continue to use fetch. */
function requestWithProgress(
  method: "POST" | "PUT",
  url: string,
  headers: Record<string, string>,
  body: XMLHttpRequestBodyInit,
  withCredentials: boolean,
  signal: AbortSignal | undefined,
  onProgress: (loaded: number, total: number) => void,
): Promise<UploadResponse> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    let settled = false;

    const cleanup = () => signal?.removeEventListener("abort", abort);
    const finish = (fn: () => void) => {
      if (settled) return;
      settled = true;
      cleanup();
      fn();
    };
    const abort = () => xhr.abort();

    xhr.open(method, url, true);
    xhr.withCredentials = withCredentials;
    for (const [name, value] of Object.entries(headers)) xhr.setRequestHeader(name, value);
    xhr.upload.onprogress = (event) => onProgress(event.loaded, event.total);
    xhr.onload = () => finish(() => resolve({ status: xhr.status, body: xhr.responseText }));
    xhr.onerror = () => finish(() => reject(new TypeError("upload network error")));
    xhr.onabort = () => finish(() => reject(
      signal?.reason instanceof Error
        ? signal.reason
        : new DOMException("upload aborted", "AbortError"),
    ));

    if (signal?.aborted) {
      finish(() => reject(
        signal.reason instanceof Error
          ? signal.reason
          : new DOMException("upload aborted", "AbortError"),
      ));
      return;
    }
    signal?.addEventListener("abort", abort, { once: true });
    xhr.send(body);
  });
}
