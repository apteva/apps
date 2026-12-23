package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/apteva/apps/mcp/database/enginehost/engine"
	"github.com/apteva/apps/mcp/database/enginehost/hosting"
)

// Engine components hold databases in other processes, possibly on other
// machines. The registry here records each database's home; operations on a
// database held by an engine component are forwarded to it after this process
// has resolved the name and checked grants. See ENGINE_COMPONENTS.md.

const localHome = "local"

type placement struct {
	remote  *hosting.Remote
	engines []string // declared engine component names

	mu    sync.Mutex
	moves map[string]*moveStatus // by database id
	life  context.Context
	stop  context.CancelFunc
	wg    sync.WaitGroup
}

type moveStatus struct {
	Database string    `json:"database"`
	ID       string    `json:"id"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	State    string    `json:"state"`
	Done     int64     `json:"bytesDone"`
	Total    int64     `json:"bytesTotal"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitempty"`
	Error    string    `json:"error,omitempty"`
	scope    string
}

func newPlacement(engines []string, call hosting.CallFunc) *placement {
	sort.Strings(engines)
	life, stop := context.WithCancel(context.Background())
	return &placement{remote: &hosting.Remote{Call: call}, engines: engines, moves: map[string]*moveStatus{}, life: life, stop: stop}
}

func (p *placement) close() {
	if p == nil {
		return
	}
	p.stop()
	p.wg.Wait()
}

func (p *placement) declared(name string) bool {
	for _, e := range p.engines {
		if e == name {
			return true
		}
	}
	return false
}

func homeName(h string) string {
	if h == "" {
		return localHome
	}
	return h
}

// stays reports operations that never leave this process.
func stays(op string) bool {
	return op == "databases_list" || strings.HasPrefix(op, "access_") || strings.HasPrefix(op, "backup") || op == "engines_list" || op == "database_move"
}

// route forwards op when its database lives in an engine component. handled
// is false when the operation runs here.
func (a *App) route(ctx context.Context, scope, op string, r engine.Request) (out any, handled bool, err error) {
	p := a.placement
	if p == nil || stays(op) {
		if op == "database_create" && r.Engine != "" && r.Engine != localHome {
			return nil, true, engine.Invalid("this Database declares no engine component %s", r.Engine)
		}
		return nil, false, nil
	}
	name := r.Database
	if name == "" {
		name = "default"
	}
	wantRemote := op == "database_create" && r.Engine != "" && r.Engine != localHome
	if wantRemote && !p.declared(r.Engine) {
		return nil, true, engine.Invalid("unknown engine component %s; see db_engines_list", r.Engine)
	}
	info, found, e := a.manager.Placement(ctx, scope, name)
	if e != nil {
		return nil, true, e
	}
	if !found {
		if !wantRemote {
			return nil, false, nil
		}
		info, e = a.manager.Reserve(ctx, scope, name, r.Adapter, r.Engine)
		if e != nil {
			return nil, true, e
		}
		res, e := p.remote.Execute(ctx, info.Engine, scope, info.ID, op, r)
		if e != nil {
			_ = a.manager.Forget(context.WithoutCancel(ctx), scope, name, info.ID)
			return nil, true, e
		}
		return withEngine(res, info.Engine), true, nil
	}
	if info.Moving {
		return nil, true, &engine.Error{Code: "database_moving", Message: "database " + name + " is moving; retry shortly"}
	}
	if op == "database_create" && r.Engine != "" && homeName(r.Engine) != homeName(info.Engine) {
		return nil, true, &engine.Error{Code: "schema_conflict", Message: "database " + name + " already exists in " + homeName(info.Engine) + "; use db_database_move to move it"}
	}
	if info.Engine == "" {
		return nil, false, nil
	}
	res, e := p.remote.Execute(ctx, info.Engine, scope, info.ID, op, r)
	if e != nil {
		return nil, true, e
	}
	if op == "database_drop" {
		if e := a.manager.Forget(context.WithoutCancel(ctx), scope, name, info.ID); e != nil {
			return nil, true, e
		}
	}
	if op == "database_create" || op == "database_describe" {
		return withEngine(res, info.Engine), true, nil
	}
	return res, true, nil
}

// withEngine adds the home to a database description from an engine component.
func withEngine(raw json.RawMessage, home string) any {
	var info map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&info) != nil {
		return raw
	}
	info["engine"] = home
	return info
}

// enginesList reports each declared engine component, which of the scope's
// databases it holds, and the scope's moves in progress or recently finished.
// Other projects' databases are never named or counted.
func (a *App) enginesList(ctx context.Context, scope string) (any, error) {
	type engineInfo struct {
		Name      string                  `json:"name"`
		Available bool                    `json:"available"`
		Error     string                  `json:"error,omitempty"`
		Version   string                  `json:"version,omitempty"`
		Databases []engine.StoredDatabase `json:"databases"`
		Bytes     int64                   `json:"bytes"`
	}
	local, e := a.manager.Stored(ctx)
	if e != nil {
		return nil, e
	}
	here := engineInfo{Name: localHome, Available: true, Databases: []engine.StoredDatabase{}}
	away := map[string][]engine.StoredDatabase{}
	for _, d := range local {
		if d.Scope != scope {
			continue
		}
		if d.Engine == "" {
			here.Databases = append(here.Databases, d)
			here.Bytes += d.Bytes
		} else {
			away[d.Engine] = append(away[d.Engine], d)
		}
	}
	out := []engineInfo{here}
	p := a.placement
	if p != nil {
		results := make([]engineInfo, len(p.engines))
		var wg sync.WaitGroup
		for i, name := range p.engines {
			wg.Add(1)
			go func() {
				defer wg.Done()
				callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				info := engineInfo{Name: name, Databases: []engine.StoredDatabase{}}
				stats, e := p.remote.Stats(callCtx, name)
				if e != nil {
					info.Error = e.Error()
				} else if stats.Protocol != hosting.Protocol {
					info.Error = "engine component speaks " + stats.Protocol
				} else {
					info.Available = true
					info.Version = stats.Version
					for _, d := range stats.Databases {
						if d.Scope == scope {
							info.Databases = append(info.Databases, d)
							info.Bytes += d.Bytes
						}
					}
				}
				if !info.Available {
					// Its sizes are unknown, but what it holds is recorded here.
					info.Databases = append(info.Databases, away[name]...)
				}
				results[i] = info
			}()
		}
		wg.Wait()
		out = append(out, results...)
	}
	moves := []moveStatus{}
	if p != nil {
		p.mu.Lock()
		for _, m := range p.moves {
			if m.scope == scope {
				moves = append(moves, *m)
			}
		}
		p.mu.Unlock()
	}
	sort.Slice(moves, func(i, j int) bool { return moves[i].Started.After(moves[j].Started) })
	return map[string]any{"engines": out, "moves": moves}, nil
}

// databaseMove starts moving a database to an engine component or back here.
// It returns at once; db_engines_list and db_databases_list report progress.
// Calling it again while the move runs returns the move's status.
func (a *App) databaseMove(ctx context.Context, scope string, r engine.Request) (any, error) {
	p := a.placement
	name := r.Database
	if name == "" {
		name = "default"
	}
	target := r.Engine
	if target == "" {
		return nil, engine.Invalid("engine is required: an engine component name or \"local\"")
	}
	if p == nil {
		return nil, engine.Invalid("this Database declares no engine components")
	}
	if target != localHome && !p.declared(target) {
		return nil, engine.Invalid("unknown engine component %s; see db_engines_list", target)
	}
	info, found, e := a.manager.Placement(ctx, scope, name)
	if e != nil {
		return nil, e
	}
	if !found {
		return nil, &engine.Error{Code: "not_found", Message: "database " + name + " does not exist"}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if m := p.moves[info.ID]; m != nil && m.State == "moving" {
		return *m, nil
	}
	from := homeName(info.Engine)
	if from == target {
		return map[string]any{"database": name, "engine": target, "state": "in_place"}, nil
	}
	if info.Moving {
		return nil, &engine.Error{Code: "database_moving", Message: "database " + name + " is moving; retry shortly"}
	}
	status := &moveStatus{Database: name, ID: info.ID, From: from, To: target, State: "moving", Started: time.Now().UTC(), scope: scope}
	p.moves[info.ID] = status
	// A move of an engine component's database blocks calls here first.
	if info.Engine != "" {
		if e := a.manager.SetMoving(ctx, info.ID, true); e != nil {
			delete(p.moves, info.ID)
			return nil, e
		}
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		err := a.copyDatabase(p.life, scope, name, info, target, func(done, total int64) {
			p.mu.Lock()
			status.Done, status.Total = done, total
			p.mu.Unlock()
		})
		if info.Engine != "" && err != nil {
			_ = a.manager.SetMoving(context.Background(), info.ID, false)
		}
		p.mu.Lock()
		status.Finished = time.Now().UTC()
		if err != nil {
			status.State, status.Error = "failed", err.Error()
		} else {
			status.State = "done"
		}
		p.mu.Unlock()
		if a.log != nil {
			a.log.Info("database move finished", "database", name, "from", from, "to", target, "bytes", status.Total, "failed", err != nil, "error", status.Error)
		}
	}()
	return *status, nil
}

func (a *App) copyDatabase(ctx context.Context, scope, name string, info engine.DatabaseInfo, target string, progress hosting.Progress) error {
	p := a.placement
	var src hosting.Source
	var dst hosting.Sink
	var record func(engine.TransferManifest) error
	if info.Engine == "" {
		src = hosting.LocalSource{Manager: a.manager, Scope: scope, Name: name, Home: target}
		record = func(m engine.TransferManifest) error { return a.manager.SetHome(context.Background(), m.Info.ID, target) }
	} else {
		src = hosting.RemoteSource{Remote: p.remote, Component: info.Engine, Scope: scope, Name: name}
	}
	if target == localHome {
		// Receiving commits the registry here: the row becomes local again.
		dst = hosting.LocalSink{Manager: a.manager}
	} else {
		dst = hosting.RemoteSink{Remote: p.remote, Component: target}
		if info.Engine != "" {
			record = func(m engine.TransferManifest) error { return a.manager.SetHome(context.Background(), m.Info.ID, target) }
		}
	}
	_, e := hosting.Copy(ctx, src, dst, record, progress)
	var known *engine.Error
	if e != nil && !errors.As(e, &known) {
		e = hosting.Unavailable(homeName(info.Engine)+"→"+target, e)
	}
	return e
}
