package main

import (
	"context"
	"crypto/sha256"
	"sort"

	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	sim "github.com/apteva/apps/mcp/strategies/internal/backtest"
)

const (
	backtestAgentQuietWindow      = 5 * time.Second
	backtestAgentMaxWait          = 90 * time.Second
	backtestTelemetryPollInterval = 2 * time.Second
	backtestTelemetryFallbackWait = 30 * time.Second
	defaultBacktestMaxMarketRows  = 500_000
)

var (
	backtestRunnerMu      sync.Mutex
	backtestRunnerCancels = map[int64]*backtestRunner{}
)

type backtestRunner struct {
	cancel context.CancelFunc
}

func (a *App) handleHTTPBacktests(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/backtests")
	rest = strings.TrimPrefix(rest, "/")
	if rest == "import" && r.Method == http.MethodPost {
		var body struct {
			PortfolioID int64              `json:"portfolio_id"`
			Name        string             `json:"name"`
			Artifact    simulationArtifact `json:"artifact"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<20)).Decode(&body); err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		run, err := importSimulation(globalCtx.AppDB(), pid, body.PortfolioID, body.Name, &body.Artifact)
		if err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		httpJSON(w, 201, map[string]any{"backtest": run})
		return
	}
	if rest == "" {
		if r.Method != http.MethodGet {
			httpErr(w, 405, "GET only")
			return
		}
		runs, err := dbListBacktestRuns(globalCtx.AppDB(), pid, 0)
		if err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		httpJSON(w, 200, map[string]any{"backtests": runs})
		return
	}
	parts := strings.Split(rest, "/")
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || id <= 0 {
		httpErr(w, 400, "backtest id must be integer")
		return
	}
	run, err := dbGetBacktestRun(globalCtx.AppDB(), pid, id)
	if err != nil {
		httpErr(w, 404, "backtest not found")
		return
	}
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	if r.Method != http.MethodGet {
		if err := forbidValidationChild(globalCtx.AppDB(), run.ID); err != nil {
			httpErr(w, 400, err.Error())
			return
		}
	}
	switch {
	case action == "artifact" && r.Method == http.MethodGet:
		a.handleSimulationArtifact(w, r, run)
	case action == "simulation" && r.Method == http.MethodGet:
		record, err := loadSimulation(globalCtx.AppDB(), run.ID)
		if err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		extra := []sim.Input{}
		for _, in := range record.Inputs {
			if !strings.HasPrefix(in.Type, "market.") {
				extra = append(extra, in)
			}
		}
		httpJSON(w, 200, map[string]any{"config": record.Spec.Config, "inputs": extra, "input_sha256": record.InputHash, "state": record.State})
	case action == "inputs" && r.Method == http.MethodPut:
		var body struct {
			Inputs     []sim.Input `json:"inputs"`
			Simulation *sim.Config `json:"simulation"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&body); err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		if err := updateSimulationInputs(globalCtx.AppDB(), run, body.Simulation, body.Inputs); err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		httpJSON(w, 200, map[string]any{"updated": true})
	case action == "" && r.Method == http.MethodGet:
		events, _ := dbListBacktestEvents(globalCtx.AppDB(), run.ID, 80)
		httpJSON(w, 200, map[string]any{"backtest": run, "events": events})
	case action == "start" && r.Method == http.MethodPost:
		out, err := startBacktestRun(run)
		if err != nil {
			_, _ = globalCtx.AppDB().Exec(`UPDATE backtest_runs SET status='failed',error=? WHERE id=? AND status IN ('queued','running','failed')`, err.Error(), run.ID)
			_, _ = dbInsertBacktestEvent(globalCtx.AppDB(), run.ID, "error", err.Error(), nil)
			emitBacktest("trading.backtest.failed", run.ID, map[string]any{"error": err.Error()})
			httpErr(w, 500, err.Error())
			return
		}
		httpJSON(w, 200, out)
	case action == "step" && r.Method == http.MethodPost:
		out, err := stepBacktestRun(run)
		if err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		httpJSON(w, 200, out)
	case action == "run" && r.Method == http.MethodPost:
		var out map[string]any
		var err error
		if run.RunKind == "strategy" {
			if !eventBacktest(run) {
				httpErr(w, 409, "strategy backtest has no event simulation; recreate it")
				return
			}
			out, err = startEventSimulation(run, false)
		} else {
			out, err = runBacktestToEnd(run)
		}
		if err != nil {
			_, _ = globalCtx.AppDB().Exec(`UPDATE backtest_runs SET status='failed',error=? WHERE id=? AND status IN ('queued','running','failed')`, err.Error(), run.ID)
			_, _ = dbInsertBacktestEvent(globalCtx.AppDB(), run.ID, "error", err.Error(), nil)
			emitBacktest("trading.backtest.failed", run.ID, map[string]any{"error": err.Error()})
			httpErr(w, 500, err.Error())
			return
		}
		httpJSON(w, 200, out)
	case action == "pause" && r.Method == http.MethodPost:
		out, err := pauseBacktestRun(run)
		if err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		httpJSON(w, 200, out)
	case action == "cancel" && r.Method == http.MethodPost:
		if eventBacktest(run) {
			_, err := globalCtx.AppDB().Exec(`UPDATE backtest_runs SET status='cancelled' WHERE id=? AND status IN ('queued','running','paused','failed')`, run.ID)
			if err != nil {
				httpErr(w, 500, err.Error())
				return
			}
			waitSimulationWorker(run.ID)
			fresh, err := dbGetBacktestRun(globalCtx.AppDB(), run.ProjectID, run.ID)
			if err != nil {
				httpErr(w, 500, err.Error())
				return
			}
			httpJSON(w, 200, map[string]any{"backtest": fresh, "status": fresh.Status})
			return
		}
		stopBacktestRunner(run.ID)
		if run.EnvironmentID != "" && globalCtx.PlatformAPI() != nil {
			_ = globalCtx.PlatformAPI().DestroyEnvironment(run.EnvironmentID)
		}
		_, _ = globalCtx.AppDB().Exec(`UPDATE backtest_runs SET status='cancelled' WHERE id=? AND status IN ('queued','running','paused','failed')`, run.ID)
		_, _ = dbInsertBacktestEvent(globalCtx.AppDB(), run.ID, "cancelled", "Backtest cancelled", nil)
		emitBacktest("trading.backtest.cancelled", run.ID, map[string]any{"portfolio_id": run.PortfolioID})
		httpJSON(w, 200, map[string]any{"status": "cancelled"})
	case action == "events" && r.Method == http.MethodGet:
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		events, err := dbListBacktestEvents(globalCtx.AppDB(), run.ID, limit)
		if err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		httpJSON(w, 200, map[string]any{"events": events})
	case action == "performance" && r.Method == http.MethodGet:
		perf, err := backtestPerformance(run)
		if err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		httpJSON(w, 200, map[string]any{"performance": perf})
	default:
		httpErr(w, 404, "no such backtest route")
	}
}

func (a *App) handleHTTPPortfolioBacktests(w http.ResponseWriter, r *http.Request, pf *Portfolio, projectID string) {
	switch r.Method {
	case http.MethodGet:
		runs, err := dbListBacktestRuns(globalCtx.AppDB(), projectID, pf.ID)
		if err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		httpJSON(w, 200, map[string]any{"backtests": runs})
	case http.MethodPost:
		var body struct {
			Name            string                 `json:"name"`
			AgentID         int64                  `json:"agent_id"`
			StrategyID      int64                  `json:"strategy_id"`
			Symbols         []string               `json:"symbols"`
			StartAt         string                 `json:"start_at"`
			EndAt           string                 `json:"end_at"`
			Interval        string                 `json:"interval"`
			StartingCash    float64                `json:"starting_cash"`
			FeeBps          float64                `json:"fee_bps"`
			SlippageBps     float64                `json:"slippage_bps"`
			AdjustmentMode  string                 `json:"adjustment_mode"`
			Simulation      *sim.Config            `json:"simulation"`
			Inputs          []sim.Input            `json:"inputs"`
			AgentSimulation *agentSimulationConfig `json:"agent_simulation"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		symbols := cleanSymbols(body.Symbols)
		var strategy *Strategy
		runKind := "agent"
		strategyVersion := 0
		agentID := body.AgentID
		if body.StrategyID > 0 {
			runKind = "strategy"
			var err error
			strategy, err = dbGetStrategy(globalCtx.AppDB(), projectID, body.StrategyID)
			if err != nil {
				httpErr(w, 400, fmt.Sprintf("strategy %d not found", body.StrategyID))
				return
			}
			def, _, err := validateStrategyDefinition(strategy.Definition)
			if err != nil {
				httpErr(w, 400, err.Error())
				return
			}
			if hasMarketInputs(body.Inputs) {
				run, err := createRuleEventBacktest(globalCtx, pf, strategy, body.Name, body.StartingCash, body.Simulation, body.Inputs)
				if err != nil {
					httpErr(w, 400, err.Error())
					return
				}
				httpJSON(w, 201, map[string]any{"backtest": run})
				return
			}
			strategyVersion = strategy.Version
			if len(symbols) == 0 {
				symbols = def.Universe
			}
		} else {
			if agentID == 0 {
				agentID = portfolioAgentIDInt(pf.AgentID)
			}
			if agentID == 0 {
				httpErr(w, 400, "agent_id required or bind an agent to this portfolio")
				return
			}
			if globalCtx.PlatformAPI() != nil {
				agent, err := globalCtx.PlatformAPI().GetAgent(agentID)
				if err != nil {
					httpErr(w, 400, fmt.Sprintf("agent %d not found", agentID))
					return
				}
				if agent.ProjectID != "" && agent.ProjectID != projectID {
					httpErr(w, 400, "agent belongs to a different project")
					return
				}
			}
		}
		if len(symbols) == 0 {
			symbols = pf.Watchlist
		}
		if len(symbols) == 0 {
			symbols = []string{"SPY"}
		}
		interval, err := normalizeBacktestInterval(body.Interval)
		if strategy != nil {
			def, _, _ := validateStrategyDefinition(strategy.Definition)
			interval, err = strategyInterval(def, body.Interval)
		}
		if err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		startAt, endAt, err := resolveBacktestRange(body.StartAt, body.EndAt)
		if err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		adjustmentMode, err := normalizeBacktestAdjustmentMode(body.AdjustmentMode)
		if err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		if body.Simulation != nil && body.Simulation.BenchmarkSymbol != "" {
			symbols = cleanSymbols(append(symbols, body.Simulation.BenchmarkSymbol))
		}
		marketBars, steps, marketSource, err := captureBacktestMarketBarsAdjusted(r.Context(), symbols, interval, startAt, endAt, adjustmentMode)
		if err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		if steps <= 0 {
			httpErr(w, 400, "market data range must contain at least one step")
			return
		}
		name := strings.TrimSpace(body.Name)
		if name == "" {
			if strategy != nil {
				name = fmt.Sprintf("%s strategy backtest", strategy.Name)
			} else {
				name = fmt.Sprintf("%s backtest", pf.Name)
			}
		}
		startingCash := body.StartingCash
		if startingCash <= 0 {
			startingCash = pf.StartingCash
		}
		manifest, err := referenceManifest(globalCtx, projectID, symbols, startAt.Format("2006-01-02"), endAt.Format("2006-01-02"), adjustmentMode)
		if err != nil {
			httpErr(w, 502, err.Error())
			return
		}
		id, err := dbCreateBacktestRun(globalCtx.AppDB(), &BacktestRun{
			ProjectID:         projectID,
			PortfolioID:       pf.ID,
			SourceAgentID:     agentID,
			StrategyID:        body.StrategyID,
			RunKind:           runKind,
			StrategyVersion:   strategyVersion,
			Name:              name,
			Status:            "queued",
			Symbols:           symbols,
			StartAt:           startAt.Format("2006-01-02"),
			EndAt:             endAt.Format("2006-01-02"),
			Interval:          interval,
			StartingCash:      startingCash,
			FeeBps:            body.FeeBps,
			SlippageBps:       body.SlippageBps,
			AdjustmentMode:    adjustmentMode,
			ReferenceManifest: manifest,
			TotalSteps:        steps,
			Summary: map[string]any{
				"portfolio_name":   pf.Name,
				"market_source":    marketSource,
				"market_data":      summarizeBacktestMarketCapture(marketBars, symbols, startAt, endAt),
				"dataset_sha256":   backtestMarketBarsChecksum(marketBars),
				"dataset_rows":     len(marketBars),
				"price_adjustment": adjustmentMode,
				"execution_model": map[string]any{
					"fee_bps": body.FeeBps, "slippage_bps": body.SlippageBps,
					"fill_model": "next_replay_mark", "lookahead": "disabled",
				},
				"strategy_name": func() string {
					if strategy != nil {
						return strategy.Name
					}
					return ""
				}(),
			},
		})
		if err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		if err := dbReplaceBacktestMarketBars(globalCtx.AppDB(), id, marketBars); err != nil {
			_ = dbSetBacktestStatus(globalCtx.AppDB(), id, "failed", err.Error())
			httpErr(w, 500, err.Error())
			return
		}
		if runKind == "strategy" {
			if err := enableEventBacktest(globalCtx.AppDB(), projectID, id, body.Simulation, body.Inputs); err != nil {
				_ = dbSetBacktestStatus(globalCtx.AppDB(), id, "failed", err.Error())
				httpErr(w, 400, err.Error())
				return
			}
		}
		if runKind == "agent" {
			config := body.AgentSimulation
			if config == nil {
				config = &agentSimulationConfig{Directive: pf.Mandate}
			}
			if strings.TrimSpace(config.Directive) == "" {
				config.Directive = "Evaluate the supplied events and manage the portfolio conservatively. Explain each trading or no-trade decision."
			}
			if err := enableSimulation(globalCtx.AppDB(), projectID, id, body.Simulation, body.Inputs, config); err != nil {
				_ = dbSetBacktestStatus(globalCtx.AppDB(), id, "failed", err.Error())
				httpErr(w, 400, err.Error())
				return
			}
		}
		run, _ := dbGetBacktestRun(globalCtx.AppDB(), projectID, id)
		_, _ = dbInsertBacktestEvent(globalCtx.AppDB(), id, "created", "Backtest created", map[string]any{"symbols": symbols, "run_kind": runKind, "strategy_id": body.StrategyID, "market_source": marketSource, "bars": len(marketBars)})
		emitBacktest("trading.backtest.created", id, map[string]any{"portfolio_id": pf.ID, "agent_id": agentID, "strategy_id": body.StrategyID, "symbols": symbols, "run_kind": runKind})
		httpJSON(w, 201, map[string]any{"backtest": run})
	default:
		httpErr(w, 405, "GET or POST")
	}
}

func startBacktestRun(run *BacktestRun) (map[string]any, error) {
	if eventBacktest(run) {
		return startEventSimulation(run, true)
	}
	if run != nil && run.RunKind == "strategy" {
		return nil, errors.New("strategy backtest has no event simulation; recreate it")
	}
	if run.Status != "queued" && run.Status != "failed" {
		return map[string]any{"backtest": run}, nil
	}
	api := globalCtx.PlatformAPI()
	if api == nil {
		return nil, errors.New("platform API unavailable")
	}
	binding := globalCtx.IntegrationFor("trading")
	if binding == nil || binding.InstallID <= 0 {
		return nil, errors.New("Trading integration binding required")
	}
	env, err := api.CreateEnvironment(sdk.EnvironmentCreateRequest{
		ID:            fmt.Sprintf("trading-bt-%d-%d", run.ID, time.Now().UnixNano()),
		ProjectID:     run.ProjectID,
		AppInstallIDs: []int64{binding.InstallID},
		Mode:          sdk.EnvironmentModeBlock,
	})
	if err != nil {
		return nil, fmt.Errorf("create environment: %w", err)
	}

	pf, err := tradingPortfolio(globalCtx, run.ProjectID, run.PortfolioID)
	if err != nil {
		return nil, err
	}
	var created struct {
		PortfolioID int64 `json:"portfolio_id"`
	}
	if err := api.CallEnvironmentAppResult(env.ID, "trading", "portfolio_create", map[string]any{
		"_project_id":     run.ProjectID,
		"name":            pf.Name + " backtest",
		"mandate":         pf.Mandate,
		"allowed_classes": pf.AllowedClasses,
		"starting_cash":   run.StartingCash,
		"mode":            "paper",
		"source_override": "backtest",
		"fee_bps":         run.FeeBps,
		"slippage_bps":    run.SlippageBps,
	}, &created); err != nil {
		_ = api.DestroyEnvironment(env.ID)
		return nil, fmt.Errorf("seed environment portfolio: %w", err)
	}
	for _, symbol := range run.Symbols {
		var ignored map[string]any
		_ = api.CallEnvironmentAppResult(env.ID, "trading", "watchlist_add", map[string]any{
			"_project_id":  run.ProjectID,
			"portfolio_id": created.PortfolioID,
			"symbol":       symbol,
		}, &ignored)
	}

	run.EnvironmentPortfolioID = created.PortfolioID
	agent, err := api.SpawnEnvironmentAgent(env.ID, sdk.EnvironmentAgentSpawnRequest{
		SourceAgentID: run.SourceAgentID,
		Alias:         fmt.Sprintf("backtest-%d", run.ID),
		Directive:     backtestDirective(run),
	})
	if err != nil {
		_ = api.DestroyEnvironment(env.ID)
		return nil, fmt.Errorf("spawn environment agent: %w", err)
	}
	if err := dbUpdateBacktestEnvironment(globalCtx.AppDB(), run.ID, env.ID, agent.AgentID, created.PortfolioID); err != nil {
		return nil, err
	}
	_, _ = dbInsertBacktestEvent(globalCtx.AppDB(), run.ID, "started", "Environment created and agent spawned", map[string]any{
		"environment_id": env.ID, "environment_agent_id": agent.AgentID, "environment_portfolio_id": created.PortfolioID,
	})
	emitBacktest("trading.backtest.started", run.ID, map[string]any{
		"portfolio_id": run.PortfolioID, "environment_id": env.ID, "environment_agent_id": agent.AgentID,
	})
	next, _ := dbGetBacktestRun(globalCtx.AppDB(), run.ProjectID, run.ID)
	if _, err := stepBacktestRun(next); err != nil {
		return nil, err
	}
	next, _ = dbGetBacktestRun(globalCtx.AppDB(), run.ProjectID, run.ID)
	return map[string]any{"backtest": next}, nil
}

func runBacktestToEnd(run *BacktestRun) (map[string]any, error) {
	if eventBacktest(run) {
		return startEventSimulation(run, false)
	}
	if run != nil && run.RunKind == "strategy" {
		return nil, errors.New("strategy backtest has no event simulation; recreate it")
	}
	if run == nil {
		return nil, errors.New("backtest run required")
	}
	waitBeforeFirstStep := false
	waitSince := time.Now()
	switch run.Status {
	case "queued", "failed":
		waitSince = time.Now()
		if _, err := startBacktestRun(run); err != nil {
			return nil, err
		}
		waitBeforeFirstStep = true
	case "paused":
		if err := dbSetBacktestStatus(globalCtx.AppDB(), run.ID, "running", ""); err != nil {
			return nil, err
		}
		_, _ = dbInsertBacktestEvent(globalCtx.AppDB(), run.ID, "resumed", "Continuous run resumed", nil)
		emitBacktest("trading.backtest.resumed", run.ID, map[string]any{"portfolio_id": run.PortfolioID})
	case "running":
	default:
		return nil, fmt.Errorf("backtest is %s; cannot run", run.Status)
	}
	next, err := dbGetBacktestRun(globalCtx.AppDB(), run.ProjectID, run.ID)
	if err != nil {
		return nil, err
	}
	started := startBacktestRunner(next, waitBeforeFirstStep, waitSince)
	if started {
		_, _ = dbInsertBacktestEvent(globalCtx.AppDB(), run.ID, "run", "Continuous run started", map[string]any{
			"mode":                  "agent_paced",
			"quiet_seconds":         int(backtestAgentQuietWindow.Seconds()),
			"max_wait_seconds":      int(backtestAgentMaxWait.Seconds()),
			"wait_before_first":     waitBeforeFirstStep,
			"fallback_wait_seconds": int(backtestTelemetryFallbackWait.Seconds()),
		})
		emitBacktest("trading.backtest.run", run.ID, map[string]any{"portfolio_id": run.PortfolioID})
	}
	next, _ = dbGetBacktestRun(globalCtx.AppDB(), run.ProjectID, run.ID)
	return map[string]any{"backtest": next, "status": "running", "runner_started": started}, nil
}

func pauseBacktestRun(run *BacktestRun) (map[string]any, error) {
	if run == nil {
		return nil, errors.New("backtest run required")
	}
	if err := forbidValidationChild(globalCtx.AppDB(), run.ID); err != nil {
		return nil, err
	}
	stopBacktestRunner(run.ID)
	res, err := globalCtx.AppDB().Exec(`UPDATE backtest_runs SET status='paused',error='',updated_at=CURRENT_TIMESTAMP WHERE id=? AND status='running'`, run.ID)
	if err != nil {
		return nil, err
	}
	if changed, _ := res.RowsAffected(); changed > 0 {
		_, _ = dbInsertBacktestEvent(globalCtx.AppDB(), run.ID, "paused", "Continuous run paused", nil)
		emitBacktest("trading.backtest.paused", run.ID, map[string]any{"portfolio_id": run.PortfolioID})
	}
	waitSimulationWorker(run.ID)
	next, err := dbGetBacktestRun(globalCtx.AppDB(), run.ProjectID, run.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"backtest": next, "status": next.Status}, nil
}

func startBacktestRunner(run *BacktestRun, waitBeforeFirstStep bool, waitSince time.Time) bool {
	if run == nil || run.ID == 0 {
		return false
	}
	backtestRunnerMu.Lock()
	if _, ok := backtestRunnerCancels[run.ID]; ok {
		backtestRunnerMu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	worker := &backtestRunner{cancel: cancel}
	backtestRunnerCancels[run.ID] = worker
	backtestRunnerMu.Unlock()

	go func(projectID string, runID int64, waitBeforeFirst bool, firstWaitSince time.Time) {
		defer func() {
			backtestRunnerMu.Lock()
			if cur := backtestRunnerCancels[runID]; cur == worker {
				delete(backtestRunnerCancels, runID)
			}
			backtestRunnerMu.Unlock()
		}()
		backtestRunnerLoop(ctx, projectID, runID, waitBeforeFirst, firstWaitSince)
	}(run.ProjectID, run.ID, waitBeforeFirstStep, waitSince)
	return true
}

func stopBacktestRunner(runID int64) {
	backtestRunnerMu.Lock()
	worker := backtestRunnerCancels[runID]
	delete(backtestRunnerCancels, runID)
	backtestRunnerMu.Unlock()
	if worker != nil && worker.cancel != nil {
		worker.cancel()
	}
}

func backtestRunnerLoop(ctx context.Context, projectID string, runID int64, waitBeforeFirstStep bool, firstWaitSince time.Time) {
	if waitBeforeFirstStep {
		run, err := dbGetBacktestRun(globalCtx.AppDB(), projectID, runID)
		if err != nil || (run.Status != "running" && !(run.Status == "paused" && run.CurrentStep >= run.TotalSteps)) {
			return
		}
		if !waitBacktestAgentSettled(ctx, run, firstWaitSince) {
			return
		}
	}
	for {
		run, err := dbGetBacktestRun(globalCtx.AppDB(), projectID, runID)
		if err != nil {
			return
		}
		if run.Status != "running" {
			if run.CurrentStep >= run.TotalSteps && run.Status == "paused" {
				finalizeAgentBacktest(run)
			}
			return
		}
		if run.CurrentStep >= run.TotalSteps {
			finalizeAgentBacktest(run)
			return
		}
		stepStartedAt := time.Now()
		if _, err := stepBacktestRun(run); err != nil {
			_ = dbSetBacktestStatus(globalCtx.AppDB(), run.ID, "failed", err.Error())
			_, _ = dbInsertBacktestEvent(globalCtx.AppDB(), run.ID, "error", err.Error(), nil)
			emitBacktest("trading.backtest.failed", run.ID, map[string]any{"error": err.Error()})
			return
		}
		next, err := dbGetBacktestRun(globalCtx.AppDB(), projectID, runID)
		if err != nil {
			return
		}
		if next.Status != "running" {
			return
		}
		if !waitBacktestAgentSettled(ctx, next, stepStartedAt) {
			return
		}
		if next.CurrentStep >= next.TotalSteps {
			finalizeAgentBacktest(next)
			return
		}
	}
}

func finalizeAgentBacktest(run *BacktestRun) {
	if run == nil || run.Status == "completed" || run.Status == "cancelled" || run.Status == "failed" {
		return
	}
	if run.Summary == nil {
		run.Summary = map[string]any{}
	}

	if perf, err := backtestPerformance(run); err == nil && perf != nil && perf.Current != nil {
		run.Summary["final_equity"] = perf.Current.Equity
		run.Summary["last_step"] = run.CurrentStep
	}
	_ = dbAdvanceBacktestStep(globalCtx.AppDB(), run.ID, run.CurrentStep, run.Summary, "completed")
	_, _ = dbInsertBacktestEvent(globalCtx.AppDB(), run.ID, "completed", "Backtest completed", run.Summary)
	emitBacktest("trading.backtest.completed", run.ID, map[string]any{"portfolio_id": run.PortfolioID})
}

func waitBacktestFallback(ctx context.Context) bool {
	timer := time.NewTimer(backtestTelemetryFallbackWait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type backtestTelemetryEvent struct {
	ID       string          `json:"id"`
	AgentID  int64           `json:"instance_id"`
	ThreadID string          `json:"thread_id"`
	Type     string          `json:"type"`
	Time     time.Time       `json:"time"`
	Data     json.RawMessage `json:"data"`
}

func waitBacktestAgentSettled(ctx context.Context, run *BacktestRun, since time.Time) bool {
	if run == nil || run.EnvironmentAgentID == 0 {
		return waitBacktestFallback(ctx)
	}
	if since.IsZero() {
		since = time.Now()
	}

	ticker := time.NewTicker(backtestTelemetryPollInterval)
	defer ticker.Stop()
	deadline := time.NewTimer(backtestAgentMaxWait)
	defer deadline.Stop()

	seenActivity := false
	lastActivityAt := time.Time{}
	failures := 0

	check := func() (settled bool, telemetryOK bool) {
		events, err := fetchBacktestTelemetry(ctx, run.EnvironmentAgentID, since, 120)
		if err != nil {
			return false, false
		}
		for _, ev := range events {
			if ev.Time.Before(since) {
				continue
			}
			seenActivity = true
			if ev.Time.After(lastActivityAt) {
				lastActivityAt = ev.Time
			}
		}
		if !seenActivity {
			return false, true
		}
		return time.Since(lastActivityAt) >= backtestAgentQuietWindow, true
	}

	for {
		settled, ok := check()
		if settled {
			return true
		}
		if !ok {
			failures++
			if failures >= 3 {
				return waitBacktestFallback(ctx)
			}
		} else {
			failures = 0
		}

		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return true
		case <-ticker.C:
		}
	}
}

func fetchBacktestTelemetry(ctx context.Context, agentID int64, since time.Time, limit int) ([]backtestTelemetryEvent, error) {
	if agentID == 0 {
		return nil, errors.New("agent_id required")
	}
	if limit <= 0 {
		limit = 120
	}
	baseURL := strings.TrimRight(os.Getenv("APTEVA_GATEWAY_URL"), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:5280"
	}
	u, err := url.Parse(baseURL + "/api/telemetry")
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("agent_id", strconv.FormatInt(agentID, 10))
	q.Set("limit", strconv.Itoa(limit))
	if !since.IsZero() {
		q.Set("since", since.UTC().Format(time.RFC3339))
	}
	u.RawQuery = q.Encode()

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	if token := strings.TrimSpace(os.Getenv("APTEVA_APP_TOKEN")); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if installID := strings.TrimSpace(os.Getenv("APTEVA_INSTALL_ID")); installID != "" {
		req.Header.Set("X-Apteva-App-Install-ID", installID)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("telemetry http %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var events []backtestTelemetryEvent
	if err := json.NewDecoder(resp.Body).Decode(&events); err != nil {
		return nil, err
	}
	if events == nil {
		events = []backtestTelemetryEvent{}
	}
	return events, nil
}

func stepBacktestRun(run *BacktestRun) (map[string]any, error) {
	if eventBacktest(run) {
		return startEventSimulation(run, true)
	}
	if run != nil && run.RunKind == "strategy" {
		return nil, errors.New("strategy backtest has no event simulation; recreate it")
	}
	if run == nil {
		return nil, errors.New("backtest run required")
	}
	if run.Status != "running" && run.Status != "paused" {
		return nil, fmt.Errorf("backtest is %s, not running", run.Status)
	}
	if run.EnvironmentID == "" || run.EnvironmentAgentID == 0 || run.EnvironmentPortfolioID == 0 {
		return nil, errors.New("backtest environment is not ready")
	}
	step := run.CurrentStep + 1
	if step > run.TotalSteps {
		_ = dbSetBacktestStatus(globalCtx.AppDB(), run.ID, "completed", "")
		return map[string]any{"status": "completed", "backtest": run}, nil
	}
	prices, err := backtestMarks(run, step)
	if err != nil {
		return nil, err
	}
	var ignored map[string]any
	if err := globalCtx.PlatformAPI().CallEnvironmentAppResult(run.EnvironmentID, "trading", "backtest_market_step", map[string]any{
		"_project_id":  run.ProjectID,
		"portfolio_id": run.EnvironmentPortfolioID,
		"run_id":       run.ID,
		"replay_at":    backtestReplayTime(run, step).Format(time.RFC3339Nano),
		"step":         step,
		"prices":       prices,
	}, &ignored); err != nil {
		return nil, fmt.Errorf("update environment marks: %w", err)
	}
	prompt := backtestStepPrompt(run, step, prices)
	eventSentAt := time.Now().UTC()
	if err := globalCtx.PlatformAPI().SendEvent(run.EnvironmentAgentID, prompt); err != nil {
		return nil, fmt.Errorf("send environment agent event: %w", err)
	}
	status := run.Status
	if status == "" {
		status = "running"
	}
	summary := map[string]any{
		"last_step": step,
		"prices":    prices,
	}
	if err := dbAdvanceBacktestStep(globalCtx.AppDB(), run.ID, step, summary, status); err != nil {
		return nil, err
	}
	msg := fmt.Sprintf("Step %d/%d replayed", step, run.TotalSteps)
	_, _ = dbInsertBacktestEvent(globalCtx.AppDB(), run.ID, "step", msg, map[string]any{"step": step, "prices": prices})
	emitBacktest("trading.backtest.tick", run.ID, map[string]any{
		"portfolio_id": run.PortfolioID, "step": step, "total_steps": run.TotalSteps, "prices": prices,
	})
	next, _ := dbGetBacktestRun(globalCtx.AppDB(), run.ProjectID, run.ID)
	_, _ = backtestPerformance(next)
	if step >= run.TotalSteps {
		startBacktestRunner(next, true, eventSentAt)
	}
	return map[string]any{"backtest": next}, nil
}

type BacktestPerformance struct {
	Current   *BacktestSnapshot   `json:"current,omitempty"`
	Series    []*BacktestSnapshot `json:"series"`
	Portfolio *Portfolio          `json:"portfolio,omitempty"`
	Positions []*Position         `json:"positions"`
	Orders    []*Order            `json:"orders"`
	Entries   []*JournalEntry     `json:"entries"`
	Metrics   map[string]float64  `json:"metrics"`
	Error     string              `json:"error,omitempty"`
}

func backtestPerformance(run *BacktestRun) (*BacktestPerformance, error) {
	if run == nil {
		return nil, errors.New("backtest run required")
	}
	perf := &BacktestPerformance{
		Series:    []*BacktestSnapshot{},
		Positions: []*Position{},
		Orders:    []*Order{},
		Entries:   []*JournalEntry{},
		Metrics:   map[string]float64{},
	}

	if !eventBacktest(run) && run.EnvironmentID != "" && run.EnvironmentPortfolioID > 0 && globalCtx.PlatformAPI() != nil {
		current, portfolio, positions, orders, entries, err := fetchBacktestEnvironmentPerformance(run)
		if err != nil {
			perf.Error = err.Error()
		} else if current != nil {
			perf.Current = current
			perf.Portfolio = portfolio
			perf.Positions = positions
			perf.Orders = orders
			perf.Entries = entries
			_ = dbUpsertBacktestSnapshot(globalCtx.AppDB(), current)
		}
	}

	series, err := dbListBacktestSnapshots(globalCtx.AppDB(), run.ID)
	if err != nil {
		return nil, err
	}
	perf.Series = backtestSeriesWithBaseline(run, series)
	if perf.Current == nil && len(perf.Series) > 0 {
		perf.Current = perf.Series[len(perf.Series)-1]
	}
	if len(perf.Positions) == 0 && perf.Current != nil && len(perf.Current.Positions) > 0 {
		perf.Positions = perf.Current.Positions
	}
	if len(perf.Orders) == 0 {
		seenOrders := map[string]bool{}
		for _, snapshot := range perf.Series {
			for _, order := range snapshot.Orders {
				if order != nil && !seenOrders[order.ID] {
					seenOrders[order.ID] = true
					perf.Orders = append(perf.Orders, order)
				}
			}
		}
	}
	if perf.Positions == nil {
		perf.Positions = []*Position{}
	}
	if perf.Orders == nil {
		perf.Orders = []*Order{}
	}
	if perf.Entries == nil {
		perf.Entries = []*JournalEntry{}
	}
	perf.Metrics = backtestPerformanceMetricsWithOrders(run, perf.Series, perf.Current, perf.Orders)
	if eventBacktest(run) {
		record, err := loadSimulation(globalCtx.AppDB(), run.ID)
		if err == nil && record.State != nil {
			perf.Current = simulationSnapshot(run, &sim.Engine{Config: record.Spec.Config, State: record.State}, run.CurrentStep)
			perf.Positions = perf.Current.Positions
			perf.Orders = perf.Current.Orders
			for k, v := range (&sim.Engine{Config: record.Spec.Config, State: record.State}).Metrics() {
				perf.Metrics[k] = v
			}
		}
	}
	return perf, nil
}

func fetchBacktestEnvironmentPerformance(run *BacktestRun) (*BacktestSnapshot, *Portfolio, []*Position, []*Order, []*JournalEntry, error) {
	api := globalCtx.PlatformAPI()
	args := map[string]any{"_project_id": run.ProjectID, "portfolio_id": run.EnvironmentPortfolioID}

	var pfResp struct {
		Portfolio *Portfolio `json:"portfolio"`
	}
	if err := api.CallEnvironmentAppResult(run.EnvironmentID, "trading", "portfolio_get", args, &pfResp); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("environment portfolio: %w", err)
	}
	var acct struct {
		Equity      float64 `json:"equity"`
		Cash        float64 `json:"cash"`
		BuyingPower float64 `json:"buying_power"`
		OpenPnL     float64 `json:"open_pnl"`
		OpenPnLPct  float64 `json:"open_pnl_pct"`
	}
	if err := api.CallEnvironmentAppResult(run.EnvironmentID, "trading", "account_summary", args, &acct); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("environment account: %w", err)
	}
	var posResp struct {
		Positions []*Position `json:"positions"`
	}
	if err := api.CallEnvironmentAppResult(run.EnvironmentID, "trading", "positions_list", args, &posResp); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("environment positions: %w", err)
	}
	var ordResp struct {
		Orders []*Order `json:"orders"`
	}
	orderArgs := map[string]any{"_project_id": run.ProjectID, "portfolio_id": run.EnvironmentPortfolioID, "status": "all", "limit": 100}
	if err := api.CallEnvironmentAppResult(run.EnvironmentID, "trading", "orders_list", orderArgs, &ordResp); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("environment orders: %w", err)
	}
	var journalResp struct {
		Entries []*JournalEntry `json:"entries"`
	}
	journalArgs := map[string]any{"_project_id": run.ProjectID, "portfolio_id": run.EnvironmentPortfolioID, "limit": 20}
	_ = api.CallEnvironmentAppResult(run.EnvironmentID, "trading", "journal_read", journalArgs, &journalResp)
	if posResp.Positions == nil {
		posResp.Positions = []*Position{}
	}
	if ordResp.Orders == nil {
		ordResp.Orders = []*Order{}
	}
	if journalResp.Entries == nil {
		journalResp.Entries = []*JournalEntry{}
	}
	if pfResp.Portfolio == nil {
		pfResp.Portfolio = &Portfolio{ID: run.EnvironmentPortfolioID}
	}
	if acct.Equity == 0 {
		acct.Equity = pfResp.Portfolio.Equity
	}
	if acct.Cash == 0 {
		acct.Cash = pfResp.Portfolio.Cash
	}
	if acct.BuyingPower == 0 {
		acct.BuyingPower = acct.Cash
	}
	prices := backtestSummaryPrices(run)
	equity, openPnL, openPnLPct, realized, exposure := valueBacktestPositions(acct.Cash, posResp.Positions, prices)
	if equity == 0 && acct.Equity > 0 {
		equity = acct.Equity
		openPnL = acct.OpenPnL
		openPnLPct = acct.OpenPnLPct
	}
	snap := &BacktestSnapshot{
		RunID:       run.ID,
		Step:        run.CurrentStep,
		Equity:      equity,
		Cash:        acct.Cash,
		BuyingPower: acct.BuyingPower,
		OpenPnL:     openPnL,
		OpenPnLPct:  openPnLPct,
		RealizedPnL: realized,
		Exposure:    exposure,
		Positions:   posResp.Positions,
		Orders:      ordResp.Orders,
		Prices:      prices,
	}
	return snap, pfResp.Portfolio, posResp.Positions, ordResp.Orders, journalResp.Entries, nil
}

func valueBacktestPositions(cash float64, positions []*Position, prices []map[string]any) (equity, openPnL, openPnLPct, realizedPnL, exposure float64) {
	priceBySymbol := map[string]float64{}
	for _, row := range prices {
		symbol := strings.ToUpper(strings.TrimSpace(fmt.Sprint(row["symbol"])))
		price := anyFloat(row["price"])
		if symbol != "" && price > 0 {
			priceBySymbol[symbol] = price
		}
	}
	grossMarketValue := 0.0
	costBasis := 0.0
	for _, p := range positions {
		if p == nil {
			continue
		}
		if price := priceBySymbol[strings.ToUpper(strings.TrimSpace(p.Symbol))]; price > 0 {
			p.MarketPrice = price
		}
		if p.MarketPrice <= 0 {
			p.MarketPrice = p.AvgCost
		}
		p.MarketValue = p.Qty * p.MarketPrice
		p.UnrealizedPnL = (p.MarketPrice - p.AvgCost) * p.Qty
		if p.AvgCost > 0 {
			p.UnrealizedPnLPct = (p.MarketPrice/p.AvgCost - 1) * 100
		}
		grossMarketValue += p.MarketValue
		openPnL += p.UnrealizedPnL
		realizedPnL += p.RealizedPnL
		exposure += math.Abs(p.MarketValue)
		costBasis += math.Abs(p.Qty * p.AvgCost)
	}
	equity = cash + grossMarketValue
	if costBasis > 0 {
		openPnLPct = openPnL / costBasis * 100
	}
	if equity > 0 {
		exposure = exposure / equity * 100
		for _, p := range positions {
			if p != nil {
				p.WeightPct = p.MarketValue / equity * 100
			}
		}
	}
	return equity, openPnL, openPnLPct, realizedPnL, exposure
}

func backtestSeriesWithBaseline(run *BacktestRun, snapshots []*BacktestSnapshot) []*BacktestSnapshot {
	base := &BacktestSnapshot{
		RunID:       run.ID,
		Step:        0,
		Equity:      run.StartingCash,
		Cash:        run.StartingCash,
		BuyingPower: run.StartingCash,
		Prices:      []map[string]any{},
		Positions:   []*Position{},
		Orders:      []*Order{},
	}
	out := []*BacktestSnapshot{base}
	for _, s := range snapshots {
		if s.Step == 0 {
			out[0] = s
			continue
		}
		out = append(out, s)
	}
	return out
}

func backtestPerformanceMetricsWithOrders(run *BacktestRun, series []*BacktestSnapshot, current *BacktestSnapshot, orders []*Order) map[string]float64 {
	metrics := map[string]float64{
		"starting_cash": run.StartingCash,
		"current_step":  float64(run.CurrentStep),
		"total_steps":   float64(run.TotalSteps),
	}
	if current != nil {
		metrics["equity"] = current.Equity
		metrics["cash"] = current.Cash
		metrics["buying_power"] = current.BuyingPower
		metrics["open_pnl"] = current.OpenPnL
		metrics["open_pnl_pct"] = current.OpenPnLPct
		metrics["realized_pnl"] = current.RealizedPnL
		metrics["exposure"] = current.Exposure
		if run.StartingCash > 0 {
			metrics["total_pnl"] = current.Equity - run.StartingCash
			metrics["return_pct"] = (current.Equity/run.StartingCash - 1) * 100
		}
	}
	peak := 0.0
	maxDD := 0.0
	for _, point := range series {
		if point.Equity > peak {
			peak = point.Equity
		}
		if peak > 0 {
			dd := (point.Equity/peak - 1) * 100
			if dd < maxDD {
				maxDD = dd
			}
		}
	}
	metrics["max_drawdown_pct"] = maxDD
	periods := backtestPeriodsPerYearForRun(run)
	if sharpe, ok := backtestSharpeRatioWithPeriods(series, periods); ok {
		metrics["sharpe_ratio"] = sharpe
	}
	returns := backtestEquityReturns(series)
	if len(returns) > 1 {
		mean, volatility, downside := returnMoments(returns)
		metrics["annualized_return_pct"] = mean * periods * 100
		metrics["annualized_volatility_pct"] = volatility * math.Sqrt(periods) * 100
		if downside > 0 {
			metrics["sortino_ratio"] = mean / downside * math.Sqrt(periods)
		}
	}
	if current != nil && run.StartingCash > 0 && current.Equity > 0 && len(returns) > 0 {
		years := float64(len(returns)) / periods
		if years > 0 {
			cagr := math.Pow(current.Equity/run.StartingCash, 1/years) - 1
			metrics["cagr_pct"] = cagr * 100
			if maxDD < 0 {
				metrics["calmar_ratio"] = cagr / math.Abs(maxDD/100)
			}
		}
	}
	metrics["orders"] = float64(len(orders))
	turnover := 0.0
	for _, order := range orders {
		if order != nil && order.FilledQty > 0 && order.AvgFillPrice > 0 {
			turnover += order.FilledQty * order.AvgFillPrice
		}
	}
	if run.StartingCash > 0 {
		metrics["turnover_pct"] = turnover / run.StartingCash * 100
	}
	return metrics
}

func backtestEquityReturns(series []*BacktestSnapshot) []float64 {
	returns := make([]float64, 0, len(series)-1)
	prev := 0.0
	for _, point := range series {
		if point == nil || point.Equity <= 0 {
			continue
		}
		if prev > 0 {
			returns = append(returns, point.Equity/prev-1)
		}
		prev = point.Equity
	}
	return returns
}

func returnMoments(returns []float64) (mean, volatility, downside float64) {
	for _, value := range returns {
		mean += value
	}
	mean /= float64(len(returns))
	for _, value := range returns {
		delta := value - mean
		volatility += delta * delta
		if value < 0 {
			downside += value * value
		}
	}
	volatility = math.Sqrt(volatility / float64(len(returns)-1))
	downside = math.Sqrt(downside / float64(len(returns)))
	return
}

func backtestSharpeRatioWithPeriods(series []*BacktestSnapshot, periods float64) (float64, bool) {
	returns := backtestEquityReturns(series)
	if len(returns) < 2 {
		return 0, false
	}
	mean := 0.0
	for _, r := range returns {
		mean += r
	}
	mean /= float64(len(returns))
	variance := 0.0
	for _, r := range returns {
		d := r - mean
		variance += d * d
	}
	variance /= float64(len(returns) - 1)
	if variance <= 0 {
		return 0, false
	}
	return mean / math.Sqrt(variance) * math.Sqrt(periods), true
}

func backtestPeriodsPerYearForRun(run *BacktestRun) float64 {
	cryptoOnly := len(run.Symbols) > 0
	for _, symbol := range run.Symbols {
		if inferAssetClass(symbol) != "crypto" {
			cryptoOnly = false
			break
		}
	}
	if cryptoOnly {
		return backtestPeriodsPerYear(run.Interval)
	}
	switch strings.ToLower(strings.TrimSpace(run.Interval)) {
	case "1m":
		return 252 * 390
	case "5m":
		return 252 * 78
	case "15m":
		return 252 * 26
	case "1h":
		return 252 * 6.5
	case "4h":
		return 252 * 2
	case "1w":
		return 52
	default:
		return 252
	}
}

func backtestPeriodsPerYear(interval string) float64 {
	switch strings.ToLower(strings.TrimSpace(interval)) {
	case "1m":
		return 365 * 24 * 60
	case "5m":
		return 365 * 24 * 12
	case "15m":
		return 365 * 24 * 4
	case "1h":
		return 365 * 24
	case "4h":
		return 365 * 6
	case "1w":
		return 365.0 / 7.0
	default:
		return 365
	}
}

func backtestSummaryPrices(run *BacktestRun) []map[string]any {
	raw, ok := run.Summary["prices"].([]any)
	if !ok {
		if typed, ok := run.Summary["prices"].([]map[string]any); ok {
			return typed
		}
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if row, ok := item.(map[string]any); ok {
			out = append(out, row)
		}
	}
	return out
}

func backtestDirective(run *BacktestRun) string {
	return fmt.Sprintf(`You are running inside an isolated trading backtest.
Only use the trading MCP tools in this environment. Evaluate the portfolio one replay step at a time.
At each replay message, inspect portfolio %d, review prices/positions/orders, and place paper orders only when the mandate justifies it.
Always write a short journal note explaining the decision, including when you choose to do nothing.`, run.EnvironmentPortfolioID)
}

func backtestStepPrompt(run *BacktestRun, step int, prices []map[string]any) string {
	replayAt := backtestReplayTime(run, step)
	return fmt.Sprintf("Backtest replay step %d/%d for environment portfolio %d. Replay interval: %s. Replay time: %s. Current prices: %v. Inspect the portfolio, decide whether to trade, and journal your rationale.",
		step, run.TotalSteps, run.EnvironmentPortfolioID, run.Interval, replayAt.Format(time.RFC3339), prices)
}

func backtestMarks(run *BacktestRun, step int) ([]map[string]any, error) {
	if run == nil {
		return nil, errors.New("backtest run required")
	}
	if step <= 0 {
		return nil, fmt.Errorf("backtest step must be positive, got %d", step)
	}
	return dbBacktestMarketMarks(globalCtx.AppDB(), run.ID, step, run.Symbols)
}

func captureBacktestMarketBarsAdjusted(parent context.Context, symbols []string, interval string, startAt, endAt time.Time, adjustmentMode string) ([]*BacktestMarketBar, int, string, error) {
	var out struct {
		Bars   []*BacktestMarketBar `json:"bars"`
		Steps  int                  `json:"steps"`
		Source string               `json:"source"`
	}
	if parent == nil {
		parent = context.Background()
	}
	call := func(batch []string) ([]*BacktestMarketBar, int, string, error) {
		out.Bars, out.Steps, out.Source = nil, 0, ""
		err := sdk.CallAppResultContext(parent, globalCtx.PlatformAPI(), "trading", "market_bars_capture", map[string]any{"symbols": batch, "interval": interval, "start_at": startAt.Format(time.RFC3339), "end_at": endAt.Format(time.RFC3339), "adjustment_mode": adjustmentMode}, &out)
		return out.Bars, out.Steps, out.Source, err
	}
	batches := captureBatches(symbols, interval, startAt, endAt)
	if len(batches) == 1 {
		return call(symbols)
	}
	var parts [][]*BacktestMarketBar
	source := ""
	for _, batch := range batches {
		bars, _, src, err := call(batch)
		if err != nil {
			return nil, 0, src, err
		}
		if source == "" {
			source = src
		} else if src != source {
			source = "mixed"
		}
		parts = append(parts, bars)
	}
	bars, steps := mergeCapturedBatches(parts)
	if steps == 0 {
		return nil, 0, source, errors.New("market bars have no common timestamps across symbols")
	}
	return bars, steps, source, nil
}

// captureBarBudget keeps one Trading reply well under the platform's 16 MiB
// app-call limit (a captured bar serializes to roughly 300 bytes).
const captureBarBudget = 30000

// captureBatches splits a universe so each capture call stays within budget.
func captureBatches(symbols []string, interval string, startAt, endAt time.Time) [][]string {
	step := backtestIntervalDuration(interval)
	perSymbol := 1
	if step > 0 {
		perSymbol = int(endAt.Sub(startAt)/step) + 1
	}
	size := max(1, captureBarBudget/max(perSymbol, 1))
	var out [][]string
	for i := 0; i < len(symbols); i += size {
		out = append(out, symbols[i:min(i+size, len(symbols))])
	}
	if len(out) == 0 {
		out = [][]string{symbols}
	}
	return out
}

// mergeCapturedBatches keeps the timestamps every batch shares, as Trading
// does within one capture, and renumbers steps over that common clock.
func mergeCapturedBatches(parts [][]*BacktestMarketBar) ([]*BacktestMarketBar, int) {
	common := map[int64]int{}
	for _, bars := range parts {
		seen := map[int64]bool{}
		for _, b := range bars {
			if !seen[b.T] {
				seen[b.T] = true
				common[b.T]++
			}
		}
	}
	var times []int64
	for t, n := range common {
		if n == len(parts) {
			times = append(times, t)
		}
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	index := make(map[int64]int, len(times))
	for i, t := range times {
		index[t] = i
	}
	var out []*BacktestMarketBar
	for _, bars := range parts {
		for _, b := range bars {
			if i, ok := index[b.T]; ok {
				b.Step = i + 1 // Trading numbers steps from 1
				out = append(out, b)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Step != out[j].Step {
			return out[i].Step < out[j].Step
		}
		return out[i].Symbol < out[j].Symbol
	})
	return out, len(times)
}

func normalizeBacktestAdjustmentMode(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "provider_adjusted":
		return "provider_adjusted", nil
	case "raw":
		return "raw", nil
	case "split_adjusted":
		return "split_adjusted", nil
	case "price_return":
		return "price_return", nil
	case "total_return":
		return "total_return", nil
	default:
		return "", fmt.Errorf("adjustment_mode must be provider_adjusted|raw|split_adjusted|price_return|total_return")
	}
}

func backtestMarketBarsChecksum(bars []*BacktestMarketBar) string {
	h := sha256.New()
	encoder := json.NewEncoder(h)
	encoder.SetEscapeHTML(false)
	for _, bar := range bars {
		_ = encoder.Encode(bar)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func summarizeBacktestMarketCapture(bars []*BacktestMarketBar, symbols []string, requestedStart, requestedEnd time.Time) map[string]any {
	summary := map[string]any{
		"requested_start_at": requestedStart.UTC().Format(time.RFC3339),
		"requested_end_at":   requestedEnd.UTC().Format(time.RFC3339),
		"row_count":          len(bars),
		"symbol_count":       len(cleanSymbols(symbols)),
	}
	counts := map[string]int{}
	var first, last int64
	maxStep := 0
	for _, bar := range bars {
		if bar == nil {
			continue
		}
		counts[bar.Symbol]++
		if first == 0 || bar.T < first {
			first = bar.T
		}
		if bar.T > last {
			last = bar.T
		}
		if bar.Step > maxStep {
			maxStep = bar.Step
		}
	}
	summary["bars_per_symbol"] = counts
	summary["step_count"] = maxStep
	if first > 0 {
		summary["actual_start_at"] = time.Unix(first, 0).UTC().Format(time.RFC3339)
	}
	if last > 0 {
		summary["actual_end_at"] = time.Unix(last, 0).UTC().Format(time.RFC3339)
	}
	return summary
}

func resolveBacktestRange(start, end string) (time.Time, time.Time, error) {
	now := time.Now().UTC()
	endAt := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if strings.TrimSpace(end) != "" {
		parsed, err := time.Parse("2006-01-02", strings.TrimSpace(end))
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid backtest end date %q; use YYYY-MM-DD", end)
		}
		endAt = parsed
	}
	startAt := endAt.AddDate(0, -3, 0)
	if strings.TrimSpace(start) != "" {
		parsed, err := time.Parse("2006-01-02", strings.TrimSpace(start))
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid backtest start date %q; use YYYY-MM-DD", start)
		}
		startAt = parsed
	}
	if endAt.Before(startAt) {
		return time.Time{}, time.Time{}, errors.New("backtest end date must be on or after start date")
	}
	return startAt, endAt, nil
}

func parseDateOr(value string, fallback time.Time) time.Time {
	if t, err := time.Parse("2006-01-02", strings.TrimSpace(value)); err == nil {
		return t
	}
	return fallback
}

func normalizeBacktestInterval(interval string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(interval))
	if v == "" {
		v = "1d"
	}
	switch v {
	case "1m", "5m", "15m", "1h", "4h", "1d", "1w":
		return v, nil
	default:
		return "", fmt.Errorf("unsupported backtest interval %q; use 1m, 5m, 15m, 1h, 4h, 1d, or 1w", interval)
	}
}

func backtestReplayTime(run *BacktestRun, step int) time.Time {
	if run != nil && globalCtx != nil && globalCtx.AppDB() != nil {
		if replayAt, ok := dbBacktestMarketStepTime(globalCtx.AppDB(), run.ID, step); ok {
			return replayAt
		}
	}
	start := parseDateOr(run.StartAt, time.Now().UTC())
	if step < 1 {
		step = 1
	}
	switch strings.ToLower(strings.TrimSpace(run.Interval)) {
	case "1m", "5m", "15m", "1h", "4h":
		return start.Add(time.Duration(step-1) * backtestIntervalDuration(run.Interval))
	case "1w":
		return time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, (step-1)*7)
	default:
		return time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, step-1)
	}
}

func backtestIntervalDuration(interval string) time.Duration {
	switch strings.ToLower(strings.TrimSpace(interval)) {
	case "1m":
		return time.Minute
	case "5m":
		return 5 * time.Minute
	case "15m":
		return 15 * time.Minute
	case "1h":
		return time.Hour
	case "4h":
		return 4 * time.Hour
	case "1w":
		return 7 * 24 * time.Hour
	default:
		return 24 * time.Hour
	}
}

func cleanSymbols(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, symbol := range in {
		s := strings.ToUpper(strings.TrimSpace(symbol))
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func portfolioAgentIDInt(ref string) int64 {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return 0
	}
	if i := strings.LastIndex(ref, ":"); i >= 0 {
		ref = ref[i+1:]
	}
	n, _ := strconv.ParseInt(ref, 10, 64)
	return n
}

func anyFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		n, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return n
	default:
		return 0
	}
}

func emitBacktest(topic string, runID int64, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["backtest_id"] = runID
	emit(topic, data)
}
