# Workflows

Deterministic, auditable pipelines. A workflow is a YAML/JSON graph of
typed steps (`http`, `function`, `app`, `integration`, `emit`, `branch`)
triggered manually, over HTTP (`/wf/<name>`), or by another app's event
stream. Every run records a per-step trace you can inspect and replay.
See [`examples/`](examples/) for ready-to-deploy definitions.

## Live Team automation overview (0.7.0)

Live Team reads `GET /exports/overview` through the authenticated app proxy.
The `apteva.summary/v1` response includes the full count of enabled workflows
in the selected project, including workflows that have never run. This requires
an SDK and Server that support `activity_view: automation`.

The overview lists live workflows first. Each row shows the newest active
run and its saved version, including during cancellation. For idle workflows
it prefers the active production stage, then the first active stage by name,
then the latest version. The response fits within 1 MiB, with up to 200 rows
and 200 steps per row. Long workflows keep the current step in view.

Steps expose IDs, kinds, app slugs and integration connection IDs for icons.
The overview and projected activity omit source, credentials, arguments,
outputs and raw errors. AppBus publishes `workflow.run.started` once per run,
`workflow.step.started` for each attempt, `workflow.step.completed` for the
final outcome of each visited step and `workflow.run.finished` after the run
stops. Live Team uses the actual step events to follow branches and retries.

## Home widgets (0.6.0)

Add **Workflow overview** and **Workflow runs** from the Home widget picker.
Both support half and full width on a project Home and on All projects.
Each All projects widget has its own project selector.

**Workflow overview** shows the current active workflow count and 24 hours
of executions grouped by start time. Success rate is completed runs divided
by completed plus failed runs. It stays blank (—) until one finishes.
The chart includes cancellations and groups pending and cancelling runs
with running ones.

**Workflow runs** pins up to 10 active runs above the next scheduled calls
and eight recent results. Select **Watch live** or a run row for its steps,
attempts, durations and errors. The arrow opens the workflow editor.
The preview uses the run's saved version and stops at unresolved branches
or error handlers. Detail follows the latest 100 attempts. Home omits
execution inputs, outputs, source and stage variables. Keep sensitive data
out of step error messages.

**Up next** lists up to ten pending Jobs schedules targeting the
`workflows_run` tool in `workflows`. Each row uses the job name, the
scheduler's next dispatch in local time, and a retry label when applicable.
Name the job after the workflow for easy identification. Jobs hides tool
inputs and HTTP destinations, so generic HTTP schedules cannot be matched.
Paused jobs are omitted. Missing Jobs access or an incomplete scan is
reported independently. Scans are limited to 2,000 pending jobs and the 64 soonest target lookups per
project, with a five-second deadline across projects.

While visible, Home refreshes the overview and schedules every 30 seconds,
the feed every five seconds and a watched run every two seconds until it
finishes. Workflow events also refresh the activity views where available.

## Execution and editing safeguards (0.5.3)

- A run has a 15-minute deadline and at most 1,024 step visits. Each visit
  allows up to 10 retries. A supplied `else` or `on_error` must select exactly
  one of `goto`, `end` or `fail`. Direct self-jumps are invalid. Longer cycles
  stop at the visit limit or deadline.
- Cancellation stops retries and requests cancellation of in-flight calls.
  Check `workflows_run_status` for the terminal state. An external operation
  may already have taken effect. Deleting a workflow with a pending, running
  or cancelling run returns a conflict. Wait for the run to finish first.
- The runner stops on a failed trace write. HTTP triggers reject inputs over
  1 MiB. HTTP steps report incomplete responses and bodies over 256 KiB as
  errors. A local response read failure after a successful HTTP status does
  not retry the request.
- Repository workflows execute their frozen source. Update the workflow
  with its repository path to adopt changes. Older definitions without a
  snapshot require a matching source hash.
- Replay requires the original version and complete recorded input.
  Partial replay restores prior outputs only for a complete, unambiguous
  sequence of successful steps. At the legacy storage limits of 16 KiB
  for input and 64 KiB for step output, completeness cannot be verified.
  If replay is refused, review the trace before supplying fresh input.
  Repeating a run can repeat external actions.
- The editor keeps local drafts during refresh and warns before discard.
  Compare a conflicting revision before choosing which source to keep.
  For programmatic edits, pass `expected_version` to `workflows_update` or
  `PATCH /workflows/<id>`. Stale HTTP saves return 409.

### Verification

Run the following from the apps repository with Go, Bun and Chrome installed.
The browser test serves the built panel against simulated project responses.

```sh
(cd mcp/workflows && GOWORK=off go test -race -cover ./... && GOWORK=off go vet ./...)
bun install --frozen-lockfile
bun run scripts/build-panels.ts --app workflows
bun run mcp/workflows/tests/panel.browser.ts
```

## Stages (0.5.0)

Keep **one** workflow per job and release it through named stages
instead of creating a new workflow per release.

- **Frozen versions.** Every definition change (create, or an update
  that touches the source) stores an immutable version. `workflows_get`
  lists them; `workflows_get {name, version}` returns one version's
  source.
- **Stages** are free-text names (`^[a-z0-9][a-z0-9-]{0,39}$`, e.g.
  `staging`, `production`) that point at a version and carry their own
  `vars`, an optional `filter` and a status (`active` / `paused`).
  Editing a workflow never moves a stage.
- **No stages = unchanged behaviour.** Events, HTTP and manual runs
  execute the live head definition, exactly as before 0.5.0.

Release flow:

```text
workflows_update {name: "sync", source: "..."}         # -> version 4, not live anywhere
workflows_stage_promote_many {stage: "staging",
  items: [{workflow: "sync", version: 4}]}             # validate + point staging at v4
workflows_run {name: "sync", stage: "staging", input: {...}}   # test
workflows_stage_promote_many {stage: "production",
  items: [{workflow: "sync", version: 4, expected_rev: 3}]}
workflows_stage_rollback {stage: "production", workflows: [{workflow: "sync", expected_rev: 4}]}
```

Tools:

| Tool | Args |
|---|---|
| `workflows_stage_set` | `workflow, stage, version?` (required to create), `vars?, filter?, status?, expected_rev?` |
| `workflows_stage_list` | `workflow?, stage?` |
| `workflows_stage_delete` | `workflow, stage, expected_rev?` (no-op if absent) |
| `workflows_stage_promote_many` | `stage, items: [{workflow, version, expected_rev?}]` — one transaction |
| `workflows_stage_rollback` | `stage, workflows: [id \| name \| {workflow, expected_rev?}]` — one transaction |

Every move validates the target version with the definition validator.
`expected_rev` is an optimistic lock (`0` = stage must not exist yet);
a mismatch fails the whole call and changes nothing. Repeating a call
with the same values is a no-op (rev and `previous_version` unchanged).
Rollback swaps `version` and `previous_version`, so pass `expected_rev`
when retrying it.

**Event dispatch.** For a workflow with stages, each event starts one
run per *active* stage whose version's own trigger (source, topic,
`when`) matches **and** whose stage `filter` matches. Paused stages
are skipped (they can still be run by hand); if every stage is paused
nothing runs. Filters run before any run row is created:

```json
{"when": "input.data.env == 'staging'", "source_install_id": 42}
```

`when` uses the trigger-predicate grammar (paths `input.*`, `stage.*`).
`source_install_id` matches the publishing installation: the frame's
`source_install_id`, else the `install_id` the platform stamps on every
AppBus event (0.5.1). Frames without either (or with `install_id` 0, from
older platforms) are not filtered by it.

**Templates.** Step inputs and conditions can use `{{ stage.name }}`,
`{{ stage.vars.<key> }}` and `{{ stage.version }}`. They resolve to
nothing for unstaged runs.

**Function steps on a stage (0.5.2).** A `kind: function` step accepts
`stage:` (templated like input), passed to `functions_invoke` as its
`stage`, e.g. `stage: "{{ stage.vars.functions_stage }}"`. Empty after
rendering runs the function's active version; an invalid name fails the
step without calling Functions.

**Runs** record `stage` and `workflow_version`; `workflows_runs` and
`GET /workflows/<id>/runs` accept `stage` to filter. `workflows_run`
and `/wf/<name>?stage=` run a stage's version with its vars; without a
stage they run the head. Replay re-runs the original stage, version
and stage vars, whatever the stage points at now.
