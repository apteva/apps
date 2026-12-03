package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func noteClaim(t *testing.T, a *App, p *Process, r Run) map[string]any {
	t.Helper()
	s := stepBy(t, a, r, "research")
	raw, e := a.stepAction(p.ProjectID, fmt.Sprintf("agent:%d:%s", s.Executor.AgentID, s.ThreadID), p.ID, r.ID, s.ID, "step_claim", nil)
	if e != nil {
		t.Fatal(e)
	}
	return raw.(map[string]any)
}

func claimNoteBodies(claim map[string]any) []string {
	notes, _ := claim["notes"].([]map[string]any)
	out := []string{}
	for _, n := range notes {
		out = append(out, n["body"].(string))
	}
	return out
}

func addNote(t *testing.T, a *App, p *Process, actor string, args map[string]any) AssignmentNote {
	t.Helper()
	args["process_id"] = p.ID
	raw, e := a.execute(p.ProjectID, actor, "note_add", args)
	if e != nil {
		t.Fatal(e)
	}
	return raw.(AssignmentNote)
}

func startRun(t *testing.T, a *App, p *Process, key string) Run {
	t.Helper()
	raw, e := a.start(p.ProjectID, p.ID, key, "")
	if e != nil {
		t.Fatal(e)
	}
	return raw.(map[string]any)["run"].(Run)
}

// The weekly-editorial case: an operator note reaches the next run only; the
// run handles it and leaves a note for the run after, which gets only that.
func TestNotesReachNextRunAndHandledOnesStop(t *testing.T) {
	a, _, p, first := sequentialSetup(t)
	if _, ok := noteClaim(t, a, p, first)["notes"]; ok {
		t.Fatal("run started before any note has notes")
	}
	op := addNote(t, a, p, "operator", map[string]any{"assignment_id": first.AssignmentID, "body": "Mention last week's launch"})
	standing := addNote(t, a, p, "operator", map[string]any{"assignment_id": first.AssignmentID, "body": "Keep it under 600 words", "standing": true})
	// Notes added mid-run go to the next run, not the running one.
	if got := claimNoteBodies(noteClaim(t, a, p, first)); len(got) != 0 {
		t.Fatal("mid-run note reached the running run", got)
	}

	second := startRun(t, a, p, "week-2")
	claim := noteClaim(t, a, p, second)
	if got := claimNoteBodies(claim); len(got) != 2 || got[0] != "Mention last week's launch" || got[1] != "Keep it under 600 words" {
		t.Fatal("second run notes", got)
	}
	if !strings.Contains(fmt.Sprint(claim["notes_guidance"]), "processes_note_update") {
		t.Fatal("no notes guidance", claim["notes_guidance"])
	}
	worker := stepBy(t, a, second, "research")
	actor := fmt.Sprintf("agent:%d:%s", worker.Executor.AgentID, worker.ThreadID)
	// Standing notes are never handled.
	if _, e := a.execute(p.ProjectID, actor, "note_update", map[string]any{"process_id": p.ID, "note_id": standing.ID, "state": "handled", "run_id": second.ID, "outcome": "done"}); e == nil || !strings.Contains(e.Error(), "standing") {
		t.Fatal("standing note handled", e)
	}
	// A run that never got the note can't handle it.
	if _, e := a.execute(p.ProjectID, actor, "note_update", map[string]any{"process_id": p.ID, "note_id": op.ID, "state": "handled", "run_id": first.ID, "outcome": "done"}); e == nil || !strings.Contains(e.Error(), "did not receive") {
		t.Fatal("handled by a run that did not receive it", e)
	}
	// Someone outside the run can't handle it for the run.
	if _, e := a.execute(p.ProjectID, "agent:99:x", "note_update", map[string]any{"process_id": p.ID, "note_id": op.ID, "state": "handled", "run_id": second.ID, "outcome": "done"}); e == nil {
		t.Fatal("outsider handled a note")
	}
	raw, e := a.execute(p.ProjectID, actor, "note_update", map[string]any{"process_id": p.ID, "note_id": op.ID, "state": "handled", "run_id": second.ID, "outcome": "Covered the launch in the intro"})
	if e != nil {
		t.Fatal(e)
	}
	if n := raw.(AssignmentNote); n.State != "handled" || n.HandledByRunID != second.ID {
		t.Fatalf("handled note: %+v", n)
	}
	// Identical retry is fine.
	if _, e = a.execute(p.ProjectID, actor, "note_update", map[string]any{"process_id": p.ID, "note_id": op.ID, "state": "handled", "run_id": second.ID, "outcome": "Covered the launch in the intro"}); e != nil {
		t.Fatal("retry", e)
	}
	forward := addNote(t, a, p, actor, map[string]any{"run_id": second.ID, "body": "Follow up on reader questions about pricing", "idempotency_key": "week-2-forward"})
	if forward.SourceRunID != second.ID || forward.AssignmentID != second.AssignmentID {
		t.Fatalf("forward note provenance: %+v", forward)
	}
	if again := addNote(t, a, p, actor, map[string]any{"run_id": second.ID, "body": "Follow up on reader questions about pricing", "idempotency_key": "week-2-forward"}); again.ID != forward.ID {
		t.Fatal("idempotent add created a second note")
	}
	// The running run still sees its own frozen set, with current states.
	got := noteClaim(t, a, p, second)["notes"].([]map[string]any)
	if len(got) != 2 || got[0]["state"] != "handled" {
		t.Fatal("second run's frozen notes", got)
	}

	third := startRun(t, a, p, "week-3")
	if got := claimNoteBodies(noteClaim(t, a, p, third)); len(got) != 2 || got[0] != "Keep it under 600 words" || got[1] != "Follow up on reader questions about pricing" {
		t.Fatal("third run notes", got)
	}
	// Run view: what each run received and left.
	view, e := a.execute(p.ProjectID, "operator", "notes", map[string]any{"process_id": p.ID, "run_id": second.ID})
	if e != nil {
		t.Fatal(e)
	}
	v := view.(map[string]any)
	if len(v["received"].([]map[string]any)) != 2 || len(v["left_for_next_run"].([]AssignmentNote)) != 1 {
		t.Fatal("run notes view", v)
	}
	// Dismissing the standing note stops it.
	if _, e = a.execute(p.ProjectID, "operator", "note_update", map[string]any{"process_id": p.ID, "note_id": standing.ID, "state": "dismissed"}); e != nil {
		t.Fatal(e)
	}
	open, e := a.execute(p.ProjectID, "operator", "notes", map[string]any{"process_id": p.ID, "assignment_id": first.AssignmentID})
	if e != nil {
		t.Fatal(e)
	}
	if list := open.(map[string]any)["notes"].([]AssignmentNote); len(list) != 1 || list[0].ID != forward.ID {
		t.Fatal("open notes", list)
	}
	all, _ := a.execute(p.ProjectID, "operator", "notes", map[string]any{"process_id": p.ID, "assignment_id": first.AssignmentID, "state": "all"})
	if list := all.(map[string]any)["notes"].([]AssignmentNote); len(list) != 3 {
		t.Fatal("note history", list)
	}
	assignments, _ := a.projectAssignments(p.ProjectID)
	if !strings.Contains(jsonText(assignments), `"open_note_count":1`) {
		t.Fatal("project assignments lack open_note_count", jsonText(assignments))
	}
}

// A one-time note nobody acts on keeps reaching runs and is flagged as skipped.
func TestUnhandledNoteCarriesOverAndIsFlagged(t *testing.T) {
	a, _, p, first := sequentialSetup(t)
	n := addNote(t, a, p, "operator", map[string]any{"assignment_id": first.AssignmentID, "body": "Thank the new sponsor"})
	for i := 0; i < noteSkippedAfterRuns; i++ {
		r := startRun(t, a, p, fmt.Sprintf("carry-%d", i))
		if got := claimNoteBodies(noteClaim(t, a, p, r)); len(got) != 1 {
			t.Fatal("carried note missing on run", i, got)
		}
	}
	got, e := a.noteByID(p.ProjectID, p.ID, n.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got.State != "open" || got.RunCount != noteSkippedAfterRuns || !got.Skipped {
		t.Fatalf("skipped note: %+v", got)
	}
}

func TestNoteLimits(t *testing.T) {
	a, _, p, r := sequentialSetup(t)
	if _, e := a.execute(p.ProjectID, "operator", "note_add", map[string]any{"process_id": p.ID, "assignment_id": r.AssignmentID, "body": strings.Repeat("x", maxNoteBytes+1)}); e == nil {
		t.Fatal("oversized note accepted")
	}
	if _, e := a.execute(p.ProjectID, "operator", "note_add", map[string]any{"process_id": p.ID, "body": "no target"}); e == nil {
		t.Fatal("note without assignment accepted")
	}
	for i := 0; i < maxOpenNotes; i++ {
		addNote(t, a, p, "operator", map[string]any{"assignment_id": r.AssignmentID, "body": fmt.Sprintf("note %d", i)})
	}
	if _, e := a.execute(p.ProjectID, "operator", "note_add", map[string]any{"process_id": p.ID, "assignment_id": r.AssignmentID, "body": "one too many"}); e == nil || !strings.Contains(e.Error(), "open notes") {
		t.Fatal("open-note cap not enforced", e)
	}
	// Large note sets are deferred to step_read, not cut.
	big := startRun(t, a, p, "big")
	claim := noteClaim(t, a, p, big)
	if _, inline := claim["notes"]; inline {
		if len(claimNoteBodies(claim)) != maxOpenNotes {
			t.Fatal("inline notes cut", len(claimNoteBodies(claim)))
		}
	} else if refs, _ := claim["context_refs"].(map[string]any); refs["notes"] == nil {
		t.Fatal("notes neither inline nor referenced", claim["context_refs"])
	}
	s := stepBy(t, a, big, "research")
	read, e := a.execute(p.ProjectID, fmt.Sprintf("agent:%d:%s", s.Executor.AgentID, s.ThreadID), "step_read", map[string]any{"process_id": p.ID, "run_id": big.ID, "step_id": s.ID, "target": "notes"})
	if e != nil {
		t.Fatal(e)
	}
	if len(read.(map[string]any)["notes"].([]map[string]any)) != maxOpenNotes {
		t.Fatal("step_read notes incomplete")
	}
}

// A scheduled run gets the notes open when the scheduler creates it.
func TestScheduledRunGetsNotes(t *testing.T) {
	a, _, p := directSetup(t)
	p = status(t, a, p.ID, "paused")
	x := p.Assignments[0]
	c := x.AssignmentConfig
	c.Schedule = &Schedule{Kind: "interval", Every: "1m"}
	if _, e := a.saveAssignment("project-a", p.ID, x.ID, x.Revision, c); e != nil {
		t.Fatal(e)
	}
	p = status(t, a, p.ID, "active")
	addNote(t, a, p, "operator", map[string]any{"assignment_id": x.ID, "body": "Scheduled note"})
	if e := a.tickDirect(context.Background(), time.Now().Add(2*time.Minute)); e != nil {
		t.Fatal(e)
	}
	runs, _ := a.dispatches(p.ID)
	if len(runs) != 1 || runs[0].ScheduledFor == "" {
		t.Fatal("no scheduled run", runs)
	}
	notes, e := a.runNotes(runs[0])
	if e != nil || len(notes) != 1 || notes[0]["body"] != "Scheduled note" {
		t.Fatal("scheduled run notes", notes, e)
	}
}
