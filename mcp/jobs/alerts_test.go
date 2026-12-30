package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

type alertRig struct {
	ctx    *sdk.AppCtx
	rec    *tk.EmitRecorder
	url    string
	status atomic.Int32
}

func newAlertRig(t *testing.T) *alertRig {
	t.Helper()
	r := &alertRig{rec: tk.NewEmitRecorder()}
	r.status.Store(200)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(int(r.status.Load())) }))
	t.Cleanup(srv.Close)
	r.url = srv.URL
	r.ctx = newTestCtx(t, tk.WithEmitter(r.rec))
	return r
}

func (r *alertRig) schedule(t *testing.T, schedule map[string]any, retries int) *Job {
	t.Helper()
	return mustSchedule(t, r.ctx, map[string]any{"name": "nightly", "schedule": schedule, "max_retries": retries,
		"target": map[string]any{"kind": "http", "url": r.url}})
}

func (r *alertRig) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := r.ctx.AppDB().Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

// due makes the job due the given time ago.
func (r *alertRig) due(t *testing.T, id int64, ago time.Duration) time.Time {
	t.Helper()
	at := time.Now().Add(-ago).UTC().Truncate(time.Second)
	r.exec(t, `UPDATE jobs SET next_run_at=?,scheduled_for=?,created_at='2026-01-01T00:00:00Z' WHERE id=?`, at.Format(time.RFC3339), at.Format(time.RFC3339), id)
	return at
}

func (r *alertRig) run(t *testing.T, id int64) {
	t.Helper()
	r.due(t, id, 0)
	r.tick(t)
}

func (r *alertRig) tick(t *testing.T) {
	t.Helper()
	if err := dispatchTick(context.Background(), r.ctx); err != nil {
		t.Fatal(err)
	}
}

func (r *alertRig) want(t *testing.T, topic string, n int) []map[string]any {
	t.Helper()
	evs := r.rec.EventsByTopic(topic)
	if len(evs) != n {
		t.Fatalf("%s: got %d events, want %d: %+v", topic, len(evs), n, evs)
	}
	out := []map[string]any{}
	for _, ev := range evs {
		if ev.ProjectID != "test-proj" {
			t.Fatalf("%s sent to project %q", topic, ev.ProjectID)
		}
		out = append(out, ev.Data.(map[string]any))
	}
	return out
}

var everyHour = map[string]any{"kind": "every", "every_seconds": 3600}

func TestAlerts_OneFailureThenRecovery(t *testing.T) {
	r := newAlertRig(t)
	j := r.schedule(t, everyHour, 3)
	r.status.Store(500)
	r.run(t, j.ID)
	p := r.want(t, "job.failed", 1)[0]
	if p["id"] != j.ID || p["name"] != "nightly" || p["error"] != "HTTP target returned status 500" || p["http_status"] != 500 ||
		p["consecutive_failures"] != 1 || p["will_retry"] != true || p["status"] != "pending" {
		t.Fatalf("payload=%v", p)
	}
	r.want(t, "job.recovered", 0)
	r.status.Store(200)
	r.run(t, j.ID)
	r.run(t, j.ID)
	p = r.want(t, "job.recovered", 1)[0]
	if p["name"] != "nightly" || p["consecutive_failures"] != 1 || p["failing_since"] == "" {
		t.Fatalf("payload=%v", p)
	}
	// A new failure after recovery is a first failure again.
	r.status.Store(500)
	r.run(t, j.ID)
	if p := r.want(t, "job.failed", 2)[1]; p["consecutive_failures"] != 1 {
		t.Fatalf("payload=%v", p)
	}
	r.want(t, "job.missed", 0)
}

func TestAlerts_LongOutageSendsFew(t *testing.T) {
	r := newAlertRig(t)
	j := r.schedule(t, map[string]any{"kind": "every", "every_seconds": 300}, 0)
	r.status.Store(503)
	// One day of failures every five minutes, moving the last alert back
	// instead of waiting.
	for i := 0; i < 288; i++ {
		r.run(t, j.ID)
		var raw string
		if err := r.ctx.AppDB().QueryRow(`SELECT failure_notified_at FROM jobs WHERE id=?`, j.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		at, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			t.Fatal(err)
		}
		r.exec(t, `UPDATE jobs SET failure_notified_at=? WHERE id=?`, at.Add(-5*time.Minute).Format(time.RFC3339Nano), j.ID)
	}
	got := []int{}
	for _, p := range r.want(t, "job.failed", 5) {
		got = append(got, p["consecutive_failures"].(int))
	}
	// 0h, 1h, 3h, 7h, 15h.
	for i, want := range []int{1, 13, 37, 85, 181} {
		if got[i] != want {
			t.Fatalf("alerts at failures %v", got)
		}
	}
	r.status.Store(200)
	r.run(t, j.ID)
	if p := r.want(t, "job.recovered", 1)[0]; p["consecutive_failures"] != 288 {
		t.Fatalf("payload=%v", p)
	}
}

func TestAlerts_GivingUpIsAlwaysReported(t *testing.T) {
	r := newAlertRig(t)
	j := r.schedule(t, map[string]any{"kind": "once", "run_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, 2)
	r.status.Store(500)
	for i := 0; i < 3; i++ {
		r.run(t, j.ID)
	}
	evs := r.want(t, "job.failed", 2)
	if p := evs[1]; p["status"] != "failed" || p["will_retry"] != false || p["consecutive_failures"] != 3 {
		t.Fatalf("payload=%v", p)
	}
	// A successful manual run ends the failure.
	r.status.Store(200)
	if err := dbRunNow(r.ctx.AppDB(), "test-proj", j.ID); err != nil {
		t.Fatal(err)
	}
	r.tick(t)
	if p := r.want(t, "job.recovered", 1)[0]; p["id"] != j.ID || p["manual_run_id"] == nil {
		t.Fatalf("payload=%v", p)
	}
}

func TestAlerts_RestartAfterDowntime(t *testing.T) {
	for _, tc := range []struct {
		schedule map[string]any
		skipped  int64
	}{
		{map[string]any{"kind": "every", "every_seconds": 600}, 18},
		{map[string]any{"kind": "cron", "cron": "* * * * *"}, 180},
		{map[string]any{"kind": "once", "run_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, 0},
	} {
		t.Run(tc.schedule["kind"].(string), func(t *testing.T) {
			r := newAlertRig(t)
			j := r.schedule(t, tc.schedule, 0)
			expected := r.due(t, j.ID, 3*time.Hour)
			app := &App{}
			if err := app.OnMount(r.ctx); err != nil {
				t.Fatal(err)
			}
			_, ok := r.rec.WaitForTopic("job.updated", 10*time.Second)
			app.OnUnmount(r.ctx)
			if !ok {
				t.Fatal("job did not run after restart")
			}
			p := r.want(t, "job.missed", 1)[0]
			actual, err := time.Parse(time.RFC3339, p["actual_at"].(string))
			if err != nil || time.Since(actual) > time.Minute {
				t.Fatalf("actual_at=%v", p["actual_at"])
			}
			if p["name"] != "nightly" || p["reason"] != "late" || p["expected_at"] != expected.Format(time.RFC3339) {
				t.Fatalf("payload=%v", p)
			}
			// A minute boundary can pass while the test runs.
			if n := p["skipped_runs"].(int64); n != tc.skipped && !(tc.schedule["kind"] == "cron" && n == tc.skipped+1) {
				t.Fatalf("payload=%v", p)
			}
			r.want(t, "job.failed", 0)
		})
	}
}

// Random schedules replay every missed occurrence, each of them late.
func TestAlerts_RandomCatchUpSendsOne(t *testing.T) {
	r := newAlertRig(t)
	j := r.schedule(t, map[string]any{"kind": "random", "period": "day", "runs_per_period": 10, "window_start": "00:00", "window_end": "23:59"}, 0)
	r.due(t, j.ID, 72*time.Hour)
	for i := 0; i < 15; i++ {
		r.tick(t)
	}
	if n := runCount(t, r.ctx, j.ID); n != 15 {
		t.Fatalf("runs=%d", n)
	}
	r.want(t, "job.missed", 1)
}

func TestAlerts_RestartKeepsFailureState(t *testing.T) {
	r := newAlertRig(t)
	j := r.schedule(t, everyHour, 0)
	r.status.Store(500)
	r.run(t, j.ID)
	// Interrupted by shutdown: neither a failure nor a recovery.
	r.due(t, j.ID, 0)
	claimed, err := claimJob(context.Background(), r.ctx.AppDB(), "test-proj", j.ID)
	if err != nil || claimed == nil {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	stopping, cancel := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { cancel(); <-req.Context().Done() }))
	defer srv.Close()
	claimed.Target["url"] = srv.URL
	if err := dispatchOne(stopping, r.ctx, claimed); err != nil {
		t.Fatal(err)
	}
	var streak int
	if err := r.ctx.AppDB().QueryRow(`SELECT failure_streak FROM jobs WHERE id=?`, j.ID).Scan(&streak); err != nil || streak != 1 {
		t.Fatalf("streak=%d err=%v", streak, err)
	}
	r.run(t, j.ID)
	r.want(t, "job.failed", 1)
	r.want(t, "job.recovered", 0)
}

func TestAlerts_CrashedRunIsReportedAsInterrupted(t *testing.T) {
	r := newAlertRig(t)
	j := r.schedule(t, everyHour, 0)
	r.due(t, j.ID, 0)
	claimed, err := claimJob(context.Background(), r.ctx.AppDB(), "test-proj", j.ID)
	if err != nil || claimed == nil {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	if _, err := beginAttempt(context.Background(), r.ctx.AppDB(), claimed, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	r.due(t, j.ID, 30*time.Minute)
	r.exec(t, `UPDATE jobs SET lease_until='2026-01-01T00:00:00Z' WHERE id=?`, j.ID)
	r.tick(t)
	if p := r.want(t, "job.missed", 1)[0]; p["reason"] != "interrupted" {
		t.Fatalf("payload=%v", p)
	}
}

func TestAlerts_PausedJobIsNotMissed(t *testing.T) {
	r := newAlertRig(t)
	runAt := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for _, schedule := range []map[string]any{everyHour, {"kind": "cron", "cron": "* * * * *"}, {"kind": "once", "run_at": runAt}} {
		j := r.schedule(t, schedule, 0)
		at := r.due(t, j.ID, 3*time.Hour)
		if schedule["kind"] == "once" {
			r.exec(t, `UPDATE jobs SET run_at=? WHERE id=?`, at.Format(time.RFC3339), j.ID)
		}
		callPause(t, r.ctx, j.ID, true)
		r.tick(t)
		if n := runCount(t, r.ctx, j.ID); n != 0 {
			t.Fatalf("paused job ran %d times", n)
		}
		callPause(t, r.ctx, j.ID, false)
		if schedule["kind"] != "once" { // once is due immediately on resume
			r.exec(t, `UPDATE jobs SET next_run_at=? WHERE id=?`, time.Now().UTC().Format(time.RFC3339), j.ID)
		}
		r.tick(t)
		if n := runCount(t, r.ctx, j.ID); n != 1 {
			t.Fatalf("%v: resumed job ran %d times", schedule["kind"], n)
		}
	}
	r.want(t, "job.missed", 0)
	r.want(t, "job.failed", 0)
}

// Drives the finalization step directly: a real overrun needs a minute.
func TestAlerts_OverrunSkipsAreReported(t *testing.T) {
	r := newAlertRig(t)
	j := r.schedule(t, map[string]any{"kind": "cron", "cron": "*/5 * * * *"}, 0)
	start := time.Date(2026, 5, 1, 9, 0, 2, 0, time.UTC)
	overrun := func(started, finished time.Time) *alertEvent {
		t.Helper()
		tx, err := r.ctx.AppDB().Begin()
		if err != nil {
			t.Fatal(err)
		}
		ev, err := recordOverrun(context.Background(), tx, j, started, finished, finished.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return ev
	}
	if ev := overrun(start, start.Add(time.Minute)); ev != nil {
		t.Fatalf("on-time run reported: %v", ev)
	}
	ev := overrun(start, start.Add(12*time.Minute))
	if ev == nil || ev.data["reason"] != "skipped" || ev.data["expected_at"] != "2026-05-01T09:05:00Z" || ev.data["skipped_runs"] != int64(2) || ev.data["actual_at"] != nil {
		t.Fatalf("event=%+v", ev)
	}
	if ev := overrun(start.Add(15*time.Minute), start.Add(27*time.Minute)); ev != nil {
		t.Fatalf("repeat not limited: %v", ev)
	}
	// Alternating with clean runs is still limited; a quiet day resets it.
	overrun(start.Add(30*time.Minute), start.Add(31*time.Minute))
	if ev := overrun(start.Add(35*time.Minute), start.Add(47*time.Minute)); ev != nil {
		t.Fatalf("alternating overrun not limited: %v", ev)
	}
	overrun(start.Add(48*time.Hour), start.Add(48*time.Hour+time.Minute))
	var notices int
	if err := r.ctx.AppDB().QueryRow(`SELECT missed_notices FROM jobs WHERE id=?`, j.ID).Scan(&notices); err != nil || notices != 0 {
		t.Fatalf("notices=%d err=%v", notices, err)
	}
}

func TestAlerts_ManifestDeclaresEvents(t *testing.T) {
	declared := map[string]bool{}
	for _, e := range (&App{}).Manifest().Provides.Publishes {
		declared[e.Name] = true
	}
	for _, topic := range []string{"job.failed", "job.missed", "job.recovered"} {
		if !declared[topic] {
			t.Errorf("manifest does not declare %s", topic)
		}
	}
}
