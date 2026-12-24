package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"
)

func TestArbitrageWorkerCommitsAndIsolatesFailures(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	spec := arb.VenueSpec{Policy: "gap", Notional: 1000, Accounts: []arb.VenueAccount{{Venue: "kraken", Currency: "USD", Amount: 5000}, {Venue: "binance", Currency: "BTC", Amount: 5}, {Venue: "binance", Currency: "USDT", Amount: 10}},
		Routes: []arb.VenueRoute{{Name: "btc", A: "kraken:spot:BTC-USD", B: "binance:spot:BTC-USDT"}}, Fees: map[string]float64{"kraken:spot": 10, "binance:spot": 10}}
	if err := spec.Normalize(); err != nil {
		t.Fatal(err)
	}
	good, bad := arb.NewVenueBook("good", "forward", spec, at), arb.NewVenueBook("bad", "forward", spec, at)
	good.Revision, bad.Revision, bad.Model = 1, 1, "venue-paper/0"
	frames := []arb.VenueFrame{}
	for i := 1; i <= 3; i++ {
		now := at.Add(time.Duration(i) * time.Minute)
		s := func(p float64) arb.VenueSnap {
			return arb.VenueSnap{Bids: []arb.VenueLevel{{p - 0.1, 9}}, Asks: []arb.VenueLevel{{p + 0.1, 9}}, At: now}
		}
		frames = append(frames, arb.VenueFrame{Seq: int64(i), At: now, Rates: map[string]arb.VenueRate{"USDT": {USD: 1, At: now}}, Snaps: map[string]arb.VenueSnap{"kraken:spot:BTC-USD": s(1000), "binance:spot:BTC-USDT": s(1010)}})
	}
	var failed string
	var plan arb.Plan
	rpc := func(args map[string]any, out any) error {
		reply := map[string]any{}
		switch args["action"] {
		case "next":
			skip := args["skip"].([]string)
			if len(skip) == 0 {
				reply["state"] = bad
			} else if plan.Checkpoint == "" {
				reply["state"] = good
			}
		case "tape":
			blob, err := rules.SealPacket(frames)
			if err != nil {
				return err
			}
			reply["data"] = blob
		case "commit":
			raw, err := base64.StdEncoding.DecodeString(args["data"].(string))
			if err != nil {
				return err
			}
			if err := rules.OpenPacket(raw, &plan, 1<<20); err != nil {
				return err
			}
			reply["committed"] = true
		case "fail":
			failed = args["book"].(string)
		default:
			return errors.New("unexpected action")
		}
		raw, err := json.Marshal(reply)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, out)
	}
	if err := processArbitrage(context.Background(), rpc); err == nil || failed != "bad" {
		t.Fatal("the version mismatch must be reported:", err)
	}
	if len(plan.Decisions) == 0 || plan.Decisions[0].Dir != 1 || plan.Through != 3 {
		t.Fatalf("%+v", plan)
	}
}
