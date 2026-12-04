package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ─── Domain types ──────────────────────────────────────────────────

type Function struct {
	WorkerIsolation    string             `json:"worker_isolation"`
	StoreResponses     string             `json:"store_responses"`
	Capture            string             `json:"capture"`
	InvocationPolicy   *InvocationPolicy  `json:"invocation_policy,omitempty"`
	Limits             RuntimePolicy      `json:"limits"`
	RuntimeReadiness   *RuntimeReadiness  `json:"runtime_readiness,omitempty"`
	InstanceKey        string             `json:"-"`
	DeploymentRevision int64              `json:"-"`
	Access             *FunctionAccess    `json:"access,omitempty"`
	ID                 int64              `json:"id"`
	ProjectID          string             `json:"project_id,omitempty"`
	Name               string             `json:"name"`
	Runtime            string             `json:"runtime"`
	SourceKind         string             `json:"source_kind"`
	Source             string             `json:"source,omitempty"`
	RepoID             *int64             `json:"repo_id,omitempty"`
	RepoPath           string             `json:"repo_path,omitempty"`
	SourceHash         string             `json:"source_hash"`
	Env                map[string]string  `json:"env,omitempty"`
	TimeoutMS          int                `json:"timeout_ms"`
	MaxMemoryMB        int                `json:"max_memory_mb"`
	Status             string             `json:"status"`
	FunctionURL        *FunctionURLConfig `json:"function_url,omitempty"`
	ActiveVersionID    *int64             `json:"active_version_id,omitempty"`
	CreatedAt          string             `json:"created_at,omitempty"`
	UpdatedAt          string             `json:"updated_at,omitempty"`
	Stages             []*Stage           `json:"stages,omitempty"`

	// stage / poolKey are set only on an effective invocation target built
	// by resolveInvocationTarget (a stage or a pinned version). They are
	// never persisted; an empty poolKey means the active configuration.
	stage   string
	poolKey string
}

type FunctionURLConfig struct {
	Enabled        bool     `json:"enabled"`
	Token          string   `json:"token,omitempty"`
	AllowedMethods []string `json:"allowed_methods,omitempty"`
	CORS           bool     `json:"cors,omitempty"`
	// Stage, when set, makes the URL run that stage's version and settings
	// (1.23.0). It is part of the URL's configuration, never chosen by the
	// public caller.
	Stage string `json:"stage,omitempty"`
}

// FunctionVersion is one immutable deploy of a function. Created by
// functions_deploy (and by functions_create for v1); built once;
// becomes the function's active version on a successful build.
type FunctionVersion struct {
	Runtime            string `json:"-"`
	ArtifactKey        string `json:"-"`
	DeploymentRevision int64  `json:"-"`
	PackageLock        string `json:"-"`
	ID                 int64  `json:"id"`
	ProjectID          string `json:"project_id,omitempty"`
	FunctionID         int64  `json:"function_id"`
	Version            int    `json:"version"`
	SourceKind         string `json:"source_kind"`
	Source             string `json:"source,omitempty"`
	RepoID             *int64 `json:"repo_id,omitempty"`
	RepoPath           string `json:"repo_path,omitempty"`
	SourceHash         string `json:"source_hash"`
	PackageJSON        string `json:"package_json,omitempty"`
	BuildStatus        string `json:"build_status"` // pending | building | ready | failed
	BuildLog           string `json:"build_log,omitempty"`
	BuildDir           string `json:"build_dir,omitempty"`
	CreatedAt          string `json:"created_at,omitempty"`
	// Reused is set by functions_deploy when identical content already had
	// a ready version, which was returned instead of creating a new one.
	Reused bool `json:"reused,omitempty"`
}

type Invocation struct {
	DetailsExpired bool            `json:"details_expired,omitempty"`
	Identity       StoredResources `json:"identity,omitempty"`
	Resources      StoredResources `json:"resources,omitempty"`
	BuildMS        int64           `json:"build_ms"`
	QueueMS        int64           `json:"queue_ms"`
	ColdStartMS    int64           `json:"cold_start_ms"`
	ExecutionMS    int64           `json:"execution_ms"`
	VersionID      *int64          `json:"version_id,omitempty"`
	Stage          string          `json:"stage,omitempty"`
	ConfigHash     string          `json:"config_hash,omitempty"`
	Truncated      bool            `json:"truncated,omitempty"`
	ID             int64           `json:"id"`
	FunctionID     int64           `json:"function_id"`
	FunctionName   string          `json:"function_name,omitempty"`
	StartedAt      string          `json:"started_at"`
	FinishedAt     string          `json:"finished_at,omitempty"`
	DurationMS     int64           `json:"duration_ms"`
	Status         string          `json:"status"`
	ExitCode       int             `json:"exit_code"`
	TriggerKind    string          `json:"trigger_kind"`
	EventJSON      string          `json:"event_json,omitempty"`
	ResponseBody   string          `json:"response_body,omitempty"`
	ResponseBytes  int64           `json:"response_bytes"`
	// ResponseOmitted names why the body was not stored (authenticated,
	// policy_never, errors_only or success_details_disabled).
	ResponseOmitted string `json:"response_omitted,omitempty"`
	// Capture is the capture mode the call was recorded under (1.31.0;
	// empty for older rows). metadata and none mean the payload fields were
	// never stored, not that they were empty.
	Capture string `json:"capture,omitempty"`
	// PayloadNote explains fields that were never stored, so an empty value
	// is not mistaken for a bug.
	PayloadNote string `json:"payload_note,omitempty"`
	Stderr      string `json:"stderr,omitempty"`
	Error       string `json:"error,omitempty"`
}

type FunctionFilter struct {
	Cursor  string
	Runtime string
	Status  string
	Limit   int
}

type InvocationQuery struct {
	FunctionID int64
	Status     string
	Limit      int
	Cursor     int64
}

// ─── Validation ────────────────────────────────────────────────────

// nameRE constrains function names to URL-safe slugs. Names appear
// in the auto-routed /fn/<name> path so anything outside this set
// would either need escaping or produce 404s — better to reject
// at create time.
var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// validRuntimes is the create-time guard. node + go; see runtime.go
// for why bun is out and python is deferred.
var validRuntimes = map[string]bool{
	"node": true, "go": true,
}

const (
	maxTimeoutMS    = 300_000 // 5 minutes
	maxMemoryMB     = 65536
	defaultTimeout  = 30_000
	defaultMemoryMB = 256
)

var validFunctionURLMethods = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "OPTIONS": true,
}

// ─── Hash helper ───────────────────────────────────────────────────

func hashSource(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ─── CRUD ──────────────────────────────────────────────────────────

// dbCreateFunction inserts a function row. Caller is responsible for
// resolving the source (inline or repo) and computing source_hash —
// kept out of this layer so the DB code stays pure SQL.
func dbCreateFunction(db *sql.DB, pid string, fn *Function) (*Function, error) {
	if !nameRE.MatchString(fn.Name) {
		return nil, errors.New("name must match [a-z0-9][a-z0-9-]{0,62}")
	}
	if !validRuntimes[fn.Runtime] {
		return nil, fmt.Errorf("runtime %q not supported (node|go)", fn.Runtime)
	}
	if fn.SourceKind == "" {
		fn.SourceKind = "inline"
	}
	if fn.SourceKind != "inline" && fn.SourceKind != "repo" {
		return nil, fmt.Errorf("source_kind %q must be inline|repo", fn.SourceKind)
	}
	if fn.SourceKind == "inline" && fn.Source == "" {
		return nil, errors.New("source required for source_kind=inline")
	}
	if fn.SourceKind == "repo" && (fn.RepoID == nil || fn.RepoPath == "") {
		return nil, errors.New("repo_id and repo_path required for source_kind=repo")
	}
	if fn.WorkerIsolation == "" {
		fn.WorkerIsolation = isolateFunctionVersion
	}
	if err := validateWorkerIsolation(fn.WorkerIsolation); err != nil {
		return nil, err
	}
	if fn.StoreResponses == "" {
		fn.StoreResponses = storeResponsesAuto
	}
	if err := validateStoreResponses(fn.StoreResponses); err != nil {
		return nil, err
	}
	if fn.Capture == "" {
		fn.Capture = captureFull
	}
	if err := validateCapture(fn.Capture); err != nil {
		return nil, err
	}
	fn.TimeoutMS = clampInt(fn.TimeoutMS, defaultTimeout, 1, maxTimeoutMS)
	fn.MaxMemoryMB = clampInt(fn.MaxMemoryMB, defaultMemoryMB, 1, maxMemoryMB)

	envJSON, err := encodeEnv(fn.Env)
	if err != nil {
		return nil, err
	}
	fnURLJSON, err := encodeFunctionURL(normalizeFunctionURLConfig(fn.FunctionURL, nil))
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)

	res, err := db.Exec(
		`INSERT INTO functions (
			project_id, name, runtime, source_kind, source, repo_id, repo_path,
			source_hash, env_json, timeout_ms, max_memory_mb, status,
			function_url_json, created_at, updated_at, instance_key, access_json, worker_isolation, store_responses, capture
		 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?, lower(hex(randomblob(16))), ?, ?, ?, ?)`,
		pid, fn.Name, fn.Runtime, fn.SourceKind,
		nullStr(fn.Source), nullableInt64Ptr(fn.RepoID), nullStr(fn.RepoPath),
		fn.SourceHash, envJSON, fn.TimeoutMS, fn.MaxMemoryMB,
		fnURLJSON, now, now, accessJSON(fn.Access), fn.WorkerIsolation, fn.StoreResponses, fn.Capture)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	if fn.InvocationPolicy != nil {
		b, _ := json.Marshal(fn.InvocationPolicy)
		if _, err := db.Exec("INSERT INTO function_invocation_policies(function_id,policy_json) VALUES (?,?)", id, string(b)); err != nil {
			db.Exec("DELETE FROM functions WHERE id=?", id)
			return nil, err
		}
	}
	if fn.Limits != (RuntimePolicy{}) {
		b, _ := json.Marshal(fn.Limits)
		if _, err := db.Exec("INSERT INTO function_runtime_policies(function_id,policy_json) VALUES (?,?)", id, string(b)); err != nil {
			db.Exec("DELETE FROM functions WHERE id=?", id)
			return nil, err
		}
	}
	return dbGetFunction(db, pid, id, "")
}

// dbUpdateFunction merges patch fields into an existing row. Caller
// supplies the source_hash (recomputed when source changed) so this
// stays a pure CRUD primitive.
func dbUpdateFunction(db *sql.DB, pid string, id int64, patch map[string]any, newSourceHash string) (*Function, error) {
	cur, err := dbGetFunction(db, pid, id, "")
	if err != nil {
		return nil, err
	}
	if cur == nil {
		return nil, errors.New("function not found")
	}

	sets := []string{}
	args := []any{}

	if v, ok := patch["runtime"].(string); ok && v != "" {
		if !validRuntimes[v] {
			return nil, fmt.Errorf("runtime %q not supported", v)
		}
		sets = append(sets, "runtime = ?")
		args = append(args, v)
	}
	if v, ok := patch["source_kind"].(string); ok && v != "" {
		if v != "inline" && v != "repo" {
			return nil, fmt.Errorf("source_kind %q must be inline|repo", v)
		}
		sets = append(sets, "source_kind = ?")
		args = append(args, v)
	}
	if _, has := patch["source"]; has {
		sets = append(sets, "source = ?")
		args = append(args, nullStr(strArg(patch, "source")))
	}
	if _, has := patch["repo_id"]; has {
		sets = append(sets, "repo_id = ?")
		args = append(args, nullableInt64(int64Arg(patch, "repo_id")))
	}
	if _, has := patch["repo_path"]; has {
		sets = append(sets, "repo_path = ?")
		args = append(args, nullStr(strArg(patch, "repo_path")))
	}
	if _, has := patch["env"]; has {
		envMap, _ := patch["env"].(map[string]any)
		envStrMap := map[string]string{}
		for k, v := range envMap {
			if s, ok := v.(string); ok {
				envStrMap[k] = s
			}
		}
		envJSON, err := encodeEnv(envStrMap)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "env_json = ?")
		args = append(args, envJSON)
	}
	if _, has := patch["timeout_ms"]; has {
		sets = append(sets, "timeout_ms = ?")
		args = append(args, clampInt(intArg(patch, "timeout_ms", cur.TimeoutMS), cur.TimeoutMS, 1, maxTimeoutMS))
	}
	if _, has := patch["max_memory_mb"]; has {
		sets = append(sets, "max_memory_mb = ?")
		args = append(args, clampInt(intArg(patch, "max_memory_mb", cur.MaxMemoryMB), cur.MaxMemoryMB, 1, maxMemoryMB))
	}
	if v, ok := patch["status"].(string); ok && v != "" {
		if v != "active" && v != "disabled" {
			return nil, fmt.Errorf("status %q must be active|disabled", v)
		}
		sets = append(sets, "status = ?")
		args = append(args, v)
	}
	if raw, has := patch["function_url"]; has {
		next, err := normalizeFunctionURLPatch(cur.FunctionURL, raw)
		if err != nil {
			return nil, err
		}
		encoded, err := encodeFunctionURL(next)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "function_url_json = ?")
		args = append(args, encoded)
	}
	if raw, has := patch["access"]; has {
		b, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "access_json = ?")
		args = append(args, string(b))
	}
	if raw, has := patch["worker_isolation"]; has {
		if err := validateWorkerIsolation(raw); err != nil {
			return nil, err
		}
		sets = append(sets, "worker_isolation = ?")
		args = append(args, raw)
	}
	if raw, has := patch["store_responses"]; has {
		if err := validateStoreResponses(raw); err != nil {
			return nil, err
		}
		sets = append(sets, "store_responses = ?")
		args = append(args, raw)
	}
	if raw, has := patch["capture"]; has {
		if err := validateCapture(raw); err != nil {
			return nil, err
		}
		sets = append(sets, "capture = ?")
		args = append(args, raw)
	}
	if newSourceHash != "" {
		sets = append(sets, "source_hash = ?")
		args = append(args, newSourceHash)
	}

	_, hasInvocationPolicy := patch["invocation_policy"]
	if len(sets) == 0 && patch["limits"] == nil && !hasInvocationPolicy {
		return cur, nil
	}

	sets = append(sets, "updated_at = ?")
	args = append(args, time.Now().UTC().Format(time.RFC3339))
	args = append(args, id, pid, cur.InstanceKey)
	q := `UPDATE functions SET ` + strings.Join(sets, ", ") + ` WHERE id=? AND project_id=? AND instance_key=?`
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if raw, has := patch["invocation_policy"]; has {
		policy, err := parseInvocationPolicy(raw)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(policy)
		if _, err := tx.Exec("INSERT INTO function_invocation_policies(function_id,policy_json) VALUES (?,?) ON CONFLICT(function_id) DO UPDATE SET policy_json=excluded.policy_json", id, string(b)); err != nil {
			return nil, err
		}
	}

	if raw, ok := patch["limits"]; ok {
		b, _ := json.Marshal(raw)
		if _, err = tx.Exec("INSERT INTO function_runtime_policies(function_id,policy_json) VALUES (?,?) ON CONFLICT(function_id) DO UPDATE SET policy_json=excluded.policy_json", id, string(b)); err != nil {
			return nil, err
		}
	}
	result, err := tx.Exec(q, args...)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return nil, errors.New("function deleted during update")
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return dbGetFunction(db, pid, id, "")
}

// dbGetFunction looks up by id (when id != 0) or by name (when name
// != ""). Returns nil, nil on not-found.
func dbGetFunction(db *sql.DB, pid string, id int64, name string) (*Function, error) {
	var (
		row *sql.Row
	)
	switch {
	case id != 0:
		row = db.QueryRow(`SELECT `+fnColumns+` FROM functions WHERE id = ? AND project_id = ?`, id, pid)
	case name != "":
		row = db.QueryRow(`SELECT `+fnColumns+` FROM functions WHERE name = ? AND project_id = ?`, name, pid)
	default:
		return nil, errors.New("id or name required")
	}
	fn, err := scanFunction(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return fn, err
}

func dbListFunctions(db *sql.DB, pid string, f FunctionFilter) ([]*Function, error) {
	where := []string{"project_id = ?"}
	args := []any{pid}
	if f.Cursor != "" {
		where = append(where, "name > ?")
		args = append(args, f.Cursor)
	}
	if f.Runtime != "" {
		where = append(where, "runtime = ?")
		args = append(args, f.Runtime)
	}
	if f.Status != "" {
		where = append(where, "status = ?")
		args = append(args, f.Status)
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := `SELECT ` + fnColumns + ` FROM functions WHERE ` +
		strings.Join(where, " AND ") +
		` ORDER BY name ASC LIMIT ?`
	args = append(args, limit)
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Function{}
	for rows.Next() {
		fn, err := scanFunction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, fn)
	}
	return out, rows.Err()
}

func dbDeleteFunction(db *sql.DB, pid string, id int64, identity ...string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Stages cascade with the function; delete them explicitly as well so a
	// connection without foreign-key enforcement leaves no orphan stage.
	if _, err = tx.Exec(`DELETE FROM function_stages WHERE function_id=? AND project_id=? AND EXISTS (SELECT 1 FROM functions WHERE id=? AND project_id=? AND (?='' OR instance_key=?))`, id, pid, id, pid, firstString(identity), firstString(identity)); err != nil {
		return err
	}
	result, err := tx.Exec(`DELETE FROM functions WHERE id=? AND project_id=? AND (?='' OR instance_key=?)`, id, pid, firstString(identity), firstString(identity))
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("function not found")
	}
	return nil
}

// fnColumns is the SELECT list for scanFunction. Centralised so
// every read of the functions table goes through the same column
// order — see scanJob in jobs for the same pattern.
const fnColumns = `id, project_id, name, runtime, source_kind,
		COALESCE(source,''), repo_id, COALESCE(repo_path,''),
		source_hash, COALESCE(env_json,''),
		timeout_ms, max_memory_mb, status,
		COALESCE(function_url_json,''),
		active_version_id, created_at, updated_at, instance_key, deployment_revision, COALESCE(access_json,''), COALESCE((SELECT policy_json FROM function_runtime_policies WHERE function_id=functions.id),'{}'), COALESCE((SELECT policy_json FROM function_invocation_policies WHERE function_id=functions.id),'null'), worker_isolation, store_responses, capture`

type scanRow interface {
	Scan(dest ...any) error
}

func scanFunction(row scanRow) (*Function, error) {
	fn := &Function{}
	var repoID, activeVer sql.NullInt64
	var envJSON, fnURLJSON, accessJSON, policyJSON, invocationPolicyJSON string
	err := row.Scan(
		&fn.ID, &fn.ProjectID, &fn.Name, &fn.Runtime, &fn.SourceKind,
		&fn.Source, &repoID, &fn.RepoPath,
		&fn.SourceHash, &envJSON,
		&fn.TimeoutMS, &fn.MaxMemoryMB, &fn.Status,
		&fnURLJSON,
		&activeVer, &fn.CreatedAt, &fn.UpdatedAt, &fn.InstanceKey, &fn.DeploymentRevision, &accessJSON, &policyJSON, &invocationPolicyJSON, &fn.WorkerIsolation, &fn.StoreResponses, &fn.Capture)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(policyJSON), &fn.Limits)
	if err := decodeStoredInvocationPolicy(invocationPolicyJSON, &fn.InvocationPolicy); err != nil {
		return nil, err
	}
	if accessJSON != "" {
		if err := json.Unmarshal([]byte(accessJSON), &fn.Access); err != nil {
			return nil, err
		}
	}
	if repoID.Valid {
		v := repoID.Int64
		fn.RepoID = &v
	}
	if activeVer.Valid {
		v := activeVer.Int64
		fn.ActiveVersionID = &v
	}
	if envJSON != "" {
		_ = json.Unmarshal([]byte(envJSON), &fn.Env)
	}
	if fnURLJSON != "" {
		var cfg FunctionURLConfig
		if err := json.Unmarshal([]byte(fnURLJSON), &cfg); err == nil {
			fn.FunctionURL = normalizeFunctionURLConfig(&cfg, nil)
		}
	}
	return fn, nil
}

// ─── Versions ──────────────────────────────────────────────────────

const fnVerColumns = `id, project_id, function_id, version,
		source_kind, COALESCE(source,''), repo_id, COALESCE(repo_path,''),
		source_hash, COALESCE(package_json,''),
		build_status, COALESCE(build_log,''), COALESCE(build_dir,''),
		created_at, artifact_key, deployment_revision, COALESCE(package_lock,''), (SELECT runtime FROM functions WHERE functions.id=function_id)`

func scanVersion(row scanRow) (*FunctionVersion, error) {
	v := &FunctionVersion{}
	var repoID sql.NullInt64
	err := row.Scan(
		&v.ID, &v.ProjectID, &v.FunctionID, &v.Version,
		&v.SourceKind, &v.Source, &repoID, &v.RepoPath,
		&v.SourceHash, &v.PackageJSON,
		&v.BuildStatus, &v.BuildLog, &v.BuildDir,
		&v.CreatedAt, &v.ArtifactKey, &v.DeploymentRevision, &v.PackageLock, &v.Runtime)
	if err != nil {
		return nil, err
	}
	if repoID.Valid {
		r := repoID.Int64
		v.RepoID = &r
	}
	return v, nil
}

// dbCreateVersion inserts a version row, stamping the next monotonic
// version number for the function. Caller resolves the source bytes
// and computes source_hash; build_status starts at "building".
func dbCreateVersion(db *sql.DB, pid string, v *FunctionVersion, owner ...string) (*FunctionVersion, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = tx.QueryRow(`UPDATE functions SET deployment_revision=deployment_revision+1 WHERE id=? AND project_id=? AND (?='' OR instance_key=?) RETURNING instance_key,deployment_revision`, v.FunctionID, pid, v.ArtifactKey, v.ArtifactKey).Scan(&v.ArtifactKey, &v.DeploymentRevision); err != nil {
		return nil, err
	}
	if err = tx.QueryRow(`SELECT COALESCE(MAX(version),0)+1 FROM function_versions WHERE function_id=?`, v.FunctionID).Scan(&v.Version); err != nil {
		return nil, err
	}
	if v.BuildStatus == "" {
		v.BuildStatus = "pending"
	}
	res, err := tx.Exec(`INSERT INTO function_versions(project_id,function_id,version,source_kind,source,repo_id,repo_path,source_hash,package_json,build_status,artifact_key,deployment_revision) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, pid, v.FunctionID, v.Version, v.SourceKind, nullStr(v.Source), nullableInt64Ptr(v.RepoID), nullStr(v.RepoPath), v.SourceHash, nullStr(v.PackageJSON), v.BuildStatus, v.ArtifactKey, v.DeploymentRevision)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	if firstString(owner) != "" {
		if _, err = tx.Exec("INSERT INTO function_active_work(kind,id,owner) VALUES('build',?,?)", id, firstString(owner)); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return dbGetVersion(db, pid, id)
}

func dbGetVersion(db *sql.DB, pid string, id int64) (*FunctionVersion, error) {
	row := db.QueryRow(`SELECT `+fnVerColumns+` FROM function_versions WHERE id = ? AND project_id = ?`, id, pid)
	v, err := scanVersion(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return v, err
}

func dbGetVersionByNumber(db *sql.DB, pid string, fnID int64, version int) (*FunctionVersion, error) {
	row := db.QueryRow(
		`SELECT `+fnVerColumns+` FROM function_versions WHERE function_id = ? AND version = ? AND project_id = ?`,
		fnID, version, pid)
	v, err := scanVersion(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return v, err
}

func dbListVersions(db *sql.DB, pid string, fnID int64, limit int, before ...int64) ([]*FunctionVersion, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := db.Query(
		`SELECT `+fnVerColumns+` FROM function_versions
		 WHERE function_id = ? AND project_id = ? AND (? = 0 OR version < ?) ORDER BY version DESC LIMIT ?`,
		fnID, pid, cursorValue(before), cursorValue(before), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*FunctionVersion{}
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// dbUpdateVersionBuild records the outcome of a build attempt.
func dbUpdateVersionBuild(db *sql.DB, pid string, id int64, status, buildLog, buildDir string, identity ...string) error {
	_, err := db.Exec(
		`UPDATE function_versions SET build_status = ?, build_log = ?, build_dir = ?
		 WHERE id = ? AND project_id = ? AND (?='' OR artifact_key=?)`,
		status, nullStr(buildLog), nullStr(buildDir), id, pid, firstString(identity), firstString(identity))
	return err
}

// dbSetActiveVersion points the function at v and denormalises v's
// source columns onto the functions row so the hot invoke path needs
// no join. Used by both deploy and rollback.
func dbSetActiveVersion(db *sql.DB, pid string, fnID int64, v *FunctionVersion) error {
	result, err := db.Exec(
		`UPDATE functions SET active_version_id = ?, source_kind = ?, source = ?,
			repo_id = ?, repo_path = ?, source_hash = ?, updated_at = ?
		 WHERE id = ? AND project_id = ? AND instance_key = ? AND deployment_revision = ?`,
		v.ID, v.SourceKind, nullStr(v.Source),
		nullableInt64Ptr(v.RepoID), nullStr(v.RepoPath), v.SourceHash,
		time.Now().UTC().Format(time.RFC3339),
		fnID, pid, v.ArtifactKey, v.DeploymentRevision)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("deployment superseded or function deleted")
	}
	return nil
}

// ─── Invocations ───────────────────────────────────────────────────

func dbInsertInvocation(db *sql.DB, pid string, inv *Invocation, owner ...string) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(
		`INSERT INTO function_invocations (
			project_id, function_id, started_at, finished_at, duration_ms,
			status, exit_code, trigger_kind, event_json, response_body, stderr, error, version_id, config_hash, truncated, stage, capture
		 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		pid, inv.FunctionID,
		inv.StartedAt, nullStr(inv.FinishedAt), inv.DurationMS,
		inv.Status, inv.ExitCode, inv.TriggerKind,
		nullStr(inv.EventJSON), nullStr(inv.ResponseBody),
		nullStr(inv.Stderr), nullStr(inv.Error), nullableInt64Ptr(inv.VersionID), inv.ConfigHash, inv.Truncated, nullStr(inv.Stage), nullStr(inv.Capture))
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if len(inv.Identity) > 0 {
		if _, err = tx.Exec("INSERT INTO function_invocation_identities(invocation_id,identity_json) VALUES (?,?)", id, string(inv.Identity)); err != nil {
			return 0, err
		}
	}

	if firstString(owner) != "" {
		if _, err = tx.Exec("INSERT INTO function_active_work(kind,id,owner) VALUES('invocation',?,?)", id, firstString(owner)); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func scanInvocation(row scanRow, inv *Invocation) error {
	err := row.Scan(&inv.ID, &inv.FunctionID, &inv.FunctionName, &inv.StartedAt, &inv.FinishedAt,
		&inv.DurationMS, &inv.Status, &inv.ExitCode,
		&inv.TriggerKind, &inv.EventJSON, &inv.ResponseBody,
		&inv.Stderr, &inv.Error, &inv.VersionID, &inv.ConfigHash, &inv.Truncated,
		&inv.BuildMS, &inv.QueueMS, &inv.ColdStartMS, &inv.ExecutionMS,
		&inv.Resources, &inv.Identity, &inv.DetailsExpired, &inv.Stage,
		&inv.ResponseBytes, &inv.ResponseOmitted, &inv.Capture)
	if err != nil {
		return err
	}
	inv.PayloadNote = capturePayloadNote(inv.Capture)
	return nil
}

func dbListInvocations(db *sql.DB, pid string, fnID int64, limit int, before ...int64) ([]*Invocation, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := db.Query(
		`SELECT i.id, i.function_id, f.name, i.started_at, COALESCE(i.finished_at,''),
			COALESCE(i.duration_ms,0), i.status, COALESCE(i.exit_code,0),
			i.trigger_kind, COALESCE(i.event_json,''), COALESCE(i.response_body,''),
			COALESCE(i.stderr,''), COALESCE(i.error,''), i.version_id, COALESCE(i.config_hash,''), i.truncated,i.build_ms,i.queue_ms,i.cold_start_ms,i.execution_ms,COALESCE((SELECT resources_json FROM function_invocation_resources WHERE invocation_id=i.id),'null'),COALESCE((SELECT identity_json FROM function_invocation_identities WHERE invocation_id=i.id),'null'),i.details_expired,COALESCE(i.stage,''),i.response_bytes,COALESCE(i.response_omitted,''),COALESCE(i.capture,'')
		 FROM function_invocations i JOIN functions f ON f.id=i.function_id AND f.project_id=i.project_id
		 WHERE i.project_id = ? AND i.function_id = ? AND (?=0 OR i.id<?)
		 ORDER BY i.id DESC LIMIT ?`,
		pid, fnID, cursorValue(before), cursorValue(before), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Invocation{}
	for rows.Next() {
		inv := &Invocation{}
		if err := scanInvocation(rows, inv); err == nil {
			out = append(out, inv)
		} else {
			return nil, err
		}
	}
	return out, rows.Err()
}

func dbGetInvocation(db *sql.DB, pid string, id int64) (*Invocation, error) {
	row := db.QueryRow(
		`SELECT i.id, i.function_id, f.name, i.started_at, COALESCE(i.finished_at,''),
			COALESCE(i.duration_ms,0), i.status, COALESCE(i.exit_code,0),
			i.trigger_kind, COALESCE(i.event_json,''), COALESCE(i.response_body,''),
			COALESCE(i.stderr,''), COALESCE(i.error,''), i.version_id, COALESCE(i.config_hash,''), i.truncated,i.build_ms,i.queue_ms,i.cold_start_ms,i.execution_ms,COALESCE((SELECT resources_json FROM function_invocation_resources WHERE invocation_id=i.id),'null'),COALESCE((SELECT identity_json FROM function_invocation_identities WHERE invocation_id=i.id),'null'),i.details_expired,COALESCE(i.stage,''),i.response_bytes,COALESCE(i.response_omitted,''),COALESCE(i.capture,'')
		 FROM function_invocations i JOIN functions f ON f.id=i.function_id AND f.project_id=i.project_id
		 WHERE i.project_id = ? AND i.id = ?`,
		pid, id)
	inv := &Invocation{}
	err := scanInvocation(row, inv)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if p := currentPool(); p != nil {
		p.mu.Lock()
		t := p.liveCalls[id]
		p.mu.Unlock()
		if t != nil && t.ProjectID == pid {
			b, _ := json.Marshal(t.snapshot())
			inv.Resources = b
		}
	}
	return inv, nil
}

func dbRecentInvocations(db *sql.DB, pid string, limit int) ([]*Invocation, error) {
	return dbRecentInvocationsQuery(db, pid, InvocationQuery{Limit: limit})
}

func dbRecentInvocationsQuery(db *sql.DB, pid string, query InvocationQuery) ([]*Invocation, error) {
	return dbRecentInvocationsContext(context.Background(), db, pid, query)
}

// invocationHistoryPageQuery selects IDs only. Keep payload/telemetry lookup
// outside this query so it cannot be evaluated for discarded history rows.
func invocationHistoryPageQuery(pid string, query InvocationQuery) (string, []any, error) {
	if query.Limit <= 0 || query.Limit > 200 {
		query.Limit = 50
	}
	where := []string{"i.project_id = ?"}
	args := []any{pid}
	if query.FunctionID > 0 {
		where = append(where, "i.function_id = ?")
		args = append(args, query.FunctionID)
	}
	if query.Status != "" {
		switch query.Status {
		case "errors":
			where = append(where, "i.status IN ('error','timeout','upstream_timeout')")
		case "ok", "running", "error", "timeout", "canceled", "upstream_timeout":
			where = append(where, "i.status = ?")
			args = append(args, query.Status)
		default:
			return "", nil, fmt.Errorf("invalid invocation status %q", query.Status)
		}
	}
	if query.Cursor > 0 {
		where = append(where, "i.id < ?")
		args = append(args, query.Cursor)
	}
	args = append(args, query.Limit)
	return `SELECT i.id
		FROM function_invocations i JOIN functions f ON f.id=i.function_id AND f.project_id=i.project_id
		WHERE ` + strings.Join(where, " AND ") + ` ORDER BY i.id DESC LIMIT ?`, args, nil
}

func invocationHistoryDetailsQuery(pid string, ids []int64) (string, []any) {
	args := []any{pid}
	for _, id := range ids {
		args = append(args, id)
	}
	return `SELECT i.id, i.function_id, f.name, i.started_at, COALESCE(i.finished_at,''),
			COALESCE(i.duration_ms,0), i.status, COALESCE(i.exit_code,0),
			i.trigger_kind, '', '', '', COALESCE(i.error,''), i.version_id, COALESCE(i.config_hash,''), i.truncated,
			i.build_ms,i.queue_ms,i.cold_start_ms,i.execution_ms,
			COALESCE((SELECT resources_json FROM function_invocation_resources WHERE invocation_id=i.id),'null'),
			COALESCE((SELECT identity_json FROM function_invocation_identities WHERE invocation_id=i.id),'null'),i.details_expired,COALESCE(i.stage,''),i.response_bytes,COALESCE(i.response_omitted,''),COALESCE(i.capture,'')
		 FROM function_invocations i JOIN functions f ON f.id=i.function_id AND f.project_id=i.project_id
		 WHERE i.project_id = ? AND i.id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + `)`, args
}

func dbRecentInvocationsContext(parent context.Context, db *sql.DB, pid string, query InvocationQuery) ([]*Invocation, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	pageSQL, args, err := invocationHistoryPageQuery(pid, query)
	if err != nil {
		return nil, err
	}
	// A single read snapshot prevents retention/deletion or status changes
	// between ID selection and detail lookup from changing the selected page.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, pageSQL, args...)
	if err != nil {
		return nil, err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	out := make([]*Invocation, 0, len(ids))
	if len(ids) > 0 {
		detailsSQL, args := invocationHistoryDetailsQuery(pid, ids)
		rows, err := tx.QueryContext(ctx, detailsSQL, args...)
		if err != nil {
			return nil, err
		}
		byID := make(map[int64]*Invocation, len(ids))
		for rows.Next() {
			inv := &Invocation{}
			if err := scanInvocation(rows, inv); err != nil {
				rows.Close()
				return nil, err
			}
			byID[inv.ID] = inv
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		// Preserve the indexed ID order without sorting telemetry-bearing rows.
		for _, id := range ids {
			out = append(out, byID[id])
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// ─── Encoders ──────────────────────────────────────────────────────

func encodeEnv(env map[string]string) (sql.NullString, error) {
	if len(env) == 0 {
		return sql.NullString{}, nil
	}
	b, err := json.Marshal(env)
	if err != nil {
		return sql.NullString{}, err
	}
	return sql.NullString{String: string(b), Valid: true}, nil
}

func encodeFunctionURL(cfg *FunctionURLConfig) (sql.NullString, error) {
	if cfg == nil || (!cfg.Enabled && cfg.Token == "" && len(cfg.AllowedMethods) == 0 && !cfg.CORS) {
		return sql.NullString{}, nil
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return sql.NullString{}, err
	}
	return sql.NullString{String: string(b), Valid: true}, nil
}

func normalizeFunctionURLConfig(cfg *FunctionURLConfig, fallback *FunctionURLConfig) *FunctionURLConfig {
	if cfg == nil {
		return fallback
	}
	out := *cfg
	out.AllowedMethods = normalizeFunctionURLMethods(out.AllowedMethods)
	if out.Enabled && out.Token == "" {
		out.Token = generateFunctionURLToken()
	}
	return &out
}

func normalizeFunctionURLPatch(cur *FunctionURLConfig, raw any) (*FunctionURLConfig, error) {
	if raw == nil {
		return nil, nil
	}
	patch, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("function_url must be an object")
	}
	next := &FunctionURLConfig{}
	if cur != nil {
		*next = *cur
		next.AllowedMethods = append([]string(nil), cur.AllowedMethods...)
	}
	if v, has := patch["enabled"]; has {
		b, ok := v.(bool)
		if !ok {
			return nil, errors.New("function_url.enabled must be boolean")
		}
		next.Enabled = b
	}
	if v, has := patch["token"]; has {
		s, ok := v.(string)
		if !ok {
			return nil, errors.New("function_url.token must be string")
		}
		next.Token = strings.TrimSpace(s)
		if next.Token != "" && (len(next.Token) < 32 || len(next.Token) > 128 || strings.ContainsAny(next.Token, " /\\?#%&=+\r\n\t")) {
			return nil, errors.New("function_url.token must contain 32–128 URL-safe characters; omit to generate")
		}
		for _, r := range next.Token {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return nil, errors.New("function_url.token must be URL-safe")
			}
		}
	}
	if v, has := patch["stage"]; has {
		s, ok := v.(string)
		if v != nil && !ok {
			return nil, errors.New("function_url.stage must be a string")
		}
		s = strings.TrimSpace(s)
		if s != "" {
			if err := validateStageName(s); err != nil {
				return nil, fmt.Errorf("function_url.stage: %w", err)
			}
		}
		next.Stage = s
	}
	if v, has := patch["rotate_token"]; has {
		b, ok := v.(bool)
		if !ok {
			return nil, errors.New("function_url.rotate_token must be boolean")
		}
		if b {
			next.Token = generateFunctionURLToken()
		}
	}
	if v, has := patch["allowed_methods"]; has {
		arr, ok := v.([]any)
		if !ok {
			return nil, errors.New("function_url.allowed_methods must be an array")
		}
		if len(arr) == 0 {
			return nil, errors.New("allowed_methods must not be empty")
		}
		methods := make([]string, 0, len(arr))
		for _, item := range arr {
			s, ok := item.(string)
			if !ok {
				return nil, errors.New("function_url.allowed_methods values must be strings")
			}
			if !validFunctionURLMethods[strings.ToUpper(strings.TrimSpace(s))] {
				return nil, errors.New("invalid allowed HTTP method")
			}
			methods = append(methods, s)
		}
		next.AllowedMethods = methods
	}
	if v, has := patch["cors"]; has {
		b, ok := v.(bool)
		if !ok {
			return nil, errors.New("function_url.cors must be boolean")
		}
		next.CORS = b
	}
	return normalizeFunctionURLConfig(next, cur), nil
}

func normalizeFunctionURLMethods(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range in {
		m = strings.ToUpper(strings.TrimSpace(m))
		if m == "" || !validFunctionURLMethods[m] || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	if len(out) == 0 {
		return []string{"POST"}
	}
	return out
}

func generateFunctionURLToken() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic("secure token generation failed: " + err.Error())
	}
	return strings.TrimRight(base64.RawURLEncoding.EncodeToString(b), "=")
}

func cursorValue(v []int64) int64 {
	if len(v) > 0 {
		return v[0]
	}
	return 0
}

func firstString(v []string) string {
	if len(v) > 0 {
		return v[0]
	}
	return ""
}

func accessJSON(a *FunctionAccess) string { b, _ := json.Marshal(a); return string(b) }

// dbFindVersionByDigest returns the newest ready version of fn whose
// content digest (resolved source hash, package.json and source reference)
// matches, or nil.
func dbFindVersionByDigest(db *sql.DB, fn *Function, sourceKind, sourceHash, packageJSON string, repoID *int64, repoPath string) (*FunctionVersion, error) {
	var rid int64
	if repoID != nil {
		rid = *repoID
	}
	row := db.QueryRow(`SELECT `+fnVerColumns+` FROM function_versions
		WHERE function_id=? AND project_id=? AND artifact_key=? AND build_status='ready'
		AND source_kind=? AND source_hash=? AND COALESCE(package_json,'')=? AND COALESCE(repo_id,0)=? AND COALESCE(repo_path,'')=?
		ORDER BY version DESC LIMIT 1`, fn.ID, fn.ProjectID, fn.InstanceKey, sourceKind, sourceHash, packageJSON, rid, repoPath)
	v, err := scanVersion(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return v, err
}

// invocationFinish is the end-of-call update of one invocation record.
type invocationFinish struct {
	ID                               int64
	ProjectID, StartedAt, FinishedAt string
	DurationMS                       int64
	Status                           string
	ExitCode                         int
	Response                         string
	ResponseBytes                    int64
	ResponseOmitted                  string
	Stderr, Error                    string
	Truncated                        bool
	BuildMS, QueueMS, ColdStartMS    int64
	ExecutionMS                      int64
	ExpireDetails                    bool
}

// finishInvocationRecord writes the outcome of an invocation. With
// ExpireDetails the record keeps its summary only, exactly as the retention
// sweep would leave it, so no detail is ever written for it.
func finishInvocationRecord(db *sql.DB, f invocationFinish) error {
	if !f.ExpireDetails {
		_, err := db.Exec(`UPDATE function_invocations SET finished_at=?,duration_ms=?,status=?,exit_code=?,response_body=?,response_bytes=?,response_omitted=?,stderr=?,error=?,truncated=?,build_ms=?,queue_ms=?,cold_start_ms=?,execution_ms=? WHERE id=? AND project_id=? AND started_at=?`,
			f.FinishedAt, f.DurationMS, f.Status, f.ExitCode, nullStr(f.Response), f.ResponseBytes, nullStr(f.ResponseOmitted), f.Stderr, f.Error, f.Truncated, f.BuildMS, f.QueueMS, f.ColdStartMS, f.ExecutionMS, f.ID, f.ProjectID, f.StartedAt)
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE function_invocations SET finished_at=?,duration_ms=?,status=?,exit_code=?,event_json=NULL,response_body=NULL,response_bytes=?,response_omitted=?,stderr=NULL,error=NULL,truncated=0,details_expired=1,build_ms=?,queue_ms=?,cold_start_ms=?,execution_ms=? WHERE id=? AND project_id=? AND started_at=?`,
		f.FinishedAt, f.DurationMS, f.Status, f.ExitCode, f.ResponseBytes, nullStr(f.ResponseOmitted), f.BuildMS, f.QueueMS, f.ColdStartMS, f.ExecutionMS, f.ID, f.ProjectID, f.StartedAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		for _, table := range []string{"function_invocation_resources", "function_invocation_identities"} {
			if _, err = tx.Exec(`DELETE FROM `+table+` WHERE invocation_id=?`, f.ID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
