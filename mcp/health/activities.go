package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type Field struct {
	Key  string `json:"key"`
	Type string `json:"type"`
	Unit string `json:"unit,omitempty"`
}
type Exercise struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Version int      `json:"version"`
	Fields  []Field  `json:"fields"`
	Aliases []string `json:"aliases"`
}
type Values map[string]any
type Part struct {
	ExerciseID int64    `json:"exercise_id"`
	Label      string   `json:"label,omitempty"`
	Depth      int      `json:"depth,omitempty"`
	Targets    []Values `json:"targets,omitempty"`
	Results    []Values `json:"results,omitempty"`
}
type Routine struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Version int    `json:"version"`
	Parts   []Part `json:"parts"`
}
type Session struct {
	Routine
	State     string   `json:"state"`
	StartedAt string   `json:"started_at"`
	Distance  *float64 `json:"distance_km"`
	AvgHR     *int     `json:"avg_hr"`
	Perceived *int     `json:"perceived"`
	Duration  *int     `json:"duration_min"`
	Counts    bool     `json:"counts_as_workout"`
	Notes     string   `json:"notes"`
}
type activityArgs struct {
	Text       string   `json:"text"`
	ID         int64    `json:"id"`
	Version    int      `json:"version"`
	Name       string   `json:"name"`
	Fields     []Field  `json:"fields"`
	Aliases    []string `json:"aliases"`
	Parts      []Part   `json:"parts"`
	RoutineID  int64    `json:"routine_id"`
	ExerciseID int64    `json:"exercise_id"`
	State      string   `json:"state"`
	StartedAt  string   `json:"started_at"`
	Distance   *float64 `json:"distance_km"`
	AvgHR      *int     `json:"avg_hr"`
	Perceived  *int     `json:"perceived"`
	Duration   *int     `json:"duration_min"`
	Counts     *bool    `json:"counts_as_workout"`
	Notes      string   `json:"notes"`
	RequestID  string   `json:"request_id"`
	Limit      int      `json:"limit"`
	Offset     int      `json:"offset"`
}

var errConflict = errors.New("record changed; reload it before saving")

type queryer interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func collect[T any](db queryer, scan func(*sql.Rows) (T, error), query string, args ...any) ([]T, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []T{}
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
func readExercises(db queryer, pid string) ([]Exercise, error) {
	return collect(db, func(r *sql.Rows) (Exercise, error) {
		var e Exercise
		var fields, aliases string
		err := r.Scan(&e.ID, &e.Name, &e.Version, &fields, &aliases)
		if err == nil {
			err = json.Unmarshal([]byte(fields), &e.Fields)
		}
		if err == nil {
			err = json.Unmarshal([]byte(aliases), &e.Aliases)
		}
		return e, err
	}, "SELECT id,name,version,fields,aliases FROM exercises WHERE project_id=? ORDER BY name", pid)
}
func readRoutines(db queryer, pid string) ([]Routine, error) {
	return collect(db, func(r *sql.Rows) (Routine, error) {
		var item Routine
		var parts string
		err := r.Scan(&item.ID, &item.Name, &item.Version, &parts)
		if err == nil {
			err = json.Unmarshal([]byte(parts), &item.Parts)
		}
		return item, err
	}, "SELECT id,name,version,parts FROM routines WHERE project_id=? ORDER BY name", pid)
}
func readSessions(db queryer, pid string, a activityArgs) ([]Session, error) {
	query := `SELECT id,kind,version,parts,state,started_at,CASE WHEN duration_known THEN duration_min END,counts_as_workout,notes,distance_km,avg_hr,perceived FROM workouts WHERE project_id=?`
	args := []any{pid}
	if a.ID != 0 {
		query += " AND id=?"
		args = append(args, a.ID)
	}
	if a.State != "" {
		query += " AND state=?"
		args = append(args, a.State)
	}
	if a.ExerciseID != 0 {
		query += ` AND EXISTS (SELECT 1 FROM json_each(workouts.parts) p WHERE json_extract(p.value,'$.exercise_id')=? AND json_array_length(p.value,'$.results')>0)`
		args = append(args, a.ExerciseID)
	}
	if a.Limit <= 0 || a.Limit > 200 {
		a.Limit = 100
	}
	query += " ORDER BY started_at DESC,id DESC LIMIT ? OFFSET ?"
	args = append(args, a.Limit, a.Offset)
	return collect(db, func(r *sql.Rows) (Session, error) {
		var s Session
		var parts string
		err := r.Scan(&s.ID, &s.Name, &s.Version, &parts, &s.State, &s.StartedAt, &s.Duration, &s.Counts, &s.Notes, &s.Distance, &s.AvgHR, &s.Perceived)
		if err == nil {
			err = json.Unmarshal([]byte(parts), &s.Parts)
		}
		return s, err
	}, query, args...)
}
func validName(s string) bool { return len(strings.TrimSpace(s)) > 0 && len(s) <= 160 }
func saveExercise(tx *sql.Tx, pid string, a activityArgs) (int64, error) {
	if !validName(a.Name) || len(a.Fields) > 40 {
		return 0, errors.New("exercise needs a name and at most 40 fields")
	}
	byKey := map[string]Field{}
	for _, f := range a.Fields {
		if !validName(f.Key) || len(f.Unit) > 40 || (f.Type != "number" && f.Type != "text" && f.Type != "boolean") {
			return 0, errors.New("each field needs a name and a number, text or boolean type")
		}
		if _, ok := byKey[f.Key]; ok {
			return 0, errors.New("field names must be unique")
		}
		byKey[f.Key] = f
	}
	names := map[string]bool{}
	for _, n := range append([]string{a.Name}, a.Aliases...) {
		key := strings.ToLower(strings.TrimSpace(n))
		if !validName(n) || names[key] {
			return 0, errors.New("exercise names and aliases must be distinct")
		}
		names[key] = true
	}
	existing, err := readExercises(tx, pid)
	if err != nil {
		return 0, err
	}
	for _, e := range existing {
		if e.ID == a.ID {
			for _, old := range e.Fields {
				if byKey[old.Key] != old {
					return 0, errors.New("existing fields keep their name, type and unit for historical comparisons; add a new field instead")
				}
			}
		} else {
			for _, n := range append([]string{e.Name}, e.Aliases...) {
				if names[strings.ToLower(strings.TrimSpace(n))] {
					return 0, fmt.Errorf("exercise name or alias %q is already used", n)
				}
			}
		}
	}
	if a.Fields == nil {
		a.Fields = []Field{}
	}
	if a.Aliases == nil {
		a.Aliases = []string{}
	}
	fields, _ := json.Marshal(a.Fields)
	aliases, _ := json.Marshal(a.Aliases)
	if a.ID == 0 {
		return inserted(tx.Exec("INSERT INTO exercises(project_id,name,fields,aliases) VALUES(?,?,?,?)", pid, a.Name, string(fields), string(aliases)))
	}
	return changed(a.ID, tx.Exec, "UPDATE exercises SET name=?,fields=?,aliases=?,version=version+1 WHERE project_id=? AND id=? AND version=?", a.Name, string(fields), string(aliases), pid, a.ID, a.Version)
}
func inserted(r sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}
func changed(id int64, exec func(string, ...any) (sql.Result, error), q string, args ...any) (int64, error) {
	r, err := exec(q, args...)
	if err != nil {
		return 0, err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		return 0, errConflict
	}
	return id, err
}
func checkedParts(tx *sql.Tx, pid string, parts []Part, routine bool) (string, error) {
	if parts == nil {
		return "[]", nil
	}
	exercises, err := readExercises(tx, pid)
	if err != nil {
		return "", err
	}
	definitions := map[int64]map[string]Field{}
	for _, e := range exercises {
		fields := map[string]Field{}
		for _, f := range e.Fields {
			fields[f.Key] = f
		}
		definitions[e.ID] = fields
	}
	prevDepth := -1
	for _, p := range parts {
		fields, ok := definitions[p.ExerciseID]
		if !ok {
			return "", errors.New("choose an exercise in this project's library")
		}
		if p.Depth < 0 || p.Depth > prevDepth+1 || p.Depth > 12 {
			return "", errors.New("invalid part nesting")
		}
		prevDepth = p.Depth
		if routine && len(p.Results) > 0 {
			return "", errors.New("routines contain targets; results belong in sessions")
		}
		for _, group := range [][]Values{p.Targets, p.Results} {
			for _, row := range group {
				if row == nil {
					return "", errors.New("an effort must be an object")
				}
				for key, v := range row {
					f, ok := fields[key]
					if !ok {
						return "", fmt.Errorf("unknown field %q", key)
					}
					var valid bool
					switch f.Type {
					case "number":
						_, valid = v.(float64)
					case "text":
						_, valid = v.(string)
					case "boolean":
						_, valid = v.(bool)
					}
					if !valid {
						return "", fmt.Errorf("%s must be %s", key, f.Type)
					}
				}
			}
		}
	}
	raw, err := json.Marshal(parts)
	return string(raw), err
}
func saveRoutine(tx *sql.Tx, pid string, a activityArgs) (int64, error) {
	if !validName(a.Name) {
		return 0, errors.New("routine name required")
	}
	parts, err := checkedParts(tx, pid, a.Parts, true)
	if err != nil {
		return 0, err
	}
	if a.ID == 0 {
		return inserted(tx.Exec("INSERT INTO routines(project_id,name,parts) VALUES(?,?,?)", pid, a.Name, parts))
	}
	return changed(a.ID, tx.Exec, "UPDATE routines SET name=?,parts=?,version=version+1 WHERE project_id=? AND id=? AND version=?", a.Name, parts, pid, a.ID, a.Version)
}
func saveSession(tx *sql.Tx, pid string, a activityArgs) (int64, error) {
	if a.RoutineID != 0 {
		if a.ID != 0 || a.Parts != nil {
			return 0, errors.New("use routine_id only when starting a session without supplied parts")
		}
		var name, raw string
		if err := tx.QueryRow("SELECT name,parts FROM routines WHERE project_id=? AND id=?", pid, a.RoutineID).Scan(&name, &raw); err != nil {
			return 0, err
		}
		if a.Name == "" {
			a.Name = name
		}
		if err := json.Unmarshal([]byte(raw), &a.Parts); err != nil {
			return 0, err
		}
	}
	if !validName(a.Name) {
		return 0, errors.New("session name required")
	}
	if a.State == "" {
		a.State = "active"
	}
	if a.State != "active" && a.State != "finished" {
		return 0, errors.New("state must be active or finished")
	}
	if a.Duration != nil && *a.Duration < 0 {
		return 0, errors.New("duration must be at least zero")
	}
	if (a.Distance != nil && *a.Distance < 0) || (a.AvgHR != nil && *a.AvgHR <= 0) || (a.Perceived != nil && (*a.Perceived < 1 || *a.Perceived > 10)) {
		return 0, errors.New("check session distance, heart rate and perceived effort (1–10)")
	}
	if a.StartedAt == "" && a.ID != 0 {
		return 0, errors.New("include started_at when updating a session")
	}
	when := time.Now()
	if a.StartedAt != "" {
		var err error
		when, err = time.Parse(time.RFC3339, a.StartedAt)
		if err != nil {
			return 0, errors.New("started_at must be RFC3339")
		}
	}
	a.StartedAt = when.UTC().Format(time.RFC3339)
	counts := a.Counts == nil || *a.Counts
	parts, err := checkedParts(tx, pid, a.Parts, false)
	if err != nil {
		return 0, err
	}
	if a.ID == 0 {
		return inserted(tx.Exec(`INSERT INTO workouts(project_id,kind,started_at,notes,state,parts,counts_as_workout,duration_min,duration_known,distance_km,avg_hr,perceived) VALUES(?,?,?,?,?,?,?,coalesce(?,0),?,?,?,?)`, pid, a.Name, a.StartedAt, a.Notes, a.State, parts, counts, a.Duration, a.Duration != nil, a.Distance, a.AvgHR, a.Perceived))
	}
	return changed(a.ID, tx.Exec, `UPDATE workouts SET kind=?,started_at=?,notes=?,state=?,parts=?,counts_as_workout=?,duration_min=coalesce(?,0),duration_known=?,distance_km=?,avg_hr=?,perceived=?,version=version+1 WHERE project_id=? AND id=? AND version=?`, a.Name, a.StartedAt, a.Notes, a.State, parts, counts, a.Duration, a.Duration != nil, a.Distance, a.AvgHR, a.Perceived, pid, a.ID, a.Version)
}
func activityAction(db *sql.DB, pid, op string, a activityArgs) (any, error) {
	switch op {
	case "exercises_list":
		return readExercises(db, pid)
	case "routines_list":
		return readRoutines(db, pid)
	case "sessions_list":
		return readSessions(db, pid, a)
	case "exercise_history":
		if a.ExerciseID <= 0 {
			return nil, errors.New("exercise_id required")
		}
		a.State = "finished"
		return readSessions(db, pid, a)
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if a.RequestID == "" || len(a.RequestID) > 160 {
		return nil, errors.New("a unique request_id is required for writes")
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(append([]byte(op), raw...)))
	r, err := tx.Exec("INSERT INTO activity_requests(project_id,request_id,digest,result) VALUES(?,?,?,'') ON CONFLICT DO NOTHING", pid, a.RequestID, digest)
	if err != nil {
		return nil, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		var prior, result string
		err = tx.QueryRow("SELECT digest,result FROM activity_requests WHERE project_id=? AND request_id=?", pid, a.RequestID).Scan(&prior, &result)
		if err != nil {
			return nil, err
		}
		if prior != digest {
			return nil, errors.New("request_id already used for a different edit")
		}
		return json.RawMessage(result), nil
	}
	if a.ID < 0 || a.Version < 0 || (a.ID == 0 && a.Version != 0) {
		return nil, errors.New("invalid id or version")
	}
	a.Name = strings.TrimSpace(a.Name)
	var id int64
	switch op {
	case "exercise_save":
		id, err = saveExercise(tx, pid, a)
	case "routine_save":
		id, err = saveRoutine(tx, pid, a)
	case "activity_quick_log":
		id, _, err = recordActivityLine(tx, pid, a.Text, a.StartedAt, "human", true)
	case "session_save":
		id, err = saveSession(tx, pid, a)
	case "session_delete":
		id, err = changed(a.ID, tx.Exec, "DELETE FROM workouts WHERE project_id=? AND id=? AND version=?", pid, a.ID, a.Version)
	case "routine_delete":
		id, err = changed(a.ID, tx.Exec, "DELETE FROM routines WHERE project_id=? AND id=? AND version=?", pid, a.ID, a.Version)
	default:
		return nil, errors.New("unknown activity operation")
	}
	if err != nil {
		return nil, err
	}
	result, _ := json.Marshal(map[string]any{"id": id, "version": a.Version + 1})
	_, err = tx.Exec("UPDATE activity_requests SET result=? WHERE project_id=? AND request_id=?", string(result), pid, a.RequestID)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(result), tx.Commit()
}
func handleActivities(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "POST required", 405)
		return
	}
	var a activityArgs
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	out, err := activityAction(globalCtx.AppDB(), httpProject(r), strings.TrimPrefix(r.URL.Path, "/activities/"), a)
	if err != nil {
		status := 400
		if errors.Is(err, errConflict) {
			status = 409
		}
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, out)
}
func httpProject(r *http.Request) string {
	if pid := strings.TrimSpace(globalCtx.CurrentProject()); pid != "" {
		return pid
	}
	if pid := strings.TrimSpace(r.Header.Get("X-Apteva-Project-ID")); pid != "" {
		return pid
	}
	return "default"
}
func projectScope(ctx *sdk.AppCtx) string {
	if pid := strings.TrimSpace(ctx.CurrentProject()); pid != "" {
		return pid
	}
	return "default"
}
