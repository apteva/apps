package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
)

type ComputerContext struct {
	Target            *api.SessionTarget `json:"target,omitempty"`
	ProjectID         string             `json:"project_id,omitempty"`
	ID                string             `json:"id"`
	Name              string             `json:"name"`
	Backend           string             `json:"backend"`
	ProviderContextID string             `json:"provider_context_id,omitempty"`
	PersistDefault    bool               `json:"persist_default"`
	AutoCreated       bool               `json:"auto_created"`
	MetadataJSON      string             `json:"metadata_json,omitempty"`
	CreatedAt         string             `json:"created_at"`
	UpdatedAt         string             `json:"updated_at"`
	LastUsedAt        string             `json:"last_used_at,omitempty"`
}

type contextCreateInput struct {
	Target            *api.SessionTarget
	ProjectID         string
	ID                string
	Name              string
	Backend           string
	ProviderContextID string
	PersistDefault    bool
	AutoCreated       bool
	MetadataJSON      string
}

var errContextNotFound = errors.New("computer context not found")

const contextCols = `id, name, backend, provider_context_id, persist_default,
	auto_created, metadata_json, created_at, updated_at, COALESCE(last_used_at, ''), target_json, project_id`

func scanComputerContext(s rowScanner) (*ComputerContext, error) {
	var c ComputerContext
	var persist, auto int
	var targetJSON string
	if err := s.Scan(&c.ID, &c.Name, &c.Backend, &c.ProviderContextID, &persist,
		&auto, &c.MetadataJSON, &c.CreatedAt, &c.UpdatedAt, &c.LastUsedAt, &targetJSON, &c.ProjectID); err != nil {
		return nil, err
	}
	if targetJSON != "" {
		if err := json.Unmarshal([]byte(targetJSON), &c.Target); err != nil {
			return nil, err
		}
	}
	c.PersistDefault = persist != 0
	c.AutoCreated = auto != 0
	return &c, nil
}

type rowScanner interface{ Scan(...any) error }

func dbCreateContext(db *sql.DB, in contextCreateInput) (*ComputerContext, error) {
	if in.ID == "" {
		in.ID = newContextID()
	}
	in.Backend = normalizeBackend(in.Backend)
	in.Name = strings.TrimSpace(in.Name)
	if in.MetadataJSON == "" {
		in.MetadataJSON = "{}"
	}
	now := nowUTC()
	_, err := db.Exec(`
		INSERT INTO computer_contexts (
			id, name, backend, provider_context_id, persist_default,
			auto_created, metadata_json, created_at, updated_at, target_json, project_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.ID, in.Name, in.Backend, in.ProviderContextID, boolInt(in.PersistDefault),
		boolInt(in.AutoCreated), in.MetadataJSON, now, now, encodeJSON(in.Target), in.ProjectID,
	)
	if err != nil {
		return nil, contextWriteError(err, in.Backend, in.Name)
	}
	return dbGetContext(db, in.ID)
}

func dbGetContext(db *sql.DB, id string) (*ComputerContext, error) {
	row := db.QueryRow(`SELECT `+contextCols+` FROM computer_contexts WHERE id = ?`, id)
	c, err := scanComputerContext(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errContextNotFound
	}
	return c, err
}

// Name lookups and lists are scoped to one project in SQL: names are unique
// per project, so an install-wide lookup could return another project's row.
func dbGetContextByName(db *sql.DB, projectID, backend, name string) (*ComputerContext, error) {
	row := db.QueryRow(`SELECT `+contextCols+` FROM computer_contexts WHERE project_id = ? AND backend = ? AND name = ?`,
		projectID, normalizeBackend(backend), strings.TrimSpace(name))
	c, err := scanComputerContext(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errContextNotFound
	}
	return c, err
}

func dbGetContextsByName(db *sql.DB, projectID, name string) ([]*ComputerContext, error) {
	rows, err := db.Query(`SELECT `+contextCols+` FROM computer_contexts WHERE project_id = ? AND name = ? ORDER BY updated_at DESC`,
		projectID, strings.TrimSpace(name))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ComputerContext
	for rows.Next() {
		c, err := scanComputerContext(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func dbGetContextByProviderID(db *sql.DB, backend, providerID string) (*ComputerContext, error) {
	row := db.QueryRow(`SELECT `+contextCols+` FROM computer_contexts WHERE backend = ? AND provider_context_id = ?`,
		normalizeBackend(backend), providerID)
	c, err := scanComputerContext(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errContextNotFound
	}
	return c, err
}

func dbListContexts(db *sql.DB, projectID, backend string) ([]*ComputerContext, error) {
	q := `SELECT ` + contextCols + ` FROM computer_contexts WHERE project_id = ?`
	args := []any{projectID}
	if backend != "" {
		q += ` AND backend = ?`
		args = append(args, normalizeBackend(backend))
	}
	q += ` ORDER BY last_used_at IS NULL, last_used_at DESC, updated_at DESC, name ASC`
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ComputerContext
	for rows.Next() {
		c, err := scanComputerContext(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func dbUpdateContext(db *sql.DB, id string, fields map[string]any) (*ComputerContext, error) {
	sets := []string{}
	args := []any{}
	for _, k := range []string{"name", "provider_context_id", "persist_default", "auto_created", "metadata_json", "last_used_at", "target_json"} {
		v, ok := fields[k]
		if !ok {
			continue
		}
		sets = append(sets, k+" = ?")
		switch b := v.(type) {
		case bool:
			args = append(args, boolInt(b))
		default:
			args = append(args, v)
		}
	}
	if len(sets) > 0 {
		sets = append(sets, "updated_at = ?")
		args = append(args, nowUTC(), id)
		_, err := db.Exec(`UPDATE computer_contexts SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
		if err != nil {
			name, _ := fields["name"].(string)
			return nil, contextWriteError(err, "", name)
		}
	}
	return dbGetContext(db, id)
}

func dbDeleteContext(db *sql.DB, id string) error {
	res, err := db.Exec(`DELETE FROM computer_contexts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errContextNotFound
	}
	return nil
}

func dbTouchContext(db *sql.DB, id string) {
	if db == nil || id == "" {
		return
	}
	_, _ = db.Exec(`UPDATE computer_contexts SET last_used_at = ?, updated_at = ? WHERE id = ?`,
		nowUTC(), nowUTC(), id)
}

var (
	errContextNameTaken     = errors.New("context_name_taken: a saved context with this backend and name already exists in this project; pick another name or reuse it by context_id")
	errProviderContextTaken = errors.New("provider_context_in_use: this provider context id is already linked to a saved context; reopen that context or use a new provider context")
)

// contextWriteError turns unique-index failures into errors that never
// describe the conflicting row: the provider-id index is install-wide, so
// the other row may belong to another project.
func contextWriteError(err error, backend, name string) error {
	msg := err.Error()
	if !strings.Contains(msg, "UNIQUE constraint failed") {
		return err
	}
	if strings.Contains(msg, "provider_context_id") {
		return errProviderContextTaken
	}
	if strings.Contains(msg, ".name") {
		return errContextNameTaken
	}
	return err
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
