package main

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Replies are cut-down copies of real ones. Units are where venues differ most,
// and a wrong unit looks exactly like a huge price gap.
var wideReplies = map[string]string{
	"/api/v1/contracts/active":      `{"data":[{"symbol":"LINKUSDTM","baseCurrency":"LINK","quoteCurrency":"USDT","isInverse":false,"status":"Open","expireDate":null,"multiplier":0.1,"fundingFeeRate":-0.0001,"fundingRateGranularity":28800000,"nextFundingRateDateTime":1798128000000},{"symbol":"XBTUSDM","baseCurrency":"XBT","quoteCurrency":"USD","isInverse":true,"status":"Open","multiplier":-1}]}`,
	"/api/v1/allTickers":            `{"data":[{"symbol":"LINKUSDTM","bestBidPrice":"7.88","bestAskPrice":"7.89"},{"symbol":"XBTUSDM","bestBidPrice":"1","bestAskPrice":"2"}]}`,
	"/api/v1/level2/depth20":        `{"data":{"bids":[[7.88,100],[7.87,50]],"asks":[[7.89,30]]}}`,
	"/fapi/v1/ticker/bookTicker":    `[{"symbol":"1000PEPEUSDT","bidPrice":"0.0039","askPrice":"0.00391"},{"symbol":"BTCUSDT_270326","bidPrice":"1","askPrice":"2"},{"symbol":"DEADUSDT","bidPrice":"0","askPrice":"0"}]`,
	"/fapi/v1/premiumIndex":         `[{"symbol":"1000PEPEUSDT","lastFundingRate":"0.0001","nextFundingTime":1798128000000},{"symbol":"DEADUSDT","lastFundingRate":"0","nextFundingTime":1798128000000}]`,
	"/fapi/v1/fundingInfo":          `[{"symbol":"1000PEPEUSDT","fundingIntervalHours":4}]`,
	"/fapi/v1/depth":                `{"bids":[["0.0039","1000"]],"asks":[["0.00391","2000"]]}`,
	"/derivatives/api/v3/tickers":   `{"tickers":[{"symbol":"PF_LINKUSD","tag":"perpetual","pair":"LINK:USD","markPrice":8,"bid":7.99,"ask":8.01,"fundingRate":-0.00008,"suspended":false},{"symbol":"FF_X","tag":"week","pair":"X:USD","markPrice":1,"bid":1,"ask":2}]}`,
	"/derivatives/api/v3/orderbook": `{"orderBook":{"bids":[[0.2,1],[7.99,5]],"asks":[[8.01,3],[9,1]]}}`,
	"/api/v1/orderBookDetails":      `{"order_book_details":[{"symbol":"LINK","market_id":8,"status":"active","last_trade_price":7.9,"daily_quote_token_volume":50000}],"spot_order_book_details":[]}`,
	"/api/v1/funding-rates":         `{"funding_rates":[{"market_id":8,"exchange":"binance","rate":0.5},{"market_id":8,"exchange":"lighter","rate":0.00008}]}`,
	"/api/v1/fundings":              `{"fundings":[{"timestamp":1797508800,"rate":"0.0012","direction":"long"},{"timestamp":1797512400,"rate":"0.0012","direction":"short"}]}`,
	"/v2/tickers":                   `[["tBTCUSD",100,1,101,1],["tPEPE:UST",0.1,1,0.2,1],["tBTCF0:USTF0",1,1,2,1],["fUSD",1]]`,
	"/v2/book/tBTCUSD/P0":           `[[100,1,2],[101,1,-3]]`,
	"/markets/LINK_USDT/orderBook":  `{"bids":["7.8","1","7.7","2"],"asks":["7.9","3"]}`,
}

func wideTestFeeds(t *testing.T) *wideFeeds {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, ok := wideReplies[r.URL.Path]; ok {
			w.Write([]byte(body))
			return
		}
		http.Error(w, "missing "+r.URL.Path, 404)
	}))
	t.Cleanup(srv.Close)
	f := newWideFeeds(newVenueFeeds())
	for k := range f.base {
		f.base[k] = srv.URL
	}
	return f
}

func TestWideUnits(t *testing.T) {
	f, ctx := wideTestFeeds(t), context.Background()
	near := func(name string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > math.Abs(want)*1e-9 {
			t.Errorf("%s: got %g want %g", name, got, want)
		}
	}
	rows := map[string][]WideMarket{}
	for _, a := range wideAdapters {
		k := a.venue + ":" + a.kinds
		switch k {
		case "kucoin:perp", "binance:perp", "kraken:perp", "lighter:", "bitfinex:spot":
			got, err := a.fetch(ctx, f)
			if err != nil {
				t.Fatal(k, err)
			}
			rows[k] = got
		}
	}
	for k, n := range map[string]int{"kucoin:perp": 1, "binance:perp": 1, "kraken:perp": 1, "lighter:": 1, "bitfinex:spot": 2} {
		if len(rows[k]) != n {
			t.Fatalf("%s: %d rows, want %d: %+v", k, len(rows[k]), n, rows[k])
		}
	}
	ku := rows["kucoin:perp"][0]
	s, err := f.book(ctx, ku)
	if err != nil {
		t.Fatal(err)
	}
	near("KuCoin contracts to coins", s.Bids[0][1], 10)
	near("KuCoin interval", ku.Hours, 8)
	pepe := rows["binance:perp"][0]
	if pepe.Coin != "PEPE" || pepe.Unit != 1000 || pepe.Hours != 4 {
		t.Fatalf("%+v", pepe)
	}
	near("1000PEPE price", pepe.Bid, 0.0000039)
	if s, err = f.book(ctx, pepe); err != nil {
		t.Fatal(err)
	}
	near("1000PEPE size", s.Asks[0][1], 2e6)
	kr := rows["kraken:perp"][0]
	near("Kraken dollars to a rate", kr.Rate, -0.00001)
	if s, err = f.book(ctx, kr); err != nil {
		t.Fatal(err)
	}
	near("Kraken lists bids from the bottom", s.Bids[0][0], 7.99)
	li := rows["lighter:"][0]
	near("Lighter 8 h rate to hourly", li.Rate, 0.00001)
	pays, err := f.funding(ctx, li, time.Unix(1797500000, 0), time.Unix(1797600000, 0))
	if err != nil || len(pays) != 2 {
		t.Fatal(pays, err)
	}
	near("Lighter percent", pays[0].Rate, 0.000012)
	near("Lighter shorts pay", pays[1].Rate, -0.000012)
	if q := rows["bitfinex:spot"][1].Quote; q != "USDT" {
		t.Errorf("Bitfinex UST is Tether, got %s", q)
	}
	if s, err = f.book(ctx, rows["bitfinex:spot"][0]); err != nil || s.Asks[0][1] != 3 {
		t.Fatal(s, err)
	}
	if s, err = f.book(ctx, WideMarket{Venue: "poloniex", Kind: "spot", Symbol: "LINK_USDT"}); err != nil || s.Bids[1][1] != 2 {
		t.Fatal(s, err)
	}
}

func TestWideNames(t *testing.T) {
	for in, want := range map[string]struct {
		coin string
		unit float64
		ok   bool
	}{"1000PEPE": {"PEPE", 1000, true}, "kBONK": {"BONK", 1000, true}, "KAS": {"KAS", 1, true}, "1MBABYDOGE": {"BABYDOGE", 1e6, true}, "1INCH": {"1INCH", 1, true}, "XBT": {"BTC", 1, true}, "BTC3L": {"BTC3L", 1, false}, "1000000MOG": {"MOG", 1e6, true}} {
		if c, u, ok := wideCoin(in); c != want.coin || u != want.unit || ok != want.ok {
			t.Errorf("%s: %s %g %v", in, c, u, ok)
		}
	}
	for in, want := range map[string]string{"BTCUSDT": "BTC/USDT", "ethfdusd": "ETH/FDUSD", "BTCUSD1": "BTC/USD1", "ETHBTC": "/", "USDT": "/"} {
		if b, q := splitPair(in); b+"/"+q != want {
			t.Errorf("%s: %s/%s", in, b, q)
		}
	}
}

func TestWideAverageUsesTimeNotCount(t *testing.T) {
	// The interval shrank from 8 h to 4 h. A plain mean would double the income.
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := []VenueFunding{}
	for _, h := range []int{0, 8, 16, 24, 28, 32, 36, 40, 44} {
		rows = append(rows, VenueFunding{At: at.Add(time.Duration(h) * time.Hour), Rate: 0.0001})
	}
	h, err := averageFunding(rows, 4)
	if err != nil || h.Hours != 48 || math.Abs(h.Hourly-0.0009/48) > 1e-15 {
		t.Fatal(h, err)
	}
}

func TestWideCoins(t *testing.T) {
	f := newWideFeeds(newVenueFeeds())
	var ku coinList
	for _, l := range coinLists {
		if l.venue == "kucoin" {
			ku = l
		}
	}
	doc := map[string]any{"data": []any{map[string]any{"currency": "LINK", "chains": []any{
		map[string]any{"chainId": "eth", "contractAddress": "0x514910771AF9Ca656af840dff83E8264EcF986CA", "isDepositEnabled": true, "isWithdrawEnabled": false, "withdrawalMinFee": "0.25"}}}}}
	c := readCoins(ku, doc)
	n := c["LINK"]["ethereum"]
	if n.In != 1 || n.Out != -1 || n.Fee != 0.25 || n.Address != strings.ToLower(n.Address) {
		t.Fatalf("%+v", c)
	}
	f.tokens = wideTokens(map[string]map[string]WideCoin{"kucoin": c, "gate": c}, nil)
	if len(f.tokens) != 1 {
		t.Fatalf("one contract listed twice must be followed once: %v", f.tokens)
	}
}

func TestWidePaperMarket(t *testing.T) {
	f := newWideFeeds(newVenueFeeds())
	if _, err := validVenueMarket("bitget:perp:LINK-USDT"); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"dex-base:swap:LINK-USDT", "nowhere:spot:LINK-USDT", "bitget:spot:LINK-XYZ"} {
		if _, err := validVenueMarket(k); err == nil {
			t.Errorf("%s was accepted", k)
		}
	}
	m := VenueMarket{"mexc", "spot", "PEPE", "USDT"}
	if _, err := f.pick(m); err == nil {
		t.Error("no sweep yet")
	}
	f.sweep = &WideSweep{At: time.Now(), Markets: []WideMarket{{Venue: "mexc", Kind: "spot", Coin: "PEPE", Quote: "USDT", Symbol: "1000PEPEUSDT", Unit: 1000}, {Venue: "mexc", Kind: "spot", Coin: "PEPE", Quote: "USDT", Symbol: "PEPEUSDT"}}}
	f.remember(f.sweep)
	if w, err := f.pick(m); err != nil || w.Symbol != "PEPEUSDT" {
		t.Fatal(w, err)
	}
	// One failed list does not stop a book; a long absence does.
	both, at := f.sweep.Markets, f.sweep.At
	f.sweep = &WideSweep{At: at.Add(time.Minute)}
	f.remember(f.sweep)
	if _, err := f.pick(m); err != nil {
		t.Error("lost after one reading:", err)
	}
	f.sweep = &WideSweep{At: at.Add(listingKeep + time.Second)}
	f.remember(f.sweep)
	if _, err := f.pick(m); err == nil {
		t.Error("a delisted market is still offered")
	}
	f.sweep = &WideSweep{At: at, Markets: both[:1]}
	f.remember(f.sweep)
	if !f.renamed(m) {
		t.Error("only 1000PEPE is listed")
	}
}

func TestWideStopsAskingAfterARefusal(t *testing.T) {
	asked, code := 0, 403
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.WriteHeader(code)
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	f := newWideFeeds(newVenueFeeds())
	for _, host := range []string{"mexc", "gate"} {
		f.base[host], asked = srv.URL, 0
		for range 3 {
			if _, err := f.pull(context.Background(), host, "/x", nil); err == nil {
				t.Fatal("a refusal is an error")
			}
		}
		if (host == "mexc") != (asked == 1) {
			t.Errorf("%s: asked %d times", host, asked)
		}
		code = 500 // an ordinary failure may be tried again
	}
}

func TestWideKeepsReadingWhenOffline(t *testing.T) {
	f := newWideFeeds(newVenueFeeds())
	for k := range f.base {
		f.base[k] = "http://127.0.0.1:1"
	}
	old := &WideSweep{At: time.Now(), Coins: 7}
	f.sweep = old
	if f.sweepAll(context.Background()) != old || f.latest() != old {
		t.Error("an offline reading replaced a good one")
	}
}

func TestPinnedSwapFollowsOneContract(t *testing.T) {
	const right, wrong = "0x1111111111111111111111111111111111111111", "0x2222222222222222222222222222222222222222"
	asked := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		in, _ := new(big.Float).SetString(q.Get("amountIn"))
		n, _ := in.Float64()
		if token := q.Get("tokenOut"); strings.EqualFold(token, baseUSDC) {
			n = n / 1e18 * 2 * 0.99 * 1e6
		} else {
			asked = token
			n = n / 1e6 / 2 * 0.99 * 1e18
		}
		fmt.Fprintf(w, `{"data":{"routeSummary":{"amountOut":"%.0f","gasUsd":"0.01"}}}`, n)
	}))
	defer srv.Close()
	f := newWideFeeds(newVenueFeeds())
	f.base["kyber"] = srv.URL
	none := func() float64 { return 0 }
	m, err := validVenueMarket("dex-base:swap:ABC-USDC")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validVenueMarket("dex-base:swap:ABC-USDT"); err == nil {
		t.Error("accepted another dollar token")
	}
	if _, err := f.pinnedSwap(context.Background(), m, right, none); err == nil {
		t.Error("priced a token nobody listed")
	}
	f.index = map[string]WideMarket{}
	for _, a := range []string{wrong, right} {
		x := WideMarket{Venue: "dex-base", Kind: "swap", Coin: "ABC", Quote: "USDC", Symbol: a, Bid: 2, Ask: 2}
		f.index[x.Key()] = x
	}
	s, err := f.pinnedSwap(context.Background(), m, right, none)
	if err != nil || asked != right || math.Abs(s.Mid()-2) > 0.05 {
		t.Fatal(s, asked, err)
	}
	f.index = nil // no longer among the liquid tokens
	if _, err := f.pinnedSwap(context.Background(), m, right, none); err != nil {
		t.Error("a held token must stay sellable:", err)
	}
	f.pinned = map[string]WideMarket{} // and after a restart
	if _, err := f.pinnedSwap(context.Background(), m, right, func() float64 { return 2.1 }); err != nil {
		t.Error("lost the price at a restart:", err)
	}
}

func TestRecorderKeepsPinnedTokens(t *testing.T) {
	db := newTestCtx(t).AppDB()
	const k, token = "dex-solana:swap:ABC-USDC", "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
	record := func(config map[string]any) error {
		_, err := venueAction(db, "p", map[string]any{"action": "record", "config": config}, true)
		return err
	}
	if record(map[string]any{"markets": []string{k}}) == nil {
		t.Error("recorded a swap without its contract")
	}
	if err := record(map[string]any{"markets": []string{k}, "tokens": map[string]string{k: token}}); err != nil {
		t.Fatal(err)
	}
	if err := record(map[string]any{"markets": []string{k, "binance:perp:BTC-USDT"}}); err != nil {
		t.Fatal("editing the list lost the contract:", err)
	}
	if err := record(map[string]any{"markets": []string{"binance:perp:BTC-USDT"}}); err != nil {
		t.Fatal(err)
	}
	if c, _, _, _, _ := readVenueRecorder(db, "p"); len(c.Tokens) != 0 {
		t.Error("kept the contract of a market it dropped")
	}
}
