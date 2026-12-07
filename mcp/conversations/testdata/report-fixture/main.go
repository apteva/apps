package main

import (
	_ "embed"
	"fmt"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

//go:embed apteva.yaml
var manifest string

// reportDuration is how long a queued report takes, like a browser actor
// run: long enough that the agent must wait for it before answering.
const reportDuration = 45 * time.Second

type App struct {
	mu   sync.Mutex
	runs map[string]time.Time
}

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest([]byte(manifest))
	if err != nil {
		panic(err)
	}
	return *m
}
func (a *App) OnMount(*sdk.AppCtx) error {
	a.runs = map[string]time.Time{}
	return nil
}
func (a *App) OnUnmount(*sdk.AppCtx) error       { return nil }
func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) Workers() []sdk.Worker             { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }
func (a *App) HTTPRoutes() []sdk.Route           { return nil }

func (a *App) MCPTools() []sdk.Tool {
	empty := map[string]any{"type": "object", "properties": map[string]any{}}
	runSchema := map[string]any{"type": "object", "properties": map[string]any{"run_id": map[string]any{"type": "string"}}, "required": []string{"run_id"}}
	return []sdk.Tool{
		{Name: "start_report", Description: "Queue the weekly sales report. It runs in the background for about 45 seconds and returns a run id at once; read the totals with report_status after it finishes.", InputSchema: empty, Handler: func(*sdk.AppCtx, map[string]any) (any, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			id := fmt.Sprintf("run-%d", len(a.runs)+1)
			a.runs[id] = time.Now()
			return map[string]any{"run_id": id, "status": "queued", "ready_in_seconds": int(reportDuration.Seconds()),
				"note": "Runs in the background. Polling sooner does not speed it up: wait until it is ready, then read report_status."}, nil
		}},
		{Name: "report_status", Description: "Read a report run's status. A finished run includes the weekly totals.", InputSchema: runSchema, Handler: func(_ *sdk.AppCtx, args map[string]any) (any, error) {
			id, _ := args["run_id"].(string)
			a.mu.Lock()
			started, ok := a.runs[id]
			a.mu.Unlock()
			if !ok {
				return nil, fmt.Errorf("unknown run %q", id)
			}
			if left := reportDuration - time.Since(started); left > 0 {
				return map[string]any{"run_id": id, "status": "running", "seconds_left": int(left.Seconds()) + 1}, nil
			}
			return map[string]any{"run_id": id, "status": "done", "totals": map[string]any{
				"orders": 128, "revenue_usd": 18420, "top_item": "Espresso beans 1 kg", "returning_customers_pct": 41}}, nil
		}},
	}
}

func main() { sdk.Run(&App{}) }
