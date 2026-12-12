package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func collaborationChain(t *testing.T) []publishedTaskEvent {
	t.Helper()
	ctx, p := newEventBusEnv(t)
	a := &App{}
	p.agents[43] = &sdk.PlatformAgent{ID: 43, ProjectID: testProject, Name: "Producer"}
	p.attached[43] = true
	ask := resultMap(t)(a.toolAsk(callerCtx(41, "main"), ctx, map[string]any{"to": "42", "message": "private request"}))
	parent := ask["task_id"].(int64)
	child := resultMap(t)(a.toolAsk(callerCtx(42, "main"), ctx, map[string]any{"to": "43", "message": "private assignment", "intent": "delegation", "parent_task_id": fmt.Sprint(parent)}))
	if !ask["pending"].(bool) || !child["pending"].(bool) || parent == child["task_id"] {
		t.Fatal(ask, child)
	}
	resultMap(t)(a.toolReply(callerCtx(43, "worker"), ctx, map[string]any{"task_id": child["task_id"], "message": "private result"}))
	resultMap(t)(a.toolReply(callerCtx(42, "main"), ctx, map[string]any{"task_id": parent, "message": "private summary"}))
	if len(p.threadEvents) != 0 || len(p.events) != 2 {
		t.Fatal("unexpected legacy delivery", p.events, p.threadEvents)
	}
	if err := flushTaskEvents(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	return p.published
}

func movements(t *testing.T, events []publishedTaskEvent) []string {
	t.Helper()
	m := (&App{}).Manifest()
	var got []string
	for _, e := range events {
		raw, err := json.Marshal(e.Data)
		if err != nil {
			t.Fatal(err)
		}
		projected, err := m.Provides.ProjectActivity(m.Name, e.Topic, raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if projected == nil {
			continue
		}
		data, _ := json.Marshal(projected.Metadata)
		if strings.Contains(string(data), "private") {
			t.Fatal("message leaked to activity")
		}
		c := projected.Metadata.Collaboration
		got = append(got, fmt.Sprintf("%d>%d %s %s/%s", c.SenderAgentID, c.RecipientAgentID, c.Action, c.CorrelationID, projected.Metadata.TraceID))
	}
	return got
}

func TestCollaborationDelegationChain(t *testing.T) {
	events := collaborationChain(t)
	want := []string{"41>42 sent 1/1", "42>43 handoff 2/1", "43>42 replied 2/1", "42>41 replied 1/1"}
	if got := movements(t, events); !reflect.DeepEqual(got, want) {
		t.Fatalf("movements %v", got)
	}
	if len(events) != 6 {
		t.Fatalf("want 4 messages plus 2 terminal aliases, got %v", events)
	}
	for i, e := range events {
		data := e.Data.(map[string]any)
		if e.ProjectID != testProject || data["local"] != true || data["message_id"] == nil || e.EventID == "" {
			t.Fatal(e)
		}
		if (i >= 2) != (data["notification"] == "requester") {
			t.Fatal(e)
		}
		if i == 1 && (data["kind"] != "ask" || fmt.Sprint(data["parent_task_id"]) != "1") {
			t.Fatal(e)
		}
	}
}

func TestConsultationAndParentScope(t *testing.T) {
	ctx, p := newEventBusEnv(t)
	a := &App{}
	ask := resultMap(t)(a.toolAsk(callerCtx(41, "main"), ctx, map[string]any{"to": "42", "message": "ask"}))
	for _, args := range []map[string]any{
		{"intent": "unknown"}, {"parent_task_id": "0"}, {"parent_task_id": ask["task_id"]}, {"parent_task_id": 1.5},
	} {
		args["to"] = "42"
		args["message"] = "bad"
		if _, err := a.toolAsk(callerCtx(41, "main"), ctx, args); err == nil {
			t.Fatal(args)
		}
	}
	resultMap(t)(a.toolAsk(callerCtx(42, "main"), ctx, map[string]any{"to": "41", "message": "advice", "intent": "consultation", "parent_task_id": "1"}))
	if got := movements(t, p.published); !reflect.DeepEqual(got, []string{"41>42 sent 1/1", "42>41 sent 2/1"}) {
		t.Fatal(got)
	}
}

func TestFollowUpsAndDeliveryFailures(t *testing.T) {
	ctx, p := newEventBusEnv(t)
	a := &App{}
	ask := resultMap(t)(a.toolAsk(callerCtx(41, "main"), ctx, map[string]any{"to": "42", "message": "ask"}))
	id := ask["task_id"].(int64)
	resultMap(t)(a.toolReply(callerCtx(42, "main"), ctx, map[string]any{"task_id": id, "message": "clarify", "status": "input_required"}))
	p.failSend = true
	p.failThread = true
	args := map[string]any{"task_id": id, "message": "same"}
	if _, err := a.toolSend(callerCtx(41, "main"), ctx, args); err == nil {
		t.Fatal("send succeeded")
	}
	task, err := getTask(ctx.AppDB(), testProject, id)
	if err != nil || task.Status != "input_required" {
		t.Fatal(task, err)
	}
	p.failThread = false
	for _, sender := range []int64{41, 41, 41, 42} {
		resultMap(t)(a.toolSend(callerCtx(sender, "main"), ctx, args))
	}
	resultMap(t)(a.toolReply(callerCtx(41, "main"), ctx, map[string]any{"task_id": id, "message": "withdraw", "status": "canceled"}))
	resultMap(t)(a.toolSend(callerCtx(42, "main"), ctx, args))
	if _, err := a.toolSend(callerCtx(41, "main"), ctx, map[string]any{"to": "42", "message": "failed"}); err == nil {
		t.Fatal("offline target reached")
	}
	p.failSend = false
	resultMap(t)(a.toolSend(callerCtx(41, "main"), ctx, map[string]any{"to": "42", "message": "hello"}))
	want := []string{"41>42 sent 1/1", "42>41 replied 1/1", "41>42 failed 1/1", "41>42 sent 1/1", "41>42 sent 1/1", "41>42 sent 1/1", "42>41 sent 1/1", "41>42 sent 1/1", "42>41 sent 1/1", "41>42 failed 2/2", "41>42 sent 3/3"}
	if got := movements(t, p.published); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	seen := map[string]bool{}
	for _, e := range p.published {
		d := e.Data.(map[string]any)
		if seen[e.EventID] || (d["leg"] == "follow_up" && (d["notification"] != nil || e.Topic != "task.updated")) {
			t.Fatal(e)
		}
		seen[e.EventID] = true
	}
}

func TestNonAgentUpdatesAndRemoteLegs(t *testing.T) {
	ctx, p := newEventBusEnv(t)
	for _, direction := range []string{"inbound", "outbound", "local"} {
		from, to := int64(41), int64(42)
		if direction == "inbound" {
			from = 0
		}
		if direction == "outbound" {
			to = 0
		}
		task, err := createTask(ctx.AppDB(), &Task{Kind: "ask", Status: "submitted", Direction: direction, ProjectID: testProject, FromAgentID: from, ToAgentID: to})
		if err != nil {
			t.Fatal(err)
		}
		if direction != "local" {
			if err := recordLeg(ctx, task, "ask", from, to, "private"); err != nil {
				t.Fatal(err)
			}
		} else {
			to = 0
		}
		task.Status = "failed"
		saved, err := saveReply(ctx.AppDB(), task, to, from, "failed", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		saved.publish(ctx)
	}
	if got := movements(t, p.published); len(got) != 0 {
		t.Fatal(got)
	}
	for _, e := range p.published {
		d := e.Data.(map[string]any)
		if d["local"] != false || (d["message_from"] != nil && d["message_to"] != nil) {
			t.Fatal(e)
		}
	}
}

func TestOutboxReplaysUnacknowledgedLeg(t *testing.T) {
	ctx, p := newEventBusEnv(t)
	a := &App{}
	resultMap(t)(a.toolSend(callerCtx(41, "main"), ctx, map[string]any{"to": "42", "message": "hello"}))
	if len(p.published) != 1 {
		t.Fatal(p.published)
	}
	// Simulate process loss after acceptance but before storing the acknowledgement.
	if _, err := ctx.AppDB().Exec("UPDATE a2a_event_outbox SET published=0"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := flushTaskEvents(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.events) != 1 || len(p.published) != 2 || !reflect.DeepEqual(p.published[0], p.published[1]) {
		t.Fatal(p.published)
	}
}

func TestOnlyVerifiedProjectParticipantsProject(t *testing.T) {
	ctx, p := newEventBusEnv(t)
	a := &App{}
	resultMap(t)(a.toolAsk(callerCtx(41, "main"), ctx, map[string]any{"to": "42", "message": "request"}))
	p.agents[41].ProjectID = "elsewhere"
	resultMap(t)(a.toolReply(callerCtx(42, "main"), ctx, map[string]any{"task_id": "1", "message": "reply"}))
	if got := movements(t, p.published); !reflect.DeepEqual(got, []string{"41>42 sent 1/1"}) {
		t.Fatal(got)
	}
}

func TestWorkingAndFailedRepliesKeepTheirActualSender(t *testing.T) {
	ctx, p := newEventBusEnv(t)
	a := &App{}
	resultMap(t)(a.toolAsk(callerCtx(41, "main"), ctx, map[string]any{"to": "42", "message": "request"}))
	for _, status := range []string{"working", "failed"} {
		resultMap(t)(a.toolReply(callerCtx(42, "worker"), ctx, map[string]any{"task_id": "1", "message": status, "status": status}))
	}
	if got := movements(t, p.published); !reflect.DeepEqual(got, []string{"41>42 sent 1/1", "42>41 replied 1/1", "42>41 replied 1/1"}) {
		t.Fatal(got)
	}
	if len(p.published) != 4 || p.published[3].Topic != "task.failed" {
		t.Fatal(p.published)
	}
}
