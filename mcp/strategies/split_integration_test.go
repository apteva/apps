//go:build integration

package main

import (
	"bytes"

	"encoding/json"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"

	"testing"
	"time"
)

// A small gateway supplies the same authenticated app identity as Server.
// Both applications run their production binaries with separate SQLite files.
func TestSeparateAppsStrategyExecutesThroughTrading(t *testing.T) {
	tradingDB := filepath.Join(t.TempDir(), "trading.db")
	strategiesDB := filepath.Join(t.TempDir(), "strategies.db")

	trading := tk.SpawnSidecar(t, "../trading", tk.WithProjectID("test-proj"), tk.WithEnv("APTEVA_INSTALL_ID", "11"), tk.WithEnv("DB_PATH", tradingDB), tk.WithConfig(map[string]string{"pricing_provider": "mock", "bootstrap_demo": "false", "tick_seconds": "1"}))
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/apps/trading/call") {
			http.Error(w, "unexpected callback "+r.URL.Path, 404)
			return
		}
		var body struct {
			Tool  string         `json:"tool"`
			Input map[string]any `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}

		rpc, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": body.Tool, "arguments": body.Input}})
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, trading.URL()+"/mcp", bytes.NewReader(rpc))
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+trading.Token())
		req.Header.Set(sdk.HeaderBoundCallerAppName, "strategies")
		req.Header.Set(sdk.HeaderBoundCallerInstallID, "10")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		defer resp.Body.Close()
		const gatewayCap = 16 << 20
		payload, err := io.ReadAll(io.LimitReader(resp.Body, gatewayCap+1))
		if err != nil || len(payload) > gatewayCap {
			http.Error(w, "app response too large", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(payload)
	}))
	defer gateway.Close()
	strategies := tk.SpawnSidecar(t, ".", tk.WithProjectID("test-proj"), tk.WithEnv("APTEVA_INSTALL_ID", "10"), tk.WithEnv("APTEVA_GATEWAY_URL", gateway.URL), tk.WithEnv("DB_PATH", strategiesDB))
	portfolio := trading.MCP("portfolio_create", map[string]any{"name": "Team portfolio", "allowed_classes": []string{"crypto"}, "starting_cash": 100000})
	id := portfolio["portfolio_id"].(float64)
	definition := targetDefinition([]string{"BTC-USD"}, "1d", .01)
	saved := strategies.MCP("strategy_create", map[string]any{"name": "Boundary test", "status": "active", "definition": definition})
	sid := saved["strategy"].(map[string]any)["id"].(float64)
	strategies.MCP("strategy_assign", map[string]any{"portfolio_id": id, "strategy_id": sid})
	deadline := time.Now().Add(25 * time.Second)
	var orders []any
	for time.Now().Before(deadline) {
		out := trading.MCP("orders_list", map[string]any{"portfolio_id": id, "status": "all"})
		orders, _ = out["orders"].([]any)
		if len(orders) > 0 && orders[0].(map[string]any)["status"] == "filled" {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if len(orders) != 1 {
		t.Fatalf("wanted exactly one order in Trading, got %#v", orders)
	}
	order := orders[0].(map[string]any)
	if order["status"] != "filled" || order["origin_app"] != "strategies" || order["origin_install_id"] != float64(10) || order["external_strategy_id"] != sid || order["decision_ref"] == "" {
		t.Fatalf("missing fill or attribution across apps: %#v", order)
	}
	summary := strategies.MCP("account_summary", map[string]any{"portfolio_id": id})
	authoritative := trading.MCP("account_summary", map[string]any{"portfolio_id": id})
	if summary["cash"] != authoritative["cash"] {
		t.Fatalf("Strategies returned a second balance ledger: %#v / %#v", summary, authoritative)
	}
	var status map[string]any
	if resp := strategies.POST(fmt.Sprintf("/portfolios/%.0f/orders", id), map[string]any{"qty": 100}, &status); resp.Status != 404 {
		t.Fatalf("Strategies exposes an execution HTTP route: %d", resp.Status)
	}
	tools, err := trading.MCPRaw("tools/list", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range tools["tools"].([]any) {
		if entry.(map[string]any)["name"] == "strategy_create" {
			t.Fatal("Trading advertises strategy authoring")
		}
	}

	// Trading is now authoritative. Verify strategy attribution through the current read API.
	if orders[0].(map[string]any)["external_strategy_version"] != float64(1) {
		t.Fatal("missing strategy version")
	}

	// A simulation report travels to Trading but cannot change the paper account.
	var tape []any
	for j := 0; j < 7; j++ {
		at := time.Date(2026, 1, 5+j, 0, 0, 0, 0, time.UTC)
		price := 100 + float64(j)
		tape = append(tape, ruleQuote(fmt.Sprintf("q%d", j), "BTC-USD", at, price), ruleBar(fmt.Sprintf("b%d", j), "BTC-USD", "1d", at, price, price+1, price, price+1))
	}
	bt := strategies.MCP("strategy_backtest_create", map[string]any{"portfolio_id": id, "strategy_id": sid, "starting_cash": 100000, "inputs": tape})["backtest"].(map[string]any)
	runID := bt["id"]
	strategies.MCP("backtest_control", map[string]any{"backtest_id": runID, "action": "run"})
	deadline = time.Now().Add(10 * time.Second)
	for {
		bt = strategies.MCP("backtest_control", map[string]any{"backtest_id": runID, "action": "status"})["backtest"].(map[string]any)
		if bt["status"] == "completed" {
			break
		}
		if bt["status"] == "failed" || time.Now().After(deadline) {
			t.Fatal(bt["error"], bt["status"])
		}
		time.Sleep(50 * time.Millisecond)
	}
	reqBody := map[string]any{"action": "run", "source_backtest_id": runID, "config": map[string]any{"method": "block", "block": 2, "paths": 1000}}
	for k := 0; k < 2; k++ {
		result := strategies.MCP("strategy_simulations", reqBody)
		if result["published"] != true {
			t.Fatal("paper report was not delivered", result["warning"])
		}
	}
	reports := trading.MCP("paper_risk_reports", map[string]any{"portfolio_id": id})["reports"].([]any)
	if len(reports) != 1 || reports[0].(map[string]any)["source_backtest_id"] != runID {
		t.Fatal("missing or duplicate report")
	}
	if trading.MCP("account_summary", map[string]any{"portfolio_id": id})["cash"] != authoritative["cash"] {
		t.Fatal("simulation changed cash")
	}

	// An independent book uses only streamed observations and the paper contract ledger.
	now := time.Now().UTC()
	spec := map[string]any{"symbol": "SIM", "source": "stream", "timeframe": "5m", "timezone": "UTC", "session_start": now.Add(-time.Hour).Format("15:04"), "flatten_at": now.Add(time.Hour).Format("15:04"), "multiplier": 10, "currency_rate": 1, "tick": 0.25, "margin_fraction": 0.1, "starting_cash": 10000, "max_contracts": 10}
	var program map[string]any
	if err := json.Unmarshal([]byte(`{"program":{"version":"trading-rules/1","symbols":["SIM"],"timeframe":"5m","timezone":"UTC","rules":[{"id":"short","on":"bar.close","when":{"op":">","args":[{"metric":"feature","feature":"flow","field":"high_aggression"},{"value":1}]},"actions":[{"kind":"enter","side":"sell","stop":{"value":102},"reward_risk":1,"sizing":{"mode":"fixed_risk","amount":40}}]}]}}`), &program); err != nil {
		t.Fatal(err)
	}
	saved = strategies.MCP("strategy_create", map[string]any{"name": "Feature test", "definition": program})
	contractID := saved["strategy"].(map[string]any)["id"]
	strategies.MCP("strategy_contract_assign", map[string]any{"book": "boundary", "strategy_id": contractID, "spec": spec})
	publish := func(px float64, bar bool) map[string]any {
		frame := map[string]any{"at": time.Now().UTC().Format(time.RFC3339Nano), "source": "integration", "bid": px, "ask": px}
		if bar {
			frame["open"] = 100
			frame["high"] = 101
			frame["low"] = 99
			frame["close"] = 100
			frame["features"] = map[string]any{"flow": map[string]any{"high_aggression": 5}}
		}
		return trading.MCP("contract_paper", map[string]any{"book": "boundary", "action": "publish", "symbol": "SIM", "frame": frame})
	}
	publish(100, true)
	deadline = time.Now().Add(16 * time.Second)
	for {
		snapshot := trading.MCP("contract_paper", map[string]any{"book": "boundary", "action": "get"})
		if snapshot["pending"] != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no scheduled entry: %+v", strategies.MCP("strategy_contract_list", map[string]any{}))
		}
		time.Sleep(250 * time.Millisecond)
	}
	publish(100, false)
	closed := publish(98, false)
	if closed["cash"] != float64(10040) || len(closed["recent_fills"].([]any)) != 2 {
		t.Fatalf("missing short paper round trip: %+v", closed)
	}

}

func TestSidecar_ImportsObservedBidAskCSV(t *testing.T) {
	sc := tk.SpawnSidecar(t, ".", tk.WithProjectID("test-proj"), tk.WithConfig(map[string]string{}))
	out := sc.MCP("market_data_import", map[string]any{"symbol": "XAUUSD", "streams": []map[string]any{{"kind": "quotes", "source": "synthetic_integration", "csv": "timestamp,bid,ask\n2025-01-02T10:00:00Z,2600,2600.2\n"}}})
	inputs, ok := out["inputs"].([]any)
	if !ok || len(inputs) != 1 || out["input_sha256"] == "" {
		t.Fatal("binary MCP import lacks sourced observations", out)
	}
	data := inputs[0].(map[string]any)["data"].(map[string]any)
	if data["bid"] != float64(2600) || data["ask"] != 2600.2 {
		t.Fatal("binary MCP import changed executable prices", data)
	}
}
