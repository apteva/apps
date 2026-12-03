package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

//go:embed apteva.yaml
var manifest string

// Simulated approvals for the Processes "wait on an outside approval" test.
// A request is decided by a fixed rule after decideAfter, and the decision is
// sent as a tracked agent event to the thread that asked, the way a real
// approvals app would notify its requester. Processes is never told directly.
const decideAfter = 45 * time.Second

var rules = map[string]struct {
	approved bool
	reason   string
}{
	"launch": {true, "Looks good"},
	"teaser": {false, "Wrong aspect ratio: needs 9:16"},
}

type approval struct {
	ID        string `json:"approval_id"`
	Subject   string `json:"subject"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	AgentID   int64  `json:"-"`
	ThreadID  string `json:"-"`
	PostID    string `json:"post_id,omitempty"`
	Requested string `json:"requested_at"`
	Decided   string `json:"decided_at,omitempty"`
}

type App struct {
	mu    sync.Mutex
	byID  map[string]*approval
	byKey map[string]string
	seq   int
}

func (*App) Manifest() sdk.Manifest {
	m, e := sdk.ParseManifest([]byte(manifest))
	if e != nil {
		panic(e)
	}
	return *m
}
func (*App) OnMount(*sdk.AppCtx) error   { return nil }
func (*App) OnUnmount(*sdk.AppCtx) error { return nil }

func obj(required []string, props map[string]any) map[string]any {
	return map[string]any{"type": "object", "required": required, "properties": props, "additionalProperties": false}
}
func str(m map[string]any, k string) string { v, _ := m[k].(string); return v }

func (a *App) MCPTools() []sdk.Tool {
	text := map[string]any{"type": "string"}
	return []sdk.Tool{
		{Name: "request", Description: "Ask for approval of one video's social post. subject: launch or teaser. Reuse idempotency_key on retries. Returns approval_id with status pending; the decision arrives about a minute later as an event on this same thread. Don't poll.",
			InputSchema: obj([]string{"subject", "idempotency_key"}, map[string]any{"subject": map[string]any{"type": "string", "enum": []string{"launch", "teaser"}}, "idempotency_key": text}),
			HandlerCtx: func(ctx context.Context, c *sdk.AppCtx, args map[string]any) (any, error) {
				caller := sdk.CallerFrom(ctx)
				if caller == nil || caller.AgentID <= 0 {
					return nil, errors.New("agent caller required")
				}
				subject, key := str(args, "subject"), str(args, "idempotency_key")
				if _, ok := rules[subject]; !ok || key == "" {
					return nil, errors.New("subject launch or teaser and idempotency_key required")
				}
				a.mu.Lock()
				defer a.mu.Unlock()
				if id, ok := a.byKey[key]; ok {
					return a.byID[id], nil
				}
				a.seq++
				x := &approval{ID: fmt.Sprintf("appr-%d", a.seq), Subject: subject, Status: "pending", AgentID: caller.AgentID, ThreadID: caller.ThreadID, Requested: time.Now().UTC().Format(time.RFC3339)}
				a.byID[x.ID], a.byKey[key] = x, x.ID
				go a.decide(c, x.ID)
				return x, nil
			}},
		{Name: "get", Description: "Read one approval by approval_id.",
			InputSchema: obj([]string{"approval_id"}, map[string]any{"approval_id": text}),
			HandlerCtx: func(ctx context.Context, c *sdk.AppCtx, args map[string]any) (any, error) {
				a.mu.Lock()
				defer a.mu.Unlock()
				x, ok := a.byID[str(args, "approval_id")]
				if !ok {
					return nil, errors.New("unknown approval_id")
				}
				return x, nil
			}},
		{Name: "schedule", Description: "Schedule the approved video's social post. Refused unless approval_id was approved. Idempotent per approval.",
			InputSchema: obj([]string{"approval_id"}, map[string]any{"approval_id": text}),
			HandlerCtx: func(ctx context.Context, c *sdk.AppCtx, args map[string]any) (any, error) {
				a.mu.Lock()
				defer a.mu.Unlock()
				x, ok := a.byID[str(args, "approval_id")]
				if !ok {
					return nil, errors.New("unknown approval_id")
				}
				if x.Status != "approved" {
					return nil, fmt.Errorf("approval %s is %s; only approved posts can be scheduled", x.ID, x.Status)
				}
				if x.PostID == "" {
					x.PostID = "post-" + x.Subject
				}
				return map[string]any{"scheduled": true, "post_id": x.PostID, "approval_id": x.ID}, nil
			}},
	}
}

func (a *App) decide(c *sdk.AppCtx, id string) {
	time.Sleep(decideAfter)
	a.mu.Lock()
	x := a.byID[id]
	rule := rules[x.Subject]
	x.Status, x.Reason, x.Decided = "rejected", rule.reason, time.Now().UTC().Format(time.RFC3339)
	if rule.approved {
		x.Status = "approved"
	}
	request := sdk.AgentEventRequest{AgentID: x.AgentID, ThreadID: x.ThreadID, SourceEventID: "test-approvals:" + x.ID,
		Message: fmt.Sprintf("test-approvals: approval %s for the %s video was %s (%s). Resume the Processes step that is waiting on approval %s.", x.ID, x.Subject, x.Status, x.Reason, x.ID)}
	a.mu.Unlock()
	api := c.AgentEventsAPI()
	if api == nil {
		log.Printf("agent events unavailable; %s decided but not delivered", id)
		return
	}
	for attempt := 0; attempt < 10; attempt++ {
		receipt, err := api.SendTrackedAgentEvent(request)
		if err == nil && receipt != nil && (receipt.Accepted || receipt.Duplicate) {
			log.Printf("delivered decision %s to agent %d thread %s", id, x.AgentID, x.ThreadID)
			return
		}
		log.Printf("deliver decision %s: %v", id, err)
		time.Sleep(5 * time.Second)
	}
}

func main() {
	sdk.Run(&App{byID: map[string]*approval{}, byKey: map[string]string{}})
}
func (*App) HTTPRoutes() []sdk.Route           { return nil }
func (*App) Channels() []sdk.ChannelFactory    { return nil }
func (*App) Workers() []sdk.Worker             { return nil }
func (*App) EventHandlers() []sdk.EventHandler { return nil }
