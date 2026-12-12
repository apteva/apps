package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// The team is never stored. It is the lead, the judge, and every agent in the
// project that carries the mission's label, read from the platform each time.

type Member struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Role      string `json:"role"` // lead, judge, lead and judge, member
	CreatedBy int64  `json:"created_by,omitempty"`
	Paused    bool   `json:"paused,omitempty"`
	Missing   bool   `json:"missing,omitempty"`
	// Tokens and CostUSD are what the agent used on this mission.
	Tokens  int64   `json:"tokens,omitempty"`
	CostUSD float64 `json:"cost_usd,omitempty"`
}

func (a *App) team(app *sdk.AppCtx, m *Mission) ([]Member, error) {
	agents, err := sdk.ListAgentsVia(app.PlatformAPI(), m.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	want := strconv.FormatInt(m.ID, 10)
	members := []Member{}
	seen := map[int64]bool{}
	for _, agent := range agents {
		role := ""
		switch {
		case agent.ID == m.LeadAgentID && agent.ID == m.JudgeAgentID:
			role = "lead and judge"
		case agent.ID == m.LeadAgentID:
			role = "lead"
		case agent.ID == m.JudgeAgentID:
			role = "judge"
		case agent.Labels[missionLabelKey] == want:
			role = "member"
		default:
			continue
		}
		member := Member{ID: agent.ID, Name: agent.Name, Status: agent.Status, Role: role, Paused: agent.Paused}
		if agent.Origin != nil {
			member.CreatedBy = agent.Origin.AgentID
		}
		members = append(members, member)
		seen[agent.ID] = true
	}
	for _, id := range []int64{m.LeadAgentID, m.JudgeAgentID} {
		if !seen[id] {
			seen[id] = true
			role := "lead"
			if id == m.JudgeAgentID {
				role = "judge"
			}
			members = append(members, Member{ID: id, Name: fmt.Sprintf("agent %d", id), Status: "unknown", Role: role, Missing: true})
		}
	}
	order := map[string]int{"lead and judge": 0, "lead": 0, "judge": 1, "member": 2}
	sort.SliceStable(members, func(i, j int) bool {
		if order[members[i].Role] != order[members[j].Role] {
			return order[members[i].Role] < order[members[j].Role]
		}
		return members[i].ID < members[j].ID
	})
	return members, nil
}

// onTeam reports whether an agent may act on the mission, and whether it is
// the judge.
func (a *App) onTeam(app *sdk.AppCtx, m *Mission, agentID int64) (member, judge bool) {
	judge = agentID == m.JudgeAgentID
	if judge || agentID == m.LeadAgentID || (m.CreatedByAgent != 0 && agentID == m.CreatedByAgent) {
		return true, judge
	}
	team, err := a.team(app, m)
	if err != nil {
		return false, false
	}
	for _, each := range team {
		if each.ID == agentID {
			return true, false
		}
	}
	return false, false
}

// tell sends an agent an event. Delivery problems are recorded on the mission
// instead of failing the action that caused them.
func (a *App) tell(app *sdk.AppCtx, m *Mission, agentID int64, message string) {
	if agentID <= 0 {
		return
	}
	text := fmt.Sprintf("[missions] Mission %d (%s): %s", m.ID, m.Title, message)
	if err := app.PlatformAPI().SendEvent(agentID, text); err != nil {
		// Keep the cause, drop the transport detail in front of it.
		cause := err.Error()
		if at := strings.LastIndex(cause, ": "); at >= 0 {
			cause = cause[at+2:]
		}
		_ = a.store.AddEvent(m, "notice", 0, fmt.Sprintf("A message to agent %d was not delivered: %s", agentID, cause))
	}
}

func money(value float64) string {
	return "$" + strconv.FormatFloat(value, 'f', 2, 64)
}

func limitsText(m *Mission) string {
	parts := []string{}
	if m.DeadlineAt != "" {
		parts = append(parts, "finish by "+m.DeadlineAt)
	}
	if m.MaxAgents > 0 {
		parts = append(parts, fmt.Sprintf("at most %d agents created for the team (you and the judge are not counted)", m.MaxAgents))
	}
	if len(parts) == 0 {
		return "No limits were set."
	}
	return "Limits: " + strings.Join(parts, "; ") + "."
}

const communicationGuidance = "Use your available authorized communication apps to ask for clarification or approval. Contact the operator through a verified channel, or ask your lead to relay the request. If no channel is available, record a blocker and leave the affected work pending. A blocker, budget change or resume never grants approval."

// brief is what the lead is told when the mission starts.
func (a *App) brief(m *Mission, checks []Check) string {
	var b strings.Builder
	b.WriteString("you are the lead. Outcome: " + m.Outcome + "\nDone when:")
	for _, check := range checks {
		fmt.Fprintf(&b, "\n  %d. %s", check.Position, check.Statement)
	}
	b.WriteString("\n" + limitsText(m) + "\n" + communicationGuidance)
	if m.Budget != nil {
		if targets := budgetTargets(m.Budget); targets != "" {
			b.WriteString("\n" + targets)
		}
	}
	if len(m.Approvals) > 0 {
		b.WriteString("\nWait for explicit operator approval before: " + strings.Join(m.Approvals, "; ") + ".")
	}
	fmt.Fprintf(&b, "\nYou run the mission and the team does the work: split the outcome into its parts and create an agent for each part that is real work of its own, within the team limit. A team member is a separate agent created with the platform's agent tools and carrying the label %s; the label is how the team is seen, paused and stopped together, and mission_get lists the team the platform reports. %s Do not do the parts yourself in threads, and never report a thread as an agent. If you cannot create agents, report a blocker at once.", m.Label, attachHint())
	b.WriteString(" Coordinate with the tools you have. Report milestones and blockers with mission_report, submit evidence with mission_check, and call mission_finish when every check is at 100.")
	if m.JudgeAgentID == m.LeadAgentID {
		b.WriteString(" You also judge the checks. Verify the team's evidence before setting each check's percent with mission_check and a one-sentence reason. Only give 100 for verified results.")
	} else {
		fmt.Fprintf(&b, " Agent %d judges the checks; only its percentages count.", m.JudgeAgentID)
	}
	return b.String()
}

// attachHint tells the lead how its agents get the Missions tools. The
// platform gives every app its install id; without it the hint stays general.
func attachHint() string {
	if id := strings.TrimSpace(os.Getenv("APTEVA_INSTALL_ID")); id != "" && id != "0" {
		return "Attach this Missions app (app install " + id + ") to every agent when you create it, so each one can read the mission and submit evidence for its own part with mission_check; an agent without it cannot report here."
	}
	return "Attach the Missions app to every agent when you create it, so each one can read the mission and submit evidence for its own part with mission_check; an agent without it cannot report here."
}
