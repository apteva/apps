package history

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/apteva/apps/mcp/instances/internal/monitor"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const DefaultBudget = int64(512 << 20)
const pruneInterval = time.Minute

// Collector batches are merged in memory and committed together. Readers see
// pending data (status/latest overlay, flush before history and incidents);
// a crash loses at most one interval of already-sampled history.
const flushInterval = 10 * time.Second
const maxPendingPoints = 4096

// Open incidents are re-exported on every poll with all recordings. Their
// summary follows each flush; the large detail blob is rewritten at most this
// often, and always when the incident closes.
const detailInterval = time.Minute

type Status struct {
	BudgetEvictions  int64  `json:"budget_evictions"`
	Enabled          bool   `json:"enabled"`
	State            string `json:"state"`
	Version          string `json:"version,omitempty"`
	Error            string `json:"error,omitempty"`
	LastSeen         int64  `json:"last_seen,omitempty"`
	LastPoint        int64  `json:"last_point,omitempty"`
	DetailEvicted    int64  `json:"detail_evicted"`
	BudgetBytes      int64  `json:"budget_bytes"`
	StorageBytes     int64  `json:"storage_bytes"`
	SampleIntervalMS int    `json:"sample_interval_ms"`
}
type Store struct {
	DB            *sql.DB
	mu            sync.Mutex
	budget        int64
	lastPrune     time.Time
	lastFlush     time.Time
	pending       map[int64]*pendingHost
	pendingPoints int
	detailWritten map[string]time.Time
}
type pointKey struct{ step, ts int64 }
type pendingHost struct {
	points    map[pointKey]monitor.Point
	incidents map[string]monitor.Incident
	version   string
	latest    *monitor.Metrics
	lastSeen  int64
	lastPoint int64
}

func OpenStore(path string, budget int64) (*Store, error) {
	if budget < 4<<20 {
		return nil, errors.New("monitoring budget must be at least 4MiB")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{DB: db, budget: budget, pending: map[int64]*pendingHost{}, detailWritten: map[string]time.Time{}, lastFlush: time.Now()}
	// Reserve 1/8 of the budget for the WAL. The single connection never holds a
	// reader open across a checkpoint, so auto-checkpoints keep the WAL near
	// 1MiB and journal_size_limit truncates it back after a large transaction.
	// synchronous=NORMAL drops the per-commit fsync; WAL stays crash-consistent.
	for _, stmt := range []string{
		"PRAGMA busy_timeout=5000", "PRAGMA page_size=4096", "PRAGMA auto_vacuum=INCREMENTAL", "PRAGMA journal_mode=WAL", "PRAGMA synchronous=NORMAL", "PRAGMA wal_autocheckpoint=256",
		fmt.Sprintf("PRAGMA journal_size_limit=%d", budget/8),
		fmt.Sprintf("PRAGMA max_page_count=%d", budget*7/8/4096),
		`CREATE TABLE IF NOT EXISTS metadata(key TEXT PRIMARY KEY,value INTEGER NOT NULL)`,
		`INSERT OR IGNORE INTO metadata(key,value) VALUES('budget_evictions',0)`,
		`CREATE TABLE IF NOT EXISTS hosts(id INTEGER PRIMARY KEY,enabled INTEGER NOT NULL DEFAULT 1,state TEXT NOT NULL DEFAULT 'pending',version TEXT NOT NULL DEFAULT '',error TEXT NOT NULL DEFAULT '',last_seen INTEGER NOT NULL DEFAULT 0,last_point INTEGER NOT NULL DEFAULT 0,evicted INTEGER NOT NULL DEFAULT 0,latest TEXT)`,
		`CREATE TABLE IF NOT EXISTS points(host INTEGER NOT NULL,step INTEGER NOT NULL,ts INTEGER NOT NULL,data TEXT NOT NULL,PRIMARY KEY(host,step,ts)) WITHOUT ROWID`,
		`CREATE INDEX IF NOT EXISTS points_age ON points(step,ts)`,
		`CREATE TABLE IF NOT EXISTS incidents(host INTEGER NOT NULL,id TEXT NOT NULL,start INTEGER NOT NULL,updated INTEGER NOT NULL,data TEXT NOT NULL,detail BLOB,PRIMARY KEY(host,id)) WITHOUT ROWID`,
		`CREATE INDEX IF NOT EXISTS incidents_age ON incidents(updated)`,
		`CREATE INDEX IF NOT EXISTS incidents_host_start ON incidents(host,start DESC,id)`,
		`CREATE INDEX IF NOT EXISTS incidents_detail_budget ON incidents(updated DESC,host,id,length(detail)) WHERE detail IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS incidents_host_detail ON incidents(host,updated,id) WHERE detail IS NOT NULL`,
		`INSERT OR IGNORE INTO metadata(key,value) VALUES('detail_bytes',0)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := initDetailCounters(db); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Retained detail bytes are tracked per host (hosts.detail_bytes) and for the
// installation (metadata 'detail_bytes') by triggers, so every path that writes,
// replaces, evicts or deletes detail — including raw maintenance statements and
// rolled-back transactions — keeps the counters exact without application
// bookkeeping. Budget checks read two counters instead of scanning incidents.
var detailCounterTriggers = []string{
	`CREATE TRIGGER IF NOT EXISTS incidents_detail_insert AFTER INSERT ON incidents WHEN NEW.detail IS NOT NULL BEGIN
		UPDATE hosts SET detail_bytes=detail_bytes+length(NEW.detail) WHERE id=NEW.host;
		UPDATE metadata SET value=value+length(NEW.detail) WHERE key='detail_bytes';
	END`,
	`CREATE TRIGGER IF NOT EXISTS incidents_detail_update AFTER UPDATE OF detail ON incidents WHEN coalesce(length(NEW.detail),0)<>coalesce(length(OLD.detail),0) BEGIN
		UPDATE hosts SET detail_bytes=detail_bytes+coalesce(length(NEW.detail),0)-coalesce(length(OLD.detail),0) WHERE id=NEW.host;
		UPDATE metadata SET value=value+coalesce(length(NEW.detail),0)-coalesce(length(OLD.detail),0) WHERE key='detail_bytes';
	END`,
	`CREATE TRIGGER IF NOT EXISTS incidents_detail_delete AFTER DELETE ON incidents WHEN OLD.detail IS NOT NULL BEGIN
		UPDATE hosts SET detail_bytes=detail_bytes-length(OLD.detail) WHERE id=OLD.host;
		UPDATE metadata SET value=value-length(OLD.detail) WHERE key='detail_bytes';
	END`,
}

// Adds the counter column on upgrade, installs the triggers and reconciles the
// counters once per open. length() of a blob is read from the row header, so this
// reads no blob pages. Runs atomically with trigger installation.
func initDetailCounters(db *sql.DB) error {
	var hasColumn bool
	if err := db.QueryRow(`SELECT count(*)>0 FROM pragma_table_info('hosts') WHERE name='detail_bytes'`).Scan(&hasColumn); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmts := []string{}
	if !hasColumn {
		stmts = append(stmts, `ALTER TABLE hosts ADD COLUMN detail_bytes INTEGER NOT NULL DEFAULT 0`)
	}
	stmts = append(stmts, detailCounterTriggers...)
	stmts = append(stmts,
		`UPDATE hosts SET detail_bytes=(SELECT coalesce(sum(length(detail)),0) FROM incidents INDEXED BY incidents_host_detail WHERE host=hosts.id AND detail IS NOT NULL)`,
		`UPDATE metadata SET value=(SELECT coalesce(sum(length(detail)),0) FROM incidents WHERE detail IS NOT NULL) WHERE key='detail_bytes'`,
	)
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *Store) Close() error {
	s.mu.Lock()
	err := s.flushLocked(time.Now())
	s.mu.Unlock()
	if closeErr := s.DB.Close(); err == nil {
		err = closeErr
	}
	return err
}

// Flush commits pending collector data immediately.
func (s *Store) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flushLocked(time.Now())
}
func (s *Store) EnsureHost(id int64) error {
	_, err := s.DB.Exec(`INSERT OR IGNORE INTO hosts(id) VALUES(?)`, id)
	return err
}
func (s *Store) Status(id int64) (Status, error) {
	out := Status{Enabled: true, State: "pending", BudgetBytes: s.budget, SampleIntervalMS: 250}
	err := s.DB.QueryRow(`SELECT enabled,state,version,error,last_seen,last_point,evicted FROM hosts WHERE id=?`, id).Scan(&out.Enabled, &out.State, &out.Version, &out.Error, &out.LastSeen, &out.LastPoint, &out.DetailEvicted)
	if err == sql.ErrNoRows {
		err = nil
	}
	s.mu.Lock()
	if p := s.pending[id]; p != nil && out.Enabled {
		out.State, out.Version, out.Error, out.LastSeen, out.LastPoint = "running", p.version, "", p.lastSeen, p.lastPoint
	}
	s.mu.Unlock()
	var pages, size int64
	s.DB.QueryRow("PRAGMA page_count").Scan(&pages)
	s.DB.QueryRow("PRAGMA page_size").Scan(&size)
	out.StorageBytes = pages * size
	s.DB.QueryRow("SELECT value FROM metadata WHERE key='budget_evictions'").Scan(&out.BudgetEvictions)
	if out.Enabled && out.LastSeen > 0 && time.Now().UnixMilli()-out.LastSeen > 30000 {
		out.State = "stale"
	}
	if !out.Enabled {
		out.State = "disabled"
	}
	return out, err
}
func (s *Store) SetState(id int64, state, version, message string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.flushHostLocked(id, time.Now()); err != nil {
		return err
	}
	if err := s.EnsureHost(id); err != nil {
		return err
	}
	_, err := s.DB.Exec(`UPDATE hosts SET state=?,version=?,error=? WHERE id=?`, state, version, message, id)
	return err
}
func (s *Store) SetEnabled(id int64, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !enabled {
		s.dropPendingLocked(id)
	} else if err := s.flushHostLocked(id, time.Now()); err != nil {
		return err
	}
	if err := s.EnsureHost(id); err != nil {
		return err
	}
	state := "pending"
	if !enabled {
		state = "disabled"
	}
	_, err := s.DB.Exec(`UPDATE hosts SET enabled=?,state=?,error='' WHERE id=?`, enabled, state, id)
	return err
}
func (s *Store) Latest(id int64) (*monitor.Metrics, error) {
	s.mu.Lock()
	if p := s.pending[id]; p != nil && p.latest != nil {
		latest := *p.latest
		s.mu.Unlock()
		return &latest, nil
	}
	s.mu.Unlock()
	var text sql.NullString
	if err := s.DB.QueryRow(`SELECT latest FROM hosts WHERE id=?`, id).Scan(&text); err != nil {
		return nil, err
	}
	if !text.Valid {
		return nil, nil
	}
	var out monitor.Metrics
	if err := json.Unmarshal([]byte(text.String), &out); err != nil {
		return nil, err
	}
	return &out, nil
}
func (s *Store) Ingest(id int64, b monitor.Batch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(b.Points) > 120 || len(b.Incidents) > 50 {
		return errors.New("collector batch exceeds limits")
	}
	if b.Version != monitor.CollectorVersion {
		return fmt.Errorf("collector version mismatch: %s", b.Version)
	}
	if err := monitor.ValidateMetrics(b.Latest); err != nil {
		return err
	}
	if err := s.bufferLocked(id, b); err != nil {
		return err
	}
	now := time.Now()
	if now.Sub(s.lastFlush) >= flushInterval || s.pendingPoints >= maxPendingPoints {
		return s.flushLocked(now)
	}
	return nil
}

// Validates a batch and merges it into the host's pending aggregates without
// touching the database beyond one read when the host has nothing pending.
func (s *Store) bufferLocked(id int64, b monitor.Batch) error {
	p := s.pending[id]
	if p == nil {
		if err := s.EnsureHost(id); err != nil {
			return err
		}
		var enabled bool
		var last int64
		if err := s.DB.QueryRow(`SELECT enabled,last_point FROM hosts WHERE id=?`, id).Scan(&enabled, &last); err != nil {
			return err
		}
		if !enabled {
			return nil
		}
		p = &pendingHost{points: map[pointKey]monitor.Point{}, incidents: map[string]monitor.Incident{}, lastPoint: last}
	}
	now := time.Now()
	newLast := p.lastPoint
	merged := map[pointKey]monitor.Point{}
	for _, point := range b.Points {
		if point.Time <= p.lastPoint {
			continue
		}
		if point.Step != 1000 || point.Time%1000 != 0 || point.ObservedMS < 1 || point.ObservedMS > 1000 || point.Samples < 1 || point.Time > now.Add(5*time.Minute).UnixMilli() {
			return errors.New("invalid collector point or host clock")
		}
		// Advance past expired spool entries too, otherwise reconnect repeatedly
		// imports the same old batch. Older readings may still fit coarser tiers.
		if point.Time > newLast {
			newLast = point.Time
		}
		for _, tier := range monitor.Tiers {
			if point.Time < now.Add(-tier.Retention).UnixMilli()/tier.Step*tier.Step {
				continue
			}
			key := pointKey{tier.Step, point.Time / tier.Step * tier.Step}
			agg, ok := merged[key]
			if !ok {
				agg, ok = p.points[key]
			}
			if !ok {
				agg = monitor.Point{Time: key.ts, Step: key.step}
			}
			agg.Merge(point)
			merged[key] = agg
		}
	}
	// The whole batch is validated before any of it becomes pending.
	for key, agg := range merged {
		if _, ok := p.points[key]; !ok {
			s.pendingPoints++
		}
		p.points[key] = agg
	}
	for _, ev := range b.Incidents {
		if len(ev.Recordings) > 3000 || ev.Start > now.Add(5*time.Minute).UnixMilli() || ev.Start < now.Add(-30*24*time.Hour).UnixMilli() {
			continue
		}
		if old, ok := p.incidents[ev.ID]; ok && old.Updated >= ev.Updated {
			continue
		}
		p.incidents[ev.ID] = ev
	}
	latest := *b.Latest
	sampleTime, _ := time.Parse(time.RFC3339Nano, b.Latest.Timestamp)
	p.version, p.latest, p.lastSeen, p.lastPoint = b.Version, &latest, sampleTime.UnixMilli(), newLast
	s.pending[id] = p
	return nil
}
func (s *Store) dropPendingLocked(id int64) {
	if p := s.pending[id]; p != nil {
		s.pendingPoints -= len(p.points)
		delete(s.pending, id)
	}
}
func (s *Store) flushLocked(now time.Time) error {
	s.lastFlush = now
	var first error
	for id := range s.pending {
		if err := s.flushHostLocked(id, now); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Pending data that cannot be committed is dropped after the bounded budget
// retries, like a rejected batch was before buffering; it never accumulates.
func (s *Store) flushHostLocked(id int64, now time.Time) error {
	p := s.pending[id]
	if p == nil {
		return nil
	}
	s.dropPendingLocked(id)
	// Maintenance is shared by all hosts, not repeated for every flush. Bound
	// catch-up work; SQLite's page cap and the full-database retry below enforce
	// the physical budget even between scheduled passes.
	if s.lastPrune.IsZero() || now.Sub(s.lastPrune) >= pruneInterval {
		if err := s.pruneLocked(now, false); err != nil {
			return err
		}
		s.lastPrune = now
	}
	err := s.commitLocked(id, p, now)
	for retry := 0; err != nil && strings.Contains(strings.ToLower(err.Error()), "full") && retry < 3; retry++ {
		// Reclaim old incident detail first; preserve its summary and rollup peaks.
		n, evictErr := s.execSelected(`SELECT host,id FROM incidents INDEXED BY incidents_detail_budget WHERE detail IS NOT NULL ORDER BY updated LIMIT 16`, `UPDATE incidents SET detail=NULL WHERE host=? AND id=?`, 2)
		if evictErr != nil {
			return err
		}
		if n == 0 {
			// Prefer the finest tier, with an indexed age range rather than a
			// CASE sort or a tuple-IN DELETE that scans retained payload pages.
			for _, tier := range monitor.Tiers {
				n, evictErr = s.deletePoints(`SELECT host,step,ts FROM points WHERE step=? ORDER BY ts LIMIT 1000`, tier.Step)
				if evictErr != nil {
					return err
				}
				if n > 0 {
					break
				}
			}
		}
		if n == 0 {
			return err
		}
		s.DB.Exec(`UPDATE metadata SET value=value+? WHERE key='budget_evictions'`, n)
		s.DB.Exec("PRAGMA incremental_vacuum(1000)")
		err = s.commitLocked(id, p, now)
	}
	return err
}
func (s *Store) commitLocked(id int64, p *pendingHost, now time.Time) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var enabled bool
	if err := tx.QueryRow(`SELECT enabled FROM hosts WHERE id=?`, id).Scan(&enabled); err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	for key, delta := range p.points {
		agg := monitor.Point{Time: key.ts, Step: key.step}
		var data string
		err := tx.QueryRow(`SELECT data FROM points WHERE host=? AND step=? AND ts=?`, id, key.step, key.ts).Scan(&data)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil {
			if err := json.Unmarshal([]byte(data), &agg); err != nil {
				return err
			}
		}
		agg.Merge(delta)
		encoded, err := json.Marshal(agg)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO points(host,step,ts,data) VALUES(?,?,?,?) ON CONFLICT(host,step,ts) DO UPDATE SET data=excluded.data`, id, key.step, key.ts, string(encoded)); err != nil {
			return err
		}
	}
	written := []string{}
	for _, ev := range p.incidents {
		var detail []byte
		key := fmt.Sprintf("%d/%s", id, ev.ID)
		if len(ev.Recordings) > 0 && (ev.End != 0 || now.Sub(s.detailWritten[key]) >= detailInterval) {
			detail, err = monitor.Encode(ev.Recordings)
			if err != nil {
				return err
			}
			written = append(written, key)
		}
		ev.Recordings = nil
		data, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO incidents(host,id,start,updated,data,detail) VALUES(?,?,?,?,?,?) ON CONFLICT(host,id) DO UPDATE SET updated=excluded.updated,data=excluded.data,detail=COALESCE(excluded.detail,incidents.detail) WHERE excluded.updated>incidents.updated`, id, ev.ID, ev.Start, ev.Updated, string(data), detail); err != nil {
			return err
		}
	}
	if len(p.incidents) > 0 {
		// Incident limits are enforced when incidents change, independently of
		// the scheduled history sweep. The host/start index avoids payload scans.
		if _, err := tx.Exec(`DELETE FROM incidents WHERE host=? AND id IN (SELECT id FROM incidents WHERE host=? ORDER BY start DESC,id LIMIT 50 OFFSET 200)`, id, id); err != nil {
			return err
		}
		// O(1) counter checks; eviction reads only a few index entries, and only
		// when this commit pushed a budget over.
		if err := s.enforceDetailBudget(tx, id); err != nil {
			return err
		}
	}
	latest, err := json.Marshal(p.latest)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE hosts SET state='running',version=?,error='',latest=?,last_seen=?,last_point=? WHERE id=?`, p.version, string(latest), p.lastSeen, p.lastPoint, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, key := range written {
		s.detailWritten[key] = now
	}
	if len(s.detailWritten) > 1024 {
		for key, at := range s.detailWritten {
			if now.Sub(at) > 2*detailInterval {
				delete(s.detailWritten, key)
			}
		}
	}
	return nil
}
func (s *Store) Prune(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Explicit maintenance drains expired backlog; routine ingestion uses only
	// one bounded batch per tier and one incident batch per minute.
	return s.pruneLocked(now, true)
}
func (s *Store) pruneLocked(now time.Time, drain bool) error {
	for _, tier := range monitor.Tiers {
		for {
			n, err := s.deletePoints(`SELECT host,step,ts FROM points WHERE step=? AND ts<? ORDER BY ts LIMIT 1000`, tier.Step, now.Add(-tier.Retention).UnixMilli()/tier.Step*tier.Step)
			if err != nil {
				return err
			}
			if n < 1000 || !drain {
				break
			}
		}
	}
	for {
		n, err := s.deleteIncidents(`SELECT host,id FROM incidents WHERE updated<? ORDER BY updated LIMIT 16`, now.Add(-30*24*time.Hour).UnixMilli())
		if err != nil {
			return err
		}
		if n < 16 || !drain {
			break
		}
	}
	// Limit incident metadata as well as bytes: a noisy machine cannot create
	// unbounded rows even when each incident has only a small summary.
	for {
		n, err := s.deleteIncidents(`SELECT host,id FROM (SELECT host,id,ROW_NUMBER() OVER(PARTITION BY host ORDER BY start DESC,id) AS n FROM incidents) WHERE n>200 LIMIT 16`)
		if err != nil {
			return err
		}
		if n < 16 || !drain {
			break
		}
	}
	// Safety net only: commits already enforce the budgets they touch.
	if err := s.enforceDetailBudget(s.DB); err != nil {
		return err
	}
	// Size reclamation avoids a large retained file after expiry. Work is bounded
	// per pass; allocation itself is hard-limited by SQLite max_page_count.
	_, err := s.DB.Exec("PRAGMA incremental_vacuum(128)")
	return err
}

type detailDatabase interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
	Exec(string, ...any) (sql.Result, error)
}

const detailEvictBatch = 16

// Keeps each host within IncidentBudgetBytes and the installation within a
// quarter of the store budget, evicting the oldest detail first (summaries stay).
// With hosts given, only those hosts' limits are checked (a commit); with none,
// every host over its limit is (scheduled maintenance). Checks read the trigger-
// maintained counters; eviction reads small index batches until under budget.
func (s *Store) enforceDetailBudget(db detailDatabase, hosts ...int64) error {
	if len(hosts) == 0 {
		rows, err := db.Query(`SELECT id FROM hosts WHERE detail_bytes>?`, monitor.IncidentBudgetBytes)
		if err != nil {
			return err
		}
		for rows.Next() {
			var h int64
			if err := rows.Scan(&h); err != nil {
				rows.Close()
				return err
			}
			hosts = append(hosts, h)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	for _, h := range hosts {
		for {
			var used int64
			if err := db.QueryRow(`SELECT detail_bytes FROM hosts WHERE id=?`, h).Scan(&used); err != nil && err != sql.ErrNoRows {
				return err
			}
			if used <= monitor.IncidentBudgetBytes {
				break
			}
			n, err := evictOldestDetails(db, used-monitor.IncidentBudgetBytes, `SELECT host,id,length(detail) FROM incidents INDEXED BY incidents_host_detail WHERE host=? AND detail IS NOT NULL ORDER BY updated,id LIMIT ?`, h, detailEvictBatch)
			if err != nil || n == 0 {
				return err
			}
		}
	}
	for {
		var total int64
		if err := db.QueryRow(`SELECT value FROM metadata WHERE key='detail_bytes'`).Scan(&total); err != nil {
			return err
		}
		if total <= s.budget/4 {
			return nil
		}
		n, err := evictOldestDetails(db, total-s.budget/4, `SELECT host,id,length(detail) FROM incidents INDEXED BY incidents_detail_budget WHERE detail IS NOT NULL ORDER BY updated,host DESC,id DESC LIMIT ?`, detailEvictBatch)
		if err != nil || n == 0 {
			return err
		}
	}
}

// Evicts details from one batch, oldest first, until at least `over` bytes are
// freed or the batch is exhausted. The triggers update the byte counters.
func evictOldestDetails(db detailDatabase, over int64, query string, args ...any) (int, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return 0, err
	}
	type key struct {
		host, size int64
		id         string
	}
	var batch []key
	for rows.Next() {
		var k key
		if err := rows.Scan(&k.host, &k.id, &k.size); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, k)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	evicted := 0
	for _, k := range batch {
		if over <= 0 {
			break
		}
		if _, err := db.Exec(`UPDATE incidents SET detail=NULL WHERE host=? AND id=?`, k.host, k.id); err != nil {
			return evicted, err
		}
		if _, err := db.Exec(`UPDATE hosts SET evicted=evicted+1 WHERE id=?`, k.host); err != nil {
			return evicted, err
		}
		over -= k.size
		evicted++
	}
	return evicted, nil
}

func (s *Store) deletePoints(query string, args ...any) (int64, error) {
	return s.execSelected(query, `DELETE FROM points WHERE host=? AND step=? AND ts=?`, 3, args...)
}

func (s *Store) deleteIncidents(query string, args ...any) (int64, error) {
	return s.execSelected(query, `DELETE FROM incidents WHERE host=? AND id=?`, 2, args...)
}

// SQLite can scan the entire WITHOUT ROWID table for DELETE ... tuple IN
// (SELECT ...), even if that SELECT returns no keys. Read at most one batch
// from a covering index, then delete by exact primary key in a small transaction.
func (s *Store) execSelected(query, statement string, columns int, args ...any) (int64, error) {
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return 0, err
	}
	var keys [][]any
	for rows.Next() {
		key := make([]any, columns)
		into := make([]any, columns)
		for i := range key {
			into[i] = &key[i]
		}
		if err = rows.Scan(into...); err != nil {
			rows.Close()
			return 0, err
		}
		keys = append(keys, key)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(keys) == 0 {
		return 0, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(statement)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	var removed int64
	for _, key := range keys {
		result, err := stmt.Exec(key...)
		if err != nil {
			return 0, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		removed += n
	}
	return removed, tx.Commit()
}

type History struct {
	Points     []monitor.Point `json:"points"`
	Resolution string          `json:"resolution"`
	From       int64           `json:"from"`
	To         int64           `json:"to"`
	Oldest     int64           `json:"oldest,omitempty"`
	MaxPoints  int             `json:"max_points"`
	Status     Status          `json:"monitoring"`
}

func (s *Store) History(id int64, from, to int64, resolution string, max int) (History, error) {
	out := History{Points: []monitor.Point{}, From: from, To: to, MaxPoints: max}
	if to <= from || to-from > int64(366*24*time.Hour/time.Millisecond) || max < 1 || max > 3600 {
		return out, errors.New("invalid history range or max_points (1–3600)")
	}
	index := -1
	for i, t := range monitor.Tiers {
		if resolution != "" && resolution != "auto" {
			if t.Name == resolution {
				index = i
				break
			}
		} else if to-from <= int64(t.Retention/time.Millisecond) && int((to+t.Step-1)/t.Step-from/t.Step) <= max {
			index = i
			break
		}
	}
	if index < 0 {
		return out, errors.New("unsupported resolution or range too large for max_points")
	}
	tier := monitor.Tiers[index]
	if int((to+tier.Step-1)/tier.Step-from/tier.Step) > max {
		return out, errors.New("requested resolution exceeds max_points; use auto or a larger interval")
	}
	out.Resolution = tier.Name
	if err := s.Flush(); err != nil {
		return out, err
	}
	out.Status, _ = s.Status(id)
	rows, err := s.DB.Query(`SELECT data FROM points WHERE host=? AND step=? AND ts>=? AND ts<? ORDER BY ts LIMIT ?`, id, tier.Step, from/tier.Step*tier.Step, to, max)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return out, err
		}
		var p monitor.Point
		if err := json.Unmarshal([]byte(data), &p); err != nil {
			return out, err
		}
		out.Points = append(out.Points, p)
	}
	err = rows.Err()
	rows.Close()
	var oldest sql.NullInt64
	s.DB.QueryRow(`SELECT MIN(ts) FROM points WHERE host=? AND step=?`, id, tier.Step).Scan(&oldest)
	if oldest.Valid {
		out.Oldest = oldest.Int64
	}
	return out, err
}
func (s *Store) ListIncidents(id int64, limit int) ([]monitor.Incident, error) {
	if limit < 1 || limit > 200 {
		return nil, errors.New("limit must be 1–200")
	}
	if err := s.Flush(); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT data,detail IS NULL FROM incidents WHERE host=? ORDER BY start DESC LIMIT ?`, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []monitor.Incident{}
	for rows.Next() {
		var data string
		var expired bool
		if err := rows.Scan(&data, &expired); err != nil {
			return nil, err
		}
		var ev monitor.Incident
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return nil, err
		}
		ev.DetailExpired = expired || ev.DetailExpired
		out = append(out, ev)
	}
	return out, rows.Err()
}

// HostIncident is an incident with the host it was recorded on.
type HostIncident struct {
	Host int64 `json:"instance_id"`
	monitor.Incident
}

// RecentIncidentCount counts incidents across every host that started or were
// updated at or after since.
func (s *Store) RecentIncidentCount(since int64) (int, error) {
	if err := s.Flush(); err != nil {
		return 0, err
	}
	var n int
	err := s.DB.QueryRow(`SELECT count(*) FROM incidents WHERE updated>=?`, since).Scan(&n)
	return n, err
}

// RecentIncidents lists incidents across every host that started or were
// updated at or after since, newest first, without their recordings.
func (s *Store) RecentIncidents(since int64, limit int) ([]HostIncident, error) {
	if limit < 1 || limit > 200 {
		return nil, errors.New("limit must be 1–200")
	}
	if err := s.Flush(); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(`SELECT host,data,detail IS NULL FROM incidents WHERE updated>=? ORDER BY start DESC LIMIT ?`, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HostIncident{}
	for rows.Next() {
		var host int64
		var data string
		var expired bool
		if err := rows.Scan(&host, &data, &expired); err != nil {
			return nil, err
		}
		var ev monitor.Incident
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return nil, err
		}
		ev.Recordings = nil
		ev.DetailExpired = expired || ev.DetailExpired
		out = append(out, HostIncident{Host: host, Incident: ev})
	}
	return out, rows.Err()
}
func (s *Store) Incident(id int64, event string) (*monitor.Incident, error) {
	// A detail view always gets the newest recordings, even mid-throttle.
	s.mu.Lock()
	if p := s.pending[id]; p != nil {
		if ev, ok := p.incidents[event]; ok {
			s.mu.Unlock()
			return &ev, nil
		}
	}
	err := s.flushLocked(time.Now())
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var data string
	var detail []byte
	if err := s.DB.QueryRow(`SELECT data,detail FROM incidents WHERE host=? AND id=?`, id, event).Scan(&data, &detail); err != nil {
		return nil, err
	}
	var ev monitor.Incident
	if err := json.Unmarshal([]byte(data), &ev); err != nil {
		return nil, err
	}
	if len(detail) > 0 {
		if err := monitor.Decode(detail, &ev.Recordings); err != nil {
			return nil, err
		}
	} else {
		ev.DetailExpired = true
	}
	return &ev, nil
}
func (s *Store) RemoveHost(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropPendingLocked(id)
	for _, table := range []string{"points", "incidents"} {
		if _, err := s.DB.Exec("DELETE FROM "+table+" WHERE host=?", id); err != nil {
			return err
		}
	}
	_, err := s.DB.Exec(`DELETE FROM hosts WHERE id=?`, id)
	return err
}

// The in-process local sampler is known to have stopped on a sidecar restart.
func (s *Store) CloseOpenIncidents(id int64, now int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.flushHostLocked(id, time.Now()); err != nil {
		return err
	}
	rows, err := s.DB.Query(`SELECT id,data FROM incidents WHERE host=?`, id)
	if err != nil {
		return err
	}
	events := []monitor.Incident{}
	for rows.Next() {
		var key, data string
		if err := rows.Scan(&key, &data); err != nil {
			rows.Close()
			return err
		}
		var ev monitor.Incident
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			rows.Close()
			return err
		}
		if ev.End == 0 {
			ev.End = ev.Updated
			ev.Updated = now
			events = append(events, ev)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, ev := range events {
		data, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if _, err := s.DB.Exec(`UPDATE incidents SET updated=?,data=? WHERE host=? AND id=?`, now, string(data), id, ev.ID); err != nil {
			return err
		}
	}
	return nil
}
