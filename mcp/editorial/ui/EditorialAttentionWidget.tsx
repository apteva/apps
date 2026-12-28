import { useEffect, useState } from "react";

type Props = {
  appName?: string;
  projectId?: string;
  installId?: number;
  eventRevision?: number;
  widgetSize?: "half" | "full";
  widgetSettings?: Record<string, unknown>;
};

export type AttentionEntry = {
  kind: "failed" | "needs_approval" | "overdue" | "deadline" | "broken_media" | "gap" | "status_behind";
  label: string;
  item_id?: number;
  release_id?: number;
  title: string;
  brand_id: string;
  channel?: string;
  at?: string;
  message: string;
};

type Brand = { id: string; name: string; color: string; logo_url?: string; logo_storage_file_id?: number };

// brandLogo is a brand's logo source: its Storage file when set, else its link.
export const brandLogo = (brand: Brand | undefined, projectId: string): string => {
  if (!brand) return "";
  if (brand.logo_storage_file_id && projectId) {
    return `/api/apps/storage/files/${brand.logo_storage_file_id}/content?project_id=${encodeURIComponent(projectId)}`;
  }
  return brand.logo_url || "";
};

const PANEL = "/apps/editorial/page";
// A row about a channel opens that post's channels; a brand gap has no post.
export const entryLink = (e: Pick<AttentionEntry, "item_id" | "release_id">) =>
  e.item_id ? `${PANEL}?item=${e.item_id}${e.release_id ? "&tab=channels" : ""}` : PANEL;

const setting = <T,>(settings: Record<string, unknown> | undefined, key: string, fallback: T): T => {
  const value = settings?.[key];
  return value === undefined || value === null || value === "" ? fallback : (value as T);
};

const tone: Record<string, string> = {
  failed: "error", needs_approval: "warn", overdue: "warn", deadline: "warn", broken_media: "warn", gap: "info", status_behind: "muted",
};

export const whenLabel = (value?: string, now = new Date()) => {
  if (!value) return "";
  const plain = /^\d{4}-\d{2}-\d{2}$/.test(value);
  const at = plain ? new Date(`${value}T12:00:00`) : new Date(value);
  if (Number.isNaN(at.getTime())) return value;
  const days = Math.round((new Date(at.getFullYear(), at.getMonth(), at.getDate()).getTime() -
    new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()) / 86400000);
  const date = days === 0 ? "Today" : days === 1 ? "Tomorrow" : days === -1 ? "Yesterday"
    : at.toLocaleDateString(undefined, { month: "short", day: "numeric" });
  return plain ? date : `${date} ${at.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })}`;
};

const css = `
.ea-widget{container:editorial-attention / inline-size;box-sizing:border-box;color:var(--color-text,#eceef2);background:var(--color-bg-card,#141414);border:1px solid var(--color-border,#303030);border-radius:4px;font-family:inherit;min-width:0;overflow:clip}
.ea-widget *{box-sizing:border-box}.ea-widget h2,.ea-widget p{margin:0}.ea-widget a{color:inherit;text-decoration:none}.ea-widget a:focus-visible{outline:2px solid var(--color-accent,#ff8c36);outline-offset:-2px}
.ea-widget header{display:flex;align-items:flex-start;gap:10px;padding:10px 14px;border-bottom:1px solid var(--color-border,#303030)}
.ea-widget h2{font-size:14px;font-weight:700}.ea-widget header p{font-size:11px;color:var(--color-text-muted,#aaa);margin-top:4px}
.ea-widget .ea-open{margin-left:auto;font-size:11px;color:var(--color-text-muted,#aaa);white-space:nowrap;padding-top:2px}.ea-widget .ea-open:hover{color:var(--color-text,#eceef2)}
.ea-widget .ea-counts{display:flex;flex-wrap:wrap;gap:6px;padding:8px 14px;border-bottom:1px solid var(--color-border,#303030)}
.ea-widget .ea-count{display:inline-flex;align-items:center;gap:5px;font-size:11px;color:var(--color-text-muted,#aaa)}
.ea-widget .ea-count strong{color:var(--color-text,#eceef2);font-variant-numeric:tabular-nums}
.ea-widget .ea-dot{width:6px;height:6px;border-radius:50%;background:var(--ea-tone);flex:none}
.ea-widget [data-tone]{--ea-tone:var(--color-text-muted,#999)}
.ea-widget [data-tone=error]{--ea-tone:var(--color-error,var(--error,#f87171))}
.ea-widget [data-tone=warn]{--ea-tone:var(--color-warn,var(--warn,#eab308))}
.ea-widget [data-tone=info]{--ea-tone:var(--color-info,var(--info,#60a5fa))}
.ea-widget ul{list-style:none;margin:0;padding:0}
.ea-widget li + li{border-top:1px solid var(--color-border,#303030)}
.ea-widget .ea-row{display:grid;grid-template-columns:3px minmax(0,1fr);gap:9px;padding:8px 14px}
.ea-widget .ea-row:hover{background:var(--color-bg-hover,#1e1e1e)}
.ea-widget .ea-mark{width:3px;border-radius:2px;background:var(--ea-brand,var(--ea-tone))}
.ea-widget .ea-logo{width:16px;height:16px;border-radius:3px;object-fit:cover;flex:none;align-self:center}
.ea-widget .ea-line{display:flex;align-items:baseline;gap:8px;min-width:0}
.ea-widget .ea-title{font-size:12px;font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;min-width:0}
.ea-widget .ea-when{margin-left:auto;font-size:10px;color:var(--color-text-muted,#999);white-space:nowrap}
.ea-widget .ea-meta{font-size:11px;color:var(--color-text-muted,#aaa);margin-top:2px;overflow-wrap:anywhere}
.ea-widget .ea-label{color:var(--ea-tone);font-weight:600}
.ea-widget .ea-empty{padding:26px 16px;text-align:center;font-size:11px;color:var(--color-text-muted,#999)}
.ea-widget .ea-error{padding:12px 16px;font-size:11px;color:var(--color-danger,#f08b8b)}
.ea-widget .ea-more{padding:7px 14px;font-size:10px;color:var(--color-text-muted,#999);border-top:1px solid var(--color-border,#303030)}
`;

const ORDER: AttentionEntry["kind"][] = ["failed", "needs_approval", "overdue", "deadline", "broken_media", "gap", "status_behind"];
const COUNT_LABEL: Record<string, string> = {
  failed: "failed", needs_approval: "need approval", overdue: "overdue", deadline: "past deadline", broken_media: "broken media", gap: "gaps", status_behind: "status behind",
};

export default function EditorialAttentionWidget(props: Props) {
  const brandId = setting<string>(props.widgetSettings, "brand_id", "");
  const approvalHours = Number(setting<number>(props.widgetSettings, "approval_hours", 48)) || 48;
  const gapDays = Number(setting<number>(props.widgetSettings, "gap_days", 7)) || 7;
  const limit = props.widgetSize === "full" ? 12 : 6;

  const [entries, setEntries] = useState<AttentionEntry[]>([]);
  const [counts, setCounts] = useState<Record<string, number>>({});
  const [brands, setBrands] = useState<Brand[]>([]);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    if (!props.projectId) return;
    let alive = true;
    const controller = new AbortController();
    const base = `/api/apps/${encodeURIComponent(props.appName || "editorial")}`;
    const q = new URLSearchParams({ project_id: props.projectId });
    if (props.installId) q.set("install_id", String(props.installId));
    const attentionQuery = new URLSearchParams(q);
    attentionQuery.set("approval_hours", String(approvalHours));
    attentionQuery.set("gap_days", String(gapDays));
    if (brandId) attentionQuery.set("brand_id", brandId);
    setLoading(true);
    fetch(`${base}/settings?profiles=summary&${q}`, { credentials: "same-origin", signal: controller.signal })
      .then((r) => (r.ok ? r.json() : { brands: [] }))
      .then((data) => alive && setBrands(Array.isArray(data?.brands) ? data.brands : []))
      .catch(() => {
        // Brand names only label rows; the list renders without them.
      });
    fetch(`${base}/attention?${attentionQuery}`, { credentials: "same-origin", signal: controller.signal })
      .then(async (r) => {
        const data = await r.json();
        if (!r.ok) throw new Error(data?.error || `Needs attention is unavailable (${r.status})`);
        return data;
      })
      .then((data) => {
        if (!alive) return;
        setEntries(Array.isArray(data?.entries) ? data.entries : []);
        setCounts(data?.counts && typeof data.counts === "object" ? data.counts : {});
        setError("");
      })
      .catch((e) => {
        if (alive && e.name !== "AbortError") setError(e.message);
      })
      .finally(() => alive && setLoading(false));
    return () => {
      alive = false;
      controller.abort();
    };
  }, [props.appName, props.projectId, props.installId, props.eventRevision, brandId, approvalHours, gapDays]);

  const brandOf = (id: string) => brands.find((b) => b.id === id);
  const brandName = (id: string) => brandOf(id)?.name || "";
  const shown = entries.slice(0, limit);
  const kinds = ORDER.filter((k) => counts[k]);

  return (
    <section className="ea-widget" aria-label="Needs attention" aria-busy={loading}>
      <style>{css}</style>
      <header>
        <div style={{ minWidth: 0 }}>
          <h2>Needs attention</h2>
          <p>Editorial work waiting on someone</p>
        </div>
        <a className="ea-open" href={PANEL}>Open Editorial →</a>
      </header>
      {kinds.length > 0 && (
        <div className="ea-counts">
          {kinds.map((k) => (
            <span className="ea-count" data-tone={tone[k]} key={k}>
              <span className="ea-dot" aria-hidden="true" />
              <strong>{counts[k]}</strong> {COUNT_LABEL[k]}
            </span>
          ))}
        </div>
      )}
      {error ? (
        <p className="ea-error">{error}</p>
      ) : shown.length === 0 ? (
        <p className="ea-empty">{loading ? "Loading…" : "Nothing needs attention."}</p>
      ) : (
        <ul>
          {shown.map((e) => (
            <li key={`${e.kind}:${e.release_id || e.item_id || e.brand_id}`}>
              <a className="ea-row" href={entryLink(e)} data-tone={tone[e.kind]}
                style={brandOf(e.brand_id)?.color ? ({ "--ea-brand": brandOf(e.brand_id)?.color } as Record<string, string>) : undefined}
                title={[e.label, e.title, e.channel, e.message].filter(Boolean).join(" · ")}>
                <span className="ea-mark" aria-hidden="true" />
                <span style={{ minWidth: 0 }}>
                  <span className="ea-line">
                    {e.kind === "gap" && brandLogo(brandOf(e.brand_id), props.projectId || "") && (
                      <img className="ea-logo" src={brandLogo(brandOf(e.brand_id), props.projectId || "")} alt="" loading="lazy" />
                    )}
                    <span className="ea-title">{e.title || "Untitled"}</span>
                    {e.at && <span className="ea-when">{whenLabel(e.at)}</span>}
                  </span>
                  <span className="ea-meta" style={{ display: "block" }}>
                    <span className="ea-label">{e.label}</span>
                    {[e.channel, e.message !== e.label ? e.message : "", e.kind !== "gap" ? brandName(e.brand_id) : ""]
                      .filter(Boolean).map((part) => ` · ${part}`).join("")}
                  </span>
                </span>
              </a>
            </li>
          ))}
        </ul>
      )}
      {entries.length > shown.length && (
        <p className="ea-more">{entries.length - shown.length} more in Editorial</p>
      )}
    </section>
  );
}
