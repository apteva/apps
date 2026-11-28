# Composer v0.13.1

- No black player while scrubbing. When the playhead moves to another moment
  of a video, or into a clip whose video has not loaded yet, the preview shows
  the captured thumbnail frame nearest that moment until the video has the
  real frame, then swaps to it. Before, the player was empty (black) while
  the video loaded or seeked.
- Nearby clips are warm. Up to three video clips within 30 s of the playhead
  stay loaded, hidden and already seeked to where they will start, so
  crossing into the next clip does not begin with a load.
- The first thumbnail frame is taken through a seek just after the start;
  drawing straight after load could give an empty picture.
- With no thumbnail yet and no frame yet, the preview says "Loading video...".

The stand-in frame is small (90 px high), so it looks soft for the moment it
is shown. Files from another site have no thumbnails and behave as before.

Validation: panel build and UI tests; with a real generated video, a seek to
6 s shows the stand-in during the seek and the video after it.

---

# Composer v0.13.0

- Timeline clips show their content. A video clip carries a filmstrip: frames
  of that video laid along the clip, each tile showing the moment of the
  source that sits under it (trim start and playback speed included). An
  image clip repeats its image. The clip label and status sit on a dark band
  over the thumbnails.
- A video is sampled once per page into 17 small frames that every clip and
  zoom level reuses. Files served from another site cannot be read back from
  a canvas; those clips keep the plain look, as do clips without a file yet.
- New file `ui/timeline-filmstrip.tsx`.

Not included: waveforms on audio clips.

Validation: unit test for the frame choice; panel build and UI tests; a real
generated 10 s video shows three different frames across a 240 px clip.

---

# Composer v0.12.3

- Generated media is kept. When a generation finishes for a clip, an audio
  clip or the soundtrack of a composition that is already saved, the editor
  saves the composition with the result. Before, the result lived only in the
  unsaved editor state: reloading the page brought the clip back as a draft
  with "Not generated yet". A composition that was never saved is not created
  automatically.
- A preview that cannot load its file shows a message and a link to the file
  instead of a silent black frame. Preview videos are loaded with
  `preload="auto"`.
- Save & render stops with a message when an AI clip, audio clip or soundtrack
  has no prompt and no file, instead of saving and queueing a render that
  fails with "AI prompt required".

Validation: panel build, UI tests, and a walk against a mocked API with a copy
of a real composition and a real generated file: the save request after
generation carries the stored file and the ready state.

---

# Composer v0.12.2

- Media plays in the editor when the server's public address is a tunnel.
  Storage links are signed against the public address; a tunnel such as zrok
  answers browser requests with an HTML warning page instead of the file, so a
  generated clip showed as a black preview although the file was fine. The
  editor now loads platform file links (`/api/apps/...`) from the address the
  dashboard itself is on. This covers clip and soundtrack previews, reference
  image thumbnails and the latest-render preview. Links to other hosts are
  unchanged, and so are the links Composer hands to renderers and agents.

Validation: unit test for the link rewrite; panel build and UI tests; a real
generated file from a local server whose public address is a zrok tunnel
loads and decodes in the editor preview (1344x768, first frame read back).

---

# Composer v0.12.1

- A clip waiting on a queued Media Studio job updates by itself. While any
  visual clip, audio clip or the soundtrack is in the generating state, the
  editor asks Composer every 5 seconds; Composer resumes the job by id and
  returns the stored file when it is done, and the clip becomes ready. In
  0.12.0 the editor never checked again and also disabled Generate in that
  state, so the clip stayed on "Generating" until the page was reloaded even
  though the job had finished.

Validation: panel bundle build and import check, UI regression tests, and a
walk through the queued, still-running and finished responses against a
mocked API using a copy of a real composition.

---

# Composer v0.12.0

The editor is simpler. Nothing changes in the saved composition format, the
tools or rendering, and the renderer worker stays at 0.11.3.

- One place to edit. The right-hand inspector shows the composition's
  settings when nothing is selected and the selected clip otherwise. The clip
  dialog is gone, and so are the inspector's second copies of the text and
  audio clip editors. Double-clicking a clip, or adding one, opens it in the
  inspector. The soundtrack is selected and edited the same way.
- An AI clip is a prompt and a Generate button. Only the fields that apply to
  the kind are shown: voice for speech and avatars, presenter for avatars.
  Reference images are picked from Storage and shown as thumbnails; ids and
  URLs can still be typed under AI options. Model, aspect and size default to
  automatic under AI options.
- One length. For an AI video the Length field sets both the clip and the
  requested generation length until the clip is generated; a new AI video clip
  is 5 s on the timeline to match the 5 s it requests. Duration mode and the
  timing rules are under Advanced timing.
- Layout, trim/crop/motion, transitions, caption, text lettering and fitting,
  audio trim and processing are collapsed sections.
- One Add menu on the timeline replaces the toolbar buttons, the inspector's
  add buttons and the dialog's generate buttons. Voice-over and Sound effect
  now create that kind directly.
- Connections (Storage, Media Studio, renderer) and where renders run moved
  from the header into a settings menu, which shows a dot when something
  needs attention.
- The panel source is split: `editor-inspector.tsx`, `editor-menus.tsx` and
  `editor-advanced.tsx` next to `ComposerPanel.tsx`.

Validation: panel bundle build and import check, the UI regression tests, the
Composer Go suite, and a walk through adding AI video, voice-over, reference
images and the menus against a mocked API with the dashboard theme. Generation
against Media Studio was not exercised in that walk.

---

# Composer v0.11.3

- Browser captures no longer depend on host fonts. The renderer worker
  (`composer-renderer` 0.11.3) bundles Inter (SIL OFL 1.1) and Go Mono (BSD)
  and gives Chrome its own fontconfig: generic, system and common named
  families (`sans-serif`, `-apple-system`, `Helvetica`, `Arial`, `monospace`,
  `Menlo`, `Courier New`, ...) resolve to the bundled fonts, with host font
  directories as a fallback for other glyphs. On a minimal Debian host without
  fonts, 0.11.2 completed browser renders and web-canvas-1 procedures with
  blank text. If the bundled fonts cannot be installed, browser jobs now fail
  explicitly instead of rendering. FFmpeg-only jobs keep the host environment.
- Browser readiness is visible right after deploy. Mount starts provisioning
  Chrome headless shell and Node.js in the background, as it does for FFmpeg,
  and `capabilities` reports `browser_status`: `ready`, `provisioning`,
  `missing_libraries`, `fonts` (`bundled`, `system` or `unavailable`) and the
  last error. Jobs wait for that attempt; a failed attempt is retried by the
  next browser job, so installing missing libraries needs no redeploy. The
  `browser` key is kept for 0.11.2 parents.

Validation: renderer worker tests (including under `-race`) and the full
Composer Go suite; the generated fontconfig resolves the aliased families to
the bundled faces with fontconfig's `fc-match`.

---

# Composer v0.11.2

- The renderer worker (`composer-renderer` 0.11.2) no longer provisions
  FFmpeg inside its startup budget. Unpacking the pinned release takes about
  100 s on a one-vCPU host, so 0.11.1 workers on small Instances hosts failed
  to mount and Server rolled the deployment back ("runtime readiness deadline
  exceeded"). Mount now starts provisioning in the background. Jobs wait for
  it, bounded by their own deadline, and a failed attempt is retried by the
  next job. `capabilities` reports `ffmpeg_status`.

Validation: renderer worker tests (including under `-race`) and the full Composer Go
suite. The renderer component was deployed to a one-vCPU DigitalOcean host
through the Instances native backend, where it activated in 18 s and rendered a
V1 composition end to end once FFmpeg was ready.

---

# Composer v0.11.1

Fixes found by deploying the 0.11.0 renderer on a real server:

- The renderer worker (`composer-renderer` 0.11.1) reports lifecycle `load`
  as a number. 0.11.0 sent an object, so Server never confirmed admission and
  every renderer deployment rolled back after its startup timeout.
- `/renderer-io/` is declared `no_auth` in the manifest. Server only lets
  anonymous requests reach routes the manifest marks that way, so 0.11.0
  workers got `401` on every upload. The relay still verifies the job grant.
- `composition_render(executor)` and output render plans now steer browser V2
  renders and `web-canvas-1` procedures too, not only V1 FFmpeg renders:
  `local` keeps them in the sidecar even when `execution_mode=component`.

Validation: full Composer Go suite and `go vet`, renderer worker tests, and a
local deployment of the renderer component rendering V1, browser V2 (output
identical to the local render) and a web-canvas procedure end to end.

---

# Composer v0.11.0

Remote rendering moves from the Instances SSH path to Composer's private
`renderer` owned component (`apteva.composer-renderer/v1`), deployed and placed
by Server: on the Composer host or on any execution backend, such as an
Instances host. Set `execution_mode=component` and V1 FFmpeg renders, browser
V2 renders, and `web-canvas-1` procedures run on the renderer, which:

- provisions pinned, checksum-verified FFmpeg, Chrome headless shell, and
  Node.js builds;
- reports progress, journals receipts, and confirms cancellation and drain;
- uploads results through a job-scoped Storage relay, so Composer's platform
  token never leaves the sidecar.

Native V2 renders and script procedures stay local. Composer no longer depends
on the Instances app; `render_host_id` and the panel host picker are removed.
Installs that had `render_host_id` set keep offloading and fail explicitly
until the renderer is deployed (`POST /api/apps/installs/<id>/components/renderer`).
Migration 007 adds the renderer job tables and fails any render still running
on an Instances host instead of replaying it.

app-sdk moves from v0.77.1 to v0.113.0. Validation: full Composer Go suite and
`go vet`, renderer worker tests, panel tests, and end-to-end tests that execute
V1 FFmpeg, browser V2, and web-canvas plans through the relay into a fake
Storage.

---

# Composer v0.10.0

`web-canvas-1` procedures now run. The entrypoint is an HTML page that draws a
frame for any time `t`: define `setTime(t)` (or call `composer.onTime(fn)`),
optionally expose a `composerReady` promise, and read
`window.composer.{parameters, canvas, timeline, assets, files}`. Local
`<script src>` and stylesheet links are inlined into one document, which the
renderer captures frame by frame with the existing headless-Chrome pipeline
(target `clip` → mp4, `still` → png). The JSON tab previews the same document
in a sandboxed iframe with play/scrub and a parameters editor that writes back
into the clip binding, so retiming a scene no longer needs a render.

No migration. Existing Python, Bun, and Go procedures are unchanged.
Validation: full Composer Go suite, `go vet`, panel unit tests, and a real
Chrome capture test for the new runtime.

---

# Composer v0.9.3

`procedure_create` and `procedure_get` now return example assets with the
procedure revision's actual target instead of hardcoding `clip`. Examples for
`composition`, `audio`, and `still` can be copied into bindings without a target
mismatch. Fetching an older revision continues to use that revision's target
even when a newer revision changes it.

No migration or media regeneration is required. Validation: full Composer Go
suite, build, and `go vet`; regressions create each supported target, copy the
returned examples into composition validation, and check pinned/latest revision
lookups after changing the target.

---

# Composer v0.9.2

V1 clip text and timed text tracks now render straight apostrophes without
breaking the FFmpeg filter graph, and actual line breaks remain new lines
instead of printing literal `n` characters. Text escaping handles both the
filtergraph and drawtext option parsers. Disabling text expansion also preserves
literal percent expressions and backslashes.

The fixes apply to local rendering and remote rendering through Instances.
Existing compositions and generated assets remain reusable; no configuration
change, migration, or media regeneration is required.

Validation: the full Composer Go suite, build, and `go vet` pass. Pixel-level
regressions compare inline text with FFmpeg text-file rendering across both
text paths and local/remote commands, including apostrophes, filter delimiters,
LF/CRLF line breaks, blank lines, literal backslash-n, Unicode, and percent text.

---

# Composer v0.9.1

Remote rendering now explicitly invokes Bash when sending generated scripts to
Instances. Previously, Instances executed the Bash script through `sh`, causing
upload arrays or `pipefail` to fail before rendering could complete. The script
is quoted as one argument so literal values survive the outer shell and failed
pipelines retain their exit status.

Remote render hosts require Bash. No configuration or database migration is
needed. The full Composer Go suite, build, and `go vet` pass. A transport regression
executes the generated render/upload script through a POSIX shell and covers
literal quotes, substitutions, multiline values, and pipeline failures.

---

# Composer v0.9.0

Composer now supports procedural clips as an additive source alongside image,
video, audio, text, and AI-generated clips. A procedure is project-scoped,
revisioned source code with named asset inputs and parameters. Composer runs the
trusted local procedure, validates and stores its result, then passes the
materialized `storage:N` asset through the existing timeline renderer.

- Add immutable procedure resources, revisions, materialization history, MCP
  tools, HTTP endpoints, composition bindings, and database migration 006.
- Run Python, Bun/TypeScript, and Go through one language-neutral
  `job.json`/`result.json` contract. Web Canvas remains reserved but is not yet
  locally executable.
- Materialize Storage, Media Studio, and new AI inputs before execution. Reuse
  generated AI assets and cached procedure artifacts across retries and saved
  output variants.
- Apply runtime timeouts, process-tree cancellation, bounded/redacted logs,
  minimal non-secret environment variables, source/input/output size limits,
  path and symlink checks, and FFprobe media/duration validation.
- Preserve existing V1/V2 render behavior. Procedural documents open in the
  JSON editor so bindings remain intact, while render cards expose a dedicated
  procedural-materialization phase.

## Compatibility

Migration 006 only adds procedure tables; existing compositions, renders, and
Storage artifacts are unchanged. Trusted local execution is enabled by default
and can be disabled with `procedural_execution_enabled`. Runtime paths, timeout,
and maximum artifact size are installation settings. This release does not add
Containers, Compute, or another app dependency.

## Validation

The full Composer Go suite and `go vet` pass. New tests cover immutable revision
conflicts, reference validation, cache invalidation/reuse, traversal and output
safety, local Python/Bun/Go execution, process timeout, and artifact probing.
Composer panel bundles and host-import verification also pass.

---

# Composer v0.8.0

One composition now manages Song, Image video, and Full clip exports. Each output keeps independent settings, excerpts, attempts, history, and its last successful preview. Shared audio and completed shots are reused across exports; only dependencies needed by the selected output are generated.

- Add revision-checked HTTP and MCP output APIs, idempotent attempts, durable asset claims, asynchronous generation polling, and explicit artifact adoption.
- Preserve the selected master while exporting shorter excerpts. Track stale outputs when shared inputs change, and distinguish recorded shared/visual costs from unknown estimates.
- Add the Outputs panel and expose the same controls in Persona Studio without duplicating composition records.
- Preserve legacy rendering, project isolation, cancellation, and native/browser scene rendering behavior.

## Compatibility

Migration 005 adds output records and shared asset jobs without deleting compositions, renders, or Storage files. Existing previews remain available; adopting historical artifacts is explicit. Requires Media Studio v0.10.62 and app-sdk v0.77.1. Persona Studio v0.2.0 integrates these outputs.

## Validation

Go suites and Composer race tests cover dependency filtering, shared-generation concurrency, retries, failure isolation, project access, revisions, migration, excerpts, and cancellation. Panel builds, import checks, and Bun editor regressions validate the UI integration. Tests use fake providers and local media; no paid generation or production data migration is performed.

---

# Composer v0.7.5

This release fixes correctness, isolation, reliability, and editor defects found in the published v0.7.4 release.

- Scope composition CRUD, rendering, status, and cached media to the caller’s project. Validate output parameters before remote execution and authenticate remote chunk uploads.
- Keep render snapshots separate from saved compositions. Add revision checks to saves and render submissions. Save & render now persists the current draft before queueing it, and failed saves stop submission.
- Resume asynchronous AI generation by polling its saved job ID, including refresh requests and soundtrack jobs. Bound queue/generation lifetime to two hours.
- Require Storage or local-cache persistence before completion. Retain encoded output on persistence failure. Upload large files in bounded 1 MiB chunks and serve cached media with HTTP Range support.
- Cancel active render jobs, propagate shutdown to the worker, and bound QA and image-fetch operations. Prevent later progress or failure updates from reviving cancelled jobs.
- Prepare silence for remote video inputs without audio. Preserve explicit zero volume through JSON, preview, V1, and V2 rendering.
- Correct source offsets and camera metadata when splitting clips; keep generated IDs unique across tracks. Preserve loaded examples and drafts during background status refreshes. Open V2 documents in JSON, track unsaved edits, and use one mobile drawer at a time.
- Loop media correctly in preview, retain base-video audio by default, scale text to the preview canvas, and preview text entrance effects.
- Hold final V2 keyframe values, retain HTTP image URLs, resolve inline browser images, and wait for images/fonts before capturing frames. Route components to the browser renderer and reject unsupported combinations instead of omitting them.
- Allocate native drawing buffers to element bounds. The 32×32-shape benchmark at 1080p fell from approximately 8.3 MB to 4.2 KB per draw on an Apple M1 Pro.

## Compatibility

Requires app-sdk v0.77.0 and Storage v0.10.13 or newer for chunked uploads. Migration 004 adds a composition revision counter. Existing V1 and supported V2 compositions remain supported. V2 mixed scene/visual-track content, browser video, and unsupported layered FFmpeg V2 content now return explicit validation errors; use V1 for layered video. Components use the browser renderer and require Chrome/Chromium plus the configured JavaScript runtime.

## Validation and remaining limits

Validated with Go tests and race detection, go vet, TypeScript checking, Bun editor regressions, panel import checks, local FFmpeg fixtures, a delayed-image Chrome render, and desktop/mobile browser interactions. Transport tests use local fixtures and stubs; no paid generation or production render was submitted.

Native/browser scene rendering still stages JPEG frames before final encoding; raw-frame streaming and broader editor modularization remain future work. Failed-persistence output is retained for manual recovery; there is no retry-upload button in this release.
