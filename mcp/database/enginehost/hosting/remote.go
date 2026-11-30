package hosting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/apteva/apps/mcp/database/enginehost/engine"
)

// Protocol is the wire protocol between Database and its engine components.
const Protocol = "apteva.database-engine/v1"

// CallFunc calls one tool of a named engine component and decodes its result.
// Database passes AppCtx.Components().Call; tests call an EngineApp directly.
type CallFunc func(ctx context.Context, component, tool string, input map[string]any, out any) error

// ExecuteInput is the engine component's execute call. Request is the
// validated request as JSON text, so numbers keep their precision.
type ExecuteInput struct {
	Scope       string `json:"scope"`
	DatabaseID  string `json:"database_id"`
	Op          string `json:"op"`
	Request     string `json:"request"`
	WatchCaller string `json:"watch_caller,omitempty"`
}

// Reply carries a result or the engine error that replaced it. Errors travel
// in the result so callers see the same codes as for a local database.
type Reply struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  *engine.Error   `json:"error,omitempty"`
}

func (r Reply) err() error {
	if r.Error != nil {
		return r.Error
	}
	return nil
}

// Unavailable reports an engine component that could not be reached.
func Unavailable(component string, e error) error {
	var known *engine.Error
	if errors.As(e, &known) {
		return known
	}
	if errors.Is(e, context.DeadlineExceeded) || errors.Is(e, context.Canceled) {
		return &engine.Error{Code: "resource_limit", Message: "operation deadline exceeded"}
	}
	return &engine.Error{Code: "database_unavailable", Message: fmt.Sprintf("engine component %s is unavailable: %v", component, e)}
}

// Remote is Database's client for its engine components.
type Remote struct {
	Call CallFunc
}

func (r *Remote) call(ctx context.Context, component, tool string, in any, out any) error {
	raw, e := json.Marshal(in)
	if e != nil {
		return e
	}
	input := map[string]any{}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e = d.Decode(&input); e != nil {
		return e
	}
	var reply Reply
	if e = r.Call(ctx, component, tool, input, &reply); e != nil {
		return Unavailable(component, e)
	}
	if e = reply.err(); e != nil {
		return e
	}
	if out == nil {
		return nil
	}
	if len(reply.Result) == 0 {
		return &engine.Error{Code: "storage_error", Message: "engine component returned no result"}
	}
	d = json.NewDecoder(bytes.NewReader(reply.Result))
	d.UseNumber()
	return d.Decode(out)
}

// Execute runs one operation on a database held by component.
func (r *Remote) Execute(ctx context.Context, component, scope, id, op string, req engine.Request) (json.RawMessage, error) {
	body, e := json.Marshal(req)
	if e != nil {
		return nil, e
	}
	var out json.RawMessage
	e = r.call(ctx, component, "execute", ExecuteInput{Scope: scope, DatabaseID: id, Op: op, Request: string(body), WatchCaller: req.WatchCaller}, &out)
	return out, e
}

// Stats is an engine component's report about itself and its databases.
type Stats struct {
	Protocol  string                  `json:"protocol"`
	Version   string                  `json:"version,omitempty"`
	State     string                  `json:"state"`
	Databases []engine.StoredDatabase `json:"databases"`
	Bytes     int64                   `json:"bytes"`
	Transfers map[string]any          `json:"transfers,omitempty"`
	Extra     map[string]any          `json:"extra,omitempty"`
}

// Stats asks component for its stats.
func (r *Remote) Stats(ctx context.Context, component string) (Stats, error) {
	var out Stats
	e := r.call(ctx, component, "stats", map[string]any{}, &out)
	return out, e
}

type sendBeginInput struct {
	Scope string `json:"scope"`
	Name  string `json:"name"`
}
type sendChunkInput struct {
	DatabaseID string `json:"database_id"`
	Path       string `json:"path"`
	Offset     int64  `json:"offset"`
}
type sendFinishInput struct {
	DatabaseID string `json:"database_id"`
	Committed  bool   `json:"committed"`
}
type receiveBeginInput struct {
	Manifest engine.TransferManifest `json:"manifest"`
}
type receiveChunkInput struct {
	DatabaseID string               `json:"database_id"`
	Chunk      engine.TransferChunk `json:"chunk"`
}
type idInput struct {
	DatabaseID string `json:"database_id"`
}
