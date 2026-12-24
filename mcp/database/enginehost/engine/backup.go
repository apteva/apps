package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"time"

	native "github.com/apteva/db"
	"github.com/cockroachdb/pebble/v2"
)

// Online backups copy a database while it stays open. See docs/backups.md.
//
// A backup pins each database it copies: the pin keeps the database open
// (moves and cache eviction wait for it, as for any operation) and makes
// database_drop wait. Reads, writes and schema changes continue because
// every adapter copies from a consistent view of its own.

// BackupOptions controls one database copy.
type BackupOptions struct {
	// MaxBytesPerSecond limits how fast an AptevaDB copy reads records.
	MaxBytesPerSecond int64
	// Progress is called with the bytes read so far (AptevaDB only).
	Progress func(int64)
}

// BackupPin keeps one database open and undroppable until Release.
type BackupPin struct {
	m       *Manager
	d       *database
	release func()
	Info    StoredDatabase
}

// PinForBackup resolves and opens a local database and pins it. Databases
// that are moving or live in an engine component are refused.
func (m *Manager) PinForBackup(ctx context.Context, scope, name string) (*BackupPin, error) {
	d, release, err := m.acquireDatabase(ctx, scope, name, "", false)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	d.backups++
	m.mu.Unlock()
	return &BackupPin{m: m, d: d, release: release, Info: StoredDatabase{ID: d.info.ID, Scope: scope, Name: name, Adapter: d.info.Adapter, Open: true}}, nil
}

// Release ends the pin. It is safe to call more than once.
func (p *BackupPin) Release() {
	if p == nil || p.release == nil {
		return
	}
	p.m.mu.Lock()
	p.d.backups--
	p.m.mu.Unlock()
	p.release()
	p.release = nil
}

// Dir is the database's live folder, used for the space check.
func (p *BackupPin) Dir() string { return filepath.Join(p.m.root, "databases", p.d.info.ID) }

// Copy writes a consistent copy of the pinned database into dst, which must
// not exist. The layout matches the live folder (data.sqlite, pebble/ or
// aptevadb/), so a restore copies dst into databases/<id>/ unchanged.
func (p *BackupPin) Copy(ctx context.Context, dst string, o BackupOptions) error {
	if err := os.MkdirAll(dst, 0700); err != nil {
		return err
	}
	// The pin keeps this backend open; realtime_configure waits for it before
	// replacing the backend.
	p.d.mu.RLock()
	current, closed := p.d.backend, p.d.closed
	p.d.mu.RUnlock()
	if closed {
		return fail("not_found", "database is closed")
	}
	switch b := current.(type) {
	case *aptevaBackend:
		return b.db.BackupWithOptions(ctx, filepath.Join(dst, "aptevadb"), native.BackupOptions{MaxBytesPerSecond: o.MaxBytesPerSecond, Progress: o.Progress})
	case *sqliteBackend:
		return vacuumSQLiteFile(ctx, filepath.Join(p.Dir(), "data.sqlite"), filepath.Join(dst, "data.sqlite"))
	case *pebbleBackend:
		if err := ctx.Err(); err != nil {
			return err
		}
		return b.db.Checkpoint(filepath.Join(dst, "pebble"), pebble.WithFlushedWAL())
	}
	return fail("storage_error", "database %s cannot be backed up", p.Info.Name)
}

// vacuumSQLiteFile copies a live SQLite file through its own read-only
// connection. The backend's read pool is query_only, which refuses VACUUM
// INTO, and its writer pool is reserved for the serialized writer.
func vacuumSQLiteFile(ctx context.Context, src, dst string) error {
	u := url.URL{Scheme: "file", Path: src}
	q := u.Query()
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	return vacuumInto(ctx, db, dst)
}

// vacuumInto writes a consistent single-file copy of a SQLite database.
func vacuumInto(ctx context.Context, db *sql.DB, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return fail("storage_error", "backup file %s already exists", dst)
	}
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, dst); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return syncFile(dst)
}

// BackupRegistry writes a consistent copy of control.db to dst. It holds
// every scope's databases, grants, settings, the engine secret and cursor
// keys, so it belongs only in full backups.
func (m *Manager) BackupRegistry(ctx context.Context, dst string) error {
	return vacuumInto(ctx, m.registry, dst)
}

// RegistryRows is one database's part of control.db, kept beside its copy
// so a later version can restore one database on its own.
type RegistryRows struct {
	Database StoredDatabase   `json:"database"`
	Realtime json.RawMessage  `json:"realtime,omitempty"`
	Access   []RegistryAccess `json:"access"`
	Key      []byte           `json:"key"`
}

type RegistryAccess struct {
	App    string `json:"app"`
	Access string `json:"access"`
}

// Rows reads the pinned database's registry rows and cursor key.
func (p *BackupPin) Rows(ctx context.Context) (RegistryRows, error) {
	out := RegistryRows{Database: p.Info, Access: []RegistryAccess{}}
	out.Database.Open = false
	var policy string
	switch err := p.m.registry.QueryRowContext(ctx, `SELECT policy FROM realtime WHERE id=?`, p.Info.ID).Scan(&policy); {
	case err == nil:
		out.Realtime = json.RawMessage(policy)
	case !errors.Is(err, sql.ErrNoRows):
		return out, err
	}
	rows, err := p.m.registry.QueryContext(ctx, `SELECT app,access FROM app_access WHERE scope=? AND database=? ORDER BY app`, p.Info.Scope, p.Info.Name)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var a RegistryAccess
		if err = rows.Scan(&a.App, &a.Access); err != nil {
			return out, err
		}
		out.Access = append(out.Access, a)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	out.Key, err = p.m.databaseKey(ctx, p.Info.ID)
	return out, err
}

// waitForBackupsLocked blocks until no backup holds d. Caller holds m.mu;
// it is released while waiting and held again on return.
func (m *Manager) waitForBackupsLocked(ctx context.Context, d *database) error {
	for d.backups > 0 {
		m.mu.Unlock()
		t := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			m.mu.Lock()
			return ctx.Err()
		case <-t.C:
		}
		m.mu.Lock()
	}
	return nil
}

// IsLocalBackupCandidate reports why a stored database is skipped, or "".
func IsLocalBackupCandidate(d StoredDatabase) string {
	switch {
	case d.Engine != "":
		return "held by engine component " + d.Engine
	case d.Moving:
		return "moving"
	}
	return ""
}

// DirBytes is the size of a folder tree.
func DirBytes(dir string) (int64, error) { return dirBytes(dir) }

func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// SyncTree syncs every file and directory under dir.
func SyncTree(dir string) error {
	return filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return nil
		}
		return syncFile(path)
	})
}
