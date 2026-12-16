package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type store struct{ db *sql.DB }

// Reconciliation needs lifecycle state, not potentially megabytes of fixture
// JSON. Keep this projection separate from Definition so the worker cannot
// accidentally depend on an unpopulated specification.
type definitionLifecycle struct {
	ID                string
	DesiredState      string
	ReconcileStatus   string
	ReconcileFailures int
	ReconcileNextAt   *time.Time
	HasActiveRun      bool
}

const definitionLifecycleColumns = `d.id,d.desired_state,d.reconcile_status,d.reconcile_failures,d.reconcile_next_at,
	EXISTS(SELECT 1 FROM environment_runs r WHERE r.environment_id=d.id AND r.status IN ('starting','running','stopping'))`

func scanDefinitionLifecycle(row rowScanner) (*definitionLifecycle, error) {
	var d definitionLifecycle
	var next sql.NullString
	err := row.Scan(&d.ID, &d.DesiredState, &d.ReconcileStatus, &d.ReconcileFailures, &next, &d.HasActiveRun)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.ReconcileNextAt = parseOptionalTime(next)
	return &d, nil
}

func (s store) listDefinitionLifecycles() ([]definitionLifecycle, error) {
	rows, err := s.db.Query(`SELECT ` + definitionLifecycleColumns + ` FROM environment_definitions d ORDER BY d.updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []definitionLifecycle
	for rows.Next() {
		d, err := scanDefinitionLifecycle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (s store) getDefinitionLifecycle(id string) (*definitionLifecycle, error) {
	return scanDefinitionLifecycle(s.db.QueryRow(`SELECT `+definitionLifecycleColumns+` FROM environment_definitions d WHERE d.id=?`, id))
}

func (s store) getDefinition(id string) (*Definition, error) {
	var d Definition
	var raw, created, updated string
	var next, degraded sql.NullString
	err := s.db.QueryRow(`SELECT id,name,description,desired_state,spec_version,spec_json,created_at,updated_at,reconcile_status,reconcile_failures,reconcile_error,reconcile_next_at,degraded_at FROM environment_definitions WHERE id=?`, id).Scan(&d.ID, &d.Name, &d.Description, &d.DesiredState, &d.SpecVersion, &raw, &created, &updated, &d.ReconcileStatus, &d.ReconcileFailures, &d.ReconcileError, &next, &degraded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(raw), &d.Spec); err != nil {
		return nil, err
	}
	// Always derive the digest from the spec text just read, so it describes
	// exactly the spec returned (and used by pinned runs) with this read.
	if d.SpecDigest, err = specDigest([]byte(raw)); err != nil {
		return nil, err
	}
	d.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	d.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	d.ReconcileNextAt = parseOptionalTime(next)
	d.DegradedAt = parseOptionalTime(degraded)
	d.ActiveRun, _ = s.activeRun(id)
	return &d, nil
}

var errDefinitionExists = errors.New("environment already exists")

func (s store) saveDefinition(d *Definition) error {
	return s.writeDefinition(d, false)
}

func (s store) writeDefinition(d *Definition, update bool) error {
	raw, err := rawSpec(d.Spec)
	if err != nil {
		return err
	}
	if d.SpecDigest, err = specDigest([]byte(raw)); err != nil {
		return err
	}
	now := time.Now().UTC()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	d.UpdatedAt = now
	if d.SpecVersion == 0 {
		d.SpecVersion = 1
	}
	if d.DesiredState == "" {
		d.DesiredState = "stopped"
	}
	var result sql.Result
	if update {
		result, err = s.db.Exec(`UPDATE environment_definitions SET name=?,description=?,desired_state=?,spec_version=?,spec_json=?,spec_digest=?,updated_at=?,reconcile_status='healthy',reconcile_failures=0,reconcile_error='',reconcile_next_at=NULL,degraded_at=NULL WHERE id=?`,
			d.Name, d.Description, d.DesiredState, d.SpecVersion, raw, d.SpecDigest, now.Format(time.RFC3339Nano), d.ID)
	} else {
		result, err = s.db.Exec(`INSERT INTO environment_definitions(id,name,description,desired_state,spec_version,spec_json,spec_digest,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
			d.ID, d.Name, d.Description, d.DesiredState, d.SpecVersion, raw, d.SpecDigest, d.CreatedAt.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	}
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		if update {
			return errors.New("environment not found")
		}
		return errDefinitionExists
	}
	return nil
}

// backfillSpecDigests fills spec_digest for definitions written before 0.11.0,
// so summary listings can report it without reading specifications. It reads
// one specification at a time and is a no-op once every row has a digest.
func (s store) backfillSpecDigests() (int, error) {
	rows, err := s.db.Query(`SELECT id FROM environment_definitions WHERE spec_digest=''`)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	filled := 0
	for _, id := range ids {
		var raw string
		err := s.db.QueryRow(`SELECT spec_json FROM environment_definitions WHERE id=? AND spec_digest=''`, id).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return filled, err
		}
		digest, err := specDigest([]byte(raw))
		if err != nil {
			return filled, fmt.Errorf("environment %s: %w", id, err)
		}
		// Guard on spec_json so a concurrent update keeps its own digest.
		if _, err := s.db.Exec(`UPDATE environment_definitions SET spec_digest=? WHERE id=? AND spec_digest='' AND spec_json=?`, digest, id, raw); err != nil {
			return filled, err
		}
		filled++
	}
	return filled, nil
}

func (s store) clearReconcileState(id string) error {
	_, err := s.db.Exec(`UPDATE environment_definitions SET reconcile_status='healthy',reconcile_failures=0,reconcile_error='',reconcile_next_at=NULL,degraded_at=NULL WHERE id=?`, id)
	return err
}

func (s store) setReconcileFailure(id string, failures int, message, status string, nextAt, degradedAt *time.Time) error {
	var next, degraded any
	if nextAt != nil {
		next = nextAt.UTC().Format(time.RFC3339Nano)
	}
	if degradedAt != nil {
		degraded = degradedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.Exec(`UPDATE environment_definitions SET reconcile_status=?,reconcile_failures=?,reconcile_error=?,reconcile_next_at=?,degraded_at=?,updated_at=? WHERE id=?`, status, failures, message, next, degraded, time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}

func (s store) deleteDefinition(id string) error {
	_, err := s.db.Exec(`DELETE FROM environment_definitions WHERE id=?`, id)
	return err
}
func (s store) setDesired(id, state string) error {
	_, err := s.db.Exec(`UPDATE environment_definitions SET desired_state=?,updated_at=? WHERE id=?`, state, time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}

const runColumns = `id,environment_id,runtime_id,kind,status,error,started_at,stopped_at,pinned_environment_id,spec_version,spec_digest`

func (s store) createRun(r *Run) error {
	_, err := s.db.Exec(`INSERT INTO environment_runs(id,environment_id,runtime_id,kind,status,error,started_at,pinned_environment_id,spec_version,spec_digest) VALUES(?,?,?,?,?,?,?,?,?,?)`, r.ID, r.EnvironmentID, r.RuntimeID, r.Kind, r.Status, r.Error, r.StartedAt.Format(time.RFC3339Nano), r.PinnedEnvironmentID, r.SpecVersion, r.SpecDigest)
	return err
}
func (s store) updateRun(id, status, msg string) error {
	var stopped any
	if status == "stopped" || status == "failed" || status == "expired" {
		stopped = time.Now().UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.Exec(`UPDATE environment_runs SET status=?,error=?,stopped_at=CASE WHEN ? IN ('starting','running') THEN NULL ELSE COALESCE(stopped_at,?) END WHERE id=?`, status, msg, status, stopped, id)
	return err
}

func (s store) transitionRun(id, from, status, msg string) (bool, error) {
	var stopped any
	if status == "stopped" || status == "failed" || status == "expired" {
		stopped = time.Now().UTC().Format(time.RFC3339Nano)
	}
	result, err := s.db.Exec(`UPDATE environment_runs SET status=?,error=?,stopped_at=CASE WHEN ? IN ('starting','running') THEN NULL ELSE COALESCE(stopped_at,?) END WHERE id=? AND status=?`, status, msg, status, stopped, id, from)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed == 1, err
}

func (s store) activeRun(environmentID string) (*Run, error) {
	row := s.db.QueryRow(`SELECT `+runColumns+` FROM environment_runs WHERE environment_id=? AND status IN ('starting','running','stopping') ORDER BY started_at DESC LIMIT 1`, environmentID)
	return scanRun(row)
}

func (s store) activeRuns(environmentID string) ([]Run, error) {
	rows, err := s.db.Query(`SELECT `+runColumns+` FROM environment_runs WHERE (? = '' OR environment_id=?) AND status IN ('starting','running','stopping') ORDER BY started_at DESC`, environmentID, environmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		if run != nil {
			out = append(out, *run)
		}
	}
	return out, rows.Err()
}
func (s store) getRun(id string) (*Run, error) {
	return scanRun(s.db.QueryRow(`SELECT `+runColumns+` FROM environment_runs WHERE id=? OR runtime_id=? LIMIT 1`, id, id))
}
func (s store) listRuns() ([]Run, error) {
	rows, err := s.db.Query(`SELECT ` + runColumns + ` FROM environment_runs ORDER BY started_at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		if r != nil {
			out = append(out, *r)
		}
	}
	return out, rows.Err()
}

type rowScanner interface{ Scan(...any) error }

func scanRun(row rowScanner) (*Run, error) {
	var r Run
	var started string
	var stopped sql.NullString
	err := row.Scan(&r.ID, &r.EnvironmentID, &r.RuntimeID, &r.Kind, &r.Status, &r.Error, &started, &stopped, &r.PinnedEnvironmentID, &r.SpecVersion, &r.SpecDigest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
	if stopped.Valid {
		t, _ := time.Parse(time.RFC3339Nano, stopped.String)
		r.StoppedAt = &t
	}
	return &r, nil
}

func parseOptionalTime(value sql.NullString) *time.Time {
	if !value.Valid {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value.String)
	if err != nil {
		return nil
	}
	return &parsed
}

func (s store) saveSnapshot(x Snapshot) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO environment_snapshots(id,environment_id,description,created_at) VALUES(?,?,?,?)`, x.ID, x.EnvironmentID, x.Description, x.CreatedAt.Format(time.RFC3339Nano))
	return err
}
func (s store) deleteSnapshot(id string) error {
	_, err := s.db.Exec(`DELETE FROM environment_snapshots WHERE id=?`, id)
	return err
}

func (s store) setting(key string) (string, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM environment_settings WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

func (s store) setSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO environment_settings(key,value,updated_at) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, key, value, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s store) saveVoiceCall(call *VoiceCall) error {
	spec, err := json.Marshal(call.Spec)
	if err != nil {
		return err
	}
	result, err := json.Marshal(call)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	created := call.StartedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	_, err = s.db.Exec(`INSERT INTO environment_voice_calls(id,run_id,status,spec_json,result_json,error,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET status=excluded.status,result_json=excluded.result_json,error=excluded.error,updated_at=excluded.updated_at WHERE environment_voice_calls.status != 'cancelled'`,
		call.ID, call.RunID, call.Status, string(spec), string(result), call.Error, created.Format(time.RFC3339Nano), now)
	return err
}

func (s store) getVoiceCall(id string) (*VoiceCall, error) {
	var raw string
	err := s.db.QueryRow(`SELECT result_json FROM environment_voice_calls WHERE id=?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var call VoiceCall
	if err := json.Unmarshal([]byte(raw), &call); err != nil {
		return nil, err
	}
	return &call, nil
}

func (s store) listVoiceCalls(runID string) ([]VoiceCall, error) {
	rows, err := s.db.Query(`SELECT result_json FROM environment_voice_calls WHERE run_id=? ORDER BY created_at DESC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VoiceCall{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var call VoiceCall
		if err := json.Unmarshal([]byte(raw), &call); err != nil {
			return nil, err
		}
		out = append(out, call)
	}
	return out, rows.Err()
}

func (s store) createProtocolFixture(x *ProtocolFixtureInstance) error {
	config, err := json.Marshal(x.Config)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if x.CreatedAt.IsZero() {
		x.CreatedAt = now
	}
	x.UpdatedAt = now
	_, err = s.db.Exec(`INSERT INTO environment_protocol_fixtures(run_id,fixture_id,pack,pack_version,protocol,target_app,status,config_json,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, x.RunID, x.ID, x.Pack, x.Version, x.Protocol, x.TargetApp, x.Status, string(config), x.CreatedAt.Format(time.RFC3339Nano), x.UpdatedAt.Format(time.RFC3339Nano))
	return err
}

func (s store) getProtocolFixture(runID, fixtureID string) (*ProtocolFixtureInstance, error) {
	return scanProtocolFixture(s.db.QueryRow(`SELECT run_id,fixture_id,pack,pack_version,protocol,target_app,status,config_json,created_at,updated_at
		FROM environment_protocol_fixtures WHERE run_id=? AND fixture_id=?`, runID, fixtureID))
}

func (s store) listProtocolFixtures(runID string) ([]ProtocolFixtureInstance, error) {
	return s.listProtocolFixturesForRuns([]string{runID})
}

func (s store) listProtocolFixturesForRuns(ids []string) ([]ProtocolFixtureInstance, error) {
	if len(ids) == 0 {
		return []ProtocolFixtureInstance{}, nil
	}
	clause, args := runIDsClause(ids)
	rows, err := s.db.Query(`SELECT run_id,fixture_id,pack,pack_version,protocol,target_app,status,config_json,created_at,updated_at
		FROM environment_protocol_fixtures WHERE run_id IN (`+clause+`) ORDER BY fixture_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProtocolFixtureInstance{}
	for rows.Next() {
		x, err := scanProtocolFixture(rows)
		if err != nil {
			return nil, err
		}
		if x != nil {
			out = append(out, *x)
		}
	}
	return out, rows.Err()
}

func scanProtocolFixture(row rowScanner) (*ProtocolFixtureInstance, error) {
	var x ProtocolFixtureInstance
	var config, created, updated string
	err := row.Scan(&x.RunID, &x.ID, &x.Pack, &x.Version, &x.Protocol, &x.TargetApp, &x.Status, &config, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(config), &x.Config); err != nil {
		return nil, err
	}
	x.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	x.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	return &x, nil
}

func (s store) setProtocolFixturesStatus(runID, status string) error {
	_, err := s.db.Exec(`UPDATE environment_protocol_fixtures SET status=?,updated_at=? WHERE run_id=?`, status, time.Now().UTC().Format(time.RFC3339Nano), runID)
	return err
}

func (s store) addProtocolEvent(event *ProtocolFixtureEvent) error {
	data, err := json.Marshal(event.Data)
	if err != nil {
		return err
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}
	result, err := s.db.Exec(`INSERT INTO environment_protocol_events(run_id,fixture_id,call_id,type,direction,data_json,created_at)
		VALUES(?,?,?,?,?,?,?)`, event.RunID, event.FixtureID, event.CallID, event.Type, event.Direction, string(data), event.CreatedAt.Format(time.RFC3339Nano))
	if err == nil {
		event.ID, _ = result.LastInsertId()
	}
	return err
}

func (s store) listProtocolEvents(runID, fixtureID, callID string) ([]ProtocolFixtureEvent, error) {
	query := `SELECT id,run_id,fixture_id,call_id,type,direction,data_json,created_at FROM environment_protocol_events WHERE run_id=? AND fixture_id=?`
	args := []any{runID, fixtureID}
	if callID != "" {
		query += ` AND call_id=?`
		args = append(args, callID)
	}
	query += ` ORDER BY id`
	return s.queryProtocolEvents(query, args...)
}

func (s store) queryProtocolEvents(query string, args ...any) ([]ProtocolFixtureEvent, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProtocolFixtureEvent{}
	for rows.Next() {
		var event ProtocolFixtureEvent
		var data, created string
		if err := rows.Scan(&event.ID, &event.RunID, &event.FixtureID, &event.CallID, &event.Type, &event.Direction, &data, &created); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(data), &event.Data)
		event.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, event)
	}
	return out, rows.Err()
}

func (s store) createWebFixture(x *WebFixtureInstance) error {
	seed, err := json.Marshal(x.Seed)
	if err != nil {
		return err
	}
	initial, err := json.Marshal(x.InitialState)
	if err != nil {
		return err
	}
	state, err := json.Marshal(x.State)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if x.CreatedAt.IsZero() {
		x.CreatedAt = now
	}
	x.UpdatedAt = now
	if x.Status == "" {
		x.Status = "running"
	}
	_, err = s.db.Exec(`INSERT INTO environment_web_fixtures(run_id,fixture_id,pack,pack_version,scenario,token,seed_json,initial_state_json,state_json,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, x.RunID, x.ID, x.Pack, x.Version, x.Scenario, x.Token, string(seed), string(initial), string(state), x.Status, x.CreatedAt.Format(time.RFC3339Nano), x.UpdatedAt.Format(time.RFC3339Nano))
	return err
}

func (s store) getWebFixture(runID, fixtureID string) (*WebFixtureInstance, error) {
	row := s.db.QueryRow(`SELECT run_id,fixture_id,pack,pack_version,scenario,token,seed_json,initial_state_json,state_json,status,created_at,updated_at FROM environment_web_fixtures WHERE run_id=? AND fixture_id=?`, runID, fixtureID)
	return scanWebFixture(row)
}

func (s store) getWebFixtureByToken(runID, fixtureID, token string) (*WebFixtureInstance, error) {
	row := s.db.QueryRow(`SELECT run_id,fixture_id,pack,pack_version,scenario,token,seed_json,initial_state_json,state_json,status,created_at,updated_at FROM environment_web_fixtures WHERE run_id=? AND fixture_id=? AND token=?`, runID, fixtureID, token)
	return scanWebFixture(row)
}

func (s store) listWebFixtures(runID string) ([]WebFixtureInstance, error) {
	return s.listWebFixturesForRuns([]string{runID})
}

func (s store) listWebFixturesForRuns(ids []string) ([]WebFixtureInstance, error) {
	if len(ids) == 0 {
		return []WebFixtureInstance{}, nil
	}
	clause, args := runIDsClause(ids)
	rows, err := s.db.Query(`SELECT run_id,fixture_id,pack,pack_version,scenario,token,seed_json,initial_state_json,state_json,status,created_at,updated_at FROM environment_web_fixtures WHERE run_id IN (`+clause+`) ORDER BY fixture_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WebFixtureInstance{}
	for rows.Next() {
		x, err := scanWebFixture(rows)
		if err != nil {
			return nil, err
		}
		if x != nil {
			out = append(out, *x)
		}
	}
	return out, rows.Err()
}

func scanWebFixture(row rowScanner) (*WebFixtureInstance, error) {
	var x WebFixtureInstance
	var seed, initial, state, created, updated string
	err := row.Scan(&x.RunID, &x.ID, &x.Pack, &x.Version, &x.Scenario, &x.Token, &seed, &initial, &state, &x.Status, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(seed), &x.Seed); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(initial), &x.InitialState); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(state), &x.State); err != nil {
		return nil, err
	}
	x.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	x.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	return &x, nil
}

func (s store) updateWebFixtureState(runID, fixtureID string, state map[string]any) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE environment_web_fixtures SET state_json=?,updated_at=? WHERE run_id=? AND fixture_id=?`, string(raw), time.Now().UTC().Format(time.RFC3339Nano), runID, fixtureID)
	return err
}

func (s store) setWebFixturesStatus(runID, status string) error {
	_, err := s.db.Exec(`UPDATE environment_web_fixtures SET status=?,updated_at=? WHERE run_id=?`, status, time.Now().UTC().Format(time.RFC3339Nano), runID)
	return err
}

func (s store) resetWebFixture(runID, fixtureID string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE environment_web_fixtures SET state_json=initial_state_json,updated_at=? WHERE run_id=? AND fixture_id=?`, now, runID, fixtureID); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM environment_web_fixture_events WHERE run_id=? AND fixture_id=?`, runID, fixtureID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s store) appendWebFixtureEvent(event *WebFixtureEvent) error {
	raw, err := json.Marshal(event.Data)
	if err != nil {
		return err
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}
	result, err := s.db.Exec(`INSERT INTO environment_web_fixture_events(run_id,fixture_id,type,data_json,created_at) VALUES(?,?,?,?,?)`, event.RunID, event.FixtureID, event.Type, string(raw), event.CreatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	event.ID, _ = result.LastInsertId()
	return nil
}

func (s store) listWebFixtureEvents(runID, fixtureID string) ([]WebFixtureEvent, error) {
	rows, err := s.db.Query(`SELECT id,run_id,fixture_id,type,data_json,created_at FROM environment_web_fixture_events WHERE run_id=? AND fixture_id=? ORDER BY id`, runID, fixtureID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WebFixtureEvent{}
	for rows.Next() {
		var event WebFixtureEvent
		var raw, created string
		if err := rows.Scan(&event.ID, &event.RunID, &event.FixtureID, &event.Type, &raw, &created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &event.Data); err != nil {
			return nil, err
		}
		event.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, event)
	}
	return out, rows.Err()
}

func (s store) saveWebFixtureSnapshots(snapshotID, runID string) error {
	fixtures, err := s.listWebFixtures(runID)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`DELETE FROM environment_web_fixture_snapshots WHERE snapshot_id=?`, snapshotID); err != nil {
		return err
	}
	for _, x := range fixtures {
		seed, _ := json.Marshal(x.Seed)
		state, _ := json.Marshal(x.State)
		if _, err = tx.Exec(`INSERT INTO environment_web_fixture_snapshots(snapshot_id,fixture_id,pack,pack_version,scenario,seed_json,state_json,created_at) VALUES(?,?,?,?,?,?,?,?)`, snapshotID, x.ID, x.Pack, x.Version, x.Scenario, string(seed), string(state), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s store) webFixtureSnapshot(snapshotID, fixtureID string) (map[string]any, bool, error) {
	var raw string
	err := s.db.QueryRow(`SELECT state_json FROM environment_web_fixture_snapshots WHERE snapshot_id=? AND fixture_id=?`, snapshotID, fixtureID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var state map[string]any
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return nil, false, err
	}
	return state, true, nil
}

func (s store) deleteWebFixtureSnapshots(snapshotID string) error {
	_, err := s.db.Exec(`DELETE FROM environment_web_fixture_snapshots WHERE snapshot_id=?`, snapshotID)
	return err
}

func runIDsClause(ids []string) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(ids)), ","), args
}
