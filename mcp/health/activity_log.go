package main

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var repeatedReps = regexp.MustCompile(`(?i)^(?:(\d+)\s*[x×]\s*)?(\d+)(?:\s*reps?)?(?:\s+(?:at|with|@)\s*([0-9]+(?:\.[0-9]+)?)\s*(kg|lb|lbs)(?:\s+(added|assisted|assistance))?)?$`)
var quantity = regexp.MustCompile(`^(-?(?:\d+(?:\.\d+)?|\.\d+))\s*(.*)$`)
var unitFactors = map[string]struct {
	group  string
	factor float64
}{
	"kg": {"mass", 1}, "lb": {"mass", 0.45359237}, "lbs": {"mass", 0.45359237}, "m": {"length", 1}, "km": {"length", 1000}, "mi": {"length", 1609.344}, "s": {"time", 1}, "sec": {"time", 1}, "min": {"time", 60}, "h": {"time", 3600},
}

func fieldNumber(value, from, to string) (float64, error) {
	v, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, err
	}
	from = strings.ToLower(from)
	to = strings.ToLower(to)
	if from == "" || from == to {
		return v, nil
	}
	a, ok := unitFactors[from]
	b, other := unitFactors[to]
	if !ok || !other || a.group != b.group {
		return 0, fmt.Errorf("expected unit %q", to)
	}
	return v * a.factor / b.factor, nil
}
func matchExercise(exercises []Exercise, line string) (*Exercise, string) {
	var match *Exercise
	rest := ""
	longest := 0
	for i, e := range exercises {
		for _, n := range append([]string{e.Name}, e.Aliases...) {
			n = strings.TrimSpace(n)
			if len(n) <= longest || len(line) < len(n) || !strings.EqualFold(line[:len(n)], n) {
				continue
			}
			tail := line[len(n):]
			if tail != "" && !strings.ContainsAny(tail[:1], " :|") {
				continue
			}
			match = &exercises[i]
			rest = strings.TrimLeft(tail, " :|")
			longest = len(n)
		}
	}
	return match, rest
}
func exerciseLine(ex Exercise, detail string) ([]Values, error) {
	fields := map[string]Field{}
	for _, f := range ex.Fields {
		fields[strings.ToLower(f.Key)] = f
	}
	if detail == "" {
		return []Values{{}}, nil
	}
	if m := repeatedReps.FindStringSubmatch(detail); m != nil && fields["reps"].Type == "number" {
		repeat := 1
		if m[1] != "" {
			repeat, _ = strconv.Atoi(m[1])
		}
		if repeat < 1 || repeat > 1000 {
			return nil, errors.New("set count must be between 1 and 1000")
		}
		reps, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			return nil, err
		}
		row := Values{fields["reps"].Key: reps}
		if m[3] != "" {
			key := "load"
			if strings.HasPrefix(strings.ToLower(m[5]), "assist") {
				key = "assistance"
			} else if m[5] != "" || fields[key].Key == "" {
				key = "added load"
			}
			f := fields[key]
			if f.Type != "number" {
				return nil, fmt.Errorf("exercise needs a numeric %s field", key)
			}
			v, err := fieldNumber(m[3], m[4], f.Unit)
			if err != nil {
				return nil, err
			}
			row[f.Key] = v
		}
		rows := make([]Values, repeat)
		for i := range rows {
			rows[i] = row
		}
		return rows, nil
	}
	row := Values{}
	for _, piece := range strings.Split(detail, ",") {
		name, val, explicit := strings.Cut(strings.TrimSpace(piece), "=")
		var f Field
		if explicit {
			f = fields[strings.ToLower(strings.TrimSpace(name))]
			val = strings.TrimSpace(val)
		} else {
			m := quantity.FindStringSubmatch(name)
			if m != nil && m[2] != "" {
				for _, candidate := range ex.Fields {
					if candidate.Type == "number" && candidate.Unit != "" {
						if _, err := fieldNumber(m[1], m[2], candidate.Unit); err == nil {
							if f.Key != "" {
								return nil, errors.New("use field=value for ambiguous units")
							}
							f = candidate
						}
					}
				}
			}
			val = name
		}
		if f.Key == "" {
			return nil, fmt.Errorf("unknown measurement in %q; use field=value", piece)
		}
		if _, ok := row[f.Key]; ok {
			return nil, fmt.Errorf("duplicate measurement %q", f.Key)
		}
		switch f.Type {
		case "text":
			row[f.Key] = val
		case "boolean":
			v, err := strconv.ParseBool(val)
			if err != nil {
				return nil, fmt.Errorf("%s expects true or false", f.Key)
			}
			row[f.Key] = v
		case "number":
			m := quantity.FindStringSubmatch(val)
			if m == nil {
				return nil, fmt.Errorf("%s expects a number", f.Key)
			}
			v, err := fieldNumber(m[1], m[2], f.Unit)
			if err != nil {
				return nil, err
			}
			row[f.Key] = v
		}
	}
	return []Values{row}, nil
}

// A vertical bar explicitly separates a new exercise name from its typed fields.
func recordActivityLine(tx *sql.Tx, pid, line, when, source string, create bool) (int64, bool, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return 0, false, errors.New("enter an activity name")
	}
	list, err := readExercises(tx, pid)
	if err != nil {
		return 0, false, err
	}
	ex, detail := matchExercise(list, line)
	if name, tail, ok := strings.Cut(line, "|"); ok {
		ex, detail = matchExercise(list, strings.TrimSpace(name))
		if detail != "" {
			ex = nil
		}
		detail = strings.TrimSpace(tail)
	}
	if ex == nil {
		if !create {
			return 0, false, nil
		}
		name, tail, _ := strings.Cut(line, "|")
		name = strings.TrimSpace(name)
		detail = strings.TrimSpace(tail)
		fields := []Field{}
		if detail != "" {
			for _, part := range strings.Split(detail, ",") {
				key, value, ok := strings.Cut(part, "=")
				if !ok {
					return 0, true, errors.New("use Name | Field=value for a new activity")
				}
				key = strings.TrimSpace(key)
				value = strings.TrimSpace(value)
				f := Field{Key: key, Type: "text"}
				if m := quantity.FindStringSubmatch(value); m != nil {
					f.Type = "number"
					f.Unit = m[2]
				} else if value == "true" || value == "false" {
					f.Type = "boolean"
				}
				fields = append(fields, f)
			}
		}
		id, err := saveExercise(tx, pid, activityArgs{Name: name, Fields: fields})
		if err != nil {
			return 0, true, err
		}
		ex = &Exercise{ID: id, Name: name, Fields: fields}
	}
	results, err := exerciseLine(*ex, detail)
	if err != nil {
		return 0, true, err
	}
	id, err := saveSession(tx, pid, activityArgs{Name: ex.Name, StartedAt: when, State: "finished", Parts: []Part{{ExerciseID: ex.ID, Results: results}}})
	if err == nil {
		_, err = tx.Exec("UPDATE workouts SET source=? WHERE id=?", source, id)
	}
	return id, true, err
}
func quickActivity(db *sql.DB, pid, line, when, source string, create bool) (*logResult, bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	id, matched, err := recordActivityLine(tx, pid, line, when, source, create)
	if err != nil || !matched {
		return nil, matched, err
	}
	if err = tx.Commit(); err != nil {
		return nil, true, err
	}
	w, err := getWorkout(db, pid, id)
	if err != nil {
		return nil, true, err
	}
	return &logResult{Workouts: []Workout{*w}, Parsed: true}, true, nil
}
func exerciseGoal(db *sql.DB, pid, kind, from, to string) (float64, error) {
	pieces := strings.SplitN(kind, ":", 3)
	if len(pieces) != 3 {
		return 0, errors.New("invalid exercise goal")
	}
	id, err := strconv.ParseInt(pieces[1], 10, 64)
	if err != nil {
		return 0, err
	}
	base := ` FROM workouts w JOIN json_each(w.parts) p JOIN json_each(p.value,'$.results') effort WHERE w.project_id=? AND w.state='finished' AND w.started_at BETWEEN ? AND ? AND json_extract(p.value,'$.exercise_id')=?`
	args := []any{pid, from, to, id}
	var query string
	switch pieces[2] {
	case "sessions":
		query = "SELECT COUNT(DISTINCT w.id)" + base
	case "days":
		query = "SELECT COUNT(DISTINCT date(w.started_at))" + base
	default:
		key, ok := strings.CutPrefix(pieces[2], "sum:")
		if !ok {
			return 0, errors.New("invalid exercise goal measurement")
		}
		query = "SELECT coalesce(sum((SELECT f.value FROM json_each(effort.value) f WHERE f.key=? AND f.type IN ('real','integer'))),0)" + base
		args = append([]any{key}, args...)
	}
	var value float64
	err = db.QueryRow(query, args...).Scan(&value)
	return value, err
}
