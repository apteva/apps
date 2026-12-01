// Media for Editorial posts, channels and brand logos. Every piece is
// optional: a post with no media is complete, Storage is an optional binding,
// and links work without it.
import { createContext, useContext, useEffect, useRef, useState } from "react";
import { uploadResumable } from "../../storage/ui/uploadResumable";

export type MediaKind = "image" | "video" | "audio" | "document" | "link";
export type MediaEntry = {
  storage_file_id?: number;
  url?: string;
  role?: "cover" | "asset";
  kind?: MediaKind;
  variant?: string;
  alt?: string;
  // Read-only snapshots the server fills in.
  name?: string;
  mime?: string;
  size?: number;
  missing?: boolean;
  from_attachments?: boolean;
};
export const MAX_POST_MEDIA = 20;
export const MAX_CHANNEL_MEDIA = 10;

// Where the panel lives: the project for Storage previews and whether Storage
// is bound. Provided once by the panel so badges and thumbnails anywhere can
// read it without threading props.
export const MediaScope = createContext<{ projectId: string; storage: boolean }>({
  projectId: "",
  storage: false,
});
export const useMediaScope = () => useContext(MediaScope);

const STORAGE_API = "/api/apps/storage";
export const storagePreview = (id: number, projectId: string) =>
  `${STORAGE_API}/files/${id}/content${projectId ? `?project_id=${encodeURIComponent(projectId)}` : ""}`;

export const brandLogo = (
  b: { logo_url?: string; logo_storage_file_id?: number } | undefined,
  projectId: string,
) => (b?.logo_storage_file_id ? storagePreview(b.logo_storage_file_id, projectId) : b?.logo_url || "");

// Video players that render in an iframe. The panel never embeds them; it
// shows a play tile with the host so the post stays light.
const embedHosts: [RegExp, string][] = [
  [/(^|\.)iframe\.mediadelivery\.net$/, "Bunny Stream"],
  [/(^|\.)(youtube\.com|youtube-nocookie\.com)$/, "YouTube"],
  [/(^|\.)youtu\.be$/, "YouTube"],
  [/(^|\.)vimeo\.com$/, "Vimeo"],
];
export function embedHost(url = "") {
  try {
    const host = new URL(url).hostname.toLowerCase();
    for (const [re, name] of embedHosts) if (re.test(host)) return name;
  } catch {
    /* not a URL */
  }
  return "";
}

const ext = (s = "") => (s.split(/[?#]/)[0].match(/\.([a-z0-9]+)$/i)?.[1] || "").toLowerCase();
export function mediaKind(e: MediaEntry): MediaKind {
  if (e.kind) return e.kind;
  const mime = (e.mime || "").toLowerCase();
  if (mime.startsWith("image/")) return "image";
  if (mime.startsWith("video/")) return "video";
  if (mime.startsWith("audio/")) return "audio";
  if (mime) return "document";
  if (e.url && embedHost(e.url)) return "video";
  const x = ext(e.url || e.name);
  if (/^(png|jpe?g|gif|webp|avif|svg)$/.test(x)) return "image";
  if (/^(mp4|mov|webm|m4v)$/.test(x)) return "video";
  if (/^(mp3|wav|m4a|ogg|aac)$/.test(x)) return "audio";
  if (/^(pdf|docx?|pptx?|xlsx?|txt|md|csv)$/.test(x)) return "document";
  return e.storage_file_id ? "document" : "link";
}

export const mediaKey = (e: MediaEntry) => (e.storage_file_id ? `s:${e.storage_file_id}` : `u:${e.url || ""}`);
export const orderMedia = (list: MediaEntry[] = []) => [
  ...list.filter((e) => e.role === "cover"),
  ...list.filter((e) => e.role !== "cover"),
];
// The cover a view shows: the server's, an explicit one, else the first image.
export const coverOf = (i: { cover?: MediaEntry; media?: MediaEntry[] }) =>
  i.cover ||
  (i.media || []).find((e) => e.role === "cover") ||
  (i.media || []).find((e) => !e.missing && mediaKind(e) === "image");
// What goes back to the server: only the writable fields.
export const writableMedia = (list: MediaEntry[] = []) =>
  list.map((e) => {
    // Entries read from attachment links already live there; the server skips
    // them on write, so they go back flagged and unchanged.
    if (e.from_attachments) return { url: e.url, storage_file_id: e.storage_file_id, from_attachments: true } as MediaEntry;
    const out: MediaEntry = e.storage_file_id ? { storage_file_id: e.storage_file_id } : { url: e.url };
    if (e.role) out.role = e.role;
    if (e.kind) out.kind = e.kind;
    if (e.variant) out.variant = e.variant;
    if (e.alt) out.alt = e.alt;
    return out;
  });
export const mediaFolder = (brandId: string) => `/.editorial/${brandId || "general"}/`;
const sizeText = (n?: number) =>
  !n ? "" : n < 1024 * 1024 ? `${Math.max(1, Math.round(n / 1024))} KB` : `${(n / 1024 / 1024).toFixed(1)} MB`;
const entryName = (e: MediaEntry) =>
  e.name || (e.storage_file_id ? `Storage file #${e.storage_file_id}` : (e.url || "").replace(/^https?:\/\//, ""));

const stroke = { fill: "none", stroke: "currentColor", strokeWidth: 1.6, strokeLinecap: "round", strokeLinejoin: "round" } as const;
export function MediaIcon({ kind, size = 16 }: { kind: MediaKind | "play"; size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" {...stroke}>
      {kind === "image" && (
        <>
          <rect x="3" y="4" width="18" height="16" rx="2" />
          <circle cx="9" cy="10" r="1.8" />
          <path d="M21 16l-5-5-9 9" />
        </>
      )}
      {(kind === "video" || kind === "play") && (
        <>
          <circle cx="12" cy="12" r="9" />
          <path d="M10 8.5v7l5.5-3.5z" />
        </>
      )}
      {kind === "audio" && (
        <>
          <path d="M9 18V6l10-2v12" />
          <circle cx="6.5" cy="18" r="2.5" />
          <circle cx="16.5" cy="16" r="2.5" />
        </>
      )}
      {kind === "document" && (
        <>
          <path d="M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9z" />
          <path d="M14 3v6h6" />
        </>
      )}
      {kind === "link" && (
        <>
          <path d="M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1" />
          <path d="M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1" />
        </>
      )}
    </svg>
  );
}

export function MediaThumb({ entry, className = "" }: { entry: MediaEntry; className?: string }) {
  const { projectId } = useMediaScope();
  const [broken, setBroken] = useState(false);
  const kind = mediaKind(entry);
  // An entry read from an attachment link keeps that link, which already works
  // (public Storage links need no session, and may name another project's file).
  const src = entry.from_attachments && entry.url ? entry.url
    : entry.storage_file_id ? storagePreview(entry.storage_file_id, projectId) : entry.url || "";
  const host = entry.url ? embedHost(entry.url) : "";
  let body;
  if (entry.missing) body = <span className="ed-thumb-note">File no longer in Storage</span>;
  else if (kind === "image" && src && !broken)
    body = <img src={src} alt={entry.alt || ""} loading="lazy" referrerPolicy="no-referrer" onError={() => setBroken(true)} />;
  else if (kind === "video" && host)
    body = (
      <span className="ed-thumb-embed">
        <MediaIcon kind="play" size={22} />
        <span>{host}</span>
      </span>
    );
  else if (kind === "video" && src && !broken)
    body = (
      <>
        <video src={src} preload="metadata" muted playsInline onError={() => setBroken(true)} />
        <span className="ed-thumb-play">
          <MediaIcon kind="play" size={20} />
        </span>
      </>
    );
  else
    body = (
      <span className="ed-thumb-embed">
        <MediaIcon kind={kind} size={20} />
      </span>
    );
  return (
    <span className={`ed-thumb ${entry.missing ? "missing" : ""} ${className}`} data-kind={kind}>
      {body}
    </span>
  );
}

type StorageFile = { id: number; name: string; folder?: string; content_type?: string; size_bytes?: number };
// A format icon for posts with no image yet, tinted in the brand colour.
const formatPath = (format: string) => {
  switch (format) {
    case "video":
      return <path d="M3 4.5h7v7H3zM10 7l3.5-2v6L10 9" />;
    case "podcast":
      return <path d="M8 2.5a2 2 0 0 1 2 2V8a2 2 0 0 1-4 0V4.5a2 2 0 0 1 2-2zM4.5 7.5a3.5 3.5 0 0 0 7 0M8 11v2.5" />;
    case "newsletter":
      return <path d="M2.5 4h11v8h-11zM2.5 4.5 8 9l5.5-4.5" />;
    case "social_post":
      return <path d="M3 3.5h10v7H7l-3 2.5v-2.5H3z" />;
    case "article":
    case "brief":
    case "refresh":
      return <path d="M4 2.5h8v11H4zM6 5.5h4M6 8h4M6 10.5h2.5" />;
    case "campaign":
      return <path d="M3 6.5h2.5l5-3v9l-5-3H3zM5.5 9.5l1 3" />;
    case "idea":
      return <path d="M8 2.5a3.5 3.5 0 0 0-2 6.4V10.5h4V8.9a3.5 3.5 0 0 0-2-6.4zM6.5 13h3" />;
    default:
      return <path d="M2.5 3.5h11v9h-11zM2.5 11l3.5-3.5 2.5 2.5 2-2 3 3" />;
  }
};

// PostThumb is a post's cover, or its format icon when it has no image.
export function PostThumb({ item, color = "", className = "" }: { item: { cover?: MediaEntry; media?: MediaEntry[]; format?: string }; color?: string; className?: string }) {
  const cover = coverOf(item);
  if (cover && mediaKind(cover) === "image" && !cover.missing) return <MediaThumb entry={cover} className={className} />;
  return (
    <span className={`ed-thumb ed-format-thumb ${className}`} aria-hidden="true"
      style={color ? ({ "--ed-brand": color } as Record<string, string>) : undefined}>
      <svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinejoin="round" strokeLinecap="round">
        {formatPath(item.format || "")}
      </svg>
    </span>
  );
}

export const fileEntry = (f: StorageFile): MediaEntry => {
  const e: MediaEntry = { storage_file_id: f.id, name: f.name, mime: f.content_type, size: f.size_bytes };
  return { ...e, kind: mediaKind(e) };
};

export function StoragePicker({
  onPick,
  onClose,
  exclude = new Set<number>(),
  single = false,
  imagesOnly = false,
}: {
  onPick: (files: MediaEntry[]) => void;
  onClose: () => void;
  exclude?: Set<number>;
  single?: boolean;
  imagesOnly?: boolean;
}) {
  const { projectId } = useMediaScope();
  const [files, setFiles] = useState<StorageFile[]>([]),
    [q, setQ] = useState(""),
    [kind, setKind] = useState(imagesOnly ? "image" : "media"),
    [loading, setLoading] = useState(true),
    [error, setError] = useState(""),
    [picked, setPicked] = useState<number[]>([]);
  useEffect(() => {
    let cancelled = false;
    const t = setTimeout(async () => {
      setLoading(true);
      setError("");
      try {
        const params = new URLSearchParams({ limit: "300" });
        if (projectId) params.set("project_id", projectId);
        if (q.trim()) params.set("q", q.trim());
        if (kind === "image") params.set("content_type", "image/");
        if (kind === "video") params.set("content_type", "video/");
        const res = await fetch(`${STORAGE_API}/files?${params}`, { credentials: "same-origin" });
        if (!res.ok) throw new Error((await res.text()) || "Could not read Storage");
        const data = (await res.json()) as { files?: StorageFile[] };
        if (cancelled) return;
        setFiles(
          (data.files || []).filter(
            (f) =>
              !exclude.has(f.id) &&
              (kind !== "media" || /^(image|video)\//.test(f.content_type || "")),
          ),
        );
      } catch (e) {
        if (!cancelled) setError((e as Error).message);
      } finally {
        if (!cancelled) setLoading(false);
      }
    }, q.trim() ? 200 : 0);
    return () => {
      cancelled = true;
      clearTimeout(t);
    };
  }, [projectId, q, kind]);
  const toggle = (id: number) =>
    setPicked((p) => (single ? [id] : p.includes(id) ? p.filter((x) => x !== id) : [...p, id]));
  return (
    <div className="ed-picker-backdrop" role="presentation" onClick={onClose}>
      <div className="ed-picker" role="dialog" aria-label="Pick from Storage" onClick={(e) => e.stopPropagation()}>
        <div className="row between">
          <h2>Pick from Storage</h2>
          <button type="button" className="button quiet icon-button" aria-label="Close picker" onClick={onClose}>
            ×
          </button>
        </div>
        <div className="row wrap">
          <input className="grow" aria-label="Search Storage" placeholder="Search files…" value={q} onChange={(e) => setQ(e.target.value)} />
          {!imagesOnly && (
            <select aria-label="File type" value={kind} onChange={(e) => setKind(e.target.value)}>
              <option value="media">Images and videos</option>
              <option value="image">Images</option>
              <option value="video">Videos</option>
              <option value="all">All files</option>
            </select>
          )}
        </div>
        {error && <p className="error" role="alert" style={{ margin: 0 }}>{error}</p>}
        <div className="ed-picker-grid" aria-busy={loading}>
          {files.map((f) => {
            const entry = fileEntry(f);
            return (
              <button
                type="button"
                key={f.id}
                className={`ed-picker-tile ${picked.includes(f.id) ? "picked" : ""}`}
                aria-pressed={picked.includes(f.id)}
                title={f.name}
                onClick={() => toggle(f.id)}
              >
                <MediaThumb entry={entry} />
                <span className="small truncate">{f.name}</span>
              </button>
            );
          })}
          {!loading && !files.length && !error && <p className="small muted">No matching files in Storage.</p>}
        </div>
        <div className="row between">
          <span className="small muted">{loading ? "Loading…" : `${picked.length} selected`}</span>
          <div className="row">
            <button type="button" className="button" onClick={onClose}>Cancel</button>
            <button
              type="button"
              className="button primary"
              disabled={!picked.length}
              onClick={() => onPick(files.filter((f) => picked.includes(f.id)).map(fileEntry))}
            >
              {single ? "Use file" : `Add ${picked.length || ""}`.trim()}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}

// Uploads into the brand's hidden Editorial folder in Storage.
export async function uploadMedia(file: File, projectId: string, brandId: string, onProgress?: (pct: number) => void) {
  const f = await uploadResumable(file, {
    folder: mediaFolder(brandId),
    projectId: projectId || undefined,
    onProgress: (done, total) => onProgress?.(total ? Math.round((100 * done) / total) : 0),
  });
  return fileEntry({ id: f.id, name: f.name || file.name, content_type: f.content_type || file.type, size_bytes: f.size_bytes || file.size });
}

const variants = ["square", "portrait", "landscape", "story", "thumbnail"];

export function MediaEditor({
  media,
  onChange,
  max,
  brandId,
  disabled = false,
  fromPost,
  onRefresh,
  refreshing = false,
  label = "Media",
}: {
  media: MediaEntry[];
  onChange: (next: MediaEntry[]) => void;
  max: number;
  brandId: string;
  disabled?: boolean;
  // The post's media, offered as quick picks when choosing for one channel.
  fromPost?: MediaEntry[];
  onRefresh?: () => void;
  refreshing?: boolean;
  label?: string;
}) {
  const { projectId, storage } = useMediaScope();
  const [linking, setLinking] = useState(false),
    [link, setLink] = useState(""),
    [picker, setPicker] = useState(false),
    [uploads, setUploads] = useState<{ name: string; pct: number; error?: string }[]>([]),
    [dragging, setDragging] = useState(false),
    [error, setError] = useState("");
  const input = useRef<HTMLInputElement | null>(null);
  const latest = useRef(media);
  latest.current = media;
  const ordered = orderMedia(media);
  const full = media.length >= max;
  const keys = new Set(media.map(mediaKey));
  const add = (entries: MediaEntry[]) => {
    setError("");
    const next = [...latest.current];
    for (const e of entries) {
      if (keys.has(mediaKey(e)) || next.some((x) => mediaKey(x) === mediaKey(e))) continue;
      if (next.length >= max) {
        setError(`Up to ${max} files here.`);
        break;
      }
      next.push(e);
    }
    latest.current = next;
    onChange(next);
  };
  const update = (key: string, part: Partial<MediaEntry>) =>
    onChange(media.map((e) => (mediaKey(e) === key ? { ...e, ...part } : e)));
  const setCover = (key: string, on: boolean) =>
    onChange(
      media.map((e) =>
        mediaKey(e) === key ? { ...e, role: on ? "cover" : "asset" } : on && e.role === "cover" ? { ...e, role: "asset" } : e,
      ),
    );
  const remove = (key: string) => onChange(media.filter((e) => mediaKey(e) !== key));
  const upload = async (list: FileList | File[]) => {
    const files = [...list].slice(0, Math.max(0, max - latest.current.length));
    if (files.length < list.length) setError(`Up to ${max} files here.`);
    for (const file of files) {
      const row = { name: file.name, pct: 0 };
      setUploads((u) => [...u, row]);
      try {
        const entry = await uploadMedia(file, projectId, brandId, (pct) =>
          setUploads((u) => u.map((x) => (x.name === file.name ? { ...x, pct } : x))),
        );
        add([entry]);
        setUploads((u) => u.filter((x) => x.name !== file.name));
      } catch (e) {
        setUploads((u) => u.map((x) => (x.name === file.name ? { ...x, error: (e as Error).message } : x)));
      }
    }
  };
  const addLink = () => {
    const url = link.trim();
    if (!/^https?:\/\//i.test(url)) {
      setError("Links start with http:// or https://.");
      return;
    }
    const e: MediaEntry = { url };
    add([{ ...e, kind: mediaKind(e) }]);
    setLink("");
    setLinking(false);
  };
  const offered = (fromPost || []).filter((e) => !keys.has(mediaKey(e)));
  return (
    <div className="ed-media stack">
      <div className="row between wrap">
        <h3>
          {label} <span className="muted small">({media.length}/{max})</span>
        </h3>
        <div className="row wrap">
          <button type="button" className="button" disabled={disabled || full} aria-expanded={linking} onClick={() => setLinking(!linking)}>
            Add link
          </button>
          {storage && (
            <>
              <button type="button" className="button" disabled={disabled || full} onClick={() => setPicker(true)}>
                Pick from Storage
              </button>
              <button type="button" className="button" disabled={disabled || full} onClick={() => input.current?.click()}>
                Upload
              </button>
              <input
                ref={input}
                type="file"
                multiple
                hidden
                aria-label="Upload files"
                onChange={(e) => {
                  if (e.target.files?.length) upload(e.target.files);
                  e.target.value = "";
                }}
              />
            </>
          )}
          {onRefresh && media.some((e) => e.storage_file_id) && (
            <button type="button" className="button quiet" disabled={disabled || refreshing} onClick={onRefresh}>
              {refreshing ? "Checking…" : "Refresh"}
            </button>
          )}
        </div>
      </div>
      {!storage && (
        <p className="small muted ed-storage-hint">Bind Storage to pick or upload files. Links work without it.</p>
      )}
      {linking && (
        <div className="row">
          <input
            className="grow"
            aria-label="Media link"
            placeholder="https://… image, video or page"
            value={link}
            onChange={(e) => setLink(e.target.value)}
            onKeyDown={(e) => e.key === "Enter" && addLink()}
          />
          <button type="button" className="button primary" disabled={!link.trim()} onClick={addLink}>
            Add
          </button>
        </div>
      )}
      {error && <p className="small ed-media-error" role="alert">{error}</p>}
      {offered.length > 0 && (
        <div className="ed-from-post">
          <span className="small muted">From the post</span>
          <div className="ed-from-post-row">
            {offered.map((e) => (
              <button
                type="button"
                key={mediaKey(e)}
                className="ed-picker-tile"
                title={`Use ${entryName(e)}`}
                disabled={disabled || full}
                onClick={() => add([{ ...e, role: "asset", from_attachments: undefined }])}
              >
                <MediaThumb entry={e} />
              </button>
            ))}
          </div>
        </div>
      )}
      {uploads.map((u) => (
        <p className="small muted" key={u.name} role="status">
          {u.error ? `${u.name}: ${u.error}` : `Uploading ${u.name}… ${u.pct}%`}
        </p>
      ))}
      <div
        className={`ed-media-grid ${dragging ? "dragging" : ""}`}
        onDragOver={(e) => {
          if (!storage || disabled) return;
          e.preventDefault();
          setDragging(true);
        }}
        onDragLeave={() => setDragging(false)}
        onDrop={(e) => {
          if (!storage || disabled) return;
          e.preventDefault();
          setDragging(false);
          if (e.dataTransfer?.files?.length) upload(e.dataTransfer.files);
        }}
      >
        {ordered.map((e) => {
          const key = mediaKey(e);
          return (
            <div className={`ed-media-tile ${e.role === "cover" ? "cover" : ""}`} key={key} data-key={key}>
              <MediaThumb entry={e} />
              {e.role === "cover" && <span className="ed-cover-tag">Cover</span>}
              <div className="ed-media-meta">
                <span className="small truncate" title={entryName(e)}>
                  {entryName(e)}
                </span>
                <span className="small dim">
                  {[mediaKind(e), sizeText(e.size), e.from_attachments ? "from attachments" : ""].filter(Boolean).join(" · ")}
                </span>
                {e.missing && (
                  <span className="small ed-media-error" role="status">
                    File no longer in Storage
                  </span>
                )}
                <input
                  aria-label={`Alt text for ${entryName(e)}`}
                  placeholder="Alt text"
                  value={e.alt || ""}
                  disabled={disabled}
                  onChange={(ev) => update(key, { alt: ev.target.value })}
                />
                <input
                  aria-label={`Variant for ${entryName(e)}`}
                  placeholder="Variant (square, story…)"
                  list="editorial-media-variants"
                  value={e.variant || ""}
                  disabled={disabled}
                  onChange={(ev) => update(key, { variant: ev.target.value })}
                />
                <div className="row wrap">
                  <button type="button" className="link-button small" disabled={disabled} onClick={() => setCover(key, e.role !== "cover")}>
                    {e.role === "cover" ? "Unset cover" : "Set as cover"}
                  </button>
                  <button type="button" className="link-button small" disabled={disabled} onClick={() => remove(key)}>
                    Remove
                  </button>
                </div>
              </div>
            </div>
          );
        })}
        {!media.length && (
          <p className="small muted ed-media-empty">
            {storage ? "No media yet. Drop files here, pick from Storage, or add a link." : "No media yet. Media is optional."}
          </p>
        )}
      </div>
      <datalist id="editorial-media-variants">
        {variants.map((v) => (
          <option key={v} value={v} />
        ))}
      </datalist>
      {picker && (
        <StoragePicker
          exclude={new Set(media.map((e) => e.storage_file_id || 0).filter(Boolean))}
          onClose={() => setPicker(false)}
          onPick={(entries) => {
            add(entries);
            setPicker(false);
          }}
        />
      )}
    </div>
  );
}

export const mediaStyles = `
.editorial .ed-thumb{position:relative;display:flex;align-items:center;justify-content:center;overflow:hidden;background:var(--bg-input);color:var(--text-muted);width:100%;height:100%}
.editorial .ed-thumb img,.editorial .ed-thumb video{width:100%;height:100%;object-fit:cover;display:block}
.editorial .ed-thumb.missing{background:color-mix(in srgb,var(--error) 8%,var(--bg));color:var(--error)}
.editorial .ed-thumb-note{font-size:10px;text-align:center;padding:4px}
.editorial .ed-thumb-embed{display:flex;flex-direction:column;align-items:center;gap:3px;font-size:10px}
.editorial .ed-thumb-play{position:absolute;inset:0;display:flex;align-items:center;justify-content:center;color:var(--bg);background:color-mix(in srgb,var(--text) 18%,transparent)}
.editorial .ed-media-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(180px,1fr));gap:10px;border:1px dashed transparent;border-radius:6px;padding:2px;min-height:60px}
.editorial .ed-media-grid.dragging{border-color:var(--accent);background:color-mix(in srgb,var(--accent) 6%,var(--bg))}
.editorial .ed-media-tile{position:relative;border:1px solid var(--border);border-radius:6px;background:var(--bg-card);overflow:hidden;display:flex;flex-direction:column}
.editorial .ed-media-tile.cover{border-color:var(--accent)}
.editorial .ed-media-tile>.ed-thumb{aspect-ratio:16/9;height:auto}
.editorial .ed-cover-tag{position:absolute;top:6px;left:6px;font-size:10px;font-weight:600;padding:1px 6px;border-radius:3px;background:var(--accent);color:var(--bg)}
.editorial .ed-media-meta{display:flex;flex-direction:column;gap:5px;padding:8px}
.editorial .ed-media-meta input{font-size:11px;padding:4px 6px}
.editorial .ed-media-error{color:var(--error)}
.editorial .ed-media-empty{grid-column:1/-1;padding:16px 4px}
.editorial .ed-from-post-row{display:flex;flex-wrap:wrap;gap:6px;margin-top:4px}
.editorial .ed-from-post-row .ed-picker-tile{width:72px}
.editorial .ed-picker-backdrop{position:fixed;inset:0;z-index:20;display:flex;align-items:center;justify-content:center;background:var(--bg-overlay,color-mix(in srgb,var(--bg) 60%,transparent));padding:24px}
.editorial .ed-picker{width:min(760px,100%);max-height:100%;display:flex;flex-direction:column;gap:12px;padding:16px;border:1px solid var(--border);border-radius:8px;background:var(--bg)}
.editorial .ed-picker-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(120px,1fr));gap:8px;overflow:auto;min-height:120px}
.editorial .ed-picker-tile{display:flex;flex-direction:column;gap:4px;padding:4px;border:1px solid var(--border);border-radius:5px;background:var(--bg-card);text-align:left;min-width:0}
.editorial .ed-picker-tile .ed-thumb{aspect-ratio:1;height:auto;border-radius:3px}
.editorial .ed-picker-tile.picked{border-color:var(--accent);outline:1px solid var(--accent)}
.editorial .ed-card-cover{display:block;margin:-12px -12px 10px;aspect-ratio:16/9;border-bottom:1px solid var(--border);overflow:hidden;border-radius:5px 5px 0 0}
.editorial .ed-list-thumb{display:block;width:64px;height:40px;border-radius:4px;overflow:hidden}
.editorial .ed-format-thumb{--ed-brand:var(--text-muted);color:var(--ed-brand);background:color-mix(in srgb,var(--ed-brand) 14%,transparent);border:1px solid color-mix(in srgb,var(--ed-brand) 28%,transparent);border-radius:inherit}
.editorial .ed-event-head{display:flex;align-items:center;gap:7px;min-width:0}
.editorial .ed-event-thumb{display:block;width:34px;height:34px;border-radius:3px;overflow:hidden;flex:none}
.editorial .ed-brand-logo{width:16px;height:16px;border-radius:3px;object-fit:cover;flex:none}
.editorial .ed-brand-bar{height:3px;margin:-12px -16px 10px;border-radius:0}
.editorial .ed-swatch{display:inline-block;width:10px;height:10px;border-radius:3px;flex:none;border:1px solid var(--border)}
.editorial .ed-media-mark{display:inline-flex;color:var(--text-muted);vertical-align:-2px}
.editorial .ed-logo-row{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.editorial .ed-logo-row img{width:32px;height:32px;object-fit:contain;border-radius:4px;border:1px solid var(--border);background:var(--bg-input)}
`;
