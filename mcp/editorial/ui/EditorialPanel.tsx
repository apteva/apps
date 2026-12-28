import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type ButtonHTMLAttributes,
} from "react";
import {
  brandLogo,
  coverOf,
  MAX_CHANNEL_MEDIA,
  MAX_POST_MEDIA,
  MediaEditor,
  MediaIcon,
  MediaScope,
  MediaThumb,
  PostThumb,
  mediaStyles,
  StoragePicker,
  uploadMedia,
  useMediaScope,
  writableMedia,
  type MediaEntry,
} from "./EditorialMedia";
import { AppIcon, Avatar } from "@apteva/ui-kit";
import { badgeStyles, DestinationBadges, StatusBadge as Pill } from "./EditorialBadges";

type Props = { appName: string; installId: number; projectId: string };
type Brand = {
  id: string;
  name: string;
  color: string;
  logo_url: string;
  // A Storage file used as the logo. Wins over logo_url when set.
  logo_storage_file_id?: number;
  social_account_ids: number[];
  campaign_ids: number[];
  persona_id?: number;
  operating_profile?: Record<string, any>;
};
type Settings = {
  brands: Brand[];
  statuses: string[];
  formats: string[];
  channels: string[];
  timezone?: string;
  due_time?: string;
  revision: number;
};
type Item = {
  brand_id: string;
  id: number;
  revision: number;
  title: string;
  body: string;
  format: string;
  status: string;
  owner: string;
  deadline: string;
  planned_at: string;
  approval: string;
  reviewer: string;
  campaign: string;
  sources: string[];
  attachments: string[];
  tags: string[];
  fields: Record<string, unknown>;
  archived: boolean;
  // Computed by the server: where the post's channels stand.
  delivery?: { state: string; label: string };
  // Computed by the server: the item's own date, else its earliest release date.
  effective_planned_at?: string;
  // Optional media. Reads also list attachments as entries marked
  // from_attachments; cover and hints are read-only.
  media?: MediaEntry[];
  cover?: MediaEntry;
  hints?: string[];
};
type Release = {
  id: number;
  revision: number;
  item_id: number;
  channel: string;
  planned_at: string;
  published_at: string;
  url: string;
  status: string;
  notes: string;
  app: string;
  external_id: number;
  results: Record<string, unknown>;
  synced_at: string;
  archived: boolean;
  // "item" when planned_at is inherited from the post, "release" for its own date.
  planned_at_source?: string;
  error?: string;
  warnings?: string[];
  // Empty or absent: the channel uses the post's media.
  media?: MediaEntry[];
};
type History = {
  id: number;
  action: string;
  created_at: string;
  snapshot: unknown;
};
type API = (path: string, method?: string, body?: unknown) => Promise<any>;
export type View = "calendar" | "board" | "list" | "settings";
// Content and Backlog merged into List in 0.7.0; old links still land somewhere useful.
export const panelView = (v: string | null | undefined): View =>
  v === "board" || v === "list" || v === "settings"
    ? v
    : v === "content" || v === "backlog"
      ? "list"
      : "calendar";
const approvalStates = [
  "not_required",
  "pending",
  "approved",
  "changes_requested",
];
const itemKeys = [
  "brand_id",
  "title",
  "body",
  "format",
  "status",
  "owner",
  "deadline",
  "planned_at",
  "approval",
  "reviewer",
  "campaign",
  "sources",
  "attachments",
  "tags",
  "fields",
  "archived",
  "media",
] as const;
const releaseKeys = [
  "channel",
  "planned_at",
  "published_at",
  "url",
  "status",
  "notes",
  "app",
  "external_id",
  "results",
  "archived",
  "media",
] as const;
const label = (s: string) =>
  s.replaceAll("_", " ").replace(/^./, (c) => c.toUpperCase());
const dateKey = (d: Date) =>
  `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
const day = (s: string) =>
  !s ? "" : /^\d{4}-\d{2}-\d{2}$/.test(s) ? s : dateKey(new Date(s));
const shortDate = (s: string) =>
  s
    ? new Date(day(s) + "T12:00:00").toLocaleDateString(undefined, {
        month: "short",
        day: "numeric",
      })
    : "—";
const lines = (s: string) =>
  s
    .split("\n")
    .map((v) => v.trim())
    .filter(Boolean);
const split = (s: string) =>
  s
    .split(/[,\n]/)
    .map((v) => v.trim())
    .filter(Boolean);
const blank = (s: Settings): Item => ({
  id: 0,
  revision: 0,
  title: "",
  body: "",
  format: s.formats[0],
  status: s.statuses[0],
  owner: "",
  deadline: "",
  planned_at: "",
  approval: "not_required",
  reviewer: "",
  brand_id: "",
  campaign: "",
  sources: [],
  attachments: [],
  tags: [],
  fields: {},
  archived: false,
});
const blankRelease = (id: number, channel: string): Release => ({
  id: 0,
  revision: 0,
  item_id: id,
  channel,
  planned_at: "",
  published_at: "",
  url: "",
  status: "planned",
  notes: "",
  app: "",
  external_id: 0,
  results: {},
  synced_at: "",
  archived: false,
});
const pick = <T extends object>(value: T, keys: readonly (keyof T)[]) =>
  Object.fromEntries(keys.map((k) => [k, value[k]]));

// Compares stored values whatever their key order, so a server round trip of a
// custom-field object never reads as an edit.
const stable = (v: unknown): string =>
  JSON.stringify(v, (_, x) =>
    x && typeof x === "object" && !Array.isArray(x)
      ? Object.fromEntries(Object.entries(x).sort(([a], [b]) => (a < b ? -1 : 1)))
      : x,
  ) ?? "";
type Values = Record<string, unknown>;
// Three-way merge of an open form with a newer server version. Fields only one
// side changed merge by themselves; a field both changed differently is a
// conflict and keeps the user's value until they choose.
export function mergeEdits(base: Values, mine: Values, theirs: Values, keys: readonly string[]) {
  const values: Values = {};
  const conflicts: string[] = [];
  for (const k of keys) {
    const edited = stable(mine[k]) !== stable(base[k]);
    values[k] = edited ? mine[k] : theirs[k];
    if (edited && stable(theirs[k]) !== stable(base[k]) && stable(theirs[k]) !== stable(mine[k]))
      conflicts.push(k);
  }
  return { values, conflicts };
}

type Dated = { planned_at: string; effective_planned_at?: string };
type ChannelRelease = Pick<Release, "item_id" | "channel" | "planned_at" | "status" | "archived">;
// Topics that change what the panel shows. Due and ready signals do not.
const changeTopic = /^(content\.(created|updated|archived|restored|published)|release\.(created|updated|refreshed)|settings\.updated)$/;
type AppEvent = { topic: string; seq: number; data?: Record<string, unknown> };
// The dashboard shares one event stream per app and project between panels.
// Outside it, the panel opens its own.
function useAppEvents(app: string, projectId: string, onEvent: (e: AppEvent) => void) {
  const handler = useRef(onEvent);
  handler.current = onEvent;
  useEffect(() => {
    if (!app || !projectId) return;
    const receive = (e: AppEvent) => handler.current(e);
    const shared = (globalThis as any).window?.__aptevaAppEvents;
    if (shared) return shared.subscribe(app, projectId, receive) as () => void;
    if (typeof EventSource === "undefined") return;
    let last = 0,
      stopped = false,
      source: EventSource,
      timer: ReturnType<typeof setTimeout> | undefined;
    const connect = () => {
      if (stopped) return;
      source = new EventSource(
        `/api/app-events/${encodeURIComponent(app)}?project_id=${encodeURIComponent(projectId)}${last ? `&since=${last}` : ""}`,
        { withCredentials: true },
      );
      source.onmessage = (m) => {
        try {
          const e = JSON.parse(m.data) as AppEvent;
          if (e.seq <= last) return;
          last = e.seq;
          receive(e);
        } catch {
          // Not an event; the next one may be.
        }
      };
      source.onerror = () => {
        if (source.readyState !== EventSource.CLOSED) return;
        clearTimeout(timer);
        timer = setTimeout(connect, 2000);
      };
    };
    connect();
    return () => {
      stopped = true;
      clearTimeout(timer);
      source.close();
    };
  }, [app, projectId]);
}

const NARROW = "(max-width: 640px)";
const isNarrow = () => typeof matchMedia === "function" && matchMedia(NARROW).matches;
function useNarrow() {
  const [narrow, setNarrow] = useState(isNarrow);
  useEffect(() => {
    if (typeof matchMedia !== "function") return;
    const query = matchMedia(NARROW);
    const update = () => setNarrow(query.matches);
    query.addEventListener("change", update);
    return () => query.removeEventListener("change", update);
  }, []);
  return narrow;
}
// Posts shown per calendar day before "+N more".
const DAY_LIMIT = 4;

const listColumns = [
  ["title", "Content"],
  ["brand", "Brand"],
  ["status", "Status"],
  ["owner", "Owner"],
  ["deadline", "Deadline"],
  ["planned", "Publication"],
  ["approval", "Approval"],
] as const;
export type SortKey = (typeof listColumns)[number][0];
export type Sort = { key: SortKey; down: boolean };
type Sortable = Pick<Item, "id" | "title" | "brand_id" | "status" | "owner" | "deadline" | "planned_at" | "approval" | "effective_planned_at">;
// Statuses sort in workflow order. Empty values come last either way round.
export function sortItems<I extends Sortable>(items: I[], sort: Sort | null, statuses: string[], brands: { id: string; name: string }[]) {
  if (!sort) return items;
  const names = new Map(brands.map((b) => [b.id, b.name]));
  const value = (i: I): string | number => {
    switch (sort.key) {
      case "title":
        return i.title;
      case "brand":
        return names.get(i.brand_id) || "";
      case "status":
        return statuses.indexOf(i.status);
      case "owner":
        return i.owner;
      case "deadline":
        return i.deadline ? Date.parse(i.deadline) : "";
      case "planned":
        return effectiveDate(i) ? Date.parse(effectiveDate(i)) : "";
      case "approval":
        return i.approval === "not_required" ? "" : approvalStates.indexOf(i.approval);
    }
  };
  return items
    .map((i) => ({ i, v: value(i) }))
    .sort((a, b) => {
      if (a.v === "" || b.v === "") return a.v === b.v ? 0 : a.v === "" ? 1 : -1;
      const order = typeof a.v === "number" ? a.v - (b.v as number) : a.v.localeCompare(String(b.v));
      return sort.down ? -order : order;
    })
    .map((x) => x.i);
}

// The date a post actually lands on. Older servers don't send the computed
// field, so fall back to the item's own date.
export const effectiveDate = (i: Dated) => i.effective_planned_at || i.planned_at || "";
export const isUnscheduled = (i: Dated & { id: number }, releases: ChannelRelease[]) =>
  !effectiveDate(i) && !releases.some((r) => r.item_id === i.id && !r.archived && r.planned_at);

export type CalendarEntry<I, R> =
  | { kind: "post"; item: I; releases: R[] }
  | { kind: "part"; item: I; releases: R[] };
// One entry per post per day: the post plus every release landing the same day.
// A release on another day becomes its own "part of" entry on that day, grouped
// per item so two channels going out together read as one line.
export function calendarEntries<I extends Dated & { id: number; deadline?: string }, R extends ChannelRelease>(
  items: I[],
  releases: R[],
  field: "planned_at" | "deadline",
) {
  const out = new Map<string, CalendarEntry<I, R>[]>();
  const push = (key: string, e: CalendarEntry<I, R>) => {
    if (!key) return;
    const list = out.get(key) || [];
    list.push(e);
    out.set(key, list);
  };
  const posts = new Map<number, { key: string; entry: CalendarEntry<I, R> }>();
  for (const item of items) {
    const key = day(field === "deadline" ? item.deadline || "" : effectiveDate(item));
    const entry: CalendarEntry<I, R> = { kind: "post", item, releases: [] };
    posts.set(item.id, { key, entry });
    push(key, entry);
  }
  if (field !== "planned_at") return out;
  const parts = new Map<string, CalendarEntry<I, R>>();
  for (const r of releases) {
    const post = posts.get(r.item_id);
    const key = day(r.planned_at);
    if (!post || r.archived || !key) continue;
    if (post.key === key) {
      post.entry.releases.push(r);
      continue;
    }
    const id = `${r.item_id}:${key}`;
    const part = parts.get(id);
    if (part) part.releases.push(r);
    else {
      const entry: CalendarEntry<I, R> = { kind: "part", item: post.entry.item, releases: [r] };
      parts.set(id, entry);
      push(key, entry);
    }
  }
  return out;
}

const releaseTones: Record<string, string> = {
  published: "success",
  scheduled: "info",
  failed: "error",
  cancelled: "dim",
};
export const releaseTone = (status: string) => releaseTones[status] || "neutral";
function ChannelChips({ releases, compact = false }: { releases?: readonly ChannelRelease[]; compact?: boolean }) {
  const active = (releases || []).filter((r) => !r.archived && r.channel.trim());
  if (!active.length) return null;
  return (
    <span className={`channel-chips ${compact ? "compact" : ""}`}>
      {active.map((r, n) => (
        <span className="channel-chip" key={n} data-tone={releaseTone(r.status)} title={`${r.channel} · ${label(r.status)}`}>
          <DestinationBadges channels={[r.channel]} />
          <span className="state-dot" aria-label={label(r.status)} />
        </span>
      ))}
    </span>
  );
}

// Says how far delivery got, only when the status does not already say it.
const deliveryTones: Record<string, string> = { failed: "error", partial: "info", scheduled: "info", published: "success" };
export function DeliveryLabel({ item }: { item: Pick<Item, "status" | "delivery"> }) {
  const d = item.delivery;
  if (!d || d.state === "planned" || d.label.toLowerCase() === item.status.toLowerCase()) return null;
  return (
    <span className="delivery" data-tone={deliveryTones[d.state]}>
      {d.label}
    </span>
  );
}

// Results keys Editorial understands. Everything else is shown read-only and
// never written back from the panel.
const knownResultKeys = new Set(["execution", "social_delivery", "social", "campaigns", "metrics"]);
type Row = { key: string; value: string };
const show = (v: unknown) =>
  v === null || v === undefined ? "—" : typeof v === "object" ? JSON.stringify(v) : String(v);
const isObject = (v: unknown): v is Record<string, unknown> =>
  !!v && typeof v === "object" && !Array.isArray(v);
export function readableResults(results: Record<string, unknown> = {}) {
  const social = isObject(results.social_delivery)
    ? results.social_delivery
    : isObject(results.social)
      ? results.social
      : null;
  const socialRows: Row[] = social
    ? (["status", "published_at", "url"] as const)
        .filter((k) => social[k] !== undefined && social[k] !== "")
        .map((k) => ({ key: k, value: show(social[k]) }))
    : [];
  const campaignRows: Row[] = [];
  if (isObject(results.campaigns)) {
    for (const [k, v] of Object.entries(results.campaigns)) {
      if (isObject(v) && (k === "stats" || k === "metrics"))
        for (const [sk, sv] of Object.entries(v)) campaignRows.push({ key: sk, value: show(sv) });
      else campaignRows.push({ key: k, value: show(v) });
    }
  }
  const metrics: Row[] = isObject(results.metrics)
    ? Object.entries(results.metrics).map(([key, v]) => ({ key, value: typeof v === "string" ? v : JSON.stringify(v) }))
    : [];
  const execution = results.execution;
  const executionCount = Array.isArray(execution)
    ? execution.length
    : isObject(execution)
      ? Object.keys(execution).length
      : execution === undefined
        ? 0
        : 1;
  const other = Object.fromEntries(Object.entries(results).filter(([k]) => !knownResultKeys.has(k)));
  return { socialRows, campaignRows, metrics, execution, executionCount, other };
}
const metricValue = (v: string): unknown => {
  const t = v.trim();
  if (t === "") return "";
  const n = Number(t);
  return Number.isFinite(n) && /^-?\d/.test(t) ? n : v;
};

// Panels are independently bundled. Use the host's runtime tokens directly,
// matching CRM/Social without requiring new Tailwind utilities in the host build.
const styles = `
.editorial .editorial-event-title{display:block;font-weight:600;overflow-wrap:anywhere}
.editorial .editorial-event-meta{display:flex;flex-wrap:wrap;align-items:center;gap:4px;margin:4px 0}
.editorial .editorial-event-detail{display:flex;flex-wrap:wrap;align-items:center;gap:2px 5px}
.editorial .editorial-event-meta .multiple .ed-destination-name{position:absolute;clip-path:inset(50%);width:1px;height:1px}
.editorial .editorial-event-meta .ed-status{max-width:100%;overflow:hidden}
.editorial .editorial-event-meta .ed-status-name{overflow:hidden;text-overflow:ellipsis}
.editorial{height:100%;min-height:0;position:relative;display:flex;flex-direction:column;background:var(--bg);color:var(--text);font-family:inherit;font-size:12px;line-height:1.5}
.editorial *{box-sizing:border-box}.editorial button,.editorial input,.editorial select,.editorial textarea{font:inherit;color:inherit}.editorial button{cursor:pointer}.editorial button:disabled{opacity:.45;cursor:default}.editorial h1,.editorial h2,.editorial h3,.editorial p{margin:0}.editorial h1,.editorial h2{font-size:14px;font-weight:600}.editorial h3{font-size:12px;font-weight:600}.editorial a{color:var(--accent)}.editorial :focus-visible{outline:2px solid var(--accent);outline-offset:2px}.editorial .muted{color:var(--text-muted)}.editorial .dim{color:var(--text-dim)}.editorial .small{font-size:11px}.editorial .row{display:flex;align-items:center;gap:8px}.editorial .wrap{flex-wrap:wrap}.editorial .between{justify-content:space-between}.editorial .grow{flex:1;min-width:0}.editorial .truncate{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.editorial .shell-header{display:flex;align-items:center;gap:12px;min-height:45px;padding:0 16px;border-bottom:1px solid var(--border);flex-shrink:0}.editorial .identity{display:flex;gap:7px;align-items:center;font-weight:600}.editorial .identity-divider{height:20px;width:1px;background:var(--border)}.editorial .tabs{display:flex;align-self:stretch;gap:4px;align-items:stretch}.editorial .tab{padding:10px 12px 8px;border:0;border-bottom:2px solid transparent;background:transparent;color:var(--text-muted);white-space:nowrap}.editorial .tab:hover{color:var(--text);background:var(--bg-hover)}.editorial .tab.selected{color:var(--accent);border-bottom-color:var(--accent)}.editorial .actions{margin-left:auto;display:flex;align-items:center;gap:8px}.editorial .button{border:1px solid var(--border);border-radius:4px;background:transparent;padding:5px 10px;white-space:nowrap}.editorial .button:hover{background:var(--bg-hover)}.editorial .primary{background:var(--accent);color:var(--bg);border-color:transparent;font-weight:600}.editorial .primary:hover{background:var(--accent-hover)}.editorial .quiet{border-color:transparent;color:var(--text-muted)}.editorial .link-button{padding:0;border:0;background:transparent;color:var(--accent);text-align:left}.editorial .icon-button{width:28px;height:28px;display:inline-flex;align-items:center;justify-content:center;padding:0}.editorial .toolbar{display:flex;gap:8px;align-items:center;flex-wrap:wrap;padding:10px 16px;border-bottom:1px solid var(--border);flex-shrink:0}.editorial .search{width:230px}.editorial input,.editorial select,.editorial textarea{min-width:0;max-width:100%;background:var(--bg-input);border:1px solid var(--border);border-radius:4px;padding:6px 8px;color:var(--text)}.editorial input::placeholder,.editorial textarea::placeholder{color:var(--text-dim)}.editorial textarea{resize:vertical}.editorial .summary{display:flex;gap:16px;align-items:center;padding:7px 16px;border-bottom:1px solid var(--border);color:var(--text-muted);font-size:11px}.editorial .summary strong{color:var(--text);font-weight:500}.editorial .workspace{display:flex;flex:1;min-height:0;overflow:hidden}.editorial .main{flex:1;min-width:0;overflow:auto}.editorial .pad{padding:16px}.editorial .pill{display:inline-flex;align-items:center;border-radius:4px;padding:2px 6px;font-size:10px;white-space:nowrap;background:var(--bg-hover);color:var(--text-muted)}.editorial .error{padding:8px 12px;border:1px solid color-mix(in srgb,var(--error) 40%,var(--border));background:color-mix(in srgb,var(--error) 8%,var(--bg));color:var(--error);margin:10px 16px;border-radius:4px}.editorial .empty{display:flex;align-items:center;justify-content:center;flex-direction:column;gap:10px;text-align:center;padding:64px 24px;color:var(--text-muted)}.editorial .empty h2{color:var(--text)}
.editorial .month-header{padding:12px 16px;display:flex;gap:8px;align-items:center;justify-content:space-between;position:sticky;top:0;z-index:1;background:var(--bg);border-bottom:1px solid var(--border)}.editorial .calendar{display:grid;grid-template-columns:repeat(7,minmax(95px,1fr));min-width:665px}.editorial .weekday{padding:7px 10px;font-size:11px;color:var(--text-muted);border-bottom:1px solid var(--border);text-align:right}.editorial .calendar-day{min-height:100px;border-right:1px solid var(--border);border-bottom:1px solid var(--border);padding:6px}.editorial .calendar-day:nth-child(7n){border-right:0}.editorial .outside{background:var(--bg-card);color:var(--text-dim)}.editorial .day-number{display:flex;justify-content:flex-end;margin-bottom:5px}.editorial .day-number span{width:22px;height:22px;display:flex;align-items:center;justify-content:center;border-radius:4px}.editorial .day-number .today{background:var(--accent);color:var(--bg);font-weight:600}.editorial .event{display:block;width:100%;text-align:left;border:1px solid var(--border);border-left:2px solid var(--accent);border-radius:3px;background:var(--bg-card);padding:5px 6px;margin-bottom:4px;font-size:11px}.editorial .event:hover{background:var(--bg-hover)}.editorial .event.release-event{border-left-color:var(--info)}.editorial .event.chosen{outline:1px solid var(--accent)}.editorial .board{display:flex;align-items:flex-start;gap:12px;padding:16px;min-height:100%}.editorial .column{width:240px;min-width:240px}.editorial .column-header{display:flex;justify-content:space-between;align-items:center;margin-bottom:10px;color:var(--text-muted)}.editorial .content-card{border:1px solid var(--border);border-radius:6px;background:var(--bg-card);padding:12px;margin-bottom:8px}.editorial .content-card.chosen{border-color:var(--accent)}.editorial .card-title{display:block;width:100%;text-align:left;border:0;background:transparent;padding:8px 0;color:var(--text);font-weight:500}.editorial .card-footer{display:flex;justify-content:space-between;align-items:center;margin-top:10px;color:var(--text-muted);font-size:11px}.editorial table{width:100%;border-collapse:collapse;white-space:nowrap}.editorial th{text-align:left;font-size:11px;font-weight:500;color:var(--text-muted);background:var(--bg-card);position:sticky;top:0}.editorial th,.editorial td{padding:10px 12px;border-bottom:1px solid var(--border)}.editorial tbody tr:hover{background:var(--bg-hover)}.editorial tr.chosen{background:color-mix(in srgb,var(--accent) 8%,var(--bg))}.editorial .record-title{border:0;background:transparent;text-align:left;padding:0;font-weight:500;max-width:340px;display:block;color:var(--text)}
.editorial .inspector{width:440px;max-width:100%;flex-shrink:0;border-left:1px solid var(--border);display:flex;flex-direction:column;min-height:0;background:var(--bg)}.editorial .inspector-header{padding:12px 16px;border-bottom:1px solid var(--border)}.editorial .inspector-title{width:100%;font-size:16px;font-weight:600;margin-top:10px}.editorial .inspector-tabs{display:flex;gap:2px;padding:0 12px;border-bottom:1px solid var(--border)}.editorial .inspector-body{flex:1;overflow:auto;padding:16px}.editorial .inspector-footer{padding:10px 16px;border-top:1px solid var(--border);display:flex;align-items:center;justify-content:space-between;gap:8px;background:var(--bg-card)}.editorial .field{display:flex;flex-direction:column;gap:5px;font-size:11px;color:var(--text-muted);min-width:0}.editorial .field input,.editorial .field select,.editorial .field textarea{color:var(--text);font-size:12px}.editorial .fields{display:grid;grid-template-columns:1fr 1fr;gap:12px}.editorial .wide{grid-column:1/-1}.editorial .stack{display:flex;flex-direction:column;gap:14px}.editorial .section{padding-top:16px;margin-top:16px;border-top:1px solid var(--border)}.editorial .brief{width:100%;min-height:260px;line-height:1.7}.editorial .key-value{display:grid;grid-template-columns:1fr 1.4fr 28px;gap:6px}.editorial .release-form{padding:12px;border-top:1px solid var(--border)}.editorial .history-row{padding:10px 0;border-bottom:1px solid var(--border)}.editorial .history-row summary{cursor:pointer}.editorial pre{font-size:11px;white-space:pre-wrap;word-break:break-word;color:var(--text-muted);padding:8px;background:var(--bg-input);border-radius:4px}.editorial .settings{padding:24px;max-width:900px;margin:auto}.editorial .settings-section{display:grid;grid-template-columns:220px 1fr;gap:24px;padding:20px 0;border-bottom:1px solid var(--border)}.editorial .settings-section textarea{width:100%}.editorial .connection{display:flex;justify-content:space-between;align-items:center;padding:10px 0;border-bottom:1px solid var(--border)}.editorial .date-picker{border:1px solid var(--border);border-radius:4px;padding:8px;margin-top:5px;background:var(--bg-card)}.editorial .date-grid{display:grid;grid-template-columns:repeat(7,1fr);gap:2px;margin-top:6px}.editorial .date-cell{border:0;background:transparent;padding:5px 0;text-align:center;border-radius:3px;font-size:11px}.editorial .date-cell:hover{background:var(--bg-hover)}.editorial .date-cell.selected{background:var(--accent);color:var(--bg)}.editorial .discard{padding:12px;background:var(--bg-card);border-bottom:1px solid var(--border)}
.editorial .column{align-self:stretch;border-radius:6px}.editorial .column.drop{outline:2px dashed var(--accent);outline-offset:4px}.editorial .content-card[draggable=true]{cursor:grab}.editorial .card-move{width:100%;margin-top:8px;padding:3px 6px}.editorial .day-more{padding:2px 6px}.editorial .agenda{padding:12px 16px}.editorial .agenda section{margin-bottom:16px}.editorial .agenda h3{margin-bottom:6px;color:var(--text-muted)}.editorial .agenda h3.today{color:var(--accent)}.editorial .sort{border:0;background:transparent;padding:0;color:inherit;font-weight:inherit}.editorial .sort:hover{color:var(--text)}.editorial th[aria-sort=ascending] .sort::after{content:" ↑"}.editorial th[aria-sort=descending] .sort::after{content:" ↓"}.editorial .bulk{flex-wrap:wrap;background:var(--bg-card)}
@media(max-width:640px){.editorial .content-list :is(th,td):is(:nth-child(3),:nth-child(5),:nth-child(6),:nth-child(8)){display:none}.editorial .content-list :is(th,td){padding:10px 8px}.editorial .content-list td:nth-child(2),.editorial .content-list .record-title{white-space:normal}.editorial .month-header{flex-wrap:wrap}}
.editorial .delivery{font-size:11px;color:var(--text-muted)}.editorial .delivery[data-tone=error]{color:var(--error)}.editorial .delivery[data-tone=info]{color:var(--info)}.editorial .delivery[data-tone=success]{color:var(--success)}
.editorial .channel-chips{display:inline-flex;flex-wrap:wrap;align-items:center;gap:4px;min-width:0}.editorial .channel-chip{display:inline-flex;align-items:center;gap:3px;--tone:var(--text-muted)}.editorial .channel-chip[data-tone=success]{--tone:var(--success)}.editorial .channel-chip[data-tone=info]{--tone:var(--info)}.editorial .channel-chip[data-tone=error]{--tone:var(--error)}.editorial .channel-chip[data-tone=dim]{--tone:var(--text-dim);opacity:.6}.editorial .state-dot{width:6px;height:6px;border-radius:50%;background:var(--tone);flex:none}.editorial .channel-chips.compact .ed-destination-name{position:absolute;clip-path:inset(50%);width:1px;height:1px}.editorial .event.part-event{border-left-color:var(--info);border-style:dashed;border-left-style:solid}.editorial .event .part-of{display:block;color:var(--text-muted);overflow-wrap:anywhere}.editorial .list-head{display:flex;align-items:center;gap:10px;padding:10px 16px;border-bottom:1px solid var(--border)}.editorial .toggle{display:inline-flex;align-items:center;gap:6px;border:1px solid var(--border);border-radius:4px;padding:4px 9px;background:transparent;color:var(--text-muted)}.editorial .toggle[aria-pressed=true]{color:var(--accent);border-color:var(--accent);background:color-mix(in srgb,var(--accent) 8%,var(--bg))}.editorial .calendar-foot{padding:12px 16px;border-top:1px solid var(--border);display:flex;align-items:center;gap:10px}.editorial .channel-line{border:1px solid var(--border);border-radius:5px;background:var(--bg-card);margin-top:8px}.editorial .channel-line-main{display:flex;align-items:center;gap:8px;padding:9px 10px;flex-wrap:wrap}.editorial .channel-line-error{padding:0 10px 9px;color:var(--error);font-size:11px;overflow-wrap:anywhere}.editorial .channel-line .release-form{border-top:1px solid var(--border)}.editorial .quick-picks{display:flex;flex-wrap:wrap;gap:6px;margin-top:10px;padding:10px;border:1px dashed var(--border);border-radius:5px}.editorial .readout{display:grid;grid-template-columns:minmax(90px,auto) 1fr;gap:3px 12px;font-size:11px}.editorial .readout dt{color:var(--text-muted)}.editorial .readout dd{margin:0;overflow-wrap:anywhere}.editorial .result-block{border-top:1px solid var(--border);padding-top:10px}.editorial .result-block summary{cursor:pointer;color:var(--text-muted)}.editorial .note{padding:7px 10px;border-radius:4px;border:1px solid color-mix(in srgb,var(--warn) 40%,var(--border));background:color-mix(in srgb,var(--warn) 8%,var(--bg));font-size:11px}.editorial .more-details{margin-top:16px;border-top:1px solid var(--border);padding-top:12px}.editorial .more-details>summary{cursor:pointer;font-weight:600}.editorial .follow{display:flex;align-items:center;gap:6px;font-size:11px;color:var(--text-muted)}
@media(max-width:1000px){.editorial .identity span.app-title{display:none}.editorial .shell-header{gap:6px;padding:0 12px}.editorial .tab{padding-left:8px;padding-right:8px}.editorial .inspector{width:380px}}@media(max-width:760px){.editorial .shell-header{flex-wrap:wrap;padding:8px 12px}.editorial .tabs{order:3;width:100%;overflow:auto}.editorial .identity span.app-title{display:inline}.editorial .identity-divider{display:none}.editorial .inspector{position:absolute;right:0;top:0;bottom:0;z-index:5;width:min(440px,100%);box-shadow:-12px 0 24px var(--bg-overlay)}.editorial .settings-section{grid-template-columns:1fr;gap:10px}.editorial .toolbar .search{width:100%}}
`;
function Button({
  children,
  primary = false,
  quiet = false,
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  primary?: boolean;
  quiet?: boolean;
}) {
  return (
    <button
      type="button"
      {...props}
      className={`button ${primary ? "primary" : ""} ${quiet ? "quiet" : ""} ${props.className || ""}`}
    >
      {children}
    </button>
  );
}
function Field({
  name,
  children,
  wide = false,
}: {
  name: string;
  children: ReactNode;
  wide?: boolean;
}) {
  return (
    <label className={`field ${wide ? "wide" : ""}`}>
      {name}
      {children}
    </label>
  );
}
function Owner({ name }: { name: string }) {
  return (
    <span className="row small muted">
      {name && <Avatar name={name} size={18} />}
      <span>{name || "Unassigned"}</span>
    </span>
  );
}
function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="empty">
      <h2>{title}</h2>
      {children}
    </div>
  );
}
export default function EditorialPanel(props: Props) {
  return <Planner key={`${props.installId}:${props.projectId}`} {...props} />;
}
const query = (key: string) =>
  typeof location === "undefined" ? null : new URLSearchParams(location.search).get(key);
type InspectorTab = "post" | "channels" | "media" | "history";
function Planner({ appName, installId, projectId }: Props) {
  const [items, setItems] = useState<Item[]>([]),
    [releases, setReleases] = useState<Release[]>([]),
    [settings, setSettings] = useState<Settings | null>(null);
  const [view, setView] = useState<View>(() =>
      panelView(query("view") || (isNarrow() ? "list" : "")),
    ),
    [onlyUnscheduled, setOnlyUnscheduled] = useState(false),
    [selected, setSelected] = useState<Item | null>(null),
    [loading, setLoading] = useState(true),
    [error, setError] = useState("");
  const [q, setQ] = useState(""),
    [status, setStatus] = useState(""),
    [format, setFormat] = useState(""),
    [owner, setOwner] = useState(""),
    [approval, setApproval] = useState(""),
    [campaign, setCampaign] = useState(""),
    [brand, setBrand] = useState(""),
    [archived, setArchived] = useState(false),
    [more, setMore] = useState(false);
  const [month, setMonth] = useState(
      () => new Date(new Date().getFullYear(), new Date().getMonth(), 1),
    ),
    [dateField, setDateField] = useState<"planned_at" | "deadline">(
      "planned_at",
    );
  const [editorReset, setEditorReset] = useState(0);
  // A link may name the post to open: ?item=12&tab=channels.
  const linked = useRef(Number(query("item")) || 0);
  const [reread, setReread] = useState(0);
  const [sort, setSort] = useState<Sort | null>(null),
    [chosen, setChosen] = useState<ReadonlySet<number>>(new Set()),
    [dropOn, setDropOn] = useState(""),
    [note, setNote] = useState("");
  const dragged = useRef(0);
  const seq = useRef(0),
    dirty = useRef(false),
    [pendingSelection, setPendingSelection] = useState<{
      item: Item | null;
    } | null>(null);
  const api: API = useCallback(
    async (path, method = "GET", body) => {
      if (!projectId) throw new Error("Choose a project first.");
      const params = new URLSearchParams({ project_id: projectId });
      if (installId) params.set("install_id", String(installId));
      const res = await fetch(
        `/api/apps/${encodeURIComponent(appName || "editorial")}${path}${path.includes("?") ? "&" : "?"}${params}`,
        {
          method,
          credentials: "same-origin",
          headers: body ? { "Content-Type": "application/json" } : undefined,
          body: body ? JSON.stringify(body) : undefined,
        },
      );
      const data = await res.json();
      if (!res.ok)
        throw Object.assign(new Error(data.error || "Request failed"), { status: res.status });
      return data;
    },
    [appName, installId, projectId],
  );
  // One post changed: put it in place instead of reloading every page.
  const touched = useRef(0);
  const upsert = useCallback((item: Item, itsReleases?: Release[]) => {
    touched.current++;
    setItems((all) =>
      all.some((i) => i.id === item.id)
        ? all.map((i) => (i.id === item.id ? item : i))
        : [item, ...all],
    );
    if (itsReleases)
      setReleases((all) => [...all.filter((r) => r.item_id !== item.id), ...itsReleases]);
  }, []);
  const load = useCallback(async (): Promise<void> => {
    const current = ++seq.current;
    const before = touched.current;
    setLoading(true);
    try {
      const [s, first] = await Promise.all([
        api("/settings?profiles=summary"),
        api("/items?archived=all&limit=500"),
      ]);
      const all: Item[] = [...first.items],
        rs: Release[] = [...first.releases];
      for (let offset = all.length; offset < first.total;) {
        const p = await api(`/items?archived=all&limit=500&offset=${offset}`);
        if (!p.items.length) break;
        all.push(...p.items);
        rs.push(...p.releases);
        offset += p.items.length;
      }
      // A save landed while the pages were loading; they may predate it.
      if (seq.current === current && touched.current !== before) return await load();
      if (seq.current === current) {
        setItems(all);
        setReleases(rs);
        setSettings({ ...s, brands: s.brands || [] });
        setBrand((b) =>
          b &&
          b !== "unassigned" &&
          !(s.brands || []).some((x: Brand) => x.id === b)
            ? ""
            : b,
        );
        setError("");
        if (linked.current) {
          const target = all.find((i) => i.id === linked.current);
          linked.current = 0;
          if (target) setSelected(target);
          else setError("The linked content is not in this project.");
        }
      }
    } catch (e) {
      if (seq.current === current) setError((e as Error).message);
    } finally {
      if (seq.current === current) setLoading(false);
    }
  }, [api]);
  useEffect(() => {
    load();
    return () => {
      seq.current++;
    };
  }, [load]);
  // Agents and other people change content while the panel is open. Fetch just
  // what an event names; many at once reload the list.
  const seen = useRef({ items, releases, selected });
  seen.current = { items, releases, selected };
  const changes = useRef(new Set<number>()),
    changesTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(changesTimer.current), []);
  useAppEvents(appName || "editorial", projectId, ({ topic, data = {} }) => {
    if (!changeTopic.test(topic)) return;
    const forRelease = topic.startsWith("release.");
    // Zero stands for the whole list: settings, or an event without an ID.
    const id = topic === "settings.updated" ? 0 : Number(forRelease ? data.item_id : data.id) || 0;
    // The panel's own saves come back as events too; skip what is already here.
    const known = (forRelease ? seen.current.releases : seen.current.items).find((x) => x.id === data.id);
    if (id && known && Number(data.revision) <= known.revision) return;
    changes.current.add(id);
    clearTimeout(changesTimer.current);
    changesTimer.current = setTimeout(async () => {
      const ids = [...changes.current];
      changes.current.clear();
      if (ids.includes(0) || ids.length > 10) {
        await load();
        if (ids.length > 10 || ids.includes(seen.current.selected?.id || -1)) setReread((n) => n + 1);
        return;
      }
      await Promise.all(
        ids.map(async (id) => {
          // The open editor reads its own post, and merges instead of replacing.
          if (id === seen.current.selected?.id) return setReread((n) => n + 1);
          try {
            const d = await api(`/items/${id}?include_history=false`);
            if (d.item) upsert(d.item, d.releases);
          } catch {
            // The next event or Refresh brings it.
          }
        }),
      );
    }, 300);
  });
  const patchItem = async (item: Item, patch: Record<string, unknown>) => {
    try {
      const saved: Item = await api(`/items/${item.id}`, "PATCH", { revision: item.revision, patch });
      upsert(saved);
    } catch (e) {
      if ((e as { status?: number }).status !== 409) throw e;
      const d = await api(`/items/${item.id}?include_history=false`);
      if (d.item) upsert(d.item, d.releases);
      throw new Error("Someone else just changed it. Check the new version and try again.");
    } finally {
      if (item.id === seen.current.selected?.id) setReread((n) => n + 1);
    }
  };
  const move = async (id: number, to: string) => {
    const item = items.find((i) => i.id === id);
    if (!item || item.status === to) return;
    setError("");
    try {
      await patchItem(item, { status: to });
    } catch (e) {
      setError(`${item.title}: ${(e as Error).message}`);
    }
  };
  const bulk = async (targets: Item[], patch: Record<string, unknown>) => {
    setError("");
    setNote("");
    const failed: { item: Item; message: string }[] = [];
    // Five at a time: writes queue on the server anyway.
    for (let n = 0; n < targets.length; n += 5)
      await Promise.all(
        targets.slice(n, n + 5).map((item) =>
          patchItem(item, patch).catch((e) => failed.push({ item, message: (e as Error).message })),
        ),
      );
    const done = targets.length - failed.length;
    if (done) setNote(`${done} changed`);
    // What failed stays selected, ready for another try.
    setChosen(new Set(failed.map((f) => f.item.id)));
    if (failed.length)
      setError(
        `${failed.length} not changed. ${failed.slice(0, 3).map((f) => `${f.item.title}: ${f.message}`).join(" ")}${failed.length > 3 ? ` And ${failed.length - 3} more.` : ""}`,
      );
  };
  // Storage is optional. Without it the panel still takes media links.
  const [storage, setStorage] = useState(false);
  useEffect(() => {
    let off = false;
    api("/integrations")
      .then((x) => !off && setStorage(!!x?.storage))
      .catch(() => {});
    return () => {
      off = true;
    };
  }, [api]);
  const brandList = settings?.brands || [];
  const open = (item: Item | null) => {
    if (item?.id && item.id === selected?.id) return;
    if (dirty.current) {
      setPendingSelection({ item });
      return;
    }
    setSelected(item);
  };
  const filtered = useMemo(
    () =>
      items.filter(
        (i) =>
          i.archived === archived &&
          (!brand ||
            (brand === "unassigned" ? !i.brand_id : i.brand_id === brand)) &&
          (!q ||
            `${i.title} ${i.body} ${i.tags.join(" ")}`
              .toLowerCase()
              .includes(q.toLowerCase())) &&
          (!status || i.status === status) &&
          (!format || i.format === format) &&
          (!owner || i.owner === owner) &&
          (!approval || i.approval === approval) &&
          (!campaign || i.campaign === campaign),
      ),
    [items, archived, q, status, format, owner, approval, campaign, brand],
  );
  const unscheduled = filtered.filter((i) => isUnscheduled(i, releases));
  const listed = useMemo(
    () => sortItems(onlyUnscheduled ? unscheduled : filtered, sort, settings?.statuses || [], brandList),
    [onlyUnscheduled, filtered, releases, sort, settings],
  );
  const picked = listed.filter((i) => chosen.has(i.id));
  const select = (
    name: string,
    value: string,
    set: (v: string) => void,
    values: string[],
  ) => (
    <select
      aria-label={name}
      value={value}
      onChange={(e) => set(e.target.value)}
    >
      <option value="">{name}</option>
      {values.filter(Boolean).map((v) => (
        <option key={v} value={v}>
          {label(v)}
        </option>
      ))}
    </select>
  );
  const iconParams = new URLSearchParams({ project_id: projectId, v: "0.2.0" });
  if (installId) iconParams.set("install_id", String(installId));
  const releasesByItem = useMemo(() => {
    const m = new Map<number, Release[]>();
    for (const r of releases) {
      if (r.archived) continue;
      const list = m.get(r.item_id) || [];
      list.push(r);
      m.set(r.item_id, list);
    }
    return m;
  }, [releases]);
  const card = (i: Item) => {
    const cover = coverOf(i);
    const b = brandOf(brandList, i.brand_id);
    return (
    <article
      key={i.id}
      className={`content-card ${selected?.id === i.id ? "chosen" : ""}`}
      draggable={!i.archived}
      onDragStart={(e) => {
        dragged.current = i.id;
        e.dataTransfer?.setData("text/plain", i.title);
      }}
      onDragEnd={() => {
        dragged.current = 0;
        setDropOn("");
      }}
      style={b ? { borderTop: `3px solid ${b.color || "var(--accent)"}` } : undefined}
    >
      {cover && (
        <button
          type="button"
          className="ed-card-cover"
          aria-label={`Open ${i.title}`}
          onClick={() => open(i)}
          style={{ border: 0, padding: 0, width: "calc(100% + 24px)" }}
        >
          <MediaThumb entry={cover} />
        </button>
      )}
      <div className="row between">
        <span className="dim small">{label(i.format)}</span>
        {(i.approval === "pending" || i.approval === "changes_requested") && (
          <Pill value={i.approval} />
        )}
      </div>
      <button className="card-title" onClick={() => open(i)}>
        {i.title}
      </button>
      <BrandBadge brands={settings?.brands || []} id={i.brand_id} />
      <div style={{ marginTop: 6 }}>
        <ChannelChips releases={releasesByItem.get(i.id)} /> <DeliveryLabel item={i} />
      </div>
      {i.campaign && <p className="small muted truncate">{i.campaign}</p>}
      <div className="card-footer">
        <Owner name={i.owner} />
        <span title={i.deadline}>Due {shortDate(i.deadline)}</span>
      </div>
      {!i.archived && (
        <select
          className="card-move small"
          aria-label={`Status of ${i.title}`}
          value={i.status}
          onChange={(e) => move(i.id, e.target.value)}
        >
          {settings?.statuses.map((s) => (
            <option key={s} value={s}>
              {label(s)}
            </option>
          ))}
        </select>
      )}
    </article>
    );
  };
  const current = brandOf(brandList, brand);
  return (
    <MediaScope.Provider value={{ projectId, storage }}>
    <div className="editorial">
      <style>{badgeStyles + styles + mediaStyles}</style>
      <header className="shell-header">
        <div className="identity">
          <AppIcon
            name="Editorial"
            src={`/api/apps/${encodeURIComponent(appName || "editorial")}/ui/icon.svg?${iconParams}`}
            iconStyle="monochrome"
            size="sm"
            framed={false}
            className="text-accent"
          />
          <span className="app-title">Editorial</span>
        </div>
        <span className="identity-divider" />
        <nav className="tabs" aria-label="Editorial views">
          {(
            ["calendar", "board", "list", "settings"] as View[]
          ).map((v) => (
            <button
              key={v}
              className={`tab ${view === v ? "selected" : ""}`}
              aria-current={view === v ? "page" : undefined}
              onClick={() => setView(v)}
            >
              {label(v)}
            </button>
          ))}
        </nav>
        <div className="actions">
          <Button
            quiet
            onClick={load}
            disabled={loading}
            title="Refresh content"
          >
            Refresh
          </Button>
          <Button
            primary
            disabled={!settings}
            onClick={() =>
              settings &&
              open({
                ...blank(settings),
                brand_id: brand === "unassigned" ? "" : brand,
              })
            }
          >
            + New content
          </Button>
        </div>
      </header>
      {view !== "settings" && (
        <>
          <div className="toolbar">
            {current && (
              <span
                className="ed-swatch"
                aria-hidden="true"
                style={{ background: current.color || "var(--accent)" }}
              />
            )}
            <select
              aria-label="Filter by brand"
              value={brand}
              onChange={(e) => {
                setBrand(e.target.value);
                setCampaign("");
              }}
            >
              <option value="">All brands</option>
              <option value="unassigned">Unassigned</option>
              {brandList.map((b) => (
                <option key={b.id} value={b.id} style={{ color: b.color || undefined }}>
                  {"\u25A0 "}
                  {b.name}
                </option>
              ))}
            </select>
            <input
              className="search"
              aria-label="Search content"
              placeholder="Search content…"
              value={q}
              onChange={(e) => setQ(e.target.value)}
            />
            {select(
              "All statuses",
              status,
              setStatus,
              settings?.statuses || [],
            )}
            {select("All formats", format, setFormat, settings?.formats || [])}
            {select("All owners", owner, setOwner, [
              ...new Set(items.map((i) => i.owner)),
            ])}
            <Button quiet onClick={() => setMore(!more)} aria-expanded={more}>
              Filters{approval || campaign || archived ? " •" : ""}
            </Button>
            {more && (
              <>
                {select("All approvals", approval, setApproval, approvalStates)}
                {select("All campaigns", campaign, setCampaign, [
                  ...new Set(
                    items
                      .filter(
                        (i) =>
                          !brand ||
                          (brand === "unassigned"
                            ? !i.brand_id
                            : i.brand_id === brand),
                      )
                      .map((i) => i.campaign),
                  ),
                ])}
                <select
                  aria-label="Archive filter"
                  value={String(archived)}
                  onChange={(e) => setArchived(e.target.value === "true")}
                >
                  <option value="false">Active content</option>
                  <option value="true">Archived content</option>
                </select>
              </>
            )}
          </div>
          <div className="summary">
            <span>
              <strong>{filtered.length}</strong> items
            </span>
            <span>
              <strong>
                {filtered.filter((i) => i.approval === "pending").length}
              </strong>{" "}
              awaiting approval
            </span>
            <span>
              <strong>{unscheduled.length}</strong> unscheduled
            </span>
            <span className="grow" />
            <span>{loading ? "Loading…" : "Changes saved per item"}</span>
          </div>
        </>
      )}
      {error && (
        <div className="error" role="alert">
          {error}
        </div>
      )}
      <div className="workspace">
        <main className="main" aria-busy={loading}>
          {view === "settings" ? (
            settings && (
              <SettingsLoader api={api} onSaved={load} />
            )
          ) : !items.length && !loading ? (
            <Empty title="Plan your first piece of content">
              <p>Capture an idea, write a brief, and plan its releases.</p>
              <Button
                primary
                disabled={!settings}
                onClick={() =>
                  settings &&
                  open({
                    ...blank(settings),
                    brand_id: brand === "unassigned" ? "" : brand,
                  })
                }
              >
                + Create content
              </Button>
              <p className="small">No connected apps required.</p>
            </Empty>
          ) : (
            <>
              {view === "calendar" && (
                <>
                  <div className="month-header">
                    <div className="row">
                      <Button
                        className="icon-button"
                        aria-label="Previous month"
                        onClick={() =>
                          setMonth(
                            new Date(
                              month.getFullYear(),
                              month.getMonth() - 1,
                              1,
                            ),
                          )
                        }
                      >
                        ‹
                      </Button>
                      <Button
                        className="icon-button"
                        aria-label="Next month"
                        onClick={() =>
                          setMonth(
                            new Date(
                              month.getFullYear(),
                              month.getMonth() + 1,
                              1,
                            ),
                          )
                        }
                      >
                        ›
                      </Button>
                      <h2>
                        {month.toLocaleDateString(undefined, {
                          month: "long",
                          year: "numeric",
                        })}
                      </h2>
                      <Button
                        quiet
                        onClick={() =>
                          setMonth(
                            new Date(
                              new Date().getFullYear(),
                              new Date().getMonth(),
                              1,
                            ),
                          )
                        }
                      >
                        Today
                      </Button>
                    </div>
                    <select
                      aria-label="Calendar dates"
                      value={dateField}
                      onChange={(e) =>
                        setDateField(e.target.value as typeof dateField)
                      }
                    >
                      <option value="planned_at">Publication dates</option>
                      <option value="deadline">Deadlines</option>
                    </select>
                  </div>
                  <Calendar
                    month={month}
                    brands={settings?.brands || []}
                    items={filtered}
                    releases={releases}
                    field={dateField}
                    selected={selected?.id}
                    onOpen={open}
                  />
                  <div className="calendar-foot small muted">
                    {unscheduled.length ? (
                      <>
                        <span>
                          <strong>{unscheduled.length}</strong> without a date
                        </span>
                        <Button
                          quiet
                          onClick={() => {
                            setOnlyUnscheduled(true);
                            setView("list");
                          }}
                        >
                          Show in List
                        </Button>
                      </>
                    ) : (
                      <span>All content in this view has a publication date.</span>
                    )}
                  </div>
                </>
              )}
              {view === "board" && (
                <div className="board">
                  {settings?.statuses.map((s) => (
                    <section
                      className={`column ${dropOn === s ? "drop" : ""}`}
                      key={s}
                      aria-label={label(s)}
                      onDragOver={(e) => {
                        if (!dragged.current) return;
                        e.preventDefault();
                        setDropOn(s);
                      }}
                      onDrop={(e) => {
                        e.preventDefault();
                        const id = dragged.current;
                        dragged.current = 0;
                        setDropOn("");
                        if (id) move(id, s);
                      }}
                    >
                      <div className="column-header">
                        <h3><Pill value={s} /></h3>
                        <span className="pill">
                          {filtered.filter((i) => i.status === s).length}
                        </span>
                      </div>
                      {filtered.filter((i) => i.status === s).map(card)}
                      <Button
                        quiet
                        onClick={() =>
                          settings &&
                          open({
                            ...blank(settings),
                            brand_id: brand === "unassigned" ? "" : brand,
                            status: s,
                          })
                        }
                      >
                        + Add content
                      </Button>
                    </section>
                  ))}
                </div>
              )}
              {view === "list" && (
                <>
                <div className="list-head">
                  <button
                    type="button"
                    className="toggle"
                    aria-pressed={onlyUnscheduled}
                    onClick={() => setOnlyUnscheduled(!onlyUnscheduled)}
                  >
                    Unscheduled
                    <span className="pill">{unscheduled.length}</span>
                  </button>
                  <span className="small muted">
                    {onlyUnscheduled
                      ? "Ideas and posts with no publication or channel date."
                      : "All content matching the filters."}
                  </span>
                </div>
                {(picked.length > 0 || note) && settings && (
                  <BulkBar
                    key={picked.length ? "open" : "done"}
                    items={picked}
                    note={note}
                    settings={settings}
                    onApply={(patch) => bulk(picked, patch)}
                    onClear={() => {
                      setChosen(new Set());
                      setNote("");
                    }}
                  />
                )}
                <table className="content-list">
                  <thead>
                    <tr>
                      <th>
                        <input
                          type="checkbox"
                          aria-label="Select all"
                          checked={listed.length > 0 && picked.length === listed.length}
                          onChange={(e) => {
                            setNote("");
                            setChosen(new Set(e.target.checked ? listed.map((i) => i.id) : []));
                          }}
                        />
                      </th>
                      {listColumns.map(([key, name]) => (
                        <th
                          key={key}
                          aria-sort={sort?.key !== key ? "none" : sort.down ? "descending" : "ascending"}
                        >
                          <button
                            type="button"
                            className="sort"
                            onClick={() =>
                              // First click up, second down, third back to the original order.
                              setSort((x) =>
                                x?.key !== key ? { key, down: false } : x.down ? null : { key, down: true },
                              )
                            }
                          >
                            {name}
                          </button>
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {listed.map((i) => (
                      <tr
                        key={i.id}
                        className={selected?.id === i.id ? "chosen" : ""}
                      >
                        <td style={{ width: 92, paddingRight: 0 }}>
                          <span className="row">
                          <input
                            type="checkbox"
                            aria-label={`Select ${i.title}`}
                            checked={chosen.has(i.id)}
                            onChange={() => {
                              setNote("");
                              setChosen((x) => {
                                const next = new Set(x);
                                if (!next.delete(i.id)) next.add(i.id);
                                return next;
                              });
                            }}
                          />
                          <span className="ed-list-thumb">
                            <PostThumb item={i} color={brandOf(brandList, i.brand_id)?.color} />
                          </span>
                          </span>
                        </td>
                        <td>
                          <button
                            className="record-title truncate"
                            onClick={() => open(i)}
                          >
                            {i.title}
                          </button>
                          <span className="small dim">
                            {label(i.format)}
                            {i.campaign && ` · ${i.campaign}`}
                          </span>
                          <div><ChannelChips releases={releasesByItem.get(i.id)} /> <DeliveryLabel item={i} /></div>
                        </td>
                        <td>
                          <BrandBadge brands={brandList} id={i.brand_id} />
                        </td>
                        <td>
                          <Pill value={i.status} />
                        </td>
                        <td>
                          <Owner name={i.owner} />
                        </td>
                        <td>{shortDate(i.deadline)}</td>
                        <td title={i.planned_at ? "" : "From its earliest channel date"}>
                          {shortDate(effectiveDate(i))}
                        </td>
                        <td>
                          {i.approval === "not_required" ? (
                            <span className="dim">—</span>
                          ) : (
                            <Pill value={i.approval} />
                          )}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
                {onlyUnscheduled && !unscheduled.length && (
                  <Empty title="Nothing unscheduled">
                    <p>Every post here has a publication or channel date.</p>
                  </Empty>
                )}
                </>
              )}
              {!filtered.length &&
                view !== "calendar" && (
                  <Empty title="No matching content">
                    <p>Try changing your filters.</p>
                  </Empty>
                )}
            </>
          )}
        </main>
        {selected && settings && (
          <Inspector
            key={`${selected.id}:${editorReset}`}
            item={selected}
            reread={reread}
            startTab={(selected.id === Number(query("item")) && inspectorTabs.find((t) => t === query("tab"))) || "post"}
            settings={settings}
            api={api}
            dirty={(v) => {
              dirty.current = v;
            }}
            discard={pendingSelection !== null}
            onKeep={() => setPendingSelection(null)}
            onDiscard={() => {
              dirty.current = false;
              setSelected(pendingSelection?.item || null);
              setEditorReset((n) => n + 1);
              setPendingSelection(null);
            }}
            onClose={() => open(null)}
            onSaved={(i) => {
              setSelected(i);
              upsert(i);
            }}
            onDetail={upsert}
          />
        )}
      </div>
    </div>
    </MediaScope.Provider>
  );
}
const inspectorTabs: InspectorTab[] = ["post", "channels", "media", "history"];
const brandOf = (brands: Brand[], id: string) =>
  id ? brands.find((b) => b.id === id) : undefined;
const brandStripe = (brands: Brand[], id: string) => {
  const b = brandOf(brands, id);
  return b?.color ? { borderLeftColor: b.color } : undefined;
};
function Calendar({
  brands,
  month,
  items,
  releases,
  field,
  selected,
  onOpen,
}: {
  brands: Brand[];
  month: Date;
  items: Item[];
  releases: Release[];
  field: "planned_at" | "deadline";
  selected?: number;
  onOpen: (i: Item) => void;
}) {
  const first = new Date(month.getFullYear(), month.getMonth(), 1),
    offset = (first.getDay() + 6) % 7;
  const count =
    Math.ceil(
      (offset +
        new Date(month.getFullYear(), month.getMonth() + 1, 0).getDate()) /
        7,
    ) * 7;
  first.setDate(first.getDate() - offset);
  const entries = useMemo(
    () => calendarEntries(items, releases, field),
    [items, releases, field],
  );
  const narrow = useNarrow();
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());
  const entry = (e: CalendarEntry<Item, Release>) =>
    e.kind === "post" ? (
      <button
        className={`event ${selected === e.item.id ? "chosen" : ""}`}
        key={`i${e.item.id}`}
        onClick={() => onOpen(e.item)}
        style={brandStripe(brands, e.item.brand_id)}
      >
        <span className="ed-event-head">
          <span className="ed-event-thumb">
            <PostThumb item={e.item} color={brandOf(brands, e.item.brand_id)?.color} />
          </span>
          <span className="editorial-event-title">{e.item.title}</span>
        </span>
        <span className="editorial-event-meta">
          <ChannelChips releases={e.releases} compact />
          <Pill value={e.item.status} />
        </span>
        <span className="editorial-event-detail">
          <span className="small dim">{label(e.item.format)}</span>
          <BrandBadge brands={brands} id={e.item.brand_id} />
        </span>
      </button>
    ) : (
      <button
        className={`event part-event ${selected === e.item.id ? "chosen" : ""}`}
        key={`p${e.item.id}`}
        onClick={() => onOpen(e.item)}
        style={brandStripe(brands, e.item.brand_id)}
      >
        <span className="editorial-event-meta">
          <ChannelChips releases={e.releases} compact />
          <span className="small">{e.releases.map((r) => r.channel).join(", ")}</span>
        </span>
        <span className="part-of small">part of {e.item.title}</span>
      </button>
    );
  const days = Array.from({ length: count }, (_, n) => {
    const d = new Date(first);
    d.setDate(d.getDate() + n);
    return d;
  });
  const today = dateKey(new Date());
  // Seven columns do not fit a phone, so there the month is a list of its days.
  if (narrow) {
    const busy = days.filter((d) => d.getMonth() === month.getMonth() && entries.has(dateKey(d)));
    return (
      <div className="agenda">
        {busy.map((d) => (
          <section key={dateKey(d)} aria-label={dateKey(d)}>
            <h3 className={dateKey(d) === today ? "today" : ""}>
              {d.toLocaleDateString(undefined, { weekday: "short", day: "numeric", month: "short" })}
            </h3>
            {entries.get(dateKey(d))!.map(entry)}
          </section>
        ))}
        {!busy.length && <p className="muted">Nothing planned this month.</p>}
      </div>
    );
  }
  return (
    <div style={{ overflowX: "auto" }}>
      <div className="calendar">
        {["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"].map((d) => (
          <div className="weekday" key={d}>
            {d}
          </div>
        ))}
        {days.map((d) => {
          const key = dateKey(d);
          const all = entries.get(key) || [];
          const open = expanded.has(key);
          // One hidden entry would take the same room as the button.
          const hidden = !open && all.length > DAY_LIMIT + 1 ? all.length - DAY_LIMIT : 0;
          return (
            <div
              className={`calendar-day ${d.getMonth() !== month.getMonth() ? "outside" : ""}`}
              key={key}
              aria-label={key}
            >
              <div className="day-number">
                <span className={key === today ? "today" : ""}>{d.getDate()}</span>
              </div>
              {(hidden ? all.slice(0, DAY_LIMIT) : all).map(entry)}
              {(hidden > 0 || (open && all.length > DAY_LIMIT + 1)) && (
                <button
                  className="link-button small day-more"
                  aria-expanded={open}
                  onClick={() =>
                    setExpanded((x) => {
                      const next = new Set(x);
                      if (!next.delete(key)) next.add(key);
                      return next;
                    })
                  }
                >
                  {open ? "Show fewer" : `+${hidden} more`}
                </button>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}
function BulkBar({
  items,
  note,
  settings,
  onApply,
  onClear,
}: {
  items: Item[];
  note: string;
  settings: Settings;
  onApply: (patch: Record<string, unknown>) => Promise<void>;
  onClear: () => void;
}) {
  const [field, setField] = useState(""),
    [value, setValue] = useState(""),
    [reviewer, setReviewer] = useState(""),
    [busy, setBusy] = useState(false);
  const choices: Record<string, [string, string][]> = {
    status: settings.statuses.map((v) => [v, label(v)]),
    brand_id: [["", "Unassigned"], ...settings.brands.map((b) => [b.id, b.name] as [string, string])],
    approval: approvalStates.map((v) => [v, label(v)]),
    archived: [["true", "Archive"], ["false", "Restore"]],
  };
  const options = choices[field];
  const approving = field === "approval" && value === "approved";
  const apply = async () => {
    setBusy(true);
    await onApply(
      field === "archived"
        ? { archived: value === "true" }
        : { [field]: value, ...(approving ? { reviewer: reviewer.trim() } : {}) },
    );
    setBusy(false);
  };
  return (
    <div className="list-head bulk" role="region" aria-label="Change selected content">
      <strong role="status">{items.length ? `${items.length} selected` : note}</strong>
      {items.length > 0 && (
        <>
          <select
            aria-label="What to change"
            value={field}
            disabled={busy}
            onChange={(e) => {
              setField(e.target.value);
              setValue(choices[e.target.value]?.[0][0] ?? "");
            }}
          >
            <option value="">Change…</option>
            <option value="status">Status</option>
            <option value="owner">Owner</option>
            <option value="brand_id">Brand</option>
            <option value="approval">Approval</option>
            <option value="archived">Archive or restore</option>
          </select>
          {options ? (
            <select aria-label="New value" value={value} disabled={busy} onChange={(e) => setValue(e.target.value)}>
              {options.map(([v, name]) => (
                <option key={v} value={v}>
                  {name}
                </option>
              ))}
            </select>
          ) : (
            field && (
              <input
                aria-label="New value"
                placeholder="Owner, or empty for none"
                value={value}
                disabled={busy}
                onChange={(e) => setValue(e.target.value)}
              />
            )
          )}
          {approving && (
            <input
              aria-label="Reviewer"
              placeholder="Reviewer (required)"
              value={reviewer}
              disabled={busy}
              onChange={(e) => setReviewer(e.target.value)}
            />
          )}
          {field && (
            <Button primary disabled={busy || (approving && !reviewer.trim())} onClick={apply}>
              {busy ? "Changing…" : `Apply to ${items.length}`}
            </Button>
          )}
        </>
      )}
      <Button quiet disabled={busy} onClick={onClear}>
        {items.length ? "Clear selection" : "Dismiss"}
      </Button>
    </div>
  );
}
function DateField({
  name,
  value,
  onChange,
}: {
  name: string;
  value: string;
  onChange: (v: string) => void;
}) {
  const [open, setOpen] = useState(false),
    [month, setMonth] = useState(() => {
      const d = value ? new Date(day(value) + "T12:00:00") : new Date();
      return Number.isNaN(d.getTime()) ? new Date() : d;
    });
  const first = new Date(month.getFullYear(), month.getMonth(), 1);
  first.setDate(first.getDate() - ((first.getDay() + 6) % 7));
  return (
    <div>
      <Field name={name}>
        <div className="row">
          <input
            className="grow"
            aria-label={name}
            placeholder="YYYY-MM-DD"
            value={value}
            onChange={(e) => onChange(e.target.value)}
          />
          <Button
            className="icon-button"
            aria-label={`Choose ${name.toLowerCase()} date`}
            aria-expanded={open}
            onClick={() => setOpen(!open)}
          >
            ▦
          </Button>
        </div>
      </Field>
      {open && (
        <div className="date-picker">
          <div className="row between">
            <Button
              quiet
              aria-label={`Previous month for ${name}`}
              onClick={() =>
                setMonth(new Date(month.getFullYear(), month.getMonth() - 1, 1))
              }
            >
              ‹
            </Button>
            <span className="small">
              {month.toLocaleDateString(undefined, {
                month: "short",
                year: "numeric",
              })}
            </span>
            <Button
              quiet
              aria-label={`Next month for ${name}`}
              onClick={() =>
                setMonth(new Date(month.getFullYear(), month.getMonth() + 1, 1))
              }
            >
              ›
            </Button>
          </div>
          <div className="date-grid">
            {["M", "T", "W", "T", "F", "S", "S"].map((d, n) => (
              <span className="date-cell dim" key={n}>
                {d}
              </span>
            ))}
            {Array.from({ length: 42 }, (_, n) => {
              const d = new Date(first);
              d.setDate(d.getDate() + n);
              return (
                <button
                  key={n}
                  className={`date-cell ${dateKey(d) === day(value) ? "selected" : ""} ${d.getMonth() !== month.getMonth() ? "dim" : ""}`}
                  aria-label={dateKey(d)}
                  onClick={() => {
                    onChange(dateKey(d));
                    setOpen(false);
                  }}
                >
                  {d.getDate()}
                </button>
              );
            })}
          </div>
          <Button
            quiet
            onClick={() => {
              onChange("");
              setOpen(false);
            }}
          >
            Clear date
          </Button>
        </div>
      )}
    </div>
  );
}
const fieldNames: Record<string, string> = {
  body: "the post text",
  brand_id: "brand",
  planned_at: "publication date",
  fields: "custom fields",
  sources: "source links",
  attachments: "attachment links",
};
function Inspector({
  item,
  settings,
  api,
  dirty,
  discard,
  onKeep,
  onDiscard,
  onClose,
  onSaved,
  onDetail,
  reread,
  startTab,
}: {
  // Changes when the post was changed elsewhere.
  reread: number;
  startTab: InspectorTab;
  item: Item;
  settings: Settings;
  api: API;
  dirty: (v: boolean) => void;
  discard: boolean;
  onKeep: () => void;
  onDiscard: () => void;
  onClose: () => void;
  onSaved: (i: Item) => void;
  onDetail: (i: Item, releases: Release[]) => void;
}) {
  const [draft, setDraft] = useState(item),
    [tab, setTab] = useState<InspectorTab>(startTab),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [changed, setChanged] = useState(false),
    [notice, setNotice] = useState("");
  const [sourceText, setSourceText] = useState(item.sources.join("\n")),
    [attachmentText, setAttachmentText] = useState(item.attachments.join("\n")),
    [tagText, setTagText] = useState(item.tags.join(", ")),
    [fields, setFields] = useState(() =>
      Object.entries(item.fields).map(([key, value]) => ({
        key,
        value: JSON.stringify(value),
      })),
    );
  const [detail, setDetail] = useState<{
      item?: Item;
      releases: Release[];
      history: History[];
      history_truncated: boolean;
    }>({ releases: [], history: [], history_truncated: false }),
    [editing, setEditing] = useState<number | null>(null),
    [adding, setAdding] = useState(false),
    [custom, setCustom] = useState(false),
    [warnings, setWarnings] = useState<string[]>([]),
    [hints, setHints] = useState<string[]>(item.hints || []),
    [refreshing, setRefreshing] = useState(false);
  const { projectId } = useMediaScope();
  // The server version this form started from. Edits are measured against it,
  // so a newer version merges in instead of being overwritten.
  const base = useRef<Item>(item);
  const [conflict, setConflict] = useState<{ theirs: Item; keys: string[] } | null>(null);
  const mark = () => {
    setChanged(true);
    dirty(true);
    setNotice("");
  };
  const set = (k: keyof Item, v: unknown) => {
    mark();
    setDraft((d) => ({ ...d, [k]: v }));
  };
  const comparable = (i: Item): Values => ({
    ...pick(i, itemKeys),
    brand_id: i.brand_id || "",
    media: writableMedia(i.media || []),
  });
  // What the form says now. Two custom fields sharing a name cannot be saved.
  const formValues = (strict: boolean): Values => {
    const customFields: Record<string, unknown> = {};
    for (const f of fields) {
      const key = f.key.trim();
      if (strict && (!key || Object.hasOwn(customFields, key)))
        throw new Error("Custom fields need unique, nonempty names.");
      try {
        customFields[key] = JSON.parse(f.value);
      } catch {
        customFields[key] = f.value;
      }
    }
    return {
      ...comparable(draft),
      sources: lines(sourceText),
      attachments: lines(attachmentText),
      tags: split(tagText),
      fields: customFields,
    };
  };
  const latest = useRef(formValues);
  latest.current = formValues;
  // Shows values in the form, on top of a server version. Text boxes already
  // holding the same value are left alone, so typing is never reformatted.
  const show = (server: Item, values: Values) => {
    const now = latest.current(false);
    const differs = (k: string) => stable(now[k]) !== stable(values[k]);
    if (differs("sources")) setSourceText((values.sources as string[]).join("\n"));
    if (differs("attachments")) setAttachmentText((values.attachments as string[]).join("\n"));
    if (differs("tags")) setTagText((values.tags as string[]).join(", "));
    if (differs("fields"))
      setFields(
        Object.entries(values.fields as object).map(([key, value]) => ({ key, value: JSON.stringify(value) })),
      );
    // Media reads carry flags and attachment entries the form never writes.
    const sameMedia = stable(values.media) === stable(writableMedia(server.media || []));
    setDraft((d) => ({
      ...server,
      ...values,
      media: sameMedia ? server.media : d.media,
    }) as Item);
  };
  const receive = useCallback((theirs: Item) => {
    const mine = latest.current(false);
    const { values, conflicts } = mergeEdits(comparable(base.current), mine, comparable(theirs), itemKeys);
    if (conflicts.length) {
      setConflict({ theirs, keys: conflicts });
      return false;
    }
    setConflict(null);
    base.current = theirs;
    show(theirs, values);
    return true;
  }, []);
  const resolve = (useTheirs: boolean) => {
    if (!conflict) return;
    const theirs = comparable(conflict.theirs);
    const { values } = mergeEdits(comparable(base.current), latest.current(false), theirs, itemKeys);
    if (useTheirs) for (const k of conflict.keys) values[k] = theirs[k];
    base.current = conflict.theirs;
    show(conflict.theirs, values);
    setConflict(null);
  };
  const read = useCallback(async () => {
    if (!item.id) return true;
    try {
      const d = await api(`/items/${item.id}`);
      setDetail(d);
      if (!d.item) return true;
      onDetail(d.item, d.releases);
      return receive(d.item);
    } catch (e) {
      setError((e as Error).message);
      return false;
    }
  }, [api, item.id, onDetail, receive]);
  useEffect(() => {
    read();
  }, [read, reread]);
  const save = async (archived?: boolean) => {
    setBusy(true);
    setError("");
    try {
      const values = formValues(true);
      if (archived !== undefined) values.archived = archived;
      const stored = comparable(base.current);
      // Only edited fields travel, so a save never repeats an old value.
      const patch = draft.id
        ? Object.fromEntries(Object.entries(values).filter(([k, v]) => stable(v) !== stable(stored[k])))
        : values;
      if (draft.id && !Object.keys(patch).length) {
        setChanged(false);
        dirty(false);
        setNotice("Nothing to save");
        return;
      }
      const wasApproved = base.current.approval === "approved";
      const saved: Item = await api(
        draft.id ? `/items/${draft.id}` : "/items",
        draft.id ? "PATCH" : "POST",
        draft.id ? { revision: base.current.revision, patch } : patch,
      );
      base.current = saved;
      show(saved, comparable(saved));
      setHints(saved.hints || []);
      setChanged(false);
      dirty(false);
      setNotice(
        saved.approval === "pending" && wasApproved
          ? "Content changed. Approval reset to pending."
          : "Saved",
      );
      onSaved(saved);
      await read();
    } catch (e) {
      if ((e as { status?: number }).status === 409) {
        if (await read()) setError("Someone else changed this content. Their changes were added to yours; check and save again.");
      } else setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  // Release writes can settle the item's status, so re-read the item after each.
  const released = async (out?: { warnings?: string[] }) => {
    setWarnings(out?.warnings || []);
    await read();
  };
  const releaseAction = async (f: () => Promise<{ warnings?: string[] }>) => {
    setBusy(true);
    setError("");
    try {
      await released(await f());
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const text = (k: keyof Item, name: string) => (
    <Field name={name}>
      <input
        value={String(draft[k] || "")}
        onChange={(e) => set(k, e.target.value)}
      />
    </Field>
  );
  const active = detail.releases.filter((r) => !r.archived);
  const media = draft.media || [];
  const brand = settings.brands.find((b) => b.id === draft.brand_id);
  const logo = brandLogo(brand, projectId);
  const editMedia = (next: MediaEntry[]) => {
    // Removing an entry that came from the attachment links removes the link
    // too, or the next read would bring it back.
    const gone = media.filter(
      (e) => e.from_attachments && e.url && !next.some((n) => n.url === e.url),
    );
    if (gone.length)
      setAttachmentText((t) =>
        t
          .split("\n")
          .filter((l) => !gone.some((g) => g.url === l.trim()))
          .join("\n"),
      );
    set("media", next);
  };
  const refreshMedia = async () => {
    setRefreshing(true);
    setError("");
    try {
      const out = await api(`/items/${draft.id}/media/refresh`, "POST", {});
      setNotice(
        out?.missing
          ? `${out.missing} file${out.missing === 1 ? "" : "s"} no longer in Storage.`
          : "Media checked",
      );
      await read();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setRefreshing(false);
    }
  };
  return (
    <aside className="inspector" aria-label="Content editor">
      {discard && (
        <div className="discard">
          <p>Discard unsaved content changes?</p>
          <div className="row" style={{ marginTop: 8 }}>
            <Button onClick={onKeep}>Keep editing</Button>
            <Button onClick={onDiscard}>Discard changes</Button>
          </div>
        </div>
      )}
      <div className="inspector-header">
        {brand && (
          <div
            className="ed-brand-bar"
            title={brand.name}
            style={{ background: brand.color || "var(--accent)" }}
          />
        )}
        <div className="row between">
          <span className="small dim">
            {draft.id ? `Content #${draft.id}` : "New content"}
          </span>
          <Button
            quiet
            className="icon-button"
            aria-label="Close editor"
            disabled={busy}
            onClick={onClose}
          >
            ×
          </Button>
        </div>
        <input
          className="inspector-title"
          aria-label="Content title"
          placeholder="Untitled content"
          value={draft.title}
          onChange={(e) => set("title", e.target.value)}
        />
        <div className="row wrap" style={{ marginTop: 10 }}>
          <Pill value={draft.status} />
          {draft.approval !== "not_required" && <Pill value={draft.approval} />}
          {draft.archived && <span className="pill">Archived</span>}
          <ChannelChips releases={active} />
          <DeliveryLabel item={{ status: base.current.status, delivery: detail.item?.delivery }} />
        </div>
      </div>
      <nav className="inspector-tabs" aria-label="Content sections">
        {inspectorTabs.map((v) => (
          <button
            key={v}
            className={`tab ${tab === v ? "selected" : ""}`}
            aria-current={tab === v ? "page" : undefined}
            onClick={() => setTab(v)}
          >
            {label(v)}
            {v === "channels" ? ` (${active.length})` : ""}
            {v === "media" && media.length ? ` (${media.length})` : ""}
          </button>
        ))}
      </nav>
      {error && (
        <div className="error" role="alert">
          {error}
        </div>
      )}
      {conflict && (
        <div className="discard" role="alert">
          <p>
            Someone else also changed{" "}
            {conflict.keys.map((k) => fieldNames[k] || label(k).toLowerCase()).join(", ")}. Which version
            should stay?
          </p>
          <div className="row" style={{ marginTop: 8 }}>
            <Button onClick={() => resolve(true)}>Use theirs</Button>
            <Button onClick={() => resolve(false)}>Keep mine</Button>
          </div>
        </div>
      )}
      <div className="inspector-body">
        {hints.length > 0 && (
          <p className="note ed-hints" role="status" style={{ marginBottom: 12 }}>
            {hints.join(" ")}
          </p>
        )}
        {tab === "media" && (
          <>
            <MediaEditor
              media={media}
              onChange={editMedia}
              max={MAX_POST_MEDIA}
              brandId={draft.brand_id || ""}
              disabled={draft.archived || busy}
              onRefresh={draft.id ? refreshMedia : undefined}
              refreshing={refreshing}
            />
            <p className="small muted" style={{ marginTop: 12 }}>
              Optional. The cover shows on the board, list and calendar.
              Channels use these files unless you pick their own. Save to keep
              changes; changing media resets approval to pending.
            </p>
          </>
        )}
        {tab === "post" && (
          <div className="stack">
            <div className="fields">
              <Field name="Status">
                <select
                  value={draft.status}
                  onChange={(e) => set("status", e.target.value)}
                >
                  {settings.statuses.map((v) => (
                    <option key={v} value={v}>
                      {label(v)}
                    </option>
                  ))}
                </select>
              </Field>
              <Field name="Approval">
                <select
                  value={draft.approval}
                  onChange={(e) => set("approval", e.target.value)}
                >
                  {approvalStates.map((v) => (
                    <option key={v} value={v}>
                      {label(v)}
                    </option>
                  ))}
                </select>
              </Field>
              <div>
                <DateField
                  name="Publication date"
                  value={draft.planned_at}
                  onChange={(v) => set("planned_at", v)}
                />
                {!draft.planned_at && draft.effective_planned_at && (
                  <p className="small dim" style={{ marginTop: 4 }}>
                    Lands {shortDate(draft.effective_planned_at)} with its first
                    channel.
                  </p>
                )}
              </div>
              {text("owner", "Owner")}
              {draft.approval !== "not_required" && text("reviewer", "Reviewer")}
              <Field name="Brand">
                <span className="row" style={{ gap: 6 }}>
                  {logo ? (
                    <img
                      className="ed-brand-logo"
                      src={logo}
                      alt=""
                      referrerPolicy="no-referrer"
                      style={{ width: 22, height: 22, objectFit: "contain", borderRadius: 3, flex: "none" }}
                    />
                  ) : (
                    brand && (
                      <span
                        className="ed-swatch"
                        aria-hidden="true"
                        style={{ background: brand.color || "var(--accent)" }}
                      />
                    )
                  )}
                  <select
                    className="grow"
                    aria-label="Content brand"
                    value={draft.brand_id || ""}
                    onChange={(e) => set("brand_id", e.target.value)}
                  >
                    <option value="">Unassigned</option>
                    {settings.brands.map((b) => (
                      <option key={b.id} value={b.id}>
                        {b.name}
                      </option>
                    ))}
                  </select>
                </span>
              </Field>
              <Field name="Format">
                <select
                  value={draft.format}
                  onChange={(e) => set("format", e.target.value)}
                >
                  {settings.formats.map((v) => (
                    <option key={v} value={v}>
                      {label(v)}
                    </option>
                  ))}
                </select>
              </Field>
            </div>
            <p className="small muted">
              Channels without their own date go out with the post. Editing
              reviewed content resets approval to pending. Scheduled and
              Published follow the channels, and need an approved post.
            </p>
            <Field name="Post">
              <textarea
                className="brief"
                aria-label="Post body"
                placeholder="Audience, angle, key points, draft copy…"
                value={draft.body}
                onChange={(e) => set("body", e.target.value)}
              />
            </Field>
            <details className="more-details">
              <summary>More details</summary>
              <div className="stack" style={{ marginTop: 12 }}>
                <div className="fields">
                  {draft.approval === "not_required" && text("reviewer", "Reviewer")}
                  <DateField
                    name="Deadline"
                    value={draft.deadline}
                    onChange={(v) => set("deadline", v)}
                  />
                  <div className="wide">
                    {text("campaign", "Campaign / initiative")}
                  </div>
                </div>
                <Field name="Source links · one per line">
                  <textarea
                    rows={3}
                    value={sourceText}
                    onChange={(e) => {
                      mark();
                      setSourceText(e.target.value);
                    }}
                  />
                </Field>
                <Field name="Attachment links · one per line">
                  <textarea
                    rows={3}
                    value={attachmentText}
                    onChange={(e) => {
                      mark();
                      setAttachmentText(e.target.value);
                    }}
                  />
                </Field>
                <Field name="Tags">
                  <input
                    value={tagText}
                    placeholder="Comma-separated tags"
                    onChange={(e) => {
                      mark();
                      setTagText(e.target.value);
                    }}
                  />
                </Field>
                <section className="stack">
                  <div className="row between">
                    <h3>Custom fields</h3>
                    <Button
                      quiet
                      onClick={() => {
                        mark();
                        setFields((f) => [...f, { key: "", value: "" }]);
                      }}
                    >
                      + Add field
                    </Button>
                  </div>
                  {fields.map((f, n) => (
                    <div className="key-value" key={n}>
                      <input
                        aria-label={`Field ${n + 1} name`}
                        placeholder="Name"
                        value={f.key}
                        onChange={(e) => {
                          mark();
                          setFields((fs) =>
                            fs.map((x, i) =>
                              i === n ? { ...x, key: e.target.value } : x,
                            ),
                          );
                        }}
                      />
                      <input
                        aria-label={`Field ${n + 1} value`}
                        placeholder="Value"
                        value={f.value}
                        onChange={(e) => {
                          mark();
                          setFields((fs) =>
                            fs.map((x, i) =>
                              i === n ? { ...x, value: e.target.value } : x,
                            ),
                          );
                        }}
                      />
                      <Button
                        quiet
                        className="icon-button"
                        aria-label={`Remove field ${n + 1}`}
                        onClick={() => {
                          mark();
                          setFields((fs) => fs.filter((_, i) => i !== n));
                        }}
                      >
                        ×
                      </Button>
                    </div>
                  ))}
                </section>
                {draft.id > 0 && (
                  <div>
                    <Button
                      disabled={busy}
                      onClick={() => save(!draft.archived)}
                    >
                      {draft.archived ? "Restore content" : "Archive content"}
                    </Button>
                  </div>
                )}
              </div>
            </details>
          </div>
        )}
        {tab === "channels" && (
          <>
            <div className="row between">
              <h3>Channels</h3>
              <Button
                disabled={!draft.id || draft.archived || busy}
                aria-expanded={adding}
                onClick={() => setAdding(!adding)}
              >
                + Add channel
              </Button>
            </div>
            <p className="small muted" style={{ marginTop: 8 }}>
              One line per place this post goes out. Delivery stays in your
              publishing apps.
            </p>
            {!draft.id && (
              <p className="small muted" style={{ marginTop: 16 }}>
                Save this item to add channels.
              </p>
            )}
            {adding && draft.id > 0 && (
              <div className="quick-picks" aria-label="Add channel">
                {settings.channels.map((c) => (
                  <Button
                    key={c}
                    disabled={busy}
                    onClick={() =>
                      releaseAction(async () => {
                        const out = await api("/releases", "POST", {
                          item_id: draft.id,
                          channel: c,
                        });
                        setAdding(false);
                        return out;
                      })
                    }
                  >
                    {c}
                  </Button>
                ))}
                <Button
                  quiet
                  onClick={() => {
                    setAdding(false);
                    setCustom(true);
                  }}
                >
                  Other…
                </Button>
              </div>
            )}
            {warnings.length > 0 && (
              <p className="note" role="status" style={{ marginTop: 10 }}>
                {warnings.join(" ")}
              </p>
            )}
            {custom && (
              <div className="channel-line">
                <ReleaseEditor
                  release={blankRelease(draft.id, "")}
                  api={api}
                  settings={settings}
                  brandId={draft.brand_id || ""}
                  postMedia={media}
                  disabled={draft.archived}
                  onCancel={() => setCustom(false)}
                  onSaved={async (out) => {
                    setCustom(false);
                    await released(out);
                  }}
                />
              </div>
            )}
            {detail.releases.map((r) => (
              <div className="channel-line" key={r.id}>
                <div className="channel-line-main">
                  <ChannelChips releases={[r]} />
                  <span className="small muted grow">
                    {r.planned_at_source === "item"
                      ? "with post"
                      : r.planned_at
                        ? shortDate(r.planned_at)
                        : "No date"}
                  </span>
                  <span className="small dim" title="Media for this channel">
                    {r.media?.length
                      ? `${r.media.length} file${r.media.length === 1 ? "" : "s"}`
                      : media.length
                        ? "post media"
                        : ""}
                  </span>
                  <Pill value={r.archived ? "archived" : r.status} />
                  {r.url && (
                    <a
                      className="small"
                      href={r.url}
                      target="_blank"
                      rel="noreferrer"
                    >
                      Open
                    </a>
                  )}
                </div>
                {r.error && (
                  <p className="channel-line-error" role="alert">
                    {r.error}
                  </p>
                )}
                <div className="channel-line-main" style={{ paddingTop: 0 }}>
                  {!r.archived &&
                    r.status !== "published" &&
                    r.status !== "cancelled" && (
                      <>
                        {r.status === "failed" && (
                          <Button
                            disabled={busy || draft.archived}
                            title="Sets the channel back to planned, so whatever publishes it is told again"
                            onClick={() =>
                              releaseAction(() =>
                                api(`/releases/${r.id}`, "PATCH", {
                                  revision: r.revision,
                                  patch: { status: "planned" },
                                }),
                              )
                            }
                          >
                            Try again
                          </Button>
                        )}
                        <Button
                          disabled={busy || draft.archived}
                          onClick={() =>
                            releaseAction(() =>
                              api(`/releases/${r.id}/record`, "POST", {
                                status: "published",
                              }),
                            )
                          }
                        >
                          Mark published
                        </Button>
                        <Button
                          quiet
                          disabled={busy || draft.archived}
                          onClick={() =>
                            releaseAction(() =>
                              api(`/releases/${r.id}`, "PATCH", {
                                revision: r.revision,
                                patch: { status: "cancelled" },
                              }),
                            )
                          }
                        >
                          Cancel
                        </Button>
                      </>
                    )}
                  <Button
                    quiet
                    aria-expanded={editing === r.id}
                    onClick={() => setEditing(editing === r.id ? null : r.id)}
                  >
                    {editing === r.id ? "Close" : "Edit"}
                  </Button>
                </div>
                {editing === r.id && (
                  <ReleaseEditor
                    key={`${r.id}:${r.revision}`}
                    release={r}
                    api={api}
                    settings={settings}
                    brandId={draft.brand_id || ""}
                    postMedia={media}
                    disabled={draft.archived}
                    onCancel={() => setEditing(null)}
                    onSaved={released}
                  />
                )}
              </div>
            ))}
            {draft.id > 0 && !detail.releases.length && !custom && (
              <p className="small muted" style={{ marginTop: 16 }}>
                No channels yet. Add one to plan where this post goes out.
              </p>
            )}
          </>
        )}
        {tab === "history" && (
          <>
            <h3>Change history</h3>
            {!detail.history.length && (
              <p className="small muted" style={{ marginTop: 10 }}>
                Saved changes will appear here.
              </p>
            )}
            {detail.history.map((h) => (
              <details className="history-row" key={h.id}>
                <summary>
                  <span>{label(h.action.replaceAll(".", " "))}</span>
                  <div className="small dim">
                    {new Date(h.created_at).toLocaleString()}
                  </div>
                </summary>
                <pre>{JSON.stringify(h.snapshot, null, 2)}</pre>
              </details>
            ))}
            {detail.history_truncated && (
              <p className="small muted">Showing the latest 100 changes.</p>
            )}
          </>
        )}
      </div>
      <footer className="inspector-footer">
        <span className="small muted" role="status">
          {busy
            ? "Saving…"
            : changed
              ? "Unsaved changes"
              : notice || "All changes saved"}
        </span>
        <Button
          primary
          disabled={busy || !!conflict || !draft.title.trim()}
          onClick={() => save()}
        >
          Save content
        </Button>
      </footer>
    </aside>
  );
}
function Readout({ rows }: { rows: Row[] }) {
  return (
    <dl className="readout">
      {rows.map((r, n) => (
        <div key={n} style={{ display: "contents" }}>
          <dt>{label(r.key)}</dt>
          <dd>
            {/^https?:\/\//.test(r.value) ? (
              <a href={r.value} target="_blank" rel="noreferrer">
                {r.value}
              </a>
            ) : (
              r.value
            )}
          </dd>
        </div>
      ))}
    </dl>
  );
}
function ReleaseEditor({
  brandId,
  release,
  api,
  settings,
  disabled,
  onSaved,
  onCancel,
  postMedia = [],
}: {
  postMedia?: MediaEntry[];
  brandId: string;
  release: Release;
  api: API;
  settings: Settings;
  disabled: boolean;
  onSaved: (out?: { warnings?: string[] }) => Promise<void>;
  onCancel?: () => void;
}) {
  const view = useMemo(() => readableResults(release.results), [release.results]);
  const [r, setR] = useState(release),
    [error, setError] = useState(""),
    [busy, setBusy] = useState(false),
    // A new release, or one already inheriting its date, follows the post.
    [follow, setFollow] = useState(
      !release.id || release.planned_at_source === "item",
    ),
    [metrics, setMetrics] = useState<Row[]>(view.metrics),
    [metricsChanged, setMetricsChanged] = useState(false),
    [records, setRecords] = useState<any[]>([]),
    // No media of its own means the channel goes out with the post's.
    [ownMedia, setOwnMedia] = useState(!!release.media?.length),
    [media, setMedia] = useState<MediaEntry[]>(release.media || []);
  const set = (k: keyof Release, v: unknown) => setR((x) => ({ ...x, [k]: v }));
  const run = async (f: () => Promise<void>) => {
    setBusy(true);
    setError("");
    try {
      await f();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const editMetric = (n: number, part: Partial<Row>) => {
    setMetricsChanged(true);
    setMetrics((m) => m.map((x, i) => (i === n ? { ...x, ...part } : x)));
  };
  const save = () =>
    run(async () => {
      const patch: Record<string, unknown> = {
        ...pick(r, releaseKeys),
        planned_at: follow ? "" : r.planned_at,
        external_id: r.app ? r.external_id : 0,
        media: ownMedia ? writableMedia(media) : [],
      };
      // Results are written back only when the user edited metrics, and then
      // every other key goes back exactly as it was read.
      delete patch.results;
      if (metricsChanged) {
        const m: Record<string, unknown> = {};
        for (const row of metrics) {
          const k = row.key.trim();
          if (!k) continue;
          if (Object.hasOwn(m, k)) throw new Error("Metric names must be unique.");
          m[k] = metricValue(row.value);
        }
        patch.results = { ...release.results, metrics: m };
      }
      const out = await api(
        r.id ? `/releases/${r.id}` : "/releases",
        r.id ? "PATCH" : "POST",
        r.id
          ? { revision: r.revision, patch }
          : { item_id: r.item_id, ...patch },
      );
      await onSaved(out);
    });
  const otherKeys = Object.keys(view.other);
  return (
    <div className="release-form stack">
      {error && (
        <p className="error" role="alert" style={{ margin: 0 }}>
          {error}
        </p>
      )}
      <div className="fields">
        <Field name="Channel">
          <input
            list={`editorial-channels-${r.id}`}
            value={r.channel}
            onChange={(e) => set("channel", e.target.value)}
          />
          <datalist id={`editorial-channels-${r.id}`}>
            {settings.channels.map((v) => (
              <option key={v}>{v}</option>
            ))}
          </datalist>
        </Field>
        <Field name="Channel status">
          <select
            value={r.status}
            onChange={(e) => set("status", e.target.value)}
          >
            {["planned", "scheduled", "published", "failed", "cancelled"].map(
              (v) => (
                <option key={v} value={v}>
                  {label(v)}
                </option>
              ),
            )}
          </select>
        </Field>
        <div className="wide">
          <label className="follow">
            <input
              type="checkbox"
              checked={follow}
              onChange={(e) => setFollow(e.target.checked)}
            />
            Same as post
          </label>
          {!follow && (
            <DateField
              name="Channel date"
              value={r.planned_at}
              onChange={(v) => set("planned_at", v)}
            />
          )}
        </div>
        <DateField
          name="Published date"
          value={r.published_at}
          onChange={(v) => set("published_at", v)}
        />
        <Field name="Published URL">
          <input value={r.url} onChange={(e) => set("url", e.target.value)} />
        </Field>
        <Field name="Notes" wide>
          <textarea
            rows={2}
            value={r.notes}
            onChange={(e) => set("notes", e.target.value)}
          />
        </Field>
        <div className="wide stack" style={{ gap: 6 }}>
          <span className="small muted">Media</span>
          <label className="follow">
            <input
              type="radio"
              name={`editorial-release-media-${r.id || "new"}`}
              checked={!ownMedia}
              onChange={() => setOwnMedia(false)}
            />
            Use post media
            {postMedia.length ? ` (${postMedia.length})` : " (none yet)"}
          </label>
          <label className="follow">
            <input
              type="radio"
              name={`editorial-release-media-${r.id || "new"}`}
              checked={ownMedia}
              onChange={() => setOwnMedia(true)}
            />
            Pick files for this channel
          </label>
          {ownMedia && (
            <MediaEditor
              media={media}
              onChange={setMedia}
              max={MAX_CHANNEL_MEDIA}
              brandId={brandId}
              fromPost={postMedia}
              disabled={disabled}
              label="Channel media"
            />
          )}
        </div>
        <Field name="Optional app">
          <select
            value={r.app}
            onChange={(e) => {
              set("app", e.target.value);
              set("external_id", 0);
              setRecords([]);
            }}
          >
            <option value="">Standalone</option>
            <option value="social">Social</option>
            <option value="campaigns">Campaigns</option>
          </select>
        </Field>
        {r.app && (
          <Field name="Existing record ID">
            <input
              type="number"
              min={1}
              value={r.external_id || ""}
              onChange={(e) => set("external_id", Number(e.target.value))}
            />
          </Field>
        )}
      </div>
      {r.app && (
        <>
          <Button
            disabled={busy}
            onClick={() =>
              run(async () => {
                const out = await api(
                  `/integrations?app=${r.app}&brand_id=${encodeURIComponent(brandId)}`,
                );
                setRecords(out.posts || out.campaigns || []);
              })
            }
          >
            Browse existing records
          </Button>
          {records.length > 0 && (
            <select
              aria-label="Existing publisher record"
              value={r.external_id || ""}
              onChange={(e) => set("external_id", Number(e.target.value))}
            >
              <option value="">Choose record</option>
              {records.map((x) => (
                <option key={x.id} value={x.id}>
                  #{x.id} · {String(x.name || x.body || x.status).slice(0, 65)}
                </option>
              ))}
            </select>
          )}
          <p className="small muted">
            Connect the optional app in installation settings. Linking does not
            publish.
          </p>
        </>
      )}
      {release.id > 0 && (
        <div className="stack">
          {view.socialRows.length > 0 && (
            <div className="result-block">
              <h3 style={{ marginBottom: 6 }}>Social delivery</h3>
              <Readout rows={view.socialRows} />
            </div>
          )}
          {view.campaignRows.length > 0 && (
            <div className="result-block">
              <h3 style={{ marginBottom: 6 }}>Campaign results</h3>
              <Readout rows={view.campaignRows} />
            </div>
          )}
          <div className="result-block stack" style={{ gap: 6 }}>
            <div className="row between">
              <h3>Metrics</h3>
              <Button
                quiet
                disabled={disabled}
                onClick={() => {
                  setMetricsChanged(true);
                  setMetrics((m) => [...m, { key: "", value: "" }]);
                }}
              >
                + Add metric
              </Button>
            </div>
            {!metrics.length && (
              <p className="small dim">No metrics recorded.</p>
            )}
            {metrics.map((m, n) => (
              <div className="key-value" key={n}>
                <input
                  aria-label={`Metric ${n + 1} name`}
                  placeholder="Name"
                  value={m.key}
                  onChange={(e) => editMetric(n, { key: e.target.value })}
                />
                <input
                  aria-label={`Metric ${n + 1} value`}
                  placeholder="Value"
                  value={m.value}
                  onChange={(e) => editMetric(n, { value: e.target.value })}
                />
                <Button
                  quiet
                  className="icon-button"
                  aria-label={`Remove metric ${n + 1}`}
                  onClick={() => {
                    setMetricsChanged(true);
                    setMetrics((ms) => ms.filter((_, i) => i !== n));
                  }}
                >
                  ×
                </Button>
              </div>
            ))}
          </div>
          {view.execution !== undefined && (
            <details className="result-block">
              <summary>
                Delivery log ({view.executionCount}{" "}
                {view.executionCount === 1 ? "entry" : "entries"})
              </summary>
              <pre>{JSON.stringify(view.execution, null, 2)}</pre>
            </details>
          )}
          {otherKeys.length > 0 && (
            <details className="result-block">
              <summary>Other data ({otherKeys.join(", ")})</summary>
              <pre>{JSON.stringify(view.other, null, 2)}</pre>
            </details>
          )}
        </div>
      )}
      <label className="row small muted">
        <input
          type="checkbox"
          checked={r.archived}
          onChange={(e) => set("archived", e.target.checked)}
        />
        Archived channel
      </label>
      <div className="row wrap">
        <Button primary disabled={busy || disabled} onClick={save}>
          Save channel
        </Button>
        {onCancel && (
          <Button disabled={busy} onClick={onCancel}>
            Close
          </Button>
        )}
        {release.id > 0 && release.app && (
          <Button
            disabled={busy || disabled}
            onClick={() =>
              run(async () => {
                await api(`/releases/${release.id}/refresh`, "POST", {});
                await onSaved();
              })
            }
          >
            Refresh results
          </Button>
        )}
      </div>
      {release.synced_at && (
        <p className="small dim">
          Refreshed {new Date(release.synced_at).toLocaleString()}
        </p>
      )}
    </div>
  );
}
// Brand profiles are long, so the panel lists brands without them. Editing
// needs the full text, read only when Settings opens.
function SettingsLoader({ api, onSaved }: { api: API; onSaved: () => Promise<void> }) {
  const [settings, setSettings] = useState<Settings | null>(null),
    [error, setError] = useState("");
  useEffect(() => {
    let off = false;
    api("/settings")
      .then((s) => !off && setSettings({ ...s, brands: s.brands || [] }))
      .catch((e) => !off && setError((e as Error).message));
    return () => {
      off = true;
    };
  }, [api]);
  if (error) return <div className="error" role="alert">{error}</div>;
  return settings ? (
    <SettingsView settings={settings} api={api} onSaved={onSaved} />
  ) : (
    <p className="pad muted">Loading settings…</p>
  );
}
const timezones = (): string[] =>
  (Intl as unknown as { supportedValuesOf?: (key: string) => string[] }).supportedValuesOf?.("timeZone") || [];
function SettingsView({
  settings,
  api,
  onSaved,
}: {
  settings: Settings;
  api: API;
  onSaved: () => Promise<void>;
}) {
  const [draft, setDraft] = useState({
      statuses: settings.statuses.join("\n"),
      formats: settings.formats.join("\n"),
      channels: settings.channels.join("\n"),
      timezone: settings.timezone || "",
      due_time: settings.due_time || "09:00",
    }),
    [brands, setBrands] = useState<Brand[]>(settings.brands || []),
    [stored, setStored] = useState({ statuses: settings.statuses, formats: settings.formats }),
    [revision, setRevision] = useState(settings.revision),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [message, setMessage] = useState(""),
    [bindings, setBindings] = useState<Record<string, boolean> | null>(null);
  const save = async () => {
    setBusy(true);
    setError("");
    try {
      const s = await api("/settings", "PATCH", {
        revision,
        brands,
        statuses: split(draft.statuses),
        formats: split(draft.formats),
        channels: split(draft.channels),
        timezone: draft.timezone.trim(),
        due_time: draft.due_time || "09:00",
      });
      setRevision(s.revision);
      setStored({ statuses: s.statuses, formats: s.formats });
      setMessage("Settings saved");
      await onSaved();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  // Renaming saves at once, because it also moves the content using the name.
  // Other unsaved edits on this page stay as they are.
  const rename = async (kind: "statuses" | "formats", from: string, to: string) => {
    setBusy(true);
    setError("");
    try {
      const s = await api("/settings", "PATCH", { revision, rename: { [kind]: { [from]: to } } });
      setRevision(s.revision);
      setStored({ statuses: s.statuses, formats: s.formats });
      setDraft((d) => ({
        ...d,
        [kind]: [...new Set(split(d[kind]).map((v) => (v === from ? to : v)))].join("\n"),
      }));
      setMessage(`${label(from)} is now ${label(to)}`);
      await onSaved();
      return true;
    } catch (e) {
      setError((e as Error).message);
      return false;
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="settings">
      <div className="row between">
        <div>
          <h2>Editorial settings</h2>
          <p className="muted small">
            Configure your team's planning workflow.
          </p>
        </div>
        <Button primary disabled={busy} onClick={save}>
          Save settings
        </Button>
      </div>
      {error && (
        <div className="error" role="alert" style={{ margin: "12px 0" }}>
          {error}
        </div>
      )}
      {message && (
        <p role="status" className="small muted">
          {message}
        </p>
      )}
      <section className="settings-section">
        <div>
          <h3>Brands</h3>
          <p className="small muted" style={{ marginTop: 5 }}>
            Organize brands within this project. Content can stay unassigned.
            Reassign content before removing a brand.
          </p>
        </div>
        <div className="stack">
          {brands.map((b, n) => (
            <BrandForm
              key={b.id}
              brand={b}
              onChange={(next) => {
                setMessage("");
                setBrands((bs) => bs.map((v, i) => (i === n ? next : v)));
              }}
              onError={setError}
              onRemove={() => {
                setMessage("");
                setBrands((bs) => bs.filter((v) => v.id !== b.id));
              }}
            />
          ))}
          <Button
            onClick={() => {
              setMessage("");
              setBrands((bs) => [
                ...bs,
                {
                  id: crypto.randomUUID(),
                  name: "",
                  color: "#6366f1",
                  logo_url: "",
                  social_account_ids: [],
                  campaign_ids: [],
                },
              ]);
            }}
          >
            + Add brand
          </Button>
          <p className="small muted">
            Save settings to apply brand changes. Optional mappings use accounts
            and campaigns already connected to this project.
          </p>
        </div>
      </section>
      <section className="settings-section">
        <div>
          <h3>Dates</h3>
          <p className="small muted" style={{ marginTop: 5 }}>
            When a post has a day but no time, it falls due at this time.
          </p>
        </div>
        <div className="fields">
          <Field name="Timezone">
            <input
              list="editorial-timezones"
              placeholder="UTC"
              value={draft.timezone}
              onChange={(e) => {
                setMessage("");
                setDraft((d) => ({ ...d, timezone: e.target.value }));
              }}
            />
            <datalist id="editorial-timezones">
              {timezones().map((z) => (
                <option key={z}>{z}</option>
              ))}
            </datalist>
          </Field>
          <Field name="Due time">
            <input
              type="time"
              value={draft.due_time}
              onChange={(e) => {
                setMessage("");
                setDraft((d) => ({ ...d, due_time: e.target.value }));
              }}
            />
          </Field>
        </div>
      </section>
      {(["statuses", "formats", "channels"] as const).map((k) => (
        <section className="settings-section" key={k}>
          <div>
            <h3>{k === "statuses" ? "Workflow statuses" : label(k)}</h3>
            <p className="small muted" style={{ marginTop: 5 }}>
              {k === "statuses"
                ? "Board columns in display order. Ready, Scheduled and Published drive automation, so keep those names. To change a name that content uses, rename it here."
                : k === "formats"
                  ? "Content types available to your team. The first entry is the default."
                  : "Suggested release channels. Releases can also use a custom channel."}
            </p>
          </div>
          <div className="stack">
          <Field name={`${label(k)} · one per line`}>
            <textarea
              rows={8}
              value={draft[k]}
              onChange={(e) => {
                setMessage("");
                setDraft((d) => ({ ...d, [k]: e.target.value }));
              }}
            />
          </Field>
          {k !== "channels" && (
            <RenameValue
              name={k}
              values={stored[k]}
              disabled={busy}
              onRename={(from, to) => rename(k, from, to)}
            />
          )}
          </div>
        </section>
      ))}
      <section className="settings-section">
        <div>
          <h3>Optional connections</h3>
          <p className="small muted" style={{ marginTop: 5 }}>
            Editorial works independently. Connect Social or Campaigns only to
            link delivery records and refresh results, and Storage to pick or
            upload media and brand logos.
          </p>
        </div>
        <div>
          {["social", "campaigns", "storage"].map((app) => (
            <div className="connection" key={app}>
              <span>{label(app)}</span>
              <span className="small muted">
                {bindings
                  ? bindings[app]
                    ? "Connected"
                    : "Not connected"
                  : "Optional"}
              </span>
            </div>
          ))}
          <Button
            quiet
            style={{ marginTop: 12 }}
            onClick={async () => {
              try {
                setBindings(await api("/integrations"));
              } catch (e) {
                setError((e as Error).message);
              }
            }}
          >
            Check connections
          </Button>
        </div>
      </section>
    </div>
  );
}
function RenameValue({
  name,
  values,
  disabled,
  onRename,
}: {
  name: string;
  values: string[];
  disabled: boolean;
  onRename: (from: string, to: string) => Promise<boolean>;
}) {
  const [from, setFrom] = useState(""),
    [to, setTo] = useState("");
  const next = to.trim();
  return (
    <div className="row wrap">
      <select aria-label={`Rename one of ${name}`} value={from} onChange={(e) => setFrom(e.target.value)}>
        <option value="">Rename…</option>
        {values.map((v) => (
          <option key={v} value={v}>
            {v}
          </option>
        ))}
      </select>
      {from && (
        <>
          <input
            aria-label={`New name in ${name}`}
            placeholder="New name"
            value={to}
            onChange={(e) => setTo(e.target.value)}
          />
          <Button
            disabled={disabled || !next || next === from || /[,\n]/.test(next)}
            onClick={async () => {
              if (await onRename(from, next)) {
                setFrom("");
                setTo("");
              }
            }}
          >
            {values.includes(next) && next !== from ? "Merge content" : "Rename and move content"}
          </Button>
        </>
      )}
    </div>
  );
}

function BrandBadge({ brands, id }: { brands: Brand[]; id: string }) {
  const { projectId } = useMediaScope();
  const b = brands.find((b) => b.id === id);
  if (!b) return <span className="small dim">Unassigned</span>;
  const logo = brandLogo(b, projectId);
  return (
    <span className="small" style={{ display: "inline-flex", alignItems: "center", gap: 6, maxWidth: "100%" }}>
      {logo ? (
        <img className="ed-brand-logo" src={logo} alt="" referrerPolicy="no-referrer"
          style={{ boxShadow: b.color ? `0 0 0 1px ${b.color}` : undefined }} />
      ) : (
        <span className="ed-brand-dot" style={{ width: 8, height: 8, borderRadius: 4, background: b.color || "var(--accent)", flexShrink: 0 }} />
      )}
      <span className="truncate">{b.name}</span>
    </span>
  );
}
function BrandForm({
  brand: b,
  onChange,
  onRemove,
  onError,
}: {
  brand: Brand;
  onChange: (b: Brand) => void;
  onRemove: () => void;
  onError: (message: string) => void;
}) {
  const { projectId, storage } = useMediaScope();
  const [picking, setPicking] = useState(false),
    [uploading, setUploading] = useState(false);
  const logoInput = useRef<HTMLInputElement | null>(null);
  const [profileText, setProfileText] = useState(JSON.stringify(b.operating_profile || {}, null, 2));
  const [profileError, setProfileError] = useState("");
  const setProfile = (key: string, value: unknown) => {
    const profile = { ...(b.operating_profile || {}), [key]: value };
    onChange({ ...b, operating_profile: profile });
    setProfileText(JSON.stringify(profile, null, 2));
  };
  const ids = (text: string) =>
    text
      .split(/[,\s]+/)
      .filter(Boolean)
      .map(Number);
  return (
    <div className="release-card" style={{ padding: 12, margin: 0 }}>
      <div className="row between">
        <BrandBadge brands={[b]} id={b.id} />
        <Button quiet onClick={onRemove}>
          Remove brand
        </Button>
      </div>
      <div className="fields" style={{ marginTop: 12 }}>
        <Field name="Brand name">
          <input
            aria-label="Brand name"
            value={b.name}
            onChange={(e) => onChange({ ...b, name: e.target.value })}
          />
        </Field>
        <Field name="Brand color">
          <input
            aria-label="Brand color"
            type="color"
            value={b.color || "#6366f1"}
            onChange={(e) => onChange({ ...b, color: e.target.value })}
          />
        </Field>
        <Field name="Logo URL (optional)">
          <input
            aria-label="Brand logo URL"
            type="url"
            placeholder="https://…"
            value={b.logo_url}
            onChange={(e) => onChange({ ...b, logo_url: e.target.value })}
          />
        </Field>
        {storage && (
          <div className="wide ed-logo-row">
            {b.logo_storage_file_id ? (
              <img src={brandLogo(b, projectId)} alt="" />
            ) : null}
            <span className="small muted grow">
              {b.logo_storage_file_id
                ? `Logo from Storage file #${b.logo_storage_file_id}; it wins over the URL.`
                : "Or use an image from Storage."}
            </span>
            <Button onClick={() => setPicking(true)}>Pick logo</Button>
            <Button disabled={uploading} onClick={() => logoInput.current?.click()}>
              {uploading ? "Uploading…" : "Upload logo"}
            </Button>
            <input
              ref={logoInput}
              type="file"
              accept="image/*"
              hidden
              aria-label="Upload brand logo"
              onChange={async (e) => {
                const file = e.target.files?.[0];
                e.target.value = "";
                if (!file) return;
                setUploading(true);
                try {
                  const entry = await uploadMedia(file, projectId, b.id);
                  onChange({ ...b, logo_storage_file_id: entry.storage_file_id });
                  onError("");
                } catch (err) {
                  onError((err as Error).message);
                } finally {
                  setUploading(false);
                }
              }}
            />
            {b.logo_storage_file_id ? (
              <Button quiet onClick={() => onChange({ ...b, logo_storage_file_id: undefined })}>
                Clear
              </Button>
            ) : null}
          </div>
        )}
      </div>
      {picking && (
        <StoragePicker
          single
          imagesOnly
          onClose={() => setPicking(false)}
          onPick={([entry]) => {
            if (entry?.storage_file_id) onChange({ ...b, logo_storage_file_id: entry.storage_file_id });
            setPicking(false);
          }}
        />
      )}
      <details style={{ marginTop: 12 }}>
        <summary>Brand operating profile</summary>
        <p className="small muted">Editorial owns the brand's guidelines and destinations. A Persona Studio identity is optional. Schedules, budgets and execution permissions stay in Processes.</p>
        <div className="fields">
          <Field name="Persona Studio ID (optional)">
            <input aria-label="Persona Studio ID" type="number" min="0" value={b.persona_id || ""} onChange={e => onChange({ ...b, persona_id: Number(e.target.value) || 0 })} />
          </Field>
          {[['audience', 'Audience'], ['positioning', 'Positioning'], ['voice', 'Writing voice'], ['visual_style', 'Visual guidelines']].map(([key, title]) => <Field key={key} name={title}>
            <textarea aria-label={title} value={String(b.operating_profile?.[key] || '')} onChange={e => setProfile(key, e.target.value)} />
          </Field>)}
        </div>
        <details style={{ marginTop: 12 }}>
          <summary>Destinations and production requirements</summary>
          <p className="small muted">Configure website, course and channel references, enabled formats, production_profiles and approval policy. Identity-specific voices and avatars are linked through Persona Studio.</p>
          <textarea aria-label="Brand operating profile JSON" rows={16} style={{width:'100%', fontFamily:'monospace'}} value={profileText} onChange={e => setProfileText(e.target.value)} />
          {profileError && <p role="alert" className="error">{profileError}</p>}
          <Button quiet onClick={() => {
            try {
              const value = JSON.parse(profileText);
              if (!value || Array.isArray(value) || typeof value !== 'object') throw new Error('The operating profile must be an object.');
              onChange({ ...b, operating_profile: value }); setProfileError(''); onError('');
            } catch (error) { const message = (error as Error).message; setProfileError(message); onError(message); }
          }}>Apply profile changes</Button>
        </details>
      </details>
      <details style={{ marginTop: 12 }}>
        <summary className="small muted">
          Optional Social and Campaigns mappings
        </summary>
        <p className="small muted" style={{ margin: "8px 0" }}>
          Comma-separated Social account IDs and Campaigns record IDs. Empty
          lists leave browsing unrestricted. Mappings filter record suggestions
          and result refreshes; they do not grant access or publish content.
        </p>
        <div className="fields">
          <Field name="Social account IDs">
            <input
              aria-label="Social account IDs"
              defaultValue={(b.social_account_ids || []).join(", ")}
              onBlur={(e) =>
                onChange({ ...b, social_account_ids: ids(e.target.value) })
              }
            />
          </Field>
          <Field name="Campaign IDs">
            <input
              aria-label="Campaign IDs"
              defaultValue={(b.campaign_ids || []).join(", ")}
              onBlur={(e) =>
                onChange({ ...b, campaign_ids: ids(e.target.value) })
              }
            />
          </Field>
        </div>
      </details>
    </div>
  );
}
