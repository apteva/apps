package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apteva/app-sdk/testkit"
)

type saved struct {
	ID      int64
	Version int
}

func apply(t *testing.T, db *sql.DB, pid, op string, a activityArgs) saved {
	t.Helper()
	result, err := activityAction(db, pid, op, a)
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	var s saved
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}
func TestWorkoutLifecycle(t *testing.T) {
	db := testkit.NewAppCtx(t, "apteva.yaml").AppDB()
	a := activityArgs{Name: "Pull-up", Fields: []Field{{"Reps", "number", ""}, {"Assistance", "number", "kg"}, {"Band", "text", ""}}, RequestID: "exercise-1"}
	ex := apply(t, db, "p", "exercise_save", a)
	if apply(t, db, "p", "exercise_save", a) != ex {
		t.Fatal("retry changed identity")
	}
	parts := []Part{{ExerciseID: ex.ID, Targets: []Values{{"Reps": float64(8)}, {"Reps": float64(8)}}}}
	routine := apply(t, db, "p", "routine_save", activityArgs{Name: "Tuesday", Parts: parts, RequestID: "routine"})
	s := apply(t, db, "p", "session_save", activityArgs{RoutineID: routine.ID, RequestID: "start"})
	before, err := readSessions(db, "p", activityArgs{ID: s.ID})
	if err != nil || len(before) != 1 || before[0].Duration != nil || len(before[0].Parts[0].Results) != 0 {
		t.Fatal(before, err)
	}
	if old, err := listWorkouts(db, "p", "all", "", 100); err != nil || len(old) != 0 {
		t.Fatal(old, err)
	}
	parts[0].Results = []Values{{"Reps": float64(8)}, {"Reps": float64(6), "Assistance": float64(12)}}
	update := activityArgs{ID: s.ID, Name: "Tuesday", Version: 1, State: "finished", Parts: parts, StartedAt: before[0].StartedAt, RequestID: "finish"}
	apply(t, db, "p", "session_save", update)
	apply(t, db, "p", "session_save", update)
	update.RequestID = "stale"
	if _, err = activityAction(db, "p", "session_save", update); !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	update.Version = 2
	update.Parts[0].Results[0]["Reps"] = "eight"
	if _, err = activityAction(db, "p", "session_save", update); err == nil {
		t.Fatal("invalid value accepted")
	}
	update.Parts[0].Results[0]["Reps"] = float64(8)
	if _, err = activityAction(db, "other", "session_save", activityArgs{Name: "Wrong project", Parts: parts, RequestID: "cross"}); err == nil {
		t.Fatal("foreign exercise accepted")
	}
	a.ID = ex.ID
	a.Version = 1
	a.RequestID = "rename"
	a.Name = "Chin-up"
	a.Aliases = []string{"Pull-up"}
	apply(t, db, "p", "exercise_save", a)
	a.Fields[0].Unit = "seconds"
	a.RequestID = "incompatible"
	a.Version = 2
	if _, err = activityAction(db, "p", "exercise_save", a); err == nil {
		t.Fatal("reinterpreted old reps")
	}
	logged, err := healthLog(db, "p", "Pull-up 3x4 with 22 lbs assistance", "human")
	if err != nil || !logged.Parsed {
		t.Fatal(logged, err)
	}
	history, err := readSessions(db, "p", activityArgs{ExerciseID: ex.ID, State: "finished"})
	if err != nil || len(history) != 2 {
		t.Fatal(history, err)
	}
	res := history[0].Parts[0].Results
	if len(res) != 3 || res[0]["Assistance"].(float64) < 9.97 || res[0]["Assistance"].(float64) > 9.99 {
		t.Fatal(res)
	}
	for _, g := range []struct {
		kind string
		want float64
	}{{"workouts", 2}, {fmt.Sprintf("exercise:%d:sum:Reps", ex.ID), 26}, {fmt.Sprintf("exercise:%d:days", ex.ID), 1}} {
		status, err := goalStatus(db, "p", Goal{Kind: g.kind, Op: "gte", Target: g.want, Cadence: "daily"})
		if err != nil || !status.Pass || status.Observed != g.want {
			t.Fatal(g, status, err)
		}
	}
	routines, err := readRoutines(db, "p")
	if err != nil || len(routines[0].Parts[0].Results) != 0 || len(routines[0].Parts[0].Targets) != 2 {
		t.Fatal(routines, err)
	}
	apply(t, db, "p", "session_delete", activityArgs{ID: s.ID, Version: 2, RequestID: "delete"})
	history, err = readSessions(db, "p", activityArgs{ExerciseID: ex.ID})
	if err != nil || len(history) != 1 {
		t.Fatal(history, err)
	}
}
func TestMigrationPreservesLegacySession(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	migrate := func(path string) {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	migrate("migrations/001_init.sql")
	if _, err = db.Exec("INSERT INTO workouts(project_id,kind,started_at,duration_min,distance_km) VALUES('p','run',?,26,5)", time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	migrate("migrations/002_activities.sql")
	sessions, err := readSessions(db, "p", activityArgs{})
	if err != nil || len(sessions) != 1 || sessions[0].State != "finished" || *sessions[0].Duration != 26 || *sessions[0].Distance != 5 || len(sessions[0].Parts) != 0 {
		t.Fatal(sessions, err)
	}
}
func TestGenericActivityLog(t *testing.T) {
	db := testkit.NewAppCtx(t, "apteva.yaml").AppDB()
	for _, tc := range []struct {
		name, line string
		fields     []Field
		key        string
		want       any
	}{
		{"Swim", "Swim Distance=50 m, Stroke=freestyle", []Field{{"Distance", "number", "m"}, {"Stroke", "text", ""}}, "Distance", float64(50)},
		{"Mobility", "Mobility 2 min", []Field{{"Hold", "number", "s"}}, "Hold", float64(120)},
		{"Climb", "Climb Grade=V4, Completed=false", []Field{{"Grade", "text", ""}, {"Completed", "boolean", ""}}, "Completed", false},
		{"Garden", "Garden", nil, "", nil},
	} {
		ex := apply(t, db, "p", "exercise_save", activityArgs{Name: tc.name, Fields: tc.fields, RequestID: tc.name})
		out, err := healthLog(db, "p", tc.line, "human")
		if err != nil || !out.Parsed {
			t.Fatal(out, err)
		}
		rows, err := readSessions(db, "p", activityArgs{ExerciseID: ex.ID})
		if err != nil || len(rows) != 1 || rows[0].Parts[0].Results[0][tc.key] != tc.want {
			t.Fatal(rows, err)
		}
	}
}
func TestPublishedSidecar(t *testing.T) {
	app := testkit.SpawnSidecar(t, ".")
	res := app.MCPAs("exercise_save", map[string]any{"name": "Plank", "fields": []any{map[string]any{"key": "Hold", "type": "number", "unit": "s"}}, "request_id": "plank"}, 1, "thread", "p1")
	raw, _ := json.Marshal(res)
	if !strings.Contains(string(raw), "id") || strings.Contains(string(raw), "\"isError\":true") {
		t.Fatal(string(raw))
	}
	for _, tc := range []struct {
		project string
		want    bool
	}{{"p1", true}, {"p2", false}} {
		res := app.RequestWithHeaders("POST", "/activities/exercises_list", map[string]any{}, nil, map[string]string{"X-Apteva-Project-ID": tc.project})
		if res.Status != 200 || strings.Contains(string(res.Body), "Plank") != tc.want {
			t.Fatal(res.Status, string(res.Body))
		}
	}
}

func TestQuickLogCreatesAReusableActivityAtomically(t *testing.T) {
	db := testkit.NewAppCtx(t, "apteva.yaml").AppDB()
	apply(t, db, "p", "exercise_save", activityArgs{Name: "Garden", RequestID: "garden"})
	input := activityArgs{Text: "Garden harvest | Duration=45 min, Harvest=2 kg, Shared=true", RequestID: "first"}
	first := apply(t, db, "p", "activity_quick_log", input)
	if retry := apply(t, db, "p", "activity_quick_log", input); first != retry {
		t.Fatalf("retry was %+v, want %+v", retry, first)
	}
	input.RequestID = "second"
	input.Text = "Garden harvest | Duration=1 h, Harvest=1 kg, Shared=false"
	apply(t, db, "p", "activity_quick_log", input)
	list, err := readExercises(db, "p")
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	rows, err := readSessions(db, "p", activityArgs{ExerciseID: list[1].ID})
	if err != nil || len(rows) != 2 || rows[0].Parts[0].Results[0]["Duration"] != float64(60) {
		t.Fatal(rows, err)
	}
	if _, err = activityAction(db, "p", "activity_quick_log", activityArgs{Text: "Uncommitted | Count=3, Count=4", RequestID: "bad"}); err == nil {
		t.Fatal("duplicate field accepted")
	}
	list, err = readExercises(db, "p")
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
}
