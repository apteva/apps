package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

type recordBus struct {
	events      []missionEvent
	topics, ids []string
	offline     bool
}

func (b *recordBus) PublishAppEvent(project, key, topic string, data any) error {
	if project != testProject {
		return fmt.Errorf("unexpected project %s", project)
	}
	b.events = append(b.events, data.(missionEvent))
	b.ids = append(b.ids, key)
	b.topics = append(b.topics, topic)
	if b.offline {
		return errors.New("lost acknowledgement")
	}
	return nil
}

func readActivity(t *testing.T, s *store) []*sdk.ProjectedActivity {
	t.Helper()
	b := &recordBus{}
	for {
		sent, err := s.publishNext(b)
		if err != nil {
			t.Fatal(err)
		}
		if !sent {
			break
		}
	}
	manifest := (&App{}).Manifest()
	var result []*sdk.ProjectedActivity
	for i, e := range b.events {
		raw, _ := json.Marshal(e)
		if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "budget") || strings.Contains(string(raw), "pricing") {
			t.Fatalf("private data: %s", raw)
		}
		item, err := manifest.Provides.ProjectActivity("missions", b.topics[i], raw)
		if err != nil || item == nil || item.Metadata.Mission == nil {
			t.Fatalf("projection of %s: %+v %v", raw, item, err)
		}
		if i > 0 && e.Revision <= b.events[i-1].Revision {
			t.Fatal("revision went backwards")
		}
		result = append(result, item)
	}
	return result
}

func TestMissionActivityLifecycle(t *testing.T) {
	f := newFixture(t)
	args := map[string]any{"idempotency_key": "private", "budget_usd": 13, "checks": []any{map[string]any{"statement": "private first", "weight": 75}, map[string]any{"statement": "private second", "weight": 25}}}
	id := f.startMission(args)
	f.startMission(args)
	evidence := func(n int) {
		f.must(lead, "mission_check", map[string]any{"mission_id": id, "check": n, "evidence": "private evidence"})
	}
	score := func(n, value int) {
		f.must(judge, "mission_check", map[string]any{"mission_id": id, "check": n, "percent": value, "reason": "private reasoning"})
	}
	evidence(1)
	score(1, 100)
	score(1, 100)
	events := readActivity(t, f.app.store)
	if len(events) != 4 || events[0].Type != "mission.created" || events[1].Type != "mission.assigned" || events[2].Type != "mission.started" || events[3].Type != "mission.progress" {
		t.Fatalf("unexpected start: %+v", events)
	}
	if events[0].Metadata.Mission.AgentID != lead || events[1].Metadata.Mission.AgentID != lead {
		t.Fatal("missing lead")
	}
	saved := events[3].Metadata.Snapshot
	if saved == nil || saved.Completed != 75 || saved.Total != 100 {
		t.Fatalf("snapshot: %+v", saved)
	}
	score(1, 80)
	score(1, 100)
	for _, action := range []string{"pause", "resume", "resume"} {
		if err := f.app.control(f.ctx, f.mission(id), action, controlBody{}); err != nil {
			t.Fatal(err)
		}
	}
	evidence(2)
	score(2, 100)
	if f.mission(id).Status != statusRunning {
		t.Fatal("score closed the mission")
	}
	f.must(lead, "mission_finish", map[string]any{"mission_id": id, "summary": "private summary"})
	events = readActivity(t, f.app.store)
	var got []string
	for _, item := range events {
		snap := item.Metadata.Snapshot
		if snap == nil || snap.Revision <= saved.Revision {
			t.Fatalf("snapshot: %+v", snap)
		}
		saved = snap
		got = append(got, fmt.Sprintf("%s:%d", item.Type, snap.Completed))
	}
	want := []string{"mission.progress:60", "mission.progress:75", "mission.blocked:75", "mission.started:75", "mission.progress:100", "mission.completed:100"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestMissionActivityRetryAndFallback(t *testing.T) {
	f := newFixture(t)
	first := f.startMission(nil)
	second := f.startMission(nil)
	b := &recordBus{offline: true}
	if _, err := f.app.store.publishNext(b); err == nil {
		t.Fatal("expected publish failure")
	}
	restarted := &store{db: f.ctx.AppDB()}
	b.offline = false
	if sent, err := restarted.publishNext(b); !sent || err != nil {
		t.Fatal(sent, err)
	}
	if b.ids[0] != b.ids[1] || !reflect.DeepEqual(b.events[0], b.events[1]) {
		t.Fatal("retry changed")
	}
	if err := f.app.hold(f.ctx, f.mission(second), "budget", "private"); err != nil {
		t.Fatal(err)
	}
	if err := f.app.control(f.ctx, f.mission(second), "cancel", controlBody{}); err != nil {
		t.Fatal(err)
	}
	events := readActivity(t, restarted)
	last := events[len(events)-1]
	if events[len(events)-2].Type != "mission.blocked" || last.Type != "mission.cancelled" || last.Metadata.Mission.MissionID != itoa(second) || last.Metadata.Snapshot.Title != "Mission #"+itoa(first) {
		t.Fatalf("unexpected fallback: %+v", last)
	}
}

type livePlatform struct {
	*platform
	sdk.EventBusClient
	delivered chan missionEvent
}

func (p *livePlatform) PublishAppEvent(project, key, topic string, data any) error {
	p.delivered <- data.(missionEvent)
	return nil
}

func TestMissionPublisherWakesAndOmitsHelper(t *testing.T) {
	p := &livePlatform{platform: &platform{}, delivered: make(chan missionEvent, 4)}
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProject), tk.WithPlatform(p))
	a := &App{}
	if err := a.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.OnUnmount(ctx)
	f := &fixture{t: t, app: a, ctx: ctx, p: p.platform}
	id := f.startMission(map[string]any{"lead_agent_id": helper, "judge_agent_id": helper})
	if err := a.control(ctx, f.mission(id), "stop", controlBody{}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		select {
		case event := <-p.delivered:
			if event.Lead != 0 || event.Revision != int64(i) || i == 4 && event.To != statusFailed {
				t.Fatalf("unexpected event: %+v", event)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing publication", i)
		}
	}
}
