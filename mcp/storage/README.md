# Storage 0.19.0

Storage provides project-scoped file metadata, virtual folders, uploads, search,
and sharing. Bytes live on disk or in a bound S3-compatible bucket. The Go
sidecar uses app-sdk v0.131.0 and requires Go 1.26.8 or newer. The React
panel, file card, and native mobile surface share the HTTP API.

Direct multipart completions expose `checksum_status=pending` while a durable
background job streams the stored object through SHA-256. `files_get` reports
the state; `files_ensure_checksum` queues an exact-file repair. Verification
persists the backend object key separately, so repairs keep existing file IDs,
URLs, and physical locations unchanged.

Pending-upload quota covers unfinished uploads only. Completion releases the
reservation in the same database transaction as the file and completion
receipt. Completion replay retries stale cleanup; failed releases are logged
and queued for repair. Startup, periodic sweeps, and new upload admission
reconcile reservations against completion receipts and cleanup jobs without
changing saved files or genuine unfinished uploads.

## Version 0.19.0

- Search finds files by name in the open folder and everything below it, and
  shows which folder each one is in.
- Columns sort by name, size or modified date. Folders stay on top.
- Files can be renamed or moved from the list or the details.
- Folders can be deleted with everything in them. This is permanent; folders
  with 10 or more files ask for the folder name first.
- On Storage's own page the address includes the open folder, so Back, Forward,
  reload and bookmarks work.
- Uploads continue while another dashboard page is open. **Cancel all** stops
  the rest, and the browser warns before the tab closes.
- Questions and errors appear in the panel instead of browser dialogs.

The dashboard uses `GET /browse?q=…&sort=name|size|modified_asc|desc` and
`DELETE /folders?path=/docs/`. The latter needs a signed-in user and has no
agent tool.

## Version 0.18.1

- Times in the dashboard use the viewer's timezone. They showed UTC before.
- Renaming a folder to the name of an existing one is refused instead of
  silently combining both. Agents can pass `merge=true` to combine them.
- Uploading an unchanged file again succeeds after its visibility or tags were
  changed, and keeps those changes. It fails only when the upload explicitly
  asks for other details.
- Thumbnails and `files_read` turn photos upright using their EXIF orientation.
- **Share** shows the link in a dialog, so it works without clipboard access.
- Checksums run in their own worker as soon as a file needs one. Unreadable
  files no longer hold up the ones behind them.
- Empty folders count as zero files. Updating a missing file answers 404 and
  invalid input 400.
- Deleting a file no longer scans the whole catalog, folder summaries read from
  an index, and listings, search and downloads use the read-only pool.
  `PATCH /folders` returns the number of moved files without listing them.
- Generated thumbnails are kept on local disk and removed with their file.

## Version 0.18.0

- **Choose folder** in the upload dialog, or dropping folders on the panel,
  uploads everything inside and keeps the subfolders. Choosing `Photos` while
  in `/Clients/` stores `Photos/2026/a.jpg` in `/Clients/Photos/2026/`. Empty
  folders and system files such as `.DS_Store` are left out.
- Files up to 25 MiB upload three at a time. Larger files upload alone.

## Version 0.17.0

URL imports publish start and completion or failure events on AppBus. Each request carries a correlation ID. Events omit URLs, file contents and credentials.

## Version 0.16.0

Storage declares the files view and the three existing file change events.
The authenticated app summary returns live logical file count and total bytes
for the selected project, excluding folder placeholders and deleted files.
The export uses the same project access as the operator browser. Agent tools
continue to enforce their per-folder grants separately.

## Version 0.15.2

- The dashboard's folder pages and thumbnail lookups read from the read-only
  database pool. A late page of a very large folder sorts the whole folder;
  on the single writer connection it held up every upload and file change
  while it ran.

## Version 0.15.1

- The dashboard can generate thumbnails for JPEGs up to 32 megapixels.
- Choose **Select files** to show checkboxes and select individual files or
  all files on the current page. Selection carries across pages in the same
  folder until you choose **Done selecting**. Move, change visibility, or
  delete the selection together. Deletion requires confirmation, and files whose
  operation could not be confirmed stay selected for retry.

## Version 0.15.0

- The dashboard upload dialog can be hidden while transfers continue. Filter
  by status, cancel queued or active files, and retry failed files during the
  panel session. Each upload keeps the folder selected when it was queued.
- The dashboard shows 25 entries per page by default, with 50 and 100 as
  options. Folders appear first and names sort numerically within each group.
  The authenticated `GET /browse` endpoint returns the page and exact totals.
- The file list lazily fetches small thumbnails on the authenticated
  `GET /files/:id/thumbnail` route. It supports JPEG, PNG, GIF and WebP within
  the image decoder limits. Small MP4, MOV and WebM files can display a still
  frame when FFmpeg is on the Storage sidecar's PATH.

## Version 0.14.0

Inventory consumers no longer need to re-list a project to notice changes.

- `GET /files/changes?after=<seq>&limit=` returns ordered `added`, `updated`
  and `deleted` entries (file id, revision). Database triggers write each
  entry in the same transaction as the file write, and hard deletes leave a
  tombstone. The response carries `next_after`, `head_seq` and
  `pruned_through`; entries are kept 30 days, and a cursor below
  `pruned_through` must rebuild from discovery.
- `GET /files?after_id=<id>&limit=&fields=discovery` pages live files by id
  instead of `OFFSET` over `updated_at`, so concurrent writes cannot shift
  rows between pages. Discovery rows carry id, name, folder, content type,
  size, SHA-256, revision and `updated_at` only (no URLs).

## Version 0.13.0: reading files into model context

`files_read({id})` returns images as native MCP image blocks and UTF-8 text or
DOCX body text as readable text. PDFs are rendered to images, so scanned pages,
figures, and form values are visible to vision-capable models. PDF reads default
to page 1; use `pages: "2-4"` or `pages: "1,3"` for up to four pages per call.
The result includes `total_pages` and the selected page numbers.

Text reads default to 12,000 Unicode characters. Use `max_chars` (up to 60,000)
and `offset`; follow `next_offset` when `truncated` is true. DOCX reads include
body paragraphs and table text, without embedded images, headers or footers.
PNG, JPEG, GIF (first frame) and WebP are normalized to JPEG on white and resized
to a maximum 1,600-pixel edge. Source images are limited to 20 million pixels.
Files are capped at 25 MiB and DOCX body XML at 8 MiB. PDF rendering uses bundled
PDFium WASM in one isolated child process, bounded raster dimensions and 256 MiB
WASM memory. A 45-second deadline kills and waits for the child safely; an
optional local Wazero compilation cache avoids recompiling each document.
Legacy DOC, XLSX, PPTX and arbitrary binary formats are unsupported.

The tool checks `files.read` on the source folder, reads the configured disk or
S3 backend directly, and does not create public URLs or change the stored file.
`files_get_content` retains its existing lossless base64 response for app callers.
Image interpretation requires a Core runtime that preserves native MCP media
through its proxy and omits empty Responses text blocks. SDK v0.106.0 supplies
the native-content transport used by this release.

The real-model regression preloads private fixtures whose contents are absent
from the prompt, and checks image quadrants, PDF page 2, DOCX and text:

```sh
apteva test --provider openai-codex --model gpt-6.1-sol --app-dir . scenarios/07-read-files.yaml
```

Use `GOWORK=off` to validate the published SDK pin. Codex credentials are supplied
through `OPENAI_CODEX_ACCESS_TOKEN` and optionally `OPENAI_CODEX_ACCOUNT_ID`, or
through the runner's existing authenticated server support.

## Version 0.12.9: reliable pending-upload quota release

Successful completion releases its quota reservation in the same transaction
as the saved file and completion receipt. Completion replay clears stale
reservations, and failed releases are logged and queued for durable repair.
Startup, periodic sweeps, and new upload admission reconcile completed
reservations while preserving saved files and genuine unfinished uploads.
Leftover completed scratch cannot recreate reservations after a restart, and
completion receipts remain available until cleanup is safe.

## Version 0.12.8: verified whole-file checksums

Direct multipart completions now enqueue a durable checksum job. Storage
streams each completed object through SHA-256, verifies the byte count and
object revision, and reports `pending`, `running`, `verified`, or `failed`
through `files_get`. Upgrade repair scans older files with missing checksums in
bounded batches, while `files_ensure_checksum` lets Catalog request an exact
file repair. The existing backend object key is persisted independently, so
repair keeps file IDs, URLs, and physical object locations unchanged.

## Version 0.12.7: progress, speed, and ETA on every browser upload

The upload strip now shows continuously updated transferred bytes, percentage,
smoothed transfer speed, and an approximate time remaining. The same UI is used
for relay and direct multipart uploads, and small single-request uploads now
report live progress instead of jumping from zero to complete.

Relay remains the default browser transport from 0.12.6, with four concurrent
multipart workers by default. Selecting direct transport changes only the
network path; progress, speed, ETA, retries, cancellation, and resumability
remain available.

## Version 0.12.6: relay-first browser uploads

Large browser uploads now default to the parallel streaming relay. Production
measurements showed the browser-to-Apteva route plus the datacenter-local S3 hop
substantially outperforming direct browser-to-object-storage PUTs. Relay keeps
the same provider multipart session, four concurrent workers by default,
resumability, cancellation, and live in-flight progress from 0.12.5.

Operators can select `direct` with `browser_upload_transport` when reducing
server bandwidth is more important or a controlled benchmark shows that their
browser-to-S3 route is faster. Missing and invalid values safely select relay,
so existing installations switch back to relay on upgrade without configuration
changes.

## Version 0.12.5: live multipart upload progress

Large browser uploads now report bytes from every active PUT instead of waiting
for complete 16 MiB parts. The progress bar aggregates all concurrent workers,
updates at a bounded cadence, and remains monotonic while failed parts retry or
switch from direct S3 transfer to the streaming relay. Upload concurrency,
cancellation, resumability, and backend verification are unchanged.

`scripts/benchmark-upload-paths.ts` compares direct and relayed multipart
throughput against a running Storage install. Both runs use provider multipart
sessions with the server-advertised part size and concurrency. It reports
per-part and aggregate throughput, verifies that all parts arrived, and aborts
each session so no completed object or file row remains.

Run it from `mcp/storage` with an API key that can write to the target project:

```sh
APTEVA_BASE_URL=https://agents.example.com \
APTEVA_API_KEY=... \
APTEVA_PROJECT_ID=... \
APTEVA_INSTALL_ID=16 \
BENCHMARK_MIB=256 \
bun run benchmark:upload-paths
```

`BENCHMARK_CONCURRENCY` defaults to 4. `BENCHMARK_ORDER` defaults to
`direct,relay`; use `relay,direct,relay,direct` for a longer interleaved run.
The benchmark temporarily transfers bytes and creates multipart sessions, so it
is not read-only while running even though cleanup is automatic.

## Version 0.12.4: Vultr Object Storage

Storage now accepts `vultr-object-storage` backend connections. It uses the
subscription S3 hostname and credentials for HTTPS path-style bucket access,
with `us-east-1` as the default signing region. Invalid hostnames and incomplete
credentials are rejected before connecting.

## Version 0.12.3: stable controls during live updates

File events refresh the listing in the background without disabling or dimming
Upload, New Folder, or pagination controls. Foreground navigation and actions
retain their loading state. Browser regression coverage verifies that repeated
file events update the listing without toggling button disabled states.

## Version 0.12.2: dashboard CSP registration

Storage now declares `platform.dashboard.connect` and uses the SDK's
`DashboardConnectAPI()` to reconcile the `storage-backend` registration. The
origin is derived from an actual presigned upload target, so bucket virtual
hosting and path-style endpoints are handled without guessing. Paths, object
keys, signing credentials, and query parameters never enter the registration.

Startup and backend restarts reconcile the origin; disk storage clears the same
key. Successful registration is cached for five minutes, failures for one minute,
and reconciliation is retried on new uploads and by the maintenance loop.
Unsupported SDK clients, unavailable registration endpoints, denied permission,
and registration errors retain streaming relay uploads. Existing installations need administrator
approval for the new permission. Registration changes require a full dashboard
reload; already open pages still have their previous CSP and can use the relay.
Bucket CORS, file authorization, and public sharing remain independent.

The SDK dependency is pinned to v0.79.0, which includes this API. Independently
built sidecars do not need a local workspace override. Upgrade Apteva separately before installing this Storage release: servers whose
SDK does not recognize `platform.dashboard.connect` reject the manifest during
installation. Once the server recognizes the permission, an unavailable or
denied registration API retains relay uploads. Full direct-upload support also
requires the server's dashboard CSP implementation and a page reload.

## Version 0.12.1: automatic bucket CORS and streaming fallback

Large browser uploads start after the limits check, without a whole-file read
or SHA-256 preparation phase. With S3 connected, `POST /uploads` with
`direct: true` returns `mode: s3_multipart`. `GET /uploads/{id}/parts/{n}`
returns a short-lived, size-constrained signed UploadPart URL. The browser sends
parts directly to the bucket (16 MiB and four workers by default, configurable
with `s3_part_size_mb` and `s3_upload_concurrency`). Completion lists and verifies
part sizes and ETags with the provider, completes the object there, checks its
size, and publishes metadata. No video download, staging, or second upload is
needed. Cancellation and expiry abort the provider multipart session.

Storage checks the bucket's upload CORS policy and automatically adds a rule
for the dashboard origin from the platform's configured public URL. It preserves
existing bucket rules; it never trusts arbitrary request origins. This requires
`GetBucketCORS` and `PutBucketCORS` permissions unless the existing policy already
allows uploads. Setup is bounded to five seconds and cached (ten minutes on
success, one minute on failure).

If CORS cannot be configured or verified, init returns `mode: s3_relay`.
The browser sends parallel parts to `PUT /uploads/{id}/parts/{n}` on Apteva;
Storage streams each part directly into the same S3 multipart session without
temporary files or a whole-file hash pass. A direct transfer failure also
switches to this route when the server advertises `relay_supported: true`.
Completed parts remain valid, retries remain bounded, and completion and
cancellation use the same events and project scope. Relay traffic uses Apteva's
bandwidth, so direct transfer remains preferred when CORS works.

Signing and completion credentials stay on the server. The browser does not
need ETag response headers because completion reads authoritative ETags from S3.
A completed multipart upload ID cannot overwrite the published object.

Direct multipart files have an empty `sha256` field; whole-file digest deduplication
is skipped for these files. S3 part ETags and sizes validate the submitted
multipart assembly. Callers requiring whole-file SHA verification can continue
using the existing proxy upload protocol with a supplied SHA. Disk uploads
continue to use parallel app chunks and compute their digest at completion.

Version 0.11.3 fixes large uploads being refused by a smaller default pending
allowance. The automatic allowance is at least the configured maximum file size
(minimum 1 GiB); explicit pending limits remain respected. The panel checks hard
limits before reading a large file and shows preparation and completion stages.
It also adds Scaleway Object Storage as a selectable backend integration.

Version 0.11.2 fixes the panel/card `jsxDEV` module-load crash. The build explicitly
uses production JSX and checks the generated modules against the host import
contract. Browser tests load the release `.mjs` files rather than rebuilding TSX.

Version 0.11.1 returns HTTP 403 Forbidden when URL imports target blocked internal
addresses, including after redirects. The import policy and error text are
unchanged; genuine upstream failures retain their existing status handling.

## Upgrade from 0.10.26

Migration 006 adds persistent share keys and generations, completed-upload
receipts, backend identity, pending-upload reservations, and durable blob
cleanup. Back up the install database and object store before upgrading.

Behavior changes:

- Public routes accept public files or a valid share signature. A user identity
  alone does not authorize private content on those routes.
- `files_get_url` defaults to revocable Storage delivery on both backends.
  Canonical S3 URLs stream through Storage. Explicit `delivery=direct` remains
  available, and cannot be revoked before expiry. TTLs are capped at seven days.
- Existing token-derived share signatures expire on upgrade. New shares use a
  persistent install key; restarting or rotating an app token preserves them.
  Setting private or signed visibility revokes older Storage signatures.
- Public disk responses require revalidation. The current CDN app is a routing
  proxy with no object cache or purge API. Already downloaded/browser-cached
  copies and previously issued direct S3 URLs cannot be recalled.
- Direct PUTs target temporary objects. Finalization streams and verifies the
  actual size and SHA-256, then publishes a new immutable key. This adds one
  backend read and write. The client cannot overwrite the published key by
  reusing its original PUT URL.
- Upload deduplication requires the same project, digest, folder, and filename.
  Conflicting visibility, MIME type, or tags produce an explicit conflict.
  Update metadata separately; identical bytes at another destination create a
  distinct row and object.
- Traversal segments and invalid visibility are rejected. Folders use literal,
  case-sensitive matching. Names are limited to 200 UTF-8 bytes.
- Inline base64 uploads are capped at 25 MiB. Multipart and URL imports stream
  under `max_upload_size_mb` (default 100 MiB, maximum 10 GiB).

## Uploads, cleanup, and quotas

`POST /uploads`, `PUT /uploads/{id}/parts/{n}`, `GET /uploads/{id}`, and
`POST /uploads/{id}/complete` implement resumable uploads. MCP equivalents use
1 MiB chunks. HTTP and MCP parts share one atomic declared-byte allowance;
different parts transfer concurrently, while completion freezes the session.
Completion receipts remain for seven days, so retrying a completed request
returns the original file. Replacing committed parts is refused.

The browser retains session metadata in memory for the same immutable File
object; retries can reuse provider-confirmed parts. A new selection or reload
starts a fresh session rather than trusting name/size/timestamp as a content
identity. The panel aborts failed attempts when releasing the File; Cancel also
aborts the session. Interrupted pages are reclaimed by the idle sweeper.

The install defaults to 64 pending sessions and an automatic combined declared
size allowance of max(1024 MiB, configured file limit)
(`max_upload_sessions`, `max_pending_upload_mb=auto`). Legacy single-PUT direct uploads retain
reservations until their PUT URL expires. Aborting a session releases its
reservation. Four full-file transfers run concurrently per process.

Hard deletion removes the catalog row and queues durable object cleanup.
`hard=true` means bytes were removed; `hard=false` can mean deletion is queued.
Soft deletion retains both metadata and bytes until an explicit hard purge.
Tombstone purges still enforce the file's folder permissions. Failed inserts
compensate object writes, and the sweeper retries remaining cleanup. It stops
when the sidecar unmounts.

## Backend selection and migration

Supported backend bindings are `aws-s3`, `cloudflare-r2`, `backblaze-b2`,
`hetzner-object-storage`, `scaleway-object-storage`, and `vultr-object-storage`.

For Vultr, bind **Vultr Object Storage** using the subscription's `s3_hostname`,
`access_key_id`, and `secret_access_key`, then set `s3_bucket`. The hostname must
contain only the assigned host (for example `ewr1.vultrobjects.com`). Storage uses
HTTPS, path-style bucket URLs, and SigV4 with `us-east-1` as the default signing
region. The general `vultr` management API token is not an S3 credential.

For Scaleway, connect the **Scaleway Object Storage** integration with
`access_key_id`, `secret_access_key`, and the bucket's `region`. Bind that
connection to Storage's `backend` role and set `s3_bucket` in Storage settings.
Storage uses HTTPS at `s3.<region>.scw.cloud` with regional AWS SigV4 signing;
it does not require a custom endpoint. This follows the
[Scaleway S3 configuration](https://www.scaleway.com/en/docs/object-storage/api-cli/object-storage-aws-cli/).
Use the Object Storage integration, not the general `scaleway` integration.
Setting `S3_*` environment variables alone does not select a backend.

Mount requires successful platform identity discovery. Missing or unavailable
binding data cannot silently select disk. The first mount pins the backend
identity; later endpoint/bucket/backend changes refuse to mount. Credentials
refresh every five minutes while preserving the original object location.

To migrate stores without changing file IDs or metadata:

1. Stop the install and retain its database backup. Finish/abort all upload
   sessions and drain the old backend's cleanup queue before migration.
2. Copy every retained object, including soft-deleted files, to the destination,
   preserving keys. Keep the old store intact until verification succeeds.
3. Configure the destination binding/bucket, then start the sidecar once with
   `STORAGE_VERIFY_BACKEND_MIGRATION=1`. This verifies the size and SHA-256 of
   every database-referenced destination object before updating the backend pin.
   Missing/mismatched bytes leave the old identity unchanged and mount fails.
4. Remove the flag for subsequent starts. Keep the old backup until the new
   store has been checked operationally.

Run only one sidecar against an install's database during migration.

## Query and URL contracts

HTTP `/files` combines `folder`, `recursive`, `q`, `content_type`, `sha256`,
`tag`, `source`, `limit`, and `offset`. MCP `files_list` and `files_search`
also accept offsets and return `has_more` and `next_offset`. Ordering includes
an ID tie-breaker. Permission filtering happens before pagination. Offset
pagination is stable for an unchanged catalog; restart a traversal after
concurrent mutations when a complete inventory is required.

URLs include project and install scope. Preserve the whole returned URL.
Public imports allow HTTP(S), validate DNS at connection time and on redirects,
and block private/link-local/loopback destinations by default. Administrators
may allow specific internal hostnames with `import_internal_hosts`.

## Build and validation

```sh
bun install --frozen-lockfile
bun run typecheck
bun run build
bun run test                          # Chrome, isolated browser fixtures
GOWORK=off go test -short ./...        # Tier 1
GOWORK=off go test -race ./...
GOWORK=off go test -tags integration ./... # Tier 2, real sidecar
apteva test --tier all ./scenarios/   # All tiers, including real LLM scenarios
```

To run the same browser checks using a running dashboard's actual React and
UI-kit vendor modules, use `STORAGE_TEST_HOST_URL=http://127.0.0.1:5280 bun run test`.
The fixture still intercepts API requests and uses disposable browser state.

Live S3 profile (disposable local MinIO; no production bucket):

```sh
docker run --rm -d --name storage-test-minio -p 127.0.0.1:19000:9000 \
  -e MINIO_ROOT_USER=storage-test -e MINIO_ROOT_PASSWORD=storage-test-password \
  minio/minio:RELEASE.2025-09-07T16-13-09Z server /data
GOWORK=off STORAGE_TEST_S3_ENDPOINT=127.0.0.1:19000 \
  go test -tags integration ./...
docker stop storage-test-minio
```

The profile verifies actual signed PUTs, checksum validation, immutable
publication, completion retries, ranged reads, revocation, and deletion.
Provider-specific connection/endpoint behavior also has unit fixtures. MinIO
coverage does not certify live AWS, R2, B2, Hetzner, or Scaleway accounts.

### Local multipart browser validation

Go unit tests include the CORS API, streaming relay, ownership, cancellation,
and completion events. To also exercise actual 2 GiB Chrome transfers through
the Go handlers and a temporary local S3 server, run in two terminals:

```sh
STORAGE_BROWSER_TEST_SERVER=1 go test -run '^TestBrowserMultipartServer$' -timeout 10m -v
STORAGE_TEST_BACKEND=http://127.0.0.1:19182 bun run test
```

The browser suite covers automatic CORS setup, missing CORS permissions,
browser-only CORS failures, unapproved CSP registration, and an older open
dashboard CSP. The fixture uses HTTPS with a test certificate and derives its
connect-src policy from the registered origins; certificate bypass is confined
to browser tests when STORAGE_TEST_BACKEND is set. Stop the fixture with
`curl -X POST http://127.0.0.1:19182/__stop`. It uses loopback endpoints, dummy
credentials, sparse temporary video files, and temporary Storage data only.
