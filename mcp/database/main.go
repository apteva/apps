package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/apps/mcp/database/enginehost/engine"
	"github.com/apteva/apps/mcp/database/enginehost/hosting"
)

//go:embed apteva.yaml
var manifestYAML []byte

type App struct {
	manager   *engine.Manager
	log       sdk.Logger
	placement *placement
	backups   *backups

	options        engine.ManagerOptions
	backupSettings backupSettings
	slow           *slowLog
	stats          statsCache

	// Backup app provider: see backup_provider.go.
	appCtx       *sdk.AppCtx
	dataDir      string
	providerApps map[string]bool
	transfers    transferStore
	// gate is held for reading by every operation and for writing by a
	// restore while it swaps the engine folder.
	gate sync.RWMutex
}

// Operations at least this slow are logged with their wait and total times.
const slowOperation = 500 * time.Millisecond

func main() { sdk.Run(&App{}) }
func (a *App) Manifest() sdk.Manifest {
	m, e := sdk.ParseManifest(manifestYAML)
	if e != nil {
		panic(e)
	}
	return *m
}
func (a *App) OnMount(ctx *sdk.AppCtx) error {
	root := ctx.DataDir()
	if root == "" {
		return errors.New("APTEVA_DATA_DIR is required")
	}
	options, e := managerOptions(ctx.Config(), os.Getenv)
	if e != nil {
		return e
	}
	m, e := engine.OpenWithConfig(filepath.Join(root, "database"), options)
	if e != nil {
		return e
	}
	a.manager = m
	a.log = ctx.Logger()
	a.options = options
	a.appCtx = ctx
	a.dataDir = root
	a.providerApps = providerAppsFrom(ctx.Config())
	removeStaleRestores(root)
	threshold, e := slowThresholdFrom(ctx.Config())
	if e != nil {
		_ = m.Close()
		return e
	}
	a.slow = newSlowLog(threshold, func(c context.Context, scope string, r engine.Request) (any, error) {
		release, e := a.enter()
		if e != nil {
			return nil, e
		}
		defer release()
		return a.manager.Execute(c, scope, "explain", r)
	})
	a.stats.byDB = map[string]databaseStats{}
	var engines []string
	for name, c := range ctx.Manifest().Components {
		if c.Protocol == hosting.Protocol {
			engines = append(engines, name)
		}
	}
	a.placement = newPlacement(engines, func(callCtx context.Context, component, tool string, input map[string]any, out any) error {
		return ctx.Components().Call(callCtx, component, tool, input, out)
	})
	settings, e := backupSettingsFrom(ctx.Config(), root)
	if e != nil {
		_ = m.Close()
		return e
	}
	emit := func(topic, project string, data any) {
		if project == "" {
			ctx.Emit(topic, data)
			return
		}
		ctx.EmitWithProject(topic, project, data)
	}
	a.backupSettings = settings
	if a.backups, e = newBackups(settings, filepath.Join(root, "database"), m, ctx.Logger(), emit, ctx.Manifest().Version); e != nil {
		_ = m.Close()
		return e
	}
	ctx.Logger().Info("database mounted", "backup_dir", settings.dir, "backup_keep", settings.keep, "backup_schedule", settings.schedule, "backup_max_bytes_per_second", settings.rate, "durability_profile", options.SQLiteDurability, "aptevadb_sync_mode", options.Apteva.SyncMode, "aptevadb_cache_bytes", options.Apteva.CacheBytes, "aptevadb_mapped_cache_bytes", options.Apteva.MappedCacheBytes, "aptevadb_managed_memory_bytes", options.Apteva.ManagedMemoryBytes, "aptevadb_aggregate_disk_bytes", options.Apteva.AggregateDiskBytes, "aptevadb_max_groups", options.Apteva.AggregateMaxGroups, "aptevadb_memtable_bytes", options.Apteva.MemtableBytes, "aptevadb_total_cache_bytes", options.AptevaCacheBudgetBytes, "aptevadb_max_concurrent_queries", options.MaxConcurrentAptevaQueries, "aptevadb_aggregate_workers", options.Apteva.AggregateWorkers, "aptevadb_query_memory_bytes", options.Apteva.QueryWorkBytes)
	return nil
}
func (a *App) OnUnmount(*sdk.AppCtx) error {
	// A running backup is cancelled and cleaned up before the engine closes.
	a.backups.close()
	a.placement.close()
	if a.manager != nil {
		return a.manager.Close()
	}
	return nil
}
func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) Workers() []sdk.Worker             { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }
func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{{Pattern: "/operations/", Handler: a.handleHTTP}, {Method: "POST", Pattern: "/realtime/watch", Handler: a.handleWatch}, {Pattern: transferPath, Handler: a.handleTransfer, NoAuth: true}}
}

type toolSpec struct {
	op, description string
	args, required  []string
}

var specs = []toolSpec{
	{"realtime_configure", "Enable or disable persistent native AptevaDB change capture for one database. Disabling ends resume history.", []string{"enabled", "retentionBytes", "retentionSeconds"}, []string{"database", "enabled"}},
	{"realtime_describe", "Inspect realtime support, capture policy and watcher usage.", nil, nil},
	{"changes", "Watch explicit collections for complete commit invalidations. Wait up to 20 seconds; repeat with the returned cursor. Optional initial snapshot reads find/count/aggregate atomically with the subscription boundary.", []string{"collections", "after", "initial", "waitMs"}, []string{"collections"}},
	{"databases_list", "List databases in the authenticated project or calling app's private scope.", nil, nil},
	{"database_create", "Create a named database using sqlite (default), pebble or aptevadb. Repeating the same definition is safe. engine places it in an engine component (see db_engines_list); omitted or \"local\" keeps it in this app.", []string{"adapter", "engine"}, []string{"database"}},
	{"database_describe", "Describe a named database.", nil, nil},
	{"database_drop", "Permanently delete one database and all collections; confirm=true is required.", []string{"confirm"}, []string{"database", "confirm"}},
	{"collections_list", "List collections in a database.", nil, nil},
	{"collection_create", "Create a typed collection, or a maintained read-only computedCollection on AptevaDB.", []string{"fields", "primaryKey", "computedCollection"}, []string{"collection"}},
	{"collection_describe", "Describe fields, primary key, indexes and schema version.", nil, []string{"collection"}},
	{"collection_drop", "Permanently delete a collection and records; confirm=true is required.", []string{"confirm"}, []string{"collection", "confirm"}},
	{"indexes_list", "List generic secondary indexes on a collection.", nil, []string{"collection"}},
	{"index_create", "Create a single-field or compound ordered index, optionally unique. Builds atomically; duplicates abort a unique build.", []string{"index"}, []string{"collection", "index"}},
	{"index_drop", "Drop a secondary index; confirm=true is required.", []string{"name", "confirm"}, []string{"collection", "name", "confirm"}},
	{"get", "Get a record by its exact primary-key object.", []string{"key"}, []string{"collection", "key"}},
	{"find", "Read records with filters, projection, sorting, pagination and optional count:true. Supports lookups; indexed relational joins/computed/filter/distinct/pick/group; bounded related rows via relation/match; or pipeline:{version,nodes,from} for calculated input rows. Ordinary reads keep plain field names; explicit relational reads use alias.field. See READS.md.", []string{"where", "select", "orderBy", "limit", "cursor", "requireIndex", "timeoutMs", "lookups", "as", "joins", "computed", "filter", "distinct", "pick", "group", "offset", "count", "relation", "match", "pipeline", "limits"}, nil},
	{"insert", "Atomically insert 1–1000 records. Integers use decimal strings; undeclared fields are rejected.", []string{"records"}, []string{"collection", "records"}},
	{"update", "Atomically patch records using set or increment. Exact key, where, or key plus a where guard; maxAffected defaults to 1.", []string{"key", "where", "set", "increment", "ifVersion", "maxAffected", "all", "requireIndex"}, []string{"collection"}},
	{"delete", "Atomically delete records by key, filter, or key plus a where guard. maxAffected defaults to 1; full deletion needs all=true.", []string{"key", "where", "ifVersion", "maxAffected", "all", "requireIndex"}, []string{"collection"}},
	{"upsert", "Atomically insert or patch records using their primary key or a named unique conflictIndex.", []string{"records", "conflictIndex"}, []string{"collection", "records"}},
	{"count", "Count matching records exactly; returns a decimal string. Filters accept {field,op:\"contains_ascii\",value} literal substring search, {fields:[text fields],op:\"like_contains_ascii\",value} wildcard search and exists/not_exists tests of related records. Defaults to a 30-second deadline, configurable up to 60 seconds with timeoutMs. diagnostics:true also reports what actually ran: plan, index, whether it was index-only, documents and index entries read, peak memory and timings.", []string{"where", "requireIndex", "timeoutMs", "diagnostics"}, []string{"collection"}},
	{"aggregate", "Calculate grouped count, distinct count, sum, avg, min or max. Accepts ordinary collection/where/groupBy/metrics, relational joins/computed/filter/distinct/pick/branches/rollup, or pipeline:{version,nodes,from} for dependent calculations. Top-level metrics aggregate the full input; only final groups are limited. Accepts relation/match to aggregate each matching parent once using find's bounded context. Supports metric filters, lookups, timezone buckets and derived division. One read snapshot with checked integers and resource bounds. See READS.md.", []string{"where", "groupBy", "metrics", "orderBy", "limit", "requireIndex", "timeoutMs", "diagnostics", "lookups", "buckets", "as", "joins", "computed", "filter", "distinct", "pick", "branches", "rollup", "derived", "pipeline", "limits", "relation", "match"}, []string{"metrics"}},
	{"batch", "Run operations {op,args} in ONE database: either record writes (insert, update, delete, upsert) applied atomically, at most 1000 affected records; or reads (get, find, count, aggregate) answered from one consistent snapshot, which only needs read access. At most 100 operations; reads and writes cannot mix. timeoutMs and diagnostics apply to read batches.", []string{"operations", "timeoutMs", "diagnostics"}, []string{"operations"}},
	{"related_read", "Read parents with their ordered, bounded related rows. relation {as,limit,sources:[{name,joins,computed,filter,distinct,orderBy,select}]} fills one shared limit source by source: filter decides which rows take a slot, rows are ordered, the first limit kept, and only then does match test them, so a row past the limit can never match. Each parent returns the exact rows under its as name. Database applies the filters it receives; access policy stays with the caller. count:true adds an exact total.", []string{"as", "where", "orderBy", "select", "limit", "cursor", "offset", "count", "relation", "match"}, []string{"collection", "relation"}},
	{"joined_page", "Join through indexes, deduplicate, and count and page at the requested grain. joins [{as,collection,kind:inner|left|semi|anti,on|anyOf:[{on:[{local:\"alias.field\",foreign,comparison?}]}],where}]. comparison \"text\" compares exact decimal text, \"numeric\" reads the local text as a number. distinct collapses by aliases (physical records) or fields; group {by,orderBy:[{field,direction,agg:min|max}]} pages groups and returns their ordered rows. total is computed before paging at the same grain.", []string{"as", "where", "joins", "computed", "filter", "distinct", "pick", "group", "orderBy", "select", "limit", "cursor", "offset"}, []string{"collection"}},
	{"joined_aggregate", "Run aggregate metrics over joined, deduplicated rows. Accepts the joins, computed, filter and distinct of joined_page, plus a join kind \"aggregate\" with metrics that adds per-row related metrics as as.metric. branches [{collection,as,where,joins,computed,filter,distinct,pick,select}] replaces collection and concatenates inputs selecting the same names; rollup {by,metrics,computed,filter} aggregates per key before the outer groupBy and metrics. pick {by,orderBy,where} keeps the first qualifying row per key under its order (use desc for latest). groupBy and metrics are those of aggregate: integer sums stay exact, count is \"0\" over no rows and sum is null. derived [{name,op:\"divide\",numerator,denominator,round?}] is null on a null side or zero denominator.", []string{"as", "where", "joins", "computed", "filter", "distinct", "pick", "branches", "rollup", "groupBy", "metrics", "orderBy", "limit", "derived"}, []string{"metrics"}},
	{"query", "Execute a typed DAG of named scan, compute, join and aggregate relations in one read snapshot. version:1, nodes:[{name,op,...}], result:{from,orderBy?,limit?}. No intermediate truncation; limits may lower server row, memory and work budgets. See QUERY.md for numeric expressions, cardinality and scope filters.", []string{"version", "nodes", "result", "limits", "timeoutMs"}, []string{"version", "nodes", "result"}},
	{"explain", "Inspect the adapter's planned find access without executing it; not evidence of what a count did (use count with diagnostics:true).", []string{"where", "orderBy", "requireIndex"}, []string{"collection"}},
	{"database_move", "Move a database to an engine component, or back with engine \"local\". The database is unavailable (database_moving, retryable) while its files are copied; the call returns at once and db_engines_list reports progress. Names, grants and realtime cursors are kept.", []string{"engine"}, []string{"database", "engine"}},
	{"engines_list", "List the engine components this Database can place databases in, which of your databases each holds and their size, and your recent moves.", nil, nil},
	{"access_grant", "Let a calling app use one existing project database with read or write access. Calling apps reach it with scope=\"project\". Repeating changes the access level.", []string{"app", "access"}, []string{"database", "app", "access"}},
	{"backup", "Back up one database, or every database of the project when database is omitted, while reads and writes continue. Returns at once with the backup id; db_backups_list reports progress. One backup runs at a time. install_wide (Backup app only) backs up every database of the install.", []string{"label", "install_wide"}, nil},
	{"backups_list", "List backups, newest first: running, failed and finished, with their size and databases. id returns that backup alone; download (Backup app only) adds a one-time download_url to a finished one.", []string{"id", "download"}, nil},
	{"backup_restore", "Backup app only: prepare_stream returns a one-time upload_url. POSTing a full install-wide backup archive there replaces every database of the install; the previous data is kept beside it. The response is the restore report.", []string{"install_wide", "prepare_stream"}, nil},
	{"backup_delete", "Permanently delete a finished backup; confirm=true is required.", []string{"id", "confirm"}, []string{"id", "confirm"}},
	{"collection_stats", "Measure one database for comparison: size on disk, and per collection the exact record count (4 s budget each), fields, indexes and an estimated data size from a 50-record sample. Results are kept for 30 seconds; refresh:true measures again.", []string{"refresh"}, nil},
	{"slow_queries_list", "List recent slow reads and record writes in this project, newest first: when, operation, database and collection, caller, total and wait time, the filter's fields and operators (never values), rows returned and the plan (index or full scan). Optional database, collection and limit (1–300). Kept in memory; a restart empties it.", []string{"limit"}, nil},
	{"slow_queries_clear", "Empty this project's slow-query log.", nil, nil},
	{"settings_describe", "Report this Database's configuration: durability, slow-query threshold, backup settings, AptevaDB limits and engine components. Holds no secrets.", nil, nil},
	{"access_revoke", "Remove a calling app's access to a project database.", []string{"app"}, []string{"database", "app"}},
	{"access_list", "List calling apps allowed to use a project database.", nil, []string{"database"}},
}

// requestPermission is permission for one call: a batch of only reads needs
// read access.
func requestPermission(op string, r engine.Request) string {
	if engine.QueryKind(op, r) == "read_batch" {
		return "database.read"
	}
	return permission(op)
}
func permission(op string) string {
	switch op {
	case "changes":
		return "database.watch"
	case "realtime_describe", "collection_stats", "slow_queries_list", "settings_describe":
		return "database.read"
	case "query", "databases_list", "database_describe", "collections_list", "collection_describe", "indexes_list", "get", "find", "count", "aggregate", "related_read", "joined_page", "joined_aggregate", "explain":
		return "database.read"
	case "insert", "update", "delete", "upsert", "batch":
		return "database.write"
	}
	return "database.manage"
}
func scope(project string, caller *sdk.Caller) string {
	owner := ""
	if caller != nil && caller.AppInstallID > 0 {
		owner = fmt.Sprint(caller.AppInstallID)
	}
	b, _ := json.Marshal([]string{project, owner})
	return string(b)
}
func (a *App) MCPTools() []sdk.Tool {
	out := []sdk.Tool{}
	for _, s := range specs {
		s := s
		out = append(out, sdk.Tool{Name: "db_" + s.op, Description: toolDescription(s), InputSchema: inputSchema(s), Meta: compatibilityMeta(s.op), HandlerCtx: func(ctx context.Context, _ *sdk.AppCtx, args map[string]any) (any, error) {
			caller := sdk.CallerFrom(ctx)
			if caller == nil || caller.ProjectID == "" {
				return nil, &engine.Error{Code: "permission_denied", Message: "authenticated caller and project are required"}
			}
			if caller.SubjectID != "" {
				return nil, &engine.Error{Code: "permission_denied", Message: "delegated-user database access is not enabled"}
			}
			release, e := a.enter()
			if e != nil {
				return nil, e
			}
			defer release()
			clean := map[string]any{}
			namespace := "project"
			if caller.AppInstallID > 0 {
				namespace = "app"
			}
			for k, v := range args {
				if k == "project_id" || k == "_project_id" {
					if v != caller.ProjectID {
						return nil, &engine.Error{Code: "permission_denied", Message: "project override is not allowed"}
					}
					continue
				}
				if k == "scope" {
					if v != "app" && v != "project" {
						return nil, engine.Invalid("scope must be app or project")
					}
					if v == "app" && caller.AppInstallID == 0 {
						return nil, engine.Invalid("only calling apps have a private app scope")
					}
					namespace = v.(string)
					continue
				}
				clean[k] = v
			}
			r, e := parseArgs(clean, s)
			if e != nil {
				return nil, e
			}
			if isBackupOp(s.op) && caller.AppInstallID > 0 && a.providerApps[caller.AppName] {
				return a.providerBackupOp(ctx, caller, s.op, r)
			}
			if r.InstallWide || r.Download || r.PrepareStream || s.op == "backup_restore" {
				return nil, providerOnly()
			}
			db := r.Database
			if db == "" {
				db = "default"
			}
			projectScope := scope(caller.ProjectID, nil)
			var accessible map[string]string
			if caller.AppInstallID > 0 {
				if strings.HasPrefix(s.op, "access_") {
					return nil, &engine.Error{Code: "permission_denied", Message: "calling apps cannot change database access"}
				}
				if namespace == "project" {
					if accessible, e = a.appProjectAccess(ctx, caller, projectScope, s.op, requestPermission(s.op, r), db); e != nil {
						return nil, e
					}
				}
			}
			if s.op != "databases_list" && !caller.Allows(requestPermission(s.op, r), "database/"+db) {
				return nil, &engine.Error{Code: "permission_denied", Message: "database operation is not granted"}
			}
			if s.op == "changes" && !caller.Allows("database.read", "database/"+db) {
				return nil, &engine.Error{Code: "permission_denied", Message: "watch also requires database.read"}
			}
			r.WatchCaller = fmt.Sprintf("agent:%d/app:%d", caller.AgentID, caller.AppInstallID)
			target := scope(caller.ProjectID, caller)
			if namespace == "project" {
				target = projectScope
			}
			result, e := a.run(ctx, target, s.op, r)
			if e == nil && s.op == "databases_list" {
				filtered := []engine.DatabaseInfo{}
				for _, d := range result.([]engine.DatabaseInfo) {
					if accessible != nil && accessible[d.Name] == "" {
						continue
					}
					if caller.Allows("database.read", "database/"+d.Name) {
						filtered = append(filtered, d)
					}
				}
				result = filtered
			}
			return result, e
		}})
	}
	return out
}

// A calling app reaches a project-owned database only through an operator's
// access grant. It can read, watch and (with write access) change records, but
// never manage schema, realtime capture or the database itself.
func (a *App) appProjectAccess(ctx context.Context, caller *sdk.Caller, projectScope, op, need, db string) (map[string]string, error) {
	denied := &engine.Error{Code: "permission_denied", Message: fmt.Sprintf("app %s has no access to project database %s; a project operator can grant it with db_access_grant", caller.AppName, db)}
	if a.manager == nil {
		return nil, &engine.Error{Code: "storage_error", Message: "app is not mounted"}
	}
	if caller.AppName == "" {
		return nil, denied
	}
	if op == "databases_list" {
		return a.manager.AppAccessible(ctx, projectScope, caller.AppName)
	}
	if need == "database.manage" {
		return nil, &engine.Error{Code: "permission_denied", Message: "calling apps cannot manage project databases"}
	}
	level, e := a.manager.AppAccessLevel(ctx, projectScope, db, caller.AppName)
	if e != nil {
		return nil, &engine.Error{Code: "storage_error", Message: "database access lookup failed"}
	}
	if level == "" || need == "database.write" && level != "write" {
		return nil, denied
	}
	return nil, nil
}
func parseArgs(args map[string]any, s toolSpec) (engine.Request, error) {
	var r engine.Request
	allowed := map[string]bool{"database": true}
	if s.op != "query" {
		allowed["collection"] = true
	}
	for _, k := range s.args {
		allowed[k] = true
	}
	for k := range args {
		if !allowed[k] {
			return r, engine.Invalid("unsupported argument %s for %s", k, s.op)
		}
	}
	for _, k := range s.required {
		if args[k] == nil {
			return r, engine.Invalid("%s is required", k)
		}
	}
	b, e := json.Marshal(args)
	if e != nil {
		return r, e
	}
	if len(b) > 8<<20 {
		return r, engine.Invalid("request exceeds 8 MiB")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	d.DisallowUnknownFields()
	if e = d.Decode(&r); e != nil {
		return r, engine.Invalid("invalid request: %v", e)
	}
	if s.op == "collection_create" && r.ComputedCollection == nil && r.Fields == nil {
		return r, engine.Invalid("fields is required for an ordinary collection")
	}
	if s.op == "find" || s.op == "aggregate" {
		if e := engine.ValidateCoreRead(s.op, r); e != nil {
			return r, e
		}
	}
	return r, nil
}
func (a *App) run(ctx context.Context, scope, op string, r engine.Request) (any, error) {
	if a.manager == nil {
		return nil, &engine.Error{Code: "storage_error", Message: "app is not mounted"}
	}
	timeout, e := engine.OperationTimeout(engine.QueryKind(op, r), r.TimeoutMS)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	switch op {
	case "engines_list":
		out, e := a.enginesList(ctx, scope)
		return out, publicError(e)
	case "database_move":
		out, e := a.databaseMove(ctx, scope, r)
		return out, publicError(e)
	case "backup", "backups_list", "backup_delete", "backup_restore":
		return a.backupOp(ctx, scope, op, r)
	case "collection_stats":
		out, e := a.collectionStats(ctx, scope, r)
		return out, publicError(e)
	case "slow_queries_list":
		return a.slow.list(scope, r.Database, r.Collection, "", r.Limit), nil
	case "slow_queries_clear":
		a.slow.clear(scope)
		return map[string]any{"cleared": true}, nil
	case "settings_describe":
		return a.settingsDescribe(), nil
	}
	start := time.Now()
	out, handled, e := a.route(ctx, scope, op, r)
	if changesStats(op) {
		// Also after a failure: a drop can fail after removing data.
		defer a.stats.forget(scope, r.Database)
	}
	if handled {
		e = deadlineError(ctx, e)
		a.slow.record(ctx, scope, op, r, time.Since(start), 0, true, out, e)
		if a.log != nil && time.Since(start) >= slowOperation {
			a.log.Warn("slow database operation", "op", op, "database", r.Database, "collection", r.Collection, "forwarded", true, "total_ms", time.Since(start).Milliseconds(), "failed", e != nil)
		}
		return out, publicError(e)
	}
	out, timing, e := a.manager.ExecuteTimed(ctx, scope, op, r)
	var moved *engine.Error
	if errors.As(e, &moved) && moved.Code == "database_moved" {
		// The database moved between routing and running: route again.
		if out, handled, e = a.route(ctx, scope, op, r); handled {
			e = deadlineError(ctx, e)
			a.slow.record(ctx, scope, op, r, time.Since(start), 0, true, out, e)
			return out, publicError(e)
		}
	}
	e = deadlineError(ctx, e)
	a.slow.record(ctx, scope, op, r, timing.Total, timing.Wait, false, out, e)
	if a.log != nil && (timing.Total >= slowOperation || errors.Is(e, context.DeadlineExceeded)) {
		a.log.Warn("slow database operation", "op", op, "database", r.Database, "collection", r.Collection,
			"wait_ms", timing.Wait.Milliseconds(), "run_ms", (timing.Total - timing.Wait).Milliseconds(), "total_ms", timing.Total.Milliseconds(), "failed", e != nil)
	}
	return out, publicError(e)
}

// deadlineError names the deadline as the cause when an adapter reports an
// interrupted operation in its own words, such as SQLite's "database is
// locked", which would otherwise look like a storage failure.
func deadlineError(ctx context.Context, e error) error {
	var known *engine.Error
	if e == nil || ctx.Err() == nil || errors.As(e, &known) {
		return e
	}
	return ctx.Err()
}

func publicError(e error) error {
	if e == nil {
		return nil
	}
	var known *engine.Error
	if errors.As(e, &known) {
		return known
	}
	if errors.Is(e, context.DeadlineExceeded) || errors.Is(e, context.Canceled) {
		return &engine.Error{Code: "resource_limit", Message: "operation deadline exceeded"}
	}
	return &engine.Error{Code: "storage_error", Message: "local database operation failed"}
}

// HTTP is the admin dashboard surface behind SDK bearer authentication. The
// gateway strips/rebuilds project headers. Agents and sibling apps use MCP,
// where SDK caller grants and private app namespaces are enforced.
func (a *App) handleHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	for _, h := range []string{"X-Apteva-Caller-Agent", "X-Apteva-Caller-Instance", "X-Apteva-Subject-ID", sdk.HeaderBoundCallerInstallID} {
		if r.Header.Get(h) != "" {
			httpResult(w, nil, &engine.Error{Code: "permission_denied", Message: "use MCP for scoped caller access"})
			return
		}
	}
	project := r.Header.Get("X-Apteva-Project-ID")
	if project == "" {
		httpResult(w, nil, &engine.Error{Code: "permission_denied", Message: "trusted project header required"})
		return
	}
	op := strings.TrimPrefix(r.URL.Path, "/operations/")
	var spec *toolSpec
	for _, s := range specs {
		if s.op == op {
			x := s
			spec = &x
		}
	}
	if spec == nil {
		w.WriteHeader(404)
		return
	}
	release, e := a.enter()
	if e != nil {
		httpResult(w, nil, e)
		return
	}
	defer release()
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	d := json.NewDecoder(r.Body)
	d.UseNumber()
	var args map[string]any
	if e := d.Decode(&args); e != nil {
		httpResult(w, nil, engine.Invalid("invalid JSON body"))
		return
	}
	var extra any
	if e := d.Decode(&extra); e != io.EOF {
		httpResult(w, nil, engine.Invalid("expected one JSON object"))
		return
	}
	req, e := parseArgs(args, *spec)
	if e != nil {
		httpResult(w, nil, e)
		return
	}
	if req.InstallWide || req.Download || req.PrepareStream || op == "backup_restore" {
		httpResult(w, nil, providerOnly())
		return
	}
	out, e := a.run(r.Context(), scope(project, nil), op, req)
	httpResult(w, out, e)
}
func httpResult(w http.ResponseWriter, v any, e error) {
	if e != nil {
		status := 400
		var known *engine.Error
		if errors.As(e, &known) {
			switch known.Code {
			case "permission_denied":
				status = 403
			case "not_found":
				status = 404
			case "unique_conflict", "version_conflict", "schema_conflict", "resume_invalid", "cardinality_violation", "collection_building", "backup_busy":
				status = 409
			case "history_expired":
				status = 410
			case "resource_limit":
				status = 429
			case "database_moving", "database_unavailable":
				status = 503
			case "storage_error":
				status = 500
			}
		}
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"error": e})
		return
	}
	json.NewEncoder(w).Encode(v)
}

func inputSchema(s toolSpec) map[string]any {
	str := func() map[string]any { return map[string]any{"type": "string"} }
	obj := func() map[string]any { return map[string]any{"type": "object"} }
	arr := func(items any) map[string]any { return map[string]any{"type": "array", "items": items} }
	order := map[string]any{"type": "object", "properties": map[string]any{"field": str(), "direction": map[string]any{"type": "string", "enum": []string{"asc", "desc"}}}, "required": []string{"field"}}
	all := map[string]any{"database": str(), "collection": str(), "adapter": map[string]any{"type": "string", "enum": []string{"sqlite", "pebble", "aptevadb"}}, "name": str(), "confirm": map[string]any{"type": "boolean"}, "all": map[string]any{"type": "boolean"}, "requireIndex": map[string]any{"type": "boolean"}, "key": obj(), "set": obj(), "increment": obj(), "records": arr(obj()), "where": obj(), "select": arr(str()), "primaryKey": arr(str()), "groupBy": arr(str()), "orderBy": arr(order), "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000}, "cursor": str(), "conflictIndex": str(), "ifVersion": map[string]any{"type": "integer", "minimum": 1}, "maxAffected": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000}, "fields": arr(map[string]any{"type": "object", "properties": map[string]any{"name": str(), "type": map[string]any{"type": "string", "enum": []string{"text", "integer", "number", "boolean", "datetime", "json"}}, "nullable": map[string]any{"type": "boolean"}}, "required": []string{"name", "type"}}), "index": map[string]any{"type": "object", "properties": map[string]any{"name": str(), "fields": arr(order), "unique": map[string]any{"type": "boolean"}}, "required": []string{"name", "fields"}}, "metrics": arr(map[string]any{"type": "object", "properties": map[string]any{"name": str(), "op": map[string]any{"type": "string", "enum": []string{"count", "count_distinct", "merge_distinct", "sum", "avg", "min", "max"}}, "field": str(), "where": obj()}, "required": []string{"name", "op"}}), "operations": arr(map[string]any{"type": "object", "properties": map[string]any{"op": map[string]any{"type": "string", "enum": []string{"insert", "update", "delete", "upsert", "get", "find", "count", "aggregate", "query"}}, "args": obj()}, "required": []string{"op", "args"}})}
	pipelineFields := queryInputProperties()
	all["pipeline"] = map[string]any{"type": "object", "properties": map[string]any{"version": map[string]any{"type": "integer", "enum": []int{1}}, "nodes": pipelineFields["nodes"], "from": str()}, "required": []string{"version", "nodes", "from"}, "additionalProperties": false}
	all["limits"] = pipelineFields["limits"]
	all["version"] = map[string]any{"type": "integer", "enum": []int{1}}
	for k, v := range pipelineFields {
		all[k] = v
	}
	all["lookups"] = map[string]any{"type": "array", "maxItems": 4, "items": map[string]any{"type": "object", "properties": map[string]any{"as": str(), "collection": str(), "localField": str(), "select": arr(str())}, "required": []string{"as", "collection", "localField"}, "additionalProperties": false}}
	all["buckets"] = map[string]any{"type": "array", "maxItems": 4, "items": map[string]any{"type": "object", "properties": map[string]any{"name": str(), "field": str(), "unit": map[string]any{"type": "string", "enum": []string{"hour", "day", "week", "month", "year"}}, "timezone": map[string]any{"type": "string", "description": "IANA timezone such as Europe/Paris; defaults to UTC."}, "weekStart": map[string]any{"type": "string", "enum": []string{"monday", "sunday"}}}, "required": []string{"name", "field", "unit"}, "additionalProperties": false}}
	all["timeoutMs"] = map[string]any{"type": "integer", "minimum": 0, "maximum": 60000, "description": "Query deadline in milliseconds; omitted or 0 defaults to 30000. An earlier caller deadline takes precedence."}
	all["collections"] = map[string]any{"type": "array", "items": str(), "minItems": 1, "maxItems": 16}
	all["after"] = str()
	all["as"] = map[string]any{"type": "string", "description": "Alias of the root collection in joined names; default root."}
	all["joins"] = arr(obj())
	all["computed"] = map[string]any{"type": "array", "maxItems": 32, "items": map[string]any{"type": "object", "description": "{name,type?,expr}; expr is one of field, const, coalesce, nullIfEmpty, trim, strip+chars, concat+separator, json+path, if+then+else, or numeric op+args (add, subtract, multiply, safe_divide, comparisons, min, max, round, if, and/or/not)."}}
	computedInput := map[string]any{"type": "object", "additionalProperties": false,
		"required": []string{"collection", "metrics"}, "properties": map[string]any{
			"collection": str(), "where": obj(), "metrics": all["metrics"],
			"groupFields": map[string]any{"type": "object", "additionalProperties": str()},
		}}
	all["computedCollection"] = map[string]any{"type": "object", "additionalProperties": false,
		"oneOf": []any{map[string]any{"required": []string{"source"}}, map[string]any{"required": []string{"sources", "groupBy"}}},
		"properties": map[string]any{"source": str(), "sources": arr(computedInput),
			"where": all["where"], "select": all["select"], "groupBy": all["groupBy"], "metrics": all["metrics"]}}
	all["filter"] = map[string]any{"type": "object", "description": "Filter over joined rows, using alias.field names and computed names."}
	all["distinct"] = map[string]any{"type": "array", "items": str(), "description": "Aliases (physical records) or fields whose combination appears once."}
	all["pick"] = obj()
	all["group"] = obj()
	all["relation"] = obj()
	all["match"] = map[string]any{"type": "object", "description": "Tested against the kept related rows, after the limit."}
	all["derived"] = arr(obj())
	all["branches"] = map[string]any{"type": "array", "maxItems": 4, "items": obj()}
	all["rollup"] = obj()
	all["offset"] = map[string]any{"type": "integer", "minimum": 0, "maximum": 100000}
	all["count"] = map[string]any{"type": "boolean"}
	all["diagnostics"] = map[string]any{"type": "boolean", "description": "Report execution details for count, aggregate, or a read batch."}
	all["initial"] = map[string]any{"type": "object", "properties": map[string]any{"op": map[string]any{"type": "string", "enum": []string{"find", "count", "aggregate"}}, "args": obj()}, "required": []string{"op", "args"}, "additionalProperties": false}
	all["enabled"] = map[string]any{"type": "boolean"}
	all["retentionBytes"] = map[string]any{"type": "integer", "minimum": 1048576, "maximum": 268435456}
	all["retentionSeconds"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 86400}
	all["waitMs"] = map[string]any{"type": "integer", "minimum": 0, "maximum": 20000}
	all["app"] = map[string]any{"type": "string", "description": "Installed app name, for example graphql."}
	all["access"] = map[string]any{"type": "string", "enum": []string{"read", "write"}}
	all["engine"] = map[string]any{"type": "string", "description": "An engine component name from db_engines_list, or \"local\" for this app."}
	all["refresh"] = map[string]any{"type": "boolean", "description": "Measure again instead of answering from the 30-second cache."}
	all["id"] = str()
	all["label"] = map[string]any{"type": "string", "maxLength": 120}
	all["install_wide"] = map[string]any{"type": "boolean", "description": "Backup app only: every database of the install."}
	all["download"] = map[string]any{"type": "boolean", "description": "Backup app only: add a one-time download_url to a finished backup."}
	all["prepare_stream"] = map[string]any{"type": "boolean", "description": "Backup app only: return a one-time upload_url for the archive to restore."}
	props := map[string]any{"database": all["database"], "scope": map[string]any{"type": "string", "enum": []string{"app", "project"}, "description": "Calling apps only: app (default) uses the app's private databases; project uses a project database an operator granted with db_access_grant."}}
	if s.op != "query" && s.op != "batch" && s.op != "engines_list" && !strings.HasPrefix(s.op, "database") && !strings.HasPrefix(s.op, "access_") {
		props["collection"] = all["collection"]
	}
	for _, k := range s.args {
		props[k] = all[k]
	}
	schema := map[string]any{"type": "object", "properties": props, "required": s.required, "additionalProperties": false}
	if s.op == "collection_create" {
		schema["oneOf"] = []any{map[string]any{"required": []string{"fields"}}, map[string]any{"required": []string{"computedCollection"}}}
	}
	if s.op == "find" || s.op == "aggregate" {
		sources := []any{map[string]any{"required": []string{"collection"}}, map[string]any{"required": []string{"pipeline"}}}
		if s.op == "aggregate" {
			sources = append(sources, map[string]any{"required": []string{"branches"}})
		}
		schema["oneOf"] = sources
	}
	return schema
}

func compatibilityReplacement(op string) string {
	switch op {
	case "query":
		return "db_aggregate or db_find with pipeline"
	case "joined_aggregate":
		return "db_aggregate"
	case "joined_page", "related_read":
		return "db_find"
	}
	return ""
}
func toolDescription(s toolSpec) string {
	if replacement := compatibilityReplacement(s.op); replacement != "" {
		return "Compatibility alias; new callers should use " + replacement + ". " + s.description
	}
	return s.description
}
func compatibilityMeta(op string) map[string]any {
	if replacement := compatibilityReplacement(op); replacement != "" {
		return map[string]any{"deprecated": true, "replacement": replacement}
	}
	return nil
}
