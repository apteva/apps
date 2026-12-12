# Tasks changelog

## 3.8.0 — 2026-12-12

Publish project task counts through the overview export and map task creation and state changes to activity on AppBus.

## 3.5.3 — 2026-09-10

- Subscribe directly to the project app bus in the Tasks page, widgets, task details, and chat cards; accept every task event and filter by project and install.
- Refresh after bus reconnects and coalesce event bursts without clearing visible rows or losing loaded inventory pages.
- Remove the static Live badge. Task cards and scheduled occurrences open execution details with automatically updated activity, progress, lifecycle reasons, and execution records.
- Preserve earlier loaded activity and in-progress edits while background updates arrive.
- Add app-owned UI regression coverage for bus updates, scope isolation, reconnects, pagination, execution drawers, chat cards, and standalone event subscriptions.

## 3.5.2 — 2026-09-10

- Open All tasks by default, with active work and scheduled tasks ahead of
  completed and canceled history. Apply priority ordering across pagination.
- Place status badges on the left, show the next run time clearly, and improve
  row summaries across the panel and widgets.
- Replace the native date/time popup with an Apteva-themed calendar and time
  inputs. Preserve local-time and daylight-saving validation.
- Clarify task selection: bare waiting and agent cadence use Core pace; a
  concrete future action or explicit reminder still uses a scheduled task.
- Add three Tier 3 Codex scenarios covering direct main-thread wait/idle events
  and future work, each repeated three times. See TESTING.md for runner support
  and the launcher that reads fresh local-server credentials at runtime.
- Update app-sdk to v0.77.1.

All v3.5.1 scheduling, delivery, recovery, migration, and lifecycle changes are
retained. This release adds no Tasks database migrations or data cleanup.

## 3.5.1 — 2026-09-05

Tasks now persists notifications with the task mutation and retries delivery
after failures or restarts. Stable delivery IDs prevent duplicate execution;
terminal changes suppress obsolete queued notifications. Network delivery runs
outside the scheduler lock with bounded concurrency.

- Fix schedule cancellation, stale scheduler snapshots, future one-time resume,
  interval phase preservation, and manual runs of paused schedules.
- Keep active work from being failed solely because progress is old. Preserve
  lifecycle ordering and prevent overlapping recovery attempts.
- Enforce terminal immutability and completion/failure evidence across HTTP and
  MCP mutations. Correct assignment and terminalization transitions.
- Filter operational work before limits, prioritize failures, and paginate task,
  event, and run lists. Add indexed overlap lookup and compact list payloads.
- Guard UI requests against stale responses, coalesce refreshes, surface errors,
  and improve dialog keyboard handling and focused task actions.
- Validate local one-time schedule dates and reject ambiguous DST inputs.
- Preserve legacy upgrade records, normalize stored timestamps without changing
  occurrence identity, and recover stranded delivery work at startup.
- Expose delivery and scheduler health through `/delivery-health`.

Validation: Go unit, integration, and race checks; Go vet; strict TypeScript;
17 UI tests; four rebuilt panels; and 19 live LLM scenario definitions passing
across validation runs, including all three repetitions of each stress scenario.
The scenario runner must recognize successful Core `done(message)` as well as
`send(message)` responses; see `TESTING.md`.

Upgrade notes: migrations apply automatically. Records already erased by an
older migration require an existing backup. Audit and deduplication history is
retained; reads are bounded, with no automatic destructive purge. No comparative
load benchmark or LLM-token savings measurement was performed.
