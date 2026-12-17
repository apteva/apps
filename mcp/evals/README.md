# Evals

## Improving an agent (0.12.0)

Evals can turn an agent's failures into a better directive and prove the change
before it reaches the live agent.

1. **Split the scenarios.** Mark about a third of an eval's scenarios `held_out`.
   The rest are the training scenarios.
2. **Baseline.** `eval_improvement_start` (or *Improve an agent* in the panel)
   runs the agent's current directive on the training scenarios.
3. **Proposal.** A model reads the training results only: each failure (the
   task, the missed checks or goals, the final reply) and each task the agent
   already passes, so that a new rule does not break it. It writes a complete
   replacement directive with a hypothesis and a change list. Supply `candidate_directive`
   to test a directive you wrote and skip this step.
4. **Comparison.** One experiment runs the candidate on every scenario and the
   current directive on the held-out ones. The candidate is an exact copy of
   the agent (same apps, tools and model) with only the directive replaced, so
   the live agent is untouched.
5. **Gate.** The scorecard reports task success, reliable scenarios, cost,
   tokens, time (average and p95) and turns for both sides and both sets, plus
   a scenario-by-scenario list. The checks:

   | Check | Kind | Fails when |
   |---|---|---|
   | `enough_evidence` | blocking | a side has no graded runs, or over 20% of its runs ended in a harness error |
   | `training_improved` | blocking | the candidate does not pass more training runs |
   | `held_out_not_worse` | blocking | the candidate passes fewer held-out runs |
   | `no_case_regressions` | blocking | any scenario fails more often than before (one extra failure is tolerated from 5 repetitions up) |
   | `cost_within_limit` | trade-off | average cost rises more than 10% |
   | `latency_within_limit` | trade-off | time rises more than 15% (p95 from 20 runs a side, else the average) |
   | `held_out_improved` | information | sets `generalizes` when held-out success also rose |
   | `held_out_looks` | information | counts how often this eval's held-out set has been used to decide |

   A blocking failure ends the improvement as `blocked`. Otherwise it is `ready`.
6. **Approval.** Nothing is applied automatically. A person approves in the
   panel (`POST /api/improvements/{id}/promote`, with `accept_tradeoffs` when a
   trade-off check failed). Evals then writes the directive with the ETag it
   read at the start, so an agent edited in the meantime is never overwritten.
   `rollback` restores the previous directive the same way. Promote, reject and
   roll back are HTTP routes for the panel and are deliberately not MCP tools:
   an agent can start and read an improvement but cannot approve one.

Statuses: `baseline_running`, `proposing`, `comparing`, then `ready` or
`blocked`; terminal `no_failures`, `promoted`, `rejected`, `rolled_back`,
`cancelled`, `failed`. One improvement per agent and eval runs at a time.

Also new: `eval_compare` returns per-side statistics and a per-scenario
regression list; experiments accept `case_filter` (`training`, `held_out`); run
summaries carry average time, turns and tool calls.

Limits of this version: only the directive is a candidate (not the model, tools
or workflow); scenarios are single-task; the held-out set gets weaker each time
it is used to decide, which `held_out_looks` makes visible.

### Tier 3 proof

`scenarios/01-improvement-loop.yaml` runs the whole loop on a live agent with
real models: a returns-desk agent that does not know the shop's policy, nine
exact-answer scenarios (five training, four held out), approval and rollback.

```sh
apteva test --provider opencode-go --model kimi-k3.1-pro scenarios/01-improvement-loop.yaml
```

`EVALS_T3_AGENT_PROVIDER` / `EVALS_T3_AGENT_MODEL` run the eval agents on another
provider (`claude-subscription` needs Claude Code signed in on the machine);
`EVALS_T3_PROPOSER_MODEL` picks the LLM-app model that drafts the change.

## Version 0.11.0

- Requires Environments >=0.10.0 and LLM >=0.3.0. The source build pins app-sdk v0.131.1.
- Suite and case updates through MCP or HTTP PATCH preserve omitted fields. PUT replaces the editable fields. The scenario editor keeps weight, category and critical flags with each criterion across edits and reordering.
- Omit `judge_model` to inherit the suite judge. Set it to `deterministic` to disable judging for a single experiment. Each enabled case then needs a deterministic assertion. Voice cases default to 300 seconds when no timeout is supplied.
- Terminal experiments retain the `completed` status for existing clients. Inspect `summary.cancelled` and `summary.cancelling` before interpreting results. The latter is a subset of running. Experiment and target averages use `scored` as the denominator. The panel displays an em dash when the sample is empty.
- The panel provides searchable paged history, cancellation, retry and per-attempt cleanup details. The HTTP experiment list accepts `limit`, `offset`, `suite_id`, `q` (name), and `id`. The sidebar requests `latest=1` for the latest and latest scheduled experiment per suite. The detail route accepts `compact=1` for scenario rows. Load full evidence with `GET /api/runs/{id}`.
- The scheduler reserves each interval independently of running evaluations. After a runner restart, interrupted attempts are stopped and recorded as unscored errors. Review cleanup before manually retrying. Cancelled experiments cannot be retried.
- Migration 009 indexes history, repairs out-of-range voice timeouts and backfills token and cost totals from stored executions. The first upgrade reads existing executions once. It preserves original evidence.


## Active cancellation and attempt history

Evals 0.9.6 builds on published 0.9.5 and requires Environments 0.7.14 or later.
Cancelling an experiment immediately cancels queued tests. Active tests persist
`cancel_requested_at` and show `cancelling` until Environments finishes bounded
voice shutdown. Cancellation is independent of the originating HTTP connection.
It prevents further stages, scoring, claiming and automatic or explicit retries
within that cancelled experiment. Cancelled results remain unscored. Pending
cancellation is recovered after a runner restart.

The runner uses the same shutdown operation during cancellation, normal completion
and deferred cleanup. It does not requeue an invalid simulation until the preceding
environment has stopped successfully. HTTP cancellation returns 202 with current
progress; MCP returns the experiment alongside acknowledgement. Inspect progress
with `eval_experiment_get` or `eval_run_get`.

Every started attempt retains its ordinal, environment/run ids, voice evidence,
original failure and cleanup response in `attempts`. Cleanup errors and unexpected
404s are retained separately, and a failed stop is followed by stored-run inspection
where available. Retrying cannot erase the first attempt's evidence.

Voice cases accept `microphone_mode` (`auto`, `continuous`, `discontinuous`) and
`final_reply_contains`, forwarded to Environments. These are generic transport
and scenario requirements, independent of provider/model names.

Validation uses full Go race suites plus actual local WebSocket/HTTP fixtures.
Live GPT-Live startup/long-pause/backend-delay validation is not claimed by this
release; correcting idle input does not by itself prove the provider timeout fixed.

### Voice startup policy

Voice cases spawn their target with `start_paused: false`, allowing realtime
workers to delegate on existing Core versions. Environments also leaves the
simulated caller unpaused. Main may run during the test. Text cases retain the
startup pause, inject their task and then release the instance gate as before.
No manual resume or caller-opening injection is added by this startup change.

## Environment listing contract (0.10.0)

Evals 0.10.0 requires Environments >=0.10.0. `eval_catalog.environments` now holds
only the first bounded page of `{id,name}` summaries. Its
`environment_next_cursor` and `environment_has_more` fields describe continuation.
MCP clients can use `eval_environment_list` with `limit` (default 50, maximum 200)
and `cursor` to retrieve individual pages. The app's `GET /api/environments`
forwards the same pagination arguments; it never collects all upstream pages.
There is no unbounded array fallback.

Both saved-environment selectors navigate one summary page at a time. A known
saved environment ID remains selected even when it is outside the current page.
Carrier voice configuration loads the selected environment's full specification
through `GET /api/environments/:id`; ordinary selectors never request every
specification. Existing experiment execution still resolves full definitions
through `environment_get`.
