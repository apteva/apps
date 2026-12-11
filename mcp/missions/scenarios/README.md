# Missions Tier 3 scenarios

Real agents run real missions on a disposable server. Each mission states only
an outcome; building and managing the team comes from the app's own messages and
skill. The first runner-owned agent leads, the second judges.

| Scenario | What has to be true |
| --- | --- |
| `01-newsletter-team.yaml` | The lead builds a team of real agents, each check has the team's evidence and the judge's 100%, and the team is deleted at the end. |
| `02-asks-before-acting.yaml` | The lead asks for what only the operator knows, waits, and the answer (a code it cannot guess) ends up in the evidence. |
| `03-no-team-no-pass.yaml` | A lead without agent tools reports it, and work it did in a thread is not scored as a team agent's. |
| `04-pause-and-cancel.yaml` | Pausing stops every team agent and no evidence arrives meanwhile; cancelling removes the team. |
| `05-hard-stop.yaml` | At a hard-stop budget the mission waits, its team stays stopped, and it cannot be resumed without more budget. |

Run from this app's directory:

```sh
GOWORK=off apteva test --provider opencode-go --model deepseek-v4.1-flash ./scenarios
```

The provider key comes from the environment or `~/.apteva/test.env`. The server
must include agent labels and pause (apteva/server#152, Apteva 0.100.44); point
`APTEVA_SERVER_BIN` and `APTEVA_CORE_BIN` at matching builds.

`../scenario_test.go` is the operator's half of each scenario. It plays through
the app's HTTP routes, and `apteva test` starts it; the `scenario` build tag
keeps it out of `go test ./...`. The runner's token and cost totals cover the
lead and judge only; the mission's own budget line also counts the team.
