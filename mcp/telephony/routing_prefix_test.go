package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/gobwas/ws/wsutil"
)

func TestPrefixPublicationAndMCPProvision(t *testing.T) {
	for _, queue := range []bool{false, true} {
		name := "decision"
		if queue {
			name = "queue"
		}
		t.Run(name, func(t *testing.T) {
			f := newPhoneAdminFixture(t)
			a := f.app
			const project = "project-a"
			config := map[string]any{"function_id": 42, "timeout_ms": 5000, "destination_prefixes": []string{"desk-east-"}}
			node := routingNode{ID: "pick", Type: name, Config: config, Branches: map[string]string{"fallback": "end"}}
			if queue {
				if _, err := a.saveCallQueue(project, "support", "Support", queueSettings{}, nil); err != nil {
					t.Fatal(err)
				}
				node.Config = map[string]any{"queue_id": "support", "decision": config}
				node.Branches = map[string]string{"timeout": "end"}
			}
			def := routingDefinition{Entry: "pick", Nodes: []routingNode{node, {ID: "end", Type: "hangup"}}}
			flow, err := a.saveRoutingFlow(project, "", "Prefix", "", mustAdminJSON(def))
			if err != nil {
				t.Fatal(err)
			}
			v, problems, err := a.publishRoutingFlow(project, flow.ID)
			if err != nil || len(problems) != 0 || v == nil {
				t.Fatal(err, problems)
			}
			var frozen routingDefinition
			if json.Unmarshal([]byte(v.Definition), &frozen) != nil || len(frozen.Destinations) > 0 {
				t.Fatal("unexpected snapshot")
			}
			route := &routeRow{ID: "route", ProjectID: project, CarrierSlug: "twilio", AnswerMode: answerModeHumanBrowser, TimeoutSec: 30, Enabled: true}
			plan, err := a.resolveRoutingDefinition(route, "+12025550100", nil, v, frozen)
			if err != nil {
				t.Fatal(err)
			}
			call := testCall("incoming", "pending")
			call.ProjectID = project
			call.Direction = "inbound"
			call.AgentID = 0
			call.ThreadID = "pending-incoming"
			call.DeadlineAt = ringTime(time.Now().Add(time.Minute))
			if _, _, err = a.db().insertInboundCallWithEvent(call, "", plan); err != nil {
				t.Fatal(err)
			}
			const line = "desk-east-123"
			if queue {
				if _, err = a.db().db.Exec(`UPDATE routing_decisions SET not_before=? WHERE call_id=?`, ringTime(time.Now().Add(time.Minute)), call.ID); err != nil {
					t.Fatal(err)
				}
				if n, e := a.wakeMatchingRounds(project, []string{"desk-west-123"}, "test"); e != nil || n != 0 {
					t.Fatal("cross-centre wake", n, e)
				}
			}
			f.provision(t, line, "alice", "call.answer", "call.read")
			decisions, err := a.listDecisions(project, call.ID)
			if err != nil || len(decisions) != 1 {
				t.Fatal(err, decisions)
			}
			d := decisions[0]
			if queue {
				deadline := time.Now().Add(2 * time.Second)
				for {
					var hint, due string
					if err := a.db().db.QueryRow("SELECT line_wake_id,not_before FROM routing_decisions WHERE id=?", d.ID).Scan(&hint, &due); err != nil {
						t.Fatal(err)
					}
					if hint == line && due == "" {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("no automatic wake on new answer grant", hint, due)
					}
					time.Sleep(10 * time.Millisecond)
				}
				raw, _, err := a.queueDecisionRequest(d)
				if err != nil || !strings.Contains(string(raw), line) {
					t.Fatal(err, string(raw))
				}
			}
			response := decisionResponse{Action: "offer", DecisionID: d.ID, DestinationID: line}
			sim := simulateRoutingDefinition(frozen, routingSimulationContext{Decisions: map[string]decisionResponse{"pick": response}, Queues: map[string]string{"pick": "round"}})
			if !sim.Valid || sim.DestinationID != line {
				t.Fatal(sim)
			}
			if err = a.completeDecision(d, response, ""); err != nil {
				t.Fatal(err)
			}
			var raw string
			var snapshot routingExecutionContext
			if err := a.db().db.QueryRow("SELECT context_json FROM call_route_executions WHERE call_id=?", call.ID).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
				t.Fatal(err)
			}
			if dest, ok := snapshot.callDestination(line); !ok || dest.ID != line || len(snapshot.Definition.Destinations) != 0 {
				t.Fatal("missing call-local line or mutated pins")
			}
			offers, err := a.db().activeRingOffers(call.ID, project)
			if err != nil || len(offers) != 1 || offers[0].DestinationID != line {
				ds, _ := a.listDecisions(project, call.ID)
				t.Fatal(err, offers, ds[0].Reason)
			}
		})
	}
}

func TestPrefixValidationAndPin(t *testing.T) {
	for _, s := range []string{"", "-", "desk", "*", "desk- ", "desk/-", strings.Repeat("x", 127) + "-"} {
		if validateLinePrefixes([]string{s}) == nil {
			t.Fatal(s)
		}
	}
	if validateLinePrefixes([]string{"east-", "east-"}) == nil {
		t.Fatal("duplicate")
	}
	for _, line := range []string{"east-", "east-!", "west-a", "East-a"} {
		if matchesLinePrefix([]string{"east-"}, line) {
			t.Fatal(line)
		}
	}
	for _, mode := range []string{"disabled", "no_capacity", "no_answer", "outside", "owner_changed", "missing"} {
		t.Run(mode, func(t *testing.T) {
			line := "desk-east-alice"
			extra := map[string]any{"destination_prefixes": []string{"desk-east-"}}
			if mode == "owner_changed" {
				extra["destination_ids"] = []string{line}
			}
			a, db, plan := decisionFixtureConfig(t, extra)
			if mode == "outside" {
				line = "desk-west-alice"
			}
			cfg := map[string]any{"capacity": destinationCapacity{Identity: phoneTestIdentity("bob"), Limit: 1}}
			if mode == "no_capacity" {
				delete(cfg, "capacity")
			}
			if mode != "missing" {
				if _, err := a.saveRoutingDestination("p1", line, "Line", "browser", cfg, mode != "disabled"); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "no_answer" {
				policy := phonePolicy{Users: []phoneUser{{Identity: phoneTestIdentity("bob"), Enabled: true, phoneGrant: phoneGrant{Role: "user", Destinations: []string{line}}}}}
				if _, err := db.db.Exec(`UPDATE telephony_access_policies SET revision=2,policy_json=?`, mustAdminJSON(policy)); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "owner_changed" {
				var snapshot routingExecutionContext
				if err := json.Unmarshal([]byte(plan.ContextJSON), &snapshot); err != nil {
					t.Fatal(err)
				}
				old := snapshot.Definition.Destinations["alice"]
				old.ID = line
				snapshot.Definition.Destinations[line] = old
				plan.ContextJSON = mustAdminJSON(snapshot)
			}
			insertRingCall(t, db, plan, "deny")
			offerDecision(t, a, "deny", line)
			d := getDecision(t, a, "deny")
			if d.Status == "accepted" || d.Reason == "" {
				t.Fatal(d.Status, d.Reason)
			}
			if mode == "owner_changed" && d.Reason != "destination_identity_changed" {
				t.Fatal(d.Reason)
			}
		})
	}
}

func TestDelegatedPrefixSupervision(t *testing.T) {
	f := newPhoneAdminFixture(t)
	args := adminGrantArgs("east", "desk-east-", "boss", "call.listen", "call.coach")
	args["resource"] = phoneResource{"destination_prefix", "desk-east-"}
	adminCode(t, f.call(t, "supervision_upsert", args), "forbidden")
	f.caller.Grants = append(f.caller.Grants, sdk.Grant{Effect: "allow", Permission: supervisionWrite, Resource: "*"})
	adminCode(t, f.call(t, "supervision_upsert", args), "forbidden")
	d := &f.policy.Delegations[0]
	d.Permissions = append(d.Permissions, supervisionWrite)
	d.Actions = append(d.Actions, "call.listen", "call.coach")
	f.policy.Providers[0].Actions = append(f.policy.Providers[0].Actions, "call.listen", "call.coach")
	w := phoneTestRequest(f.app, nil, "PUT", "/access/policy", f.policy)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	boss := phoneTestIdentity("boss")
	bad := boss
	bad.OrganizationID = "other"
	args["principal"] = bad
	adminCode(t, f.call(t, "supervision_upsert", args), "forbidden")
	args["principal"] = boss
	args["resource"] = phoneResource{"destination_prefix", "other-"}
	adminCode(t, f.call(t, "supervision_upsert", args), "forbidden")
	args["resource"] = phoneResource{"destination_prefix", "desk-east-"}
	grant := adminData(t, f.call(t, "supervision_upsert", args))
	if f.call(t, "supervision_upsert", args)["replayed"] != true {
		t.Fatal("missing replay")
	}
	for _, side := range []string{"west", "east"} {
		line := "desk-" + side + "-1"
		f.provision(t, line, side, "call.answer")
		row := phoneTestCall(t, f.app, side, "in-progress")
		p, e := f.app.phonePrincipal(row.ProjectID, phoneTestIdentity(side))
		if e != nil {
			t.Fatal(e)
		}
		if e = f.app.setPhoneOwner(&row, p, line); e != nil {
			t.Fatal(e)
		}
		s, e := f.app.phonePrincipal(row.ProjectID, boss)
		if e != nil {
			t.Fatal(e)
		}
		s.ListenScope = true
		s.CoachScope = true
		if s.Supervisor || s.maySupervise("call.takeover") || s.forAction("call.answer").Destinations[line] {
			t.Fatal("privilege escalation")
		}
		if f.app.phoneCanListen(s, &row) != (side == "east") || f.app.phoneCanCoach(s, &row) != (side == "east") {
			t.Fatal("incorrect supervision scope", side)
		}
		if side == "west" {
			continue
		}
		if err := f.app.db().updateMediaStatus(row.ID, "connected", "", 0, ""); err != nil {
			t.Fatal(err)
		}
		tap := f.app.listeners.openBridge(row.ID)
		defer f.app.listeners.closeBridge(row.ID, tap)
		session := listenerIssue(t, f.app, row.ID, &boss)
		conn := listenerDial(t, listenerServer(t, f.app), session)
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		data, _, e := wsutil.ReadServerData(conn)
		if e != nil || !strings.Contains(string(data), "listener.ready") {
			t.Fatal(e, string(data))
		}
		del := map[string]any{"id": "east", "expected_revision": grant["revision"], "idempotency_key": "delete-east"}
		adminCode(t, f.call(t, "grants_delete", del), "forbidden")
		adminData(t, f.call(t, "supervision_delete", del))
		assertListenerClosed(t, conn, "access_revoked")
	}
}

func TestPrefixCapacityIndex(t *testing.T) {
	f := newPhoneAdminFixture(t)
	var id, parent, unused int
	var detail string
	if err := f.app.db().db.QueryRow("EXPLAIN QUERY PLAN "+capacityBySubjectSQL, "project-a", "alice").Scan(&id, &parent, &unused, &detail); err != nil || !strings.Contains(detail, "routing_capacity_subject") {
		t.Fatal(err, detail)
	}
}

func TestDelegatedExactListenOnly(t *testing.T) {
	f := newPhoneAdminFixture(t)
	d := &f.policy.Delegations[0]
	d.Permissions = append(d.Permissions, supervisionWrite)
	d.Actions = append(d.Actions, "call.listen")
	f.policy.Providers[0].Actions = append(f.policy.Providers[0].Actions, "call.listen")
	f.caller.Grants = append(f.caller.Grants, sdk.Grant{Effect: "allow", Permission: supervisionWrite, Resource: "*"})
	w := phoneTestRequest(f.app, nil, "PUT", "/access/policy", f.policy)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	f.provision(t, "desk-east-1", "agent", "call.answer")
	f.provision(t, "desk-east-2", "agent", "call.answer")
	args := adminGrantArgs("east", "desk-east-1", "boss", "call.listen", "call.coach")
	adminCode(t, f.call(t, "supervision_upsert", args), "forbidden")
	args = adminGrantArgs("east", "desk-east-1", "boss", "call.listen")
	adminData(t, f.call(t, "supervision_upsert", args))
	p, e := f.app.phonePrincipal("project-a", phoneTestIdentity("boss"))
	if e != nil {
		t.Fatal(e)
	}
	p.ListenScope, p.CoachScope = true, true
	row := phoneTestCall(t, f.app, "exact", "in-progress")
	agent, e := f.app.phonePrincipal("project-a", phoneTestIdentity("agent"))
	if e != nil {
		t.Fatal(e)
	}
	if e = f.app.setPhoneOwner(&row, agent, "desk-east-1"); e != nil {
		t.Fatal(e)
	}
	if !f.app.phoneCanListen(p, &row) || f.app.phoneCanCoach(p, &row) {
		t.Fatal("listen-only grant failed")
	}
	if e = f.app.setPhoneOwner(&row, agent, "desk-east-2"); e != nil {
		t.Fatal(e)
	}
	if f.app.phoneCanListen(p, &row) {
		t.Fatal("exact grant followed transfer")
	}
	if err := json.Unmarshal(w.Body.Bytes(), &f.policy); err != nil {
		t.Fatal(err)
	}
	f.policy.Delegations = []phoneDelegation{}
	w = phoneTestRequest(f.app, nil, "PUT", "/access/policy", f.policy)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	if _, e = f.app.phonePrincipal("project-a", phoneTestIdentity("boss")); e == nil {
		t.Fatal("principal survived delegation removal")
	}
}
