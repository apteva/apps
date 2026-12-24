package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const workspaceColumns = `id, project_id, name, purpose, profile, image, workload_id,
	lifecycle_status, activity_status, runtime_status, health_status, host_label,
	network_policy, cpu, memory_mb, consumer_app, consumer_install_id,
	owner_agent_id, owner_thread_id, owner_label, resource_kind, resource_id,
	repo_label, branch_label, origin_label, origin_href, dirty_state, unpushed_state,
	source_digest, source_path_count, source_synced_at, last_error, created_at,
	updated_at, last_activity_at, expires_at, delete_at, destroyed_at,
	kind, network_mode, cache_volume_id, cache_key, results_exported_at, instance_id, driver, sandbox`

func insertWorkspace(db *sql.DB, w *Workspace, idempotencyKey string) error {
	_, err := db.Exec(`INSERT INTO workspaces (
		id, project_id, name, purpose, profile, image, workload_id,
		lifecycle_status, activity_status, runtime_status, health_status, host_label,
		network_policy, cpu, memory_mb, consumer_app, consumer_install_id,
		owner_agent_id, owner_thread_id, owner_label, resource_kind, resource_id,
		repo_label, branch_label, origin_label, origin_href, dirty_state, unpushed_state,
		source_digest, source_manifest_json, source_path_count, source_synced_at,
		last_error, idempotency_key, created_at, updated_at, last_activity_at,
		expires_at, delete_at, destroyed_at,
		kind, network_mode, cache_volume_id, cache_key, results_exported_at, instance_id, driver, sandbox
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		w.ID, w.ProjectID, w.Name, w.Purpose, w.Profile, w.Image, w.WorkloadID,
		w.LifecycleStatus, w.ActivityStatus, w.RuntimeStatus, w.HealthStatus, w.HostLabel,
		w.NetworkPolicy, w.CPU, w.MemoryMB, w.ConsumerApp, w.ConsumerInstallID,
		w.OwnerAgentID, w.OwnerThreadID, w.OwnerLabel, w.ResourceKind, w.ResourceID,
		w.RepoLabel, w.BranchLabel, w.OriginLabel, w.OriginHref, w.DirtyState, w.UnpushedState,
		w.SourceDigest, mustJSON(w.SourceManifest), len(w.SourceManifest), w.SourceSyncedAt,
		w.LastError, idempotencyKey, w.CreatedAt, w.UpdatedAt, w.LastActivityAt,
		w.ExpiresAt, w.DeleteAt, w.DestroyedAt,
		firstNonEmpty(w.Kind, kindDev), w.NetworkMode, w.CacheVolumeID, w.CacheKey, w.ResultsExportedAt, w.InstanceID, firstNonEmpty(w.Driver, driverContainers), w.Sandbox)
	return err
}

func scanWorkspace(scanner interface{ Scan(...any) error }) (*Workspace, error) {
	var w Workspace
	err := scanner.Scan(
		&w.ID, &w.ProjectID, &w.Name, &w.Purpose, &w.Profile, &w.Image, &w.WorkloadID,
		&w.LifecycleStatus, &w.ActivityStatus, &w.RuntimeStatus, &w.HealthStatus, &w.HostLabel,
		&w.NetworkPolicy, &w.CPU, &w.MemoryMB, &w.ConsumerApp, &w.ConsumerInstallID,
		&w.OwnerAgentID, &w.OwnerThreadID, &w.OwnerLabel, &w.ResourceKind, &w.ResourceID,
		&w.RepoLabel, &w.BranchLabel, &w.OriginLabel, &w.OriginHref, &w.DirtyState, &w.UnpushedState,
		&w.SourceDigest, &w.SourcePathCount, &w.SourceSyncedAt,
		&w.LastError, &w.CreatedAt, &w.UpdatedAt, &w.LastActivityAt, &w.ExpiresAt, &w.DeleteAt, &w.DestroyedAt,
		&w.Kind, &w.NetworkMode, &w.CacheVolumeID, &w.CacheKey, &w.ResultsExportedAt, &w.InstanceID, &w.Driver, &w.Sandbox,
	)
	if err != nil {
		return nil, err
	}
	w.deriveStatus()
	return &w, nil
}

func getWorkspace(db *sql.DB, projectID, id string) (*Workspace, error) {
	w, err := scanWorkspace(db.QueryRow(`SELECT `+workspaceColumns+` FROM workspaces WHERE project_id=? AND id=?`, projectID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

// getSourceManifest loads the managed source paths of one workspace. They can
// number 20,000, so rows and responses carry only their count.
func getSourceManifest(db *sql.DB, id string) ([]string, error) {
	var raw string
	if err := db.QueryRow(`SELECT source_manifest_json FROM workspaces WHERE id=?`, id).Scan(&raw); err != nil {
		return nil, err
	}
	var paths []string
	if err := json.Unmarshal([]byte(raw), &paths); err != nil {
		return nil, fmt.Errorf("read source paths: %w", err)
	}
	return paths, nil
}

func getWorkspaceByIdempotency(db *sql.DB, projectID, key string) (*Workspace, error) {
	w, err := scanWorkspace(db.QueryRow(`SELECT `+workspaceColumns+` FROM workspaces WHERE project_id=? AND idempotency_key=?`, projectID, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

func listWorkspaces(db *sql.DB, projectID, status string, includeDestroyed bool, limit int) ([]*Workspace, error) {
	return listWorkspacesFiltered(db, projectID, workspaceFilter{Status: status, IncludeDestroyed: includeDestroyed, Limit: limit})
}

// workspaceFilter narrows the operator list. Kind is dev|test, Host is
// local|remote; empty values do not filter.
type workspaceFilter struct {
	Status           string
	IncludeDestroyed bool
	Limit            int
	Kind             string
	Host             string
	OwnerAgentID     int64
	OwnerThreadID    string
	// Actor limits the rows to those canAccess allows, before Limit applies.
	Actor *Actor
}

func listWorkspacesFiltered(db *sql.DB, projectID string, f workspaceFilter) ([]*Workspace, error) {
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `SELECT ` + workspaceColumns + ` FROM workspaces WHERE project_id=?`
	args := []any{projectID}
	status := strings.TrimSpace(strings.ToLower(f.Status))
	if status == "busy" {
		query += ` AND lifecycle_status='running' AND activity_status='executing'`
	} else if status != "" {
		query += ` AND lifecycle_status=?`
		args = append(args, status)
	} else if !f.IncludeDestroyed {
		query += ` AND lifecycle_status!='destroyed'`
	}
	switch strings.TrimSpace(f.Kind) {
	case "":
	case kindDev, kindTest:
		query += ` AND kind=?`
		args = append(args, f.Kind)
	default:
		return nil, errors.New("kind must be dev or test")
	}
	switch strings.TrimSpace(f.Host) {
	case "":
	case "local":
		query += ` AND instance_id=0 AND driver='containers'`
	case "remote":
		query += ` AND instance_id>0`
	case "machine":
		query += ` AND driver='local'`
	default:
		return nil, errors.New("host must be local, remote or machine")
	}
	if f.OwnerAgentID > 0 {
		query += ` AND owner_agent_id=?`
		args = append(args, f.OwnerAgentID)
	}
	if f.OwnerThreadID != "" {
		query += ` AND owner_thread_id=?`
		args = append(args, f.OwnerThreadID)
	}
	if f.Actor != nil {
		clause, clauseArgs := accessClause(*f.Actor)
		query += ` AND ` + clause
		args = append(args, clauseArgs...)
	}
	query += ` ORDER BY updated_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Workspace, 0)
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// accessClause is canAccess as SQL, for lists with a limit.
func accessClause(actor Actor) (string, []any) {
	switch {
	case actor.Kind == "user" || actor.Kind == "system":
		return `1=1`, nil
	case actor.InstallID > 0:
		return `consumer_install_id=?`, []any{actor.InstallID}
	case actor.AgentID > 0:
		return `kind!='test' AND (owner_agent_id=0 OR (owner_agent_id=? AND (owner_thread_id='' OR owner_thread_id=?)))`,
			[]any{actor.AgentID, actor.ThreadID}
	}
	return `1=0`, nil
}

func listReconcileWorkspaces(db *sql.DB) ([]*Workspace, error) {
	rows, err := db.Query(`SELECT ` + workspaceColumns + ` FROM workspaces
		WHERE lifecycle_status IN ('provisioning','running','suspended','failed','expired','destroying')
		ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Workspace, 0)
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func updateWorkspace(db *sql.DB, id string, fields map[string]any) error {
	_, err := updateWorkspaceIf(db, id, fields, "")
	return err
}

// notGone is the condition for lifecycle writes: a destroy that started or
// finished in the meantime is never undone by a slower operation.
const notGone = `lifecycle_status NOT IN ('destroying','destroyed')`

// updateWorkspaceIf updates the row only while cond holds, in one statement,
// and reports whether it did.
func updateWorkspaceIf(db *sql.DB, id string, fields map[string]any, cond string, condArgs ...any) (bool, error) {
	allowed := []string{
		"name", "purpose", "workload_id", "lifecycle_status", "activity_status",
		"runtime_status", "health_status", "repo_label", "branch_label", "origin_label",
		"origin_href", "dirty_state", "unpushed_state", "last_error", "updated_at",
		"last_activity_at", "expires_at", "delete_at", "destroyed_at", "source_digest",
		"source_manifest_json", "source_path_count", "source_synced_at", "network_mode", "results_exported_at", "instance_id", "host_label", "sandbox",
	}
	sets := make([]string, 0, len(fields))
	args := make([]any, 0, len(fields)+1)
	for _, key := range allowed {
		if value, ok := fields[key]; ok {
			sets = append(sets, key+"=?")
			args = append(args, value)
		}
	}
	if len(sets) == 0 {
		return false, nil
	}
	args = append(args, id)
	query := `UPDATE workspaces SET ` + strings.Join(sets, ", ") + ` WHERE id=?`
	if cond != "" {
		query += ` AND ` + cond
		args = append(args, condArgs...)
	}
	return execChanged(db, query, args...)
}

func execChanged(db *sql.DB, query string, args ...any) (bool, error) {
	result, err := db.Exec(query, args...)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func mustJSON(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func insertCommand(db *sql.DB, c *Command, idempotencyKey string) error {
	argv, _ := json.Marshal(c.Argv)
	_, err := db.Exec(`INSERT INTO workspace_commands (
		id, workspace_id, project_id, execution_id, display_command, argv_json,
		working_directory, timeout_s, actor_kind, actor_id, actor_label, status,
		error_code, error, output_bytes, output_truncated, idempotency_key,
		created_at, started_at, finished_at, updated_at, run_user, network, image
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.WorkspaceID, c.ProjectID, c.ExecutionID, c.DisplayCommand, string(argv),
		c.WorkingDirectory, c.TimeoutSeconds, c.ActorKind, c.ActorID, c.ActorLabel, c.Status,
		c.ErrorCode, c.Error, c.OutputBytes, boolInt(c.OutputTruncated), idempotencyKey,
		c.CreatedAt, c.StartedAt, c.FinishedAt, c.UpdatedAt, c.User, c.Network, c.Image)
	return err
}

const commandColumns = `id, workspace_id, project_id, execution_id, display_command,
	argv_json, working_directory, timeout_s, actor_kind, actor_id, actor_label,
	status, exit_code, error_code, error, output_bytes, output_truncated,
	created_at, started_at, finished_at, updated_at, run_user, network, image`

func scanCommand(scanner interface{ Scan(...any) error }) (*Command, error) {
	var c Command
	var argv string
	var exit sql.NullInt64
	var truncated int
	err := scanner.Scan(
		&c.ID, &c.WorkspaceID, &c.ProjectID, &c.ExecutionID, &c.DisplayCommand,
		&argv, &c.WorkingDirectory, &c.TimeoutSeconds, &c.ActorKind, &c.ActorID, &c.ActorLabel,
		&c.Status, &exit, &c.ErrorCode, &c.Error, &c.OutputBytes, &truncated,
		&c.CreatedAt, &c.StartedAt, &c.FinishedAt, &c.UpdatedAt, &c.User, &c.Network, &c.Image,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(argv), &c.Argv)
	if exit.Valid {
		code := int(exit.Int64)
		c.ExitCode = &code
	}
	c.OutputTruncated = truncated != 0
	return &c, nil
}

func getCommand(db *sql.DB, projectID, workspaceID, id string) (*Command, error) {
	c, err := scanCommand(db.QueryRow(`SELECT `+commandColumns+` FROM workspace_commands WHERE project_id=? AND workspace_id=? AND id=?`, projectID, workspaceID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func getCommandByIdempotency(db *sql.DB, projectID, key string) (*Command, error) {
	c, err := scanCommand(db.QueryRow(`SELECT `+commandColumns+` FROM workspace_commands WHERE project_id=? AND idempotency_key=?`, projectID, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func listCommands(db *sql.DB, projectID, workspaceID string, limit int) ([]*Command, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := db.Query(`SELECT `+commandColumns+` FROM workspace_commands
		WHERE project_id=? AND workspace_id=? ORDER BY created_at DESC LIMIT ?`, projectID, workspaceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Command, 0)
	for rows.Next() {
		c, err := scanCommand(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func listActiveCommands(db *sql.DB, workspaceID string) ([]*Command, error) {
	rows, err := db.Query(`SELECT `+commandColumns+` FROM workspace_commands
		WHERE workspace_id=? AND status IN ('queued','running','cancelling') ORDER BY created_at`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Command, 0)
	for rows.Next() {
		c, err := scanCommand(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// listProjectActiveCommands returns each workspace's oldest active command, so
// a list needs one query instead of one per workspace.
func listProjectActiveCommands(db *sql.DB, projectID string) (map[string]*Command, error) {
	rows, err := db.Query(`SELECT `+commandColumns+` FROM workspace_commands
		WHERE status IN ('queued','running','cancelling') AND project_id=? ORDER BY created_at`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*Command{}
	for rows.Next() {
		c, err := scanCommand(rows)
		if err != nil {
			return nil, err
		}
		if out[c.WorkspaceID] == nil {
			out[c.WorkspaceID] = c
		}
	}
	return out, rows.Err()
}

// workspacesInUse names the workspaces with an active command or preview.
func workspacesInUse(db *sql.DB) (map[string]bool, error) {
	rows, err := db.Query(`SELECT workspace_id FROM workspace_commands WHERE status IN ('queued','running','cancelling')
		UNION SELECT workspace_id FROM workspace_previews WHERE status IN ('starting','live')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// updateCommand changes a command that has not finished and reports whether it
// did. A finished command never changes, so exactly one caller sees it finish.
func updateCommand(db *sql.DB, id string, fields map[string]any) (bool, error) {
	allowed := []string{
		"execution_id", "status", "exit_code", "error_code", "error", "output_bytes",
		"output_truncated", "started_at", "finished_at", "updated_at",
	}
	sets := make([]string, 0, len(fields))
	args := make([]any, 0, len(fields)+1)
	for _, key := range allowed {
		if value, ok := fields[key]; ok {
			sets = append(sets, key+"=?")
			args = append(args, value)
		}
	}
	if len(sets) == 0 {
		return false, nil
	}
	args = append(args, id)
	return execChanged(db, `UPDATE workspace_commands SET `+strings.Join(sets, ", ")+`
		WHERE id=? AND status NOT IN ('succeeded','failed','cancelled','timed_out')`, args...)
}

func recordActivity(db *sql.DB, workspaceID, projectID, eventType string, actor Actor, summary string, data any) error {
	raw := "{}"
	if data != nil {
		encoded, err := json.Marshal(data)
		if err != nil {
			return err
		}
		raw = string(encoded)
	}
	_, err := db.Exec(`INSERT INTO workspace_activity (
		workspace_id, project_id, event_type, actor_kind, actor_id, actor_label,
		summary, data_json, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, workspaceID, projectID, eventType,
		actor.Kind, actor.ID, actor.Label, summary, raw, nowUTC())
	return err
}

func listActivity(db *sql.DB, projectID, workspaceID string, limit int) ([]*Activity, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := db.Query(`SELECT id, workspace_id, project_id, event_type,
		actor_kind, actor_id, actor_label, summary, data_json, created_at
		FROM workspace_activity WHERE project_id=? AND workspace_id=? ORDER BY id DESC LIMIT ?`,
		projectID, workspaceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Activity, 0)
	for rows.Next() {
		var a Activity
		var raw string
		if err := rows.Scan(&a.ID, &a.WorkspaceID, &a.ProjectID, &a.EventType,
			&a.ActorKind, &a.ActorID, &a.ActorLabel, &a.Summary, &raw, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.Data = json.RawMessage(raw)
		out = append(out, &a)
	}
	return out, rows.Err()
}

func requireWorkspace(db *sql.DB, projectID, id string) (*Workspace, error) {
	w, err := getWorkspace(db, projectID, id)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, errors.New("workspace not found")
	}
	return w, nil
}

func requireCommand(db *sql.DB, projectID, workspaceID, id string) (*Command, error) {
	c, err := getCommand(db, projectID, workspaceID, id)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("command not found")
	}
	return c, nil
}

func ensureNoActiveCommand(db *sql.DB, workspaceID string) error {
	active, err := listActiveCommands(db, workspaceID)
	if err != nil {
		return err
	}
	if len(active) > 0 {
		return fmt.Errorf("workspace already has active command %s", active[0].ID)
	}
	return nil
}

func commandTerminal(status string) bool {
	switch status {
	case "succeeded", "failed", "cancelled", "timed_out":
		return true
	default:
		return false
	}
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// pruneHistory removes the commands, activity and preview rows of workspaces
// destroyed before the cut-off. The workspace rows stay.
func pruneHistory(db *sql.DB, before time.Time) error {
	for _, table := range []string{"workspace_commands", "workspace_activity", "workspace_previews"} {
		if _, err := db.Exec(`DELETE FROM `+table+` WHERE workspace_id IN (
			SELECT id FROM workspaces WHERE lifecycle_status='destroyed' AND destroyed_at!='' AND destroyed_at<?)`, before.UTC().Format(time.RFC3339)); err != nil {
			return fmt.Errorf("prune %s: %w", table, err)
		}
	}
	return nil
}
