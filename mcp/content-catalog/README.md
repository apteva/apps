# Content Catalog

## Version 0.7.0 — Publication inventory and distribution

Use **Publications** to record text posts, imported history and ordered assets.
A publication belongs to one brand and one destination. A channel or board
within the account is stored as `details.subdestination_id`. Each Social target
has its own outcome, even when the parent reports partial delivery. Open
**Needs attention** to review media, missing dates, unmapped accounts, identity
conflicts and incomplete scans. Assigning assets requires the post revision.

Storage remains the required file service. Upgrading keeps existing IDs, asset
relationships, verified audiences, event snapshots and legacy tables. Migration
016 groups existing destinations by platform and account reference. Canonical
`social:<install>:account:<account>` references can be mapped to the same
destination. Ambiguous identities remain separate and enter review. No account
starts syncing during migration.

### Configure Social

1. Bind the optional Social role in the app settings. The integration uses
   project-scoped calls to a specific bound installation. The tested version
   is Social 0.24.24.
2. In **Integrations**, choose a brand for each account and save. An existing
   profile mapping can suggest a brand. Confirm shared Storage only if both
   apps use the same installation and media project for these files.
3. Choose automatic sync for an initial full import, overlapping recent scans
   every 15 minutes and full scans every 1,440 minutes. Both intervals are
   configurable. To preview first, leave automatic sync off, save the mapping
   and use **Import history**. Date ranges use an inclusive start and exclusive
   end. Drafts are optional. **Sync history** shows progress and cancellation.
4. A worker checks for due runs every 30 seconds. Each pass handles up to eight
   100-post pages per run. It persists offset checkpoints, checks pagination
   consistency and rotates outstanding delivery checks. A failed scan leaves
   previously committed evidence in place. Pause sync to retain the inventory.

Social calls are limited to `account_list`, `profile_list`, `post_list`,
`account_history_status` and `post_delivery_inspect`. Catalog never publishes,
retries delivery, backfills a provider account or fetches external media.
Run provider backfills in Social. The stored inventory, provider history scope
and provider observation time are independent. Delivery and upload timestamps
never substitute for a missing publication date. A reported success remains
provider-reported until a separate verification. Missing records trigger
review and cannot delete Catalog history.

### External import contract

All tools below use the `content_catalog_` prefix. Create a destination with
`destinations_create` using a stable account reference, platform, name and
brand ID. Start a run with `sync_start`, supplying its destination, mode
(`full`, `historical`, `recent`, `refresh` or `preview`) and optional expected
record count. Submit up to 200 rows per `posts_bulk_upsert` call.

```json
{
  "destination_id": "<destination>",
  "sync_run_id": "<run>",
  "idempotency_key": "page-1",
  "checkpoint": "next-page",
  "publications": [{
    "external_post_id": "987654",
    "title": "Product demonstration",
    "status": "published",
    "published_at": "2026-11-28T15:00:00Z",
    "observed_at": "2026-12-01T10:00:00Z",
    "audience": {"visibility": "restricted", "groups": ["premium"]},
    "assets": [{"storage_installation_id": 25, "storage_file_id": 4501, "role": "main"}],
    "offers": [{"offer_type": "individual_purchase", "price_minor": 1299, "currency": "USD", "status": "active"}]
  }]
}
```

Use a stable `source_key` for provisional rows and include it when the native
ID arrives. Supply RFC3339 timestamps. Omitted fields survive updates. An
empty string clears optional text, empty arrays clear lists and a supplied
audience replaces the policy. Keep credentials and signed URLs out of metadata.
Rows with older observations, ambiguous identities or revision conflicts
return item errors. Review the counts and results. Retry the identical batch
with the same key after a lost response. Use a new key for corrected rows.
Preview retains counts and receipts only. Read `sync_list`, then use
`sync_complete`, `sync_fail` or `sync_cancel`. A partial run needs a fresh
scan for complete coverage. A link review pins membership while allowing
delivery updates. Manually edited and historically verified evidence is protected.

Use `distribution_summary` for grouped counts and `distribution_matrix` for
a cursor page of assets and up to 40 destination columns. The basic matrix
includes direct derivatives and previews. Only declare
`coverage: {"scope":"all","complete":true}` at completion for an exhaustive
external full run with an explicit expected count. Confirmed absence requires
matching counts, a mapped brand, no unresolved media or conflicting evidence,
and a full inventory less than 24 hours old. Social provider history alone
cannot prove lifetime absence.

Run `CATALOG_SCALE=1 go test ./...` to include the 10,000-record external
import and the 100,000-asset, 100,000-publication query fixture. Run
`bun test ui` in this directory and `bun run scripts/build-panels.ts --app content-catalog`
at the apps repository root after changing the panel.


## Version 0.6.14 — Declared tool arguments

Every Catalog tool now declares its arguments as named schema properties,
including optional ones. Before, 18 tools such as
`content_catalog_sessions_create` and `content_catalog_assets_attach` named
their arguments only in the description. Models that fill only declared
fields called them with no arguments and got errors like
`brand_id required`. Extra fields are still accepted.

## Version 0.6.13 — Catalog display titles

Assets support an optional human-readable `title` in Catalog. Cards, details,
playback labels, tag editing and publication asset choices use it as the
heading. Cards reserve two lines for the title and show the source filename
underneath. An empty title uses the source filename as the heading.

Edit a title through **Edit title / labels** in asset details, or call
`content_catalog_assets_labels_update` with one `asset_ids` entry, `title`
and `expected_revisions`. Titles are trimmed, limited to 300 characters and
saved with a revision check. Empty `title` clears it. Omitting it preserves
the current value, including during bulk tag edits.

Asset detail, session list and search responses include `title`. The existing
`name` field contains the source filename. Both fields are searchable,
including title matches beyond the first candidate page. Session name sorting
follows the displayed title. Titles live in Catalog and can be copied from an
existing Media title through an explicit edit.

## Version 0.6.12: per-asset tag editing

Asset cards in session grids, grouped outputs and search results expose **Edit
tags**. Asset details offer the same action. The tag editor shows every saved
tag as a removable chip and accepts comma-separated additions, including
namespaced tags such as `review:hold`. Saving includes the asset's expected
revision. A conflict offers an explicit reload before retrying.

`content_catalog_assets_labels_update` supports `tags_add` and `tags_remove`
alongside its existing `tags` replacement field. Supply one Catalog asset ID
in `asset_ids` for a single-asset edit, or up to 100 for an atomic bulk edit.
Delta edits preserve unrelated tags. Adding an existing tag or removing a
missing tag is harmless. A tag cannot be both added and removed in one call,
and delta fields cannot be combined with `tags`. The final tag set remains
limited to 25 normalized tags. The response includes saved tags and revisions.

Read the asset with `content_catalog_assets_get` first, then supply
`expected_revisions` from that result. To remove one hold tag while keeping
the other tags, call the label-update tool with the following arguments.

```json
{
  "asset_ids": ["<catalog-asset-id>"],
  "expected_revisions": {"<catalog-asset-id>": 7},
  "tags_remove": ["review:hold"]
}
```

Tags remain generic Catalog metadata. Editorial review rationale continues to
live in Editorial.

## Version 0.6.11: delivery verification receipts

`content_catalog_hosting_check` now verifies delivery after the provider reports
ready and stores a durable receipt on the hosting record. Provider readiness
(`status`) and delivery verification (`delivery_status`) are separate:

- `delivery_status`: `pending`, `verified` or `failed`, with `delivery_reason`
  and `delivery_verified_at`.
- `delivery.source`: Storage file ID, the hash recorded at upload
  (`hosted_sha256`), Storage's current verified hash, Media's source hash and
  `hash_match` (`verified`, `mismatch`, `unavailable`). Bunny's `originalHash`,
  when present, is recorded as `provider_hash`; it counts only as an exact SHA-256
  match, otherwise it is `unrecognized` or `unavailable` and never fails delivery.
- `delivery.destination`: provider, connection, library, collection, video ID,
  GUID/library/collection confirmation and provider stage.
- `delivery.duration`: Media `source_ms`, provider whole-second
  `provider_seconds`, `difference_ms`, the part explained by provider rounding
  (`provider_rounding_ms`, up to 1000 ms), the remaining audio/container
  difference (`container_difference_ms`) and `tolerance_ms` (1500 ms).
- `warnings`, `checked_at`, `verified_at`, `next_check_at`.

Delivery is **verified** only when the hosted source hash equals Storage's
current verified master hash, the provider confirms the video ID and library,
and Media's duration for the same source hash is within tolerance of the
provider length. A replaced master (`source_hash_mismatch`), a length outside
tolerance (`duration_mismatch`) or a provider failure (`provider_failed`) is
**failed**. Missing evidence stays **pending** with a specific reason:
`provider_processing`, `provider_identity_unconfirmed`,
`provider_library_unconfirmed`, `storage_checksum_unavailable`,
`storage_checksum_<status>`, `hosted_source_hash_unknown`,
`provider_duration_unavailable`, `media_not_bound`,
`source_timing_unavailable` or `source_timing_not_hash_bound`.

The background checker retries pending delivery for ready videos with backoff
(up to 20 attempts; `media_not_bound` is not retried). Network failures leave
delivery pending. Checks only read Storage, Media and the provider's video
record: they never upload, re-fetch or read player pages or the CDN. Linking an
existing Bunny video queues a delivery check. Historical hosting records keep
their data and stay `pending` / `not_checked` until someone runs
`content_catalog_hosting_check`; they are not swept automatically. Card
summaries include `delivery_status`.

SOP: after hosting, call `content_catalog_hosting_check` (or read
`content_catalog_hosting_list`) and act on `delivery_status`. Report `verified`
with the receipt, stop and report `failed` with its reason, and treat `pending`
as "Catalog is still checking". Do not re-request hosting or compare durations
yourself.

## Version 0.6.10: exact asset ID on session lists

`content_catalog_assets_list` and HTTP `GET /assets` now honor optional `id` as
an exact **Catalog asset ID**, within the required `session_id`. The filter is
applied before ordering/limits and combined with project, lifecycle and purpose
visibility. Results contain zero or one asset. An unknown ID, a different
session/project, or a visibility exclusion never falls back to a whole-session
list. Explicit empty/non-string IDs fail; repeated HTTP `id` parameters fail.
Omitting `id` retains the normal session listing.

For individual inspection, especially when the session is unknown or an asset
is archived/intermediate, workers should call `content_catalog_assets_get` with
its Catalog `id`. Always verify the returned asset ID before downstream action;
a filtered empty list is not an instruction to use the first session asset.
Storage file IDs are a different namespace. Read-only MCP annotations remain
unchanged. No business records, files, SOPs or publishing Actors are changed.

## Version 0.6.9: provider-neutral publication audiences

Existing shared posts now have `audience_type` (`public`, `restricted`, `private`,
`unknown`), optional provider `access_policy` (e.g. `membership`), `group_scope`
(`all_eligible`, `selected`, `unknown`), provider `group_ids` and optional
`group_labels`. Selected groups require distinct IDs; the other scopes have no
ID list. Policies and groups require a restricted audience and a stable platform
account. Group labels are caller-supplied provider names, never business presets.
Existing free-text `audience` is preserved as a legacy note; migration never
infers structured access from it or from asset intent, filenames or prices.

Both single-asset and multi-asset record tools accept these fields. An optional
`publisher_ref` (`app`, `install_id`, `record_id`) preserves the publisher's native
reference alongside `evidence_source`, external ID and link. Catalog does not
fetch provider data, scan folders, upload, publish, or automatically reconcile
historical assets.

Post lists also accept exact `external_post_id` with platform and account, so
workers can read the canonical record/revision before a correction.

New imports with a nonempty platform, account and external post ID reconcile by
that exact project-scoped identity. Identical imports return `unchanged=true`
without duplicate records or audit events. Audience corrections require
`expected_revision`; verified audience corrections also require explicit new
`evidence_source`. Historically verified post membership and known external identity
remain immutable. Missing native/account identity may be filled explicitly with
a revision guard and new verification evidence; it is never inferred. Legacy duplicate identities stay intact and ambiguous imports
fail for review rather than silently merging or selecting one. Posts without a
complete external identity retain the existing explicit create/update behavior.

`actual_at` can be empty even for `verified_published` when the original publication
time is unknown. Verified state still requires a native ID/link and evidence.
`observed_at` is separate and defaults to the current verification time for a new
observed outcome; callers may supply a known RFC3339 observation time. Never use
an upload date, screenshot capture date or observation time as publication time.
Editing audience in the UI preserves the exact existing publication date.

`content_catalog_search`, `content_catalog_posts_list` and
`content_catalog_asset_publications_list` accept exact `destination`,
`account_ref`, `audience_type`, `access_policy`, `group_scope`, and `group_id`
filters. Policy/group filters require platform and account; group IDs belong to
that account. Confirmed `all_eligible` covers any eligible provider group in the
account; selected coverage matches only explicit IDs; unknown never proves group
coverage. `never_used`, `not_published` and `ready_to_publish` use the same target.
Public sharing does not satisfy restricted sharing, and another platform/account
never satisfies this one. Unknown compatible account/audience/group scope blocks
**automatic readiness** instead of guessing that an asset is safely unshared.

Verified search/availability checks match historical **audience snapshots**, not
just a post's current audience. Publication changes therefore cannot reassign old
Public evidence to Members or erase earlier verified use. The compact `uses`
summary and `publications` expose audience, publisher reference, observation time
and recorded/verified scope history (`recorded_audiences` / `verified_audiences`). Membership and history lookups are batched for search
and publication-list pages. Lists use `limit` (1–200) and `cursor`; follow nonempty
`next_cursor` with unchanged filters. `/posts/<id>` and MCP `posts_get` return the
post revision plus latest 100 before/after audit snapshots, observation time and
recording time. Historical events without audience evidence remain unknown.

Cards show clickable platform/audience/status badges. Details show native IDs,
external links, account, provider group labels/IDs, publisher reference, evidence,
unknown publication dates, observation dates and audience history. The session
filter modal and global search expose audience and account group filters. Post
forms support the same structured fields and explicitly allow unknown dates.
Content approval, suitability rating, lifecycle, favorites, tags and Patreon
intent remain independent.

## Version 0.6.8: guarded source corrections

`content_catalog_assets_link_source` now returns `status=inserted`, `unchanged`
(identical saved edge), or `conflict` with `linked=false`. A conflict is not a
successful link or correction. The response includes the actual saved source
list and child revision. Inserted links advance the child revision and retain
before/after evidence; identical links and conflicts do not change it.

Use `content_catalog_assets_sources_replace` for explicit corrections or removal:

```json
{
  "child_asset_id": "<child Catalog ID>",
  "expected_revision": 3,
  "expected_sources": [
    {"asset_id": "<parent ID>", "relation": "derived_from", "source_order": 0, "media_render_id": 123}
  ],
  "sources": [
    {"asset_id": "<parent ID>", "relation": "cropped", "source_order": 0, "media_render_id": 123}
  ],
  "idempotency_key": "<stable key for this exact correction>",
  "reason": "Correct the recorded immediate crop parent"
}
```

Read the child's revision and complete immediate source list first. Supply all
four edge fields explicitly; extra readback display fields are ignored. Edge
comparison is independent of array order. `sources=[]` removes all immediate
links. The operation validates child/parent ownership, prevents self-links and
cycles, checks both concurrency guards, replaces the entire list, increments the
revision only when changed, and saves the before/after evidence in one SQLite
transaction. Lineage writers acquire the database writer lock before inspecting
the graph, so concurrent edits cannot jointly create a cycle.

Reuse the identical arguments and key after an uncertain response: successful
retries do not increment revisions or duplicate audit events. Reusing a key for
another request fails. If lineage changed after a saved operation, a replay
fails explicitly instead of pretending the saved state is current. A new key
with an old revision or stale source list also fails. The result reports the
actual saved `sources`, `revision`, `status`, `audit_event_id`, and `replayed`.
Asset detail exposes project-scoped `source_history`, including before/after
edges, revisions, reason, operation key and time (latest 100 events).

Only Catalog relationships change. Storage files, render IDs, Media metadata,
lifecycle, review, hosting and publication records remain intact. Source assets
may be archived or intermediate: their provenance remains readable. This tool
does not authorize processing those sources or bypass eligibility safeguards.

## Version 0.6.7: content purpose and hidden provenance

Assets have an explicit `role`: `unspecified`, `main`, `derivative`, or
`intermediate`, independent of their source links, media type, review and
lifecycle. A cleaned master can be Main and keep its archived original as a
source. Existing records default to Unclassified; migration does not infer roles,
classify historical files, or rewrite business records. Optional `output_type`
is a generic lowercase category token, such as reel, screenshot, portrait or
trailer. Categories drive the grouped card counts; unspecified categories show
media kinds instead of guessing from filenames.

The asset modal and bulk editor set purpose/category through
`content_catalog_assets_labels_update`, with required expected revisions for
purpose changes. Updates are transactional, append purpose audit events and
preserve files, source links, hosting and publications. Stale batches fail with
no partial changes. Exact source search, global search, asset lists and session
reads accept `role`, `output_type` and `include_intermediates` (default false).
An explicit `role=intermediate` also enables inspection of that role. Lifecycle
remains independent: seeing intermediates does not expose archived cards.

Default cards and agent selection exclude intermediates. Direct reads expose
them and their provenance; eligibility is false and new hosting/publication
requests reject them. Recorded hosting checks and historical reads remain
available. Descendant and ancestor traversal still follows intermediates and
archived ancestors; only result cards are filtered. This changes Catalog only.
Media is unchanged, and Catalog cannot intercept direct calls to other apps.

**Grouped by main** is the default for browsers without a saved display choice.
It follows project-scoped recorded ancestry through hidden or archived context
nodes to a visible main asset, returning each selected output once. Main assets
stay roots even when they have parents. Context never becomes a card or counts
as an output. Main-only filtering keeps the selected main's outputs accessible.
Grid and search also guard lifecycle before rendering to avoid stale archived
cards after changing scope. Archive/All and intermediate inspection are explicit.

An asset's `ancestors` array contains thin provenance nodes (identity, purpose,
category, lifecycle and source links), batched across the page. These nodes are
context only, not extra content results. The original `sources` are unchanged.

For the reported collection, assign the eight masters Main, the four supporting
frames Intermediate, and the 104 selected outputs Derivative with their output
categories. The result is eight main cards, each with 3 reels, 5 screenshots and
5 portraits. These counts are data-driven; they are not coded into the app.


## Version 0.6.6: exact source search

`content_catalog_search` and HTTP `/search` accept `source_asset_id` (an exact
Catalog asset ID) and optional boolean `include_descendants`, default false.
Direct mode returns assets whose recorded sources include that ID. Descendant
mode follows recorded links through all intermediate assets in the same project.
The source itself is excluded. Each result appears once with its source links;
filenames and descriptions never establish ancestry. Unknown or inaccessible
source IDs fail explicitly. Descendant mode requires a source ID.

These are asset filters: use `entity_type=assets` (or `all`, which returns only
asset matches for this query). Existing brand, session, date, lifecycle, review,
text and publication filters continue to apply to returned assets before
pagination. Intermediate nodes are not restricted by result filters; for
example an image query can traverse a video intermediate, and active crops can
still be inspected when a parent has been archived. Active remains the default
lifecycle for returned assets and their sessions.

### Generic planning workflow

1. Resolve the source's exact Catalog ID; do not identify its images by filename.
2. Search with `source_asset_id`, `kind=image`, and the required review/lifecycle
   filters. Enable descendants when linked crops or other nested outputs are needed.
3. Collect every page: a nonempty `assets.next_cursor` means more matches remain.
   Pass that value as `cursors.assets` with the same filters until no cursor is
   returned. The limit of 100 is a page size, never an inventory count.
4. Exclude published or otherwise unavailable assets using recorded publication
   evidence, then check the planning app's reservations separately. Catalog
   publication filters cannot see reservations stored only in Editorial or
   another planner. Treat related crops of a reserved frame as the same moment.
5. Recheck Catalog eligibility before processing or publishing selected assets.
   Missing lineage or failed searches are uncertainty, not proof of exhaustion.

Example (replace the source ID with the selected source):

```json
{
  "entity_type": "assets",
  "source_asset_id": "<catalog-source-id>",
  "include_descendants": true,
  "kind": "image",
  "review_status": "approved",
  "lifecycle": "active",
  "limit": 100
}
```

This release adds a source lookup index and read-only search behavior. It does
not create source links, scan folders, reserve assets, or change other apps.

## Version 0.6.5: session hosting tool discovery

The read-only hosting list advertises both asset and session queries with an
exclusive choice in its MCP schema, matching the existing handler.

## Version 0.6.4: durable hosting requests and encoding progress

Explicit hosting requests persist while waiting for checksum verification and
resume automatically after eligibility and destination checks. Pending remote
videos refresh automatically, showing encoding progress, provider stage, and
transcoding messages. New uploads use Media's title when available, otherwise
the session title and filename. Existing hosted titles stay unchanged. These
workers only follow recorded hosting work; they never scan folders.

## Version 0.6.3: verified Storage checksums during hosting

Catalog refreshes an asset's checksum from Storage's verified result and
requests exact-file repair when hosting encounters a pending checksum. In v0.6.3, callers
retried hosting after verification; the durable intents described below now
resume automatically, while existing reservations prevent duplicate uploads. Storage checksum-ready events
also refresh the existing Catalog asset record.

Content Catalog coordinates production sessions, Storage files, Media metadata, Gigs, cloud video hosting, and platform posts. Catalog owns stable IDs and relationships. Storage owns file bytes; the publishing platforms own external posts.

## Sessions and files

A brand has an explicit Storage root. Each session has an explicit brand and stable ID; its recording date can be unknown and filled in later. In **Add file**, users can drop or select several local files. The panel uploads each selected file through Storage into `<brand root>/sessions/<date or undated>/<session ID>/`, then Catalog verifies the returned Storage file ID and exact folder before linking it. The folder stays fixed when a recording date is edited. Progress, cancellation, and retry are shown per file. If upload succeeds but linking fails, the file remains in Storage and its ID is shown for a link retry. Existing Storage files can still be attached by ID or chosen from the explicit read-only import preview.

Catalog never automatically scans Storage folders. Upload happens only after a user selects files and clicks **Upload selected**. Session cards and asset details show available image or Media previews, with original file playback for supported formats. `media.completed` updates cached state only for already linked assets.

The session page can filter its linked files by name, Storage ID or Media description, content type, Media duration, platform, and recorded post status. Lengths are read from Media only for the session's linked video and audio files when that page opens; missing lengths remain unknown. The filters do not scan Storage or change publication records.

Session and search file cards show cloud hosting badges such as **Bunny · Ready**, **Bunny · Processing**, or **Bunny · Failed**. They read the recorded hosting state in Catalog; displaying a badge does not upload a file or contact the host. Hovering a badge shows its connection and last check time when available.

The session page keeps a compact file-search field and **Filters** button above the asset grid. Content type, sharing status, platform, sort order, quick publication choices, and the duration range live in the filter modal. Active filters are summarized beside the button, with a count and **Clear filters** action. **Show files** returns to the grid; closing and reopening preserves the selected filters. **Reset filters** preserves the separate file-search text.

The session length filter has two slider handles and exact minimum/maximum inputs in seconds. Both endpoints are included. Range filtering only includes videos and audio with known Media durations; **Unknown only** shows videos and audio whose length is unavailable. **Any length** resets the range.

Clicking a file card opens a wide modal with its preview or player, metadata, review controls, cloud hosting, and platform posts. Close it with **Close**, Escape, or a click outside the dialog to return to the file grid. Review and hosting updates keep the file dialog open; post editing returns to the file dialog when finished.

## Asset display and source links

Session pages offer **Grid** and **Grouped by original**. The choice is remembered in this browser. Grouped view uses only recorded source relationships, with several source cards across a row and expandable, compact derivative cards below them. Nested derivatives keep their immediate parent, previews, descriptions, hosting badges and per-asset platform status. Shared derivatives appear once under their first linked in-session source; all source links remain available in the asset modal. Sources from another session can be opened from the same parent controls.

The filter modal offers **All assets**, **Sources / no parent linked**, and **Derivatives only**. Grouped filtering retains nonmatching parents as clearly marked **Context** and expands paths to matching derivatives. The displayed match count excludes context cards; Grid shows only matches. Source filters mean recorded parent presence, not proof that a file is an original. Badges use explicit `kind`/`relation` values for Original, Clip and Reel; missing parents are labeled **No source linked** rather than inferred from file names.

### Generic asset labels (0.6.0)

Every asset can carry a Catalog-owned **Favorite** flag, up to 25 normalized generic tags (for example `share-next`, `teaser`, or `best-take`), and one Patreon intent: **Unset**, **Free**, or **Paid**. The intent is a planning label and does not publish or change Patreon. Cards show the star and compact badges; the asset modal edits one asset, while the selection toolbar applies the same changes transactionally to up to 100 assets. Session filters and global Catalog search support favorites, exact tags, and Patreon intent alongside publication state. `content_catalog_assets_labels_update` accepts expected revisions so stale bulk edits fail without a partial update.

Asset detail, session lists and search return `sources` directly on each asset, including parent name, session ID, kind and recorded relation/order. One project-scoped SQL query enriches the whole page, including cross-session source metadata. Display changes do not write relationships, generate derivatives, scan folders or modify publication records.

## Current Media metadata

Asset detail, session asset lists and search return `description`, `description_source`, `description_updated_at`, `media_status`, `media_rating` and `duration_ms` directly on each asset. Media is authoritative; descriptions are read live and never persisted in Catalog. `probe_status: ok` maps to Catalog's existing `completed` status. Missing Media records return `missing`; read failures return `unavailable` with `media_error`, clearing stale response metadata.

Media 0.14.7 adds `media_get_batch`. Catalog reads only explicitly linked file IDs, deduplicated in batches of up to 100, without Storage enumeration, processing or URL signing. Global text search checks Media descriptions before pagination while retaining brand/session, publication and date filters. If Media fails during description search, the request reports that failure instead of silently returning incomplete matches. Lists still return linked assets when Media is unavailable. Cards display a compact description and Media status/rating; details show the full description and its provenance.

## Platform posts

A post records one destination outcome and may include several assets of the same brand, including assets from different sessions through the MCP tool. The session page shows each shared post once and shows its platform status icon on every member asset. Users can create or edit posts from the session or an asset. A post stores destination, account or tier, title, planned and actual times, external ID or URL, status, and evidence source. Status changes append an event. Verified live requires an external URL or ID, an actual time, and evidence. Once a post has verified publication history, its asset membership cannot change.

The old per-asset publication MCP tools remain as a compatibility interface. Migration 004 copies legacy per-asset rows into posts, grouping former release targets only when their shared fields agree. It preserves the old tables as an archive and never modifies other apps. Search and availability now read the post records. Hosting a video never implies external publication.

## Automatic session hosting collections

Only an explicit `content_catalog_hosting_request` (or **Host approved asset**)
can create a remote collection. The asset and its session must be active, the
asset approved, and the brand's video-host connection bound. Browsing, search,
imports, and existing-video backfill do not create collections or upload files.

The destination order is the session's `host_collection_id`, then the brand's
default collection. If both are empty, Catalog's optional provider collection
contract finds or creates a collection named exactly after the session title
(Bunny supports 1–100 characters). A single matching name in the selected
connection/library is reused; multiple matches require an explicit collection
ID. Lookup reads all pages before creating anything. Bunny is the first provider
with this capability; providers without it retain their existing upload flow.

Catalog saves the collection ID on the session and increments its revision.
Later uploads reuse that ID even if the session title changes. Existing hosting
records are checked first, so historical or backfilled videos are not moved or
transferred again to create a session collection. An explicit brand default
continues to be used without creating a session collection.

A durable reservation prevents concurrent requests or restarts from sending
another collection-creation call. If creation times out, a retry reads the host
to find the uniquely matching collection. If no unambiguous result is visible,
hosting stops; an operator can check the host and explicitly set the session's
collection ID. Revision checks preserve edits made during the request. A remote
collection already created remains on the host if saving the session fails;
its saved result is reused on retry. No automatic scan, publication, Storage
move/deletion, or Media mutation is involved.

## Boundaries

Cloud hosting remains an explicit request for an approved video. Bunny Stream is the first provider. A session may override its brand video-host collection through the session create/update MCP tools. The `content_catalog_hosting_link_existing` MCP tool backfills an existing Bunny video by GUID, verifies it through `get_video`, and records its library, collection, duration, ready status, and source evidence. It never calls `fetch_video`. A linked existing video blocks a later hosting request for the same asset. Media's source checksum can corroborate the Storage asset record; Bunny supplies no cryptographic proof that its video matches those bytes. The backfill action has no UI control. Catalog does not automatically host based on size, discover Media derivatives or publish externally. Version 0.7 adds optional Social sync. A human or external workflow records post evidence through the UI or MCP tool.

Run checks from this directory with `GOWORK=off go test ./...` and `GOWORK=off go build ./...`. Build the panel from the `apps` repo with `bun run scripts/build-panels.ts --app content-catalog`.


## Reversible archive (0.5.0)

Assets and sessions have an independent `lifecycle: active | archived`. Editorial approval remains unchanged. The **Lifecycle** selector offers **Active** (default), **Archive**, and **All** on sessions, session assets and search. Archive includes assets whose parent session is archived, even if their individual lifecycle is active. Asset details remain directly readable and show eligibility, archive reason/time, original session ID, revision and lifecycle history.

From an asset modal, use **Archive**, **Move** or **Restore**. Grid view also supports selecting several assets for a single operation. Archive requires a reason and can optionally move assets into a same-brand session. Create the destination session and use **Archive session** if it should be an archive collection. Session archive hides its assets from normal selection without rewriting their individual lifecycle. Restore the parent session first, or restore selected assets into an explicitly chosen active destination.

Moving changes Catalog membership only. It preserves asset IDs, Storage IDs, descriptions read from Media, source links, render references, hosting, post membership and existing audit history. Storage folders/files are never moved, copied or deleted. Restore defaults to each asset's original session; destinations must have the same brand and be active. A destination containing another link to the same Storage file causes the entire batch to fail rather than merging IDs.

The MCP tools `content_catalog_assets_archive`, `content_catalog_assets_move`, `content_catalog_assets_restore`, `content_catalog_sessions_archive` and `content_catalog_sessions_restore` are also available through HTTP `/action`. Every operation needs a stable `operation_id` and current expected revisions. Asset batches require `expected_revisions` mapping each asset ID to its revision. Supply `destination_revision` when changing sessions, or `destination_revisions` mapping session IDs for a batch restored to different original sessions. Exact retries return the saved result without another revision or audit event; reusing a key for different arguments fails. Stale revisions, missing destinations and cross-brand moves roll back the whole transaction.

### Agent selection policy

Use `content_catalog_search` with `availability=ready_to_publish`, the explicit brand/destination, and the default active lifecycle. Never use `lifecycle=archived` or `all` for ordinary processing, calendar or publishing selection. Before starting work from a cached selection, call `content_catalog_assets_eligibility` with the explicit asset IDs. Every item must have `eligible=true`. File-only checks also require the exact `storage_install_id`; mixed active/archive links require an explicit active asset identity. Missing records or failed eligibility reads must stop the workflow.

Catalog rejects hosting uploads, attaching/upload routing into archived sessions, and new planned/scheduled/submitted post records containing archived assets or sessions. Normal post listing excludes archive members; explicit archive/all inspection and direct historical reads preserve their evidence. Hosting readiness checks and existing-video backfill remain available for historical inspection; these do not transfer bytes or publish posts. Lifecycle changes emit `content-catalog.lifecycle.changed` for external consumers to invalidate cached selections.

This release changes **Content Catalog only**. It does not modify Media, Media Processing agents or external publication tools. Agents that call those apps directly must follow the Catalog eligibility policy; Catalog cannot intercept direct calls or cancel work already running in another app. Existing Holly records are not automatically archived or relocated on upgrade.

## Hosting progress and checksum waiting

An explicit **Host approved asset** action persists an intent tied to the exact
asset, Storage install/file, session, and video-host destination. If the checksum
is pending, Catalog shows **Waiting for checksum verification** and its Storage
state. The Storage checksum-ready event resumes that intent; a bounded worker
checks saved intents every 15 seconds as a fallback after restarts or missed
notifications. It checks only those explicitly requested files, never lists
Storage folders or creates hosting requests for other assets.

Before resuming, Catalog checks active asset/session lifecycle, current approval,
Storage binding, and the saved connection/library/collection policy. A manually
changed destination or revoked eligibility blocks the request for review.
Another asset's automatically created session collection can be reused. The
final approval and route are checked again before the provider transfer.
**Cancel waiting upload** stops an intent before transfer; it cannot cancel an
upload that already started. Failed checksums stop the request. Temporary read
errors back off, while ambiguous collection or video mutations need explicit
reconciliation and are never automatically repeated.

New uploads use an explicit MCP `title` when supplied, otherwise the current
Media title when available, otherwise `<session title> — <filename>`. The chosen
title is saved with the intent. Existing hosted titles are never renamed.

Catalog keeps `encode_progress`, numeric `provider_status`, `provider_stage`,
and the complete `transcoding_messages` from Bunny. Unknown progress is null;
unknown stage codes remain visible rather than being invented. Bunny's encoding
and upload failures are terminal. Only recorded remote videos in `processing`
are checked automatically; ready, failed, and unresolved transfers stop polling.
Provider read errors preserve the last observed state and retry with backoff.

Asset cards show observed stage/percentage or a checksum-waiting badge. The file
modal shows percentage, provider stage, messages, last check, and any refresh
error. Its progress refresh uses read-only Catalog records every five seconds;
session cards refresh every fifteen seconds without reloading Media or the
player. `content_catalog_hosting_list` accepts exactly one `asset_id` or
`session_id` and returns both `hostings` and `hosting_intents` without a provider
call. Manual **Check readiness** remains available.

These changes affect Catalog only. They do not modify Media, move/delete files,
scan folders, or publish to Social/Patreon. Upgrading creates no new hosting
intents for historical files. Existing pending remote uploads can be observed
automatically after upgrade; no historical checksum wait is silently converted
into permission to upload.
