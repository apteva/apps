# seo

Generic SEO research workbench for Apteva. Track domains, keywords, rankings,
and backlinks; pull metrics from any provider behind one pluggable role.

## Backlink monitoring in v0.10.0

Open **Domains → select a site → Backlinks**. Select DataForSEO in Settings
to use paid imports. Each project configures its own tracked domains, including
any competitors. Upgrading does not start a refresh or enable a schedule.

- **Rows per import** defaults to 1,000. Set it to 0 to follow all available
  pages within the budget. The limit covers live and lost rows together.
- **Monthly cap** defaults to $1 per project and host. A zero cap prevents
  new paid requests. Manual and scheduled imports draw from the same amount.
  A changed setting takes effect before the next page. A request already
  in flight can finish.
- **Refresh monthly** is off by default. A worker checks every 15 minutes.
  Enabling it makes the domain eligible on the next check and once each UTC
  calendar month thereafter. An eligible run can reuse fresh shared coverage.
  A failed or interrupted run needs a manual resume to retry during the month.
- **Refresh backlinks** can reuse the last seven days of shared results.
  **Start fresh import** bypasses reuse. Only one DataForSEO import per
  host can run at once. Other projects can follow it without paying.
  A higher limit can extend a recent capped import from its checkpoint.
- **Resume import** continues the latest unfinished run owned by this
  project. Raise the row or spending cap first if necessary. If a provider
  token expires, start a fresh import. A page and its checkpoint commit
  together. Repeated pages or tokens stop the job.
- **YepAPI** retains manual single-page imports of up to 100 rows. Its
  integration has a different billing contract. The DataForSEO budget,
  background imports and scheduling apply only to DataForSEO.

[DataForSEO pagination](https://docs.dataforseo.com/v3/backlinks/backlinks/live/)
uses up to 1,000 rows per request. The importer keeps parameters fixed when
using a continuation token. It can switch to an offset for smaller final
pages within the 20,000 offset window. Beyond that point it stops if the
next full cursor page would exceed a limit.

The app reserves the [published maximum page cost](https://dataforseo.com/pricing/backlinks/backlinks)
of $0.024 per task plus $0.000036 per requested row. A full page costs
$0.06 at these rates. Confirmed task charges replace reservations. An unknown
charge after a timeout stays reserved through the end of the UTC month.
Review the price constants if the provider changes its rates. The cap covers
requests made here, excluding other tools and provider account fees.

### Using the data in editorial workflows

These four read-only MCP tools never purchase data. Use the current project's
domain IDs from `domains_list`. Each report accepts `domain_id`. The three
reports after `backlink_status` also accept `provider`, `limit` (1–100) and
`offset`. Pass the same provider on both sides of a comparison.

| Tool | What to use it for |
| --- | --- |
| `backlink_status` | Check DataForSEO coverage, progress, policy, actual spending and outstanding reservations. |
| `backlink_referring_domains` | Count active links and target pages per registrable domain. Optionally filter by `page_url`. |
| `backlink_events` | Review discoveries, first observations already lost, confirmed losses and recoveries. Filter by `page_url` or `since` in Unix seconds. |
| `backlink_gaps` | Supply `competitor_domain_id`. Match the top pages for shared Google keywords by provider, locale and device, or pass both `page_url` and `competitor_page_url` for a direct comparison. |

For a weekly review, an agent can call `backlink_gaps` per competitor, flag
stale or partial coverage for review, then prioritize article pairs with
the most missing referring domains. Ties favor the larger rank deficit.
Each pair includes counts and up to 20 example domains. The report uses
the latest visible search results and falls back to domain ranking
observations when no matching search snapshot exists. A gap means the
source is absent from the active cache. It does not prove a site never
linked. The SEO app does not edit content, publish, or change another
app's settings.

Migration 015 preserves existing link records and indexes their source
domains and target URLs without inventing historical events. Every link
keeps its source, destination and anchor. The change log begins with
observations after the upgrade. Provider-reported status changes drive it.
An omitted link never counts as lost. The older movement chart continues
to show provider timestamps, separately from observed changes.

### HTTP and local verification

Use `POST /domains/{id}/backlinks/settings` with a JSON policy such as
`{"row_limit":10000,"monthly_budget_usd":1,"monthly":false}`.
`POST /domains/{id}/backlinks/refresh?provider=dataforseo` returns
a background run or a cache hit. `POST /domains/{id}/backlinks/resume`
continues a checkpoint. Pass `project_id` on every global-install request.
Poll `backlink_status` for results and check `run.status` before treating
a dataset as complete. The UI bundle is checked in.

```sh
GOWORK=off go test -race ./...
cd ui
bun install --frozen-lockfile
bun test
bun build SeoPanel.tsx --target browser --format esm --external react --external react/jsx-runtime --minify --sourcemap=external --outfile SeoPanel.mjs
```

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
  for synchronous refreshes report `cache_hit`, `fetched_at` and `charged`.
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
Google and YouTube country/language rows. Domain and keyword refreshes remain
UI/HTTP-driven. Backlink imports also support opt-in schedules. `serp_search` and refreshed keyword ideas are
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
