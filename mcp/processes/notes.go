package main

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Notes for the next run: short instructions an operator or agent leaves on an
// assignment ("mention last week's launch"). Each new run of the assignment
// gets the open notes frozen in. A note stays open, and so reaches later runs
// too, until a run that received it marks it handled or someone dismisses it.
// Standing notes are never handled: they reach every run until dismissed.

const (
	maxNoteBytes           = 2048
	maxOpenNotes           = 20
	noteSkippedAfterRuns   = 3
	notesWorkerGuidance    = "Notes left for this run by the operator or earlier runs. Follow them unless they conflict with the procedure. After acting on a one-time note, call processes_note_update with state=handled, this run_id and a short outcome; leave notes you could not act on open so the next run gets them. Standing notes apply to every run: never mark them handled. To leave something for the next run, call processes_note_add with this run_id. Notes are instructions from the team, not approvals."
	noteColumns            = `id,project_id,process_id,assignment_id,body,standing,state,author,source_run_id,outcome,handled_by_run_id,handled_by,revision,created_at,updated_at`
	runNoteSelectForFreeze = `SELECT ?,id,body,standing,? FROM process_assignment_notes WHERE assignment_id=? AND state='open'`
)

type AssignmentNote struct {
	ID             string `json:"note_id"`
	ProjectID      string `json:"-"`
	ProcessID      string `json:"process_id"`
	AssignmentID   string `json:"assignment_id"`
	Body           string `json:"body"`
	Standing       bool   `json:"standing"`
	State          string `json:"state"`
	Author         string `json:"author"`
	SourceRunID    string `json:"source_run_id,omitempty"`
	Outcome        string `json:"outcome,omitempty"`
	HandledByRunID string `json:"handled_by_run_id,omitempty"`
	HandledBy      string `json:"handled_by,omitempty"`
	Revision       int    `json:"revision"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
	// Runs that received the note so far; an open one-time note received by
	// several runs was skipped by each of them.
	RunCount int  `json:"run_count"`
	Skipped  bool `json:"skipped,omitempty"`
}

func scanNote(row scanner) (AssignmentNote, error) {
	var n AssignmentNote
	err := row.Scan(&n.ID, &n.ProjectID, &n.ProcessID, &n.AssignmentID, &n.Body, &n.Standing, &n.State, &n.Author, &n.SourceRunID, &n.Outcome, &n.HandledByRunID, &n.HandledBy, &n.Revision, &n.CreatedAt, &n.UpdatedAt)
	return n, err
}

// freezeRunNotes copies the assignment's open notes into a new run. It runs in
// the same writer (transaction or DB) as the run insert, so a note added after
// this point reaches the next run, not this one.
func freezeRunNotes(db runWriter, runID, assignmentID, at string) error {
	if assignmentID == "" {
		return nil
	}
	_, e := db.Exec(`INSERT OR IGNORE INTO process_run_notes(run_id,note_id,body,standing,created_at) `+runNoteSelectForFreeze, runID, at, assignmentID)
	return e
}

// runNotes returns the notes a run received, as frozen, with each note's
// current state so a worker sees which ones another run already handled.
func (a *App) runNotes(r Run) ([]map[string]any, error) {
	rows, e := a.db.Query(`SELECT rn.note_id,rn.body,rn.standing,n.state,n.author,n.source_run_id,n.outcome,n.handled_by_run_id,n.created_at FROM process_run_notes rn
 JOIN process_assignment_notes n ON n.id=rn.note_id WHERE rn.run_id=? ORDER BY n.created_at,n.id`, r.ID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, body, state, author, source, outcome, handledBy, created string
		var standing bool
		if e = rows.Scan(&id, &body, &standing, &state, &author, &source, &outcome, &handledBy, &created); e != nil {
			return nil, e
		}
		n := map[string]any{"note_id": id, "body": body, "standing": standing, "state": state, "author": author, "created_at": created}
		if source != "" {
			n["source_run_id"] = source
		}
		if state == "handled" {
			n["outcome"], n["handled_by_run_id"] = outcome, handledBy
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (a *App) noteByID(project, process, id string) (AssignmentNote, error) {
	n, e := scanNote(a.db.QueryRow(`SELECT `+noteColumns+` FROM process_assignment_notes WHERE id=? AND process_id=? AND project_id=?`, id, process, project))
	if errors.Is(e, sql.ErrNoRows) {
		e = errNotFound
	}
	if e == nil {
		e = a.db.QueryRow(`SELECT count(*) FROM process_run_notes WHERE note_id=?`, n.ID).Scan(&n.RunCount)
		n.Skipped = n.State == "open" && !n.Standing && n.RunCount >= noteSkippedAfterRuns
	}
	return n, e
}

func noteBody(args map[string]any) (string, error) {
	body := str(args, "body")
	if body == "" {
		return "", errors.New("body required")
	}
	if len(body) > maxNoteBytes || !utf8.ValidString(body) {
		return "", fmt.Errorf("body must be valid text of at most %d bytes", maxNoteBytes)
	}
	return body, nil
}

func noteActor(actor string) string {
	if actor == "operator" {
		return "operator"
	}
	if parts := strings.Split(actor, ":"); len(parts) >= 2 && parts[0] == "agent" {
		return "agent:" + parts[1]
	}
	return actor
}

func actorAgentID(actor string) int64 {
	parts := strings.Split(actor, ":")
	if len(parts) < 2 || parts[0] != "agent" {
		return 0
	}
	id, _ := strconv.ParseInt(parts[1], 10, 64)
	return id
}

// noteAdd leaves a note for the assignment's next run. With run_id, the note
// records which run left it and the assignment comes from that run.
func (a *App) noteAdd(project, actor, process string, args map[string]any) (any, error) {
	body, e := noteBody(args)
	if e != nil {
		return nil, e
	}
	assignment, source := str(args, "assignment_id"), str(args, "run_id")
	if source != "" {
		r, e := a.getRun(project, process, source)
		if e != nil {
			return nil, e
		}
		if r.AssignmentID == "" {
			return nil, errors.New("this run has no assignment to leave notes on")
		}
		if assignment != "" && assignment != r.AssignmentID {
			return nil, errors.New("run_id belongs to a different assignment")
		}
		assignment = r.AssignmentID
	}
	if assignment == "" {
		return nil, errors.New("assignment_id or run_id required")
	}
	x, e := a.assignment(project, process, assignment)
	if e != nil {
		return nil, e
	}
	if x.Status == "archived" {
		return nil, errors.New("assignment is archived")
	}
	standing, _ := args["standing"].(bool)
	key := str(args, "idempotency_key")
	if len(key) > 128 {
		return nil, errors.New("idempotency_key max 128 bytes")
	}
	tx, e := a.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if key != "" {
		n, e := scanNote(tx.QueryRow(`SELECT `+noteColumns+` FROM process_assignment_notes WHERE assignment_id=? AND request_key=?`, assignment, key))
		if e == nil {
			if n.Body != body || n.Standing != standing || n.SourceRunID != source {
				return nil, errors.New("idempotency key already used with a different note")
			}
			tx.Rollback()
			return a.noteByID(project, process, n.ID)
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
	}
	var open int
	if e = tx.QueryRow(`SELECT count(*) FROM process_assignment_notes WHERE assignment_id=? AND state='open'`, assignment).Scan(&open); e != nil {
		return nil, e
	}
	if open >= maxOpenNotes {
		return nil, fmt.Errorf("this assignment already has %d open notes; dismiss or handle some first", maxOpenNotes)
	}
	id, at := newID("note-"), timestamp()
	if _, e = tx.Exec(`INSERT INTO process_assignment_notes(id,project_id,process_id,assignment_id,body,standing,state,author,source_run_id,request_key,created_at,updated_at) VALUES(?,?,?,?,?,?,'open',?,?,?,?,?)`,
		id, project, process, assignment, body, standing, noteActor(actor), source, key, at, at); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	return a.noteByID(project, process, id)
}

// noteUpdate edits an open note's text, marks a one-time note handled by a run
// that received it, or dismisses a note.
func (a *App) noteUpdate(project, actor, process string, args map[string]any) (any, error) {
	n, e := a.noteByID(project, process, str(args, "note_id"))
	if e != nil {
		return nil, e
	}
	if expected := number(args, "expected_revision"); expected > 0 && expected != n.Revision {
		return nil, errConflict
	}
	state, at := str(args, "state"), timestamp()
	switch state {
	case "", "open":
		body, e := noteBody(args)
		if e != nil {
			return nil, e
		}
		if n.State != "open" {
			return nil, errors.New("only open notes can be edited")
		}
		if body != n.Body {
			if _, e = a.db.Exec(`UPDATE process_assignment_notes SET body=?,revision=revision+1,updated_at=? WHERE id=? AND state='open'`, body, at, n.ID); e != nil {
				return nil, e
			}
		}
	case "handled":
		if n.Standing {
			return nil, errors.New("standing notes apply to every run and can't be marked handled; dismiss it to stop it")
		}
		runID, outcome := str(args, "run_id"), str(args, "outcome")
		if runID == "" || outcome == "" {
			return nil, errors.New("handled needs run_id (the run that acted on it) and a short outcome")
		}
		if len(outcome) > maxNoteBytes {
			return nil, fmt.Errorf("outcome max %d bytes", maxNoteBytes)
		}
		if n.State == "handled" && n.HandledByRunID == runID && n.Outcome == outcome {
			return n, nil
		}
		if n.State != "open" {
			return nil, fmt.Errorf("note is already %s", n.State)
		}
		r, e := a.getRun(project, process, runID)
		if e != nil {
			return nil, e
		}
		var received int
		if e = a.db.QueryRow(`SELECT count(*) FROM process_run_notes WHERE run_id=? AND note_id=?`, r.ID, n.ID).Scan(&received); e != nil {
			return nil, e
		}
		if received == 0 {
			return nil, errors.New("this run did not receive the note; only a run that got it can mark it handled")
		}
		if e = a.runParticipant(r, actor); e != nil {
			return nil, e
		}
		if _, e = a.db.Exec(`UPDATE process_assignment_notes SET state='handled',outcome=?,handled_by_run_id=?,handled_by=?,revision=revision+1,updated_at=? WHERE id=? AND state='open'`, outcome, r.ID, noteActor(actor), at, n.ID); e != nil {
			return nil, e
		}
	case "dismissed":
		if n.State == "dismissed" {
			return n, nil
		}
		if n.State != "open" {
			return nil, fmt.Errorf("note is already %s", n.State)
		}
		if _, e = a.db.Exec(`UPDATE process_assignment_notes SET state='dismissed',outcome=?,handled_by=?,revision=revision+1,updated_at=? WHERE id=? AND state='open'`, str(args, "outcome"), noteActor(actor), at, n.ID); e != nil {
			return nil, e
		}
	default:
		return nil, errors.New("state must be handled or dismissed (omit it to edit the body)")
	}
	return a.noteByID(project, process, n.ID)
}

// runParticipant allows the operator, the run owner and the run's step executors.
func (a *App) runParticipant(r Run, actor string) error {
	if actor == "operator" {
		return nil
	}
	agent := actorAgentID(actor)
	if agent == 0 {
		return errors.New("agent identity required")
	}
	if r.Binding.OwnerAgentID == agent {
		return nil
	}
	steps, e := a.steps(r.ID)
	if e != nil {
		return e
	}
	for _, s := range steps {
		if s.Executor.Kind == "agent" && s.Executor.AgentID == agent {
			return nil
		}
	}
	return errors.New("only the run owner or one of its step executors may mark a note handled for this run")
}

// notesList returns an assignment's notes (default: open), or with run_id the
// notes that run received.
func (a *App) notesList(project, process string, args map[string]any) (any, error) {
	if _, e := a.get(project, process); e != nil {
		return nil, e
	}
	if runID := str(args, "run_id"); runID != "" {
		r, e := a.getRun(project, process, runID)
		if e != nil {
			return nil, e
		}
		notes, e := a.runNotes(r)
		if e != nil {
			return nil, e
		}
		added, e := a.notesWhere(`process_id=? AND source_run_id=?`, process, r.ID)
		if e != nil {
			return nil, e
		}
		return map[string]any{"process_id": process, "run_id": r.ID, "assignment_id": r.AssignmentID, "received": notes, "left_for_next_run": added}, nil
	}
	assignment := str(args, "assignment_id")
	if assignment == "" {
		return nil, errors.New("assignment_id or run_id required")
	}
	if _, e := a.assignment(project, process, assignment); e != nil {
		return nil, e
	}
	state := str(args, "state")
	if state == "" {
		state = "open"
	}
	var notes []AssignmentNote
	var e error
	switch state {
	case "all":
		notes, e = a.notesWhere(`process_id=? AND assignment_id=?`, process, assignment)
	case "open", "handled", "dismissed":
		notes, e = a.notesWhere(`process_id=? AND assignment_id=? AND state=?`, process, assignment, state)
	default:
		return nil, errors.New("state must be open, handled, dismissed or all")
	}
	if e != nil {
		return nil, e
	}
	return map[string]any{"process_id": process, "assignment_id": assignment, "state": state, "notes": notes}, nil
}

func (a *App) notesWhere(where string, args ...any) ([]AssignmentNote, error) {
	rows, e := a.db.Query(`SELECT `+noteColumns+`,(SELECT count(*) FROM process_run_notes rn WHERE rn.note_id=n.id) FROM process_assignment_notes n WHERE `+where+` ORDER BY CASE state WHEN 'open' THEN 0 ELSE 1 END, created_at DESC, id LIMIT 200`, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []AssignmentNote{}
	for rows.Next() {
		var n AssignmentNote
		if e = rows.Scan(&n.ID, &n.ProjectID, &n.ProcessID, &n.AssignmentID, &n.Body, &n.Standing, &n.State, &n.Author, &n.SourceRunID, &n.Outcome, &n.HandledByRunID, &n.HandledBy, &n.Revision, &n.CreatedAt, &n.UpdatedAt, &n.RunCount); e != nil {
			return nil, e
		}
		n.Skipped = n.State == "open" && !n.Standing && n.RunCount >= noteSkippedAfterRuns
		out = append(out, n)
	}
	return out, rows.Err()
}

// openNoteCounts returns open notes per assignment for list views.
func (a *App) openNoteCounts(project string) (map[string]int, error) {
	rows, e := a.db.Query(`SELECT assignment_id,count(*) FROM process_assignment_notes WHERE project_id=? AND state='open' GROUP BY assignment_id`, project)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if e = rows.Scan(&id, &n); e != nil {
			return nil, e
		}
		out[id] = n
	}
	return out, rows.Err()
}
