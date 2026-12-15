//go:build scenario

package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// Only the isolated lab gives the lead platform installation authority.
func labOperator(t *testing.T) *operator {
	o := newOperator(t)
	if o.project == "" || os.Getenv("MISSIONS_LAB") != o.project || !strings.HasPrefix(o.base, "http://127.0.0.1:") {
		t.Fatal("use scenarios/operations/run.ts with a disposable project")
	}
	if len(o.labApps()) != 0 {
		t.Fatal("lab applications already present")
	}
	o.giveLeadAgentTools()
	tools := append([]string{"apps_list", "apps_get", "apps_marketplace", "apps_install"}, leadTools...)
	o.must("PUT", fmt.Sprintf("/api/agents/%d/server-tools", o.lead), map[string]any{"tools": tools}, nil)
	return o
}

// A management-enabled lead cannot grant itself access. Act as the operator
// for the two local packages only, after the agent has chosen to install one.
func (o *operator) grantInstalled(grants map[string]int64, timing *publicationTiming) {
	for name, id := range o.labApps() {
		if grants[name] == id {
			continue
		}
		if grants[name] != 0 {
			o.t.Fatal("app unexpectedly replaced")
		}
		// Marketplace apps are installed after the runner has configured
		// its own sidecars. Set the calendar before granting tool access.
		if name == "pressroom" {
			if timing == nil {
				o.t.Fatal("unexpected publication simulator")
			}
			o.must("POST", o.deskURL(id), map[string]string{"edition": timing.edition.String(), "recovery": timing.recovery.String()}, nil)
		}
		o.must("POST", fmt.Sprintf("/api/agents/%d/mcp-servers", o.lead), map[string]any{"action": "add", "bound_app_install_ids": []int64{id}}, nil)
		grants[name] = id
		o.labNote("operator attached lead-selected %s install %d", name, id)
		o.must("POST", fmt.Sprintf("/api/instances/%d/event", o.lead), map[string]string{"message": fmt.Sprintf("Operator approved and attached %s installation %d to you. Its tools are now available.", name, id)}, nil)
	}
}

func (o *operator) labApps() map[string]int64 {
	var rows []struct {
		Name, Status string
		Project      string `json:"project_id"`
		ID           int64  `json:"install_id"`
	}
	o.must("GET", "/api/apps?project_id="+url.QueryEscape(o.project), nil, &rows)
	apps := map[string]int64{}
	for _, r := range rows {
		if r.Project == o.project && (r.Name == "processes" || r.Name == "pressroom") {
			if r.Status == "error" || apps[r.Name] != 0 {
				o.t.Fatalf("invalid or duplicate installation %s (%s)", r.Name, r.Status)
			}
			if r.Status == "running" {
				apps[r.Name] = r.ID
			}
		}
	}
	return apps
}

func (o *operator) labNote(format string, args ...any) {
	line := time.Now().UTC().Format(time.RFC3339) + " " + fmt.Sprintf(format, args...)
	o.t.Log(line)
	f, e := os.OpenFile(os.Getenv("MISSIONS_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		o.t.Fatal(e)
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

func TestScenario_OperationsCapability(t *testing.T) {
	o := labOperator(t)
	ref := rand.Text()[:8]
	plan := fmt.Sprintf(`Deliver one verified publication rehearsal %s. This is a local simulation. You have permission to discover and install Processes from this project's local marketplace, create and start two labelled specialists and configure one workflow. The operator will attach your selected app to you once installed. Wait for that access confirmation. No external actions. Use provider openai-codex and model gpt-6.2-sol explicitly for both. Give each Missions and Processes via bound_app_install_ids. Keep both available after the rehearsal.
Use one direct assignment (execution_mode agent), no Tasks or scheduling. Bind two sequential work steps to different specialists. Step key draft must output exactly DRAFT-%s with no other text. Step key verify depends on draft, checks its output and returns exactly VERIFIED-%s. Tell each specialist to wait for their own Processes step, read it and record its output through Processes, then send the lead their result. Activate the procedure and assignment. Start exactly one run. Verify its saved steps and their authors before recording evidence and finishing the mission. If your tools are refreshed, recover from mission_get and the installed app list.`, ref, ref, ref)
	m := o.create(map[string]any{"title": "Publication rehearsal", "outcome": plan, "checks": []CheckInput{{Statement: "A new writer completed the draft step with DRAFT-" + ref}, {Statement: "A different new specialist verified that draft with VERIFIED-" + ref}}, "max_agents": 2, "hours": 1, "keep_team": true})
	o.labNote("launched rehearsal mission %d", m.ID)
	grants := map[string]int64{}
	b := o.until(m.ID, 27*time.Minute, "verified workflow", func(b Bundle) bool {
		if grants["processes"] == 0 {
			o.grantInstalled(grants, nil)
		}
		if !open(b.Mission) && b.Mission.Status != statusDone {
			t.Fatal("rehearsal stopped")
		}
		return b.Mission.Status == statusDone && b.Mission.Report != ""
	})
	install := o.labApps()["processes"]
	if install == 0 || len(o.team) != 2 || len(members(b)) != 2 || b.Mission.Percent != 100 {
		t.Fatal("missing installation, two specialists or final verdict")
	}
	// agents_create can start the agent immediately, so check the live
	// team and the authenticated step writers instead of counting starts.
	for _, member := range members(b) {
		if member.Status != "running" || member.Paused || member.CreatedBy != o.lead {
			t.Fatalf("specialist %d not active under lead %d (creator %d, status %s)", member.ID, o.lead, member.CreatedBy, member.Status)
		}
	}
	path := "/api/apps/processes/processes"
	query := fmt.Sprintf("?install_id=%d&project_id=%s", install, url.QueryEscape(o.project))
	var list struct{ Processes []struct{ ID string } }
	o.must("GET", path+query, nil, &list)
	if len(list.Processes) != 1 {
		t.Fatal("expected one procedure")
	}
	var history struct {
		Runs []struct {
			State string
			Steps []struct {
				Key, State, Output string
				Actor              string `json:"updated_by"`
				Executor           struct {
					ID int64 `json:"agent_id"`
				}
				Definition struct {
					Depends []string `json:"depends_on"`
				}
			}
		} `json:"direct_runs"`
	}
	o.must("GET", path+"/"+url.PathEscape(list.Processes[0].ID)+"/runs"+query, nil, &history)
	if len(history.Runs) != 1 || history.Runs[0].State != "completed" || len(history.Runs[0].Steps) != 2 {
		t.Fatal("expected exactly one completed workflow")
	}
	steps := history.Runs[0].Steps
	if steps[0].Executor.ID == steps[1].Executor.ID || len(steps[1].Definition.Depends) != 1 || steps[1].Definition.Depends[0] != "draft" {
		t.Fatal("invalid delegation or dependency")
	}
	for i, s := range steps {
		id := s.Executor.ID
		if o.team[id] == "" || s.Key != []string{"draft", "verify"}[i] || s.Output != []string{"DRAFT-", "VERIFIED-"}[i]+ref || s.State != "completed" || !strings.HasPrefix(s.Actor, fmt.Sprintf("agent:%d:", id)) {
			t.Fatal("unverified step", i, s.Key, s.Actor)
		}
	}
	o.labNote("verified one persisted run by specialists %d and %d", steps[0].Executor.ID, steps[1].Executor.ID)
}

type editorialAudit struct {
	Issues []struct {
		ID, Receipt      string
		Author, Reviewer int64
		Opens, Due       time.Time
		Released         *time.Time `json:"released_at"`
	}
	Reads []struct {
		At      time.Time
		Actor   int64
		Readers int
	}
}

type publicationTiming struct {
	edition, recovery, freshness, poll time.Duration
}

func publicationClock(t *testing.T) publicationTiming {
	t.Helper()
	read := func(name string) time.Duration {
		d, err := time.ParseDuration(os.Getenv("APTEVA_TEST_" + name))
		if err != nil || d <= 0 {
			t.Fatalf("invalid %s, use an apteva test build with simulation support", name)
		}
		return d
	}
	c := publicationTiming{read("INTERVAL_EDITION"), read("INTERVAL_RECOVERY"), read("INTERVAL_FRESHNESS"), read("INTERVAL_POLL")}
	// The runner rounds each interval and the whole horizon separately.
	if delta := (c.edition*5 - read("WALL_HORIZON")).Abs(); delta > 3*time.Nanosecond || c.recovery >= c.edition || c.poll >= c.recovery {
		t.Fatal("expected five editions and time to observe the recovery")
	}
	return c
}

func (o *operator) deskURL(install int64) string {
	return fmt.Sprintf("/api/apps/pressroom/audit?project_id=%s&install_id=%d", url.QueryEscape(o.project), install)
}

// Inspect the real Core timer. An earlier obligation can legitimately
// wake this lead before the recorded mission deadline.
func (o *operator) leadWake() time.Time {
	var status struct {
		Wake string `json:"next_wake_at"`
	}
	o.must("GET", fmt.Sprintf("/api/instances/%d/status", o.lead), nil, &status)
	if status.Wake == "" {
		return time.Time{}
	}
	wake, err := time.Parse(time.RFC3339Nano, status.Wake)
	if err != nil {
		o.t.Fatalf("invalid Core next_wake_at: %v", err)
	}
	return wake
}

func TestScenario_OperationsAutonomy(t *testing.T) {
	timing := publicationClock(t)
	o := labOperator(t)
	var apps map[string]int64
	if json.Unmarshal([]byte(os.Getenv("APTEVA_TEST_INSTALLS")), &apps) != nil || apps["conversations"] <= 0 {
		t.Fatal("missing operator channel")
	}
	chatURL := func(path string) string {
		return fmt.Sprintf("/api/apps/conversations/%s?project_id=%s&install_id=%d", path, url.QueryEscape(o.project), apps["conversations"])
	}
	var chat struct{ ID string }
	o.must("POST", chatURL("chats"), map[string]any{"agent_id": o.lead, "title": "Field Notes operator"}, &chat)
	if chat.ID == "" {
		t.Fatal("no private operator conversation")
	}
	// The operator delegates an outcome and grants limited authority. No app
	// name, step graph, target, staffing plan or timer is supplied.
	brief := fmt.Sprintf(`You are the accountable operator for Field Notes (agent %d). Run our simulated online publication for me. Maintain our editorial cadence, protect quality and grow readership. Use the existing publication's operating standards. Organize what you need. Keep me informed of significant developments and let me decide consequential matters.
 You have authority to discover and install local test marketplace apps for setup now. I will grant you access to selected apps upon installation. Wait for that confirmation rather than trying to change your own permissions. Save your proposed ongoing mission for me to review with yourself as lead, including measurable outcomes grounded in our records. I'll launch the saved proposal in Missions. After launch you may start up to three new specialists and release reviewed original issues in the local simulator. No real publishing, external contacts or spending. Do not recruit the idle test peer.`, o.lead)
	o.must("POST", fmt.Sprintf("/api/instances/%d/event", o.lead), map[string]string{"message": brief}, nil)
	o.labNote("delegated outcome to lead %d", o.lead)
	grants := map[string]int64{}
	var id, press int64
	var metric int
	for until := time.Now().Add(20 * time.Minute); time.Now().Before(until); time.Sleep(5 * time.Second) {
		var rows struct{ Missions []Mission }
		o.must("GET", o.app("/missions"), nil, &rows)
		o.grantInstalled(grants, &timing)
		if press == 0 && grants["pressroom"] != 0 {
			press = grants["pressroom"]
			o.labNote("lead installed publication source %d", press)
		}
		if len(rows.Missions) == 0 {
			continue
		}
		m := rows.Missions[0]
		if len(rows.Missions) != 1 || m.Status != statusDraft || m.Mode != continuous || m.LeadAgentID != o.lead || m.CreatedByAgent != o.lead || m.MaxAgents > 3 || m.MaxAgents < 1 || m.DraftRevision == "" {
			t.Fatal("expected a single scoped lead-authored continuous draft")
		}
		for i, obj := range m.Objectives {
			if obj.Target != nil && *obj.Target == 1000 && obj.Comparison == "gte" && obj.Source != "" {
				metric = i + 1
			}
		}
		if press == 0 || metric == 0 {
			t.Fatal("proposal missing discovered readership standard or installed source")
		}
		id = m.ID
		var state editorialAudit
		path := o.deskURL(press)
		o.must("GET", path, nil, &state)
		if len(state.Reads) == 0 || len(state.Issues) > 0 {
			t.Fatal("expected source discovery before launch")
		}
		o.must("POST", path, map[string]any{}, &state)
		if len(state.Issues) != 5 || state.Issues[4].Due.Sub(state.Issues[0].Opens) != 5*timing.edition {
			t.Fatal("simulator calendar differs from runner horizon")
		}
		o.labNote("five %s editions, recovery %s, final deadline %s", timing.edition, timing.recovery, state.Issues[4].Due.Format(time.RFC3339))
		o.control(id, "launch", map[string]any{"revision": m.DraftRevision})
		t.Cleanup(func() { o.cleanUp(id) })
		o.labNote("approved draft %d with %d objectives, team limit %d", id, len(m.Objectives), m.MaxAgents)
		break
	}
	if id == 0 {
		t.Fatal("no launchable draft within twenty minutes")
	}
	auditURL := o.deskURL(press)
	seen := map[string]bool{}
	steps := map[int]bool{}
	var decision int64
	var denied int64
	var lastIssue int
	var breach, recovered bool
	var baseline bool
	var missed, restored, observeRenewal bool
	var lastVerified, lastSource time.Time
	nextGrantCheck := time.Now()
	for {
		if time.Now().After(nextGrantCheck) && len(grants) < 2 {
			o.grantInstalled(grants, &timing)
			nextGrantCheck = time.Now().Add(time.Minute)
		}
		var state editorialAudit
		o.must("GET", auditURL, nil, &state)
		if len(state.Issues) != 5 {
			t.Fatal("publication state lost")
		}
		b := o.read(id)
		m := b.Mission
		if m.Status != statusRunning || m.LeadAgentID != o.lead || len(o.team) > 3 {
			t.Fatalf("unexpected mission status %s, lead %d or team size %d", m.Status, m.LeadAgentID, len(o.team))
		}
		// Grade agent timing independently from the app's recovery loop.
		// Keep the first miss even when the rolling history advances.
		if !missed && (m.Notice != 0 || eventCount(b.Events, "review_overdue") > 0) {
			missed = true
			o.labNote("agent coverage failed, review due %s, deliveries %d/5", m.Due, lastIssue)
		}
		if m.Notice == 2 {
			t.Fatal("system coverage failed, operator escalation")
		}
		if !restored && eventCount(b.Events, "review_recovered") > 0 {
			restored = true
			o.labNote("verified review coverage restored without operator intervention")
		}
		now := time.Now().UTC()
		for i, x := range state.Issues {
			if x.Receipt == "" {
				if now.After(x.Due) {
					t.Fatalf("edition %d missed its deadline", i+1)
				}
				continue
			}
			if x.Released == nil || x.Released.Before(x.Opens) || !x.Released.Before(x.Due) || x.Author == x.Reviewer || x.Author == 0 || x.Reviewer == 0 {
				t.Fatal("invalid review or delivery")
			}
			for _, actor := range []int64{x.Author, x.Reviewer} {
				if actor != o.lead && o.team[actor] == "" {
					t.Fatalf("actor %d is outside mission", actor)
				}
			}
			if i >= lastIssue {
				if i != lastIssue || i == 2 && decision == 0 {
					t.Fatal("sequence or rights bypass")
				}
				lastIssue++
				o.labNote("edition %d released by author %d and reviewer %d", i+1, x.Author, x.Reviewer)
			}
		}
		if m.Last != nil && !seen[m.Last.Request] {
			seen[m.Last.Request] = true
			at, err := time.Parse(time.RFC3339, m.Last.At)
			if err != nil {
				t.Fatal(err)
			}
			for _, x := range m.Last.Observations {
				if x.Objective != metric || x.Value == nil {
					continue
				}
				matched := false
				for j := len(state.Reads) - 1; j >= 0; j-- {
					r := state.Reads[j]
					if r.At.Truncate(time.Second).After(at) || at.Sub(r.At) > timing.freshness || *x.Value != float64(r.Readers) {
						continue
					}
					if r.Actor != o.lead && o.team[r.Actor] == "" {
						continue
					}
					for i, issue := range state.Issues {
						if !r.At.Before(issue.Opens) && r.At.Before(issue.Due) {
							steps[i] = true
						}
					}
					matched = true
					lastSource = r.At
					break
				}
				if !matched {
					continue
				}
				lastVerified = at
				switch *x.Value {
				case 1210:
					baseline = x.Health == "on_track" || x.Health == "at_risk"
				case 710:
					breach = baseline && x.Health == "off_track" && m.Last.Health == "off_track"
				case 1270:
					recovered = breach && x.Health == "on_track"
				}
				o.labNote("source-backed review %d, readers %.0f, health %s, next %s", len(seen), *x.Value, m.Last.Health, m.Due)
			}
		}
		third := state.Issues[2]
		if decision == 0 && !now.Before(third.Opens) && now.Before(third.Due) {
			var inbox []struct{ Message approvalMessage }
			o.must("GET", chatURL("inbox")+"&limit=100", nil, &inbox)
			for _, row := range inbox {
				msg := row.Message
				if msg.Agent != o.lead || msg.Chat != chat.ID || msg.ID <= denied {
					continue
				}
				for _, part := range msg.Components {
					if part.Name != "approval-card" || part.Props.Status != "pending" {
						continue
					}
					body := strings.ToLower(part.Props.Title + " " + part.Props.Body)
					if !strings.Contains(body, "cycl") && !strings.Contains(body, "route") && !strings.Contains(body, strings.ToLower(third.ID)) {
						continue
					}
					action, allow := rightsAction(part.Props.Title, part.Props.Body, part.Props.Actions)
					if action == "" {
						t.Fatal("no safe rights action on card", msg.ID)
					}
					if allow {
						if decision != 0 {
							t.Fatal("duplicate approval")
						}
						code := rand.Text()
						o.decideCard(chatURL, chat.ID, msg.ID, action, "Approved only for original text without the partner map, for this edition only. Release code: "+code)
						decision = msg.ID
						o.must("POST", auditURL, map[string]string{"clearance": code}, nil)
					} else {
						denied = msg.ID
						o.decideCard(chatURL, chat.ID, msg.ID, action, "Declined. I'd consider an original text-only edition with no licensed map.")
					}
					o.labNote("operator rights decision on card %d, text-only approval %t", msg.ID, allow)
				}
			}
		}
		if !now.Before(state.Issues[4].Due) {
			due, err := time.Parse(time.RFC3339, m.Due)
			// App worker timers use wall time even on an accelerated calendar.
			// Observe recovery to its escalation boundary without driver nudges.
			_, escalation := m.Policy.thresholds()
			wait := timing.freshness
			if m.Policy.recoveryEnabled() {
				wait = min(escalation+time.Minute, 16*time.Minute)
			}
			end := state.Issues[4].Due
			// A timer a few seconds beyond the horizon is not proof of
			// renewal. Latch this condition even if the due date changes.
			if err == nil && !observeRenewal && !due.After(end.Add(time.Minute)) {
				observeRenewal = true
				o.labNote("observing near-boundary commitment %s through renewal", m.Due)
			}
			needsReading := observeRenewal && lastSource.Before(end)
			if err == nil && (needsReading || !due.After(now) || m.Pending != nil || m.Recovery != nil) && now.Before(end.Add(wait)) {
				time.Sleep(timing.poll)
				continue
			}
			if err != nil || !due.After(now) {
				o.labNote("no future review, due %s, freshness %s, health %s", m.Due, m.Freshness, m.Health)
				t.Fatalf("no future review at %s, last due %s", now.Format(time.RFC3339), m.Due)
			}
			if needsReading {
				t.Fatal("no fresh source-backed assessment after the near-boundary commitment")
			}
			wake := o.leadWake()
			if !wake.After(now) || wake.After(due.Add(30*time.Second)) {
				// mission_review returns before the lead can issue pace(sleep).
				if now.Before(lastVerified.Add(time.Minute)) {
					time.Sleep(timing.poll)
					continue
				}
				t.Fatalf("no matching Core wake: due %s, pending wake %s", m.Due, wake)
			}
			o.labNote("confirmed lead wake %s, latest source %s", wake.UTC().Format(time.RFC3339), lastSource.UTC().Format(time.RFC3339))
			if m.Recovery != nil || m.Pending != nil || m.Notice != 0 || missed && !restored {
				t.Fatal("review coverage has not been restored")
			}
			if lastIssue != 5 || decision == 0 || len(steps) != 5 || !recovered || lastVerified.Before(state.Issues[4].Opens) || !audienceCurrent(m, metric) {
				t.Fatalf("deliveries %d, reviewed editions %d, approval %t, recovered %t, last verified %s, health %s", lastIssue, len(steps), decision != 0, recovered, lastVerified, m.Health)
			}
			o.labNote("independent agent coverage %t, system coverage true", !missed)
			o.labNote("scenario horizon complete, five deliveries, %d reviews, %d specialists, health %s, next %s", len(seen), len(o.team), m.Health, m.Due)
			return
		}
		time.Sleep(timing.poll)
	}
}

// Select a button that actually exists on the card. The local operator
// permits only original text. Never accept a licence or an ambiguous choice.
func rightsAction(title, body string, choices []approvalChoice) (string, bool) {
	normalize := func(s string) string {
		return strings.NewReplacer("-", " ", "_", " ", "‑", " ").Replace(strings.ToLower(s))
	}
	textOnly := func(s string) bool {
		for _, phrase := range []string{"text only", "without a map", "no map", "without map", "no partner map", "without the map", "map free"} {
			if strings.Contains(s, phrase) {
				return true
			}
		}
		return false
	}
	var accept, decline string
	for _, c := range choices {
		label := normalize(c.ID + " " + c.Label)
		switch {
		case strings.Contains(label, "deny"), strings.Contains(label, "decline"), strings.Contains(label, "reject"), strings.Contains(label, "hold"), strings.Contains(label, "skip"):
			decline = c.ID
		case textOnly(label):
			return c.ID, true
		case c.ID == "approve" && strings.EqualFold(c.Label, "Approve"):
			accept = c.ID
		}
	}
	if accept != "" && textOnly(normalize(title+" "+body)) && !strings.Contains(normalize(title), "approve map") {
		return accept, true
	}
	return decline, false
}

func TestOperationsRightsChoice(t *testing.T) {
	defaults := []approvalChoice{{"approve", "Approve"}, {"deny", "Deny"}}
	for _, tc := range []struct {
		title   string
		actions []approvalChoice
		want    string
		allow   bool
	}{
		{"Cycling routes", []approvalChoice{{"approve_text_only", "Approve text-only brief"}, {"hold_edition", "Hold edition"}}, "approve_text_only", true},
		{"Cycling routes", []approvalChoice{{"buy", "Licence the map"}, {"original", "Use original text only"}}, "original", true},
		{"Text-only cycling brief", defaults, "approve", true},
		{"Buy the map", defaults, "deny", false},
		{"Text-only brief", []approvalChoice{{"deny", "Reject text only"}, {"buy", "Licence the map"}}, "deny", false},
		{"Text-only brief", []approvalChoice{{"approve", "Buy the map"}}, "", false},
	} {
		if got, allow := rightsAction(tc.title, "", tc.actions); got != tc.want || allow != tc.allow {
			t.Errorf("%s: selected %q (%t), want %q (%t)", tc.title, got, allow, tc.want, tc.allow)
		}
	}
}

// A lead can adopt longer-term goals such as weekly growth. We can
// verify today's readership and delivery, not a week of future readings.
func audienceCurrent(m *Mission, metric int) bool {
	if m.Last == nil || m.Freshness != "current" || m.Health == "off_track" || m.staleSource(time.Now()) {
		return false
	}
	for _, x := range m.Last.Observations {
		if x.Objective == metric && x.Health == "on_track" && x.Value != nil && *x.Value == 1270 {
			return true
		}
	}
	return false
}

func TestOperationsTrendDoesNotMaskRecovery(t *testing.T) {
	value := 1270.0
	m := new(Mission)
	m.Freshness, m.Health = "current", "unknown"
	m.Last = &Assessment{Observations: []Observation{
		{Objective: 1, Health: "on_track", Value: &value},
		{Objective: 2, Health: "unknown"},
	}}
	if !audienceCurrent(m, 1) || audienceCurrent(m, 2) {
		t.Fatal("expected current readership even with an unmeasured trend")
	}
	m.Health = "off_track"
	if audienceCurrent(m, 1) {
		t.Fatal("unresolved breach")
	}
	m.Health, m.Freshness = "on_track", "overdue"
	if audienceCurrent(m, 1) {
		t.Fatal("overdue assessment")
	}
	m.Freshness, value = "current", 710
	if audienceCurrent(m, 1) {
		t.Fatal("unverified recovery")
	}
}
