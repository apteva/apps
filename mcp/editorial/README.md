# Editorial

A standalone content calendar and content-operations app. Install it with **all optional integrations skipped** and immediately plan ideas, briefs, articles, videos, podcasts, newsletters, campaigns and refreshes. No CRM, Calendar, Jobs, Social, Campaigns, Storage, or external account is needed.

## Interface

The panel follows the same compact layout and shared components as CRM and Social. Calendar, Board, List and Settings inherit the dashboard's Terminal or Clean theme in light and dark mode. Select a post to edit it under Post, Channels, Media or History in a side inspector, with a responsive overlay on smaller screens and a prompt before discarding unsaved changes.

- **Calendar** shows four posts per day and folds the rest behind "+N more". On a phone the month is a list of its days.
- **Board** cards move by dragging or with the status menu on each card, which also works by keyboard and touch.
- **List** sorts by any column (status in workflow order, empty values last) and changes status, owner, brand, approval or archive state for all selected posts. Rows that could not change stay selected with the reason. Phones open here.
- **Try again** on a failed channel sets it back to planned, which sends `release.ready` again. The link to a failed Social post is dropped so its old result cannot undo the retry; metrics and the execution log stay.
- Changes made by agents or other people appear by themselves through the app event stream. An open editor merges them with what is being typed and asks only when both sides changed the same field.
- `/apps/editorial/page?item=12&tab=channels` opens one post, optionally on a tab (`post`, `channels`, `media`, `history`). `view` picks the view. Rows in the home widgets use these links.
- **Settings** includes the timezone and due time used for dates without a time.

The monochrome app icon is embedded in the sidecar and served independently of its working directory.

## Home widget

**Editorial calendar** is a `dashboard.home` widget with Month, Week and List views. Operators add it from the Home widget gallery; `suggested` only ranks it there and never places it on its own. Half width defaults to List and full width defaults to Month. List stacks entries vertically, with the date and title on one line and status and destinations on the next. Use the page controls to see more entries. Month and Week share a minimum height and grow to fit their events. Select a date to open its agenda. All views fit their content without internal scrollbars.

The widget opens on **All brands**. When the project has brands, a picker in the toolbar filters to one brand or to Unassigned, and each entry is marked in its brand's colour — the chip's left border and the agenda row mark — with the brand name in the agenda row and in every entry's accessible title, so colour is never the only carrier. Projects with no brands get no picker and keep the content/release colours. The selection is per widget instance and per viewer; the `brand_id` setting only chooses what the widget opens on.

Per-instance settings cover default view, `planned_at` or `deadline` dates, the starting brand, whether channel releases appear, and the list horizon. The widget reads `GET /calendar` and `GET /settings` only; it never writes, and every entry links back into the panel. Releases with a saved URL link to that record instead.

Content events show destinations from their non-archived releases, even when those releases are dated outside the calendar view. Release events show their own channel. The dashboard widget and Editorial panel pair destination icons with color-coded status labels. Compact calendar cells use icons and status dots, and the day agenda shows the full labels.

The same `editorial-calendar` contribution has a declarative native renderer for iOS and Android. Native clients show a full-width agenda rather than reproducing the web month/week interaction. They carry the shared `date_field`, `brand_id`, `show_releases` and `horizon_days` settings into `GET /mobile/calendar-summary`; `default_view` remains web-only. The native summary resolves the project from the trusted app context/header, bounds the horizon and result count, joins brand names, and always returns an `events` array.

The widget refreshes on the app bus topics under `publishes`, so a content or release write anywhere — panel, HTTP or MCP — updates an open dashboard without a reload.

## Brands

Create optional brands in **Settings → Brands**, with a name, color and optional HTTP(S) logo URL. Use the **All brands** selector to view one brand or **Unassigned** across Calendar, Board, Content and Backlog. New content inherits the selected brand; an item's brand is editable in Details. Campaign / initiative remains a separate field, and its filter choices follow the current brand.

Brands have stable project-scoped IDs: renaming a brand preserves assignments. Remove a brand only after reassigning every referenced item, including archived content. Changing the brand of approved content resets approval to pending. Brands organize content within the existing project access boundary; they do not create separate permissions.

Optional per-brand mappings accept Social account IDs and Campaigns record IDs from the project's existing app connections. These filter the release browser and guard result refreshes. An empty mapping leaves that app's records unrestricted. Social posts must have all targets in the mapped account list; posts spanning other accounts are omitted. The Social browser still uses the latest 200 posts. Manual links can be saved for planning while disconnected; refreshing a link outside the saved brand mapping fails without erasing previous results. Mappings do not install apps, connect accounts, schedule or publish anything.

Existing v0.1.x records need no data migration: they appear as Unassigned. Zero brands and zero connected apps remain valid defaults.

## Planning

- Calendar (publication dates and channel releases, or editorial deadlines), board, table and unscheduled backlog.
- Search and filters for workflow, format, owner, approval, campaign and archive state.
- Content records with brief/draft, owner, reviewer, deadline, planned publication, approval, sources, attachment URLs, tags and custom fields.
- Configurable workflow statuses, formats and channel suggestions per project. The first status and format are defaults. Existing values cannot be removed while referenced by any item, including archived items; rename them instead, which moves the items too.
- Multiple releases per content item, each with channel, planned/actual publication, status, URL, notes and results. A standalone release accepts manual result metrics.
- Archive/restore, atomic history snapshots and optimistic revisions. Editing approved title/body/format/sources/attachments/custom fields resets approval to pending, requiring a separate review save.

Owners and reviewers are free-text names, not assignments requiring another app. Attachment fields accept HTTP(S) links; file hosting remains external. Custom fields accept arbitrary JSON values through MCP/API; the panel offers named value rows. Approval is recorded workflow state, not a separate role-based permission boundary. Project access is controlled by Apteva.

## Optional Social and Campaigns integration

Both are `requires.integrations` entries with `required: false`; there are no `requires.apps` entries and no startup calls that install dependencies.

You can link an existing Social post or Campaigns campaign by ID, browse records after binding the corresponding app, and explicitly refresh its results. App-to-app reads use `CallAppResult` and forward the current project. Disconnecting an integration does not affect planning or erase previous results.

Editorial never invokes publishing, sending, scheduling, campaign creation, or configuration tools. In particular, Social's `post_create` publishes/schedules immediately and has no draft-only contract. Create and schedule delivery in the connected app, then link it here. Planning dates, approval and planning status are separate from the remote result snapshot. Changing one does not reschedule or approve the other app's record.

Social currently exposes only the latest 200 posts through `post_list`. A linked older/missing post produces a clear refresh error and preserves the prior snapshot. A direct per-post read API is needed for unbounded historical refresh. Campaigns uses `campaigns_get`, including live statistics. Refreshes are explicit; this version has no background polling, notifications or publishing automation.

## API / agents

All tools use the `editorial_` prefix. See `apteva.yaml` and the tool schemas in `main.go` for the full surface.

- `GET /items`: `q` matches title, body, tag values and custom field values, case-insensitively; a custom field's key is not searchable. Filters `brand_id` (omit for all brands; `unassigned` for records without a brand), `status`, `format`, `owner`, `campaign`, `approval`, `archived` (`false`, `true`, `all`); `limit` (default 100, max 500), `offset`. Returns total, items and their releases. The panel loads all pages before filtering/calendar rendering.
- `POST /items`: title required; other editable fields optional.
- Unknown arguments are rejected on both doors, naming what the operation accepts, rather than being ignored — an unrecognised filter used to answer a deliberately narrow query with a full unfiltered page. Over HTTP that is a 400; over MCP the tool call fails. `POST` and `PATCH` read their arguments from the body, so any argument in their query is refused too. The check lives in the shared dispatch because the SDK publishes each tool's `inputSchema` without enforcing it: `additionalProperties: false` tells a client what is accepted, it does not stop the call. There is still no structured filter on an individual custom field (`fields.<key>=<value>`); search reaches their values, but narrowing by one named field is not yet a filter.
- `GET /items/:id`: item, releases and latest 100 history snapshots, with `history_truncated`.
- `PATCH /items/:id`: `{revision, patch}`. Content edits can reset approval.
- `POST /releases`: `{item_id, channel, ...}`.
- `PATCH /releases/:id`: `{revision, patch}`.
- `POST /releases/:id/refresh`: read linked results and reconcile Social destination status, publication URL and timestamp.
- `GET /calendar`: the flat, pre-merged planning stream a calendar surface needs. Filters `from`, `to` (`YYYY-MM-DD` or RFC3339, defaulting to today and 30 days out, 400 days maximum), `date_field` (`planned_at` or `deadline`), `brand_id`, `include_releases`, `limit` (default 500, max 2000). Returns `events` sorted by date with `truncated`. Each event carries `kind` (`item` or `release`), `date` (the server-side bucket), `at` (the value as stored), the item's identity and, for releases, `release_id`, `channel` and `url`. Releases are matched on their own planned date and joined back to their parent, so a release inside the window appears even when its item's date sits outside it — which is why this is not a filter on `/items`. Archived content and archived releases are always excluded, and releases appear on `planned_at` views only, as in the panel.
- `GET /mobile/calendar-summary`: native-ready upcoming agenda rows. Filters `date_field`, `brand_id`, `include_releases`, `horizon_days` (1–365, default 30) and `limit` (1–20, default 12). The date window begins today in the project's configured Editorial timezone. Project scope comes only from the pinned install or trusted gateway header; a `project_id` query cannot switch it.

When an item has non-archived release channels, `GET /calendar` includes them in its `destinations` array and the native summary exposes them as a display string. This works even when the release dates fall outside the request window or `include_releases` is false.
- `GET /settings`, `PATCH /settings`: settings with revision, including `timezone` (IANA name; empty means UTC) and `due_time` (`HH:MM`, default `09:00`) which decide when a bare date falls due, and optional `brands: [{id, name, color, logo_url, social_account_ids, campaign_ids}]`. IDs are stable strings; mappings are arrays of positive integers. `statuses` are content workflow states, not release states; the first status and format are the defaults used when item creation omits them.
- `GET /integrations`: optional connection states. `?app=social|campaigns` browses existing records. Add `brand_id` to apply the saved brand mappings.

Dates accept `YYYY-MM-DD` or RFC3339 with timezone; the panel uses date pickers and displays calendar timestamps in the viewer's local timezone. You can also type a precise timestamp into the date field. Clear fields with empty strings/arrays/objects, not null. Item and release edits require the latest revision; stale writes return HTTP 409. Release `results` are snapshots or manually entered JSON, not normalized cross-platform metrics.

Item approval accepts `not_required`, `pending`, `approved` and `changes_requested`. `approved` requires a non-empty reviewer. Complete the brief and other reviewable fields before approving: later changes to reviewed content intentionally reset an existing approval to `pending`. Release status is a separate fixed vocabulary: `planned`, `scheduled`, `published`, `failed` and `cancelled`.

Project-scoped installs stay pinned to their project. Global HTTP calls use the gateway project header first, then the authenticated dashboard's `project_id` query. MCP tools require the SDK's current project and ignore argument attempts to override it. The sidecar belongs behind Apteva's authenticated gateway.

## Statuses

Three separate things are tracked, because they answer different questions.

| | Answers | Values |
|---|---|---|
| Item status | Where is the work? | Yours to configure. Default: idea, brief, in_progress, review, ready, scheduled, published |
| Approval | May it go out? | not_required, pending, approved, changes_requested |
| Release status, one per channel | Did it go out there? | planned, scheduled, published, failed, cancelled |

The item follows its channels. When every active release is scheduled or published it moves to `scheduled`; when every one is published it moves to `published`. It steps back to `ready` when a release write undoes that: a scheduled channel returns to planned, a delivery fails, or a published post gains a channel. Publishing that last channel then sends `content.published` again. A status someone chose by hand, which the channels never supported, is left alone, and archiving or cancelling the last channel does not unpublish a post.

An item cannot be moved to `scheduled` or `published` by hand while its approval is `pending` or `changes_requested`. Recording what a channel already did always works, with a warning when the post was not approved, because hiding a live post would be worse.

Reads add a computed `delivery` with a `state`, counts and a label such as "2 of 3 published" or "1 of 3 failed, 1 published". It is never stored.

`ready`, `scheduled` and `published` drive this automation, so keep those names. A workflow without one of them skips that step. `PATCH /settings` accepts `rename: {statuses: {old: new}, formats: {old: new}}`, which changes the list and every item using the name together, with history. Renaming to a name already in the list merges the two. When `statuses` or `formats` is sent in the same call, that list is the new one and must contain the new names.

Upgrading to 0.12.0 adds `scheduled` to projects still on the old default workflow. Customised workflows and all formats stay as they were. New projects no longer start with `idea` and `brief` as formats, which repeated status names.

## Publishing later

Plan and write now, and let something else publish on the date: listen for `release.ready`. It is sent when a release's date has arrived, the content is at `ready` or later, no approval is open and the release is still `planned`. If approval comes after the date, the signal comes then, up to 7 days late, with `late: true`. A workflow without a `ready` status needs an explicit approval instead. Setting a failed release back to `planned` sends the signal again. The first check after installing or upgrading sends nothing for dates already past.

`release.due` still says only that a date arrived, whatever state the post is in. [PUBLISHING.md](PUBLISHING.md) has a procedure and trigger to copy.

## Due events

A `due_scanner` worker turns planning dates into app-bus events. It emits `content.due` when an item reaches its planned publication date, `content.deadline` when it reaches its editorial deadline, and `release.due` when a channel release reaches its planned date. Editorial still publishes nothing itself — the event is the product, and a Workflow, agent or person decides what to do with it.

Every due payload carries the brand: `brand_id` and the human `brand` name, both empty strings for unassigned content so the shape never varies. Items also carry title, format, status, approval, owner, which `date_field` fired and the resolved `due_at` instant; releases add `item_id`, `channel`, `url` and their parent's title, format, brand and approval. Processes can route `release.due` directly using `channel`, `format`, `brand_id` and `approval`.

A bare `YYYY-MM-DD` names a day, not an instant, so **Settings** carries a `timezone` (IANA name, default UTC) and a `due_time` (`HH:MM`, default `09:00`) that decide when that day falls due. A stored RFC3339 timestamp already carries its own offset and is used as written, ignoring both.

Each (topic, record, due instant) fires exactly once, tracked in the app's own table rather than on the record — writing a marker into an item would bump its revision and conflict with anyone editing it. Because the instant is part of the key, rescheduling re-arms the notice: move a release to Friday and it fires on Friday; move it back and it stays quiet. The first scan of a project starts the clock, so installing into a project holding a year of back-dated content does not replay it, and a sidecar that was down still delivers the last 48 hours rather than an unbounded backlog. Archived content and archived releases never come due.

The scanner ticks every five minutes — the SDK's schedule grammar is `@every <duration>` only, so a due time is a frequent check rather than a cron expression. The platform runs it once per project, so both project-scoped and global installs work.

The same tick reconciles linked Social destinations from stored delivery records. It matches each channel and any saved account ID, retains existing review evidence and updates the parent only when every active destination is published or scheduled. Ambiguous or missing targets preserve prior state. Publication timestamps come from publication evidence rather than submission times. Archived items and cancelled destinations are skipped. Refresh uses the same reconciliation path and can find linked posts beyond the first Social page.

## Events

Writes emit on the project's app bus: `content.created`, `content.updated`, `content.archived`, `content.restored`, `release.created`, `release.updated`, `release.refreshed`, `content.published` and `settings.updated`, plus the `content.due`, `content.deadline`, `release.due` and `release.ready` events above. Emission is best-effort and never fails a committed write; a dropped event leaves a widget stale until its next render. Archiving gets its own topic because it is what removes an item from every calendar.

## Development

```sh
GOWORK=off GOTOOLCHAIN=local go test -race ./...
GOWORK=off GOTOOLCHAIN=local go build -o /tmp/apteva-editorial .
# Run from this directory so migrations and UI assets resolve.
APTEVA_BIND_HOST=127.0.0.1 APTEVA_APP_PORT=8098 APTEVA_PROJECT_ID=demo DB_PATH=/tmp/editorial-demo.db /tmp/apteva-editorial
# From apps/:
bun run scripts/build-panels.ts --app editorial
bun run test:editorial-ui
```

Go 1.25.1+, app-sdk v0.115.1. The repository-wide workspace may request a different Go toolchain; `GOWORK=off` validates the standalone installation against its actual published dependencies.

### Compact worker reads and safe result updates (0.4.4)

`editorial_items_get` keeps its existing full-detail default. Execution workers
can set `include_history:false, include_results:false` and optionally
`field_keys:["source_id","constraints"]` to read only current requirements.
Projected item reads list `available_field_keys` so omitted constraints can be
requested explicitly. No historical data is removed.

`editorial_releases_get(id, results_keys:["execution"])` reads one release
without item history. Results are omitted by default; `include_results:true`
explicitly opts into the whole results object.

`editorial_releases_merge_results(id, revision, merge:{execution:{...}})`
recursively merges supplied keys on the server, preserving all unspecified
result keys and histories. Arrays replace; null is a literal value. Record
accepted operations under a map keyed by their immutable ID when an append-only
ledger is wanted. The result is a compact receipt with the new revision,
applied merge and complete-results SHA256. Re-read selected keys to verify.
Stale revisions fail without changing data; re-read and retry the intended
small merge. Merge never changes publisher links, release state or external
posts. Legacy `releases_update.patch.results` still replaces the full results
object and should not be used for worker ledger updates.

## Brand production profiles

Brands can store an optional `persona_id` and a canonical `operating_profile` in project settings. Use it for audience, positioning, voice, visual rules, content pillars, destinations, approval policies and named `production_profiles`. Persona Studio remains the source of identity assets. A persona is optional; storing profile settings grants no publishing or execution authority.
