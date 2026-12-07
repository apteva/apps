package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// queueTestFixture is a project with two browser advisers (alice, bob), a
// ring group of both, the "support" queue and a flow:
//
//	welcome (announcement) → q (queue) ─ timeout → timeout_end
//	                                   ├ full    → full_end
//	                                   └ callback (key 9) → cb_end
type queueTestFixture struct {
	a     *App
	db    *callsDB
	def   routingDefinition
	route *routeRow
	ctx   *sdk.AppCtx
}

func newQueueFixture(t *testing.T, settings queueSettings, step map[string]any) *queueTestFixture {
	t.Helper()
	db := testCallsDB(t)
	a := &App{}
	withRoutingTestDB(t, a, db)
	dests := map[string]routingDestinationRow{}
	users := []phoneUser{}
	members := []ringGroupMemberRow{}
	for i, id := range []string{"alice", "bob"} {
		identity := phoneTestIdentity(id)
		d, err := a.saveRoutingDestination("p1", id, id, "browser", map[string]any{"capacity": destinationCapacity{Identity: identity, Limit: 1}}, true)
		if err != nil {
			t.Fatal(err)
		}
		dests[id] = *d
		users = append(users, phoneUser{Identity: identity, Enabled: true, phoneGrant: phoneGrant{Role: "user", Destinations: []string{id}}})
		members = append(members, ringGroupMemberRow{DestinationID: id, Position: i, TimeoutSec: 20, Enabled: true})
	}
	raw, _ := json.Marshal(phonePolicy{Users: users})
	if _, err := db.db.Exec(`INSERT INTO telephony_access_policies(project_id,revision,policy_json) VALUES('p1',1,?)`, string(raw)); err != nil {
		t.Fatal(err)
	}
	group, err := a.saveRingGroup("p1", "team", "Team", "simultaneous", 20, members)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.saveCallQueue("p1", "support", "Support", settings, nil); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"queue_id": "support", "callback_digit": "9", "decision": map[string]any{"function_id": 42, "destination_ids": []string{"alice", "bob"}}}
	for k, v := range step {
		if v == nil {
			delete(config, k)
		} else {
			config[k] = v
		}
	}
	def := routingDefinition{Entry: "welcome", Destinations: dests, Groups: map[string]ringGroupRow{"team": *group}, Nodes: []routingNode{
		{ID: "welcome", Type: "announcement", Config: map[string]any{"text": "Welcome to support."}, Next: "q"},
		{ID: "q", Type: "queue", Config: config, Branches: map[string]string{"timeout": "timeout_end", "full": "full_end", "callback": "cb_end"}},
		{ID: "timeout_end", Type: "hangup"}, {ID: "full_end", Type: "hangup"}, {ID: "cb_end", Type: "hangup"},
	}}
	if errs := validateRoutingDefinition(def); len(errs) > 0 {
		t.Fatalf("fixture flow invalid: %v", errs)
	}
	route := &routeRow{ID: "route", ProjectID: "p1", CarrierSlug: "twilio", PhoneNumber: "+14155550100", AnswerMode: answerModeHumanBrowser, TimeoutSec: 30, Enabled: true}
	ctx := sdk.NewAppCtxForTest(&sdk.Manifest{}, db.db, sdk.Config{}, &answerPlatform{}, nil).WithProject("p1")
	return &queueTestFixture{a: a, db: db, def: def, route: route, ctx: ctx}
}

func (f *queueTestFixture) plan(t *testing.T, callID string) *inboundRoutingPlan {
	t.Helper()
	p, err := f.a.resolveRoutingDefinitionFor(callID, f.route, "+14155550101", nil, &routingFlowVersionRow{ID: "v1", FlowID: "flow"}, f.def)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// join creates the inbound call with its resolved plan, as ingress does.
func (f *queueTestFixture) join(t *testing.T, callID string) *inboundRoutingPlan {
	t.Helper()
	p := f.plan(t, callID)
	insertRingCall(t, f.db, p, callID)
	return p
}

func (f *queueTestFixture) entry(t *testing.T, callID string) queueEntryRow {
	t.Helper()
	e, err := f.a.latestQueueEntry(callID)
	if err != nil || e == nil {
		t.Fatalf("queue entry for %s: %v %v", callID, e, err)
	}
	return *e
}

func (f *queueTestFixture) decision(t *testing.T, callID, status string) decisionRecord {
	t.Helper()
	ds, err := f.a.listDecisions("p1", callID)
	if err != nil {
		t.Fatal(err)
	}
	var found []decisionRecord
	for _, d := range ds {
		if d.Status == status {
			found = append(found, d)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s decisions for %s: %+v", status, callID, ds)
	}
	return found[0]
}

func (f *queueTestFixture) currentNode(t *testing.T, callID string) string {
	t.Helper()
	var node string
	if err := f.db.db.QueryRow(`SELECT current_node_id FROM call_route_executions WHERE call_id=?`, callID).Scan(&node); err != nil {
		t.Fatal(err)
	}
	return node
}

func (f *queueTestFixture) queueTopics(t *testing.T, callID string) []string {
	t.Helper()
	rows, err := f.db.db.Query(`SELECT topic FROM call_events WHERE call_id=? AND topic LIKE 'telephony.queue.%' ORDER BY revision`, callID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var topic string
		_ = rows.Scan(&topic)
		out = append(out, strings.TrimPrefix(topic, "telephony.queue."))
	}
	return out
}

func (f *queueTestFixture) callRow(t *testing.T, callID string) *callRow {
	t.Helper()
	row, err := f.db.findCall(callID)
	if err != nil || row == nil {
		t.Fatalf("call %s: %v", callID, err)
	}
	return row
}

// ─── Settings, step and simulation ─────────────────────────────────────────

func TestQueueSettingsDefaultsAndValidation(t *testing.T) {
	s, err := normalizeQueueSettings(queueSettings{PeriodicMessage: queuePeriodicMessage{AnnouncePosition: true}})
	if err != nil {
		t.Fatal(err)
	}
	if s.MaxWaitSeconds != queueDefaultMaxWait || s.MaxCallers != queueDefaultMaxCallers || s.PeriodicMessage.EverySeconds != queueDefaultEvery || s.PeriodicMessage.PositionText != queueDefaultPositionMsg {
		t.Fatalf("defaults: %+v", s)
	}
	bad := map[string]queueSettings{
		"max wait too short":      {MaxWaitSeconds: 5},
		"max wait too long":       {MaxWaitSeconds: queueMaxWaitLimit + 1},
		"too many callers":        {MaxCallers: queueMaxCallersLimit + 1},
		"entry text and file":     {EntryMessage: queueMessage{Text: "hi", StorageFileID: 3}},
		"periodic text and file":  {PeriodicMessage: queuePeriodicMessage{Text: "hi", StorageFileID: 3}},
		"periodic too often":      {PeriodicMessage: queuePeriodicMessage{Text: "hi", EverySeconds: 5}},
		"interval without text":   {PeriodicMessage: queuePeriodicMessage{EverySeconds: 30}},
		"position placeholder":    {PeriodicMessage: queuePeriodicMessage{AnnouncePosition: true, PositionText: "Soon"}},
		"music file and url":      {Music: queueMusic{StorageFileID: 2, URL: "https://example.com/a.mp3"}},
		"music off with file":     {Music: queueMusic{Off: true, StorageFileID: 2}},
		"music over http":         {Music: queueMusic{URL: "http://example.com/a.mp3"}},
		"language":                {Language: "french"},
		"negative storage file":   {Music: queueMusic{StorageFileID: -1}},
		"message too long":        {EntryMessage: queueMessage{Text: strings.Repeat("a", queueMessageMaxChars+1)}},
		"voice too long":          {Voice: strings.Repeat("v", 101)},
		"position without number": {PeriodicMessage: queuePeriodicMessage{AnnouncePosition: true, PositionText: "{pos}"}},
	}
	for name, settings := range bad {
		if _, err := normalizeQueueSettings(settings); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := decodeQueueSettingsArg(map[string]any{"max_wait": 60}); err == nil {
		t.Fatal("unknown settings field accepted")
	}
	decoded, err := decodeQueueSettingsArg(map[string]any{"max_wait_seconds": 60, "music": map[string]any{"off": true}})
	if err != nil || decoded.MaxWaitSeconds != 60 || !decoded.Music.Off {
		t.Fatalf("decode: %+v %v", decoded, err)
	}
}

func TestQueueSaveListAndOwnership(t *testing.T) {
	f := newQueueFixture(t, queueSettings{MaxWaitSeconds: 60}, nil)
	if _, err := f.a.saveCallQueue("p1", "", " ", queueSettings{}, nil); err == nil {
		t.Fatal("empty name accepted")
	}
	if _, err := f.a.saveCallQueue("p1", "bad id!", "Bad", queueSettings{}, nil); err == nil {
		t.Fatal("invalid id accepted")
	}
	off := false
	q, err := f.a.saveCallQueue("p1", "support", "Support desk", queueSettings{MaxWaitSeconds: 90}, &off)
	if err != nil || q.Enabled || q.Settings.MaxWaitSeconds != 90 || q.Name != "Support desk" {
		t.Fatalf("update: %+v %v", q, err)
	}
	// Leaving enabled unset keeps the stored value.
	q, err = f.a.saveCallQueue("p1", "support", "Support desk", queueSettings{MaxWaitSeconds: 90}, nil)
	if err != nil || q.Enabled {
		t.Fatalf("enabled not preserved: %+v %v", q, err)
	}
	if _, err := f.a.saveCallQueue("other", "support", "Stolen", queueSettings{}, nil); err == nil {
		t.Fatal("another project overwrote the queue")
	}
	created, err := f.a.saveCallQueue("p1", "", "Sales", queueSettings{}, nil)
	if err != nil || !strings.HasPrefix(created.ID, "queue_") || !created.Enabled {
		t.Fatalf("create: %+v %v", created, err)
	}
	list, err := f.a.listCallQueues("p1")
	if err != nil || len(list) != 2 || list[0].Name != "Sales" || list[1].Name != "Support desk" {
		t.Fatalf("list: %+v %v", list, err)
	}
	if other, _ := f.a.listCallQueues("other"); len(other) != 0 {
		t.Fatalf("queues leaked across projects: %+v", other)
	}
}

func TestQueueStepParsing(t *testing.T) {
	valid := func() routingNode {
		return routingNode{ID: "q", Type: "queue", Config: map[string]any{"queue_id": "support", "decision": map[string]any{"function_id": 42, "destination_ids": []string{"alice"}}}, Branches: map[string]string{"timeout": "end"}}
	}
	q, cfg, err := parseQueueNode(valid())
	if err != nil || q.Selection != "decision" || q.RetrySeconds != queueDefaultRetry || !cfg.AllowRepeat || cfg.MaxAttempts != queueAttemptLimit || cfg.TimeoutMS != 2000 || cfg.RingTimeout != 20 {
		t.Fatalf("defaults: %+v %+v %v", q, cfg, err)
	}
	n := valid()
	n.Config["decision"] = map[string]any{"function_id": 42, "destination_ids": []string{"alice"}, "allow_repeat": false}
	if _, cfg, err = parseQueueNode(n); err != nil || cfg.AllowRepeat {
		t.Fatalf("allow_repeat false ignored: %+v %v", cfg, err)
	}
	n = routingNode{ID: "q", Type: "queue", Config: map[string]any{"queue_id": "support", "ring_group_id": "team"}, Branches: map[string]string{"timeout": "end"}}
	if q, _, err = parseQueueNode(n); err != nil || q.Selection != "ring_group" {
		t.Fatalf("ring group selection not inferred: %+v %v", q, err)
	}
	cases := map[string]func(*routingNode){
		"no queue":                func(n *routingNode) { delete(n.Config, "queue_id") },
		"no timeout branch":       func(n *routingNode) { n.Branches = map[string]string{} },
		"unknown branch":          func(n *routingNode) { n.Branches["busy"] = "end" },
		"callback without branch": func(n *routingNode) { n.Config["callback_digit"] = "9" },
		"callback branch alone":   func(n *routingNode) { n.Branches["callback"] = "end" },
		"two keys":                func(n *routingNode) { n.Config["callback_digit"] = "12"; n.Branches["callback"] = "end" },
		"priority":                func(n *routingNode) { n.Config["priority"] = 10 },
		"retry":                   func(n *routingNode) { n.Config["retry_seconds"] = 31 },
		"selection":               func(n *routingNode) { n.Config["selection"] = "round_robin" },
		"no destinations":         func(n *routingNode) { n.Config["decision"] = map[string]any{"function_id": 42} },
		"no function":             func(n *routingNode) { n.Config["decision"] = map[string]any{"destination_ids": []string{"alice"}} },
		"duplicate destinations": func(n *routingNode) {
			n.Config["decision"] = map[string]any{"function_id": 1, "destination_ids": []string{"a", "a"}}
		},
		"decision and ring group":   func(n *routingNode) { n.Config["ring_group_id"] = "team" },
		"ring group with decision":  func(n *routingNode) { n.Config["selection"] = "ring_group"; n.Config["ring_group_id"] = "team" },
		"unknown config field":      func(n *routingNode) { n.Config["queue_id"] = 7 },
		"ring group without a name": func(n *routingNode) { n.Config["selection"] = "ring_group"; delete(n.Config, "decision") },
	}
	for name, mutate := range cases {
		n := valid()
		mutate(&n)
		if _, _, err := parseQueueNode(n); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestQueueSimulationOutcomes(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	for mock, want := range map[string]string{"timeout": "timeout_end", "full": "full_end", "callback": "cb_end"} {
		s := simulateRoutingDefinition(f.def, routingSimulationContext{Queues: map[string]string{"q": mock}})
		if !s.Valid || s.TerminalNodeID != want || s.TerminalType != "hangup" {
			t.Fatalf("%s: %+v", mock, s)
		}
	}
	for _, input := range []routingSimulationContext{{}, {Queues: map[string]string{"q": "wait"}}} {
		s := simulateRoutingDefinition(f.def, input)
		if !s.Valid || s.TerminalType != "queue" || s.QueueID != "support" {
			t.Fatalf("waiting: %+v", s)
		}
	}
	if s := simulateRoutingDefinition(f.def, routingSimulationContext{Queues: map[string]string{"q": "answered"}}); s.Valid {
		t.Fatal("unknown mock outcome accepted")
	}
	if s := simulateRoutingDefinition(f.def, routingSimulationContext{Digits: map[string]string{"q": "9"}}); s.TerminalNodeID != "cb_end" {
		t.Fatalf("callback key: %+v", s)
	}
	// Without a full branch a full queue takes the timeout branch.
	def := f.def
	def.Nodes = nil
	for _, n := range f.def.Nodes {
		if n.ID == "full_end" {
			continue
		}
		if n.ID == "q" {
			n.Branches = map[string]string{"timeout": "timeout_end", "callback": "cb_end"}
		}
		def.Nodes = append(def.Nodes, n)
	}
	if s := simulateRoutingDefinition(def, routingSimulationContext{Queues: map[string]string{"q": "full"}}); s.TerminalNodeID != "timeout_end" {
		t.Fatalf("full without branch: %+v", s)
	}
}

func TestQueueReferenceValidation(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	node := f.def.Nodes[1]
	if errs := f.a.validateQueueNodeReferences("p1", node); len(errs) != 0 {
		t.Fatalf("valid queue step refused: %v", errs)
	}
	if errs := f.a.validateQueueNodeReferences("other", node); len(errs) == 0 {
		t.Fatal("another project's queue accepted")
	}
	off := false
	if _, err := f.a.saveCallQueue("p1", "support", "Support", queueSettings{}, &off); err != nil {
		t.Fatal(err)
	}
	if errs := f.a.validateQueueNodeReferences("p1", node); len(errs) == 0 {
		t.Fatal("disabled queue accepted")
	}
	on := true
	_, _ = f.a.saveCallQueue("p1", "support", "Support", queueSettings{}, &on)
	ring := routingNode{ID: "q", Type: "queue", Config: map[string]any{"queue_id": "support", "ring_group_id": "team"}, Branches: map[string]string{"timeout": "timeout_end"}}
	if errs := f.a.validateQueueNodeReferences("p1", ring); len(errs) != 0 {
		t.Fatalf("ring group queue refused: %v", errs)
	}
	ring.Config["ring_group_id"] = "nobody"
	if errs := f.a.validateQueueNodeReferences("p1", ring); len(errs) == 0 {
		t.Fatal("unknown ring group accepted")
	}
}

// ─── Runtime ───────────────────────────────────────────────────────────────

func TestQueueEntryOfferConnectAndEvents(t *testing.T) {
	f := newQueueFixture(t, queueSettings{MaxWaitSeconds: 60}, map[string]any{"priority": 3})
	p := f.join(t, "c1")
	if p.TerminalType != "queue" || p.QueueID != "support" || p.NodeID != "q" || p.HoldPrompt != "" {
		t.Fatalf("plan: %+v", p)
	}
	e := f.entry(t, "c1")
	if e.ID != "qe_c1_q" || e.Status != "waiting" || e.Priority != 3 || e.IntroText != "Welcome to support." || e.QueueID != "support" {
		t.Fatalf("entry: %+v", e)
	}
	entered, _ := time.Parse(time.RFC3339Nano, e.EnteredAt)
	deadline, _ := time.Parse(time.RFC3339Nano, e.DeadlineAt)
	if got := deadline.Sub(entered); got != 60*time.Second {
		t.Fatalf("deadline %v after entry", got)
	}
	d := f.decision(t, "c1", "pending")
	if d.QueueID != "support" || d.NodeID != "q" || d.DeadlineAt != e.DeadlineAt {
		t.Fatalf("round: %+v", d)
	}
	// The call stays alive until the queue deadline plus a margin.
	row := f.callRow(t, "c1")
	if expires, _ := time.Parse(time.RFC3339, row.StateExpiresAt); expires.Before(deadline) {
		t.Fatalf("call expires %s before the queue deadline %s", row.StateExpiresAt, e.DeadlineAt)
	}
	// Persisting the same plan again (a webhook replay) changes nothing.
	if err := f.a.persistRoutingExecution("c1", "p1", p); err != nil {
		t.Fatal(err)
	}
	if got := f.queueTopics(t, "c1"); strings.Join(got, ",") != "entered" {
		t.Fatalf("events after replay: %v", got)
	}

	if err := f.a.completeDecision(d, decisionResponse{DecisionID: d.ID, Action: "offer", DestinationID: "alice"}, ""); err != nil {
		t.Fatal(err)
	}
	e = f.entry(t, "c1")
	if e.Status != "offering" || e.Offers != 1 || e.LastOfferAt == "" {
		t.Fatalf("offering: %+v", e)
	}
	offers, err := f.db.activeRingOffers("c1", "p1")
	if err != nil || len(offers) != 1 || offers[0].DestinationID != "alice" {
		t.Fatalf("offers %+v %v", offers, err)
	}
	if ok, err := f.db.claimPendingCallForHuman("c1", "p1", "alice"); err != nil || !ok {
		t.Fatalf("claim %v %v", ok, err)
	}
	e = f.entry(t, "c1")
	if e.Status != "connected" || e.DestinationID != "alice" || e.ConnectedAt == "" || e.Reason != "answered" {
		t.Fatalf("connected: %+v", e)
	}
	if got := f.queueTopics(t, "c1"); strings.Join(got, ",") != "entered,offered,connected" {
		t.Fatalf("events: %v", got)
	}
	var payload map[string]any
	var raw string
	if err := f.db.db.QueryRow(`SELECT payload_json FROM call_events WHERE call_id='c1' AND topic='telephony.queue.connected'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(raw), &payload)
	if payload["queue_id"] != "support" || payload["destination_id"] != "alice" || payload["entry_id"] != "qe_c1_q" || payload["attempt"] != float64(1) || payload["caller"] != "+14155550101" {
		t.Fatalf("connected payload: %v", payload)
	}
	// Queued rounds are not announced one by one.
	var decisionEvents int
	_ = f.db.db.QueryRow(`SELECT COUNT(*) FROM call_events WHERE call_id='c1' AND topic LIKE 'telephony.routing.decision%'`).Scan(&decisionEvents)
	if decisionEvents > 1 {
		t.Fatalf("%d decision events for one accepted round", decisionEvents)
	}
}

func TestQueueAdmissionFullAndDisabled(t *testing.T) {
	f := newQueueFixture(t, queueSettings{MaxCallers: 1}, nil)
	f.join(t, "c1")
	p := f.join(t, "c2")
	if p.TerminalType != "hangup" || p.NodeID != "full_end" || p.RoutingResolution != "queue_full" || p.QueueFullID != "support" {
		t.Fatalf("full plan: %+v", p)
	}
	e := f.entry(t, "c2")
	if e.Status != "full" || e.Reason != "queue_full" || e.QueueID != "support" || e.NodeID != "q" {
		t.Fatalf("full record: %+v", e)
	}
	if got := f.queueTopics(t, "c2"); strings.Join(got, ",") != "left" {
		t.Fatalf("full events: %v", got)
	}
	// The caller already waiting keeps their place when routing resolves again.
	if again := f.plan(t, "c1"); again.TerminalType != "queue" {
		t.Fatalf("waiting caller turned away: %+v", again)
	}
	off := false
	if _, err := f.a.saveCallQueue("p1", "support", "Support", queueSettings{MaxCallers: 5}, &off); err != nil {
		t.Fatal(err)
	}
	if again := f.plan(t, "c1"); again.TerminalType != "queue" {
		t.Fatalf("disabling the queue dropped a waiting caller: %+v", again)
	}
	if p := f.plan(t, "c3"); p.RoutingResolution != "queue_full" {
		t.Fatalf("a disabled queue took a new caller: %+v", p)
	}
}

func TestQueueDispatchOrderOldestAndPriorityFirst(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	f.join(t, "c1")
	f.join(t, "c2")
	f.join(t, "c3")
	first := func() []string {
		t.Helper()
		ds, err := f.a.queueDispatchOrder(context.Background(), "p1", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, d := range ds {
			out = append(out, d.CallID)
		}
		return out
	}
	if got := first(); strings.Join(got, ",") != "c1" {
		t.Fatalf("oldest first: %v", got)
	}
	if _, err := f.db.db.Exec(`UPDATE call_queue_entries SET priority=5 WHERE call_id='c3'`); err != nil {
		t.Fatal(err)
	}
	// c1's round is ready but held back; its timer is cleared.
	if _, err := f.db.db.Exec(`UPDATE routing_decisions SET not_before=? WHERE call_id='c1'`, ringTime(time.Now().Add(-time.Second))); err != nil {
		t.Fatal(err)
	}
	if got := first(); strings.Join(got, ",") != "c3" {
		t.Fatalf("priority first: %v", got)
	}
	if d := f.decision(t, "c1", "pending"); d.NotBefore != "" {
		t.Fatalf("held-back round kept its timer: %q", d.NotBefore)
	}
	if _, err := f.db.db.Exec(`UPDATE routing_decisions SET status='running' WHERE call_id='c3'`); err != nil {
		t.Fatal(err)
	}
	if got := first(); len(got) != 0 {
		t.Fatalf("second round while one runs: %v", got)
	}
	// A round waiting for its retry time is not ready.
	if _, err := f.db.db.Exec(`UPDATE routing_decisions SET status='canceled' WHERE call_id='c3'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.db.Exec(`UPDATE routing_decisions SET not_before=? WHERE call_id='c1'`, ringTime(time.Now().Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	if got := first(); strings.Join(got, ",") != "c2" {
		t.Fatalf("not_before ignored: %v", got)
	}
	// A caller who hung up no longer holds the queue.
	if _, err := f.db.db.Exec(`UPDATE call_queue_entries SET status='abandoned' WHERE call_id='c2'`); err != nil {
		t.Fatal(err)
	}
	if got := first(); len(got) != 0 {
		t.Fatalf("abandoned caller dispatched: %v", got)
	}
}

func TestQueueWaitRetryWakeAndTimeout(t *testing.T) {
	f := newQueueFixture(t, queueSettings{MaxWaitSeconds: 60}, nil)
	f.join(t, "c1")
	d := f.decision(t, "c1", "pending")
	before := time.Now()
	if err := f.a.completeDecision(d, decisionResponse{DecisionID: d.ID, Action: "wait_retry", RetryAfterSec: 5}, ""); err != nil {
		t.Fatal(err)
	}
	if got := f.decision(t, "c1", "waiting"); got.ID != d.ID {
		t.Fatalf("first round: %+v", got)
	}
	next := f.decision(t, "c1", "pending")
	if next.NodeID != "q#2" || next.QueueID != "support" || f.currentNode(t, "c1") != "q#2" {
		t.Fatalf("second round: %+v at %s", next, f.currentNode(t, "c1"))
	}
	notBefore, err := time.Parse(time.RFC3339Nano, next.NotBefore)
	if err != nil || notBefore.Before(before.Add(4*time.Second)) || notBefore.After(time.Now().Add(6*time.Second)) {
		t.Fatalf("retry timer %q", next.NotBefore)
	}
	if e := f.entry(t, "c1"); e.Status != "waiting" || e.ID != "qe_c1_q" {
		t.Fatalf("entry moved on a new round: %+v", e)
	}
	if got := f.queueTopics(t, "c1"); strings.Join(got, ",") != "entered" {
		t.Fatalf("round events: %v", got)
	}

	// A wake starts the round now and tells the function who is free.
	if _, err := f.a.wakeQueues("p1", "nope", "", "api"); err == nil {
		t.Fatal("unknown queue woken")
	}
	if _, err := f.a.wakeQueues("p1", "support", "bad id!", "api"); err == nil {
		t.Fatal("invalid destination accepted")
	}
	woken, err := f.a.wakeQueues("p1", "support", "bob", "adviser_free")
	if err != nil || woken != 1 {
		t.Fatalf("wake %d %v", woken, err)
	}
	next = f.decision(t, "c1", "pending")
	if next.NotBefore != "" {
		t.Fatalf("wake left the timer: %q", next.NotBefore)
	}
	raw, deadline, err := f.a.queueDecisionRequest(next)
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		ProjectID       string         `json:"project_id"`
		DeadlineAt      string         `json:"deadline_at"`
		TotalDeadlineAt string         `json:"total_deadline_at"`
		Queue           map[string]any `json:"queue"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		t.Fatal(err)
	}
	e := f.entry(t, "c1")
	q := request.Queue
	if q["queue_id"] != "support" || q["entry_id"] != e.ID || q["position"] != float64(1) || q["waiting_callers"] != float64(1) || q["wake_reason"] != "adviser_free" || q["freed_destination_id"] != "bob" || q["priority"] != float64(0) {
		t.Fatalf("queue facts: %v", q)
	}
	if request.DeadlineAt != deadline || request.TotalDeadlineAt != e.DeadlineAt || deadline > e.DeadlineAt {
		t.Fatalf("deadlines: request %s / %s, entry %s", request.DeadlineAt, request.TotalDeadlineAt, e.DeadlineAt)
	}
	if at, _ := time.Parse(time.RFC3339Nano, deadline); at.After(time.Now().Add(2100 * time.Millisecond)) {
		t.Fatalf("function deadline %s beyond timeout_ms", deadline)
	}

	// Once the caller's wait is over, the next round takes the timeout branch.
	if _, err := f.db.db.Exec(`UPDATE call_queue_entries SET deadline_at=? WHERE id=?`, ringTime(time.Now().Add(-time.Second)), e.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.a.completeDecision(next, decisionResponse{DecisionID: next.ID, Action: "wait_retry", RetryAfterSec: 5}, ""); err != nil {
		t.Fatal(err)
	}
	done := f.decision(t, "c1", "exhausted")
	if done.ID != next.ID || done.Reason != "queue_timeout" {
		t.Fatalf("timeout round: %+v", done)
	}
	var plan inboundRoutingPlan
	_ = json.Unmarshal([]byte(done.PlanJSON), &plan)
	if plan.NodeID != "timeout_end" || plan.TerminalType != "hangup" || plan.RoutingResolution != "queue_timeout" {
		t.Fatalf("timeout plan: %+v", plan)
	}
	e = f.entry(t, "c1")
	if e.Status != "timed_out" || e.Reason != "max_wait" || e.EndedAt == "" {
		t.Fatalf("timed out entry: %+v", e)
	}
	if got := f.queueTopics(t, "c1"); strings.Join(got, ",") != "entered,left" {
		t.Fatalf("timeout events: %v", got)
	}
	if _, _, err := f.a.queueDecisionRequest(next); err == nil {
		t.Fatal("request built for a caller who left the queue")
	}
}

func TestQueueRoundTimeoutRetriesUntilQueueDeadline(t *testing.T) {
	f := newQueueFixture(t, queueSettings{MaxWaitSeconds: 60}, nil)
	f.join(t, "c1")
	d := f.decision(t, "c1", "pending")
	// A function that fails or times out does not end the wait.
	if err := f.a.completeDecision(d, decisionResponse{}, "function_failed"); err != nil {
		t.Fatal(err)
	}
	next := f.decision(t, "c1", "pending")
	if next.NodeID != "q#2" {
		t.Fatalf("after a failed function: %+v", next)
	}
	// An offer the policy cannot make (adviser not in the step) retries too.
	if err := f.a.completeDecision(next, decisionResponse{DecisionID: next.ID, Action: "offer", DestinationID: "carol"}, ""); err != nil {
		t.Fatal(err)
	}
	if third := f.decision(t, "c1", "pending"); third.NodeID != "q#3" || third.NotBefore == "" {
		t.Fatalf("after an unusable offer: %+v", third)
	}
	if e := f.entry(t, "c1"); e.Status != "waiting" {
		t.Fatalf("entry: %+v", e)
	}
}

func TestQueueFallbackActionLeavesThroughTimeoutBranch(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	f.join(t, "c1")
	d := f.decision(t, "c1", "pending")
	if err := f.a.completeDecision(d, decisionResponse{DecisionID: d.ID, Action: "fallback"}, ""); err != nil {
		t.Fatal(err)
	}
	if f.currentNode(t, "c1") != "timeout_end" {
		t.Fatalf("fallback went to %s", f.currentNode(t, "c1"))
	}
	if e := f.entry(t, "c1"); e.Status != "left" {
		t.Fatalf("entry after fallback: %+v", e)
	}
}

func TestQueueCallbackKey(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	p := f.join(t, "c1")
	var ex routingExecutionContext
	_ = json.Unmarshal([]byte(p.ContextJSON), &ex)
	if err := f.db.insertRoute(ex.Route); err != nil {
		t.Fatal(err)
	}
	row := f.callRow(t, "c1")
	row.RouteID = ex.Route.ID
	// Move to a later round: the key still names the queue step.
	d := f.decision(t, "c1", "pending")
	if err := f.a.completeDecision(d, decisionResponse{DecisionID: d.ID, Action: "wait_retry", RetryAfterSec: 2}, ""); err != nil {
		t.Fatal(err)
	}
	row = f.callRow(t, "c1")
	row.RouteID = ex.Route.ID
	_, other, err := f.a.routingPlanForCall(row, map[string]string{"q": "5"})
	if err != nil || other.TerminalType != "queue" || other.NodeID != "q#2" {
		t.Fatalf("another key left the queue: %+v %v", other, err)
	}
	_, plan, err := f.a.routingPlanForCall(row, map[string]string{"q": "9"})
	if err != nil || plan.NodeID != "cb_end" || plan.RoutingResolution != "queue_callback" {
		t.Fatalf("callback plan: %+v %v", plan, err)
	}
	if err := f.a.updateCallRoutingPlan(row, plan); err != nil {
		t.Fatal(err)
	}
	e := f.entry(t, "c1")
	if e.Status != "callback" || e.Reason != "caller_requested_callback" {
		t.Fatalf("callback entry: %+v", e)
	}
	var resolution string
	_ = f.db.db.QueryRow(`SELECT routing_resolution FROM calls WHERE id='c1'`).Scan(&resolution)
	if resolution != "queue_callback" {
		t.Fatalf("call resolution %q", resolution)
	}
	// The pending round is canceled once it runs: the call moved on.
	pending := f.decision(t, "c1", "pending")
	if err := f.a.completeDecision(pending, decisionResponse{DecisionID: pending.ID, Action: "offer", DestinationID: "alice"}, ""); err != nil {
		t.Fatal(err)
	}
	if got := f.decision(t, "c1", "canceled"); got.ID != pending.ID {
		t.Fatalf("stale round: %+v", got)
	}
	if offers, _ := f.db.activeRingOffers("c1", "p1"); len(offers) != 0 {
		t.Fatalf("a caller who asked for a callback was offered: %+v", offers)
	}
}

func TestQueueHangupSweepAndAdviserFreeWake(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	f.join(t, "c1")
	f.join(t, "c2")
	f.join(t, "c3")
	if _, err := f.db.db.Exec(`UPDATE calls SET status='completed' WHERE id IN ('c1','c2')`); err != nil {
		t.Fatal(err)
	}
	f.a.queueCallTransition(f.callRow(t, "c1"))
	if e := f.entry(t, "c1"); e.Status != "abandoned" || e.Reason != "caller_hung_up" {
		t.Fatalf("hangup: %+v", e)
	}
	// c2 ended without the transition hook (a restart): the sweep closes it.
	if err := f.a.runQueueSweep(context.Background(), f.ctx); err != nil {
		t.Fatal(err)
	}
	if e := f.entry(t, "c2"); e.Status != "abandoned" || e.Reason != "call_ended" {
		t.Fatalf("sweep: %+v", e)
	}
	if e := f.entry(t, "c3"); e.Status != "waiting" {
		t.Fatalf("sweep closed a live caller: %+v", e)
	}
	// An adviser hanging up wakes the queues for the callers still waiting.
	if _, err := f.db.db.Exec(`UPDATE routing_decisions SET not_before=? WHERE call_id='c3'`, ringTime(time.Now().Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	f.a.queueCallTransition(&callRow{ID: "adviser-call", ProjectID: "p1", Status: "completed", PeerKind: peerKindHuman, MediaConnectedAt: ringTime(time.Now()), RoutingDestinationID: "alice"})
	deadline := time.Now().Add(2 * time.Second)
	for {
		var reason, freed string
		_ = f.db.db.QueryRow(`SELECT wake_reason,wake_destination_id FROM call_queues WHERE id='support'`).Scan(&reason, &freed)
		if reason == "adviser_free" && freed == "alice" && f.decision(t, "c3", "pending").NotBefore == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no wake: %q %q", reason, freed)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestQueueRingGroupSelection(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, map[string]any{"selection": "ring_group", "ring_group_id": "team", "decision": nil, "retry_seconds": 3})
	f.join(t, "c1")
	f.join(t, "c2")
	d1 := f.decision(t, "c1", "pending")
	q, err := f.a.queueStepOfDecision(d1)
	if err != nil || q.Selection != "ring_group" {
		t.Fatalf("step: %+v %v", q, err)
	}
	var raw string
	_ = f.db.db.QueryRow(`SELECT context_json FROM call_route_executions WHERE call_id='c1'`).Scan(&raw)
	var ex routingExecutionContext
	_ = json.Unmarshal([]byte(raw), &ex)
	if r, reason := f.a.localQueueRingDecision(d1, ex, q); r.Action != "offer" || reason != "" {
		t.Fatalf("free advisers: %+v %s", r, reason)
	}
	// Both advisers on another call: wait and retry.
	for _, id := range []string{"alice", "bob"} {
		if _, err := f.db.db.Exec(`INSERT INTO phone_capacity(call_id,project_id,principal,destination_id) VALUES('c2','p1',?,?)`, phoneTestIdentity(id).key(), id); err != nil {
			t.Fatal(err)
		}
	}
	if r, _ := f.a.localQueueRingDecision(d1, ex, q); r.Action != "wait_retry" || r.RetryAfterSec != 3 {
		t.Fatalf("busy advisers: %+v", r)
	}
	if _, err := f.db.db.Exec(`DELETE FROM phone_capacity`); err != nil {
		t.Fatal(err)
	}
	if err := f.a.completeDecision(d1, decisionResponse{DecisionID: d1.ID, Action: "offer"}, ""); err != nil {
		t.Fatal(err)
	}
	offers, err := f.db.activeRingOffers("c1", "p1")
	if err != nil || len(offers) != 2 {
		t.Fatalf("group offers: %+v %v", offers, err)
	}
	if e := f.entry(t, "c1"); e.Status != "offering" {
		t.Fatalf("entry: %+v", e)
	}
	// The group rings one caller at a time: c2 waits while c1 is offered.
	d2 := f.decision(t, "c2", "pending")
	if busy, err := f.a.queueRingGroupBusy(d2); err != nil || !busy {
		t.Fatalf("group busy %v %v", busy, err)
	}
	if ds, _ := f.a.queueDispatchOrder(context.Background(), "p1", time.Now()); len(ds) != 0 {
		t.Fatalf("c2 dispatched while c1 rings: %+v", ds)
	}
	// Nobody answers: c1 returns to the queue for its next round.
	if _, err := f.db.db.Exec(`UPDATE call_ring_runs SET status='exhausted' WHERE call_id='c1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.db.Exec(`UPDATE call_offers SET status='expired' WHERE call_id='c1'`); err != nil {
		t.Fatal(err)
	}
	if err := f.a.finishRingRun(f.ctx, "ring_c1_q", "c1", "q"); err != nil {
		t.Fatal(err)
	}
	if e := f.entry(t, "c1"); e.Status != "waiting" || e.Offers != 1 {
		t.Fatalf("after no answer: %+v", e)
	}
	next := f.decision(t, "c1", "pending")
	if next.NodeID != "q#2" || next.NotBefore == "" {
		t.Fatalf("next round: %+v", next)
	}
	if ds, _ := f.a.queueDispatchOrder(context.Background(), "p1", time.Now()); len(ds) != 1 || ds[0].CallID != "c2" {
		t.Fatalf("c2 not served after c1's offer ended: %+v", ds)
	}
}

func TestQueueStatistics(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	f.join(t, "c1") // waiting now
	base := time.Now().Add(-10 * time.Minute)
	add := func(id, status string, connectAfter, endAfter time.Duration) {
		t.Helper()
		connected, ended := "", ""
		if connectAfter > 0 {
			connected = ringTime(base.Add(connectAfter))
		}
		if endAfter > 0 {
			ended = ringTime(base.Add(endAfter))
		}
		if _, err := f.db.db.Exec(`INSERT INTO call_queue_entries(id,project_id,queue_id,call_id,node_id,status,entered_at,deadline_at,connected_at,ended_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			id, "p1", "support", "c1", "q", status, ringTime(base), ringTime(base.Add(5*time.Minute)), connected, ended); err != nil {
			t.Fatal(err)
		}
	}
	add("s1", "connected", 10*time.Second, 10*time.Second)
	add("s2", "connected", 40*time.Second, 40*time.Second)
	add("s3", "abandoned", 0, 20*time.Second)
	add("s4", "timed_out", 0, 5*time.Minute)
	add("s5", "callback", 0, time.Minute)
	add("s6", "full", 0, time.Second)
	add("s7", "left", 0, time.Second)
	result, err := f.a.queueStatistics("p1", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	stats := result["queues"].([]*queueStats)
	if len(stats) != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	s := stats[0]
	want := queueStats{QueueID: "support", Name: "Support", Entered: 8, Connected: 2, Abandoned: 1, TimedOut: 1, Callback: 1, Full: 1, Left: 1, WaitingNow: 1,
		AnsweredWithin30s: 1, AvgWaitAnswered: 25, MaxWaitAnswered: 40, AvgWaitAbandoned: 20, AnswerRate: 28.6, ServiceLevel30s: 14.3}
	s.sumAnswered, s.sumAbandoned = 0, 0
	if *s != want {
		t.Fatalf("stats\n got %+v\nwant %+v", *s, want)
	}
	old := time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
	older := time.Now().Add(-47 * time.Hour).UTC().Format(time.RFC3339)
	if r, err := f.a.queueStatistics("p1", "support", old, older); err != nil || r["queues"].([]*queueStats)[0].Entered != 0 {
		t.Fatalf("range filter: %+v %v", r, err)
	}
	for _, args := range [][3]string{{"nope", "", ""}, {"", "yesterday", ""}, {"", older, old}, {"", time.Now().Add(-100 * 24 * time.Hour).UTC().Format(time.RFC3339), ""}} {
		if _, err := f.a.queueStatistics("p1", args[0], args[1], args[2]); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestQueueLiveViewAndSnapshot(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	f.join(t, "c1")
	live, err := f.a.liveCallsWidget(context.Background(), "p1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	calls := live["calls"].([]liveWidgetCall)
	if len(calls) != 1 || calls[0].Phase != "queued" || calls[0].Queue != "Support" || calls[0].AnsweredBy != "" {
		t.Fatalf("live calls: %+v", calls)
	}
	if summary := live["summary"].(map[string]int); summary["queued"] != 1 || summary["ringing"] != 0 {
		t.Fatalf("summary: %v", summary)
	}
	w := httptest.NewRecorder()
	f.a.routingSnapshot(w, "p1")
	var snapshot struct {
		Queues []struct {
			ID      string `json:"id"`
			Waiting int    `json:"waiting"`
		} `json:"queues"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil || len(snapshot.Queues) != 1 || snapshot.Queues[0].ID != "support" || snapshot.Queues[0].Waiting != 1 {
		t.Fatalf("snapshot %d %s: %v", w.Code, w.Body.String(), err)
	}
	status, err := f.a.toolQueuesStatus(context.Background(), f.ctx, map[string]any{"queue_id": "support"})
	if err != nil {
		t.Fatal(err)
	}
	entries := status.(map[string]any)["entries"].([]queueEntryPublic)
	if len(entries) != 1 || entries[0].CallID != "c1" || entries[0].Position != 1 || entries[0].Caller != "+14155550101" {
		t.Fatalf("status entries: %+v", entries)
	}
}

func TestQueueToolsAndBoundServiceBoundary(t *testing.T) {
	ctx := softphoneTestCtx(t)
	app := &App{installID: 42}
	bound := &sdk.Caller{AppInstallID: 3, AppName: "tests"}
	save := func() map[string]any {
		return toolArgs(t, `{"id": "support", "name": "Support", "settings": {"max_wait_seconds": 120, "periodic_message": {"announce_position": true}}}`)
	}
	for name, args := range map[string]map[string]any{
		"telephony_queues_save":   save(),
		"telephony_queues_list":   {},
		"telephony_queues_status": {},
		"telephony_queues_stats":  {},
	} {
		result, err := callAccessTool(t, app, ctx, bound, name, args)
		if failure, ok := result.(map[string]any); err != nil || !ok || failure["ok"] != false {
			t.Fatalf("%s: bound app allowed: %#v %v", name, result, err)
		}
	}
	if queues, _ := app.listCallQueues("project-a"); len(queues) != 0 {
		t.Fatalf("a refused caller saved a queue: %+v", queues)
	}
	saved, err := callAccessTool(t, app, ctx, nil, "telephony_queues_save", save())
	if err != nil {
		t.Fatal(err)
	}
	if q := saved.(map[string]any)["queue"].(*callQueueRow); q.Settings.PeriodicMessage.PositionText != queueDefaultPositionMsg || q.Settings.MaxWaitSeconds != 120 {
		t.Fatalf("saved: %+v", q)
	}
	if _, err := callAccessTool(t, app, ctx, nil, "telephony_queues_save", toolArgs(t, `{"name": "X", "settings": {"music_url": "x"}}`)); err == nil {
		t.Fatal("unknown settings field accepted")
	}
	list, err := callAccessTool(t, app, ctx, nil, "telephony_queues_list", map[string]any{})
	if err != nil || len(list.(map[string]any)["queues"].([]map[string]any)) != 1 {
		t.Fatalf("list: %#v %v", list, err)
	}
	if _, err := callAccessTool(t, app, ctx, nil, "telephony_queues_status", map[string]any{"queue_id": "nope"}); err == nil {
		t.Fatal("status of an unknown queue")
	}
	if _, err := callAccessTool(t, app, ctx, nil, "telephony_queues_stats", map[string]any{"queue_id": "support"}); err != nil {
		t.Fatal(err)
	}
	// The CRM wake stays open to bound services: it changes no configuration.
	woken, err := callAccessTool(t, app, ctx, bound, "telephony_queue_wake", map[string]any{"queue_id": "support", "destination_id": "alice"})
	if err != nil || woken.(map[string]any)["woken"] != 0 {
		t.Fatalf("bound wake: %#v %v", woken, err)
	}
	var reason, freed string
	_ = ctx.AppDB().QueryRow(`SELECT wake_reason,wake_destination_id FROM call_queues WHERE id='support'`).Scan(&reason, &freed)
	if reason != "api" || freed != "alice" {
		t.Fatalf("wake not recorded: %q %q", reason, freed)
	}
	if _, err := callAccessTool(t, app, ctx, nil, "telephony_queue_wake", map[string]any{"queue_id": "nope"}); err == nil {
		t.Fatal("unknown queue woken")
	}
}

// ─── Audio helpers ─────────────────────────────────────────────────────────

func TestQueueAudioHelpers(t *testing.T) {
	if got := queuePositionText("Vous êtes le {position}e. {position}!", 3); got != "Vous êtes le 3e. 3!" {
		t.Fatalf("position text %q", got)
	}
	state := telnyxQueueClientState("qe_c1_q", 7)
	if entry, seq, ok := parseTelnyxQueueClientState(state); !ok || entry != "qe_c1_q" || seq != 7 {
		t.Fatalf("client state round trip: %s %d %v", entry, seq, ok)
	}
	for _, bad := range []string{"", "not base64!", "aGVsbG8=", telnyxQueueClientState("", 1)} {
		if _, _, ok := parseTelnyxQueueClientState(bad); ok {
			t.Fatalf("parsed %q", bad)
		}
	}
	for state, want := range map[string]struct {
		kind string
		n    int
	}{"greeting:2": {"greeting", 2}, "music": {"music", 0}, "": {"", 0}, "message:0": {"message", 0}} {
		if kind, n := queueAudioStep(state); kind != want.kind || n != want.n {
			t.Fatalf("%q → %s %d", state, kind, n)
		}
	}
	now := time.Now()
	if at := queueNextMessageAt(queueSettings{}, now); at != "" {
		t.Fatalf("no periodic message, next at %q", at)
	}
	if at := queueNextMessageAt(queueSettings{PeriodicMessage: queuePeriodicMessage{Text: "x", EverySeconds: 30}}, now); at != ringTime(now.Add(30*time.Second)) {
		t.Fatalf("next message at %q", at)
	}

	var loads atomic.Int32
	key := "test:" + t.Name() + ":" + strconv.FormatInt(time.Now().UnixNano(), 10)
	load := func() ([]int16, error) { loads.Add(1); return []int16{1, 2, 3}, nil }
	for range 3 {
		if pcm, err := cachedQueueAudio(key, load); err != nil || len(pcm) != 3 {
			t.Fatalf("cache: %v %v", pcm, err)
		}
	}
	if loads.Load() != 1 {
		t.Fatalf("decoded %d times", loads.Load())
	}
	if _, err := cachedQueueAudio(key+":fail", func() ([]int16, error) { return nil, errors.New("down") }); err == nil {
		t.Fatal("load error swallowed")
	}
	if _, err := cachedQueueAudio(key+":fail", load); err != nil {
		t.Fatal("a failed load was cached")
	}
}

func TestQueueMusicSource(t *testing.T) {
	f := newQueueFixture(t, queueSettings{}, nil)
	src, err := f.a.queueMusicSource("p1", queueSettings{})
	if err != nil || !src.none() {
		t.Fatalf("no hold music: %+v %v", src, err)
	}
	if _, err := f.db.db.Exec(`INSERT INTO call_control_settings(project_id,hold_music_url,hold_music_storage_file_id,updated_at) VALUES('p1','https://example.com/hold.mp3',0,?)`, ringTime(time.Now())); err != nil {
		t.Fatal(err)
	}
	if src, _ = f.a.queueMusicSource("p1", queueSettings{}); src.url != "https://example.com/hold.mp3" {
		t.Fatalf("project hold music: %+v", src)
	}
	if src, _ = f.a.queueMusicSource("p1", queueSettings{Music: queueMusic{Off: true}}); !src.none() {
		t.Fatalf("music off: %+v", src)
	}
	if src, _ = f.a.queueMusicSource("p1", queueSettings{Music: queueMusic{StorageFileID: 12}}); src.fileID != 12 || src.key() != "file:p1:12" {
		t.Fatalf("queue file: %+v", src)
	}
	if src, _ = f.a.queueMusicSource("p1", queueSettings{Music: queueMusic{URL: "https://example.com/q.mp3"}}); src.url != "https://example.com/q.mp3" || src.key() != "url:https://example.com/q.mp3" {
		t.Fatalf("queue url: %+v", src)
	}
	if position := f.a.queueCallerPosition("c1"); position != 0 {
		t.Fatalf("position of a caller not queued: %d", position)
	}
	f.join(t, "c1")
	f.join(t, "c2")
	if a, b := f.a.queueCallerPosition("c1"), f.a.queueCallerPosition("c2"); a != 1 || b != 2 {
		t.Fatalf("positions %d %d", a, b)
	}
}
