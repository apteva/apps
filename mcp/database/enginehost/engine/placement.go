package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Placement: a database lives either in this process (home "") or in a named
// engine component. The registry row is the only record of where it lives.
// Moving copies a closed database's directory, so it works for every adapter.

// TransferChunkBytes is the largest piece of a file one transfer call carries.
const TransferChunkBytes = 2 << 20

// TransferIdle is how long a transfer may sit without a call before it is
// abandoned and the database reopens where it was.
var TransferIdle = 10 * time.Minute

func migratePlacement(db *sql.DB, root string) error {
	for _, stmt := range []string{
		`ALTER TABLE databases ADD COLUMN home TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE databases ADD COLUMN moving INTEGER NOT NULL DEFAULT 0`,
	} {
		if _, e := db.Exec(stmt); e != nil && !strings.Contains(e.Error(), "duplicate column") {
			return e
		}
	}
	// keys holds a database's cursor key when it arrived from another process
	// and so cannot be derived from this process's secret.
	if _, e := db.Exec(`CREATE TABLE IF NOT EXISTS keys (id TEXT PRIMARY KEY, key BLOB NOT NULL)`); e != nil {
		return e
	}
	// A move interrupted by a restart is abandoned: the copy here is intact.
	if _, e := db.Exec(`UPDATE databases SET moving=0 WHERE moving<>0`); e != nil {
		return e
	}
	// A database that moved away may have left files if the process stopped
	// between switching its home and deleting them.
	rows, e := db.Query(`SELECT id FROM databases WHERE home<>''`)
	if e != nil {
		return e
	}
	var away []string
	for rows.Next() {
		var id string
		if e := rows.Scan(&id); e != nil {
			rows.Close()
			return e
		}
		away = append(away, id)
	}
	rows.Close()
	for _, id := range away {
		if validID(id) {
			_ = os.RemoveAll(filepath.Join(root, "databases", id))
		}
	}
	return os.RemoveAll(filepath.Join(root, "incoming"))
}

func errMoving(name string) error {
	return fail("database_moving", "database %s is moving; retry shortly", name)
}

func validID(id string) bool {
	_, e := uuid.Parse(id)
	return e == nil && !strings.ContainsAny(id, "/\\.")
}

func (m *Manager) databaseKey(ctx context.Context, id string) ([]byte, error) {
	var key []byte
	e := m.registry.QueryRowContext(ctx, `SELECT key FROM keys WHERE id=?`, id).Scan(&key)
	if e == nil {
		return key, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	sum := sha256.Sum256([]byte(m.secret + "/" + id))
	return sum[:], nil
}

// Placement reports where a database lives. found is false when the scope has
// no database of that name.
func (m *Manager) Placement(ctx context.Context, scope, name string) (DatabaseInfo, bool, error) {
	var info DatabaseInfo
	e := m.registry.QueryRowContext(ctx, `SELECT id,name,adapter,home,moving FROM databases WHERE scope=? AND name=?`, scope, name).Scan(&info.ID, &info.Name, &info.Adapter, &info.Engine, &info.Moving)
	if errors.Is(e, sql.ErrNoRows) {
		return info, false, nil
	}
	return info, e == nil, e
}

// Reserve records a new database whose files live in engine component home.
func (m *Manager) Reserve(ctx context.Context, scope, name, adapter, home string) (DatabaseInfo, error) {
	if e := nameOK(name); e != nil {
		return DatabaseInfo{}, e
	}
	if home == "" {
		return DatabaseInfo{}, Invalid("engine component required")
	}
	if adapter == "" {
		adapter = "sqlite"
	}
	if adapter != "sqlite" && adapter != "pebble" && adapter != "aptevadb" {
		return DatabaseInfo{}, Invalid("adapter must be sqlite, pebble or aptevadb")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int
	if e := m.registry.QueryRowContext(ctx, `SELECT count(*) FROM databases WHERE scope=?`, scope).Scan(&n); e != nil {
		return DatabaseInfo{}, e
	}
	if n >= 128 {
		return DatabaseInfo{}, fail("resource_limit", "at most 128 databases per scope")
	}
	info := DatabaseInfo{ID: uuid.NewString(), Name: name, Adapter: adapter, Engine: home}
	if _, e := m.registry.ExecContext(ctx, `INSERT INTO databases(id,scope,name,adapter,home) VALUES(?,?,?,?,?)`, info.ID, scope, name, adapter, home); e != nil {
		if strings.Contains(e.Error(), "UNIQUE") {
			return DatabaseInfo{}, fail("schema_conflict", "database %s already exists", name)
		}
		return DatabaseInfo{}, e
	}
	return info, nil
}

// Forget removes the registry entry of a database held by an engine component,
// after the component dropped it. Grants on the name go with it.
func (m *Manager) Forget(ctx context.Context, scope, name, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, e := m.registry.ExecContext(ctx, `DELETE FROM databases WHERE id=? AND home<>''`, id); e != nil {
		return e
	}
	_, _ = m.registry.ExecContext(ctx, `DELETE FROM realtime WHERE id=?`, id)
	_, _ = m.registry.ExecContext(ctx, `DELETE FROM keys WHERE id=?`, id)
	_, e := m.registry.ExecContext(ctx, `DELETE FROM app_access WHERE scope=? AND database=?`, scope, name)
	return e
}

// SetMoving marks a database held elsewhere as moving, so this process
// refuses calls for it until the move ends.
func (m *Manager) SetMoving(ctx context.Context, id string, moving bool) error {
	_, e := m.registry.ExecContext(ctx, `UPDATE databases SET moving=? WHERE id=?`, moving, id)
	return e
}

// SetHome records a completed move between two engine components.
func (m *Manager) SetHome(ctx context.Context, id, home string) error {
	_, e := m.registry.ExecContext(ctx, `UPDATE databases SET home=?, moving=0 WHERE id=?`, home, id)
	return e
}

// Bind makes the registry row for id answer to scope and name. An engine
// component trusts its parent's naming, which a restore can change.
func (m *Manager) Bind(ctx context.Context, id, scope, name string) error {
	if e := nameOK(name); e != nil {
		return e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if d := m.names[databaseName{scope: scope, name: name}]; d != nil && d.info.ID == id {
		return nil
	}
	var oldScope, oldName string
	e := m.registry.QueryRowContext(ctx, `SELECT scope,name FROM databases WHERE id=?`, id).Scan(&oldScope, &oldName)
	if errors.Is(e, sql.ErrNoRows) {
		return nil // database_create makes it
	}
	if e != nil {
		return e
	}
	if oldScope == scope && oldName == name {
		return nil
	}
	// Another row may hold the target name; it can only be a stale leftover.
	if _, e = m.registry.ExecContext(ctx, `UPDATE databases SET scope=?, name=? WHERE id=?`, scope, name, id); e != nil {
		return e
	}
	for n, d := range m.names {
		if d.info.ID == id {
			delete(m.names, n)
		}
	}
	return nil
}

// Create makes a database with a given id, as an engine component does for a
// database its parent reserved.
func (m *Manager) Create(ctx context.Context, id, scope, name, adapter string) (DatabaseInfo, error) {
	if !validID(id) {
		return DatabaseInfo{}, Invalid("invalid database id")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var existing string
	e := m.registry.QueryRowContext(ctx, `SELECT id FROM databases WHERE scope=? AND name=?`, scope, name).Scan(&existing)
	if e == nil && existing != id {
		return DatabaseInfo{}, fail("schema_conflict", "database %s already exists with another id", name)
	}
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return DatabaseInfo{}, e
	}
	if errors.Is(e, sql.ErrNoRows) {
		if adapter == "" {
			adapter = "sqlite"
		}
		if adapter != "sqlite" && adapter != "pebble" && adapter != "aptevadb" {
			return DatabaseInfo{}, Invalid("adapter must be sqlite, pebble or aptevadb")
		}
		if _, e = m.registry.ExecContext(ctx, `INSERT INTO databases(id,scope,name,adapter) VALUES(?,?,?,?)`, id, scope, name, adapter); e != nil {
			return DatabaseInfo{}, e
		}
	}
	d, e := m.resolveLocked(ctx, scope, name, adapter, true)
	if e != nil {
		return DatabaseInfo{}, e
	}
	return d.info, nil
}

// StoredDatabase describes one database for engine statistics.
type StoredDatabase struct {
	ID      string `json:"id"`
	Scope   string `json:"scope"`
	Name    string `json:"name"`
	Adapter string `json:"adapter"`
	Engine  string `json:"engine,omitempty"`
	Moving  bool   `json:"moving,omitempty"`
	Open    bool   `json:"open"`
	Bytes   int64  `json:"bytes"`
}

// Stored lists every database this process knows, with its size on disk.
func (m *Manager) Stored(ctx context.Context) ([]StoredDatabase, error) {
	rows, e := m.registry.QueryContext(ctx, `SELECT id,scope,name,adapter,home,moving FROM databases ORDER BY scope,name`)
	if e != nil {
		return nil, e
	}
	out := []StoredDatabase{}
	for rows.Next() {
		var d StoredDatabase
		if e := rows.Scan(&d.ID, &d.Scope, &d.Name, &d.Adapter, &d.Engine, &d.Moving); e != nil {
			rows.Close()
			return nil, e
		}
		out = append(out, d)
	}
	rows.Close()
	if e := rows.Err(); e != nil {
		return nil, e
	}
	m.mu.Lock()
	for i := range out {
		_, out[i].Open = m.databases[out[i].ID]
	}
	m.mu.Unlock()
	for i := range out {
		if out[i].Engine == "" {
			out[i].Bytes, _ = dirBytes(filepath.Join(m.root, "databases", out[i].ID))
		}
	}
	return out, nil
}

func dirBytes(dir string) (int64, error) {
	var n int64
	e := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.Type().IsRegular() {
			info, e := d.Info()
			if e != nil {
				return e
			}
			n += info.Size()
		}
		return nil
	})
	return n, e
}

// TransferFile is one regular file of a database directory.
type TransferFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// TransferManifest describes a database leaving its process.
type TransferManifest struct {
	Info     DatabaseInfo   `json:"info"`
	Scope    string         `json:"scope"`
	Key      []byte         `json:"key"`
	Realtime string         `json:"realtime,omitempty"`
	Files    []TransferFile `json:"files"`
}

// TransferChunk is one piece of a file. SHA256 is set on the file's last
// piece and covers the whole file.
type TransferChunk struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
	Data   []byte `json:"data"`
	Last   bool   `json:"last"`
	SHA256 string `json:"sha256,omitempty"`
}

type outgoing struct {
	manifest TransferManifest
	dir      string
	hashes   map[string]hash.Hash
	touched  time.Time
}

type incoming struct {
	manifest TransferManifest
	dir      string
	written  map[string]int64
	hashes   map[string]hash.Hash
	done     map[string]bool
	touched  time.Time
}

type transfers struct {
	mu       sync.Mutex
	out      map[string]*outgoing
	in       map[string]*incoming
	janitor  sync.Once
	stop     chan struct{}
	stopOnce sync.Once
}

func (m *Manager) transferState() *transfers {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.moves == nil {
		m.moves = &transfers{out: map[string]*outgoing{}, in: map[string]*incoming{}, stop: make(chan struct{})}
	}
	t := m.moves
	t.janitor.Do(func() { go m.expireTransfers(t) })
	return t
}

func (m *Manager) expireTransfers(t *transfers) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-t.stop:
			return
		case <-tick.C:
		}
		m.ExpireTransfers(TransferIdle)
	}
}

// ExpireTransfers abandons transfers idle for longer than idle.
func (m *Manager) ExpireTransfers(idle time.Duration) {
	t := m.transferState()
	t.mu.Lock()
	var outs, ins []string
	for id, o := range t.out {
		if time.Since(o.touched) > idle {
			outs = append(outs, id)
		}
	}
	for id, in := range t.in {
		if time.Since(in.touched) > idle {
			ins = append(ins, id)
		}
	}
	t.mu.Unlock()
	for _, id := range outs {
		_ = m.SendFinish(context.Background(), id, false, "")
	}
	for _, id := range ins {
		m.ReceiveAbort(id)
	}
}

func (m *Manager) stopTransfers() {
	if m.moves != nil {
		m.moves.stopOnce.Do(func() { close(m.moves.stop) })
	}
}

// SendBegin closes a database held here and lists its files. The database
// refuses calls until SendFinish: committed deletes it here, otherwise it
// reopens. Running operations finish first, up to ctx's deadline.
func (m *Manager) SendBegin(ctx context.Context, scope, name string) (TransferManifest, error) {
	t := m.transferState()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return TransferManifest{}, fail("storage_error", "database app is closed")
	}
	var info DatabaseInfo
	e := m.registry.QueryRowContext(ctx, `SELECT id,name,adapter,home,moving FROM databases WHERE scope=? AND name=?`, scope, name).Scan(&info.ID, &info.Name, &info.Adapter, &info.Engine, &info.Moving)
	if errors.Is(e, sql.ErrNoRows) {
		m.mu.Unlock()
		return TransferManifest{}, fail("not_found", "database %s does not exist", name)
	}
	if e != nil {
		m.mu.Unlock()
		return TransferManifest{}, e
	}
	if info.Engine != "" {
		m.mu.Unlock()
		return TransferManifest{}, fail("database_moved", "database %s runs in engine component %s", name, info.Engine)
	}
	if info.Moving {
		m.mu.Unlock()
		return TransferManifest{}, errMoving(name)
	}
	if _, e = m.registry.ExecContext(ctx, `UPDATE databases SET moving=1 WHERE id=?`, info.ID); e != nil {
		m.mu.Unlock()
		return TransferManifest{}, e
	}
	d := m.databases[info.ID]
	if d != nil {
		d.moving = true
	}
	m.mu.Unlock()
	abort := func(err error) (TransferManifest, error) {
		m.mu.Lock()
		if d != nil {
			d.moving = false
		}
		m.mu.Unlock()
		_, _ = m.registry.Exec(`UPDATE databases SET moving=0 WHERE id=?`, info.ID)
		return TransferManifest{}, err
	}
	if d != nil {
		d.closeWatches()
		for {
			m.mu.Lock()
			if m.databases[info.ID] != d {
				// Dropped, or the app closed, while operations finished.
				m.mu.Unlock()
				return abort(fail("not_found", "database is closed"))
			}
			if d.users == 0 {
				err := m.closeIdleLocked(d)
				m.mu.Unlock()
				if err != nil {
					return abort(err)
				}
				break
			}
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return abort(fail("database_moving", "operations on %s did not finish before the move deadline", name))
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	key, e := m.databaseKey(ctx, info.ID)
	if e != nil {
		return abort(e)
	}
	manifest := TransferManifest{Info: DatabaseInfo{ID: info.ID, Name: info.Name, Adapter: info.Adapter}, Scope: scope, Key: key, Files: []TransferFile{}}
	var policy string
	if e = m.registry.QueryRowContext(ctx, `SELECT policy FROM realtime WHERE id=?`, info.ID).Scan(&policy); e == nil {
		manifest.Realtime = policy
	} else if !errors.Is(e, sql.ErrNoRows) {
		return abort(e)
	}
	dir := filepath.Join(m.root, "databases", info.ID)
	e = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, e error) error {
		if e != nil {
			if errors.Is(e, fs.ErrNotExist) && path == dir {
				return nil
			}
			return e
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("database directory holds a non-regular file %s", entry.Name())
		}
		st, e := entry.Info()
		if e != nil {
			return e
		}
		rel, e := filepath.Rel(dir, path)
		if e != nil {
			return e
		}
		manifest.Files = append(manifest.Files, TransferFile{Path: filepath.ToSlash(rel), Size: st.Size()})
		return nil
	})
	if e != nil {
		return abort(e)
	}
	sort.Slice(manifest.Files, func(i, j int) bool { return manifest.Files[i].Path < manifest.Files[j].Path })
	t.mu.Lock()
	t.out[info.ID] = &outgoing{manifest: manifest, dir: dir, hashes: map[string]hash.Hash{}, touched: time.Now()}
	t.mu.Unlock()
	return manifest, nil
}

// SendChunk reads the next piece of a listed file. Pieces of one file are
// read in order from offset 0.
func (m *Manager) SendChunk(id, path string, offset int64, max int) (TransferChunk, error) {
	t := m.transferState()
	t.mu.Lock()
	defer t.mu.Unlock()
	o := t.out[id]
	if o == nil {
		return TransferChunk{}, fail("not_found", "no transfer for database %s", id)
	}
	o.touched = time.Now()
	var file *TransferFile
	for i := range o.manifest.Files {
		if o.manifest.Files[i].Path == path {
			file = &o.manifest.Files[i]
		}
	}
	if file == nil {
		return TransferChunk{}, Invalid("file %s is not part of the transfer", path)
	}
	if max <= 0 || max > TransferChunkBytes {
		max = TransferChunkBytes
	}
	h := o.hashes[path]
	if offset == 0 {
		h = sha256.New()
		o.hashes[path] = h
	}
	if h == nil {
		return TransferChunk{}, Invalid("file %s must be read from offset 0", path)
	}
	f, e := os.Open(filepath.Join(o.dir, filepath.FromSlash(path)))
	if e != nil {
		return TransferChunk{}, e
	}
	defer f.Close()
	n := int64(max)
	if rest := file.Size - offset; rest < n {
		n = rest
	}
	if n < 0 {
		return TransferChunk{}, Invalid("offset past the end of %s", path)
	}
	buf := make([]byte, n)
	if _, e = f.ReadAt(buf, offset); e != nil && !(errors.Is(e, io.EOF) && n == 0) {
		return TransferChunk{}, e
	}
	h.Write(buf)
	c := TransferChunk{Path: path, Offset: offset, Data: buf, Last: offset+n >= file.Size}
	if c.Last {
		c.SHA256 = hex.EncodeToString(h.Sum(nil))
		delete(o.hashes, path)
	}
	return c, nil
}

// SendFinish ends a transfer. committed means the target holds the database:
// this process then records home (the new engine component, or nothing when
// the row should go) and deletes its copy. Otherwise the database reopens here.
func (m *Manager) SendFinish(ctx context.Context, id string, committed bool, home string) error {
	t := m.transferState()
	t.mu.Lock()
	o := t.out[id]
	delete(t.out, id)
	t.mu.Unlock()
	if o == nil {
		return fail("not_found", "no transfer for database %s", id)
	}
	if !committed {
		_, e := m.registry.ExecContext(ctx, `UPDATE databases SET moving=0 WHERE id=?`, id)
		return e
	}
	m.mu.Lock()
	var e error
	if home == "" {
		_, e = m.registry.ExecContext(ctx, `DELETE FROM databases WHERE id=?`, id)
		if e == nil {
			_, _ = m.registry.ExecContext(ctx, `DELETE FROM realtime WHERE id=?`, id)
		}
	} else {
		_, e = m.registry.ExecContext(ctx, `UPDATE databases SET home=?, moving=0 WHERE id=?`, home, id)
	}
	if e == nil {
		_, _ = m.registry.ExecContext(ctx, `DELETE FROM keys WHERE id=?`, id)
	}
	m.mu.Unlock()
	if e != nil {
		return e
	}
	return os.RemoveAll(o.dir)
}

// ReceiveBegin prepares to accept a database. With replaceStale, a copy of
// the same database already held here is discarded first: an engine component
// does this because its parent's registry, which sends the database here,
// says the copy is not the live one. Otherwise a held copy is refused.
func (m *Manager) ReceiveBegin(ctx context.Context, manifest TransferManifest, replaceStale bool) error {
	id := manifest.Info.ID
	if !validID(id) {
		return Invalid("invalid database id")
	}
	if e := nameOK(manifest.Info.Name); e != nil {
		return e
	}
	if len(manifest.Key) != sha256.Size {
		return Invalid("invalid database key")
	}
	for _, f := range manifest.Files {
		if _, e := transferPath(f.Path); e != nil {
			return e
		}
	}
	t := m.transferState()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return fail("storage_error", "database app is closed")
	}
	var home string
	e := m.registry.QueryRowContext(ctx, `SELECT home FROM databases WHERE id=?`, id).Scan(&home)
	_, open := m.databases[id]
	m.mu.Unlock()
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if (e == nil && home == "") || open {
		if !replaceStale {
			return fail("schema_conflict", "database %s is already held here", manifest.Info.Name)
		}
		if e := m.Unreceive(ctx, id); e != nil {
			return e
		}
	}
	dir := filepath.Join(m.root, "incoming", id)
	if e := os.RemoveAll(dir); e != nil {
		return e
	}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	t.mu.Lock()
	t.in[id] = &incoming{manifest: manifest, dir: dir, written: map[string]int64{}, hashes: map[string]hash.Hash{}, done: map[string]bool{}, touched: time.Now()}
	t.mu.Unlock()
	return nil
}

func transferPath(p string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(p))
	if p == "" || filepath.IsAbs(clean) || clean == "." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || clean == ".." {
		return "", Invalid("invalid transfer path %q", p)
	}
	return clean, nil
}

// ReceiveChunk writes the next piece of a file, in order.
func (m *Manager) ReceiveChunk(id string, c TransferChunk) error {
	t := m.transferState()
	t.mu.Lock()
	defer t.mu.Unlock()
	in := t.in[id]
	if in == nil {
		return fail("not_found", "no transfer for database %s", id)
	}
	in.touched = time.Now()
	var size int64 = -1
	for _, f := range in.manifest.Files {
		if f.Path == c.Path {
			size = f.Size
		}
	}
	if size < 0 {
		return Invalid("file %s is not part of the transfer", c.Path)
	}
	rel, e := transferPath(c.Path)
	if e != nil {
		return e
	}
	if in.done[c.Path] || c.Offset != in.written[c.Path] || c.Offset+int64(len(c.Data)) > size {
		return Invalid("out-of-order piece of %s", c.Path)
	}
	path := filepath.Join(in.dir, rel)
	if c.Offset == 0 {
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			return e
		}
		in.hashes[c.Path] = sha256.New()
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = f.WriteAt(c.Data, c.Offset)
	if c.Last && e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	in.hashes[c.Path].Write(c.Data)
	in.written[c.Path] += int64(len(c.Data))
	if c.Last {
		if in.written[c.Path] != size {
			return Invalid("file %s ended early", c.Path)
		}
		if got := hex.EncodeToString(in.hashes[c.Path].Sum(nil)); got != c.SHA256 {
			return fail("storage_error", "checksum mismatch for %s", c.Path)
		}
		in.done[c.Path] = true
		delete(in.hashes, c.Path)
	}
	return nil
}

// ReceiveCommit installs a fully received database and makes it available
// here. A row for it (this process's record of a remote home) is reused.
func (m *Manager) ReceiveCommit(ctx context.Context, id string) (DatabaseInfo, error) {
	t := m.transferState()
	t.mu.Lock()
	in := t.in[id]
	if in != nil {
		for _, f := range in.manifest.Files {
			if !in.done[f.Path] {
				t.mu.Unlock()
				return DatabaseInfo{}, Invalid("file %s was not fully received", f.Path)
			}
		}
		delete(t.in, id)
	}
	t.mu.Unlock()
	if in == nil {
		return DatabaseInfo{}, fail("not_found", "no transfer for database %s", id)
	}
	mf := in.manifest
	// Received files are not synced yet, and the sender deletes its copy once
	// this returns.
	if e := SyncTree(in.dir); e != nil {
		_ = os.RemoveAll(in.dir)
		return DatabaseInfo{}, e
	}
	abandon := func(e error) (DatabaseInfo, error) {
		_ = os.RemoveAll(in.dir)
		return DatabaseInfo{}, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return abandon(fmt.Errorf("database app is closed"))
	}
	if _, open := m.databases[id]; open {
		return abandon(Invalid("database %s is open here", mf.Info.Name))
	}
	if m.dropping[id] {
		return abandon(errMoving(mf.Info.Name))
	}
	target := filepath.Join(m.root, "databases", id)
	if e := os.RemoveAll(target); e != nil {
		return abandon(e)
	}
	if e := os.MkdirAll(filepath.Dir(target), 0700); e != nil {
		return abandon(e)
	}
	if e := os.Rename(in.dir, target); e != nil {
		return abandon(e)
	}
	// Open before recording the move, so a damaged copy fails it and leaves the
	// registry pointing at the sender.
	var b backend
	discard := func(e error) (DatabaseInfo, error) {
		if b != nil {
			_ = b.close()
		}
		_ = os.RemoveAll(target)
		return DatabaseInfo{}, e
	}
	if e := syncFile(filepath.Dir(target)); e != nil {
		return discard(e)
	}
	if e := syncFile(m.root); e != nil {
		return discard(e)
	}
	var rt *RealtimeOptions
	if mf.Realtime != "" {
		rt = &RealtimeOptions{}
		if e := decode([]byte(mf.Realtime), rt); e != nil {
			return discard(e)
		}
	}
	info := DatabaseInfo{ID: id, Name: mf.Info.Name, Adapter: mf.Info.Adapter}
	b, e := m.openLocked(info, rt)
	if e != nil {
		return discard(e)
	}
	// With a cancellable context database/sql rolls back on its own goroutine,
	// which the driver's interrupt can hit, leaving the transaction open.
	tx, e := m.registry.BeginTx(context.WithoutCancel(ctx), nil)
	if e != nil {
		return discard(e)
	}
	defer tx.Rollback()
	var existing string
	switch e = tx.QueryRowContext(ctx, `SELECT id FROM databases WHERE scope=? AND name=?`, mf.Scope, mf.Info.Name).Scan(&existing); {
	case errors.Is(e, sql.ErrNoRows):
		_, e = tx.ExecContext(ctx, `DELETE FROM databases WHERE id=?`, id)
		if e == nil {
			_, e = tx.ExecContext(ctx, `INSERT INTO databases(id,scope,name,adapter) VALUES(?,?,?,?)`, id, mf.Scope, mf.Info.Name, mf.Info.Adapter)
		}
	case e == nil && existing == id:
		_, e = tx.ExecContext(ctx, `UPDATE databases SET home='', moving=0, adapter=? WHERE id=?`, mf.Info.Adapter, id)
	case e == nil:
		e = fail("schema_conflict", "database %s already exists with another id", mf.Info.Name)
	}
	if e == nil {
		derived := sha256.Sum256([]byte(m.secret + "/" + id))
		if string(derived[:]) == string(mf.Key) {
			_, e = tx.ExecContext(ctx, `DELETE FROM keys WHERE id=?`, id)
		} else {
			_, e = tx.ExecContext(ctx, `INSERT INTO keys(id,key) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET key=excluded.key`, id, mf.Key)
		}
	}
	if e == nil {
		if mf.Realtime != "" {
			_, e = tx.ExecContext(ctx, `INSERT INTO realtime(id,policy) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET policy=excluded.policy`, id, mf.Realtime)
		} else {
			_, e = tx.ExecContext(ctx, `DELETE FROM realtime WHERE id=?`, id)
		}
	}
	if e == nil {
		e = ctx.Err()
	}
	if e == nil {
		e = tx.Commit()
	}
	if e != nil {
		return discard(e)
	}
	key := append([]byte(nil), mf.Key...)
	return m.installLocked(databaseName{scope: mf.Scope, name: mf.Info.Name}, info, b, key, rt).info, nil
}

// ReceiveAbort discards a partly received database.
func (m *Manager) ReceiveAbort(id string) {
	t := m.transferState()
	t.mu.Lock()
	in := t.in[id]
	delete(t.in, id)
	t.mu.Unlock()
	if in != nil {
		_ = os.RemoveAll(in.dir)
	}
}

// Unreceive removes a database this process received when the move that
// brought it could not be completed by its parent. Only a database nobody
// is using is removed.
func (m *Manager) Unreceive(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d := m.databases[id]; d != nil {
		if d.users != 0 {
			return fail("database_moving", "database is in use")
		}
		_ = m.closeIdleLocked(d)
	}
	if _, e := m.registry.ExecContext(ctx, `DELETE FROM databases WHERE id=? AND home=''`, id); e != nil {
		return e
	}
	_, _ = m.registry.ExecContext(ctx, `DELETE FROM realtime WHERE id=?`, id)
	_, _ = m.registry.ExecContext(ctx, `DELETE FROM keys WHERE id=?`, id)
	return os.RemoveAll(filepath.Join(m.root, "databases", id))
}

// Root is the directory holding the registry and the databases.
func (m *Manager) Root() string { return m.root }
