package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// actors_context_list answers "which saved logins can this actor run as, and
// which account did each one last prove to be?". Saved contexts live in the
// Computer app; Actors only holds their ids. This joins three sources:
//
//   - Computer's context catalog (name, backend, last use),
//   - the current actor definitions (defaults and presets that name a context),
//   - Actors' own run history (last run and last completed run per context,
//     with that run's expected_* inputs: the identity an operation asserts).
//
// It returns no credentials: Computer's catalog holds none, and only scalar
// expected_* values are copied from run inputs.

const (
	contextListRunScan       = 2000
	contextListExpectedLimit = 20
	contextListValueBytes    = 200
)

type contextUse struct {
	ActorID   int64    `json:"actor_id"`
	ActorName string   `json:"actor_name"`
	Default   bool     `json:"default,omitempty"`
	Presets   []string `json:"presets,omitempty"`
}

type contextRunRef struct {
	RunID     int64          `json:"run_id"`
	ActorID   int64          `json:"actor_id"`
	Status    string         `json:"status"`
	Operation string         `json:"operation,omitempty"`
	Preset    string         `json:"preset,omitempty"`
	At        string         `json:"at"`
	Expected  map[string]any `json:"expected,omitempty"`
}

type contextListEntry struct {
	ContextID        string         `json:"context_id"`
	Name             string         `json:"name,omitempty"`
	Backend          string         `json:"backend,omitempty"`
	InComputer       bool           `json:"in_computer"`
	ComputerLastUsed string         `json:"computer_last_used_at,omitempty"`
	UsedBy           []contextUse   `json:"used_by"`
	LastRun          *contextRunRef `json:"last_run,omitempty"`
	LastCompleted    *contextRunRef `json:"last_completed_run,omitempty"`
}

type computerContextRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Backend    string `json:"backend"`
	LastUsedAt string `json:"last_used_at"`
}

// contextRefs is the part of a definition that decides which context a run
// uses. Decoding only these fields keeps large definitions cheap to scan.
type contextRefs struct {
	Defaults map[string]any            `json:"defaults"`
	Presets  map[string]map[string]any `json:"presets"`
	Browser  actorBrowser              `json:"browser"`
	Variants map[string]struct {
		Browser *actorBrowser `json:"browser"`
	} `json:"variants"`
}

// contextIDs renders every browser context reference with vars. Template
// references that vars cannot fill are skipped: they name no context yet.
func (r contextRefs) contextIDs(vars map[string]any) []string {
	raw := []string{r.Browser.ContextID}
	for _, v := range r.Variants {
		if v.Browser != nil {
			raw = append(raw, v.Browser.ContextID)
		}
	}
	out := []string{}
	seen := map[string]bool{}
	for _, ref := range raw {
		id := renderContextRef(ref, vars)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func renderContextRef(ref string, vars map[string]any) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if !strings.Contains(ref, "{{") {
		return ref
	}
	value, err := renderActorValue(ref, vars)
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(stringFromAny(value))
	if strings.Contains(id, "{{") {
		return ""
	}
	return id
}

func (a *App) toolContextList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	actorID := int64ArgLocal(args, "actor_id")
	entries := map[string]*contextListEntry{}
	entry := func(id string) *contextListEntry {
		e := entries[id]
		if e == nil {
			e = &contextListEntry{ContextID: id, UsedBy: []contextUse{}}
			entries[id] = e
		}
		return e
	}

	// Current definitions: which actor defaults and presets name a context.
	var actors []actorRecord
	if actorID > 0 {
		rec, err := getActor(ctx, actorID, "")
		if err != nil {
			return nil, err
		}
		if rec == nil {
			return nil, errors.New("actor not found")
		}
		actors = []actorRecord{*rec}
	} else {
		var err error
		if actors, err = listActors(ctx, nil, 500); err != nil {
			return nil, err
		}
	}
	actorNames := map[int64]string{}
	for _, rec := range actors {
		actorNames[rec.ID] = rec.Name
		raw, err := json.Marshal(rec.Definition)
		if err != nil {
			return nil, err
		}
		var refs contextRefs
		if err := json.Unmarshal(raw, &refs); err != nil {
			return nil, err
		}
		uses := map[string]*contextUse{}
		use := func(id string) *contextUse {
			u := uses[id]
			if u == nil {
				u = &contextUse{ActorID: rec.ID, ActorName: rec.Name}
				uses[id] = u
			}
			return u
		}
		for _, id := range refs.contextIDs(mergeActorMaps(nil, refs.Defaults)) {
			use(id).Default = true
		}
		presetNames := make([]string, 0, len(refs.Presets))
		for name := range refs.Presets {
			presetNames = append(presetNames, name)
		}
		sort.Strings(presetNames)
		for _, name := range presetNames {
			vars := mergeActorMaps(mergeActorMaps(nil, refs.Defaults), refs.Presets[name])
			for _, id := range refs.contextIDs(vars) {
				u := use(id)
				u.Presets = append(u.Presets, name)
			}
		}
		for id, u := range uses {
			e := entry(id)
			e.UsedBy = append(e.UsedBy, *u)
		}
	}

	// Run history: last run and last completed run per context.
	runsScanned, err := scanContextRuns(ctx, actorID, entry)
	if err != nil {
		return nil, err
	}

	// Computer catalog: names, backends, and (without actor_id) every saved
	// context, so unused logins show as available.
	out := map[string]any{"runs_scanned": runsScanned}
	callCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var catalog struct {
		Contexts []computerContextRow `json:"contexts"`
	}
	if err := sdk.CallAppResultContext(callCtx, ctx.PlatformAPI(), "computer", "computer_context_list", withProjectID(ctx, map[string]any{"backend": "all"}), &catalog); err != nil {
		out["computer_error"] = err.Error()
	}
	order := map[string]int{}
	for i, row := range catalog.Contexts {
		id := strings.TrimSpace(row.ID)
		if id == "" {
			continue
		}
		order[id] = i
		e := entries[id]
		if e == nil {
			if actorID > 0 {
				continue
			}
			e = entry(id)
		}
		e.InComputer = true
		e.Name, e.Backend, e.ComputerLastUsed = row.Name, row.Backend, row.LastUsedAt
	}

	list := make([]*contextListEntry, 0, len(entries))
	for _, e := range entries {
		sort.Slice(e.UsedBy, func(i, j int) bool { return e.UsedBy[i].ActorID < e.UsedBy[j].ActorID })
		for i := range e.UsedBy {
			if e.UsedBy[i].ActorName == "" {
				e.UsedBy[i].ActorName = actorNames[e.UsedBy[i].ActorID]
			}
		}
		list = append(list, e)
	}
	sort.SliceStable(list, func(i, j int) bool {
		li, lj := list[i].LastRun, list[j].LastRun
		if (li != nil) != (lj != nil) {
			return li != nil
		}
		if li != nil && li.RunID != lj.RunID {
			return li.RunID > lj.RunID
		}
		oi, iok := order[list[i].ContextID]
		oj, jok := order[list[j].ContextID]
		if iok != jok {
			return iok
		}
		if iok && oi != oj {
			return oi < oj
		}
		return list[i].ContextID < list[j].ContextID
	})
	out["contexts"] = list
	if actorID > 0 {
		out["actor_id"] = actorID
	}
	return out, nil
}

// scanContextRuns walks the most recent runs, newest first. A browser run's
// context is in its queue key; other runs (Mobile) are resolved from their
// definition snapshot, decoded once per actor revision.
func scanContextRuns(ctx *sdk.AppCtx, actorID int64, entry func(string) *contextListEntry) (int, error) {
	query := `SELECT id,actor_id,COALESCE(actor_revision,0),status,queue_key,input_json,created_at,completed_at
		FROM actors_runs WHERE project_id=? AND actor_id IS NOT NULL`
	params := []any{projectID(ctx)}
	if actorID > 0 {
		query += ` AND actor_id=?`
		params = append(params, actorID)
	}
	query += ` ORDER BY id DESC LIMIT ?`
	params = append(params, contextListRunScan)
	rows, err := ctx.AppDB().Query(query, params...)
	if err != nil {
		return 0, err
	}
	type runRow struct {
		id, actorID int64
		revision    int
		status, key string
		input       string
		created     time.Time
		completed   sql.NullTime
	}
	var runs []runRow
	for rows.Next() {
		var r runRow
		if err := rows.Scan(&r.id, &r.actorID, &r.revision, &r.status, &r.key, &r.input, &r.created, &r.completed); err != nil {
			rows.Close()
			return 0, err
		}
		runs = append(runs, r)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	snapshots := map[[2]int64]*contextRefs{}
	refsFor := func(r runRow) *contextRefs {
		k := [2]int64{r.actorID, int64(r.revision)}
		if refs, ok := snapshots[k]; ok {
			return refs
		}
		var raw string
		var refs *contextRefs
		if ctx.AppDB().QueryRow(`SELECT COALESCE(definition_snapshot_json,'') FROM actors_runs WHERE id=?`, r.id).Scan(&raw) == nil && raw != "" {
			var decoded contextRefs
			if json.Unmarshal([]byte(raw), &decoded) == nil {
				refs = &decoded
			}
		}
		snapshots[k] = refs
		return refs
	}

	for _, r := range runs {
		var in struct {
			Operation         string         `json:"operation"`
			Preset            string         `json:"preset"`
			ScheduleOverrides map[string]any `json:"schedule_overrides"`
			Input             map[string]any `json:"input"`
		}
		_ = json.Unmarshal([]byte(r.input), &in)
		refs := (*contextRefs)(nil)
		vars := func() map[string]any {
			if refs == nil {
				refs = refsFor(r)
			}
			v := map[string]any{}
			if refs != nil {
				v = mergeActorMaps(v, refs.Defaults)
				if in.Preset != "" {
					v = mergeActorMaps(v, refs.Presets[in.Preset])
				}
			}
			v = mergeActorMaps(v, in.ScheduleOverrides)
			return mergeActorMaps(v, in.Input)
		}
		contextID := ""
		if strings.HasPrefix(r.key, "context:") {
			contextID = strings.TrimSpace(strings.TrimPrefix(r.key, "context:"))
		} else {
			v := vars()
			if refs != nil {
				if ids := refs.contextIDs(v); len(ids) > 0 {
					contextID = ids[0]
				}
			}
		}
		if contextID == "" {
			continue
		}
		e := entry(contextID)
		at := r.created.UTC().Format(time.RFC3339)
		if r.completed.Valid {
			at = r.completed.Time.UTC().Format(time.RFC3339)
		}
		ref := &contextRunRef{RunID: r.id, ActorID: r.actorID, Status: r.status, Operation: in.Operation, Preset: in.Preset, At: at}
		if e.LastRun == nil {
			e.LastRun = ref
		}
		if r.status == "completed" && e.LastCompleted == nil {
			done := *ref
			done.Expected = expectedInputs(vars())
			e.LastCompleted = &done
		}
	}
	return len(runs), nil
}

// expectedInputs copies the scalar expected_* inputs of a run: the identity
// values an operation asserts (expected_store_id, expected_creator_identity…).
// An operation that asserts them only completes when they matched the page.
func expectedInputs(vars map[string]any) map[string]any {
	keys := []string{}
	for k := range vars {
		if strings.HasPrefix(k, "expected_") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := map[string]any{}
	for _, k := range keys {
		if len(out) == contextListExpectedLimit {
			break
		}
		switch v := vars[k].(type) {
		case string:
			v = strings.TrimSpace(v)
			if v != "" && len(v) <= contextListValueBytes && !strings.Contains(v, "{{") {
				out[k] = v
			}
		case float64, int, int64, bool, json.Number:
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
