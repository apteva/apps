# seo

Generic SEO research workbench for Apteva. Track domains, keywords, rankings,
and backlinks; pull metrics from any provider behind one pluggable role.

## Shared market data (v0.8.0)

A global install serves many projects from one database. Since 0.8.0, data
about the market is stored once and shared; what a project chose to follow
stays per project.

- **Shared:** `seo_terms` (a keyword at a location) and `seo_hosts` (a
  hostname), plus everything measured about them: keyword metrics and volume
  history, domain metrics, pages and page metrics, rankings and ranking
  observations, backlinks, SERP snapshots and results, keyword-idea results.
- **Per project:** `keywords` and `domains` (each points at its term or host),
  search entities, rank trackers and their history, tracking budgets, metric
  jobs, and which shared SERPs the project has looked at (`project_searches`).
- **Freshness:** a refresh reuses shared data newer than its window instead of
  calling the provider: domain overview and ranked keywords 24 h, SERPs 24 h,
  backlinks 7 days, keyword metrics and keyword ideas 30 days. Callers can pass
  `force` to always fetch, or `max_age_hours` to tighten the window. Results
  report `cache_hit`, `fetched_at` and `charged`.
- **Who pays:** the project that starts a fetch pays. A project that reuses
  fresh data, or that arrives while the same fetch is running and waits for it
  (`seo_fetches`), pays nothing. Scheduled rank checks are one shared job per
  keyword, device and day: the first project pays, others join for free, and a
  check blocked by one project's budget can be taken over by another.
  `seo_spend` logs every call per project; `spend_summary` and the panel's
  Settings show the month.
- **Library:** `keyword_library_search` and `domain_library_search` browse every
  term and host any project has seen, with the latest metrics, for free;
  `keywords_add_from_library` adds terms to a project. Sharing is on by
  default. A project with `share_to_library` off keeps its new discoveries
  private (`private_project_id`); a term or host another project also uses is
  public.

Removing a keyword or domain removes it from the project only; the shared data
stays for other projects.

## Schema (v0.8.0)

- `seo_locations` — provider/search-engine/language/location catalog used to
  make every paid refresh locale-explicit
- `seo_terms` / `seo_hosts` — shared keyword and hostname identities, with the
  latest metrics denormalised for the library
- `domains` / `keywords` — a project's tracked hosts and keywords
- `pages`, `page_metrics`, `domain_metrics`, `backlinks`, `rankings`,
  `ranking_observations` — shared, keyed by host (and term)
- `keyword_metrics`, `keyword_volume_history` — shared, keyed by term
- `keyword_metric_jobs` / `keyword_metric_job_items` — per-project bulk refresh
  progress; fresh shared metrics complete items without a provider call unless
  the job is forced
- `search_entities` — per-project Google/YouTube entities
- `search_serp_snapshots` / `search_serp_results` — shared SERPs; results carry
  `entity_type` + identifier and resolve to each project's entities on read
- `project_searches` — which shared SERPs a project has searched
- `seo_keyword_idea_sets` / `seo_keyword_idea_items` — cached keyword ideas
- `serp_tracking_settings`, `serp_trackers`, `serp_rank_observations` — per
  project
- `serp_refresh_jobs` + `serp_refresh_job_projects` — shared scheduled checks
  and each project's role (payer, joined, budget_blocked) and charge
- `seo_fetches` — running-fetch lock and freshness record
- `seo_spend` — per-project provider calls and cache hits
- `seo_project_settings` — `share_to_library`

Every snapshot table carries a `raw_json` column that stores the unflattened
provider response, so provider-specific fields survive without schema churn.

## Status

v0.8.0 supports DataForSEO, YepAPI, or both through one provider-neutral adapter.
An installation may bind multiple providers and designate a default; paid MCP
tools and panel actions can select a specific provider. Provider locations,
metrics, rankings, backlinks, and SERP snapshots remain separately tagged.
Provider-sensitive cached reads use the configured default unless the caller
selects another provider; `provider: all` explicitly combines cached providers.
YepAPI keyword refreshes conditionally use its dedicated difficulty endpoint
when the general metrics response omits difficulty or reports zero.

Generic `search_engine` support covers Google and YouTube. Both engines
use the shared locale, keyword, SERP result, entity, and opportunity tooling;
Google additionally keeps domain metrics, tracked-domain ranking history, and
backlinks.
Keyword creation infers the engine from an explicit location. YepAPI YouTube
SERP requests fall back to its video-filtered YouTube search endpoint on
retryable provider failures while retaining the same stored result shape.
Location sync uses each provider's catalog strategy and always creates explicit
Google and YouTube country/language rows. Domain, keyword-metric, and backlink
refreshes remain UI/HTTP-driven; `serp_search` and refreshed keyword ideas are
explicit paid MCP actions.

The panel opens on a project overview and separates the primary workspaces into
Domains, Keywords, and Explorer. Domains are searchable and distinguish owned
sites from discovered competitors; rankings and backlinks live in dedicated
domain tabs. Provider selection, location catalogs, and activity are kept in
Settings because they configure refreshes rather than represent SEO data.

Cached backlink analytics use the provider-supplied `first_seen`, `last_seen`,
and current `is_lost` values already stored on each backlink. The
`backlink_movement` tool and domain panel derive daily gained/lost counts, net
movement, current active/lost totals, and timestamp coverage without creating
snapshots or calling the provider. For a lost link, `last_seen` is used as its
loss marker; the coverage fields make incomplete provider timestamps explicit.

The domain panel links to a paginated backlink detail view powered by the
cached-only `backlinks_browse` tool. It supports URL/anchor search and
active/lost and follow/nofollow filters without making provider requests.

Google keyword metric refreshes are HTTP/UI-only bulk jobs. DataForSEO requests
are grouped by locale and sent in batches of up to 1,000 keywords, with separate
volume and difficulty phases. The app checks account credit before starting,
serializes and deduplicates active metric work, retries rate limits with backoff,
and returns provider-confirmed missing values as successful partial results.
Unavailable fields are not retried automatically; an explicit Resume starts a
new attempt. Job details expose per-keyword available, unavailable, pending, and
failed field states. SERP/ranking refreshes stay separate because they have
different provider costs.

Content opportunities are returned separately for each provider and locale.
They include the project, source snapshot, keyword, provider, and locale IDs for
auditing. A score is emitted only when both volume and difficulty are available;
partial or unavailable metrics carry an explicit status and a null score.

Automatic Google rank tracking is opt-in and uses DataForSEO's asynchronous
Standard Queue. Each tracker can run daily, weekly, or monthly. The daily
policy checks the top 20 each day and top 100 on Sunday; weekly and monthly
trackers use the regular top-20 depth on each run. A configurable $5 monthly
cap applies across all schedules. Identical keyword/locale/device checks share
one provider task across targets. Full SERP snapshots remain bounded, while
compact rank and not-found observations are retained for long-term history and
charts.
