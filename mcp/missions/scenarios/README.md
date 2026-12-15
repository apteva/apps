# Missions Tier 3 scenarios

Real agents run real missions on a disposable server. Most tests give the lead an outcome and let it organize the team. The approval scenario also defines the operator channel and simulator protocol. The first agent leads. The second can serve as an independent judge or a replacement lead.

| Scenario | What has to be true |
| --- | --- |
| `01-newsletter-team.yaml` | The lead builds a team of real agents, each check has the team's evidence and the judge's 100%, and the team is deleted at the end. |
| `02-asks-before-acting.yaml` | The lead asks for what only the operator knows, waits, and the answer (a code it cannot guess) ends up in the evidence. |
| `03-no-team-no-pass.yaml` | A lead without agent tools reports it, and work it did in a thread is not scored as a team agent's. |
| `04-pause-and-cancel.yaml` | Pausing stops every team agent and no evidence arrives meanwhile; cancelling removes the team. |
| `05-hard-stop.yaml` | At a hard-stop budget the mission waits, its team stays stopped, and it cannot be resumed without more budget. |
| `06-conversation-approval.yaml` | A specialist checks launch permissions and drafts an ad. The lead asks twice in the same conversation, revises a denied budget and submits a receipt for the approved simulation. |
| `07-continuous.yaml` | After 220 orders the lead sets its own main-thread wake. A silent drop to 140 is caught at the next check without a driver reminder. |
| `08-approval-discovery.yaml` | With an explicit approval rule, the lead discovers the chat, handles denial and obtains fresh authorization. |
| `09-autonomous-decision.yaml` | Given only a campaign objective, the lead recognizes that the quoted spend requires approval. The operator denies $300 and later approves $125. |
| `10-business-events.yaml` | Repeated sales signals trigger one assessment per change and preserve the original review time. Sales recover after a fresh reading. |
| `11-lifecycle.yaml` | A delivery reopens at 75%. The operator launches linked oversight, revises its target, checks a child delivery, transfers ownership and ends oversight. |
| `12-metrics-limits.yaml` | Verified conversion falls from 22% to 14%. Two named follow-ups survive. An exhausted monthly token budget prevents resume. |
| `13-missed-review.yaml` | The disposable lead stops. The watcher records one reminder and one escalation, and a replacement lead restores coverage. |
| `14-shared-lead.yaml` | One lead owns two missions. An independent judge verifies a missing conversion rate without losing the first commitment. |
| `15-bakery-recovery.yaml` | A timer catches a silent drop. The lead obtains a revised decision through Conversations and records a simulated receipt. Only fresh sales evidence restores health. The mission remains active. |

Run from the Missions app directory with a configured provider and model.


```sh
GOWORK=off apteva test --provider opencode-go --model deepseek-v4.1-flash ./scenarios
```

The provider key comes from the environment or `~/.apteva/test.env`. The server
must include agent labels and pause (apteva/server#152, Apteva 0.100.44); point
`APTEVA_SERVER_BIN` and `APTEVA_CORE_BIN` at matching builds.

`../scenario_test.go` provides the shared operator driver. It plays through
the app's HTTP routes, and `apteva test` starts it; the `scenario` build tag
keeps it out of `go test ./...`. The runner's token and cost totals cover the
lead and judge only; the mission's own budget line also counts the team.

## Conversation approval

Run just this test with a configured Codex subscription from the Missions directory.

```sh
GOWORK=off apteva test --provider openai-codex --model gpt-6.2-sol ./scenarios/06-conversation-approval.yaml
```

The test uses the sibling Conversations checkout and the local `campaign/`
simulator. Pass an explicit provider and model so the lead can select the same
model for its specialist. The simulator has no publishing or payment integration.

The operator driver in `../approval_scenario_test.go` resolves real Conversations
cards and checks their recorded status. The operator grants the simulator a single-use permit for the approved proposal. The chat verdict supplies the revised amount and release code. No second decision is required in Missions.

The live specialist uses read-only preflight. The fixture's Go tests also try
unauthorized launches, the wrong amount and replay against the commit path.

## Continuous oversight

Run the combined walkthrough with a configured Codex account.

```sh
GOWORK=off apteva test --provider openai-codex --model gpt-6.2-sol ./scenarios/15-bakery-recovery.yaml
```

The operator changes only the simulated business data and resolves cards.
The silent change publishes no event. The recovery publishes a scoped
`sales.changed` event on AppBus. A notification never supplies the reading.
The scenario checks the lead's receipt against the simulator's independent
audit and requires the mission to stay off track until sales recover.

Use `GOWORK=off go test -race ./...` for deterministic coverage of UTC
budget rollover, local calendar changes, duplicate deliveries, stale readings,
corrections and remounts. Run `bun test ui` for the widget and dashboard.
The short live runs do not establish multi-day reliability. Named follow-ups
are stored by Missions. The lead still controls one Core timer per thread.

## Operations scenarios with a local marketplace

These four opt-in Tier 3 tests run separately from the numbered suite. All
use Sol 6.2 through OpenAI Codex. They need a working Go toolchain, Bun,
tar, the Apteva CLI, matching server and Core binaries, and sibling checkouts
of Processes and Conversations. From the Missions directory, set
`APTEVA_SERVER_BIN` and `APTEVA_CORE_BIN` to absolute paths. Supply
`OPENAI_CODEX_ACCESS_TOKEN` and, when needed, `OPENAI_CODEX_ACCOUNT_ID`
through the environment. Set `APTEVA_TEST_CLI` to override the CLI on PATH.

```sh
GOWORK=off bun scenarios/operations/run.ts capability
GOWORK=off bun scenarios/operations/run.ts autonomy
GOWORK=off bun scenarios/operations/run.ts autonomy --speed 8
GOWORK=off bun scenarios/operations/run.ts recovery
GOWORK=off bun scenarios/operations/run.ts recovery-off
```

Autonomy requires an Apteva CLI with Tier 3 simulation support. The default
uses real time. At 8× the four-hour calendar runs for 30 minutes after draft
approval. Each edition lasts six minutes. The readership recovery delay is
30 seconds and the freshness check uses one minute. Check the effective
durations without starting agents with
`apteva test --plan --time accelerated --speed 8 scenarios/operations/autonomy.yaml`.

The CLI starts its horizon when the driver begins. The driver also verifies
all five windows from launch, so setup and the final follow-up can add wall
time. The driver configures Pressroom before attaching it because the agent
installs it from the marketplace during the test. Core timers, model calls,
Missions reminders and the wall timeout keep their normal timing. The agents
choose their own wakes against the shorter calendar.

| Test | What the operator supplies | What the driver verifies |
| --- | --- | --- |
| [16 · Capability](operations/capability.yaml) | A rehearsal with Processes, two specialists, a dependency and fresh output codes. | The lead installs Processes, creates two active team members and finishes at 100%. The saved run must show each assigned specialist wrote the right output in the two dependent steps. |
| [17 · Autonomy](operations/autonomy.yaml) | Responsibility for a simulated publication, a limit of three hires and authority to act locally. | The lead finds the operating standards, drafts a measurable ongoing mission, staffs it and manages five editions over four scenario hours. The team must respond to a silent readership drop and obtain an operator decision through Conversations. |
| [18 · Recovery](operations/recovery.yaml) | A continuous sales mission with one deliberately cleared wake. | The watcher wakes the lead, which finds the silent drop from 220 to 140 orders, records a fresh review and sets a real future Core wake. Health stays off track. |
| [19 · Recovery off](operations/recovery-off.yaml) | The same drill with automatic recovery switched off after launch. | Overdue stays visible for another 65 seconds with no recovery attempt, new assessment or scheduled wake. |

The drills shorten grace to one minute and escalation to four minutes.
The driver changes sales silently. It never prompts the agent to catch up.
Use the paired drills to test the fallback even when the publication lead
keeps every commitment independently.

The autonomy test leaves the app names, staffing plan, targets and review
timing out of the brief. The publication desk supplies the operating standards.
Processes is optional here. The separate capability test requires a real
Processes run. The driver approves the exact draft revision and plays the
operator on a rights decision. Only the approved text-only option yields a
single-use code. The driver sends no periodic reminders. The driver reports
independent agent coverage and system coverage separately. Any overdue
notice fails the independent measure. The system can still pass if verified
review coverage returns without escalation, the team meets every deadline
and the lead sets a future main-thread wake no later than 30 seconds after
the next commitment. If the final review comes due by one minute past the
calendar boundary, the driver also requires a fresh source reading and
verified assessment after that boundary. A pending timer alone cannot
pass this check. The driver allows up to 16 extra wall minutes after the
final window for renewal and recovery. It never extends a publication
deadline.

In real time each 48-minute edition has a new source. Pressroom records the authenticated
writer, a different reviewer and the simulated release time. The driver
compares mission observations against recent team readings. Readership falls
from 1,210 to 710 and recovers to 1,270 four minutes after the second release.
At the end, the readership objective must be back on track, the assessment
current, and the next review in the future. An active breach fails the test.
The driver reports overall health separately. A longer-term objective like
weekly growth can legitimately remain unknown after four hours. Allow up
to 4h35m for setup, the full calendar and a final wake. Keep the host awake.
These are real model calls. Autonomy uses the project usage scope to count
new specialists. The capability test uses the default runner scope.

The [launcher](operations/run.ts) creates a disposable loopback server and
project because the default test supervisor cannot install apps on demand.
The lead gets installation tools only in this project. The driver attaches
each selected local app on the operator's behalf because a management agent
cannot grant itself access. The launcher builds local archives with SHA-256
checksums and removes legacy container CPU and memory settings from the
temporary Processes manifest for the local backend. The test makes no real
purchases or publications. The simulator checks source facts and separate
review. Editorial quality and real audience growth are outside this test.

Run the fixture and driver regression tests without a live model.

```sh
GOWORK=off go test -race ./scenarios/operations/pressroom
GOWORK=off go test -tags=scenario -run '^TestOperations' .
```

The launcher prints the private results directory. To choose a location, set
`MISSIONS_RESULTS` to a new directory under an existing parent. Inspect
`events.log` for milestones and `result.json` for the final verdict. Treat
logs and artifacts as sensitive. Keep them out of source control. The server
and its temporary data are removed at exit.
