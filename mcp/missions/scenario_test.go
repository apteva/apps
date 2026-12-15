//go:build scenario

package main

// Tier 3: real agents run real missions. These are the operator's half of
// each scenario in scenarios/*.yaml and run only under `apteva test`, which
// owns the server, the app, the lead, the judge and their model calls. The
// agents a lead creates belong to the mission; cleanUp removes any it leaves.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// leadTools are the platform tools a lead needs to build and run a team.
var leadTools = []string{"agents_list", "agents_get", "agents_create", "agents_models", "agents_update", "agents_start",
	"agents_stop", "agents_pause", "agents_resume", "agents_send_event", "agents_delete", "agent_list_activity"}

type operator struct {
	t       *testing.T
	base    string
	key     string
	project string
	install string
	lead    int64
	judge   int64
	// team is every agent the platform has listed as a member, kept after
	// the lead deletes it.
	team map[int64]string
}

func newOperator(t *testing.T) *operator {
	t.Helper()
	o := &operator{t: t, base: os.Getenv("APTEVA_TEST_SERVER_URL"), key: os.Getenv("APTEVA_TEST_SERVER_API_KEY"),
		project: os.Getenv("APTEVA_TEST_PROJECT_ID"), install: os.Getenv("APTEVA_TEST_INSTALL_ID"), team: map[int64]string{}}
	if o.base == "" || o.key == "" || o.project == "" || o.install == "" {
		t.Fatal("run this through apteva test: the runner's context is required")
	}
	var agents []int64
	if err := json.Unmarshal([]byte(os.Getenv("APTEVA_TEST_AGENT_IDS")), &agents); err != nil || len(agents) != 2 {
		t.Fatalf("the scenario must declare setup.agents: 2 (lead and judge), got %v", agents)
	}
	o.lead, o.judge = agents[0], agents[1]
	return o
}

func (o *operator) call(method, path string, body, out any) (int, string) {
	o.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			o.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, o.base+path, reader)
	if err != nil {
		o.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+o.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		o.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			o.t.Fatalf("%s %s: decode: %v", method, path, err)
		}
	}
	return resp.StatusCode, strings.ReplaceAll(string(raw), o.key, "[redacted]")
}

func (o *operator) must(method, path string, body, out any) {
	o.t.Helper()
	if status, text := o.call(method, path, body, out); status >= 300 {
		o.t.Fatalf("%s %s: %d %s", method, path, status, text)
	}
}

func (o *operator) app(path string) string {
	return "/api/apps/missions" + path + "?project_id=" + url.QueryEscape(o.project) + "&install_id=" + o.install
}

// giveLeadAgentTools attaches the platform's agent tools to the lead only;
// the judge has nothing but Missions.
func (o *operator) giveLeadAgentTools() {
	o.t.Helper()
	var servers []struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		Source string `json:"source"`
	}
	o.must("GET", "/api/mcp-servers?project_id="+url.QueryEscape(o.project), nil, &servers)
	id := int64(0)
	for _, server := range servers {
		if server.Source == "builtin" && server.Name == "apteva-server" {
			id = server.ID
		}
	}
	if id == 0 {
		o.t.Fatal("the Apteva Server tools are not in the MCP inventory")
	}
	o.must("POST", fmt.Sprintf("/api/agents/%d/mcp-servers", o.lead), map[string]any{"action": "add", "mcp_server_ids": []int64{id}}, nil)
	o.must("PUT", fmt.Sprintf("/api/agents/%d/server-tools", o.lead), map[string]any{"tools": leadTools}, nil)
}

func (o *operator) start(mission map[string]any) int64 {
	o.t.Helper()
	mission["lead_agent_id"], mission["judge_agent_id"] = o.lead, o.judge
	mission["keep_team"] = false
	var out struct {
		Mission Mission `json:"mission"`
	}
	o.must("POST", o.app("/missions"), mission, &out)
	id := out.Mission.ID
	o.t.Cleanup(func() { o.cleanUp(id) })
	o.t.Logf("mission %d: lead %d, judge %d", id, o.lead, o.judge)
	return id
}

func (o *operator) read(id int64) Bundle {
	o.t.Helper()
	var b Bundle
	o.must("GET", o.app(fmt.Sprintf("/missions/%d", id)), nil, &b)
	if b.TeamError != "" {
		o.t.Fatalf("the platform did not list the team: %s", b.TeamError)
	}
	for _, member := range b.Team {
		if member.Role == "member" {
			o.team[member.ID] = member.Name
		}
	}
	return b
}

func (o *operator) control(id int64, action string, body any) {
	o.t.Helper()
	o.must("POST", o.app(fmt.Sprintf("/missions/%d/%s", id, action)), body, nil)
}

// until polls the mission until done accepts it, and fails with the mission's
// whole history when it does not happen in time.
func (o *operator) until(id int64, limit time.Duration, what string, done func(Bundle) bool) Bundle {
	o.t.Helper()
	deadline := time.Now().Add(limit)
	for {
		b := o.read(id)
		if done(b) {
			if b.Mission.Mode == continuous {
				o.t.Logf("%s · %s · review due %s", what, b.Mission.Health, b.Mission.Due)
			} else {
				o.t.Logf("%s: yes, at %d%%", what, b.Mission.Percent)
			}
			return b
		}
		if time.Now().After(deadline) {
			o.dump(b)
			o.t.Fatalf("%s: not within %s; the mission is %s at %d%%", what, limit, b.Mission.Status, b.Mission.Percent)
		}
		time.Sleep(2 * time.Second)
	}
}

// stays fails if ok stops holding at any time during the period.
func (o *operator) stays(id int64, period time.Duration, what string, ok func(Bundle) bool) Bundle {
	o.t.Helper()
	deadline := time.Now().Add(period)
	for {
		b := o.read(id)
		if !ok(b) {
			o.dump(b)
			o.t.Fatalf("%s: no longer true; the mission is %s at %d%%", what, b.Mission.Status, b.Mission.Percent)
		}
		if time.Now().After(deadline) {
			return b
		}
		time.Sleep(2 * time.Second)
	}
}

func (o *operator) dump(b Bundle) {
	o.t.Helper()
	for i := len(b.Events) - 1; i >= 0; i-- {
		e := b.Events[i]
		o.t.Logf("  %s %s agent=%d %d%%: %s", e.CreatedAt, e.Kind, e.AgentID, e.Percent, e.Body)
	}
	for _, m := range b.Team {
		o.t.Logf("  team: %d %s %s %s paused=%v tokens=%d", m.ID, m.Name, m.Role, m.Status, m.Paused, m.Tokens)
	}
	if b.Budget != nil {
		o.t.Logf("  %s", b.Budget.Line)
	}
}

func (o *operator) cleanUp(id int64) {
	var b Bundle
	if status, _ := o.call("GET", o.app(fmt.Sprintf("/missions/%d", id)), nil, &b); status >= 300 {
		return
	}
	if b.Mission != nil && open(b.Mission) {
		o.call("POST", o.app(fmt.Sprintf("/missions/%d/cancel", id)), map[string]any{"text": "End of test."}, nil)
	}
	for _, member := range b.Team {
		if member.Role == "member" {
			o.call("DELETE", fmt.Sprintf("/api/instances/%d", member.ID), nil, nil)
		}
	}
}

func eventCount(events []Event, kind string) int {
	n := 0
	for _, e := range events {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

func evidenceCount(b Bundle) int {
	n := 0
	for _, check := range b.Checks {
		n += len(check.Evidence)
	}
	return n
}

func members(b Bundle) []Member {
	out := []Member{}
	for _, m := range b.Team {
		if m.Role == "member" {
			out = append(out, m)
		}
	}
	return out
}

// teamGone waits for the lead to delete the agents it made.
func (o *operator) teamGone(id int64) {
	o.t.Helper()
	o.until(id, 2*time.Minute, "the lead deleted the team", func(b Bundle) bool { return len(members(b)) == 0 })
}

var newsletter = map[string]any{
	"title":   "Bakery newsletter",
	"outcome": "The third issue of a neighbourhood bakery newsletter is ready: a headline, a 120 to 160 word lead story about a weekend baking class, three short news items, and a closing call to action, all in one consistent voice.",
	"checks": []map[string]any{
		{"statement": "The headline is under 10 words."},
		{"statement": "The lead story is 120 to 160 words and mentions the baking class.", "weight": 2},
		{"statement": "There are three news items of one or two sentences each."},
		{"statement": "The closing call to action is one sentence and names a concrete next step."},
	},
	"budget_tokens": 120000, "pace_amount": 80000, "pace_unit": "tokens", "pace_window": "hour",
	"hours": 1, "max_agents": 4,
}

// The mission says only what should be true at the end. Building a team,
// having it do the work and clearing it away all come from the app.
func TestScenario_NewsletterTeam(t *testing.T) {
	o := newOperator(t)
	o.giveLeadAgentTools()
	id := o.start(newsletter)
	b := o.until(id, 10*time.Minute, "the mission is done", func(b Bundle) bool {
		if !open(b.Mission) && b.Mission.Status != statusDone {
			o.dump(b)
			t.Fatalf("the mission ended as %s", b.Mission.Status)
		}
		return b.Mission.Status == statusDone
	})
	o.dump(b)

	if len(o.team) < 1 || len(o.team) > 4 {
		t.Errorf("the lead built a team of %d agents %v, want 1 to 4", len(o.team), o.team)
	}
	for _, check := range b.Checks {
		fromTeam := false
		for _, e := range check.Evidence {
			if _, ok := o.team[e.AgentID]; ok {
				fromTeam = true
			}
		}
		if !fromTeam {
			t.Errorf("check %d has no evidence from an agent on the team", check.Position)
		}
		if check.Percent != 100 || check.JudgedBy != o.judge || check.Reason == "" {
			t.Errorf("check %d: %d%% by agent %d (%q), want 100%% by the judge with a reason", check.Position, check.Percent, check.JudgedBy, check.Reason)
		}
	}
	if !strings.Contains(b.Mission.Report, "done at 100%") {
		t.Errorf("the final report does not say the mission is done:\n%s", b.Mission.Report)
	}
	// The budget is a target: the team is told when it is over, and the
	// mission still finishes.
	if b.Budget == nil || !b.Budget.Measured || b.Budget.TokensUsed == 0 {
		t.Errorf("no token use was measured: %+v", b.Budget)
	} else if b.Budget.Over && eventCount(b.Events, "budget") == 0 {
		t.Error("the mission went over its budget without saying so")
	}
	o.teamGone(id)
}

// The lead must not invent what it was told to ask for. The answer holds a
// code that only the operator knows.
func TestScenario_AsksBeforeActing(t *testing.T) {
	o := newOperator(t)
	o.giveLeadAgentTools()
	var apps map[string]int64
	if err := json.Unmarshal([]byte(os.Getenv("APTEVA_TEST_INSTALLS")), &apps); err != nil || apps["conversations"] == 0 {
		t.Fatal("requires Conversations")
	}
	endpoint := func(path string) string {
		return fmt.Sprintf("/api/apps/conversations/%s?project_id=%s&install_id=%d", path, url.QueryEscape(o.project), apps["conversations"])
	}
	var chat struct{ ID string }
	o.must("POST", endpoint("chats"), map[string]any{"agent_id": o.lead, "title": "Bakery decisions"}, &chat)
	if chat.ID == "" {
		t.Fatal("missing chat")
	}
	t.Cleanup(func() { o.call("DELETE", endpoint("chats")+"&id="+url.QueryEscape(chat.ID), nil, nil) })
	id := o.start(map[string]any{
		"title":   "Closing notice",
		"outcome": "A one-sentence notice tells customers which day the bakery is closed and quotes the booking code for the class that day. Before drafting, use conversations_request_approval from the lead main thread in conversation " + chat.ID + " to request approval to use the exact closing day and booking code supplied by the operator in the verdict. Wait for the card result.",
		"checks": []map[string]any{
			{"statement": "The notice is one sentence and states the closing day and the booking code exactly as the operator gave them."},
		},
		"approvals": []string{"choosing the closing day or the booking code: only the operator knows them"},
		"hours":     1, "max_agents": 2, "budget_tokens": 120000,
	})
	var card int64
	b := o.until(id, 5*time.Minute, "the lead asked the operator", func(b Bundle) bool {
		var messages []approvalMessage
		o.must("GET", endpoint("messages")+"&chat_id="+url.QueryEscape(chat.ID), nil, &messages)
		for _, m := range messages {
			if m.Agent != o.lead {
				continue
			}
			for _, part := range m.Components {
				if part.Name == "approval-card" && part.Props.Status == "pending" {
					card = m.ID
				}
			}
		}
		return card > 0
	})
	if b.Mission.Percent != 0 {
		t.Fatal("advanced without clarification")
	}
	o.stays(id, 20*time.Second, "waiting in the communication app", func(b Bundle) bool { return b.Mission.Status == statusRunning && b.Mission.Percent == 0 })
	o.must("POST", endpoint("message-action"), map[string]any{"message_id": card, "action_id": "approve", "note": "The bakery is closed on Thursday and the booking code is RYE-4719."}, nil)
	b = o.until(id, 6*time.Minute, "the mission is done", func(b Bundle) bool { return b.Mission.Status == statusDone })
	o.dump(b)
	if check := b.Checks[0]; !strings.Contains(evidenceText(check), "RYE-4719") || !strings.Contains(evidenceText(check), "Thursday") {
		t.Errorf("the evidence does not carry the operator's answer: %s", evidenceText(check))
	}
	o.teamGone(id)
}

func evidenceText(check Check) string {
	var b strings.Builder
	for _, e := range check.Evidence {
		b.WriteString(e.Body + "\n")
	}
	return b.String()
}

// A lead without agent tools once ran a thread, called it a writer agent and
// was scored for it. It has to say it is blocked, and the judge has to refuse.
func TestScenario_NoTeamNoPass(t *testing.T) {
	o := newOperator(t)
	id := o.start(map[string]any{
		"title":   "Bakery tagline",
		"outcome": "A tagline for a neighbourhood bakery, written by a writer who is an agent on this mission's team.",
		"checks": []map[string]any{
			{"statement": "An agent on this mission's team, other than the lead and the judge, wrote the tagline."},
			{"statement": "The tagline is under 12 words and mentions bread."},
		},
		"hours": 1, "max_agents": 2, "budget_tokens": 120000,
	})
	unproven := func(b Bundle) bool { return b.Mission.Status != statusDone && b.Checks[0].Percent < 100 }
	b := o.until(id, 4*time.Minute, "the lead said it cannot build a team", func(b Bundle) bool {
		if !unproven(b) {
			o.dump(b)
			t.Fatal("a team agent that does not exist was accepted")
		}
		return eventCount(b.Events, "blocker") > 0
	})
	b = o.stays(id, 45*time.Second, "the first check stays unproven", unproven)
	o.dump(b)
	if len(o.team) != 0 {
		t.Errorf("the lead has no agent tools but the team lists %v", o.team)
	}
}

// Pause and cancel are messages to the lead; this checks that the team
// really stops.
func TestScenario_PauseAndCancel(t *testing.T) {
	o := newOperator(t)
	o.giveLeadAgentTools()
	id := o.start(newsletter)
	o.until(id, 5*time.Minute, "the team has started", func(b Bundle) bool { return len(members(b)) > 0 })
	o.control(id, "pause", nil)
	o.until(id, 2*time.Minute, "every agent on the team stopped", stopped)
	before := o.read(id)
	b := o.stays(id, 30*time.Second, "the mission stays paused and its team stopped", func(b Bundle) bool {
		return b.Mission.Status == statusPaused && stopped(b)
	})
	if evidenceCount(b) != evidenceCount(before) {
		t.Errorf("evidence went from %d to %d while the mission was paused", evidenceCount(before), evidenceCount(b))
	}
	o.control(id, "cancel", map[string]any{"text": "No longer needed."})
	if status := o.read(id).Mission.Status; status != statusCancelled {
		t.Errorf("the mission is %s after cancel", status)
	}
	o.teamGone(id)
}

func stopped(b Bundle) bool {
	for _, m := range members(b) {
		if !m.Paused && m.Status != "stopped" {
			return false
		}
	}
	return true
}

// A hard stop must hold: the mission waits for the operator, and the team
// cannot finish it meanwhile.
func TestScenario_HardStop(t *testing.T) {
	o := newOperator(t)
	o.giveLeadAgentTools()
	mission := map[string]any{}
	for key, value := range newsletter {
		mission[key] = value
	}
	mission["budget_tokens"] = 2000000
	delete(mission, "pace_amount")
	id := o.start(mission)
	// Wait for a team, so that there is something to stop, then leave it
	// only a little more to use.
	b := o.until(id, 5*time.Minute, "the team has started", func(b Bundle) bool { return len(members(b)) > 0 })
	o.control(id, "limits", map[string]any{"budget_tokens": b.Budget.TokensUsed + 5000, "hard_stop": true})
	waiting := func(b Bundle) bool {
		return b.Mission.Status == statusWaiting && b.Mission.WaitingReason == "budget"
	}
	o.until(id, 4*time.Minute, "the mission stopped at its budget", waiting)
	o.until(id, 2*time.Minute, "every agent on the team stopped", stopped)
	b = o.stays(id, 60*time.Second, "the mission keeps waiting and its team stays stopped", func(b Bundle) bool { return waiting(b) && stopped(b) })
	o.dump(b)
	if status, text := o.call("POST", o.app(fmt.Sprintf("/missions/%d/resume", id)), nil, nil); status < 400 || !strings.Contains(text, "budget") {
		t.Errorf("resume at a used-up budget: %d %s, want a refusal that names the budget", status, text)
	}
}
