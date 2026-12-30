import InventoryMonitor from "./InventoryMonitor";
import BacklinkMonitor, {type LinkAccess} from "./BacklinkMonitor";
import { useCallback, useEffect, useMemo, useState } from "react";

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
  instanceId?: number;
}

interface SEOLocation {
  id: number;
  provider: string;
  search_engine: string;
  location_code?: number;
  location_name: string;
  country_iso?: string;
  language_code: string;
  language_name?: string;
  synced_at?: number;
}

interface Domain {
  id: number;
  project_id: string;
  host: string;
  label?: string;
  default_location_id?: number;
  created_at: string;
}

interface Keyword {
  id: number;
  project_id: string;
  search_engine?: string;
  text: string;
  location_id: number;
  country_iso: string;
  language_iso: string;
  created_at: string;
  volume?: number | null;
  difficulty?: number | null;
  cpc_usd?: number | null;
  metrics_fetched_at?: number | null;
}

interface DomainMetrics {
  id: number;
  location_id: number;
  provider: string;
  ts: number;
  country_iso?: string;
  organic_traffic?: number;
  organic_keywords?: number;
  paid_traffic?: number;
  paid_keywords?: number;
  backlinks_count?: number;
  referring_domains_count?: number;
}

interface Backlink {
  id: number;
  provider: string;
  source_url: string;
  dest_url: string;
  anchor: string;
  is_dofollow?: number;
  is_nofollow?: number;
  is_ugc?: number;
  is_sponsored?: number;
  source_authority?: number;
  first_seen?: number;
  last_seen?: number;
  is_lost: number;
}

type BacklinkStatus = "all" | "active" | "lost";
type BacklinkFollowFilter = "all" | "follow" | "nofollow";

interface BacklinkBrowseArgs {
  status: BacklinkStatus;
  query?: string;
  dofollow?: boolean;
  limit: number;
  offset: number;
}

interface BacklinkPage {
  rows: Backlink[];
  total: number;
  limit: number;
  offset: number;
  status: BacklinkStatus;
  provider: string;
  query?: string;
}

interface BacklinkMovementPoint {
  date: string;
  gained: number;
  lost: number;
}

interface BacklinkMovement {
  domain_id: number;
  provider: string;
  days: number;
  from_date: string;
  to_date: string;
  active_links: number;
  lost_links: number;
  gained_in_range: number;
  lost_in_range: number;
  net_change: number;
  known_first_seen: number;
  known_lost_date: number;
  points: BacklinkMovementPoint[];
  data_basis: string;
}

interface KeywordMetrics {
  id: number;
  location_id: number;
  provider: string;
  ts: number;
  volume?: number;
  difficulty?: number;
  cpc_usd?: number;
}

interface KeywordMetricJob {
  id: number;
  project_id: string;
  provider: string;
  search_engine: string;
  location_id: number;
  status: "pending" | "running" | "partial" | "failed" | "completed";
  phase: string;
  total_keywords: number;
  completed_keywords: number;
  incomplete_keywords: number;
  volume_completed: number;
  difficulty_completed: number;
  volume_unavailable: number;
  difficulty_unavailable: number;
  last_error?: string;
  created_at: number;
  updated_at: number;
}

// Every refresh and paid search reports whether it reused shared data.
interface FetchOutcome {
  cache_hit?: boolean;
  joined?: boolean;
  charged?: boolean;
  fetched_at?: number;
}

interface LibraryTerm {
  term_id: number;
  keyword: string;
  search_engine: string;
  location_id: number;
  country_iso?: string | null;
  volume?: number | null;
  difficulty?: number | null;
  cpc_usd?: number | null;
  metrics_fetched_at?: number | null;
  source?: string;
  last_seen_at?: number;
  in_project?: boolean;
  keyword_id?: number | null;
}

interface LibraryHost {
  host_id: number;
  host: string;
  organic_traffic?: number | null;
  organic_keywords?: number | null;
  authority_score?: number | null;
  backlinks_count?: number | null;
  metrics_fetched_at?: number | null;
  in_project?: boolean;
  domain_id?: number | null;
}

interface SpendKind {
  kind: string;
  provider_calls: number;
  cache_hits: number;
  charged_usd: number;
}

interface SpendSummary {
  month: string;
  provider_calls: number;
  cache_hits: number;
  charged_usd: number;
  cost_note: string;
  kinds: SpendKind[];
}

interface CachedRetry {
  label: string;
  fetchedAt?: number;
  run(): Promise<void>;
}

interface KeywordRefreshResult extends FetchOutcome {
  status: "completed" | "partial";
  available: string[];
  unavailable: string[];
  provider: string;
  last_refreshed_at: number;
}

interface Ranking {
  id: number;
  domain_id: number;
  keyword_id: number;
  keyword_text?: string;
  location_id: number;
  provider: string;
  ts: number;
  rank?: number;
  rank_url?: string;
  device: string;
  serp_features_json: string;
}

interface SearchEntity {
  id: number;
  project_id: string;
  search_engine: string;
  entity_type: string;
  identifier: string;
  label?: string;
  url?: string;
  default_location_id?: number;
  created_at: string;
  updated_at: string;
}

interface SearchRanking {
  id: number;
  snapshot_id: number;
  entity_id?: number;
  search_engine: string;
  keyword_id?: number;
  keyword_text: string;
  location_id?: number;
  provider: string;
  ts: number;
  rank?: number;
  result_type?: string;
  title?: string;
  url?: string;
  identifier?: string;
  channel_identifier?: string;
  channel_title?: string;
  snippet?: string;
  published_at?: string;
}

interface RankTracker {
  id: number;
  keyword_id: number;
  entity_id: number;
  entity_type: string;
  entity_identifier: string;
  entity_label?: string;
  provider: string;
  device: string;
  frequency: RefreshFrequency;
  enabled: boolean;
  daily_depth: number;
  weekly_depth: number;
  next_run_at: number;
  last_success_at?: number;
  last_error?: string;
}

interface RankObservation {
  id: number;
  tracker_id: number;
  observed_date: string;
  ts: number;
  found: boolean;
  rank?: number;
  rank_url?: string;
  checked_depth: number;
  provider: string;
}

interface RankTrackingSettings {
  enabled: boolean;
  monthly_budget_usd: number;
  daily_depth: number;
  weekly_depth: number;
}

interface KeywordIdea {
  keyword: string;
  source_keyword?: string;
  opportunity_score?: number;
  reason?: string;
  example_titles?: string[];
  top_channels?: string[];
  volume?: number | null;
  difficulty?: number | null;
  cpc?: number | null;
  term_id?: number;
  in_project?: boolean;
}

interface ContentOpportunity {
  search_engine: string;
  provider: string;
  keyword_id?: number | null;
  keyword: string;
  location_id: number;
  location_name: string;
  country_iso?: string | null;
  language_code: string;
  metrics_status: "available" | "partial" | "unavailable";
  metrics_last_refreshed_at?: number | null;
  opportunity_score?: number | null;
  result_count?: number;
  top10_count?: number;
  latest_ts?: number;
  example_titles?: string[];
  reason?: string;
  volume?: number | null;
  difficulty?: number | null;
}

interface PageRankingSummary {
  url: string;
  keywordIds: number[];
  bestRank?: number;
  latestTs?: number;
  rows: Ranking[];
}

type SearchEngine = "google" | "youtube";
type SEOProvider = "dataforseo" | "yepapi";
type RefreshFrequency = "daily" | "weekly" | "monthly";
type View = "overview" | "domains" | "keywords" | "explorer" | "library" | "settings";
type ExplorerMode = "research" | "entities";

interface ProviderStatus {
  default: string;
  providers: string[];
}

const API = "/api/apps/seo";
const keywordPageSize = 1000;
const entityPageSize = 300;
const opportunityLimit = 100;
const metricsFreshSeconds = 30 * 24 * 60 * 60;
const engines: { id: SearchEngine; label: string }[] = [
  { id: "google", label: "Google" },
  { id: "youtube", label: "YouTube" },
];
const navigation: { id: View; label: string }[] = [
  { id: "overview", label: "Overview" },
  { id: "domains", label: "Domains" },
  { id: "keywords", label: "Keywords" },
  { id: "explorer", label: "Explorer" },
  { id: "library", label: "Library" },
  { id: "settings", label: "Settings" },
];
// fieldCls has no width, for fields that set their own.
const fieldCls =
  "bg-bg-input text-text border border-border rounded px-3 py-1.5 " +
  "placeholder:text-text-dim/70 focus:outline-none focus:ring-1 focus:ring-accent " +
  "disabled:opacity-50 disabled:cursor-not-allowed";
const inputCls = `w-full ${fieldCls}`;
const buttonCls = "px-3 py-1.5 rounded border border-border hover:bg-bg-hover disabled:opacity-50";
const primaryBtn = "px-3 py-1.5 rounded bg-accent text-bg hover:opacity-90 disabled:opacity-50";

function fmt(n?: number | null): string {
  if (n === null || n === undefined) return "-";
  return n.toLocaleString();
}

function ago(ts?: number | null): string {
  if (!ts) return "earlier";
  const seconds = Math.max(0, Math.floor(Date.now() / 1000 - ts));
  if (seconds < 90) return "just now";
  const minutes = Math.round(seconds / 60);
  if (minutes < 90) return `${minutes} min ago`;
  const hours = Math.round(minutes / 60);
  if (hours < 36) return `${hours} h ago`;
  return `${Math.round(hours / 24)} days ago`;
}

// sharedNote describes a refresh that reused shared data instead of paying.
function sharedNote(outcome: FetchOutcome | null | undefined): string {
  if (!outcome) return "";
  if (outcome.joined) return "joined a fetch already running, no charge";
  if (outcome.cache_hit) return `updated ${ago(outcome.fetched_at)}, no charge`;
  return "";
}

const spendKindLabels: Record<string, string> = {
  domain: "Domain overviews and inventories",
  backlinks: "Backlinks",
  serp: "SERP searches",
  serp_tracking: "Scheduled rank checks",
  keyword_ideas: "Keyword ideas",
  keyword_metrics: "Keyword metrics",
};

// preferredLocation picks the default locale for paid searches: the one this
// project uses most, then United States English. The list is alphabetical, so
// its first entry is never a sensible default.
function preferredLocation(available: SEOLocation[], all: Map<number, SEOLocation>, usedIds: (number | undefined)[]): SEOLocation | undefined {
  const counts = new Map<string, number>();
  const localeKey = (l: SEOLocation) => `${l.country_iso || l.location_name}/${l.language_code}`;
  for (const id of usedIds) {
    const used = id ? all.get(id) : undefined;
    if (used) counts.set(localeKey(used), (counts.get(localeKey(used)) || 0) + 1);
  }
  let best: SEOLocation | undefined;
  for (const l of available) {
    const count = counts.get(localeKey(l)) || 0;
    if (count > 0 && (!best || count > (counts.get(localeKey(best)) || 0))) best = l;
  }
  return best || available.find((l) => l.country_iso === "US" && l.language_code === "en");
}

function keywordCount(n: number): string {
  return `${fmt(n)} keyword${n === 1 ? "" : "s"}`;
}

function money(value?: number | null): string {
  return value === null || value === undefined ? "-" : `$${value.toFixed(2)}`;
}

// needsMetrics is an estimate for the bulk refresh. The server decides what is
// fetched, and does not ask again for fields the provider has no data for.
function needsMetrics(keyword: Keyword): boolean {
  return keyword.volume == null || keyword.difficulty == null || !keyword.metrics_fetched_at || Date.now() / 1000 - keyword.metrics_fetched_at > metricsFreshSeconds;
}

function jobActive(job: KeywordMetricJob): boolean {
  return job.status === "pending" || job.status === "running";
}

// A job the provider answered without data is finished: asking again would
// pay for the same answer.
function jobResumable(job: KeywordMetricJob): boolean {
  return job.status === "failed" || (job.status === "partial" && job.phase !== "provider_no_data");
}

function date(ts?: number): string {
  if (!ts) return "-";
  return new Date(ts * 1000).toLocaleString();
}

function localeLabel(l?: SEOLocation): string {
  if (!l) return "No locale";
  const code = l.country_iso ? `${l.country_iso}/${l.language_code}` : l.language_code;
  return `${l.location_name} - ${code} - ${l.search_engine}`;
}

function cleanURL(raw?: string): string {
  const value = (raw || "").trim();
  if (!value) return "";
  try {
    const url = new URL(value);
    url.hash = "";
    return url.toString().replace(/\/$/, "");
  } catch {
    return value.replace(/\/$/, "");
  }
}

function pagePath(raw?: string): string {
  const value = cleanURL(raw);
  if (!value) return "-";
  try {
    const url = new URL(value);
    return `${url.pathname || "/"}${url.search || ""}`;
  } catch {
    return value;
  }
}

function hostFromURL(raw?: string): string {
  try {
    return new URL(raw || "").host;
  } catch {
    return "";
  }
}

function pageSummaries(rankings: Ranking[]): PageRankingSummary[] {
  const map = new Map<string, PageRankingSummary>();
  for (const row of rankings) {
    const url = cleanURL(row.rank_url);
    if (!url) continue;
    const existing = map.get(url) || { url, keywordIds: [], rows: [] };
    existing.rows.push(row);
    if (!existing.keywordIds.includes(row.keyword_id)) existing.keywordIds.push(row.keyword_id);
    if (row.rank !== undefined && row.rank !== null) {
      existing.bestRank = existing.bestRank === undefined ? row.rank : Math.min(existing.bestRank, row.rank);
    }
    existing.latestTs = existing.latestTs === undefined ? row.ts : Math.max(existing.latestTs, row.ts);
    map.set(url, existing);
  }
  return Array.from(map.values()).sort((a, b) => (a.bestRank || 9999) - (b.bestRank || 9999));
}

// ConfirmButton asks once more before removing something.
function ConfirmButton(props: { label: string; confirmLabel: string; disabled?: boolean; onConfirm(): void }) {
  const [asking, setAsking] = useState(false);
  if (!asking) {
    return <button type="button" className={`${buttonCls} whitespace-nowrap shrink-0`} disabled={props.disabled} onClick={() => setAsking(true)}>{props.label}</button>;
  }
  return (
    <span className="inline-flex items-center gap-2">
      <button
        type="button"
        className="px-3 py-1.5 rounded border border-red-500/30 bg-red-500/10 text-red whitespace-nowrap disabled:opacity-50"
        disabled={props.disabled}
        onClick={() => { setAsking(false); props.onConfirm(); }}
      >
        {props.confirmLabel}
      </button>
      <button type="button" className={buttonCls} onClick={() => setAsking(false)}>Cancel</button>
    </span>
  );
}

export default function SeoPanel({ projectId, installId }: NativePanelProps) {
  const [searchEngine, setSearchEngine] = useState<SearchEngine>("google");
  const [provider, setProvider] = useState<SEOProvider | "">("");
  const [providers, setProviders] = useState<string[]>([]);
  const [view, setView] = useState<View>("overview");
  const [explorerMode, setExplorerMode] = useState<ExplorerMode>("research");
  const [locations, setLocations] = useState<SEOLocation[]>([]);
  const [domains, setDomains] = useState<Domain[]>([]);
  const [keywords, setKeywords] = useState<Keyword[]>([]);
  const [entities, setEntities] = useState<SearchEntity[]>([]);
  const [selectedDomain, setSelectedDomain] = useState<Domain | null>(null);
  const [market, setMarket] = useState<{ domain: number; provider: string; id: number }>();
  const domainLocation = market && market.domain === selectedDomain?.id && market.provider === provider
    ? market.id : selectedDomain?.default_location_id;
  const [inventoryRevision, setInventoryRevision] = useState(0);
  const inventoryUpdated = useCallback(() => setInventoryRevision(n => n + 1), []);
  const [selectedKeyword, setSelectedKeyword] = useState<Keyword | null>(null);
  const [selectedEntity, setSelectedEntity] = useState<SearchEntity | null>(null);
  const [domainMetrics, setDomainMetrics] = useState<DomainMetrics | null>(null);
  const [backlinkMovement, setBacklinkMovement] = useState<BacklinkMovement | null>(null);
  const [activeBacklinks, setActiveBacklinks] = useState<Backlink[]>([]);
  const [lostBacklinks, setLostBacklinks] = useState<Backlink[]>([]);
  const [keywordMetrics, setKeywordMetrics] = useState<KeywordMetrics | null>(null);
  const [domainRankings, setDomainRankings] = useState<Ranking[]>([]);
  const [entityRankings, setEntityRankings] = useState<SearchRanking[]>([]);
  const [selectedRankURL, setSelectedRankURL] = useState<string | null>(null);
  const [pageSerpRows, setPageSerpRows] = useState<SearchRanking[]>([]);
  const [serpResults, setSerpResults] = useState<SearchRanking[]>([]);
  const [keywordIdeas, setKeywordIdeas] = useState<KeywordIdea[]>([]);
  const [ideasLocationId, setIdeasLocationId] = useState<number | undefined>();
  const [entityQuery, setEntityQuery] = useState("");
  const [opportunities, setOpportunities] = useState<ContentOpportunity[]>([]);
  const [metricJobs, setMetricJobs] = useState<KeywordMetricJob[]>([]);
  const [rankTrackers, setRankTrackers] = useState<RankTracker[]>([]);
  const [rankHistory, setRankHistory] = useState<Record<number, RankObservation[]>>({});
  const [trackingSettings, setTrackingSettings] = useState<RankTrackingSettings>({
    enabled: true,
    monthly_budget_usd: 5,
    daily_depth: 20,
    weekly_depth: 100,
  });
  const [activity, setActivity] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState("");
  const [err, setErr] = useState("");
  const [cachedRetry, setCachedRetry] = useState<CachedRetry | null>(null);

  // noteOutcome reports a cache hit and offers a forced refetch.
  function noteOutcome(outcome: FetchOutcome | null | undefined, label: string, run: () => Promise<void>): string {
    const note = sharedNote(outcome);
    if (note) {
      setCachedRetry({ label, fetchedAt: outcome?.fetched_at, run });
    } else {
      setCachedRetry(null);
    }
    return note;
  }

  const withParams = useCallback(
    (extra: Record<string, string> = {}) =>
      new URLSearchParams({ project_id: projectId, install_id: String(installId), ...extra }).toString(),
    [projectId, installId],
  );

  const api = useCallback(
    async <T,>(method: string, path: string, params: Record<string, string> = {}, body?: unknown, signal?: AbortSignal): Promise<T> => {
      const opts: RequestInit = { method, signal, credentials: "same-origin", headers: {} };
      if (body !== undefined) {
        (opts.headers as Record<string, string>)["Content-Type"] = "application/json";
        opts.body = JSON.stringify(body);
      }
      const res = await fetch(`${API}${path}?${withParams(params)}`, opts);
      if (!res.ok) throw new Error(`${res.status}: ${await res.text().catch(() => "")}`);
      const data = await res.json();
      signal?.throwIfAborted();
      return data;
    },
    [withParams],
  );

  const callTool = useCallback(
    async <T,>(tool: string, args: Record<string, unknown> = {}, signal?: AbortSignal): Promise<T> => {
      return api<T>("POST", "/tools/call", {}, { tool, args: { ...args, _project_id: projectId } }, signal);
    },
    [api, projectId],
  );

  const reloadProviders = useCallback(async (signal?: AbortSignal) => {
    const resp = await api<ProviderStatus>("GET", "/providers", {}, undefined, signal);
    const available = (resp.providers || []).filter((value) => value === "dataforseo" || value === "yepapi");
    setProviders(available);
    setProvider((current) => {
      if (current && available.includes(current)) return current;
      if (resp.default === "dataforseo" || resp.default === "yepapi") return resp.default;
      return (available[0] as SEOProvider | undefined) || "";
    });
  }, [api]);

  const reloadLocations = useCallback(async (signal?: AbortSignal) => {
    const resp = await api<{ locations: SEOLocation[] }>("GET", "/locations", { provider: "all", limit: "500" }, undefined, signal);
    setLocations(resp.locations || []);
  }, [api]);

  const reloadDomains = useCallback(async (signal?: AbortSignal) => {
    const rows = await callTool<Domain[]>("domains_list", {}, signal);
    setDomains(rows || []);
    setSelectedDomain((current) => {
      const updated = rows?.find((domain) => domain.id === current?.id);
      if (updated) return updated;
      return rows?.find((domain) => !isCompetitorDomain(domain)) || rows?.[0] || null;
    });
  }, [callTool]);

  const reloadBacklinkInsights = useCallback(async (domainId: number, signal?: AbortSignal) => {
    const providerArgs = provider ? { provider } : {};
    const [movement, active, lost] = await Promise.all([
      callTool<BacklinkMovement>("backlink_movement", { domain_id: domainId, ...providerArgs, days: 90 }, signal),
      callTool<Backlink[]>("backlinks_list", { domain_id: domainId, ...providerArgs, lost: false, limit: 20 }, signal),
      callTool<Backlink[]>("backlinks_list", { domain_id: domainId, ...providerArgs, lost: true, limit: 20 }, signal),
    ]);
    setBacklinkMovement(movement);
    setActiveBacklinks(active || []);
    setLostBacklinks(lost || []);
  }, [callTool, provider]);

  const browseBacklinks = useCallback(async (domainId: number, args: BacklinkBrowseArgs) => {
    return callTool<BacklinkPage>("backlinks_browse", {
      domain_id: domainId,
      ...(provider ? { provider } : {}),
      ...args,
    });
  }, [callTool, provider]);

  const reloadKeywords = useCallback(async (signal?: AbortSignal) => {
    const rows: Keyword[] = [];
    for (;;) {
      const page = await callTool<Keyword[]>("keywords_list", {
        ...(provider ? { provider } : {}),
        search_engine: searchEngine,
        limit: keywordPageSize,
        offset: rows.length,
      }, signal);
      rows.push(...(page || []));
      if (!page || page.length < keywordPageSize) break;
    }
    setKeywords(rows);
    setSelectedKeyword((cur) => (rows.find((r) => r.id === cur?.id) || rows[0] || null));
  }, [callTool, provider, searchEngine]);

  const reloadEntities = useCallback(async (signal?: AbortSignal) => {
    const rows = await callTool<SearchEntity[]>("entities_list", {
      search_engine: searchEngine,
      limit: entityPageSize,
      ...(entityQuery ? { query: entityQuery } : {}),
    }, signal);
    setEntities(rows || []);
    setSelectedEntity((cur) => (rows?.find((r) => r.id === cur?.id) || rows?.[0] || null));
  }, [callTool, entityQuery, searchEngine]);

  const reloadOpportunities = useCallback(async (signal?: AbortSignal) => {
    const resp = await callTool<{ items: ContentOpportunity[] }>("content_opportunities", {
      search_engine: searchEngine,
      ...(provider ? { provider } : {}),
      limit: opportunityLimit,
    }, signal);
    setOpportunities(resp.items || []);
  }, [callTool, provider, searchEngine]);

  const mergeMetricJobs = useCallback((rows: KeywordMetricJob[]) => {
    setMetricJobs((current) => {
      const byId = new Map<number, KeywordMetricJob>(current.map((job) => [job.id, job]));
      for (const job of rows) byId.set(job.id, job);
      return Array.from(byId.values()).sort((a, b) => b.id - a.id).slice(0, 20);
    });
  }, []);

  const reloadMetricJobs = useCallback(async (signal?: AbortSignal) => {
    const response = await api<{ jobs: KeywordMetricJob[] }>("GET", "/keyword-metric-jobs", {}, undefined, signal);
    setMetricJobs(response.jobs || []);
  }, [api]);

  const reloadTrackingSettings = useCallback(async (signal?: AbortSignal) => {
    const settings = await api<RankTrackingSettings>("GET", "/rank-tracking/settings", {}, undefined, signal);
    setTrackingSettings(settings);
  }, [api]);

  const reloadRankTracking = useCallback(async (keywordId: number, signal?: AbortSignal) => {
    const response = await api<{ trackers: RankTracker[] }>("GET", "/rank-tracking", { keyword_id: String(keywordId) }, undefined, signal);
    const trackers = response.trackers || [];
    setRankTrackers(trackers);
    const entries = await Promise.all(trackers.map(async (tracker) => {
      const result = await api<{ history: RankObservation[] }>("GET", "/rank-history", {
        tracker_id: String(tracker.id),
        limit: "400",
      }, undefined, signal);
      return [tracker.id, result.history || []] as const;
    }));
    setRankHistory(Object.fromEntries(entries));
  }, [api]);

  const reloadAll = useCallback(async () => {
    setBusy(true);
    setErr("");
    try {
      await Promise.all([
        reloadProviders(), reloadLocations(), reloadDomains(), reloadKeywords(),
        reloadEntities(), reloadOpportunities(), reloadMetricJobs(), reloadTrackingSettings(),
      ]);
      setStatus("Updated");
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }, [reloadDomains, reloadEntities, reloadKeywords, reloadLocations, reloadMetricJobs, reloadOpportunities, reloadProviders, reloadTrackingSettings]);

  useEffect(() => {
    setSelectedKeyword(null);
    setSelectedEntity(null);
    setSerpResults([]);
    setKeywordIdeas([]);
  }, [provider, searchEngine]);

  useEffect(() => {
    const controller = new AbortController();
    setBusy(true);
    setErr("");
    Promise.all([
      reloadProviders(controller.signal), reloadLocations(controller.signal),
      reloadDomains(controller.signal), reloadMetricJobs(controller.signal),
      reloadTrackingSettings(controller.signal),
    ]).catch((e) => {
      if (!controller.signal.aborted) setErr((e as Error).message);
    }).finally(() => {
      if (!controller.signal.aborted) setBusy(false);
    });
    return () => controller.abort();
  }, [reloadProviders, reloadLocations, reloadDomains, reloadMetricJobs, reloadTrackingSettings]);

  useEffect(() => {
    const controller = new AbortController();
    Promise.all([
      reloadKeywords(controller.signal), reloadOpportunities(controller.signal),
    ]).catch((e) => {
      if (!controller.signal.aborted) setErr((e as Error).message);
    });
    return () => controller.abort();
  }, [reloadKeywords, reloadOpportunities]);

  // Separate, because searching tracked results reloads only this list.
  useEffect(() => {
    const controller = new AbortController();
    reloadEntities(controller.signal).catch((e) => {
      if (!controller.signal.aborted) setErr((e as Error).message);
    });
    return () => controller.abort();
  }, [reloadEntities]);

  useEffect(() => {
    setDomainMetrics(null);
    setDomainRankings([]);
    setBacklinkMovement(null);
    setActiveBacklinks([]);
    setLostBacklinks([]);
    setSelectedRankURL(null);
    if (!selectedDomain || view !== "domains") return;
    const controller = new AbortController();
    const signal = controller.signal;
    Promise.all([
      callTool<{ domain: Domain; metrics: DomainMetrics | null }>("domains_get", { id: selectedDomain.id, location_id: domainLocation, ...(provider ? { provider } : {}) }, signal)
        .then((r) => setDomainMetrics(r.metrics || null)),
      callTool<Ranking[]>("rankings_for_domain", { domain_id: selectedDomain.id, location_id: domainLocation, ...(provider ? { provider } : {}), limit: 500 }, signal)
        .then((rows) => setDomainRankings(rows || [])),
      reloadBacklinkInsights(selectedDomain.id, signal),
    ]).catch((e) => { if (!signal.aborted) setErr((e as Error).message); });
    return () => controller.abort();
  }, [callTool, provider, reloadBacklinkInsights, selectedDomain, view, domainLocation, inventoryRevision]);

  useEffect(() => {
    if (!selectedRankURL && domainRankings.length > 0) {
      const first = pageSummaries(domainRankings)[0];
      if (first) setSelectedRankURL(first.url);
    }
  }, [domainRankings, selectedRankURL]);

  useEffect(() => {
    setPageSerpRows([]);
    if (!selectedRankURL || view !== "domains") return;
    const ids = Array.from(new Set(domainRankings.filter((r) => cleanURL(r.rank_url) === selectedRankURL).map((r) => r.keyword_id)));
    if (ids.length === 0) return;
    const controller = new AbortController();
    // The tool accepts at most 200 IDs, even when a page ranks for more keywords.
    const batches = [];
    for (let start = 0; start < ids.length; start += 200) {
      batches.push(callTool<SearchRanking[]>("rankings_for_keywords", {
        keyword_ids: ids.slice(start, start + 200), ...(provider ? { provider } : {}), limit: 1000,
      }, controller.signal));
    }
    Promise.all(batches).then((rows) => setPageSerpRows(rows.flat()))
      .catch((e) => { if (!controller.signal.aborted) setErr((e as Error).message); });
    return () => controller.abort();
  }, [callTool, domainRankings, provider, selectedRankURL, view]);

  useEffect(() => {
    setKeywordMetrics(null);
    setSerpResults([]);
    setRankTrackers([]);
    setRankHistory({});
    if (!selectedKeyword || (view !== "keywords" && view !== "explorer")) return;
    const controller = new AbortController();
    const signal = controller.signal;
    Promise.all([
      callTool<{ keyword: Keyword; metrics: KeywordMetrics | null }>("keywords_get", { id: selectedKeyword.id, ...(provider ? { provider } : {}) }, signal)
        .then((r) => setKeywordMetrics(r.metrics || null)),
      callTool<SearchRanking[]>("rankings_for_keyword", { keyword_id: selectedKeyword.id, ...(provider ? { provider } : {}), limit: 100 }, signal)
        .then((rows) => setSerpResults(rows || [])),
      ...(view === "keywords" ? [reloadRankTracking(selectedKeyword.id, signal)] : []),
    ]).catch((e) => { if (!signal.aborted) setErr((e as Error).message); });
    return () => controller.abort();
  }, [callTool, provider, reloadRankTracking, searchEngine, selectedKeyword, view]);

  useEffect(() => {
    setEntityRankings([]);
    if (!selectedEntity || view !== "explorer") return;
    const controller = new AbortController();
    callTool<SearchRanking[]>("rankings_for_entity", { entity_id: selectedEntity.id, ...(provider ? { provider } : {}), limit: 200 }, controller.signal)
      .then((rows) => setEntityRankings(rows || []))
      .catch((e) => { if (!controller.signal.aborted) setErr((e as Error).message); });
    return () => controller.abort();
  }, [callTool, provider, selectedEntity, view]);

  const filteredLocations = useMemo(
    () => locations.filter((l) => l.search_engine === searchEngine && (!provider || l.provider === provider)),
    [locations, provider, searchEngine],
  );

  const locationById = useMemo(() => {
    const m = new Map<number, SEOLocation>();
    for (const l of locations) m.set(l.id, l);
    return m;
  }, [locations]);

  const usedLocationIds = useMemo(
    () => [...keywords.map((k) => k.location_id), ...domains.filter((d) => !isCompetitorDomain(d)).map((d) => d.default_location_id)],
    [domains, keywords],
  );
  const defaultLocation = useMemo(
    () => preferredLocation(filteredLocations, locationById, usedLocationIds),
    [filteredLocations, locationById, usedLocationIds],
  );
  const googleLocations = useMemo(
    () => locations.filter((l) => l.search_engine === "google" && (!provider || l.provider === provider)),
    [locations, provider],
  );
  const defaultGoogleLocation = useMemo(
    () => preferredLocation(googleLocations, locationById, usedLocationIds),
    [googleLocations, locationById, usedLocationIds],
  );

  // attempt shows a failed add or remove in the error banner. It returns
  // false so forms keep what was typed.
  async function attempt(action: () => Promise<void>): Promise<boolean> {
    setErr("");
    setBusy(true);
    try {
      await action();
      return true;
    } catch (e) {
      setErr((e as Error).message);
      return false;
    } finally {
      setBusy(false);
    }
  }

  const pushActivity = useCallback((message: string) => {
    const stamp = new Date().toLocaleTimeString();
    setActivity((rows) => [`${stamp} - ${message}`, ...rows].slice(0, 20));
  }, []);

  async function syncLocations() {
    setBusy(true);
    setErr("");
    try {
      const r = await api<Record<string, unknown>>("POST", "/locations/sync", provider ? { provider } : {});
      await reloadLocations();
      setStatus(`Synced ${fmt(Number(r.rows_upserted || 0))} locales`);
      pushActivity(`Synced ${fmt(Number(r.rows_upserted || 0))} ${provider || "provider"} locales`);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function refreshDomain(domain: Domain, force = false) {
    setBusy(true);
    setErr("");
    try {
      const loc = (domain.id === selectedDomain?.id && domainLocation) || domain.default_location_id || defaultGoogleLocation?.id;
      if (!loc) throw new Error("Choose a search location for this domain first, or sync locations in Settings.");
      const params = {
        ...(loc ? { location_id: String(loc) } : {}),
        ...(provider ? { provider } : {}),
        ...(force ? { force: "true" } : {}),
      };
      const outcome = await api<FetchOutcome & {status?: string}>(
        "POST",
        `/domains/${domain.id}/refresh`,
        params,
      );
      if (outcome.status === "running") {
        setStatus("Inventory running. Open Monitoring for progress and results.");
        return;
      }
      await reloadDomains();
      setSelectedDomain(domain);
      const [detail, rows] = await Promise.all([
        callTool<{ domain: Domain; metrics: DomainMetrics | null }>("domains_get", { id: domain.id, location_id: loc, ...(provider ? { provider } : {}) }),
        callTool<Ranking[]>("rankings_for_domain", { domain_id: domain.id, location_id: loc, ...(provider ? { provider } : {}), limit: 500 }),
      ]);
      setDomainMetrics(detail.metrics || null);
      setDomainRankings(rows || []);
      const label = "Domain metrics";
      const note = noteOutcome(outcome, `${label} for ${domain.host}`, () => refreshDomain(domain, true));
      setStatus(note ? `${label} ${note}` : `${label} refreshed`);
      pushActivity(`${label} ${note || "refreshed"} for ${domain.host}`);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function refreshKeyword(keyword: Keyword, force = false) {
    setBusy(true);
    setErr("");
    try {
      const result = await api<KeywordRefreshResult>("POST", `/keywords/${keyword.id}/refresh`, {
        location_id: String(keyword.location_id),
        ...(provider ? { provider } : {}),
        ...(force ? { force: "true" } : {}),
      });
      await reloadKeywords();
      setSelectedKeyword(keyword);
      const detail = await callTool<{ keyword: Keyword; metrics: KeywordMetrics | null }>("keywords_get", { id: keyword.id, ...(provider ? { provider } : {}) });
      setKeywordMetrics(detail.metrics || null);
      const unavailable = result.unavailable || [];
      const note = noteOutcome(result, `Metrics for ${keyword.text}`, () => refreshKeyword(keyword, true));
      const message = note
        ? `Keyword metrics ${note}`
        : result.status === "partial"
        ? `Keyword refreshed; ${unavailable.join(" and ") || "some metrics"} unavailable from provider`
        : "Keyword refreshed";
      setStatus(message);
      pushActivity(`${message}: ${keyword.text}`);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  // Follows running metric jobs without blocking the panel, including jobs
  // started before it was opened.
  const activeJobIds = metricJobs.filter(jobActive).map((job) => job.id).join(",");
  useEffect(() => {
    if (!activeJobIds) return;
    const controller = new AbortController();
    const ids = activeJobIds.split(",");
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const jobs = await Promise.all(ids.map((id) =>
          api<KeywordMetricJob>("GET", `/keyword-metric-jobs/${id}`, {}, undefined, controller.signal)));
        const finished = jobs.filter((job) => !jobActive(job));
        if (finished.length > 0) {
          await reloadKeywords(controller.signal);
          const missing = finished.reduce((total, job) => total + (job.incomplete_keywords || 0), 0);
          const total = finished.reduce((sum, job) => sum + job.total_keywords, 0);
          const message = finished.some(jobResumable)
            ? "Keyword metrics refresh stopped before the end"
            : `Refreshed metrics for ${keywordCount(total)}${missing > 0 ? `; the provider has only partial data for ${fmt(missing)}` : ""}`;
          setStatus(message);
          pushActivity(message);
        }
        mergeMetricJobs(jobs);
      } catch {
        // A missed poll is not a failed job; try again.
      }
      if (!controller.signal.aborted) timer = setTimeout(poll, 1500);
    };
    timer = setTimeout(poll, 1000);
    return () => { controller.abort(); clearTimeout(timer); };
  }, [activeJobIds, api, mergeMetricJobs, pushActivity, reloadKeywords]);

  const refreshAllKeywordMetrics = () => attempt(async () => {
    if (provider === "yepapi") {
      for (let start = 0; start < keywords.length; start += 5) {
        setStatus(`Refreshing ${fmt(start)} of ${fmt(keywords.length)} keywords`);
        await Promise.all(keywords.slice(start, start + 5).map((keyword) =>
          api<Record<string, unknown>>("POST", `/keywords/${keyword.id}/refresh`, {
            location_id: String(keyword.location_id),
            provider: "yepapi",
          })));
      }
      await reloadKeywords();
      setStatus(`Refreshed metrics for ${fmt(keywords.length)} keywords`);
      pushActivity(`Refreshed metrics for ${fmt(keywords.length)} keywords with YepAPI`);
      return;
    }
    const response = await api<{ jobs: KeywordMetricJob[] }>("POST", "/keyword-metric-jobs", {}, {
      keyword_ids: keywords.map((keyword) => keyword.id),
      ...(provider ? { provider } : {}),
    });
    mergeMetricJobs(response.jobs || []);
    setStatus(`Refreshing metrics for ${keywordCount(keywords.length)}`);
  });

  const resumeMetricJob = (job: KeywordMetricJob) => attempt(async () => {
    await api<Record<string, unknown>>("POST", `/keyword-metric-jobs/${job.id}/resume`);
    mergeMetricJobs([{ ...job, status: "pending", phase: "queued", last_error: "" }]);
    setStatus("Resuming the metrics refresh");
    pushActivity("Resumed a keyword metrics refresh");
  });

  const addIdeas = (ideas: KeywordIdea[]) => attempt(async () => {
    const termIds = ideas.flatMap((idea) => idea.term_id ? [idea.term_id] : []);
    if (termIds.length > 0) await callTool("keywords_add_from_library", { term_ids: termIds });
    for (const idea of ideas) {
      if (idea.term_id) continue;
      await callTool("keywords_add", {
        ...(provider ? { provider } : {}), text: idea.keyword, location_id: ideasLocationId, search_engine: searchEngine,
      });
    }
    const added = new Set(ideas.map((idea) => idea.keyword));
    setKeywordIdeas((current) => current.map((idea) => added.has(idea.keyword) ? { ...idea, in_project: true } : idea));
    await reloadKeywords();
    setStatus(`Added ${fmt(ideas.length)} keyword${ideas.length === 1 ? "" : "s"}`);
  });

  async function refreshKeywordSERP(keyword: Keyword, force = false) {
    setBusy(true);
    setErr("");
    try {
      const resp = await callTool<{ results: SearchRanking[]; count: number } & FetchOutcome>("serp_search", {
        ...(provider ? { provider } : {}),
        search_engine: keyword.search_engine || searchEngine,
        keyword_id: keyword.id,
        location_id: keyword.location_id,
        depth: 20,
        ...(force ? { force: true } : {}),
      });
      setSerpResults(resp.results || []);
      await Promise.all([reloadEntities(), reloadOpportunities()]);
      const note = noteOutcome(resp, `Results for ${keyword.text}`, () => refreshKeywordSERP(keyword, true));
      setStatus(note ? `${fmt(resp.count || 0)} results ${note}` : `Cached ${fmt(resp.count || 0)} ${(keyword.search_engine || searchEngine)} results`);
      pushActivity(`Searched ${(keyword.search_engine || searchEngine)}: ${keyword.text}`);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function enableRankTracking(keyword: Keyword, target: string, frequency: RefreshFrequency) {
    setBusy(true);
    setErr("");
    try {
      const [kind, rawId] = target.split(":");
      const id = Number(rawId);
      await api("POST", "/rank-tracking", {}, {
        keyword_id: keyword.id,
        ...(kind === "domain" ? { domain_id: id } : { entity_id: id }),
        provider: "dataforseo",
        device: "desktop",
        frequency,
        daily_depth: trackingSettings.daily_depth,
        weekly_depth: trackingSettings.weekly_depth,
      });
      await reloadRankTracking(keyword.id);
      setStatus(`${frequency[0].toUpperCase()}${frequency.slice(1)} rank tracking enabled`);
      pushActivity(`Enabled ${frequency} DataForSEO rank tracking: ${keyword.text}`);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function changeRankTrackingFrequency(keyword: Keyword, trackerId: number, frequency: RefreshFrequency) {
    setBusy(true);
    setErr("");
    try {
      await api("PATCH", `/rank-tracking/${trackerId}`, {}, { frequency });
      await reloadRankTracking(keyword.id);
      setStatus(`Rank tracking changed to ${frequency}`);
      pushActivity(`Changed rank tracking to ${frequency}: ${keyword.text}`);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function disableRankTracking(keyword: Keyword, trackerId: number) {
    setBusy(true);
    setErr("");
    try {
      await api("DELETE", `/rank-tracking/${trackerId}`);
      await reloadRankTracking(keyword.id);
      setStatus("Rank tracking disabled; history retained");
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function saveTrackingSettings(settings: RankTrackingSettings) {
    setBusy(true);
    setErr("");
    try {
      const saved = await api<RankTrackingSettings>("PATCH", "/rank-tracking/settings", {}, settings);
      setTrackingSettings(saved);
      setStatus("Rank tracking budget saved");
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function runSerp(keyword: string, locationId: number, depth: number, force = false) {
    setBusy(true);
    setErr("");
    try {
      const resp = await callTool<{ results: SearchRanking[]; count: number } & FetchOutcome>("serp_search", {
        ...(provider ? { provider } : {}),
        search_engine: searchEngine,
        keyword,
        location_id: locationId,
        depth,
        ...(force ? { force: true } : {}),
      });
      setSerpResults(resp.results || []);
      await Promise.all([reloadEntities(), reloadOpportunities()]);
      const note = noteOutcome(resp, `Results for ${keyword}`, () => runSerp(keyword, locationId, depth, true));
      setStatus(note ? `${fmt(resp.count || 0)} results ${note}` : `Cached ${fmt(resp.count || 0)} ${searchEngine} results`);
      pushActivity(`Searched ${searchEngine}: ${keyword}`);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function findIdeas(seedKeywords: string[], locationId: number, limit: number, refresh: boolean, force = false) {
    setBusy(true);
    setErr("");
    try {
      const resp = await callTool<{ items: KeywordIdea[] } & FetchOutcome>("keyword_ideas", {
        ...(provider ? { provider } : {}),
        search_engine: searchEngine,
        seed_keywords: seedKeywords,
        location_id: locationId,
        limit,
        refresh,
        ...(force ? { force: true } : {}),
      });
      setKeywordIdeas(resp.items || []);
      setIdeasLocationId(locationId);
      await Promise.all([reloadEntities(), reloadOpportunities()]);
      const note = noteOutcome(resp, "Keyword ideas", () => findIdeas(seedKeywords, locationId, limit, true, true));
      setStatus(`Found ${fmt((resp.items || []).length)} ideas${note ? `, ${note}` : ""}`);
      pushActivity(`Generated ${searchEngine} ideas from ${seedKeywords.length} seed keyword${seedKeywords.length === 1 ? "" : "s"}`);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  const ideaKeywords = useMemo(
    () => new Set(keywords.filter((k) => k.location_id === ideasLocationId).map((k) => k.text.toLowerCase())),
    [ideasLocationId, keywords],
  );

  return (
    <div className="h-full min-h-0 flex flex-col text-text bg-bg">
      <div className="px-6 border-b border-border flex flex-wrap items-center justify-between gap-4">
        <div className="flex flex-wrap items-center gap-6 min-w-0">
          <div className="py-4 shrink-0">
            <h1 className="text-lg font-semibold leading-none">SEO</h1>
            <div className="mt-1 text-xs text-text-dim">Search performance</div>
          </div>
          <nav className="flex items-stretch self-stretch" aria-label="SEO workspace">
            {navigation.map((item) => (
              <button
                key={item.id}
                type="button"
                onClick={() => setView(item.id)}
                className={`px-4 border-b-2 text-sm ${view === item.id ? "border-accent text-text" : "border-transparent text-text-dim hover:text-text"}`}
              >
                {item.label}
              </button>
            ))}
          </nav>
        </div>
        <div className="flex items-center gap-2 text-xs text-text-dim">
          {busy && <span>loading...</span>}
          {status && !busy && <span>{status}</span>}
          <button type="button" className={buttonCls} onClick={reloadAll} disabled={busy}>
            Reload cached data
          </button>
        </div>
      </div>

      {err && (
        <div className="mx-6 mt-4 p-3 rounded border border-red-500/30 bg-red-500/10 text-sm text-red whitespace-pre-wrap">
          {err}
        </div>
      )}

      {cachedRetry && !err && (
        <div className="mx-6 mt-4 px-3 py-2 rounded border border-border bg-bg-hover text-sm flex flex-wrap items-center justify-between gap-3">
          <span className="text-text-dim">
            {cachedRetry.label}: shared data updated {ago(cachedRetry.fetchedAt)}. No charge.
          </span>
          <span className="flex items-center gap-2">
            <button
              type="button"
              className={buttonCls}
              disabled={busy}
              onClick={() => {
                const retry = cachedRetry;
                setCachedRetry(null);
                void retry.run();
              }}
            >
              Fetch new data
            </button>
            <button type="button" className="px-2 py-1.5 text-text-dim hover:text-text" onClick={() => setCachedRetry(null)} aria-label="Dismiss">
              Dismiss
            </button>
          </span>
        </div>
      )}

      {view === "overview" && (
        <OverviewView
          domains={domains}
          keywords={keywords}
          opportunities={opportunities}
          activity={activity}
          onOpenDomain={(domain) => {
            setSelectedDomain(domain);
            setView("domains");
          }}
          onGoToDomains={() => setView("domains")}
          onGoToKeywords={() => setView("keywords")}
          onGoToExplorer={() => setView("explorer")}
        />
      )}

      {view === "domains" && (
        <DomainsView
          links={{api, callTool, provider, reload: reloadBacklinkInsights}}
          inventoryBound={providers.includes("dataforseo")}
          inventoryUpdated={inventoryUpdated}
          market={domainLocation}
          onMarket={(id) => selectedDomain && setMarket({domain: selectedDomain.id, provider, id})}
          domains={domains}
          locations={googleLocations}
          selected={selectedDomain}
          metrics={domainMetrics}
          backlinkMovement={backlinkMovement}
          activeBacklinks={activeBacklinks}
          lostBacklinks={lostBacklinks}
          rankings={domainRankings}
          pageSerpRows={pageSerpRows}
          selectedRankURL={selectedRankURL}
          onSelectRankURL={setSelectedRankURL}
          onSelect={setSelectedDomain}
          defaultLocation={defaultGoogleLocation}
          onAdd={(host, label, locationId) => attempt(async () => {
            const d = await callTool<Domain>("domains_add", { ...(provider ? { provider } : {}), host, label, location_id: locationId, search_engine: "google" });
            await reloadDomains();
            setSelectedDomain(d);
          })}
          onRemove={(id) => attempt(async () => {
            await callTool("domains_remove", { id });
            setSelectedDomain(null);
            await reloadDomains();
          })}
          onRefresh={refreshDomain}
          onBrowseBacklinks={browseBacklinks}
          locationById={locationById}
          busy={busy}
        />
      )}

      {view === "explorer" && (
        <div className="flex-1 min-h-0 flex flex-col">
          <WorkspaceToolbar
            title="Explorer"
            description="Research live search results, content opportunities, and tracked competitors."
            searchEngine={searchEngine}
            onSearchEngine={setSearchEngine}
            modes={[
              { id: "research", label: "Research" },
              { id: "entities", label: "Tracked results" },
            ]}
            mode={explorerMode}
            onMode={(mode) => setExplorerMode(mode as ExplorerMode)}
          />
          {explorerMode === "research" ? (
            <DiscoverView
              searchEngine={searchEngine}
              locations={filteredLocations}
              busy={busy}
              serpResults={serpResults}
              keywordIdeas={keywordIdeas}
              opportunities={opportunities}
              defaultLocation={defaultLocation}
              onSync={syncLocations}
              onSearch={(keyword, locationId, depth) => runSerp(keyword, locationId, depth)}
              onIdeas={(seeds, locationId, limit, refresh) => findIdeas(seeds, locationId, limit, refresh)}
              projectKeywords={ideaKeywords}
              onAddIdeas={addIdeas}
            />
          ) : (
            <EntitiesView
              searchEngine={searchEngine}
              entities={entities}
              selected={selectedEntity}
              rankings={entityRankings}
              locations={filteredLocations}
              locationById={locationById}
              busy={busy}
              onSearch={setEntityQuery}
              onSelect={setSelectedEntity}
              onAdd={(payload) => attempt(async () => {
                const entity = await callTool<SearchEntity>("entities_add", {
                  ...(provider ? { provider } : {}),
                  search_engine: searchEngine,
                  entity_type: payload.entityType,
                  identifier: payload.identifier,
                  label: payload.label,
                  url: payload.url,
                  location_id: payload.locationId,
                });
                await reloadEntities();
                setSelectedEntity(entity);
              })}
              onRemove={(id) => attempt(async () => {
                await callTool("entities_remove", { id });
                setSelectedEntity(null);
                await reloadEntities();
              })}
            />
          )}
        </div>
      )}

      {view === "keywords" && (
        <div className="flex-1 min-h-0 flex flex-col">
        <WorkspaceToolbar
          title="Keywords"
          description="Track search demand, rankings, and refresh schedules."
          searchEngine={searchEngine}
          onSearchEngine={setSearchEngine}
        />
        <KeywordsView
          keywords={keywords}
          locations={filteredLocations}
          selected={selectedKeyword}
          metrics={keywordMetrics}
          serpResults={serpResults}
          domains={domains}
          entities={entities}
          rankTrackers={rankTrackers}
          rankHistory={rankHistory}
          trackingSettings={trackingSettings}
          searchEngine={searchEngine}
          onSelect={setSelectedKeyword}
          defaultLocation={defaultLocation}
          onAdd={(text, locationId) => attempt(async () => {
            const k = await callTool<Keyword>("keywords_add", { ...(provider ? { provider } : {}), text, location_id: locationId, search_engine: searchEngine });
            await reloadKeywords();
            setSelectedKeyword(k);
          })}
          onRemove={(id) => attempt(async () => {
            await callTool("keywords_remove", { id });
            setSelectedKeyword(null);
            await reloadKeywords();
          })}
          onRefresh={refreshKeyword}
          onRefreshAll={refreshAllKeywordMetrics}
          metricJobs={metricJobs}
          onResumeJob={resumeMetricJob}
          onRefreshSERP={refreshKeywordSERP}
          onEnableTracking={enableRankTracking}
          onChangeTrackingFrequency={changeRankTrackingFrequency}
          onDisableTracking={disableRankTracking}
          onSaveTrackingSettings={saveTrackingSettings}
          locationById={locationById}
          busy={busy}
        />
        </div>
      )}

      {view === "library" && (
        <LibraryView
          callTool={callTool}
          locations={locations}
          defaultLocation={defaultGoogleLocation}
          searchEngine={searchEngine}
          onSearchEngine={setSearchEngine}
          busy={busy}
          onAdded={async (message) => {
            await Promise.all([reloadKeywords(), reloadDomains()]);
            setStatus(message);
            pushActivity(message);
          }}
          onError={(message) => setErr(message)}
        />
      )}

      {view === "settings" && (
        <SettingsView
          providers={providers}
          defaultProvider={provider}
          locations={locations}
          activity={activity}
          onSync={syncLocations}
          busy={busy}
          callTool={callTool}
        />
      )}
    </div>
  );
}

function isCompetitorDomain(domain: Domain): boolean {
  return (domain.label || "").toLowerCase().includes("competitor");
}

function OverviewView(props: {
  domains: Domain[];
  keywords: Keyword[];
  opportunities: ContentOpportunity[];
  activity: string[];
  onOpenDomain(domain: Domain): void;
  onGoToDomains(): void;
  onGoToKeywords(): void;
  onGoToExplorer(): void;
}) {
  const sites = props.domains.filter((domain) => !isCompetitorDomain(domain));
  const competitors = props.domains.filter(isCompetitorDomain);
  return (
    <div className="flex-1 min-h-0 overflow-auto">
      <div className="max-w-7xl mx-auto p-6 space-y-6">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div>
            <h2 className="text-2xl font-semibold">Overview</h2>
            <p className="mt-1 text-sm text-text-dim">Your sites, tracked search demand, and recent SEO work in one place.</p>
          </div>
          <button type="button" className={primaryBtn} onClick={props.onGoToDomains}>Add or find a domain</button>
        </div>

        <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
          {[
            ["Your sites", sites.length, "Domains you added"],
            ["Competitors", competitors.length, "Discovered from search results"],
            ["Keywords", props.keywords.length, "In the selected search engine"],
            ["Opportunities", props.opportunities.length, props.opportunities.length === opportunityLimit ? `Newest ${opportunityLimit} shown` : "From cached search research"],
          ].map(([label, value, hint]) => (
            <div key={String(label)} className="border border-border rounded p-4 bg-bg-card">
              <div className="text-xs text-text-dim">{label}</div>
              <div className="mt-2 text-3xl font-semibold tabular-nums">{fmt(Number(value))}</div>
              <div className="mt-1 text-xs text-text-dim">{hint}</div>
            </div>
          ))}
        </div>

        <div className="grid grid-cols-1 xl:grid-cols-[minmax(0,1fr)_360px] gap-5">
          <section className="border border-border rounded overflow-hidden">
            <div className="px-4 py-3 border-b border-border flex items-center justify-between gap-3">
              <div>
                <h3 className="font-semibold">Your sites</h3>
                <div className="text-xs text-text-dim">Open a site to inspect rankings and backlinks.</div>
              </div>
              <button type="button" className={buttonCls} onClick={props.onGoToDomains}>Browse all domains</button>
            </div>
            {sites.length === 0 ? (
              <div className="p-8 text-center">
                <div className="font-medium">No site added yet</div>
                <div className="mt-1 text-sm text-text-dim">Add your main domain first. Competitors will stay separate.</div>
                <button type="button" className={`${primaryBtn} mt-4`} onClick={props.onGoToDomains}>Add a domain</button>
              </div>
            ) : (
              <div className="divide-y divide-border">
                {sites.slice(0, 8).map((domain) => (
                  <button key={domain.id} type="button" onClick={() => props.onOpenDomain(domain)} className="w-full px-4 py-3 text-left hover:bg-bg-hover flex items-center justify-between gap-4">
                    <div className="min-w-0">
                      <div className="font-medium truncate">{domain.host}</div>
                      <div className="text-xs text-text-dim truncate">{domain.label || "Tracked site"}</div>
                    </div>
                    <span className="text-sm text-text-dim">Open →</span>
                  </button>
                ))}
              </div>
            )}
          </section>

          <div className="space-y-5">
            <section className="border border-border rounded p-4 space-y-3">
              <div>
                <h3 className="font-semibold">Start here</h3>
                <div className="text-xs text-text-dim">Common SEO workflows</div>
              </div>
              <button type="button" className="w-full border border-border rounded p-3 text-left hover:bg-bg-hover" onClick={props.onGoToDomains}>
                <div className="text-sm font-medium">Inspect a domain</div>
                <div className="text-xs text-text-dim">Metrics, ranked pages, and backlinks</div>
              </button>
              <button type="button" className="w-full border border-border rounded p-3 text-left hover:bg-bg-hover" onClick={props.onGoToKeywords}>
                <div className="text-sm font-medium">Track a keyword</div>
                <div className="text-xs text-text-dim">Volumes, SERPs, and rank history</div>
              </button>
              <button type="button" className="w-full border border-border rounded p-3 text-left hover:bg-bg-hover" onClick={props.onGoToExplorer}>
                <div className="text-sm font-medium">Research search results</div>
                <div className="text-xs text-text-dim">Explore Google or YouTube</div>
              </button>
            </section>
            <section className="border border-border rounded overflow-hidden">
              <div className="px-4 py-3 border-b border-border font-semibold">Recent activity</div>
              <div className="max-h-64 overflow-auto">
                <ActivityFeed rows={props.activity.slice(0, 8)} />
              </div>
            </section>
          </div>
        </div>
      </div>
    </div>
  );
}

function WorkspaceToolbar(props: {
  title: string;
  description: string;
  searchEngine: SearchEngine;
  onSearchEngine(engine: SearchEngine): void;
  modes?: { id: string; label: string }[];
  mode?: string;
  onMode?(mode: string): void;
}) {
  return (
    <div className="px-6 py-3 border-b border-border flex flex-wrap items-center justify-between gap-4">
      <div>
        <h2 className="font-semibold">{props.title}</h2>
        <div className="text-xs text-text-dim">{props.description}</div>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        {props.modes && props.onMode && (
          <div className="flex rounded border border-border overflow-hidden text-xs">
            {props.modes.map((item) => (
              <button key={item.id} type="button" onClick={() => props.onMode!(item.id)} className={`px-3 py-1.5 ${props.mode === item.id ? "bg-bg-hover text-text" : "text-text-dim hover:text-text"}`}>
                {item.label}
              </button>
            ))}
          </div>
        )}
        <div className="flex rounded border border-border overflow-hidden text-xs" aria-label="Search engine">
          {engines.map((engine) => (
            <button key={engine.id} type="button" onClick={() => props.onSearchEngine(engine.id)} className={`px-3 py-1.5 ${props.searchEngine === engine.id ? "bg-bg-hover text-text" : "text-text-dim hover:text-text"}`}>
              {engine.label}
            </button>
          ))}
        </div>
      </div>
    </div>
  );
}

function SettingsView(props: {
  providers: string[];
  defaultProvider: string;
  locations: SEOLocation[];
  activity: string[];
  onSync(): Promise<void>;
  busy: boolean;
  callTool<T>(tool: string, args?: Record<string, unknown>): Promise<T>;
}) {
  const [section, setSection] = useState<"sources" | "sharing" | "locations" | "activity">("sources");
  const [filter, setFilter] = useState("");
  const rows = props.locations.filter((location) => localeLabel(location).toLowerCase().includes(filter.toLowerCase())).slice(0, 500);
  const providerName = (value: string) => value === "dataforseo" ? "DataForSEO" : value === "yepapi" ? "YepAPI" : value;
  return (
    <div className="flex-1 min-h-0 flex">
      <aside className="w-64 border-r border-border p-4 space-y-1">
        <div className="px-2 pb-3">
          <h2 className="font-semibold">Settings</h2>
          <div className="text-xs text-text-dim">Data refresh and workspace setup</div>
        </div>
        {([
          ["sources", "Data sources"],
          ["sharing", "Sharing and spend"],
          ["locations", "Search locations"],
          ["activity", "Activity"],
        ] as const).map(([id, label]) => (
          <button key={id} type="button" onClick={() => setSection(id)} className={`w-full text-left px-3 py-2 rounded text-sm ${section === id ? "bg-bg-hover text-text" : "text-text-dim hover:text-text"}`}>{label}</button>
        ))}
      </aside>
      <div className="flex-1 min-w-0 overflow-auto p-6">
        {section === "sources" && (
          <div className="max-w-3xl space-y-5">
            <div>
              <h3 className="text-xl font-semibold">Data sources</h3>
              <p className="mt-1 text-sm text-text-dim">These integrations power explicit refresh actions. Cached browsing never calls them.</p>
            </div>
            <div className="space-y-3">
              {props.providers.length === 0 ? (
                <div className="border border-dashed border-border rounded p-5 text-sm text-text-dim">No SEO data source connected.</div>
              ) : props.providers.map((source) => (
                <div key={source} className="border border-border rounded p-4 flex items-center justify-between gap-4">
                  <div>
                    <div className="font-medium">{providerName(source)}</div>
                    <div className="text-xs text-text-dim">Used for paid domain, keyword, SERP, or backlink refreshes.</div>
                  </div>
                  <span className={`text-xs px-2 py-1 rounded border ${source === props.defaultProvider ? "border-accent/50 text-accent" : "border-border text-text-dim"}`}>
                    {source === props.defaultProvider ? "Default refresh source" : "Connected"}
                  </span>
                </div>
              ))}
            </div>
          </div>
        )}
        {section === "locations" && (
          <div className="space-y-4">
            <div className="flex flex-wrap items-end justify-between gap-4">
              <div>
                <h3 className="text-xl font-semibold">Search locations</h3>
                <p className="mt-1 text-sm text-text-dim">Locales available when adding keywords or running research.</p>
              </div>
              <button type="button" className={buttonCls} disabled={props.busy} onClick={props.onSync}>Sync locations</button>
            </div>
            <input className={`${inputCls} max-w-md`} value={filter} onChange={(event) => setFilter(event.target.value)} placeholder="Search country or language" />
            <div className="border border-border rounded overflow-hidden">
              <table className="w-full text-sm">
                <thead className="bg-bg-hover text-text-dim"><tr><th className="text-left font-medium px-3 py-2">Location</th><th className="text-left font-medium px-3 py-2">Language</th><th className="text-left font-medium px-3 py-2">Engine</th><th className="text-left font-medium px-3 py-2">Source</th></tr></thead>
                <tbody>{rows.map((location) => <tr key={location.id} className="border-t border-border"><td className="px-3 py-2">{location.location_name} <span className="text-text-dim">{location.country_iso || ""}</span></td><td className="px-3 py-2 text-text-dim">{location.language_name || location.language_code}</td><td className="px-3 py-2 text-text-dim">{location.search_engine}</td><td className="px-3 py-2 text-text-dim">{providerName(location.provider)}</td></tr>)}</tbody>
              </table>
            </div>
          </div>
        )}
        {section === "sharing" && <SharingSettings callTool={props.callTool} />}
        {section === "activity" && <div className="max-w-3xl border border-border rounded overflow-hidden"><ActivityFeed rows={props.activity} /></div>}
      </div>
    </div>
  );
}

function SharingSettings({ callTool }: { callTool<T>(tool: string, args?: Record<string, unknown>): Promise<T> }) {
  const [share, setShare] = useState<boolean | null>(null);
  const [spend, setSpend] = useState<SpendSummary | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    Promise.all([
      callTool<{ share_to_library: boolean }>("library_settings"),
      callTool<SpendSummary>("spend_summary"),
    ])
      .then(([settings, summary]) => {
        if (cancelled) return;
        setShare(settings.share_to_library);
        setSpend(summary);
      })
      .catch((e) => !cancelled && setError((e as Error).message));
    return () => {
      cancelled = true;
    };
  }, [callTool]);

  async function toggle(next: boolean) {
    setSaving(true);
    setError("");
    try {
      const settings = await callTool<{ share_to_library: boolean }>("library_settings", { share_to_library: next });
      setShare(settings.share_to_library);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="max-w-3xl space-y-6">
      <div>
        <h3 className="text-xl font-semibold">Sharing and spend</h3>
        <p className="mt-1 text-sm text-text-dim">
          In a global install, projects share market data: metrics, rankings, backlinks and search results are stored once.
          The project that starts a fetch pays; any project that reuses fresh data pays nothing.
        </p>
      </div>
      {error && <div className="p-3 rounded border border-red-500/30 bg-red-500/10 text-sm text-red">{error}</div>}
      <div className="border border-border rounded p-4 flex items-start justify-between gap-4">
        <div>
          <div className="font-medium">Share discoveries to the library</div>
          <div className="mt-1 text-xs text-text-dim">
            New keywords and domains this project adds or finds become visible in every project's library.
            Turning this off keeps future discoveries private to this project. Anything already shared stays shared.
          </div>
        </div>
        <label className="flex items-center gap-2 text-sm shrink-0">
          <input type="checkbox" checked={share ?? true} disabled={share === null || saving} onChange={(event) => toggle(event.target.checked)} />
          {share === null ? "Loading" : share ? "On" : "Off"}
        </label>
      </div>
      <div className="space-y-3">
        <div className="flex items-end justify-between gap-4">
          <h4 className="font-semibold">This month{spend ? ` (${spend.month})` : ""}</h4>
          {spend && <div className="text-xs text-text-dim">{fmt(spend.provider_calls)} paid calls, {fmt(spend.cache_hits)} free reuses</div>}
        </div>
        <MetricGrid
          rows={[
            ["Provider calls", fmt(spend?.provider_calls)],
            ["Reused at no charge", fmt(spend?.cache_hits)],
            ["Charged", spend ? `$${spend.charged_usd.toFixed(4)}` : "-"],
          ]}
        />
        <div className="border border-border rounded overflow-hidden">
          <table className="w-full text-sm">
            <thead className="bg-bg-hover text-text-dim">
              <tr>
                <th className="text-left font-medium px-3 py-2">Data</th>
                <th className="text-right font-medium px-3 py-2">Paid calls</th>
                <th className="text-right font-medium px-3 py-2">Reused</th>
                <th className="text-right font-medium px-3 py-2">Charged</th>
              </tr>
            </thead>
            <tbody>
              {(spend?.kinds || []).length === 0 ? (
                <tr><td colSpan={4} className="px-3 py-4 text-text-dim">No provider activity this month.</td></tr>
              ) : (spend?.kinds || []).map((row) => (
                <tr key={row.kind} className="border-t border-border">
                  <td className="px-3 py-2">{spendKindLabels[row.kind] || row.kind}</td>
                  <td className="px-3 py-2 text-right">{fmt(row.provider_calls)}</td>
                  <td className="px-3 py-2 text-right text-text-dim">{fmt(row.cache_hits)}</td>
                  <td className="px-3 py-2 text-right text-text-dim">{row.charged_usd > 0 ? `$${row.charged_usd.toFixed(4)}` : "-"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {spend?.cost_note && <p className="text-xs text-text-dim">{spend.cost_note}</p>}
      </div>
    </div>
  );
}

function LibraryView(props: {
  callTool<T>(tool: string, args?: Record<string, unknown>): Promise<T>;
  locations: SEOLocation[];
  searchEngine: SearchEngine;
  onSearchEngine(engine: SearchEngine): void;
  busy: boolean;
  defaultLocation?: SEOLocation;
  onAdded(message: string): Promise<void>;
  onError(message: string): void;
}) {
  const { callTool } = props;
  const [mode, setMode] = useState<"keywords" | "domains">("keywords");
  const [query, setQuery] = useState("");
  const [minVolume, setMinVolume] = useState("");
  const [maxDifficulty, setMaxDifficulty] = useState("");
  const [locationId, setLocationId] = useState("");
  const [notInProject, setNotInProject] = useState(true);
  const [sort, setSort] = useState("volume");
  const [terms, setTerms] = useState<LibraryTerm[]>([]);
  const [hosts, setHosts] = useState<LibraryHost[]>([]);
  const [total, setTotal] = useState(0);
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [loading, setLoading] = useState(false);
  const locationsById = useMemo(() => new Map(props.locations.map((location) => [location.id, location])), [props.locations]);
  const keywordLocations = useMemo(
    () => props.locations.filter((location) => location.search_engine === props.searchEngine),
    [props.locations, props.searchEngine],
  );

  const search = useCallback(async () => {
    setLoading(true);
    try {
      if (mode === "keywords") {
        const resp = await callTool<{ items: LibraryTerm[]; total: number }>("keyword_library_search", {
          search_engine: props.searchEngine,
          sort,
          limit: 200,
          not_in_project: notInProject,
          ...(query.trim() ? { query: query.trim() } : {}),
          ...(minVolume ? { min_volume: Number(minVolume) } : {}),
          ...(maxDifficulty ? { max_difficulty: Number(maxDifficulty) } : {}),
          ...(locationId ? { location_id: Number(locationId) } : {}),
        });
        setTerms(resp.items || []);
        setTotal(resp.total || 0);
      } else {
        const resp = await callTool<{ items: LibraryHost[]; total: number }>("domain_library_search", {
          limit: 200,
          not_in_project: notInProject,
          ...(query.trim() ? { query: query.trim() } : {}),
        });
        setHosts(resp.items || []);
        setTotal(resp.total || 0);
      }
      setSelected(new Set());
    } catch (e) {
      props.onError((e as Error).message);
    } finally {
      setLoading(false);
    }
    // props.onError is stable enough for a search trigger; listing it would refetch on every parent render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [callTool, locationId, maxDifficulty, minVolume, mode, notInProject, props.searchEngine, query, sort]);

  useEffect(() => {
    void search();
    // Search on mode, engine and toggle changes; text filters run on submit.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mode, props.searchEngine, notInProject, sort]);

  async function addSelectedKeywords() {
    if (selected.size === 0) return;
    setLoading(true);
    try {
      const resp = await callTool<{ count: number }>("keywords_add_from_library", { term_ids: [...selected] });
      await props.onAdded(`Added ${fmt(resp.count)} keyword${resp.count === 1 ? "" : "s"} from the library`);
      await search();
    } catch (e) {
      props.onError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }

  async function trackHost(row: LibraryHost) {
    setLoading(true);
    try {
      await callTool<Domain>("domains_add", {
        host: row.host,
        search_engine: "google",
        ...(props.defaultLocation ? { location_id: props.defaultLocation.id } : {}),
      });
      await props.onAdded(`Tracking ${row.host} from the library`);
      await search();
    } catch (e) {
      props.onError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }

  function toggle(id: number) {
    setSelected((current) => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  const addable = terms.filter((term) => !term.in_project);
  return (
    <div className="flex-1 min-h-0 overflow-auto">
      <div className="max-w-7xl mx-auto p-6 space-y-5">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div>
            <h2 className="text-2xl font-semibold">Library</h2>
            <p className="mt-1 text-sm text-text-dim">
              Every keyword and domain seen across projects, with the latest shared metrics. Browsing and adding are free.
            </p>
          </div>
          <div className="flex rounded border border-border overflow-hidden text-xs">
            {(["keywords", "domains"] as const).map((item) => (
              <button key={item} type="button" onClick={() => setMode(item)} className={`px-3 py-1.5 ${mode === item ? "bg-bg-hover text-text" : "text-text-dim hover:text-text"}`}>
                {item === "keywords" ? "Keywords" : "Domains"}
              </button>
            ))}
          </div>
        </div>
        <form
          className="flex flex-wrap items-end gap-3"
          onSubmit={(event) => {
            event.preventDefault();
            void search();
          }}
        >
          <label className="text-xs text-text-dim space-y-1 min-w-56 flex-1">
            <span>Search</span>
            <input className={inputCls} value={query} onChange={(event) => setQuery(event.target.value)} placeholder={mode === "keywords" ? "Keyword contains" : "Host contains"} />
          </label>
          {mode === "keywords" && (
            <>
              <label className="text-xs text-text-dim space-y-1 w-32">
                <span>Search engine</span>
                <select className={inputCls} value={props.searchEngine} onChange={(event) => { setLocationId(""); props.onSearchEngine(event.target.value as SearchEngine); }}>
                  {engines.map((engine) => <option key={engine.id} value={engine.id}>{engine.label}</option>)}
                </select>
              </label>
              <label className="text-xs text-text-dim space-y-1 w-32">
                <span>Min volume</span>
                <input className={inputCls} inputMode="numeric" value={minVolume} onChange={(event) => setMinVolume(event.target.value.replace(/[^0-9]/g, ""))} />
              </label>
              <label className="text-xs text-text-dim space-y-1 w-32">
                <span>Max difficulty</span>
                <input className={inputCls} inputMode="numeric" value={maxDifficulty} onChange={(event) => setMaxDifficulty(event.target.value.replace(/[^0-9]/g, ""))} />
              </label>
              <label className="text-xs text-text-dim space-y-1 w-64">
                <span>Location</span>
                <select className={inputCls} value={locationId} onChange={(event) => setLocationId(event.target.value)}>
                  <option value="">All locations</option>
                  {keywordLocations.map((location) => <option key={location.id} value={location.id}>{localeLabel(location)}</option>)}
                </select>
              </label>
              <label className="text-xs text-text-dim space-y-1 w-36">
                <span>Sort</span>
                <select className={inputCls} value={sort} onChange={(event) => setSort(event.target.value)}>
                  <option value="volume">Volume</option>
                  <option value="difficulty">Difficulty</option>
                  <option value="cpc">CPC</option>
                  <option value="last_seen">Recently seen</option>
                  <option value="keyword">Keyword</option>
                </select>
              </label>
            </>
          )}
          <label className="flex items-center gap-2 text-sm pb-2">
            <input type="checkbox" checked={notInProject} onChange={(event) => setNotInProject(event.target.checked)} />
            Not in this project
          </label>
          <button type="submit" className={buttonCls} disabled={loading}>Search</button>
        </form>
        <div className="flex items-center justify-between gap-3 text-xs text-text-dim">
          <span>{loading ? "Searching..." : `${fmt(total)} ${mode === "keywords" ? "keywords" : "domains"} in the library match`}</span>
          {mode === "keywords" && (
            <span className="flex items-center gap-2">
              <button type="button" className={buttonCls} disabled={addable.length === 0} onClick={() => setSelected(new Set(addable.map((term) => term.term_id)))}>Select all shown</button>
              <button type="button" className={primaryBtn} disabled={selected.size === 0 || loading || props.busy} onClick={addSelectedKeywords}>
                Add {selected.size > 0 ? fmt(selected.size) : ""} to project
              </button>
            </span>
          )}
        </div>
        {mode === "keywords" ? (
          <div className="border border-border rounded overflow-hidden">
            <table className="w-full text-sm">
              <thead className="bg-bg-hover text-text-dim">
                <tr>
                  <th className="w-10 px-3 py-2" />
                  <th className="text-left font-medium px-3 py-2">Keyword</th>
                  <th className="text-left font-medium px-3 py-2">Location</th>
                  <th className="text-right font-medium px-3 py-2">Volume</th>
                  <th className="text-right font-medium px-3 py-2">Difficulty</th>
                  <th className="text-right font-medium px-3 py-2">CPC</th>
                  <th className="text-left font-medium px-3 py-2">Metrics</th>
                </tr>
              </thead>
              <tbody>
                {terms.length === 0 ? (
                  <tr><td colSpan={7} className="px-3 py-6 text-text-dim">{loading ? "Searching..." : "No library keywords match."}</td></tr>
                ) : terms.map((term) => (
                  <tr key={term.term_id} className="border-t border-border">
                    <td className="px-3 py-2">
                      <input type="checkbox" aria-label={`Select ${term.keyword}`} disabled={!!term.in_project} checked={!!term.in_project || selected.has(term.term_id)} onChange={() => toggle(term.term_id)} />
                    </td>
                    <td className="px-3 py-2">
                      {term.keyword}
                      {term.in_project && <span className="ml-2 text-xs text-text-dim">in project</span>}
                    </td>
                    <td className="px-3 py-2 text-text-dim">{localeLabel(locationsById.get(term.location_id))}</td>
                    <td className="px-3 py-2 text-right">{fmt(term.volume)}</td>
                    <td className="px-3 py-2 text-right">{fmt(term.difficulty)}</td>
                    <td className="px-3 py-2 text-right">{money(term.cpc_usd)}</td>
                    <td className="px-3 py-2 text-text-dim">{term.metrics_fetched_at ? `updated ${ago(term.metrics_fetched_at)}` : "not fetched"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="border border-border rounded overflow-hidden">
            <table className="w-full text-sm">
              <thead className="bg-bg-hover text-text-dim">
                <tr>
                  <th className="text-left font-medium px-3 py-2">Domain</th>
                  <th className="text-right font-medium px-3 py-2">Organic traffic</th>
                  <th className="text-right font-medium px-3 py-2">Keywords</th>
                  <th className="text-right font-medium px-3 py-2">Backlinks</th>
                  <th className="text-left font-medium px-3 py-2">Metrics</th>
                  <th className="px-3 py-2" />
                </tr>
              </thead>
              <tbody>
                {hosts.length === 0 ? (
                  <tr><td colSpan={6} className="px-3 py-6 text-text-dim">{loading ? "Searching..." : "No library domains match."}</td></tr>
                ) : hosts.map((row) => (
                  <tr key={row.host_id} className="border-t border-border">
                    <td className="px-3 py-2">{row.host}</td>
                    <td className="px-3 py-2 text-right">{fmt(row.organic_traffic)}</td>
                    <td className="px-3 py-2 text-right">{fmt(row.organic_keywords)}</td>
                    <td className="px-3 py-2 text-right">{fmt(row.backlinks_count)}</td>
                    <td className="px-3 py-2 text-text-dim">{row.metrics_fetched_at ? `updated ${ago(row.metrics_fetched_at)}` : "not fetched"}</td>
                    <td className="px-3 py-2 text-right">
                      {row.in_project ? (
                        <span className="text-xs text-text-dim">Tracked</span>
                      ) : (
                        <button type="button" className={buttonCls} disabled={loading || props.busy} onClick={() => trackHost(row)}>Track</button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  );
}

function DiscoverView(props: {
  searchEngine: SearchEngine;
  locations: SEOLocation[];
  busy: boolean;
  serpResults: SearchRanking[];
  keywordIdeas: KeywordIdea[];
  opportunities: ContentOpportunity[];
  defaultLocation?: SEOLocation;
  onSync(): Promise<void>;
  onSearch(keyword: string, locationId: number, depth: number): Promise<void>;
  onIdeas(seedKeywords: string[], locationId: number, limit: number, refresh: boolean): Promise<void>;
  projectKeywords: Set<string>;
  onAddIdeas(ideas: KeywordIdea[]): Promise<boolean>;
}) {
  const [keyword, setKeyword] = useState("");
  const [seedText, setSeedText] = useState("");
  const [chosenLocationId, setLocationId] = useState<number | "">("");
  // Follows the project's usual locale until one is picked here.
  const locationId = props.locations.some((l) => l.id === chosenLocationId) ? chosenLocationId : props.defaultLocation?.id ?? "";
  const [depth, setDepth] = useState(20);
  const [refreshIdeas, setRefreshIdeas] = useState(true);
  const selectedLocation = locationId === "" ? undefined : props.locations.find((l) => l.id === Number(locationId));
  const seeds = seedText.split(/\n|,/).map((s) => s.trim()).filter(Boolean);
  const canRun = locationId !== "" && props.locations.length > 0;

  return (
    <div className="flex-1 min-h-0 grid grid-cols-1 xl:grid-cols-[420px_minmax(0,1fr)]">
      <div className="border-r border-border p-5 overflow-auto space-y-5">
        <div className="space-y-2">
          <h2 className="text-lg font-semibold capitalize">{props.searchEngine} Discovery</h2>
          <select className={inputCls} value={locationId} onChange={(e) => setLocationId(e.target.value ? Number(e.target.value) : "")}>
            <option value="">Select locale</option>
            {props.locations.map((l) => (
              <option key={l.id} value={l.id}>{localeLabel(l)}</option>
            ))}
          </select>
          {props.locations.length === 0 && (
            <button type="button" className={buttonCls} onClick={props.onSync} disabled={props.busy}>
              Sync Locations
            </button>
          )}
        </div>

        <form
          className="space-y-3 border border-border rounded p-3"
          onSubmit={async (e) => {
            e.preventDefault();
            if (!canRun || !keyword.trim()) return;
            await props.onSearch(keyword.trim(), Number(locationId), depth);
          }}
        >
          <div className="text-sm font-medium">SERP Search</div>
          <input className={inputCls} value={keyword} onChange={(e) => setKeyword(e.target.value)} placeholder="keyword to search" />
          <label className="block">
            <span className="block text-xs text-text-dim mb-1">Depth</span>
            <input
              className={inputCls}
              type="number"
              min={1}
              max={100}
              value={depth}
              onChange={(e) => setDepth(Math.max(1, Math.min(100, Number(e.target.value) || 20)))}
            />
          </label>
          <button type="submit" className={primaryBtn} disabled={props.busy || !canRun || !keyword.trim()}>
            Search
          </button>
        </form>

        <form
          className="space-y-3 border border-border rounded p-3"
          onSubmit={async (e) => {
            e.preventDefault();
            if (!canRun || seeds.length === 0) return;
            await props.onIdeas(seeds, Number(locationId), 50, refreshIdeas);
          }}
        >
          <div className="text-sm font-medium">Keyword Ideas</div>
          <textarea
            className={`${inputCls} min-h-28 resize-y`}
            value={seedText}
            onChange={(e) => setSeedText(e.target.value)}
            placeholder="seed keywords, one per line"
          />
          {props.searchEngine === "youtube" && (
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={refreshIdeas} onChange={(e) => setRefreshIdeas(e.target.checked)} />
              <span>Search YouTube first (may use provider credit)</span>
            </label>
          )}
          <button type="submit" className={primaryBtn} disabled={props.busy || !canRun || seeds.length === 0}>
            Find Ideas
          </button>
        </form>

        <div className="text-xs text-text-dim">{selectedLocation ? localeLabel(selectedLocation) : "No locale selected"}</div>
      </div>

      <div className="min-w-0 overflow-auto p-5 space-y-6">
        <IdeasTable
          ideas={props.keywordIdeas}
          searchEngine={props.searchEngine}
          projectKeywords={props.projectKeywords}
          busy={props.busy}
          onAdd={props.onAddIdeas}
        />
        <OpportunitiesTable rows={props.opportunities} />
        <SERPResultsTable rows={props.serpResults} />
      </div>
    </div>
  );
}

function IdeasTable(props: {
  ideas: KeywordIdea[];
  searchEngine: SearchEngine;
  projectKeywords: Set<string>;
  busy: boolean;
  onAdd(ideas: KeywordIdea[]): Promise<boolean>;
}) {
  const inProject = (idea: KeywordIdea) => !!idea.in_project || props.projectKeywords.has(idea.keyword.toLowerCase());
  const addable = props.ideas.filter((idea) => !inProject(idea));
  const google = props.searchEngine === "google";
  return (
    <section className="space-y-2">
      <div className="flex items-center justify-between gap-3">
        <h3 className="text-sm font-semibold">Keyword Ideas</h3>
        {google && addable.length > 1 && (
          <button type="button" className={buttonCls} disabled={props.busy} onClick={() => void props.onAdd(addable)}>
            Add all {fmt(addable.length)}
          </button>
        )}
      </div>
      {props.ideas.length === 0 ? (
        <div className="border border-dashed border-border rounded p-4 text-sm text-text-dim">No ideas yet.</div>
      ) : (
        <table className="w-full text-sm border border-border">
          <thead className="bg-bg-hover text-text-dim">
            <tr>
              <th className="text-left font-medium px-3 py-2">Keyword</th>
              {google ? (
                <>
                  <th className="text-right font-medium px-3 py-2">Volume</th>
                  <th className="text-right font-medium px-3 py-2">Difficulty</th>
                  <th className="text-right font-medium px-3 py-2">CPC</th>
                </>
              ) : (
                <>
                  <th className="text-right font-medium px-3 py-2">Score</th>
                  <th className="text-left font-medium px-3 py-2">Examples</th>
                </>
              )}
              <th className="px-3 py-2" />
            </tr>
          </thead>
          <tbody>
            {props.ideas.map((idea) => (
              <tr key={`${idea.source_keyword || ""}-${idea.keyword}`} className="border-t border-border align-top">
                <td className="px-3 py-2 font-medium">{idea.keyword}</td>
                {google ? (
                  <>
                    <td className="px-3 py-2 text-right tabular-nums">{fmt(idea.volume)}</td>
                    <td className="px-3 py-2 text-right tabular-nums">{fmt(idea.difficulty)}</td>
                    <td className="px-3 py-2 text-right tabular-nums">{money(idea.cpc)}</td>
                  </>
                ) : (
                  <>
                    <td className="px-3 py-2 text-right tabular-nums">{fmt(idea.opportunity_score)}</td>
                    <td className="px-3 py-2 text-text-dim">{(idea.example_titles || []).slice(0, 2).join(" / ") || idea.reason || "-"}</td>
                  </>
                )}
                <td className="px-3 py-2 text-right">
                  {inProject(idea) ? (
                    <span className="text-xs text-text-dim">In project</span>
                  ) : (
                    <button type="button" className={buttonCls} disabled={props.busy} aria-label={`Add ${idea.keyword}`} onClick={() => void props.onAdd([idea])}>Add</button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

function OpportunitiesTable({ rows }: { rows: ContentOpportunity[] }) {
  return (
    <section className="space-y-2">
      <h3 className="text-sm font-semibold">Content Opportunities</h3>
      {rows.length === 0 ? (
        <div className="border border-dashed border-border rounded p-4 text-sm text-text-dim">No cached opportunities yet.</div>
      ) : (
        <table className="w-full text-sm border border-border">
          <thead className="bg-bg-hover text-text-dim">
            <tr>
              <th className="text-left font-medium px-3 py-2">Keyword</th>
              <th className="text-left font-medium px-3 py-2">Locale</th>
              <th className="text-left font-medium px-3 py-2 w-24">Score</th>
              <th className="text-left font-medium px-3 py-2 w-28">Top 10</th>
              <th className="text-left font-medium px-3 py-2">Top Titles</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={`${row.provider}-${row.location_id}-${row.keyword}`} className="border-t border-border align-top">
                <td className="px-3 py-2 font-medium">{row.keyword}</td>
                <td className="px-3 py-2 text-text-dim">
                  {row.location_name} · {[row.country_iso, row.language_code].filter(Boolean).join("/")} · {row.provider}
                </td>
                <td className="px-3 py-2 tabular-nums">
                  {row.metrics_status === "available" ? fmt(row.opportunity_score) : "Unavailable"}
                </td>
                <td className="px-3 py-2 tabular-nums">{fmt(row.top10_count)} / {fmt(row.result_count)}</td>
                <td className="px-3 py-2 text-text-dim">
                  <div>{(row.example_titles || []).slice(0, 3).join(" / ") || "-"}</div>
                  {row.reason && <div className="mt-1 text-xs">{row.reason}</div>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

function SERPResultsTable({ rows }: { rows: SearchRanking[] }) {
  return (
    <section className="space-y-2">
      <h3 className="text-sm font-semibold">Latest SERP Results</h3>
      {rows.length === 0 ? (
        <div className="border border-dashed border-border rounded p-4 text-sm text-text-dim">No search results cached yet.</div>
      ) : (
        <table className="w-full text-sm border border-border">
          <thead className="bg-bg-hover text-text-dim">
            <tr>
              <th className="text-left font-medium px-3 py-2 w-20">Rank</th>
              <th className="text-left font-medium px-3 py-2">Title</th>
              <th className="text-left font-medium px-3 py-2">Entity</th>
              <th className="text-left font-medium px-3 py-2">Channel</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={row.id} className="border-t border-border align-top">
                <td className="px-3 py-2 tabular-nums">#{row.rank || "-"}</td>
                <td className="px-3 py-2">
                  {row.url ? (
                    <a className="hover:underline" href={row.url} target="_blank" rel="noreferrer">{row.title || row.url}</a>
                  ) : (
                    row.title || "-"
                  )}
                </td>
                <td className="px-3 py-2 text-text-dim">{row.identifier || "-"}</td>
                <td className="px-3 py-2 text-text-dim">{row.channel_title || row.channel_identifier || "-"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

function EntitiesView(props: {
  searchEngine: SearchEngine;
  entities: SearchEntity[];
  selected: SearchEntity | null;
  rankings: SearchRanking[];
  locations: SEOLocation[];
  locationById: Map<number, SEOLocation>;
  busy: boolean;
  onSelect(e: SearchEntity): void;
  onAdd(payload: { entityType: string; identifier: string; label: string; url: string; locationId?: number }): Promise<boolean>;
  onRemove(id: number): Promise<boolean>;
  onSearch(query: string): void;
}) {
  const [entityType, setEntityType] = useState(props.searchEngine === "youtube" ? "channel" : "domain");
  const [identifier, setIdentifier] = useState("");
  const [label, setLabel] = useState("");
  const [url, setURL] = useState("");
  const [locationId, setLocationId] = useState<number | "">("");
  const [query, setQuery] = useState("");
  const { onSearch } = props;
  useEffect(() => {
    const timer = setTimeout(() => onSearch(query.trim()), 300);
    return () => clearTimeout(timer);
  }, [onSearch, query]);
  useEffect(() => () => onSearch(""), [onSearch]);
  const typeOptions = props.searchEngine === "youtube" ? ["channel", "video"] : ["domain", "page"];
  const selectedLoc = props.selected?.default_location_id ? props.locationById.get(props.selected.default_location_id) : undefined;

  useEffect(() => {
    if (!typeOptions.includes(entityType)) setEntityType(typeOptions[0]);
  }, [entityType, typeOptions]);

  useEffect(() => {
    if (props.locations.length === 0) {
      if (locationId !== "") setLocationId("");
      return;
    }
    if (locationId !== "" && !props.locations.some((l) => l.id === Number(locationId))) {
      setLocationId("");
    }
  }, [locationId, props.locations]);

  return (
    <div className="flex-1 min-h-0 flex">
      <div className="w-96 border-r border-border flex flex-col min-h-0">
        <form
          className="p-4 border-b border-border space-y-2"
          onSubmit={async (e) => {
            e.preventDefault();
            const added = await props.onAdd({
              entityType,
              identifier,
              label,
              url,
              locationId: locationId === "" ? undefined : Number(locationId),
            });
            if (!added) return;
            setIdentifier("");
            setLabel("");
            setURL("");
          }}
        >
          <select className={inputCls} value={entityType} onChange={(e) => setEntityType(e.target.value)}>
            {typeOptions.map((type) => <option key={type} value={type}>{type}</option>)}
          </select>
          <input className={inputCls} value={identifier} onChange={(e) => setIdentifier(e.target.value)} placeholder={props.searchEngine === "youtube" ? "@channel or video id" : "domain or URL"} />
          <input className={inputCls} value={label} onChange={(e) => setLabel(e.target.value)} placeholder="Label" />
          <input className={inputCls} value={url} onChange={(e) => setURL(e.target.value)} placeholder="URL optional" />
          <select className={inputCls} value={locationId} onChange={(e) => setLocationId(e.target.value ? Number(e.target.value) : "")}>
            <option value="">No default locale</option>
            {props.locations.map((l) => <option key={l.id} value={l.id}>{localeLabel(l)}</option>)}
          </select>
          <button type="submit" className={primaryBtn} disabled={props.busy || !identifier.trim()}>Add Entity</button>
        </form>
        <div className="p-4 border-b border-border space-y-2">
          <input className={inputCls} value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Find a tracked result" />
          {props.entities.length >= entityPageSize && (
            <div className="text-xs text-text-dim">First {fmt(entityPageSize)} shown. Search to find others.</div>
          )}
        </div>
        <div className="flex-1 overflow-auto">
          {props.entities.length === 0 && <div className="p-6 text-center text-sm text-text-dim">No tracked results match.</div>}
          {props.entities.map((entity) => (
            <button
              key={entity.id}
              type="button"
              onClick={() => props.onSelect(entity)}
              className={`w-full text-left px-4 py-3 border-b border-border hover:bg-bg-hover ${props.selected?.id === entity.id ? "bg-bg-hover" : ""}`}
            >
              <div className="font-medium truncate">{entity.label || entity.identifier}</div>
              <div className="text-xs text-text-dim truncate">{entity.entity_type} - {entity.identifier}</div>
            </button>
          ))}
        </div>
      </div>
      <div className="flex-1 min-w-0 p-6 overflow-auto">
        {props.selected ? (
          <div className="space-y-6">
            <div className="flex items-start justify-between gap-4">
              <div>
                <h2 className="text-xl font-semibold">{props.selected.label || props.selected.identifier}</h2>
                <div className="text-sm text-text-dim">{props.selected.search_engine} - {props.selected.entity_type} - {localeLabel(selectedLoc)}</div>
              </div>
              <ConfirmButton key={props.selected.id} label="Remove" confirmLabel="Confirm remove" disabled={props.busy} onConfirm={() => void props.onRemove(props.selected!.id)} />
            </div>
            <SERPResultsTable rows={props.rankings} />
          </div>
        ) : (
          <div className="text-sm text-text-dim">No entity selected.</div>
        )}
      </div>
    </div>
  );
}

function DomainsView(props: {
  links: LinkAccess;
  inventoryBound: boolean;
  inventoryUpdated(): void;
  market?: number;
  onMarket(id: number): void;
  domains: Domain[];
  locations: SEOLocation[];
  selected: Domain | null;
  metrics: DomainMetrics | null;
  backlinkMovement: BacklinkMovement | null;
  activeBacklinks: Backlink[];
  lostBacklinks: Backlink[];
  rankings: Ranking[];
  pageSerpRows: SearchRanking[];
  selectedRankURL: string | null;
  onSelectRankURL(url: string): void;
  onSelect(d: Domain): void;
  defaultLocation?: SEOLocation;
  onAdd(host: string, label: string, locationId?: number): Promise<boolean>;
  onRemove(id: number): Promise<boolean>;
  onRefresh(d: Domain): Promise<void>;
  onBrowseBacklinks(domainId: number, args: BacklinkBrowseArgs): Promise<BacklinkPage>;
  locationById: Map<number, SEOLocation>;
  busy: boolean;
}) {
  const [host, setHost] = useState("");
  const [label, setLabel] = useState("");
  const [locationId, setLocationId] = useState<number | "">("");
  const [query, setQuery] = useState("");
  const [domainFilter, setDomainFilter] = useState<"sites" | "competitors" | "all">("sites");
  const [showAdd, setShowAdd] = useState(false);
  const [detailTab, setDetailTab] = useState<"overview" | "rankings" | "backlinks" | "monitoring">("overview");
  const [showAllBacklinks, setShowAllBacklinks] = useState(false);
  const selectedLoc = props.market ? props.locationById.get(props.market) : undefined;
  const visibleDomains = useMemo(() => {
    const normalized = query.trim().toLowerCase();
    return props.domains
      .filter((domain) => domainFilter === "all" || (domainFilter === "competitors" ? isCompetitorDomain(domain) : !isCompetitorDomain(domain)))
      .filter((domain) => !normalized || domain.host.toLowerCase().includes(normalized) || (domain.label || "").toLowerCase().includes(normalized))
      .sort((a, b) => a.host.localeCompare(b.host));
  }, [domainFilter, props.domains, query]);
  const siteCount = props.domains.filter((domain) => !isCompetitorDomain(domain)).length;
  const competitorCount = props.domains.length - siteCount;
  useEffect(() => {
    setDetailTab("overview");
    setShowAllBacklinks(false);
  }, [props.selected?.id]);
  return (
    <div className="flex-1 min-h-0 flex">
      <aside className="w-96 border-r border-border flex flex-col min-h-0">
        <div className="p-4 border-b border-border space-y-3">
          <div className="flex items-start justify-between gap-3">
            <div>
              <h2 className="font-semibold">Domain explorer</h2>
              <div className="text-xs text-text-dim">{fmt(props.domains.length)} cached domains</div>
            </div>
            <button type="button" className={primaryBtn} onClick={() => { if (!showAdd && locationId === "" && props.defaultLocation) setLocationId(props.defaultLocation.id); setShowAdd(!showAdd); }}>{showAdd ? "Cancel" : "Add domain"}</button>
          </div>
          <input className={inputCls} value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Find a domain" autoFocus />
          <div className="grid grid-cols-3 rounded border border-border overflow-hidden text-xs">
            {([
              ["sites", `Sites ${siteCount}`],
              ["competitors", `Competitors ${competitorCount}`],
              ["all", `All ${props.domains.length}`],
            ] as const).map(([value, text]) => (
              <button key={value} type="button" onClick={() => setDomainFilter(value)} className={`px-2 py-2 ${domainFilter === value ? "bg-bg-hover text-text" : "text-text-dim hover:text-text"}`}>{text}</button>
            ))}
          </div>
        </div>
        {showAdd && (
          <form
            className="p-4 border-b border-border space-y-3 bg-bg-card"
            onSubmit={async (event) => {
              event.preventDefault();
              if (!await props.onAdd(host, label, locationId === "" ? undefined : Number(locationId))) return;
              setHost("");
              setLabel("");
              setShowAdd(false);
              setDomainFilter("sites");
            }}
          >
            <div className="text-sm font-medium">Track a site</div>
            <input className={inputCls} value={host} onChange={(event) => setHost(event.target.value)} placeholder="example.com" />
            <input className={inputCls} value={label} onChange={(event) => setLabel(event.target.value)} placeholder="Site name (optional)" />
            <select className={inputCls} value={locationId} onChange={(event) => setLocationId(event.target.value ? Number(event.target.value) : "")}>
              <option value="">Choose location later</option>
              {props.locations.map((location) => <option key={location.id} value={location.id}>{localeLabel(location)}</option>)}
            </select>
            <div className="flex items-center justify-between gap-3">
              <span className="text-xs text-text-dim">Adding does not refresh paid data.</span>
              <button type="submit" className={primaryBtn} disabled={props.busy || !host.trim()}>Add site</button>
            </div>
          </form>
        )}
        <div className="flex-1 overflow-auto">
          {visibleDomains.length === 0 && <div className="p-6 text-center text-sm text-text-dim">No domains match this view.</div>}
          {visibleDomains.map((domain) => (
            <button
              key={domain.id}
              type="button"
              onClick={() => props.onSelect(domain)}
              className={`w-full text-left px-4 py-3 border-b border-border hover:bg-bg-hover ${props.selected?.id === domain.id ? "bg-bg-hover" : ""}`}
            >
              <div className="flex items-center justify-between gap-3">
                <div className="font-medium truncate">{domain.host}</div>
                <span className="text-[10px] uppercase tracking-wide text-text-dim">{isCompetitorDomain(domain) ? "Competitor" : "Site"}</span>
              </div>
              <div className="mt-1 text-xs text-text-dim truncate">{domain.label || localeLabel(domain.default_location_id ? props.locationById.get(domain.default_location_id) : undefined)}</div>
            </button>
          ))}
        </div>
      </aside>
      <div className="flex-1 min-w-0 p-6 overflow-auto">
        {props.selected ? (
          showAllBacklinks ? (
            <BacklinkDetail
              domain={props.selected}
              movement={props.backlinkMovement}
              busy={props.busy}
              onBack={() => setShowAllBacklinks(false)}
              onRefresh={() => {setShowAllBacklinks(false);setDetailTab("backlinks");}}
              onLoad={props.onBrowseBacklinks}
            />
          ) : (
          <div className="space-y-6">
            <div className="flex flex-wrap items-start justify-between gap-4">
              <div>
                <div className="flex items-center gap-2">
                  <h2 className="text-xl font-semibold">{props.selected.host}</h2>
                  <span className="text-[10px] uppercase tracking-wide border border-border rounded px-2 py-0.5 text-text-dim">{isCompetitorDomain(props.selected) ? "Competitor" : "Site"}</span>
                </div>
                <div className="mt-1 text-sm text-text-dim">{props.selected.label || "Tracked domain"} · {localeLabel(selectedLoc)}</div>
              </div>
              <div className="flex flex-wrap gap-2">
                {detailTab !== "monitoring" && <button className={buttonCls} disabled={props.busy} onClick={() => props.onRefresh(props.selected!)}>Refresh metrics</button>}
                {detailTab !== "backlinks" && <button className={buttonCls} onClick={() => setDetailTab("backlinks")}>Manage backlinks</button>}
                <ConfirmButton key={props.selected.id} label="Remove" confirmLabel="Confirm remove" disabled={props.busy} onConfirm={() => void props.onRemove(props.selected!.id)} />
              </div>
            </div>
            <div className="border-b border-border flex gap-5">
              {([
                ["overview", "Overview"],
                ["rankings", "Rankings"],
                ["monitoring", "Monitoring"],
                ["backlinks", "Backlinks"],
              ] as const).map(([value, text]) => (
                <button key={value} type="button" onClick={() => setDetailTab(value)} className={`pb-2 border-b-2 text-sm ${detailTab === value ? "border-accent text-text" : "border-transparent text-text-dim hover:text-text"}`}>{text}</button>
              ))}
            </div>

            {(detailTab === "overview" || detailTab === "rankings") && (
              <div className="flex items-center flex-wrap gap-3 text-sm">
                <label htmlFor="seo-domain-market">Google market</label>
                <select id="seo-domain-market" value={props.market ?? 0} disabled={props.busy}
                  className="rounded border border-border bg-bg-input px-2 py-1.5" onChange={e => props.onMarket(Number(e.target.value))}>
                  <option value={0}>All markets · latest metrics</option>
                  {props.market && !props.locations.some(l=>l.id === props.market) ? <option value={props.market}>Market {props.market}</option> : null}
                  {props.locations.map(l => <option key={l.id} value={l.id}>{localeLabel(l)}</option>)}
                </select>
                {props.rankings.length === 500 && <span className="text-xs text-text-dim">Showing the first 500 rows. See Monitoring for the full inventory.</span>}
              </div>
            )}
            {detailTab === "monitoring" && <InventoryMonitor key={`${props.selected.project_id}-${props.selected.id}`}
              api={props.links.api} callTool={props.links.callTool} site={props.selected} domains={props.domains}
              bound={props.inventoryBound} updated={props.inventoryUpdated} />}
            {detailTab === "overview" && (
              <div className="space-y-5">
                <div className="grid grid-cols-2 xl:grid-cols-4 gap-px border border-border bg-border">
                  {([
                    ["Organic traffic", fmt(props.metrics?.organic_traffic)],
                    ["Organic keywords", fmt(props.metrics?.organic_keywords)],
                    ["Ranked pages", fmt(pageSummaries(props.rankings).length)],
                    ["Cached backlinks", fmt(props.backlinkMovement?.active_links)],
                  ] as [string, string][]).map(([label, value]) => (
                    <div key={label} className="bg-bg p-4 min-w-0">
                      <div className="text-xs text-text-dim truncate">{label}</div>
                      <div className="mt-1 text-xl font-semibold truncate">{value}</div>
                    </div>
                  ))}
                </div>
                <div className="text-xs text-text-dim">Metrics last refreshed {date(props.metrics?.ts)} · Refresh buttons may use provider credit.</div>
                <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
                  <button type="button" onClick={() => setDetailTab("rankings")} className="border border-border rounded p-4 text-left hover:bg-bg-hover">
                    <div className="text-sm font-medium">Search visibility</div>
                    <div className="mt-2 text-2xl font-semibold">{fmt(props.rankings.length)}</div>
                    <div className="text-xs text-text-dim">cached ranking rows across {fmt(pageSummaries(props.rankings).length)} pages</div>
                    <div className="mt-3 text-sm">Explore ranked pages →</div>
                  </button>
                  <button type="button" onClick={() => setDetailTab("backlinks")} className="border border-border rounded p-4 text-left hover:bg-bg-hover">
                    <div className="text-sm font-medium">Link profile</div>
                    <div className="mt-2 text-2xl font-semibold">{fmt(props.backlinkMovement?.active_links)}</div>
                    <div className="text-xs text-text-dim">active links · {fmt(props.backlinkMovement?.lost_links)} lost · net {props.backlinkMovement ? `${props.backlinkMovement.net_change >= 0 ? "+" : ""}${fmt(props.backlinkMovement.net_change)}` : "-"}</div>
                    <div className="mt-3 text-sm">Explore backlinks →</div>
                  </button>
                </div>
              </div>
            )}
            {detailTab === "rankings" && <RankingExplorer rankings={props.rankings} selectedURL={props.selectedRankURL} pageSerpRows={props.pageSerpRows} onSelectURL={props.onSelectRankURL} />}
            {detailTab === "backlinks" && <BacklinkMonitor key={`${props.selected.project_id}-${props.selected.id}-${props.links.provider}`} {...props.links} site={props.selected} domains={props.domains} />}
            {detailTab === "backlinks" && <BacklinkInsights movement={props.backlinkMovement} active={props.activeBacklinks} lost={props.lostBacklinks} onViewAll={() => setShowAllBacklinks(true)} />}
          </div>
          )
        ) : (
          <div className="h-full flex items-center justify-center text-center">
            <div>
              <div className="font-medium">Select a domain</div>
              <div className="mt-1 text-sm text-text-dim">Search or filter the domain explorer on the left.</div>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

function BacklinkInsights(props: { movement: BacklinkMovement | null; active: Backlink[]; lost: Backlink[]; onViewAll(): void }) {
  const movement = props.movement;
  if (!movement) {
    return (
      <section className="border border-border rounded p-4">
        <h3 className="text-sm font-semibold">Backlink Movement</h3>
        <div className="mt-2 text-sm text-text-dim">No cached backlink history yet. Use Refresh backlinks to import provider history.</div>
      </section>
    );
  }
  const chart = movement.points.slice(-30);
  const maxDaily = Math.max(1, ...chart.flatMap((point) => [point.gained, point.lost]));
  const totalLinks = movement.active_links + movement.lost_links;
  return (
    <section className="border border-border rounded overflow-hidden">
      <div className="px-4 py-3 border-b border-border flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-sm font-semibold">Backlink Movement</h3>
          <div className="text-xs text-text-dim">Cached provider history · {movement.from_date} to {movement.to_date} · no extra provider request</div>
        </div>
        <div className="flex items-center gap-3">
          <div className="text-xs text-text-dim">{movement.provider}</div>
          <button type="button" className={buttonCls} onClick={props.onViewAll}>View all links</button>
        </div>
      </div>
      <div className="grid grid-cols-2 md:grid-cols-5 gap-px bg-border border-b border-border">
        {[
          ["Cached active", fmt(movement.active_links), "text-text"],
          ["Cached lost", fmt(movement.lost_links), "text-red"],
          [`Gained ${movement.days}d`, `+${fmt(movement.gained_in_range)}`, "text-green"],
          [`Lost ${movement.days}d`, `-${fmt(movement.lost_in_range)}`, "text-red"],
          ["Net", `${movement.net_change >= 0 ? "+" : ""}${fmt(movement.net_change)}`, movement.net_change >= 0 ? "text-green" : "text-red"],
        ].map(([label, value, tone]) => (
          <div key={label} className="bg-bg p-3">
            <div className="text-xs text-text-dim">{label}</div>
            <div className={`mt-1 text-lg font-semibold tabular-nums ${tone}`}>{value}</div>
          </div>
        ))}
      </div>
      <div className="p-4 border-b border-border">
        <div className="flex items-center justify-between gap-3 mb-3">
          <div className="text-sm font-medium">Last 30 days</div>
          <div className="flex gap-3 text-xs text-text-dim">
            <span><span className="inline-block w-2 h-2 bg-green mr-1" />Gained</span>
            <span><span className="inline-block w-2 h-2 bg-red mr-1" />Lost</span>
          </div>
        </div>
        <div className="h-24 flex items-end gap-1">
          {chart.map((point) => (
            <div key={point.date} className="flex-1 min-w-0 h-full flex items-end gap-px" title={`${point.date}: +${point.gained} / -${point.lost}`}>
              <div className="flex-1 bg-green" style={{ minHeight: 1, height: `${(point.gained / maxDaily) * 100}%` }} />
              <div className="flex-1 bg-red" style={{ minHeight: 1, height: `${(point.lost / maxDaily) * 100}%` }} />
            </div>
          ))}
        </div>
        <div className="mt-2 text-xs text-text-dim">
          Timestamp coverage: first seen {fmt(movement.known_first_seen)}/{fmt(totalLinks)} · lost date {fmt(movement.known_lost_date)}/{fmt(movement.lost_links)}
        </div>
      </div>
      <div className="grid grid-cols-1 xl:grid-cols-2 divide-y xl:divide-y-0 divide-border">
        <BacklinkRows title="Recent active links" rows={props.active} empty="No cached active links." />
        <BacklinkRows title="Recently lost links" rows={props.lost} empty="No cached lost links." />
      </div>
    </section>
  );
}

function BacklinkDetail(props: {
  domain: Domain;
  movement: BacklinkMovement | null;
  busy: boolean;
  onBack(): void;
  onRefresh(): void;
  onLoad(domainId: number, args: BacklinkBrowseArgs): Promise<BacklinkPage>;
}) {
  const pageSize = 25;
  const [status, setStatus] = useState<BacklinkStatus>("all");
  const [follow, setFollow] = useState<BacklinkFollowFilter>("all");
  const [searchText, setSearchText] = useState("");
  const [query, setQuery] = useState("");
  const [offset, setOffset] = useState(0);
  const [page, setPage] = useState<BacklinkPage | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  useEffect(() => {
    const timer = setTimeout(() => {
      setQuery(searchText.trim());
      setOffset(0);
    }, 300);
    return () => clearTimeout(timer);
  }, [searchText]);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError("");
    const args: BacklinkBrowseArgs = { status, query, limit: pageSize, offset };
    if (follow !== "all") args.dofollow = follow === "follow";
    props.onLoad(props.domain.id, args)
      .then((result) => {
        if (!cancelled) setPage(result);
      })
      .catch((reason) => {
        if (!cancelled) setError((reason as Error).message);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => { cancelled = true; };
  }, [follow, offset, props.domain.id, props.onLoad, query, status]);

  const total = page?.total || 0;
  const rows = page?.rows || [];
  const first = total === 0 ? 0 : offset + 1;
  const last = Math.min(offset + rows.length, total);
  const setFilter = (nextStatus: BacklinkStatus) => {
    setStatus(nextStatus);
    setOffset(0);
  };

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <button type="button" className="text-sm text-text-dim hover:text-text" onClick={props.onBack}>← Back to domain</button>
          <h2 className="mt-2 text-xl font-semibold">Backlinks for {props.domain.host}</h2>
          <div className="text-sm text-text-dim">Cached links only · browsing does not call the provider</div>
        </div>
        <button
          type="button"
          className={buttonCls}
          disabled={props.busy}
          onClick={props.onRefresh}
        >
          Manage imports
        </button>
      </div>

      <div className="grid grid-cols-2 md:grid-cols-4 gap-px bg-border border border-border rounded overflow-hidden">
        {[
          ["All cached", props.movement ? props.movement.active_links + props.movement.lost_links : total],
          ["Active", props.movement?.active_links],
          ["Lost", props.movement?.lost_links],
          ["Provider", props.movement?.provider || page?.provider || "-"],
        ].map(([label, value]) => (
          <div key={String(label)} className="bg-bg p-3">
            <div className="text-xs text-text-dim">{label}</div>
            <div className="mt-1 text-lg font-semibold tabular-nums">{typeof value === "number" ? fmt(value) : value || "-"}</div>
          </div>
        ))}
      </div>

      <div className="border border-border rounded overflow-hidden">
        <div className="p-3 border-b border-border flex flex-wrap items-center gap-2">
          <div className="flex rounded border border-border overflow-hidden">
            {(["all", "active", "lost"] as BacklinkStatus[]).map((value) => (
              <button
                key={value}
                type="button"
                className={`px-3 py-2 text-sm capitalize ${status === value ? "bg-bg-hover text-text" : "text-text-dim hover:text-text"}`}
                onClick={() => setFilter(value)}
              >
                {value}
              </button>
            ))}
          </div>
          <select
            className={`${fieldCls} w-auto min-w-36`}
            value={follow}
            onChange={(event) => { setFollow(event.target.value as BacklinkFollowFilter); setOffset(0); }}
          >
            <option value="all">All link types</option>
            <option value="follow">Follow only</option>
            <option value="nofollow">Nofollow only</option>
          </select>
          <input
            className={`${fieldCls} min-w-56 flex-1`}
            value={searchText}
            onChange={(event) => setSearchText(event.target.value)}
            placeholder="Search source, target, or anchor"
          />
          <div className="ml-auto text-xs text-text-dim">{first}-{last} of {fmt(total)}</div>
        </div>

        {error ? (
          <div className="p-4 text-sm text-red">{error}</div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-sm" style={{ minWidth: 1100 }}>
              <thead className="bg-bg-hover text-text-dim">
                <tr>
                  <th className="text-left font-medium px-3 py-2">Source page</th>
                  <th className="text-left font-medium px-3 py-2">Target</th>
                  <th className="text-left font-medium px-3 py-2">Anchor</th>
                  <th className="text-left font-medium px-3 py-2 w-32">Attributes</th>
                  <th className="text-left font-medium px-3 py-2 w-24">Authority</th>
                  <th className="text-left font-medium px-3 py-2 w-28">First seen</th>
                  <th className="text-left font-medium px-3 py-2 w-28">Last seen</th>
                </tr>
              </thead>
              <tbody>
                {loading && rows.length === 0 ? (
                  <tr><td colSpan={7} className="px-3 py-8 text-center text-text-dim">Loading cached backlinks…</td></tr>
                ) : rows.length === 0 ? (
                  <tr><td colSpan={7} className="px-3 py-8 text-center text-text-dim">No cached backlinks match these filters.</td></tr>
                ) : rows.map((row) => (
                  <tr key={`${row.provider}-${row.id}`} className="border-t border-border align-top">
                    <td className="px-3 py-3 max-w-72">
                      <a href={row.source_url} target="_blank" rel="noreferrer" className="font-medium hover:underline block truncate" title={row.source_url}>
                        {hostFromURL(row.source_url) || row.source_url}
                      </a>
                      <div className="mt-1 text-xs text-text-dim truncate" title={row.source_url}>{row.source_url}</div>
                      <div className="mt-1 text-xs text-text-dim">{row.provider} · {row.is_lost ? <span className="text-red">lost</span> : <span className="text-green">active</span>}</div>
                    </td>
                    <td className="px-3 py-3 max-w-64">
                      <a href={row.dest_url} target="_blank" rel="noreferrer" className="hover:underline block truncate" title={row.dest_url}>{row.dest_url}</a>
                    </td>
                    <td className="px-3 py-3 max-w-xs text-text-dim" title={row.anchor || ""}>{row.anchor || "No anchor"}</td>
                    <td className="px-3 py-3 text-xs">
                      <div>{row.is_dofollow ? "follow" : "nofollow"}</div>
                      {row.is_ugc ? <div className="text-text-dim">ugc</div> : null}
                      {row.is_sponsored ? <div className="text-text-dim">sponsored</div> : null}
                    </td>
                    <td className="px-3 py-3 tabular-nums">{fmt(row.source_authority)}</td>
                    <td className="px-3 py-3 text-text-dim whitespace-nowrap">{date(row.first_seen)}</td>
                    <td className="px-3 py-3 text-text-dim whitespace-nowrap">{date(row.last_seen)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}

        <div className="px-3 py-3 border-t border-border flex items-center justify-between gap-3">
          <div className="text-xs text-text-dim">{loading ? "Loading…" : `${first}-${last} of ${fmt(total)} cached links`}</div>
          <div className="flex gap-2">
            <button type="button" className={buttonCls} disabled={loading || offset === 0} onClick={() => setOffset(Math.max(0, offset - pageSize))}>Previous</button>
            <button type="button" className={buttonCls} disabled={loading || offset + rows.length >= total} onClick={() => setOffset(offset + pageSize)}>Next</button>
          </div>
        </div>
      </div>
    </div>
  );
}

function BacklinkRows(props: { title: string; rows: Backlink[]; empty: string }) {
  return (
    <div className="min-w-0">
      <div className="px-4 py-2 text-sm font-medium border-b border-border">{props.title}</div>
      {props.rows.length === 0 ? (
        <div className="p-4 text-sm text-text-dim">{props.empty}</div>
      ) : (
        <div className="divide-y divide-border">
          {props.rows.slice(0, 10).map((row) => (
            <div key={row.id} className="px-4 py-3 min-w-0">
              <div className="flex items-center justify-between gap-3">
                <a href={row.source_url} target="_blank" rel="noreferrer" className="text-sm font-medium truncate hover:underline">{hostFromURL(row.source_url) || row.source_url}</a>
                <span className="text-xs text-text-dim shrink-0">{row.is_dofollow ? "follow" : "nofollow"}</span>
              </div>
              <div className="mt-1 text-xs text-text-dim truncate">{row.anchor || "No anchor"} · authority {fmt(row.source_authority)}</div>
              <div className="mt-1 text-xs text-text-dim">First {date(row.first_seen)} · Last {date(row.last_seen)}</div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function RankingExplorer(props: {
  rankings: Ranking[];
  selectedURL: string | null;
  pageSerpRows: SearchRanking[];
  onSelectURL(url: string): void;
}) {
  const pages = useMemo(() => pageSummaries(props.rankings), [props.rankings]);
  const selected = pages.find((p) => p.url === props.selectedURL) || pages[0];
  const selectedKeywordIds = new Set(selected?.keywordIds || []);
  const selectedRows = selected?.rows || [];
  const competingRows = props.pageSerpRows
    .filter((r) => r.keyword_id !== undefined && selectedKeywordIds.has(r.keyword_id))
    .sort((a, b) => ((a.keyword_id || 0) - (b.keyword_id || 0)) || ((a.rank || 9999) - (b.rank || 9999)));

  if (pages.length === 0) {
    return (
      <div className="border border-dashed border-border rounded p-5 text-sm text-text-dim">
        No cached rankings for this domain yet. Once ranked keyword or SERP data is ingested, ranked pages will appear here.
      </div>
    );
  }

  return (
    <div className="border border-border rounded overflow-hidden">
      <div className="px-4 py-3 border-b border-border flex items-center justify-between gap-3">
        <div>
          <h3 className="text-sm font-semibold">Ranked Pages</h3>
          <div className="text-xs text-text-dim">{pages.length} page{pages.length === 1 ? "" : "s"} with cached rankings</div>
        </div>
        {selected && <div className="text-xs text-text-dim">Updated {date(selected.latestTs)}</div>}
      </div>
      <div className="grid grid-cols-1 xl:grid-cols-[360px_minmax(0,1fr)] min-h-[360px]">
        <div className="border-r border-border overflow-auto max-h-[520px]">
          {pages.map((page) => (
            <button
              key={page.url}
              type="button"
              onClick={() => props.onSelectURL(page.url)}
              className={`w-full text-left px-4 py-3 border-b border-border hover:bg-bg-hover ${selected?.url === page.url ? "bg-bg-hover" : ""}`}
            >
              <div className="text-sm font-medium truncate">{pagePath(page.url)}</div>
              <div className="text-xs text-text-dim mt-1 flex items-center gap-3">
                <span>{page.keywordIds.length} keyword{page.keywordIds.length === 1 ? "" : "s"}</span>
                <span>best #{page.bestRank || "-"}</span>
              </div>
            </button>
          ))}
        </div>
        <div className="min-w-0 overflow-auto max-h-[520px]">
          {selected && (
            <div>
              <div className="px-4 py-3 border-b border-border">
                <div className="text-sm font-medium truncate">{selected.url}</div>
                <div className="text-xs text-text-dim mt-1">Click a page on the left to compare its keyword positions.</div>
              </div>
              <table className="w-full text-sm">
                <thead className="sticky top-0 bg-bg border-b border-border text-text-dim">
                  <tr>
                    <th className="text-left font-medium px-4 py-2 w-20">Rank</th>
                    <th className="text-left font-medium px-3 py-2">Keyword</th>
                    <th className="text-left font-medium px-3 py-2">Page</th>
                    <th className="text-left font-medium px-3 py-2">SERP URLs</th>
                  </tr>
                </thead>
                <tbody>
                  {selectedRows.map((row) => {
                    const keyword = row.keyword_text || `Keyword #${row.keyword_id}`;
                    const serpRows = competingRows.filter((r) => r.keyword_id === row.keyword_id).slice(0, 8);
                    return (
                      <tr key={row.id} className="border-b border-border/70 align-top">
                        <td className="px-4 py-3 font-medium tabular-nums">#{row.rank || "-"}</td>
                        <td className="px-3 py-3 min-w-44">{keyword}</td>
                        <td className="px-3 py-3 text-text-dim max-w-xs truncate">{pagePath(row.rank_url || selected.url)}</td>
                        <td className="px-3 py-3 min-w-80">
                          {serpRows.length === 0 ? (
                            <span className="text-text-dim">No keyword SERP rows cached.</span>
                          ) : (
                            <div className="space-y-1">
                              {serpRows.map((r) => (
                                <div key={r.id} className={cleanURL(r.url) === cleanURL(row.rank_url) ? "text-text" : "text-text-dim"}>
                                  <span className="tabular-nums">#{r.rank || "-"}</span>{" "}
                                  <span>{hostFromURL(r.url) || r.channel_title || r.identifier || "Result"}</span>{" "}
                                  <span className="truncate inline-block max-w-[360px] align-bottom">{pagePath(r.url)}</span>
                                </div>
                              ))}
                            </div>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

// MetricJobs shows running refreshes and stopped ones that can be resumed.
function MetricJobs(props: { jobs: KeywordMetricJob[]; busy: boolean; onResume(job: KeywordMetricJob): Promise<boolean> }) {
  // A stopped job is old news once a later one for the same locale finished.
  const superseded = (job: KeywordMetricJob) => props.jobs.some((other) =>
    other.id > job.id && other.location_id === job.location_id && !jobResumable(other));
  const shown = props.jobs.filter((job) => jobActive(job) || (jobResumable(job) && !superseded(job))).slice(0, 3);
  if (shown.length === 0) return null;
  return (
    <div className="px-4 py-3 border-b border-border space-y-3" aria-live="polite">
      {shown.map((job) => {
        const done = job.volume_completed + job.difficulty_completed +
          (job.volume_unavailable || 0) + (job.difficulty_unavailable || 0);
        const progress = Math.min(100, Math.round((done / Math.max(1, job.total_keywords * 2)) * 100));
        return (
          <div key={job.id} className="space-y-2">
            <div className="flex items-center justify-between gap-3 text-xs">
              <span>{jobActive(job) ? `Refreshing ${keywordCount(job.total_keywords)}` : `Refresh of ${keywordCount(job.total_keywords)} stopped`}</span>
              <span className="text-text-dim tabular-nums">{progress}%</span>
            </div>
            <div className="h-1.5 bg-bg-hover overflow-hidden rounded">
              <div className="h-full bg-accent" style={{ width: `${progress}%` }} />
            </div>
            {!jobActive(job) && (
              <div className="flex items-start justify-between gap-3">
                <div className="text-xs text-red min-w-0 whitespace-pre-wrap">{job.last_error || "Some keywords were not refreshed."}</div>
                <button type="button" className={`${buttonCls} shrink-0`} disabled={props.busy} onClick={() => void props.onResume(job)}>Resume</button>
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}

function KeywordsView(props: {
  keywords: Keyword[];
  locations: SEOLocation[];
  domains: Domain[];
  entities: SearchEntity[];
  selected: Keyword | null;
  metrics: KeywordMetrics | null;
  serpResults: SearchRanking[];
  rankTrackers: RankTracker[];
  rankHistory: Record<number, RankObservation[]>;
  trackingSettings: RankTrackingSettings;
  searchEngine: SearchEngine;
  onSelect(k: Keyword): void;
  defaultLocation?: SEOLocation;
  onAdd(text: string, locationId: number): Promise<boolean>;
  onRemove(id: number): Promise<boolean>;
  onRefresh(k: Keyword): Promise<void>;
  onRefreshAll(): Promise<boolean>;
  metricJobs: KeywordMetricJob[];
  onResumeJob(job: KeywordMetricJob): Promise<boolean>;
  onRefreshSERP(k: Keyword): Promise<void>;
  onEnableTracking(k: Keyword, target: string, frequency: RefreshFrequency): Promise<void>;
  onChangeTrackingFrequency(k: Keyword, trackerId: number, frequency: RefreshFrequency): Promise<void>;
  onDisableTracking(k: Keyword, trackerId: number): Promise<void>;
  onSaveTrackingSettings(settings: RankTrackingSettings): Promise<void>;
  locationById: Map<number, SEOLocation>;
  busy: boolean;
}) {
  const [text, setText] = useState("");
  const [locationId, setLocationId] = useState<number | "">("");
  const [filter, setFilter] = useState("");
  const [showAdd, setShowAdd] = useState(false);
  const selectedLoc = props.selected ? props.locationById.get(props.selected.location_id) : undefined;
  const [sort, setSort] = useState<"text" | "volume" | "difficulty">("text");
  const visibleKeywords = useMemo(() => {
    const needle = filter.trim().toLowerCase();
    const rows = props.keywords.filter((keyword) => keyword.text.toLowerCase().includes(needle));
    // Keywords without the metric go last in both directions.
    if (sort === "volume") rows.sort((a, b) => (b.volume ?? -1) - (a.volume ?? -1));
    if (sort === "difficulty") rows.sort((a, b) => (a.difficulty ?? 101) - (b.difficulty ?? 101));
    return rows;
  }, [filter, props.keywords, sort]);
  const stale = useMemo(() => props.keywords.filter(needsMetrics).length, [props.keywords]);
  const refreshing = props.metricJobs.some(jobActive);
  const selectedSerpRows = props.selected
    ? props.serpResults.filter((r) => r.keyword_text === props.selected!.text)
    : [];

  useEffect(() => {
    if (props.locations.length === 0) {
      if (locationId !== "") setLocationId("");
      return;
    }
    if (locationId !== "" && !props.locations.some((l) => l.id === Number(locationId))) {
      setLocationId("");
    }
  }, [locationId, props.locations]);

  return (
    <div className="flex-1 min-h-0 flex">
      <div className="w-96 border-r border-border flex flex-col min-h-0">
        <div className="p-4 border-b border-border space-y-3">
          <div className="flex items-start justify-between gap-3">
            <div><div className="font-medium">Tracked keywords</div><div className="text-xs text-text-dim">{fmt(props.keywords.length)} {props.searchEngine} keywords</div></div>
            <button type="button" className={primaryBtn} onClick={() => { if (!showAdd && locationId === "" && props.defaultLocation) setLocationId(props.defaultLocation.id); setShowAdd(!showAdd); }}>{showAdd ? "Cancel" : "Add keyword"}</button>
          </div>
          <div className="flex gap-2">
            <input className={inputCls} value={filter} onChange={(event) => setFilter(event.target.value)} placeholder="Find a keyword" />
            {props.searchEngine === "google" && (
              <select className={`${fieldCls} w-36 shrink-0`} aria-label="Sort keywords" value={sort} onChange={(event) => setSort(event.target.value as typeof sort)}>
                <option value="text">A to Z</option>
                <option value="volume">Volume</option>
                <option value="difficulty">Difficulty</option>
              </select>
            )}
          </div>
        </div>
        {showAdd && (
        <form
          className="p-4 border-b border-border space-y-2 bg-bg-card"
          onSubmit={async (e) => {
            e.preventDefault();
            if (locationId === "") return;
            if (!await props.onAdd(text, Number(locationId))) return;
            setText("");
            setShowAdd(false);
          }}
        >
          <input className={inputCls} value={text} onChange={(e) => setText(e.target.value)} placeholder={`${props.searchEngine} keyword`} />
          <select className={inputCls} value={locationId} onChange={(e) => setLocationId(e.target.value ? Number(e.target.value) : "")}>
            <option value="">Locale</option>
            {props.locations.map((l) => <option key={l.id} value={l.id}>{localeLabel(l)}</option>)}
          </select>
          <button type="submit" className={primaryBtn} disabled={props.busy || !text.trim() || locationId === ""}>Add Keyword</button>
        </form>
        )}
        {props.searchEngine === "google" && props.keywords.length > 0 && (
          <div className="px-4 py-2 border-b border-border flex items-center justify-between gap-3">
            <span className="text-xs text-text-dim">
              {stale === 0
                ? "All metrics are from the last 30 days."
                : `${fmt(stale)} of ${fmt(props.keywords.length)} have old or incomplete metrics. Refreshing may use provider credit.`}
            </span>
            <ConfirmButton label="Refresh all" confirmLabel={`Refresh ${fmt(stale)}`} disabled={props.busy || refreshing || stale === 0} onConfirm={() => void props.onRefreshAll()} />
          </div>
        )}
        {props.searchEngine === "google" && <MetricJobs jobs={props.metricJobs} busy={props.busy} onResume={props.onResumeJob} />}
        <div className="flex-1 overflow-auto">
          {visibleKeywords.length === 0 && <div className="p-6 text-center text-sm text-text-dim">No keywords match.</div>}
          {visibleKeywords.map((k) => (
            <button
              key={k.id}
              type="button"
              onClick={() => props.onSelect(k)}
              className={`w-full text-left px-4 py-3 border-b border-border hover:bg-bg-hover ${props.selected?.id === k.id ? "bg-bg-hover" : ""}`}
            >
              <div className="font-medium truncate">{k.text}</div>
              <div className="mt-1 text-xs text-text-dim flex items-center justify-between gap-3">
                <span className="truncate">{localeLabel(props.locationById.get(k.location_id))}</span>
                {props.searchEngine === "google" && (
                  <span className="shrink-0 tabular-nums">Vol {fmt(k.volume)} · KD {fmt(k.difficulty)}</span>
                )}
              </div>
            </button>
          ))}
        </div>
      </div>
      <div className="flex-1 min-w-0 p-6 overflow-auto">
        {props.selected ? (
          <div className="space-y-6">
            <div className="flex items-start justify-between gap-4">
              <div>
                <h2 className="text-xl font-semibold">{props.selected.text}</h2>
                <div className="text-sm text-text-dim">{localeLabel(selectedLoc)}</div>
              </div>
              <div className="flex gap-2">
                {props.searchEngine === "google" && (
                  <button className={buttonCls} disabled={props.busy} onClick={() => props.onRefresh(props.selected!)}>Refresh Metrics</button>
                )}
                <button className={buttonCls} disabled={props.busy} onClick={() => props.onRefreshSERP(props.selected!)}>Refresh SERP</button>
                <ConfirmButton key={props.selected.id} label="Remove" confirmLabel="Confirm remove" disabled={props.busy} onConfirm={() => void props.onRemove(props.selected!.id)} />
              </div>
            </div>
            {props.searchEngine === "google" ? (
              <>
                <MetricGrid
                  rows={[
                    ["Volume", fmt(props.metrics?.volume)],
                    ["Difficulty", fmt(props.metrics?.difficulty)],
                    ["CPC", money(props.metrics?.cpc_usd)],
                    ["Rank trackers", fmt(props.rankTrackers.filter((tracker) => tracker.enabled).length)],
                  ]}
                />
                <div className="text-xs text-text-dim">Last metrics refresh: {date(props.metrics?.ts)}</div>
                <RankTrackingPanel
                  keyword={props.selected}
                  domains={props.domains}
                  entities={props.entities.filter((entity) => entity.search_engine === props.searchEngine)}
                  trackers={props.rankTrackers}
                  history={props.rankHistory}
                  settings={props.trackingSettings}
                  busy={props.busy}
                  onEnable={props.onEnableTracking}
                  onChangeFrequency={props.onChangeTrackingFrequency}
                  onDisable={props.onDisableTracking}
                  onSaveSettings={props.onSaveTrackingSettings}
                />
                <SERPResultsTable rows={selectedSerpRows} />
              </>
            ) : (
              <SERPResultsTable rows={selectedSerpRows} />
            )}
          </div>
        ) : (
          <div className="text-sm text-text-dim">No keyword selected.</div>
        )}
      </div>
    </div>
  );
}

function RankTrackingPanel(props: {
  keyword: Keyword;
  domains: Domain[];
  entities: SearchEntity[];
  trackers: RankTracker[];
  history: Record<number, RankObservation[]>;
  settings: RankTrackingSettings;
  busy: boolean;
  onEnable(keyword: Keyword, target: string, frequency: RefreshFrequency): Promise<void>;
  onChangeFrequency(keyword: Keyword, trackerId: number, frequency: RefreshFrequency): Promise<void>;
  onDisable(keyword: Keyword, trackerId: number): Promise<void>;
  onSaveSettings(settings: RankTrackingSettings): Promise<void>;
}) {
  const [target, setTarget] = useState("");
  const [frequency, setFrequency] = useState<RefreshFrequency>("daily");
  const [budget, setBudget] = useState(props.settings.monthly_budget_usd);
  const targets = [
    ...props.domains.map((domain) => ({ value: `domain:${domain.id}`, label: domain.label || domain.host })),
    ...props.entities.map((entity) => ({ value: `entity:${entity.id}`, label: entity.label || entity.identifier })),
  ];

  useEffect(() => {
    setBudget(props.settings.monthly_budget_usd);
  }, [props.settings.monthly_budget_usd]);

  useEffect(() => {
    if (target && !targets.some((item) => item.value === target)) setTarget("");
  }, [target, targets]);

  return (
    <section className="border border-border rounded overflow-hidden">
      <div className="px-4 py-3 border-b border-border flex flex-wrap items-center justify-between gap-3">
        <div>
          <h3 className="text-sm font-semibold">Rank History</h3>
          <div className="text-xs text-text-dim">Automatic checks scan the top {props.settings.daily_depth}; daily trackers scan the top {props.settings.weekly_depth} on Sundays.</div>
        </div>
        <div className="flex items-center gap-2">
          <label className="text-xs text-text-dim">Monthly cap $</label>
          <input
            className={`${fieldCls} w-24`}
            type="number"
            min="0"
            step="0.5"
            value={budget}
            onChange={(event) => setBudget(Math.max(0, Number(event.target.value) || 0))}
          />
          <button
            type="button"
            className={buttonCls}
            disabled={props.busy || budget === props.settings.monthly_budget_usd}
            onClick={() => props.onSaveSettings({ ...props.settings, monthly_budget_usd: budget })}
          >Save cap</button>
        </div>
      </div>
      <div className="p-4 border-b border-border flex flex-wrap gap-2">
        <select className={`${inputCls} max-w-md`} value={target} onChange={(event) => setTarget(event.target.value)}>
          <option value="">Choose a domain or entity</option>
          {targets.map((item) => <option key={item.value} value={item.value}>{item.label}</option>)}
        </select>
        <select className={`${fieldCls} w-32`} value={frequency} onChange={(event) => setFrequency(event.target.value as RefreshFrequency)}>
          <option value="daily">Daily</option>
          <option value="weekly">Weekly</option>
          <option value="monthly">Monthly</option>
        </select>
        <button
          type="button"
          className={primaryBtn}
          disabled={props.busy || !target}
          onClick={async () => { await props.onEnable(props.keyword, target, frequency); setTarget(""); }}
        >Track</button>
      </div>
      {props.trackers.length === 0 ? (
        <div className="p-4 text-sm text-text-dim">No automatic target tracking for this keyword.</div>
      ) : (
        <div className="divide-y divide-border">
          {props.trackers.map((tracker) => {
            const observations = props.history[tracker.id] || [];
            const latest = observations[0];
            return (
              <div key={tracker.id} className="p-4 space-y-3">
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div>
                    <div className="text-sm font-medium">{tracker.entity_label || tracker.entity_identifier}</div>
                    <div className="text-xs text-text-dim">
                      {tracker.enabled ? `Next check ${date(tracker.next_run_at)}` : "Disabled · history retained"}
                      {tracker.last_error ? ` · ${tracker.last_error}` : ""}
                    </div>
                  </div>
                  <div className="flex items-center gap-3">
                    <select
                      className={`${fieldCls} w-28 text-xs`}
                      value={tracker.frequency}
                      disabled={props.busy || !tracker.enabled}
                      aria-label={`Refresh frequency for ${tracker.entity_label || tracker.entity_identifier}`}
                      onChange={(event) => props.onChangeFrequency(props.keyword, tracker.id, event.target.value as RefreshFrequency)}
                    >
                      <option value="daily">Daily</option>
                      <option value="weekly">Weekly</option>
                      <option value="monthly">Monthly</option>
                    </select>
                    <span className="text-sm font-semibold tabular-nums">
                      {!latest ? "No checks yet" : latest.found ? `#${latest.rank}` : `Not in top ${latest.checked_depth}`}
                    </span>
                    {tracker.enabled && (
                      <button type="button" className={buttonCls} disabled={props.busy} onClick={() => props.onDisable(props.keyword, tracker.id)}>Disable</button>
                    )}
                  </div>
                </div>
                {observations.length > 0 && (
                  <div className="flex flex-wrap gap-1.5">
                    {observations.slice(0, 31).reverse().map((observation) => (
                      <span
                        key={observation.id}
                        title={`${observation.observed_date}: ${observation.found ? `#${observation.rank}` : `not found in top ${observation.checked_depth}`}`}
                        className={`px-2 py-1 rounded text-xs tabular-nums ${observation.found ? "bg-bg-hover text-text" : "bg-red-500/10 text-red"}`}
                      >{observation.found ? `#${observation.rank}` : "—"}</span>
                    ))}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
      <div className="px-4 py-2 border-t border-border text-xs text-text-dim">
        Trackers are opt-in and keep history when disabled or rescheduled. One provider query is shared by every target using the same keyword, locale, device, and day.
      </div>
    </section>
  );
}

function ActivityFeed({ rows }: { rows: string[] }) {
  return (
    <div className="p-4">
      <h3 className="text-sm font-semibold mb-3">Session Activity</h3>
      <div className="space-y-2">
        {rows.length === 0 && <div className="text-sm text-text-dim">No actions in this session.</div>}
        {rows.map((row, idx) => (
          <div key={`${idx}-${row}`} className="border border-border rounded p-3 text-sm">
            {row}
          </div>
        ))}
      </div>
    </div>
  );
}

function MetricGrid({ rows }: { rows: [string, string][] }) {
  // The column count always divides the cells, so no empty cell shows.
  const columns = rows.length === 3 ? "grid-cols-3" : rows.length % 4 === 0 ? "grid-cols-2 lg:grid-cols-4" : "grid-cols-1";
  return (
    <div className={`grid ${columns} gap-px border border-border bg-border`}>
      {rows.map(([label, value]) => (
        <div key={label} className="bg-bg p-4 min-w-0">
          <div className="text-xs text-text-dim truncate">{label}</div>
          <div className="mt-1 text-xl font-semibold truncate">{value}</div>
        </div>
      ))}
    </div>
  );
}
