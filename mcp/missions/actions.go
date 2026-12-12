package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// The operations below are shared by the agent tools and the operator's page.
// actor is the calling agent, or 0 for the operator.

type Bundle struct {
	ControlRevision int64    `json:"control_revision,omitempty"`
	Mission         *Mission `json:"mission"`
	Checks          []Check  `json:"checks"`
	Team            []Member `json:"team"`
	// Budget is where the mission stands against its targets.
	Budget *Budget `json:"budget,omitempty"`
	Events []Event `json:"events"`
	// TeamError is set when the platform could not list the agents.
	TeamError string `json:"team_error,omitempty"`
}

func open(m *Mission) bool {
	return m.Status == statusRunning || m.Status == statusPaused || m.Status == statusWaiting
}

func (a *App) bundle(app *sdk.AppCtx, m *Mission) (*Bundle, error) {
	checks, err := a.store.Checks(m.ID)
	if err != nil {
		return nil, err
	}
	events, err := a.store.Events(m.ID, 0)
	if err != nil {
		return nil, err
	}
	out := &Bundle{Mission: m, Checks: checks, Events: events, Team: []Member{}, Budget: m.Budget}
	if open(m) && len(events) > 0 {
		out.ControlRevision = events[0].ID
	}
	if m.Status == statusDraft {
		return out, nil
	}
	if team, err := a.team(app, m); err != nil {
		out.TeamError = err.Error()
	} else {
		usage, _ := a.store.usageByAgent(m.ID)
		for i := range team {
			if use, ok := usage[team[i].ID]; ok {
				team[i].Tokens, team[i].CostUSD = use.Tokens, use.CostUSD
			}
		}
		out.Team = team
	}
	return out, nil
}

func (a *App) start(app *sdk.AppCtx, in CreateInput) (*Mission, bool, error) {
	agents, err := sdk.ListAgentsVia(app.PlatformAPI(), in.ProjectID)
	if err != nil {
		return nil, false, fmt.Errorf("list agents: %w", err)
	}
	// The agent starting the mission is known by its call, even when the
	// directory does not list it (the Helper is never listed).
	known := map[int64]bool{in.CreatedByAgent: in.CreatedByAgent > 0}
	for _, agent := range agents {
		known[agent.ID] = true
		// Helpers may lead their own missions but are not project activity agents.
		if agent.ID == in.LeadAgentID && agent.ProjectID == in.ProjectID {
			in.activityLead = agent.ID
		}
	}
	if in.JudgeAgentID <= 0 {
		in.JudgeAgentID = in.LeadAgentID
	}
	if !known[in.LeadAgentID] {
		return nil, false, fmt.Errorf("lead agent %d is not an agent in this project", in.LeadAgentID)
	}
	if !known[in.JudgeAgentID] {
		return nil, false, fmt.Errorf("judge agent %d is not an agent in this project", in.JudgeAgentID)
	}
	mission, created, err := a.store.Create(in)
	if err != nil || !created {
		return mission, created, err
	}
	return mission, true, a.briefTeam(app, mission)
}

func (a *App) briefTeam(app *sdk.AppCtx, mission *Mission) error {
	checks, err := a.store.Checks(mission.ID)
	if err != nil {
		return err
	}
	// The lead is told even when it started the mission itself: the event is
	// what its work on the mission begins from.
	a.tell(app, mission, mission.LeadAgentID, a.brief(mission, checks))
	if mission.JudgeAgentID != mission.LeadAgentID {
		a.tell(app, mission, mission.JudgeAgentID, "you are the judge. You will be told when a check has evidence; set its percent with mission_check and a one-sentence reason. Read the mission with mission_get. Give 100 only for what you verified yourself; when you cannot verify a claim, score what is proven and say what is missing. The team list in mission_get is what the platform reports: an agent that is not on it does not exist for this mission.")
	}
	return nil
}

func (a *App) report(app *sdk.AppCtx, m *Mission, actor int64, kind, text string) error {
	a.watching.Lock()
	defer a.watching.Unlock()
	m, err := a.store.Get(m.ProjectID, m.ID)
	if err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("text is required")
	}
	if !open(m) {
		return fmt.Errorf("mission %d is %s; nothing more can be reported", m.ID, m.Status)
	}
	switch kind {
	case "milestone", "blocker":
		if err := a.store.AddEvent(m, kind, actor, text, false); err != nil {
			return err
		}
	case "question":
		if err := a.store.AddEvent(m, kind, actor, text, true); err != nil {
			return err
		}
		if m.Status == statusRunning {
			if err := a.store.SetStatus(m.ID, statusWaiting, "question"); err != nil {
				return err
			}
		}
	default:
		return errors.New("kind must be milestone, blocker or question")
	}
	return a.store.Touch(m.ID)
}

func (a *App) evidence(app *sdk.AppCtx, m *Mission, check *Check, actor int64, text string) error {
	if !open(m) {
		return fmt.Errorf("mission %d is %s", m.ID, m.Status)
	}
	if err := a.store.AddEvidence(m.ID, check.ID, actor, text); err != nil {
		return err
	}
	if err := a.store.AddEvent(m, "evidence", actor, fmt.Sprintf("Check %d: %s", check.Position, text), false); err != nil {
		return err
	}
	_ = a.store.Touch(m.ID)
	if actor != m.JudgeAgentID {
		a.tell(app, m, m.JudgeAgentID, fmt.Sprintf("check %d (%q) has new evidence. Read it with mission_get and set the check's percent with mission_check.", check.Position, check.Statement))
	}
	return nil
}

func (a *App) verdict(app *sdk.AppCtx, m *Mission, check *Check, actor int64, operator bool, percent int, reason string) error {
	if !open(m) {
		return fmt.Errorf("mission %d is %s", m.ID, m.Status)
	}
	if percent < 0 || percent > 100 {
		return errors.New("percent must be between 0 and 100")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return errors.New("reason is required: one sentence on why the check stands at this percent")
	}
	if percent == 100 {
		// A separate judge cannot supply the evidence it then accepts.
		independent := 0
		for _, item := range check.Evidence {
			if operator || m.JudgeAgentID == m.LeadAgentID || item.AgentID != m.JudgeAgentID {
				independent++
			}
		}
		if len(check.Evidence) == 0 {
			return fmt.Errorf("check %d has no evidence; submit evidence before setting it to 100", check.Position)
		}
		if independent == 0 {
			return fmt.Errorf("check %d only has the judge's own evidence; it needs evidence from the team before it can be 100", check.Position)
		}
	}
	if err := a.store.SetVerdict(check.ID, percent, reason, actor, operator); err != nil {
		return err
	}
	who := "Judge"
	if operator {
		who = "Operator"
	}
	if err := a.store.AddEvent(m, "verdict", actor, fmt.Sprintf("%s set check %d to %d%%: %s", who, check.Position, percent, reason), false); err != nil {
		return err
	}
	_ = a.store.Touch(m.ID)
	if actor != m.LeadAgentID {
		a.tell(app, m, m.LeadAgentID, fmt.Sprintf("check %d is now at %d%%: %s", check.Position, percent, reason))
	}
	return nil
}

// finish accepts completion only when every check is fully met.
func (a *App) finish(app *sdk.AppCtx, m *Mission, actor int64, summary string) error {
	a.watching.Lock()
	defer a.watching.Unlock()
	m, err := a.store.Get(m.ProjectID, m.ID)
	if err != nil {
		return err
	}
	if !open(m) {
		return fmt.Errorf("mission %d is already %s", m.ID, m.Status)
	}
	// A mission that is held is the operator's to release.
	switch {
	case m.Status == statusPaused:
		return fmt.Errorf("mission %d is paused by the operator; it can be finished once the operator resumes it", m.ID)
	case m.Status == statusWaiting && m.WaitingReason == "question":
		return fmt.Errorf("mission %d is waiting for the operator's answer; it can be finished once that arrives", m.ID)
	case m.Status == statusWaiting:
		return fmt.Errorf("mission %d is waiting for the operator (%s); it can be finished once the operator resumes it", m.ID, m.WaitingReason)
	}
	checks, err := a.store.Checks(m.ID)
	if err != nil {
		return err
	}
	unmet := []string{}
	for _, check := range checks {
		if check.Percent < 100 {
			unmet = append(unmet, fmt.Sprintf("%d (%d%%)", check.Position, check.Percent))
		}
	}
	if len(unmet) > 0 {
		return fmt.Errorf("not finished: check(s) %s are below 100. Submit evidence and have the judge set them", strings.Join(unmet, ", "))
	}
	return a.end(app, m, statusDone, actor, summary)
}

func (a *App) end(app *sdk.AppCtx, m *Mission, status string, actor int64, summary string) error {
	if err := a.store.SetStatus(m.ID, status, ""); err != nil {
		return err
	}
	_ = a.store.CloseQuestions(m.ID)
	m.Status = status
	if err := a.store.AddEvent(m, "finished", actor, strings.TrimSpace(summary), false); err != nil {
		return err
	}
	if report, err := a.buildReport(m, summary); err == nil {
		_ = a.store.SetReport(m.ID, report)
	}
	what := "stop"
	if !m.KeepTeam {
		what = "stop and delete"
	}
	a.tell(app, m, m.LeadAgentID, fmt.Sprintf("the mission is %s. Now %s every agent carrying the label %s that you created for it, and start no further work on it.", status, what, m.Label))
	return nil
}

func (a *App) buildReport(m *Mission, summary string) (string, error) {
	checks, err := a.store.Checks(m.ID)
	if err != nil {
		return "", err
	}
	events, err := a.store.Events(m.ID, 200)
	if err != nil {
		return "", err
	}
	percent, _ := a.store.percent(m.ID)
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\nOutcome: %s\n\nResult: %s at %d%%.", m.Title, m.Outcome, m.Status, percent)
	if m.SpendKnown {
		fmt.Fprintf(&b, " Spend: %s", money(m.SpentUSD))
		if m.BudgetUSD > 0 {
			fmt.Fprintf(&b, " of %s", money(m.BudgetUSD))
		}
		b.WriteString(".")
	}
	if summary = strings.TrimSpace(summary); summary != "" {
		b.WriteString("\n\n" + summary)
	}
	b.WriteString("\n\n## Checks\n")
	for _, check := range checks {
		fmt.Fprintf(&b, "\n%d. %s: %d%%", check.Position, check.Statement, check.Percent)
		if check.Reason != "" {
			b.WriteString(". " + check.Reason)
		}
		for _, e := range check.Evidence {
			b.WriteString("\n   - " + e.Body)
		}
	}
	milestones := []string{}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind == "milestone" {
			milestones = append(milestones, events[i].Body)
		}
	}
	if len(milestones) > 0 {
		b.WriteString("\n\n## Milestones\n")
		for _, line := range milestones {
			b.WriteString("\n- " + line)
		}
	}
	return b.String(), nil
}

// control is the operator's set of actions on a mission.
func (a *App) control(app *sdk.AppCtx, m *Mission, action string, body controlBody) error {
	a.watching.Lock()
	defer a.watching.Unlock()
	fresh, err := a.store.Get(m.ProjectID, m.ID)
	if err != nil {
		return err
	}
	return a.applyControl(app, fresh, action, body)
}

// Called with watching held and a freshly loaded mission.
func (a *App) applyControl(app *sdk.AppCtx, m *Mission, action string, body controlBody) error {
	if !open(m) {
		return fmt.Errorf("mission %d is %s", m.ID, m.Status)
	}
	switch action {
	case "pause":
		if m.Status == statusPaused {
			return nil
		}
		if err := a.store.SetStatus(m.ID, statusPaused, ""); err != nil {
			return err
		}
		_ = a.store.AddEvent(m, "status", 0, "Paused by the operator", false)
		a.tell(app, m, m.LeadAgentID, fmt.Sprintf("the operator paused the mission. Pause every agent carrying the label %s now and start nothing new until you are told to resume.", m.Label))
	case "resume":
		if m.Status == statusRunning {
			return nil // A retry must not wake the lead again.
		}
		questions, err := a.store.OpenQuestions(m.ID)
		if err != nil {
			return err
		}
		if questions > 0 {
			return errors.New("answer the open question in Missions before resuming")
		}
		if err := a.overLimit(app, m); err != nil {
			return err
		}
		if err := a.store.SetStatus(m.ID, statusRunning, ""); err != nil {
			return err
		}
		_ = a.store.Touch(m.ID)
		if err := a.store.AddEvent(m, "status", body.actor, "Resumed by the operator", false); err != nil {
			return err
		}
		a.tell(app, m, m.LeadAgentID, fmt.Sprintf("the operator resumed the mission. Read mission_get for updated limits and operator answers. Resume every agent carrying the label %s and continue.", m.Label))
	case "answer":
		answer := strings.TrimSpace(body.Text)
		if answer == "" {
			return errors.New("text is required")
		}
		count, err := a.store.OpenQuestions(m.ID)
		if err != nil {
			return err
		}
		if count == 0 {
			return errors.New("there is no open question")
		}
		resumeOnAnswer := m.Status == statusWaiting && m.WaitingReason == "question" && (body.QuestionID == 0 || count == 1)
		if resumeOnAnswer {
			if err := a.overLimit(app, m); err != nil {
				return err
			}
		}
		if body.QuestionID > 0 {
			answer = fmt.Sprintf("Question #%d: %s", body.QuestionID, answer)
		}
		if err := a.store.recordAnswer(m, body.QuestionID, body.actor, answer); err != nil {
			return err
		}
		if resumeOnAnswer {
			if err := a.store.SetStatus(m.ID, statusRunning, ""); err != nil {
				return err
			}
		}
		_ = a.store.Touch(m.ID)
		if m.Status == statusRunning || resumeOnAnswer {
			message := "the operator answered: " + answer
			if body.QuestionID > 0 {
				message += " Read mission_get for all operator answers before continuing."
			}
			a.tell(app, m, m.LeadAgentID, message)
		}
	case "limits":
		budget, deadline := m.BudgetUSD, m.DeadlineAt
		if body.MaxAgents != nil {
			if *body.MaxAgents < 1 {
				return errors.New("max_agents must be positive")
			}
			m.MaxAgents = *body.MaxAgents
		}
		if body.AddHours < 0 || body.AddHours > 8760 {
			return errors.New("extension must be within one year")
		}
		if body.BudgetUSD != nil {
			if *body.BudgetUSD < 0 {
				return errors.New("budget cannot be negative")
			}
			budget = *body.BudgetUSD
		}
		if body.AddHours > 0 {
			base := time.Now().UTC()
			if at, err := time.Parse(time.RFC3339, m.DeadlineAt); err == nil && at.After(base) {
				base = at
			}
			deadline = base.Add(time.Duration(body.AddHours * float64(time.Hour))).Format(time.RFC3339)
		}
		in := BudgetInput{PaceUnit: body.PaceUnit, PaceWindow: body.PaceWindow}
		if m.Budget != nil {
			in.BudgetTokens, in.PaceAmount, in.HardStop = m.Budget.BudgetTokens, m.Budget.PaceAmount, m.Budget.HardStop
			if in.PaceUnit == "" {
				in.PaceUnit = m.Budget.PaceUnit
			}
			if in.PaceWindow == "" {
				in.PaceWindow = m.Budget.PaceWindow
			}
		}
		if body.BudgetTokens != nil {
			in.BudgetTokens = *body.BudgetTokens
		}
		if body.PaceAmount != nil {
			in.PaceAmount = *body.PaceAmount
		}
		if body.HardStop != nil {
			in.HardStop = *body.HardStop
		}
		if body.HardStop != nil && *body.HardStop && budget == 0 && in.BudgetTokens == 0 {
			return errors.New("a hard stop requires a budget")
		}
		if err := in.clean(budget); err != nil {
			return err
		}
		m.BudgetUSD, m.DeadlineAt = budget, deadline
		if err := a.store.SetLimits(m, in); err != nil {
			return err
		}
		// A raised budget is told about again when its marks are reached.
		fresh, err := a.store.budget(m, time.Now())
		if err != nil {
			return err
		}
		marks := 0
		for bit, at := range []int{50, 80, 100} {
			if fresh.Measured && fresh.UsedPercent >= at {
				marks |= 1 << bit
			}
		}
		if err := a.store.setBudgetMarks(m.ID, marks, fresh.paceNotified); err != nil {
			return err
		}
		m.Budget = fresh
		if err := a.store.AddEvent(m, "limit", body.actor, "Operator changed the limits. "+limitsText(m)+" "+m.Budget.Line, false); err != nil {
			return err
		}
		// A hard stop the mission is already past holds now, not at the
		// next watch pass.
		if m.Status == statusRunning && m.Budget.HardStop && m.Budget.Over {
			return a.hold(app, m, "budget", "The budget is used up. "+m.Budget.Line)
		}
		if m.Status == statusRunning {
			a.tell(app, m, m.LeadAgentID, "the operator changed the limits. "+limitsText(m)+" "+m.Budget.Line)
		}
	case "stop":
		return a.end(app, m, statusFailed, 0, strings.TrimSpace("Stopped by the operator. "+body.Text))
	case "cancel":
		return a.end(app, m, statusCancelled, 0, strings.TrimSpace("Cancelled by the operator. "+body.Text))
	default:
		return errors.New("action must be pause, resume, answer, limits, stop or cancel")
	}
	return nil
}

type controlBody struct {
	actor        int64
	QuestionID   int64    `json:"question_id"`
	MaxAgents    *int     `json:"max_agents"`
	Text         string   `json:"text"`
	BudgetUSD    *float64 `json:"budget_usd"`
	BudgetTokens *int64   `json:"budget_tokens"`
	PaceAmount   *float64 `json:"pace_amount"`
	PaceUnit     string   `json:"pace_unit"`
	PaceWindow   string   `json:"pace_window"`
	HardStop     *bool    `json:"hard_stop"`
	AddHours     float64  `json:"add_hours"`
	Check        int      `json:"check"`
	Percent      *int     `json:"percent"`
	Reason       string   `json:"reason"`
}

// overLimit says why a mission cannot run, if a limit is already reached.
func (a *App) overLimit(app *sdk.AppCtx, m *Mission) error {
	if m.Budget != nil && m.Budget.HardStop && m.Budget.Over {
		return errors.New("the budget is used up; raise or remove the limit before resuming")
	}
	if at, err := time.Parse(time.RFC3339, m.DeadlineAt); err == nil && !time.Now().UTC().Before(at) {
		return errors.New("the deadline has passed; add time before resuming")
	}
	if m.MaxAgents > 0 {
		team, err := a.team(app, m)
		if err != nil {
			return err
		}
		if specialistCount(team) > m.MaxAgents {
			return errors.New("team exceeds the specialist limit")
		}
	}
	return nil
}
