package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func policyJSON(t *testing.T, raw string) map[string]any {
	t.Helper()
	var cfg map[string]any
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestRoutingPolicyConditions(t *testing.T) {
	fields := map[string]any{"caller": "+331234", "hour": float64(10), "local_time": "00:30", "number": map[string]any{"active": true}}
	for _, tc := range []struct {
		expr string
		yes  bool
	}{
		{`{"field":"caller","op":"matches","value":"^[+]33[0-9]+$"}`, true},
		{`{"field":"number.active","op":"eq","value":true}`, true},
		{`{"field":"hour","op":"eq","value":"10"}`, false},
		{`{"field":"hour","op":"between","value":[10,14]}`, true},
		{`{"field":"local_time","op":"between","value":["22:00","06:00"]}`, true},
		{`{"field":"local_time","op":"between","value":["00:00","00:30"]}`, false},
		{`{"field":"caller","op":"not_in","value":["+331234"]}`, false},
		{`{"field":"digits.menu","op":"ne","value":"1"}`, false},
		{`{"not":{"field":"digits.menu","op":"exists"}}`, true},
		{`{"any":[{"field":"hour","op":"gt","value":10},{"field":"caller","op":"suffix","value":"234"}]}`, true},
	} {
		var c policyCondition
		if err := json.Unmarshal([]byte(tc.expr), &c); err != nil {
			t.Fatal(err)
		}
		budget := 128
		if err := c.validate(0, &budget); err != nil || c.matches(fields) != tc.yes {
			t.Error(tc.expr, err)
		}
	}
}

func TestRoutingPolicyValidation(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"function_id":0,"rules":[{"when":{"field":"caller","op":"exists"},"outcome":"yes"}]}`, `{"function_id":1,"timeout_ms":5001}`, `{"function_id":1,"timezone":"nonsense"}`, `{"function_id":1,"function_stage":"../bad"}`,
		`{"function_id":2,"unexpected":1}`, `{"rules":[{"when":{"all":[]},"outcome":"yes"}]}`,
		`{"rules":[{"when":{"field":"caller","op":"exists"},"outcome":"elsewhere"}]}`,
		`{"rules":[{"when":{"field":"caller","op":"matches","value":"("},"outcome":"yes"}]}`,
		`{"rules":[{"when":{"field":"secret","op":"eq","value":"x"},"outcome":"yes"}]}`,
	} {
		if _, err := parsePolicy(policyJSON(t, raw), policyOptions{"yes": "ok"}); err == nil {
			t.Error(raw)
		}
	}
	for _, raw := range []string{`{"outcome":"yes","decision_id":"stale"}`, `{"outcome":"yes","destination_id":"injected"}`, `"unknown"`, `false true`} {
		if _, _, ok := policyResponse(raw, "id", policyOptions{"yes": "ok", "no": "end"}); ok {
			t.Error(raw)
		}
	}
}

type branchPlatform struct {
	decisionPlatform
	reply string
	event map[string]any
	slow  bool
}

func (p *branchPlatform) CallAppResultContext(work context.Context, app, tool string, args map[string]any, out any) error {
	p.invoked.Add(1)
	if app != "functions" || tool != "functions_invoke" || args["stage"] != "production" {
		return fmt.Errorf("wrong function invocation")
	}
	raw, _ := json.Marshal(args["event"])
	if err := json.Unmarshal(raw, &p.event); err != nil {
		return err
	}
	if p.slow {
		<-work.Done()
		return work.Err()
	}
	raw, _ = json.Marshal(map[string]any{"status": "ok", "response": p.reply})
	return json.Unmarshal(raw, out)
}

func TestRoutingPolicyBranchAndReplay(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	f.route.RoutingVariablesJSON = `{"brand":"alpha"}`
	f.def.Entry = "first"
	f.def.Nodes = append(f.def.Nodes,
		routingNode{ID: "first", Type: "branch", Config: policyJSON(t, `{"rules":[{"when":{"all":[{"field":"number.brand","op":"eq","value":"alpha"},{"field":"caller","op":"prefix","value":"+1"}]},"outcome":"eligible"}],"function_id":42}`), Branches: map[string]string{"eligible": "second", "fallback": "full_end"}},
		routingNode{ID: "second", Type: "branch", Config: policyJSON(t, `{"function_id":43,"function_stage":"production","variables":{"team":"support"}}`), Branches: map[string]string{"yes": "welcome", "no": "cb_end", "fallback": "timeout_end"}})
	sim := simulateRoutingDefinition(f.def, routingSimulationContext{Caller: "+14155550101", Number: map[string]any{"brand": "alpha"}, Outcomes: map[string]string{"second": "yes"}})
	if !sim.Valid || sim.TerminalNodeID != "q" {
		t.Fatal(sim)
	}
	for _, test := range []struct{ id, reply, node string }{{"affirm", "true", "q"}, {"negative", `{"outcome":"no","reason":"outside hours"}`, "cb_end"}, {"invalid", `"unconfigured"`, "timeout_end"}} {
		p := &branchPlatform{reply: test.reply}
		ctx := sdk.NewAppCtxForTest(&sdk.Manifest{}, f.db.db, sdk.Config{}, p, nil).WithProject("p1")
		f.join(t, test.id)
		for _, node := range []string{"first", "second"} {
			d := f.decision(t, test.id, "pending")
			if d.NodeID != node {
				t.Fatalf("node %s, expected %s", d.NodeID, node)
			}
			response, reason, _ := f.a.invokeDecision(context.Background(), ctx, d)
			if reason != "" {
				t.Fatal(reason)
			}
			for range 2 {
				if err := f.a.completeDecision(d, response, reason); err != nil {
					t.Fatal(err)
				}
			}
		}
		if f.currentNode(t, test.id) != test.node || p.invoked.Load() != 1 || p.event["event"] != "branch" || p.event["decision_id"] == nil {
			t.Fatal(test.id, f.currentNode(t, test.id), p.event)
		}
		ds, err := f.a.listDecisions("p1", test.id)
		if err != nil || !strings.Contains(string(ds[0].Result), `"source":"rule"`) {
			t.Fatal(err, ds)
		}
	}
}

func TestRoutingPolicyQueue(t *testing.T) {
	for _, tc := range []struct {
		outcome, want string
		attempts      int
	}{
		{"allow", "outside", 1}, {"west", "backup", 1}, {"deny", "", queueForwardAttempts}, {"defer", "", 0}, {"bad", "", queueForwardAttempts},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			f := newQueueFixture(t, queueSettings{}, map[string]any{"selection": "ring_group", "ring_group_id": "team", "decision": nil,
				"forward": policyJSON(t, `{"after_seconds":10,"destination_id":"outside","targets":{"west":"backup"},"policy":{"function_id":42,"function_stage":"production"}}`)})
			for i, id := range []string{"outside", "backup"} {
				dest, err := f.a.saveRoutingDestination("p1", id, id, "pstn", map[string]any{"phone_number": fmt.Sprintf("+141555501%02d", 10+i)}, true)
				if err != nil {
					t.Fatal(err)
				}
				f.def.Destinations[id] = *dest
			}
			p := &branchPlatform{reply: fmt.Sprintf("%q", tc.outcome)}
			ctx := sdk.NewAppCtxForTest(&sdk.Manifest{}, f.db.db, sdk.Config{}, p, nil).WithProject("p1")
			f.join(t, "caller")
			d := f.decision(t, "caller", "pending")
			if _, reason, _ := f.a.invokeDecision(context.Background(), ctx, d); reason != "" || p.invoked.Load() != 0 {
				t.Fatal("function ran before forward was due", reason)
			}
			entered := ringTime(time.Now().Add(-20 * time.Second))
			if _, err := f.db.db.Exec("UPDATE call_queue_entries SET entered_at=?", entered); err != nil {
				t.Fatal(err)
			}
			var err error
			d.Request, d.DeadlineAt, err = f.a.queueDecisionRequest(d)
			if err != nil {
				t.Fatal(err)
			}
			response, reason, _ := f.a.invokeDecision(context.Background(), ctx, d)
			if reason != "" || p.invoked.Load() != 1 || p.event["event"] != "before_forward" || p.event["queue"] == nil {
				t.Fatal(reason, p.event)
			}
			if err = f.a.completeDecision(d, response, reason); err != nil {
				t.Fatal(err)
			}
			offers, err := f.db.activeRingOffers("caller", "p1")
			if err != nil || len(offers) == 0 {
				t.Fatal(err, offers)
			}
			if tc.want != "" && (len(offers) != 1 || offers[0].DestinationID != tc.want) {
				t.Fatal(offers)
			}
			if tc.want == "" && offers[0].Kind != "browser" {
				t.Fatal(offers)
			}
			var attempts int
			if err = f.db.db.QueryRow("SELECT forward_attempts FROM call_queue_entries WHERE call_id='caller'").Scan(&attempts); err != nil || attempts != tc.attempts || f.entry(t, "caller").EnteredAt != entered {
				t.Fatal(err, attempts)
			}
		})
	}
}

func TestRoutingPolicyTransferDeniedBeforeHold(t *testing.T) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	transferTestPolicy(t, a)
	alice := phoneTestIdentity("alice")
	row := transferTestOwnedCall(t, a, "policy-transfer")
	raw := `{"definition":{"transfer_policy":{"rules":[{"when":{"field":"target.id","op":"eq","value":"support"},"outcome":"deny"}],"otherwise":"allow"}}}`
	if _, err := a.db().db.Exec(`UPDATE calls SET routing_flow_version_id='v1' WHERE id=?`, row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db().db.Exec(`INSERT INTO call_route_executions(id,call_id,project_id,flow_id,flow_version_id,status,context_json,started_at) VALUES('ex',?,'project-a','f','v1','selected',?,'then')`, row.ID, raw); err != nil {
		t.Fatal(err)
	}
	w := transferTestRequest(a, &alice, "POST", "/softphone/transfer/"+row.ID, map[string]any{"target_id": "support"})
	if w.Code != 403 || !strings.Contains(w.Body.String(), "transfer_policy_denied") {
		t.Fatal(w.Code, w.Body.String())
	}
	current, err := a.db().findCall(row.ID)
	if err != nil || current.HoldState == "held" || current.Status != "in-progress" {
		t.Fatal(err, current)
	}
	w = transferTestRequest(a, &alice, "POST", "/softphone/transfer/"+row.ID, map[string]any{"target_id": "team"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	current, err = a.db().findCall(row.ID)
	if err != nil || current.HoldState != "held" {
		t.Fatal(err, current)
	}
}

func TestRoutingPolicyQueueRoundExitAndWait(t *testing.T) {
	for _, tc := range []struct{ outcome, want string }{{"exit", "postqueue"}, {"wait", "q#2"}, {"unknown", "q#2"}} {
		t.Run(tc.outcome, func(t *testing.T) {
			f := newQueueFixture(t, queueSettings{}, map[string]any{"round_policy": policyJSON(t, `{"function_id":42,"function_stage":"production"}`)})
			f.def.Nodes[1].Branches["exit"] = "postqueue"
			f.def.Nodes = append(f.def.Nodes, routingNode{ID: "postqueue", Type: "branch", Config: policyJSON(t, `{"rules":[{"when":{"field":"queue.status","op":"eq","value":"left"},"outcome":"yes"}]}`), Branches: map[string]string{"yes": "cb_end", "fallback": "full_end"}})
			p := &branchPlatform{reply: fmt.Sprintf("%q", tc.outcome)}
			ctx := sdk.NewAppCtxForTest(&sdk.Manifest{}, f.db.db, sdk.Config{}, p, nil).WithProject("p1")
			f.join(t, "caller")
			d := f.decision(t, "caller", "pending")
			var err error
			d.Request, d.DeadlineAt, err = f.a.queueDecisionRequest(d)
			if err != nil {
				t.Fatal(err)
			}
			r, why, _ := f.a.invokeDecision(context.Background(), ctx, d)
			if err = f.a.completeDecision(d, r, why); err != nil {
				t.Fatal(err)
			}
			if p.invoked.Load() != 1 || p.event["event"] != "queue_round" || f.currentNode(t, "caller") != tc.want {
				t.Fatal(f.currentNode(t, "caller"), p.event)
			}
			if tc.outcome == "exit" {
				next := f.decision(t, "caller", "pending")
				r, why, _ := f.a.invokeDecision(context.Background(), ctx, next)
				if err = f.a.completeDecision(next, r, why); err != nil || f.currentNode(t, "caller") != "cb_end" {
					t.Fatal(err, r, why)
				}
			} else if f.entry(t, "caller").Status != "waiting" {
				t.Fatal("lost queue place")
			}
		})
	}
}

func TestRoutingPolicyDeadlineAndCanceledCall(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	f.def.Entry = "policy"
	f.def.Nodes = append(f.def.Nodes, routingNode{ID: "policy", Type: "branch", Config: policyJSON(t, `{"function_id":42,"function_stage":"production","timeout_ms":100}`), Branches: map[string]string{"yes": "welcome", "no": "cb_end", "fallback": "timeout_end"}})
	for _, id := range []string{"deadline", "canceled"} {
		p := &branchPlatform{slow: id == "deadline", reply: "true"}
		ctx := sdk.NewAppCtxForTest(&sdk.Manifest{}, f.db.db, sdk.Config{}, p, nil).WithProject("p1")
		f.join(t, id)
		d := f.decision(t, id, "pending")
		r, why, _ := f.a.invokeDecision(context.Background(), ctx, d)
		if id == "deadline" && (r.branch != "fallback" || r.policies[0].Reason != "timed_out") {
			t.Fatal(r)
		}
		if id == "canceled" {
			if err := f.db.updateStatus(id, "completed", ""); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.a.completeDecision(d, r, why); err != nil {
			t.Fatal(err)
		}
		if id == "deadline" && f.currentNode(t, id) != "timeout_end" {
			t.Fatal(f.currentNode(t, id))
		}
		if id == "canceled" && getDecision(t, f.a, id).Status != "canceled" {
			t.Fatal("applied to completed call")
		}
		if entry, err := f.a.activeQueueEntry(id); err != nil || entry != nil {
			t.Fatal("unexpected admission", entry, err)
		}
	}
}

func TestRoutingPolicyForwardSimulationAndValidation(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, map[string]any{"forward": policyJSON(t, `{"destination_id":"phone","after_seconds":15,"policy":{"function_id":55,"timezone":"Europe/Paris","rules":[{"when":{"all":[{"field":"target.id","op":"eq","value":"phone"},{"field":"local_time","op":"between","value":["08:00","10:00"]}]},"outcome":"allow"}]},"targets":{"backup":"other"}}`)})
	if len(f.a.validateRoutingReferences("p1", f.def)) == 0 {
		t.Fatal("unbound numbers accepted")
	}
	ctx := routingSimulationContext{At: "2026-12-15T07:15:00Z", Queues: map[string]string{"q": "round"}, QueueInfo: map[string]any{"waiting_seconds": 30}, Outcomes: map[string]string{"q.before_forward": "backup"}}
	if sim := simulateRoutingDefinition(f.def, ctx); !sim.Valid || sim.DestinationID != "phone" {
		t.Fatal(sim)
	}
	ctx.At = "2026-12-15T18:15:00Z"
	if sim := simulateRoutingDefinition(f.def, ctx); !sim.Valid || sim.DestinationID != "other" {
		t.Fatal(sim)
	}
	ctx.Outcomes = nil
	if sim := simulateRoutingDefinition(f.def, ctx); !sim.Valid || sim.DestinationID != "" || sim.QueueID != "support" {
		t.Fatal(sim)
	}
}

func TestRoutingPolicyWorkerHandlesChainedDecisions(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	f.def.Entry = "start"
	f.def.Nodes = append(f.def.Nodes, routingNode{ID: "start", Type: "branch", Config: policyJSON(t, `{"function_id":99,"function_stage":"production"}`), Branches: map[string]string{"yes": "welcome", "no": "cb_end", "fallback": "timeout_end"}})
	p := &branchPlatform{reply: "false"}
	ctx := sdk.NewAppCtxForTest(&sdk.Manifest{}, f.db.db, sdk.Config{}, p, nil).WithProject("p1")
	f.join(t, "worker-call")
	for range 2 {
		if err := f.a.runDecisionTick(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.a.decisionWG.Wait()
	if d := getDecision(t, f.a, "worker-call"); d.Status != "accepted" || p.invoked.Load() != 1 || f.currentNode(t, "worker-call") != "cb_end" {
		t.Fatal(d, p.invoked.Load())
	}
}

func TestRoutingPolicyAfterKeypad(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	f.def.Entry = "menu"
	f.def.Nodes = append(f.def.Nodes,
		routingNode{ID: "menu", Type: "dtmf_menu", Config: map[string]any{"prompt": "Press one"}, Branches: map[string]string{"1": "gate", "default": "timeout_end"}},
		routingNode{ID: "gate", Type: "branch", Config: policyJSON(t, `{"rules":[{"when":{"field":"digits.menu","op":"eq","value":"1"},"outcome":"yes"}]}`), Branches: map[string]string{"yes": "welcome", "fallback": "full_end"}})
	f.join(t, "keypad")
	if err := f.db.insertRoute(*f.route); err != nil {
		t.Fatal(err)
	}
	row := f.callRow(t, "keypad")
	row.RouteID = f.route.ID
	_, plan, err := f.a.routingPlanForCall(row, map[string]string{"menu": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.NodeID != "gate" {
		t.Fatalf("expected gate after keypad, got %q", plan.NodeID)
	}
	if err = f.a.updateCallRoutingPlan(row, plan); err != nil {
		t.Fatal(err)
	}
	d := f.decision(t, "keypad", "pending")
	response, reason, _ := f.a.invokeDecision(context.Background(), f.ctx, d)
	if err = f.a.completeDecision(d, response, reason); err != nil {
		t.Fatal(err)
	}
	if next := f.currentNode(t, "keypad"); next != "q" {
		t.Fatalf("expected queue after gate, got %q", next)
	}
}

func TestRoutingPolicyTransferSimulation(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	f.def.TransferPolicy = policyJSON(t, `{"rules":[{"when":{"field":"target.id","op":"eq","value":"support"},"outcome":"deny"}],"function_id":1}`)
	for _, tc := range []struct{ id, mock, want string }{{"support", "allow", "deny"}, {"team", "allow", "allow"}, {"team", "", "deny"}} {
		sim := f.a.simulateRoutingDraft("p1", f.def, routingSimulationContext{Target: map[string]any{"id": tc.id}, Outcomes: map[string]string{"before_transfer": tc.mock}})
		if !sim.Valid || len(sim.Trace) != 1 || sim.Trace[0].Outcome != tc.want {
			t.Fatal(sim)
		}
	}
}

// A queue can combine local policies with the original adviser Function.
// A forwarding denial must not end the call or turn into an offer to the phone.
func TestRoutingPolicyQueueWithAdviserFunction(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, map[string]any{
		"round_policy": policyJSON(t, `{"rules":[{"when":{"field":"queue.position","op":"eq","value":1},"outcome":"continue"}]}`),
		"forward":      policyJSON(t, `{"after_seconds":10,"destination_id":"outside","policy":{"rules":[{"when":{"field":"queue.waiting_seconds","op":"gte","value":10},"outcome":"deny"}],"otherwise":"allow"}}`),
	})
	dest, err := f.a.saveRoutingDestination("p1", "outside", "Outside", "pstn", map[string]any{"phone_number": "+14155550110"}, true)
	if err != nil {
		t.Fatal(err)
	}
	f.def.Destinations[dest.ID] = *dest
	p := &decisionPlatform{}
	ctx := sdk.NewAppCtxForTest(&sdk.Manifest{}, f.db.db, sdk.Config{}, p, nil).WithProject("p1")
	f.join(t, "mixed")
	if _, err = f.db.db.Exec("UPDATE call_queue_entries SET entered_at=? WHERE call_id='mixed'", ringTime(time.Now().Add(-20*time.Second))); err != nil {
		t.Fatal(err)
	}
	d := f.decision(t, "mixed", "pending")
	d.Request, d.DeadlineAt, err = f.a.queueDecisionRequest(d)
	if err != nil {
		t.Fatal(err)
	}
	response, reason, _ := f.a.invokeDecision(context.Background(), ctx, d)
	if reason != "" || p.invoked.Load() != 1 || response.DestinationID != "alice" || response.forward || len(response.policies) != 2 || response.policies[1].Outcome != "deny" {
		t.Fatal(response, reason, p.invoked.Load())
	}
	if err = f.a.completeDecision(d, response, reason); err != nil {
		t.Fatal(err)
	}
	offers, err := f.db.activeRingOffers("mixed", "p1")
	if err != nil || len(offers) != 1 || offers[0].DestinationID != "alice" {
		t.Fatal(err, offers)
	}
}
