package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
)

type backend interface {
	transaction(context.Context, bool, func(transaction) error) error
	close() error
}
type transaction interface {
	collections() ([]Collection, error)
	collection(string) (Collection, error)
	createCollection(Collection) error
	dropCollection(Collection) error
	createIndex(Collection, Index) error
	dropIndex(Collection, string) error
	get(Collection, string) (Record, error)
	insert(Collection, string, Record) error
	put(Collection, string, Record) error
	remove(Collection, string) error
	find(Collection, Query, int) ([]Record, error)
	aggregate(Collection, Request, Collection) ([]Record, error)
	explain(Collection, Query) (any, error)
}

type DatabaseInfo struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Adapter string            `json:"adapter"`
	Memory  *NativeMemoryInfo `json:"memory,omitempty"`
	// Engine names the engine component holding the database; empty means
	// this process. Moving reports a move in progress.
	Engine string `json:"engine,omitempty"`
	Moving bool   `json:"moving,omitempty"`
}

// Lock order: writeMu, then mu, then Manager.mu, then the locks inside
// backends and watches. Waiting for a busy database must not hold Manager.mu,
// which every call on every database needs. The one exception to the order is
// closing a handle with no users under Manager.mu: nobody holds its locks while
// waiting for Manager.mu.
type database struct {
	watchesMu sync.Mutex
	watches   map[*Watch]struct{}
	realtime  *RealtimeOptions
	mu        sync.RWMutex
	writes    writeQueue
	backend   backend
	info      DatabaseInfo
	key       []byte
	closed    bool
	failed    error // protected by Manager.mu; the backend refuses all work until it is reopened
	moving    bool  // protected by Manager.mu; refuses new users while a move closes the database
	schemas   schemaCache
	users     int       // protected by Manager.mu
	backups   int       // protected by Manager.mu; drop waits while a backup copies the database
	lastUse   uint64    // protected by Manager.mu
	usedAt    time.Time // protected by Manager.mu, like cacheBytes
	// cacheBytes is this handle's part of the native cache budget.
	cacheBytes int64

	// writeMu runs record writes one at a time. They hold mu only for reading,
	// so reads and the writer proceed together. Take it before mu.
	writeMu sync.Mutex
}

// exclusiveWriter is a backend whose next record write may have to exclude
// reads as well. prepareExclusive runs with mu held exclusively.
type exclusiveWriter interface {
	needsExclusive() bool
	prepareExclusive()
}

// lockWrite admits one record write. Reads run on their own committed view, so
// it only has to exclude other writers and schema changes, which take mu
// exclusively. Writers still stage against the latest commit.
func (d *database) lockWrite() (unlock func()) {
	d.writeMu.Lock()
	if b, ok := d.backend.(exclusiveWriter); ok && b.needsExclusive() {
		d.mu.Lock()
		if !d.closed {
			b.prepareExclusive()
		}
		return func() { d.mu.Unlock(); d.writeMu.Unlock() }
	}
	d.mu.RLock()
	return func() { d.mu.RUnlock(); d.writeMu.Unlock() }
}

type Manager struct {
	watchMu               sync.Mutex
	watchCount            int
	watchCallers          map[string]int
	mu                    sync.Mutex
	registry              *sql.DB
	root                  string
	databases             map[string]*database
	names                 map[databaseName]*database
	secret                string
	durability            string
	apteva                AptevaOptions
	closed                bool
	closing               sync.Once
	dropping              map[string]bool // protected by mu; dropped databases whose files are still being removed
	drops                 sync.WaitGroup
	nativeCacheBudget     int64
	evicted               map[string]time.Time // protected by mu; last use of native databases closed for their cache
	nativeQueries         chan struct{}
	nativeQueryAdmissions chan struct{}
	nativeShortQueries    chan struct{}
	nativeShortAdmissions chan struct{}
	cacheClock            uint64
	aggregateReads        *aggregateReuse
	moves                 *transfers
}

func Open(root string) (*Manager, error) {
	return OpenWithOptions(root, "durable")
}

// OpenWithOptions opens the manager with an explicit SQLite durability profile.
// durable is the default and uses synchronous=FULL; balanced uses NORMAL and
// is intended only when the operator accepts the weaker crash-commit window.
func OpenWithOptions(root, durability string) (*Manager, error) {
	return OpenWithConfig(root, ManagerOptions{SQLiteDurability: durability})
}

func OpenWithConfig(root string, options ManagerOptions) (*Manager, error) {
	switch options.AggregateReuseMode {
	case "", "off", "coalesce", "cache":
	default:
		return nil, Invalid("aggregate reuse mode must be off, coalesce or cache")
	}
	durability := options.SQLiteDurability
	if durability == "" {
		durability = "durable"
	}
	if durability != "durable" && durability != "balanced" {
		return nil, Invalid("durability must be durable or balanced")
	}
	apteva := DefaultAptevaOptions()
	if options.Apteva != nil {
		apteva = *options.Apteva
	}
	apteva, e := apteva.normalized()
	if e != nil {
		return nil, e
	}
	cacheBudget := options.AptevaCacheBudgetBytes
	if cacheBudget == 0 {
		cacheBudget = max(256<<20, apteva.CacheBytes)
	}
	if cacheBudget < 1<<20 || cacheBudget > 8<<30 || cacheBudget < apteva.CacheBytes {
		return nil, Invalid("native total cache target must be 1–8192 MiB and cover one database cache")
	}
	concurrency := options.MaxConcurrentAptevaQueries
	if concurrency == 0 {
		concurrency = DefaultMaxConcurrentAptevaQueries
	}
	if concurrency < 1 || concurrency > 64 {
		return nil, Invalid("native query concurrency must be 1–64")
	}
	if e := os.MkdirAll(root, 0700); e != nil {
		return nil, e
	}
	root, e = filepath.Abs(root)
	if e != nil {
		return nil, e
	}
	db, e := openSQL(filepath.Join(root, "control.db"))
	if e != nil {
		return nil, e
	}
	_, e = db.Exec(`CREATE TABLE IF NOT EXISTS databases (id TEXT PRIMARY KEY, scope TEXT NOT NULL, name TEXT NOT NULL, adapter TEXT NOT NULL, UNIQUE(scope,name)); CREATE TABLE IF NOT EXISTS settings (name TEXT PRIMARY KEY,value TEXT NOT NULL); CREATE TABLE IF NOT EXISTS realtime (id TEXT PRIMARY KEY, policy TEXT NOT NULL); CREATE TABLE IF NOT EXISTS app_access (scope TEXT NOT NULL, database TEXT NOT NULL, app TEXT NOT NULL, access TEXT NOT NULL, PRIMARY KEY(scope,database,app))`)
	if e != nil {
		db.Close()
		return nil, e
	}
	if e = migratePlacement(db, root); e != nil {
		db.Close()
		return nil, e
	}
	_, e = db.Exec(`INSERT OR IGNORE INTO settings VALUES ('secret',?)`, uuid.NewString())
	if e != nil {
		db.Close()
		return nil, e
	}
	m := &Manager{registry: db, root: root, databases: map[string]*database{}, names: map[databaseName]*database{}, durability: durability, apteva: apteva, nativeCacheBudget: cacheBudget}
	bulkSlots := concurrency
	if concurrency > 1 {
		bulkSlots--
		m.nativeShortQueries = make(chan struct{}, 1)
		m.nativeShortAdmissions = make(chan struct{}, 1+maxQueuedShortQueries)
	}
	m.nativeQueries = make(chan struct{}, bulkSlots)
	m.nativeQueryAdmissions = make(chan struct{}, bulkSlots+maxQueuedNativeQueries)
	if e = db.QueryRow(`SELECT value FROM settings WHERE name='secret'`).Scan(&m.secret); e != nil {
		db.Close()
		return nil, e
	}
	if options.AggregateReuseMode == "coalesce" || options.AggregateReuseMode == "cache" {
		m.aggregateReads = newAggregateReuse(options.AggregateReuseMode == "cache")
	}
	return m, nil
}

func (m *Manager) Close() (err error) {
	m.closing.Do(func() { err = m.close() })
	return err
}
func (m *Manager) close() error {
	m.mu.Lock()
	m.closed = true
	m.stopTransfers()
	if m.aggregateReads != nil {
		m.aggregateReads.close()
	}
	open := m.databases
	m.databases, m.names = map[string]*database{}, map[databaseName]*database{}
	m.mu.Unlock()
	var errs []error
	for _, d := range open {
		d.mu.Lock()
		d.closeWatches()
		if !d.closed {
			d.closed = true
			errs = append(errs, d.backend.close())
		}
		d.mu.Unlock()
	}
	m.drops.Wait()
	errs = append(errs, m.registry.Close())
	return errors.Join(errs...)
}

// forgetLocked drops a closed handle; the next call opens the database again.
// Caller holds m.mu.
func (m *Manager) forgetLocked(d *database) {
	if m.databases[d.info.ID] == d {
		delete(m.databases, d.info.ID)
	}
	for n, x := range m.names {
		if x == d {
			delete(m.names, n)
		}
	}
}

// lockExclusive locks d and m.mu for an operation that closes d's backend. It
// lets d's running operations and backups finish first, without holding m.mu
// meanwhile. On error nothing stays locked.
func (m *Manager) lockExclusive(ctx context.Context, d *database) error {
	for {
		d.writeMu.Lock()
		d.mu.Lock()
		m.mu.Lock()
		if d.backups == 0 {
			return nil
		}
		d.mu.Unlock()
		d.writeMu.Unlock()
		e := m.waitForBackupsLocked(ctx, d)
		m.mu.Unlock()
		if e != nil {
			return e
		}
	}
}
func (m *Manager) list(ctx context.Context, scope string) ([]DatabaseInfo, error) {
	rows, e := m.registry.QueryContext(ctx, `SELECT id,name,adapter,home,moving FROM databases WHERE scope=? ORDER BY name`, scope)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []DatabaseInfo{}
	for rows.Next() {
		var d DatabaseInfo
		if e := rows.Scan(&d.ID, &d.Name, &d.Adapter, &d.Engine, &d.Moving); e != nil {
			return nil, e
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
func (m *Manager) resolve(ctx context.Context, scope, name, adapter string, create bool) (*database, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resolveLocked(ctx, scope, name, adapter, create)
}
func (m *Manager) resolveLocked(ctx context.Context, scope, name, adapter string, create bool) (*database, error) {
	if m.closed {
		return nil, fail("storage_error", "database app is closed")
	}
	if e := nameOK(name); e != nil {
		return nil, e
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lookup := databaseName{scope: scope, name: name}
	if d := m.names[lookup]; d != nil {
		if d.moving {
			return nil, errMoving(name)
		}
		if create && adapter != "" && adapter != d.info.Adapter {
			return nil, fail("schema_conflict", "database already uses %s", d.info.Adapter)
		}
		if d.failed == nil {
			return d, nil
		}
		if d.users != 0 {
			return nil, d.failed
		}
		// Opening again recovers to the last durable state.
		m.closeIdleLocked(d)
	}
	var info DatabaseInfo
	e := m.registry.QueryRowContext(ctx, `SELECT id,name,adapter,home,moving FROM databases WHERE scope=? AND name=?`, scope, name).Scan(&info.ID, &info.Name, &info.Adapter, &info.Engine, &info.Moving)
	fresh := errors.Is(e, sql.ErrNoRows)
	if e != nil && !fresh {
		return nil, e
	}
	if !fresh && info.Engine != "" {
		return nil, fail("database_moved", "database %s runs in engine component %s", name, info.Engine)
	}
	if !fresh && info.Moving {
		return nil, errMoving(name)
	}
	if fresh {
		if !create {
			return nil, fail("not_found", "database %s does not exist", name)
		}
		if adapter == "" {
			adapter = "sqlite"
		}
		if adapter != "sqlite" && adapter != "pebble" && adapter != "aptevadb" {
			return nil, Invalid("adapter must be sqlite, pebble or aptevadb")
		}
		var n int
		if e := m.registry.QueryRowContext(ctx, `SELECT count(*) FROM databases WHERE scope=?`, scope).Scan(&n); e != nil {
			return nil, e
		}
		if n >= 128 {
			return nil, fail("resource_limit", "at most 128 databases per scope")
		}
		info = DatabaseInfo{ID: uuid.NewString(), Name: name, Adapter: adapter}
	} else if create && adapter != "" && adapter != info.Adapter {
		return nil, fail("schema_conflict", "database already uses %s", info.Adapter)
	}
	if d := m.databases[info.ID]; d != nil {
		return d, nil
	}
	var rt *RealtimeOptions
	var policy string
	policyErr := m.registry.QueryRowContext(ctx, `SELECT policy FROM realtime WHERE id=?`, info.ID).Scan(&policy)
	if policyErr == nil {
		rt = &RealtimeOptions{}
		if e = decode([]byte(policy), rt); e != nil {
			return nil, e
		}
	} else if !errors.Is(policyErr, sql.ErrNoRows) {
		return nil, policyErr
	}
	dir := filepath.Join(m.root, "databases", info.ID)
	b, e := m.openLocked(info, rt)
	if e != nil {
		return nil, e
	}
	if fresh {
		_, e = m.registry.ExecContext(ctx, `INSERT INTO databases(id,scope,name,adapter) VALUES(?,?,?,?)`, info.ID, scope, name, info.Adapter)
		if e != nil {
			b.close()
			os.RemoveAll(dir)
			return nil, e
		}
	}
	key, e := m.databaseKey(ctx, info.ID)
	if e != nil {
		b.close()
		return nil, e
	}
	return m.installLocked(lookup, info, b, key, rt), nil
}

// openLocked opens the files of a local database, within the handle and cache
// limits. Caller holds m.mu.
func (m *Manager) openLocked(info DatabaseInfo, rt *RealtimeOptions) (backend, error) {
	if len(m.databases) >= 128 {
		return nil, fail("resource_limit", "at most 128 open databases per app")
	}
	native := m.apteva
	if info.Adapter == "aptevadb" {
		share, e := m.makeNativeCacheRoom(info.ID)
		if e != nil {
			return nil, e
		}
		native = m.apteva.withCache(share)
	}
	dir := filepath.Join(m.root, "databases", info.ID)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	switch info.Adapter {
	case "sqlite":
		return openSQLiteWithDurability(filepath.Join(dir, "data.sqlite"), m.durability)
	case "pebble":
		return openPebble(filepath.Join(dir, "pebble"))
	case "aptevadb":
		if rt != nil {
			native.Realtime = rt
		}
		return openAptevaDBWithOptions(filepath.Join(dir, "aptevadb"), native)
	}
	return nil, fail("storage_error", "unknown stored database adapter %s", info.Adapter)
}

func (m *Manager) installLocked(lookup databaseName, info DatabaseInfo, b backend, key []byte, rt *RealtimeOptions) *database {
	d := &database{backend: b, info: info, key: key, realtime: rt, watches: map[*Watch]struct{}{}, usedAt: time.Now()}
	if native, ok := b.(*aptevaBackend); ok {
		d.cacheBytes = native.options.CacheBytes
	}
	delete(m.evicted, info.ID)
	m.databases[info.ID] = d
	m.names[lookup] = d
	return d
}

// closeIdleLocked closes a handle without users. Caller holds m.mu.
func (m *Manager) closeIdleLocked(d *database) error {
	d.closeWatches()
	d.mu.Lock()
	d.closed = true
	e := d.backend.close()
	d.mu.Unlock()
	m.forgetLocked(d)
	return e
}

// noteFailure marks a handle whose backend has stopped accepting work, such as
// after an uncertain commit, so that it is reopened once idle. Caller holds
// none of d's locks.
func (m *Manager) noteFailure(d *database, e error) {
	var known *Error
	if e == nil || errors.As(e, &known) && known.Code != "storage_error" || errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
		return
	}
	d.mu.RLock()
	b, ok := d.backend.(interface{ health() error })
	if !ok || d.closed {
		d.mu.RUnlock()
		return
	}
	failed := b.health()
	d.mu.RUnlock()
	if failed != nil {
		m.mu.Lock()
		d.failed = nativeError(failed)
		m.mu.Unlock()
	}
}
func (m *Manager) Execute(ctx context.Context, scope, op string, r Request) (out any, result error) {
	if op == "realtime_configure" || op == "realtime_describe" {
		return m.realtimeOperation(ctx, scope, op, r)
	}
	if op == "changes" {
		return m.pollChanges(ctx, scope, r)
	}
	kind := QueryKind(op, r)
	if r.Diagnostics && (op == "count" || op == "aggregate" || kind == "read_batch") {
		r.diag = &countDiagnostics{started: time.Now()}
	}
	timeout, err := OperationTimeout(kind, r.TimeoutMS)
	if err != nil {
		return nil, err
	}
	if kind == "find" || kind == "count" || kind == "aggregate" || kind == "read_batch" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if scope == "" {
		return nil, fail("permission_denied", "authenticated project scope required")
	}
	if r.Database == "" {
		r.Database = "default"
	}
	if e := nameOK(r.Database); e != nil {
		return nil, e
	}
	if op == "databases_list" {
		return m.list(ctx, scope)
	}
	if isAccessOp(op) {
		return m.accessOperation(ctx, scope, op, r)
	}
	d, release, e := m.acquireDatabase(ctx, scope, r.Database, r.Adapter, op == "database_create" || r.Database == "default" && op != "query" && r.Pipeline == nil)
	if e != nil {
		return nil, e
	}
	defer func() { m.noteFailure(d, result) }()
	if op == "batch" && kind == "read_batch" {
		if m.aggregateReads == nil {
			defer release()
			return m.executeUnsharedReadBatch(ctx, d, r, "disabled")
		}
		if d.info.Adapter != "aptevadb" {
			defer release()
			return m.executeUnsharedReadBatch(ctx, d, r, "unsupported_adapter")
		}
		data, reason := reusableAggregateBatch(r, d.key)
		if data != nil {
			return m.reuseAggregate(ctx, d, r, data, release)
		}
		defer release()
		return m.executeUnsharedReadBatch(ctx, d, r, reason)
	}
	defer release()
	return m.executeDatabase(ctx, d, scope, op, kind, r)
}

func (m *Manager) executeDatabase(ctx context.Context, d *database, scope, op, kind string, r Request) (any, error) {
	var e error
	arrived := time.Now()
	shortReadLocked := false
	if d.info.Adapter == "aptevadb" && (kind == "find" || kind == "count" || kind == "aggregate" || kind == "read_batch") {
		done, locked, err := m.admitNativeRead(ctx, d, op, r)
		if err != nil {
			return nil, err
		}
		defer done()
		shortReadLocked = locked
		if locked {
			defer d.mu.RUnlock()
		}
	}
	r.diag.queued()
	if op == "database_create" || op == "database_describe" {
		info := d.info
		if op == "database_describe" && info.Adapter == "aptevadb" {
			d.mu.RLock()
			defer d.mu.RUnlock()
			if d.closed {
				return nil, fail("not_found", "database is closed")
			}
			stats, err := d.backend.(*aptevaBackend).db.MemoryStats(ctx)
			if err != nil {
				return nil, nativeError(err)
			}
			info.Memory = nativeMemoryInfo(stats)
		}
		return info, nil
	}
	if op == "database_drop" {
		if !r.Confirm {
			return nil, Invalid("confirm=true is required")
		}
		return m.drop(ctx, d, scope, r.Database)
	}
	write := isWrite(op) && kind != "read_batch"
	if isRecordWrite(op) && write && d.info.Adapter == "pebble" {
		if grouped, ok := d.backend.(groupedBackend); ok {
			return d.enqueueWrite(ctx, grouped, func(tx transaction) (any, error) {
				return execute(d.cachedTransaction(tx, false), op, r, d.key)
			})
		}
	}
	if write && isRecordWrite(op) {
		defer d.lockWrite()()
	} else if write {
		d.mu.Lock()
		defer d.mu.Unlock()
	} else if !shortReadLocked {
		d.mu.RLock()
		defer d.mu.RUnlock()
	}
	r.waited(arrived)
	if d.closed {
		return nil, fail("not_found", "database is closed")
	}
	if isSchemaWrite(op) {
		d.schemas.clear()
		if b, ok := d.backend.(schemaInvalidator); ok {
			b.invalidateSchema()
		}
	}
	if op == "get" {
		if b, ok := d.backend.(pointReader); ok {
			return d.pointRead(ctx, b, r)
		}
	}
	var out any
	e = d.backend.transaction(ctx, write, func(tx transaction) error {
		var err error
		out, err = execute(d.cachedTransaction(tx, !write), op, r, d.key)
		return err
	})
	return out, e
}

// drop deletes a database the caller has leased. A backup copying it finishes
// first; drop never fails because of it.
func (m *Manager) drop(ctx context.Context, d *database, scope, name string) (any, error) {
	if e := m.lockExclusive(ctx, d); e != nil {
		return nil, e
	}
	defer d.writeMu.Unlock()
	defer d.mu.Unlock()
	if d.closed {
		m.mu.Unlock()
		return nil, fail("not_found", "database is closed")
	}
	if _, e := m.registry.ExecContext(ctx, `DELETE FROM databases WHERE id=?`, d.info.ID); e != nil {
		m.mu.Unlock()
		return nil, e
	}
	d.closed = true
	d.closeWatches()
	_, _ = m.registry.ExecContext(ctx, `DELETE FROM realtime WHERE id=?`, d.info.ID)
	_, _ = m.registry.ExecContext(ctx, `DELETE FROM keys WHERE id=?`, d.info.ID)
	// A later database with the same name must not inherit app access.
	_, _ = m.registry.ExecContext(ctx, `DELETE FROM app_access WHERE scope=? AND database=?`, scope, name)
	m.forgetLocked(d)
	if m.dropping == nil {
		m.dropping = map[string]bool{}
	}
	m.dropping[d.info.ID] = true
	m.drops.Add(1)
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.dropping, d.info.ID)
		m.mu.Unlock()
		m.drops.Done()
	}()
	if e := d.backend.close(); e != nil {
		return nil, e
	}
	e := os.RemoveAll(filepath.Join(m.root, "databases", d.info.ID))
	return map[string]any{"deleted": e == nil}, e
}

// batchReads reports whether a batch holds only reads. Reads and writes never
// mix: a write batch is atomic, a read batch shares one snapshot.
func batchReads(r Request) (bool, error) {
	if len(r.Operations) == 0 || len(r.Operations) > 100 {
		return false, Invalid("batch requires 1–100 operations")
	}
	reads, writes := 0, 0
	for _, o := range r.Operations {
		switch o.Op {
		case "query", "get", "find", "count", "aggregate", opRelatedRead, opJoinedPage, opJoinedAggregate:
			reads++
		case "insert", "update", "delete", "upsert":
			writes++
		default:
			return false, Invalid("batch accepts record writes (insert, update, delete, upsert) or reads (get, find, count, aggregate)")
		}
	}
	if reads > 0 && writes > 0 {
		return false, Invalid("batch cannot mix reads and writes")
	}
	return reads > 0, nil
}

// QueryKind names the work an operation does: a batch of only reads is a
// "read_batch", with read permissions and query deadlines.
func QueryKind(op string, r Request) string {
	if op == "query" || isRelationalRead(op) || (op == "find" || op == "aggregate") && (r.Pipeline != nil || hasRelationalInput(r) || r.Relation != nil) {
		return "read_batch"
	}
	if op == "batch" {
		if reads, _ := batchReads(r); reads {
			return "read_batch"
		}
	}
	return op
}
func isRecordWrite(op string) bool {
	switch op {
	case "insert", "update", "delete", "upsert", "batch":
		return true
	}
	return false
}
func isWrite(op string) bool {
	switch op {
	case "query", "collections_list", "collection_describe", "indexes_list", "get", "find", "count", "aggregate", "explain", opRelatedRead, opJoinedPage, opJoinedAggregate:
		return false
	}
	return true
}
func execute(tx transaction, op string, r Request, cursorKey []byte) (any, error) {
	if r.ComputedCollection != nil && op != "collection_create" {
		return nil, Invalid("computedCollection is supported by collection_create")
	}
	if r.Diagnostics && op != "count" && op != "aggregate" && op != "batch" {
		return nil, Invalid("diagnostics is supported by count, aggregate and read batches")
	}
	r.diag.snapshotted()
	if op == "collections_list" {
		return tx.collections()
	}
	if op == "batch" {
		reads, e := batchReads(r)
		if e != nil {
			return nil, e
		}
		if reads {
			return executeReads(tx, r, cursorKey)
		}
		if r.Diagnostics {
			return nil, Invalid("diagnostics is supported by count, aggregate and read batches")
		}
		out := []any{}
		total := 0
		for _, o := range r.Operations {
			if o.Request.TimeoutMS != 0 {
				return nil, Invalid("batch operations do not accept timeoutMs; set it on the batch")
			}
			if o.Request.Database != "" && o.Request.Database != r.Database {
				return nil, Invalid("batch cannot span databases")
			}
			v, e := execute(tx, o.Op, o.Request, cursorKey)
			if e != nil {
				return nil, e
			}
			result := v.(map[string]any)
			total += result["affected"].(int)
			if total > MaxRecords {
				return nil, fail("resource_limit", "batch affects more than 1000 records")
			}
			out = append(out, v)
		}
		return map[string]any{"results": out, "affected": total}, nil
	}
	if op == "find" || op == "aggregate" {
		planned, e := planCoreRead(op, r)
		if e != nil {
			return nil, e
		}
		if r.Pipeline != nil {
			return executePipelineRead(tx, op, r, cursorKey)
		}
		op = planned
	}
	if op == "query" {
		return executeQuery(tx, r)
	}
	if op == "collection_create" {
		var c Collection
		var e error
		if r.ComputedCollection == nil {
			c, e = newCollection(r)
		} else {
			c, e = newComputedCollection(tx, r)
		}
		if e != nil {
			return nil, e
		}
		if old, e := tx.collection(c.Name); e == nil {
			c.Version = old.Version
			c.Indexes = old.Indexes
			if equalJSON(c, old) {
				return old, nil
			}
			return nil, fail("schema_conflict", "collection already exists with a different schema")
		} else {
			var ee *Error
			if !errors.As(e, &ee) || ee.Code != "not_found" {
				return nil, e
			}
		}
		return c, tx.createCollection(c)
	}
	if op == opJoinedAggregate && len(r.Branches) > 0 {
		return executeJoinedAggregate(tx, Collection{}, r)
	}
	if e := nameOK(r.Collection); e != nil {
		return nil, e
	}
	c, e := tx.collection(r.Collection)
	if e != nil {
		return nil, e
	}
	switch op {
	case "collection_describe":
		out := cloneCollection(c)
		if c.onlineComputed() {
			inner := tx
			if cached, ok := inner.(cachedSchemaTx); ok {
				inner = cached.transaction
			}
			if nativeTx, ok := inner.(*aptevaTx); ok {
				out.ComputedBuild, e = nativeTx.describeComputedBuild(c)
				if e != nil {
					return nil, e
				}
			}
		}
		return out, nil
	case "collection_drop":
		if !r.Confirm {
			return nil, Invalid("confirm=true is required")
		}
		return map[string]any{"deleted": true}, tx.dropCollection(c)
	case "indexes_list":
		return cloneCollection(c).Indexes, nil
	case "index_create":
		if e := validateIndex(c, r.Index); e != nil {
			return nil, e
		}
		for _, i := range c.Indexes {
			if i.Name == r.Index.Name {
				if equalJSON(i, *r.Index) {
					return i, nil
				}
				return nil, fail("schema_conflict", "index name already exists")
			}
		}
		if len(c.Indexes) >= 16 {
			return nil, fail("resource_limit", "at most 16 secondary indexes")
		}
		return r.Index, tx.createIndex(c, *r.Index)
	case "index_drop":
		if !r.Confirm {
			return nil, Invalid("confirm=true is required")
		}
		if e := nameOK(r.Name); e != nil {
			return nil, e
		}
		if r.Name == "primary" {
			return nil, Invalid("primary index cannot be dropped")
		}
		return map[string]any{"deleted": true}, tx.dropIndex(c, r.Name)
	case "get":
		if len(r.Key) != len(c.PrimaryKey) {
			return nil, Invalid("key must contain exactly the primary key fields")
		}
		pk, e := primary(c, r.Key)
		if e != nil {
			return nil, e
		}
		v, e := tx.get(c, pk)
		return map[string]any{"found": v != nil, "record": v}, e
	case "find", "explain":
		if e := validateQuery(c, &r.Query); e != nil {
			return nil, e
		}
		exists, e := prepareExists(tx, c, r.Where)
		if e != nil {
			return nil, e
		}
		if op == "explain" {
			out, e := tx.explain(c, r.Query)
			if plan, ok := out.(map[string]any); ok {
				plan["executed"] = false
				plan["note"] = "Planned find access; nothing ran. Use count with diagnostics:true for what a count actually did."
			}
			return out, e
		}
		if len(r.Buckets) > 0 {
			return nil, Invalid("find does not accept buckets")
		}
		if len(r.Lookups) > 0 {
			for _, l := range r.Lookups {
				if !lookupLocalIsStored(l) || len(r.Select) > 0 && !contains(r.Select, l.LocalField) {
					return nil, Invalid("lookup %s needs localField %s as a stored, selected field", l.As, l.LocalField)
				}
			}
			if e := prepareAnalytics(tx, c, &r); e != nil {
				return nil, e
			}
		}
		q := r.Query
		if q.Cursor != "" {
			after, e := afterCursor(c, &q, cursorKey)
			if e != nil {
				return nil, e
			}
			q.Where = and(q.Where, after)
		}
		rows, e := tx.find(c, q, r.Offset+q.Limit+1)
		if e == nil {
			e = exists.failure()
		}
		if e != nil {
			return nil, e
		}
		if r.Offset > 0 {
			rows = rows[min(r.Offset, len(rows)):]
		}
		out, e := page(c, r.Query, rows, cursorKey)
		if e != nil {
			return nil, e
		}
		if r.Count {
			v, e := execute(tx, "count", Request{Collection: r.Collection, Query: Query{Where: r.Where, RequireIndex: r.RequireIndex}}, cursorKey)
			if e != nil {
				return nil, e
			}
			out.(map[string]any)["total"] = v.(map[string]any)["count"]
		}
		if r.analytics == nil {
			return out, nil
		}
		records := out.(map[string]any)["records"].([]Record)
		if e := r.analytics.attach(records); e != nil {
			return nil, e
		}
		if len(marshal(records)) > MaxBytes {
			return nil, fail("resource_limit", "records with lookups exceed 4 MiB; select fewer lookup fields or lower limit")
		}
		return out, nil
	case "count":
		if r.Diagnostics && r.diag == nil {
			r.diag = &countDiagnostics{} // inside a read batch, which shares one queue and snapshot
		}
		r.Metrics = []Metric{{Name: "count", Op: "count"}}
		r.GroupBy = nil
		r.OrderBy = nil
		r.Limit = 1
		fallthrough
	case "aggregate":
		if r.Diagnostics && r.diag == nil {
			r.diag = &countDiagnostics{}
		}
		view := c
		if needsAnalytics(r) {
			if e := prepareAnalytics(tx, c, &r); e != nil {
				return nil, e
			}
			view = r.analytics.view
		}
		outSchema, e := validateAggregate(view, &r)
		if e != nil {
			return nil, e
		}
		if e := validateDerived(outSchema, r.Derived); e != nil {
			return nil, e
		}
		if r.analytics != nil {
			r.analytics.finish(c, r)
		}
		exists, e := prepareExists(tx, c, r.Where)
		if e != nil {
			return nil, e
		}
		r.diag.begin()
		rows, e := tx.aggregate(c, r, outSchema)
		r.diag.end()
		if e == nil {
			e = exists.failure()
		}
		if e != nil {
			return nil, e
		}
		if op == "count" {
			out := map[string]any{"count": rows[0]["count"]}
			if r.diag != nil {
				out["diagnostics"] = r.diag.report(tx, c, r.Query, exists)
			}
			return out, nil
		}
		result, err := finishAggregate(rows, r.Limit, r.Derived)
		if err == nil && r.diag != nil {
			result.(map[string]any)["diagnostics"] = r.diag.report(tx, c, r.Query, exists)
		}
		return result, err

	case "insert", "upsert", "update", "delete":
		return mutate(tx, c, op, r)
	case opRelatedRead:
		return executeRelatedRead(tx, c, r, cursorKey)
	case opJoinedPage:
		return executeJoinedPage(tx, c, r, cursorKey)
	case opJoinedAggregate:
		return executeJoinedAggregate(tx, c, r)
	default:
		return nil, Invalid("unknown operation %s", op)
	}
}
func mutate(tx transaction, c Collection, op string, r Request) (any, error) {
	if c.ComputedCollection != nil {
		return nil, fail("read_only", "computed collections are maintained by their source")
	}
	if r.IfVersion < 0 {
		return nil, Invalid("ifVersion must be positive")
	}
	keys := make([]Record, 0, len(r.Records))
	now := time.Now().UTC().Truncate(time.Microsecond).Format("2006-01-02T15:04:05.000000Z")
	if op == "insert" || op == "upsert" {
		if len(r.Records) == 0 || len(r.Records) > MaxRecords {
			return nil, Invalid("records requires 1–1000 records")
		}
		for _, input := range r.Records {
			row := input
			var old Record
			lookedUp := "" // primary key already read in this transaction
			if op == "upsert" && r.ConflictIndex != "" {
				var ix *Index
				for _, idx := range c.Indexes {
					if idx.Name == r.ConflictIndex {
						x := idx
						ix = &x
					}
				}
				if ix == nil || !ix.Unique {
					return nil, Invalid("conflictIndex must name a unique index")
				}
				fs := []Filter{}
				for _, o := range ix.Fields {
					f, _ := c.field(o.Field)
					f.Nullable = false
					v, e := normalize(f, row[o.Field])
					if e != nil {
						return nil, e
					}
					fs = append(fs, Filter{Field: o.Field, Op: "eq", Value: v})
				}
				found, e := tx.find(c, Query{Where: &Filter{And: fs}}, 2)
				if e != nil {
					return nil, e
				}
				if len(found) > 0 {
					old = found[0]
				}
			} else if op == "upsert" {
				if _, e := primary(c, row); e == nil {
					pk, _ := primary(c, row)
					old, e = tx.get(c, pk)
					if e != nil {
						return nil, e
					}
					lookedUp = pk
				}
			}
			if old != nil {
				merged := Record{}
				for _, f := range c.Fields {
					merged[f.Name] = old[f.Name]
				}
				for k, v := range row {
					if c.isPK(k) {
						f, _ := c.field(k)
						// The stored key is normalized; an equal key may be spelled differently.
						key, e := normalize(f, v)
						if e != nil {
							return nil, e
						}
						if !equalJSON(key, old[k]) {
							return nil, Invalid("primary key cannot change")
						}
					}
					merged[k] = v
				}
				row = merged
			} else if _, supplied := row["id"]; len(c.PrimaryKey) == 1 && c.PrimaryKey[0] == "id" && !supplied {
				f, _ := c.field("id")
				if f.Type == "text" {
					copy := make(Record, len(row)+1)
					for k, v := range row {
						copy[k] = v
					}
					row = copy
					row["id"] = uuid.NewString()
				}
			}
			row, e := normalizeRecord(c, row)
			if e != nil {
				return nil, e
			}
			pk, e := primaryNormalized(c, row)
			if e != nil {
				return nil, e
			}
			if op == "upsert" && old == nil && pk != lookedUp {
				existing, e := tx.get(c, pk)
				if e != nil {
					return nil, e
				}
				if existing != nil {
					return nil, fail("unique_conflict", "primary key already exists")
				}
			}
			stamp(row, old, now)
			if op == "insert" {
				e = tx.insert(c, pk, row)
			} else {
				e = tx.put(c, pk, row)
			}
			if e != nil {
				return nil, e
			}
			keys = append(keys, keyOf(c, row))
		}
	} else {
		if r.Cursor != "" || len(r.OrderBy) > 0 || r.Limit != 0 || len(r.Select) > 0 {
			return nil, Invalid("mutations do not accept pagination, ordering or projection")
		}
		if len(r.Key) > 0 {
			if r.All || len(r.Key) != len(c.PrimaryKey) {
				return nil, Invalid("key must contain exactly the primary key fields and cannot be combined with all")
			}
			filters := []Filter{}
			for _, p := range c.PrimaryKey {
				if _, ok := r.Key[p]; !ok {
					return nil, Invalid("key must contain exactly the primary key fields and cannot be combined with all")
				}
				filters = append(filters, Filter{Field: p, Op: "eq", Value: r.Key[p]})
			}
			// A where with a key is a guard: the record must also match it. A
			// failed guard reads like an absent record (affected 0, or
			// version_conflict with ifVersion), in the same write transaction.
			if r.Where != nil {
				filters = append(filters, *r.Where)
			}
			r.Where = &Filter{And: filters}
		}
		if r.Where == nil && !r.All {
			return nil, Invalid("where, key or all=true is required")
		}
		if r.Where != nil && r.All {
			return nil, Invalid("all and where cannot be combined")
		}
		if hasExists(r.Where) {
			return nil, Invalid("update and delete cannot use exists")
		}
		n := 0
		if e := validateFilter(c, r.Where, 0, &n); e != nil {
			return nil, e
		}
		if r.MaxAffected == 0 {
			r.MaxAffected = 1
		}
		if r.MaxAffected < 1 || r.MaxAffected > MaxRecords {
			return nil, Invalid("maxAffected must be 1–1000")
		}
		if r.IfVersion != 0 && len(r.Key) == 0 {
			return nil, Invalid("ifVersion requires an exact key")
		}
		if op == "update" && len(r.Set)+len(r.Increment) == 0 {
			return nil, Invalid("set or increment is required")
		}
		for k := range r.Set {
			if c.isPK(k) || len(k) == 0 || k[0] == '_' {
				return nil, Invalid("cannot modify primary key or metadata")
			}
			if _, e := c.field(k); e != nil {
				return nil, e
			}
			if _, ok := r.Increment[k]; ok {
				return nil, Invalid("set and increment overlap")
			}
		}
		for k, v := range r.Increment {
			f, e := c.field(k)
			if e != nil {
				return nil, e
			}
			if c.isPK(k) || k[0] == '_' || (f.Type != "integer" && f.Type != "number") {
				return nil, Invalid("increment requires a mutable numeric field")
			}
			f.Nullable = false
			nv, e := normalize(f, v)
			if e != nil {
				return nil, e
			}
			r.Increment[k] = nv
		}
		rows, e := tx.find(c, r.Query, r.MaxAffected+1)
		if e != nil {
			return nil, e
		}
		if len(rows) > r.MaxAffected {
			return nil, fail("resource_limit", "mutation exceeds maxAffected; no records changed")
		}
		if r.IfVersion > 0 && len(rows) == 0 {
			return nil, fail("version_conflict", "record is absent")
		}
		for _, old := range rows {
			pk, _ := primary(c, old)
			if r.IfVersion > 0 && old["_version"] != strconv.FormatInt(r.IfVersion, 10) {
				return nil, fail("version_conflict", "record version changed")
			}
			if op == "delete" {
				if e := tx.remove(c, pk); e != nil {
					return nil, e
				}
			} else {
				v := Record{}
				for _, f := range c.Fields {
					v[f.Name] = old[f.Name]
				}
				for k, x := range r.Set {
					v[k] = x
				}
				for k, x := range r.Increment {
					f, _ := c.field(k)
					if v[k] == nil {
						return nil, Invalid("cannot increment null")
					}
					if f.Type == "integer" {
						a, _ := strconv.ParseInt(v[k].(string), 10, 64)
						b, _ := strconv.ParseInt(x.(string), 10, 64)
						if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
							return nil, Invalid("integer overflow")
						}
						v[k] = strconv.FormatInt(a+b, 10)
					} else {
						v[k] = number(v[k]) + number(x)
					}
				}
				v, e := normalizeRecord(c, v)
				if e != nil {
					return nil, e
				}
				stamp(v, old, now)
				if e = tx.put(c, pk, v); e != nil {
					return nil, e
				}
			}
			keys = append(keys, keyOf(c, old))
		}
	}
	return map[string]any{"affected": len(keys), "keys": keys}, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func stamp(r, old Record, now string) {
	r["_created_at"] = now
	r["_updated_at"] = now
	r["_version"] = "1"
	if old != nil {
		r["_created_at"] = old["_created_at"]
		v, _ := strconv.ParseInt(old["_version"].(string), 10, 64)
		r["_version"] = fmt.Sprint(v + 1)
	}
}
