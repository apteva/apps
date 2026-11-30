package hosting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/apps/mcp/database/enginehost/engine"
)

// EngineApp is an engine component: the Database engine for the databases
// its parent places in it. Only the parent calls it, after resolving names
// and checking grants; it trusts the scope and database id it is given.
//
// Under a managed deployment it starts passive and opens its databases only
// when Server activates its generation, so two generations never open the
// same files. Run standalone (no deployment identity), it opens at mount.
type EngineApp struct {
	ManifestYAML []byte
	// Open overrides how the engine opens; tests use it.
	Open func(root string, options engine.ManagerOptions) (*engine.Manager, error)

	mu           sync.RWMutex
	manager      *engine.Manager
	root         string
	options      engine.ManagerOptions
	state        string
	deploymentID string
	generation   int64
	log          sdk.Logger
	version      string
}

func (a *EngineApp) Manifest() sdk.Manifest {
	m, e := sdk.ParseManifest(a.ManifestYAML)
	if e != nil {
		panic(e)
	}
	return *m
}
func (a *EngineApp) ComponentProtocol() string         { return Protocol }
func (a *EngineApp) Channels() []sdk.ChannelFactory    { return nil }
func (a *EngineApp) Workers() []sdk.Worker             { return nil }
func (a *EngineApp) EventHandlers() []sdk.EventHandler { return nil }

func (a *EngineApp) OnMount(app *sdk.AppCtx) error {
	root := app.DataDir()
	if root == "" {
		return errors.New("APTEVA_DATA_DIR is required")
	}
	options, e := ManagerOptions(app.Config(), os.Getenv)
	if e != nil {
		return e
	}
	a.log = app.Logger()
	a.version = a.Manifest().Version
	return a.Mount(filepath.Join(root, "database"), options, os.Getenv("APTEVA_DEPLOYMENT_ID"), os.Getenv("APTEVA_DEPLOYMENT_GENERATION"))
}

// Mount prepares the component. A managed identity keeps it passive until
// activation; without one it opens immediately.
func (a *EngineApp) Mount(root string, options engine.ManagerOptions, deploymentID, generation string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.root, a.options = root, options
	a.state = "standby"
	if deploymentID != "" || generation != "" {
		g, e := strconv.ParseInt(generation, 10, 64)
		if e != nil || g <= 0 || deploymentID == "" {
			return errors.New("invalid managed deployment identity")
		}
		a.deploymentID, a.generation = deploymentID, g
		return nil
	}
	return a.openLocked()
}

func (a *EngineApp) openLocked() error {
	if a.manager != nil {
		a.state = "active"
		return nil
	}
	open := a.Open
	if open == nil {
		open = engine.OpenWithConfig
	}
	m, e := open(a.root, a.options)
	if e != nil {
		return e
	}
	a.manager = m
	a.state = "active"
	return nil
}

func (a *EngineApp) closeLocked() error {
	if a.manager == nil {
		return nil
	}
	e := a.manager.Close()
	a.manager = nil
	return e
}

func (a *EngineApp) OnUnmount(*sdk.AppCtx) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closeLocked()
}

// Manager returns the open engine, or nil while passive.
func (a *EngineApp) Manager() *engine.Manager {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.manager
}

func (a *EngineApp) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		{Method: "GET", Pattern: "/_apteva/runtime/app/status", Handler: func(w http.ResponseWriter, r *http.Request) {
			a.mu.RLock()
			defer a.mu.RUnlock()
			writeJSON(w, map[string]any{"deployment_id": a.deploymentID, "generation": a.generation, "state": a.state, "admitting": a.manager != nil})
		}},
		{Method: "GET", Pattern: "/_apteva/runtime/app/describe", Handler: func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]any{"passive_start": true, "drain": true, "replica_safe": false, "worker_coordination": false, "routing": "key"})
		}},
		{Method: "POST", Pattern: "/_apteva/runtime/app/activate", Handler: func(w http.ResponseWriter, r *http.Request) {
			if !a.identity(w, r) {
				return
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.state == "draining" || a.state == "inactive" {
				http.Error(w, "engine component is drained", http.StatusConflict)
				return
			}
			if e := a.openLocked(); e != nil {
				http.Error(w, "engine failed to open: "+e.Error(), http.StatusServiceUnavailable)
				return
			}
			writeJSON(w, map[string]any{"active": true})
		}},
		{Method: "POST", Pattern: "/_apteva/runtime/app/drain", Handler: func(w http.ResponseWriter, r *http.Request) {
			if !a.identity(w, r) {
				return
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			a.state = "draining"
			// Close waits for nothing: running calls fail with "closed" and the
			// parent retries them against the next generation.
			if e := a.closeLocked(); e != nil {
				http.Error(w, "drain incomplete: "+e.Error(), http.StatusConflict)
				return
			}
			a.state = "inactive"
			writeJSON(w, map[string]any{"drained": true})
		}},
	}
}

func (a *EngineApp) identity(w http.ResponseWriter, r *http.Request) bool {
	if a.deploymentID == "" {
		return true // standalone development
	}
	var id struct {
		DeploymentID string `json:"deployment_id"`
		Generation   int64  `json:"generation"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	if d.Decode(&id) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "deployment identity required", http.StatusBadRequest)
		return false
	}
	if id.DeploymentID != a.deploymentID || id.Generation != a.generation {
		http.Error(w, "deployment identity mismatch", http.StatusConflict)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// Tools are called by the parent only; the server checks ownership.
func (a *EngineApp) MCPTools() []sdk.Tool {
	tool := func(name, description string, h func(context.Context, *engine.Manager, []byte) (any, error)) sdk.Tool {
		return sdk.Tool{Name: name, Description: description, InputSchema: map[string]any{"type": "object"}, HandlerCtx: func(ctx context.Context, _ *sdk.AppCtx, args map[string]any) (any, error) {
			return a.Handle(ctx, name, args, h), nil
		}}
	}
	return []sdk.Tool{
		tool("execute", "Run one validated Database operation on a database held here.", a.execute),
		tool("stats", "Report this engine component's databases and sizes.", a.stats),
		tool("send_begin", "Close a database for a move and list its files.", a.sendBegin),
		tool("send_chunk", "Read the next piece of a file of a database being moved out.", a.sendChunk),
		tool("send_finish", "End a move out: delete the copy here, or reopen it.", a.sendFinish),
		tool("receive_begin", "Prepare to receive a database being moved here.", a.receiveBegin),
		tool("receive_chunk", "Write the next piece of a file of a database being moved here.", a.receiveChunk),
		tool("receive_commit", "Install a fully received database and open it.", a.receiveCommit),
		tool("receive_abort", "Discard a partly received database.", a.receiveAbort),
		tool("unreceive", "Remove a received database when its move could not be recorded.", a.unreceive),
	}
}

// Handle runs one tool by name; tests call it directly.
func (a *EngineApp) Handle(ctx context.Context, name string, args map[string]any, h func(context.Context, *engine.Manager, []byte) (any, error)) Reply {
	if h == nil {
		for _, t := range a.handlers() {
			if t.name == name {
				h = t.h
			}
		}
		if h == nil {
			return Reply{Error: publicError(engine.Invalid("unknown tool %s", name))}
		}
	}
	raw, e := json.Marshal(args)
	if e != nil {
		return Reply{Error: publicError(engine.Invalid("invalid input"))}
	}
	a.mu.RLock()
	m := a.manager
	a.mu.RUnlock()
	if m == nil {
		return Reply{Error: &engine.Error{Code: "database_unavailable", Message: "engine component is not active"}}
	}
	out, e := h(ctx, m, raw)
	if e != nil {
		return Reply{Error: publicError(e)}
	}
	if out == nil {
		out = map[string]any{"ok": true}
	}
	result, e := json.Marshal(out)
	if e != nil {
		return Reply{Error: &engine.Error{Code: "storage_error", Message: "result encoding failed"}}
	}
	return Reply{Result: result}
}

type handler struct {
	name string
	h    func(context.Context, *engine.Manager, []byte) (any, error)
}

func (a *EngineApp) handlers() []handler {
	return []handler{
		{"execute", a.execute}, {"stats", a.stats},
		{"send_begin", a.sendBegin}, {"send_chunk", a.sendChunk}, {"send_finish", a.sendFinish},
		{"receive_begin", a.receiveBegin}, {"receive_chunk", a.receiveChunk}, {"receive_commit", a.receiveCommit},
		{"receive_abort", a.receiveAbort}, {"unreceive", a.unreceive},
	}
}

func publicError(e error) *engine.Error {
	var known *engine.Error
	if errors.As(e, &known) {
		return known
	}
	if errors.Is(e, context.DeadlineExceeded) || errors.Is(e, context.Canceled) {
		return &engine.Error{Code: "resource_limit", Message: "operation deadline exceeded"}
	}
	return &engine.Error{Code: "storage_error", Message: "engine component operation failed"}
}

func decodeStrict(raw []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e := d.Decode(out); e != nil {
		return engine.Invalid("invalid input: %v", e)
	}
	return nil
}

func (a *EngineApp) execute(ctx context.Context, m *engine.Manager, raw []byte) (any, error) {
	var in ExecuteInput
	if e := decodeStrict(raw, &in); e != nil {
		return nil, e
	}
	var r engine.Request
	if e := decodeStrict([]byte(in.Request), &r); e != nil {
		return nil, e
	}
	r.WatchCaller = in.WatchCaller
	r.Engine = ""
	if r.Database == "" {
		r.Database = "default"
	}
	if in.Scope == "" || in.DatabaseID == "" {
		return nil, engine.Invalid("scope and database_id are required")
	}
	if in.Op == "databases_list" || strings.HasPrefix(in.Op, "access_") {
		return nil, engine.Invalid("%s runs in Database, not in an engine component", in.Op)
	}
	if e := m.Bind(ctx, in.DatabaseID, in.Scope, r.Database); e != nil {
		return nil, e
	}
	if in.Op == "database_create" {
		return m.Create(ctx, in.DatabaseID, in.Scope, r.Database, r.Adapter)
	}
	start := time.Now()
	out, timing, e := m.ExecuteTimed(ctx, in.Scope, in.Op, r)
	if a.log != nil && timing.Total >= 500*time.Millisecond {
		a.log.Warn("slow database operation", "op", in.Op, "database", r.Database, "collection", r.Collection,
			"wait_ms", timing.Wait.Milliseconds(), "total_ms", time.Since(start).Milliseconds(), "failed", e != nil)
	}
	return out, e
}

func (a *EngineApp) stats(ctx context.Context, m *engine.Manager, _ []byte) (any, error) {
	dbs, e := m.Stored(ctx)
	if e != nil {
		return nil, e
	}
	s := Stats{Protocol: Protocol, Version: a.version, State: "active", Databases: dbs}
	for _, d := range dbs {
		s.Bytes += d.Bytes
	}
	return s, nil
}

func (a *EngineApp) sendBegin(ctx context.Context, m *engine.Manager, raw []byte) (any, error) {
	var in sendBeginInput
	if e := decodeStrict(raw, &in); e != nil {
		return nil, e
	}
	return m.SendBegin(ctx, in.Scope, in.Name)
}
func (a *EngineApp) sendChunk(_ context.Context, m *engine.Manager, raw []byte) (any, error) {
	var in sendChunkInput
	if e := decodeStrict(raw, &in); e != nil {
		return nil, e
	}
	return m.SendChunk(in.DatabaseID, in.Path, in.Offset, engine.TransferChunkBytes)
}
func (a *EngineApp) sendFinish(ctx context.Context, m *engine.Manager, raw []byte) (any, error) {
	var in sendFinishInput
	if e := decodeStrict(raw, &in); e != nil {
		return nil, e
	}
	// A component forgets a database that moved away; its parent records where.
	return nil, m.SendFinish(ctx, in.DatabaseID, in.Committed, "")
}
func (a *EngineApp) receiveBegin(ctx context.Context, m *engine.Manager, raw []byte) (any, error) {
	var in receiveBeginInput
	if e := decodeStrict(raw, &in); e != nil {
		return nil, e
	}
	return nil, m.ReceiveBegin(ctx, in.Manifest, true)
}
func (a *EngineApp) receiveChunk(_ context.Context, m *engine.Manager, raw []byte) (any, error) {
	var in receiveChunkInput
	if e := decodeStrict(raw, &in); e != nil {
		return nil, e
	}
	return nil, m.ReceiveChunk(in.DatabaseID, in.Chunk)
}
func (a *EngineApp) receiveCommit(ctx context.Context, m *engine.Manager, raw []byte) (any, error) {
	var in idInput
	if e := decodeStrict(raw, &in); e != nil {
		return nil, e
	}
	return m.ReceiveCommit(ctx, in.DatabaseID)
}
func (a *EngineApp) receiveAbort(_ context.Context, m *engine.Manager, raw []byte) (any, error) {
	var in idInput
	if e := decodeStrict(raw, &in); e != nil {
		return nil, e
	}
	m.ReceiveAbort(in.DatabaseID)
	return nil, nil
}
func (a *EngineApp) unreceive(ctx context.Context, m *engine.Manager, raw []byte) (any, error) {
	var in idInput
	if e := decodeStrict(raw, &in); e != nil {
		return nil, e
	}
	return nil, m.Unreceive(ctx, in.DatabaseID)
}
