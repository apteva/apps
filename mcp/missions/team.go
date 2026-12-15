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

const communicationGuidance = "Classify each proposed action yourself, even when no approval list was supplied. Investigate and draft within your authority. Spending funds, publishing, changing prices or strategy, deleting data and expanding access require explicit operator authority for that scope. When authority is unclear, stop just that action and request a decision in the existing verified private operator conversation through its approval feature. A denial closes that proposal. Recheck authority before execution. Use your available authorized communication apps to ask for clarification or approval. Contact the operator through a verified channel, or ask your lead to relay the request. If no channel is available, record a blocker and leave the affected work pending. A blocker, budget change or resume never grants approval."

// brief is what the lead is told when the mission starts.
func (a *App) brief(m *Mission, checks []Check) string {
	var b strings.Builder
	if m.Mode == continuous {
		fmt.Fprintf(&b, "You lead ongoing mission %d, agreement v%d. %s. %s %s %s Use the team label %s. %s", m.ID, m.Revision, m.Outcome, limitsText(m), continuousBrief, communicationGuidance, m.Label, attachHint())
		if m.Budget != nil {
			if targets := budgetTargets(m.Budget); targets != "" {
				b.WriteString("\n" + targets)
			}
		}
		if len(m.Approvals) > 0 {
			b.WriteString("\nWait for explicit operator approval before: " + strings.Join(m.Approvals, ", ") + ".")
		}
		return b.String()
	}
	if m.Round > 1 {
		fmt.Fprintf(&b, "Reopened round %d. Read mission_get. Include round on every write. Previous approvals expired. ", m.Round)
	}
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
	fmt.Fprintf(&b, "\nDelegate real work to approved agents labelled %s. Reuse assigned members. Create only missing specialists within the limit. Use mission_get to verify the team and never report a thread as an agent. %s", m.Label, attachHint())
	b.WriteString(" Send one clear brief per assignment. Collect related evidence in a single mission_check checks array. Report blockers once. Skip routine milestones and polling.")
	if m.JudgeAgentID == m.LeadAgentID {
		b.WriteString(" Verify the team's evidence. When all checks pass, call mission_finish once with summary and checks [{check, reason, evidence?}]. Reuse recorded evidence. Add evidence only where missing. No separate scoring call needed.")
	} else {
		fmt.Fprintf(&b, " Agent %d reviews the evidence. Finish only after every check reaches 100%%.", m.JudgeAgentID)
	}
	if m.KeepTeam {
		b.WriteString(" After success, leave the team available and end mission work.")
	}
	return b.String()
}

// attachHint tells the lead how its agents get the Missions tools. The
// platform gives every app its install id; without it the hint stays general.
func attachHint() string {
	if id := strings.TrimSpace(os.Getenv("APTEVA_INSTALL_ID")); id != "" && id != "0" {
		return "Attach this Missions app (app install " + id + ") to each new member."
	}
	return "Attach the Missions app to each new member."
}
