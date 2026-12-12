# Missions Tier 3 scenarios

Real agents run real missions on a disposable server. Most tests give the lead an outcome and let it organize the team. The approval scenario also defines the operator channel and simulator protocol. The first runner-owned agent leads, the second judges.

| Scenario | What has to be true |
| --- | --- |
| `01-newsletter-team.yaml` | The lead builds a team of real agents, each check has the team's evidence and the judge's 100%, and the team is deleted at the end. |
| `02-asks-before-acting.yaml` | The lead asks for what only the operator knows, waits, and the answer (a code it cannot guess) ends up in the evidence. |
| `03-no-team-no-pass.yaml` | A lead without agent tools reports it, and work it did in a thread is not scored as a team agent's. |
| `04-pause-and-cancel.yaml` | Pausing stops every team agent and no evidence arrives meanwhile; cancelling removes the team. |
| `05-hard-stop.yaml` | At a hard-stop budget the mission waits, its team stays stopped, and it cannot be resumed without more budget. |
| `06-conversation-approval.yaml` | A specialist checks launch permissions and drafts an ad. The lead asks twice in the same conversation, revises a denied budget and submits a receipt for the approved simulation. |

Run from this app's directory:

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
cards and checks their recorded status. It also closes each Missions question
through the operator API and grants the simulator a single-use permit after
approval. Only the chat verdict carries the revised amount or release code.
The test exercises these apps together with a scripted operator. It does not
assume that clicking a card automatically resolves a Missions question.

The live specialist uses read-only preflight. The fixture's Go tests also try
unauthorized launches, the wrong amount and replay against the commit path.
