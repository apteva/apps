package main

// Every market on every reachable venue, discovered from the venues' own
// lists. Public, keyless endpoints only: no credentials and no order methods.
//
// The sweep is a coarse net: one cheap request per venue returns the best
// prices of all its markets. Anything interesting is then checked against real
// order books (venue_wide_check.go) before it is worth showing to anyone.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type wideAdapter struct {
	venue string
	kinds string
	fetch func(context.Context, *wideFeeds) ([]WideMarket, error)
}

type wideMemo struct {
	at    time.Time
	value any
}

type wideFeeds struct {
	*venueFeeds
	memoMu sync.Mutex
	memos  map[string]wideMemo
	loads  map[string]*sync.Mutex
	hosts  map[string]chan struct{}
	paused map[string]time.Time // hosts that refused us

	pinned  map[string]WideMarket // swaps that paper books follow, by market key
	stateMu sync.RWMutex
	sweep   *WideSweep
	index   map[string]WideMarket
	listed  map[string]listing             // survives a failed reading
	coins   map[string]map[string]WideCoin // venue, coin
	coinsAt time.Time
	coinErr map[string]string
	tokens  []wideToken
	chain   map[string]WideMarket
	cursor  int

	running, loading sync.Mutex
}

// listing is a market as last seen, so one failed list does not stop a paper
// book that follows it.
type listing struct {
	WideMarket
	at time.Time
}

const listingKeep = 10 * time.Minute

func listingKey(venue, kind, coin, quote string) string {
	return venue + ":" + kind + ":" + coin + "-" + quote
}

func newWideFeeds(base *venueFeeds) *wideFeeds {
	for k, u := range map[string]string{
		"aster": "https://fapi.asterdex.com", "kucoin": "https://api.kucoin.com", "kucoin-perp": "https://api-futures.kucoin.com",
		"gate": "https://api.gateio.ws", "mexc": "https://api.mexc.com", "mexc-perp": "https://contract.mexc.com",
		"bitget": "https://api.bitget.com", "htx": "https://api.huobi.pro", "htx-perp": "https://api.hbdm.com",
		"kraken-perp": "https://futures.kraken.com", "coinbase-list": "https://api.coinbase.com", "bitstamp": "https://www.bitstamp.net",
		"bitfinex": "https://api-pub.bitfinex.com", "cryptocom": "https://api.crypto.com", "coinone": "https://api.coinone.co.kr",
		"bitbank": "https://public.bitbank.cc", "bitvavo": "https://api.bitvavo.com", "whitebit": "https://whitebit.com",
		"poloniex": "https://api.poloniex.com", "xt": "https://sapi.xt.com", "bingx": "https://open-api.bingx.com",
		"binanceus": "https://api.binance.us", "btcturk": "https://api.btcturk.com", "bitso": "https://api.bitso.com",
		"luno": "https://api.luno.com", "phemex": "https://api.phemex.com", "dydx": "https://indexer.dydx.trade",
		"lighter": "https://mainnet.zklighter.elliot.ai", "dexscreener": "https://api.dexscreener.com",
		"kyber": "https://aggregator-api.kyberswap.com", "jupiter": "https://lite-api.jup.ag",
	} {
		base.base[k] = u
	}
	f := &wideFeeds{venueFeeds: base, memos: map[string]wideMemo{}, loads: map[string]*sync.Mutex{}, hosts: map[string]chan struct{}{}, chain: map[string]WideMarket{}, listed: map[string]listing{}, paused: map[string]time.Time{}, pinned: map[string]WideMarket{}}
	for k := range base.base {
		f.hosts[k] = make(chan struct{}, 8)
	}
	for k := range widePaced {
		f.hosts[k] = make(chan struct{}, 1)
	}
	return f
}

var liveWideFeeds = func() *wideFeeds {
	f := newWideFeeds(liveVenueFeeds)
	liveVenueFeeds.wide = f
	return f
}()

// wideKinds lists what the adapters cover, for validating market keys.
var wideKinds = map[string]bool{}

func init() {
	for _, a := range wideAdapters {
		for _, k := range []string{"spot", "perp"} {
			if a.kinds == k || a.kinds == "" {
				wideKinds[a.venue+":"+k] = true
			}
		}
	}
}

// ---- loose JSON ---------------------------------------------------------

func at(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[k]
		case int:
			l, _ := v.([]any)
			if k >= len(l) {
				return nil
			}
			v = l[k]
		}
	}
	return v
}
func list(v any, path ...any) []any { l, _ := at(v, path...).([]any); return l }
func text(v any, path ...any) string {
	switch x := at(v, path...).(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}
func amount(v any, path ...any) float64 {
	switch x := at(v, path...).(type) {
	case float64:
		if finite(x) {
			return x
		}
	case string:
		if f, err := strconv.ParseFloat(x, 64); err == nil && finite(f) {
			return f
		}
	}
	return 0
}

// widePaced hosts count requests rather than load: one at a time, spaced out.
var widePaced = map[string]time.Duration{
	"kyber": 150 * time.Millisecond, "jupiter": 150 * time.Millisecond,
	"mexc": 50 * time.Millisecond, "mexc-perp": 50 * time.Millisecond, // 20 requests per 2 s
}

// pull fetches one document. Eight requests per host run at a time, so a wide
// check never becomes a burst that a venue would punish.
func (f *wideFeeds) pull(ctx context.Context, host, path string, q url.Values) (any, error) {
	select {
	case f.hosts[host] <- struct{}{}:
		start := time.Now()
		defer func() {
			if gap := widePaced[host]; gap > 0 {
				time.Sleep(max(gap, 110*time.Millisecond-time.Since(start)))
			}
			<-f.hosts[host]
		}()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	f.memoMu.Lock()
	until := f.paused[host]
	f.memoMu.Unlock()
	if time.Now().Before(until) {
		return nil, fmt.Errorf("%s refused requests; asking again after %s UTC", host, until.UTC().Format("15:04"))
	}
	u := f.base[host] + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	raw, err := publicGET(ctx, f.client, host, u, 32<<20, map[string]string{"Accept": "application/json", "User-Agent": "Mozilla/5.0"})
	if err != nil {
		// A refusal means stop asking for a while, not ask again.
		wait := time.Duration(0)
		switch s := err.Error(); {
		case strings.Contains(s, " HTTP 429"):
			wait = time.Minute
		case strings.Contains(s, " HTTP 403"), strings.Contains(s, " HTTP 418"):
			wait = 10 * time.Minute
		}
		if wait > 0 {
			f.memoMu.Lock()
			f.paused[host] = time.Now().Add(wait)
			f.memoMu.Unlock()
		}
		if s := err.Error(); len(s) > 160 { // some venues answer with a web page
			err = errors.New(s[:160])
		}
		return nil, err
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	if ok, said := at(v, "success").(bool); said && !ok { // an error sent as a normal reply
		return nil, fmt.Errorf("%s: %.120s", host, text(v, "message"))
	}
	return v, nil
}

// memo keeps slow-changing lists such as contract sizes. A failed refresh keeps
// serving the previous list; sizes and names do not change under a symbol.
func memo[T any](f *wideFeeds, key string, ttl time.Duration, load func() (T, error)) (T, error) {
	// One load per key at a time; the others wait for its answer.
	f.memoMu.Lock()
	one := f.loads[key]
	if one == nil {
		one = &sync.Mutex{}
		f.loads[key] = one
	}
	f.memoMu.Unlock()
	one.Lock()
	defer one.Unlock()
	f.memoMu.Lock()
	m, ok := f.memos[key]
	f.memoMu.Unlock()
	if ok && time.Since(m.at) < ttl {
		return m.value.(T), nil
	}
	v, err := load()
	if err != nil {
		if ok {
			return m.value.(T), nil
		}
		return v, err
	}
	f.memoMu.Lock()
	f.memos[key] = wideMemo{time.Now(), v}
	f.memoMu.Unlock()
	return v, nil
}

// listFields are the per-symbol numbers any table reads. One download serves
// them all: these lists run to several megabytes.
var listFields = []string{"funding_interval", "quanto_multiplier", "fundingIntervalHours", "fundingInterval", "settlement_period", "contract_size", "contractSize", "ctVal", "multiplier"}

// table returns one number per symbol from a venue list.
func (f *wideFeeds) table(ctx context.Context, host, path string, q url.Values, rows []any, key, value string) (map[string]float64, error) {
	all, err := memo(f, host+path, time.Hour, func() (map[string]map[string]float64, error) {
		v, err := f.pull(ctx, host, path, q)
		if err != nil {
			return nil, err
		}
		out := map[string]map[string]float64{}
		for _, field := range listFields {
			for _, r := range list(v, rows...) {
				if at(r, field) != nil {
					if out[field] == nil {
						out[field] = map[string]float64{}
					}
					out[field][text(r, key)] = amount(r, field)
				}
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("%s: empty contract list", host)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	if len(all[value]) == 0 {
		return nil, fmt.Errorf("%s: %s missing", host, value)
	}
	return all[value], nil
}

// ---- names --------------------------------------------------------------

// wideQuotes are currencies with a dependable dollar value. Markets quoted in
// another coin are skipped: they are two trades, not one.
var wideQuotes = []string{"FDUSD", "USDT", "USDC", "USD1", "USD", "EUR", "GBP", "KRW", "JPY", "TRY", "BRL", "MXN", "AUD", "ZAR"}
var wideQuoteSet = func() map[string]bool {
	m := map[string]bool{}
	for _, q := range wideQuotes {
		m[q] = true
	}
	return m
}()
var wideAliases = map[string]string{"XBT": "BTC", "XDG": "DOGE"}
var bitfinexNames = map[string]string{"UST": "USDT", "UDC": "USDC", "ALG": "ALGO", "DSH": "DASH", "IOT": "IOTA", "QTM": "QTUM", "DAT": "DATA", "MNA": "MANA", "GNT": "GLM", "SPK": "SPK", "TSD": "TUSD", "UBT": "UBT", "AMP": "AMP", "STJ": "STORJ", "WBT": "WBTC", "LES": "LEO", "LET": "LEO", "SNG": "SNGLS", "YGG": "YGG", "TRY": "TRY"}
var hyperNames = map[string]string{"UBTC": "BTC", "UETH": "ETH", "USOL": "SOL", "UFART": "FARTCOIN", "UPUMP": "PUMP", "USDT0": "USDT"}

var wideMultiple = regexp.MustCompile(`^(1000000|100000|10000|1000|1M)([A-Z][A-Z0-9]*)$`)
var wideLeveraged = regexp.MustCompile(`^[A-Z0-9]{2,}[2-5][LS]$`)
var wideName = regexp.MustCompile(`^[A-Z0-9]{1,20}$`)

// wideCoin turns a venue's coin name into the common one and the number of
// coins in one traded unit.
func wideCoin(raw string) (string, float64, bool) {
	unit := 1.0
	if len(raw) > 2 && raw[0] == 'k' && raw[1:] == strings.ToUpper(raw[1:]) { // Hyperliquid's kPEPE
		raw, unit = raw[1:], 1000
	}
	raw = strings.ToUpper(raw)
	if m := wideMultiple.FindStringSubmatch(raw); m != nil {
		raw = m[2]
		if m[1] == "1M" {
			unit = 1e6
		} else {
			unit, _ = strconv.ParseFloat(m[1], 64)
		}
	}
	if a := wideAliases[raw]; a != "" {
		raw = a
	}
	return raw, unit, wideName.MatchString(raw) && !wideLeveraged.MatchString(raw)
}

// splitPair separates a symbol without a divider, such as BTCUSDT.
func splitPair(s string) (string, string) {
	s = strings.ToUpper(s)
	for _, q := range wideQuotes {
		if len(s) > len(q) && strings.HasSuffix(s, q) {
			return s[:len(s)-len(q)], q
		}
	}
	return "", ""
}
func cut2(s, sep string) (string, string) { a, b, _ := strings.Cut(s, sep); return a, b }

type wideRows struct {
	venue, kind string
	out         []WideMarket
}

// add keeps a row only if both sides are present and ordered. It returns the
// stored row so that a perpetual can receive its funding.
func (w *wideRows) add(symbol, base, quote string, bid, ask float64) *WideMarket {
	quote = strings.ToUpper(quote)
	coin, unit, ok := wideCoin(base)
	if !ok || !wideQuoteSet[quote] || coin == quote || bid <= 0 || ask <= 0 || bid > ask {
		return &WideMarket{}
	}
	m := WideMarket{Venue: w.venue, Kind: w.kind, Coin: coin, Quote: quote, Symbol: symbol, Bid: bid / unit, Ask: ask / unit}
	if unit != 1 {
		m.Unit = unit
	}
	w.out = append(w.out, m)
	return &w.out[len(w.out)-1]
}

// onlyFunded drops perpetuals whose funding interval is unknown.
func onlyFunded(rows []WideMarket) []WideMarket {
	out := rows[:0]
	for _, r := range rows {
		if r.Hours > 0 && r.Hours <= 24 {
			out = append(out, r)
		}
	}
	return out
}

// ---- venues -------------------------------------------------------------

func binanceLikeSpot(venue string) func(context.Context, *wideFeeds) ([]WideMarket, error) {
	return func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, venue, "/api/v3/ticker/bookTicker", nil)
		w := wideRows{venue: venue, kind: "spot"}
		for _, r := range list(v) {
			b, q := splitPair(text(r, "symbol"))
			w.add(text(r, "symbol"), b, q, amount(r, "bidPrice"), amount(r, "askPrice"))
		}
		return w.out, err
	}
}
func binanceLikePerp(venue, host string) func(context.Context, *wideFeeds) ([]WideMarket, error) {
	return func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, host, "/fapi/v1/ticker/bookTicker", nil)
		if err != nil {
			return nil, err
		}
		p, err := f.pull(ctx, host, "/fapi/v1/premiumIndex", nil)
		if err != nil {
			return nil, err
		}
		hours, err := f.table(ctx, host, "/fapi/v1/fundingInfo", nil, nil, "symbol", "fundingIntervalHours")
		if err != nil {
			return nil, err
		}
		info := map[string]any{}
		for _, r := range list(p) {
			info[text(r, "symbol")] = r
		}
		w := wideRows{venue: venue, kind: "perp"}
		for _, r := range list(v) {
			s := text(r, "symbol")
			i := info[s]
			if strings.Contains(s, "_") || amount(i, "nextFundingTime") <= 0 {
				continue
			}
			b, q := splitPair(s)
			m := w.add(s, b, q, amount(r, "bidPrice"), amount(r, "askPrice"))
			m.Rate, m.Next, m.Hours = amount(i, "lastFundingRate"), milli(flexNumber(amount(i, "nextFundingTime"))), hours[s]
			if m.Hours == 0 {
				m.Hours = 8 // the documented default for symbols not in the list
			}
		}
		return w.out, nil
	}
}

// simpleSpot covers venues that return one list with both sides.
func simpleSpot(venue, host, path string, rows []any, symbol, bid, ask, sep string) func(context.Context, *wideFeeds) ([]WideMarket, error) {
	return func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		p, query, _ := strings.Cut(path, "?")
		q, _ := url.ParseQuery(query)
		v, err := f.pull(ctx, host, p, q)
		w := wideRows{venue: venue, kind: "spot"}
		for _, r := range list(v, rows...) {
			s := text(r, symbol)
			var b, q string
			if sep == "" {
				b, q = splitPair(s)
			} else {
				b, q = cut2(s, sep)
			}
			m := w.add(s, b, q, amount(r, bid), amount(r, ask))
			if x := at(r, "tradesEnabled"); x == false {
				m.Bid, m.Ask = 0, 0
			}
		}
		return w.out, err
	}
}

func fields(p ...any) []any { return p }

var wideAdapters = []wideAdapter{
	{"binance", "spot", binanceLikeSpot("binance")},
	{"binance", "perp", binanceLikePerp("binance", "binance-perp")},
	{"binanceus", "spot", binanceLikeSpot("binanceus")},
	{"mexc", "spot", binanceLikeSpot("mexc")},
	{"aster", "perp", binanceLikePerp("aster", "aster")},
	{"bybit", "spot", simpleSpot("bybit", "bybit", "/v5/market/tickers?category=spot", fields("result", "list"), "symbol", "bid1Price", "ask1Price", "")},
	{"okx", "spot", simpleSpot("okx", "okx", "/api/v5/market/tickers?instType=SPOT", fields("data"), "instId", "bidPx", "askPx", "-")},
	{"kucoin", "spot", simpleSpot("kucoin", "kucoin", "/api/v1/market/allTickers", fields("data", "ticker"), "symbol", "buy", "sell", "-")},
	{"gate", "spot", simpleSpot("gate", "gate", "/api/v4/spot/tickers", nil, "currency_pair", "highest_bid", "lowest_ask", "_")},
	{"bitget", "spot", simpleSpot("bitget", "bitget", "/api/v2/spot/market/tickers", fields("data"), "symbol", "bidPr", "askPr", "")},
	{"htx", "spot", simpleSpot("htx", "htx", "/market/tickers", fields("data"), "symbol", "bid", "ask", "")},
	{"bitstamp", "spot", simpleSpot("bitstamp", "bitstamp", "/api/v2/ticker/", nil, "pair", "bid", "ask", "/")},
	{"cryptocom", "spot", simpleSpot("cryptocom", "cryptocom", "/exchange/v1/public/get-tickers", fields("result", "data"), "i", "b", "k", "_")},
	{"bitbank", "spot", simpleSpot("bitbank", "bitbank", "/tickers", fields("data"), "pair", "buy", "sell", "_")},
	{"bitvavo", "spot", simpleSpot("bitvavo", "bitvavo", "/v2/ticker/book", nil, "market", "bid", "ask", "-")},
	{"whitebit", "spot", simpleSpot("whitebit", "whitebit", "/api/v2/public/ticker", fields("result"), "tradingPairs", "highestBid", "lowestAsk", "_")},
	{"poloniex", "spot", simpleSpot("poloniex", "poloniex", "/markets/ticker24h", nil, "symbol", "bid", "ask", "_")},
	{"xt", "spot", simpleSpot("xt", "xt", "/v4/public/ticker/book", fields("result"), "s", "bp", "ap", "_")},
	{"bingx", "spot", simpleSpot("bingx", "bingx", "/openApi/spot/v1/ticker/bookTicker", fields("data"), "symbol", "bidPrice", "askPrice", "-")},
	{"btcturk", "spot", simpleSpot("btcturk", "btcturk", "/api/v2/ticker", fields("data"), "pairNormalized", "bid", "ask", "_")},
	{"bitso", "spot", simpleSpot("bitso", "bitso", "/v3/ticker", fields("payload"), "book", "bid", "ask", "_")},
	{"luno", "spot", simpleSpot("luno", "luno", "/api/1/tickers", fields("tickers"), "pair", "bid", "ask", "")},
	{"bybit", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "bybit", "/v5/market/tickers", url.Values{"category": {"linear"}})
		w := wideRows{venue: "bybit", kind: "perp"}
		for _, r := range list(v, "result", "list") {
			s := text(r, "symbol")
			if strings.Contains(s, "-") {
				continue // dated future
			}
			b, q := splitPair(s)
			if x, ok := strings.CutSuffix(s, "PERP"); ok {
				b, q = x, "USDC"
			}
			m := w.add(s, b, q, amount(r, "bid1Price"), amount(r, "ask1Price"))
			m.Rate, m.Hours, m.Next, m.Volume = amount(r, "fundingRate"), amount(r, "fundingIntervalHour"), milli(flexNumber(amount(r, "nextFundingTime"))), amount(r, "turnover24h")
		}
		return onlyFunded(w.out), err
	}},
	{"okx", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "okx", "/api/v5/market/tickers", url.Values{"instType": {"SWAP"}})
		if err != nil {
			return nil, err
		}
		p, err := f.pull(ctx, "okx", "/api/v5/public/funding-rate", url.Values{"instId": {"ANY"}})
		if err != nil {
			return nil, err
		}
		info := map[string]any{}
		for _, r := range list(p, "data") {
			info[text(r, "instId")] = r
		}
		w := wideRows{venue: "okx", kind: "perp"}
		for _, r := range list(v, "data") {
			s := text(r, "instId")
			x := strings.Split(s, "-")
			if len(x) != 3 || x[1] == "USD" { // coin-margined
				continue
			}
			i := info[s]
			m := w.add(s, x[0], x[1], amount(r, "bidPx"), amount(r, "askPx"))
			m.Rate, m.Next = amount(i, "fundingRate"), milli(flexNumber(amount(i, "fundingTime")))
			m.Hours = (amount(i, "nextFundingTime") - amount(i, "fundingTime")) / 3.6e6
		}
		return onlyFunded(w.out), nil
	}},
	{"kucoin", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "kucoin-perp", "/api/v1/contracts/active", nil)
		if err != nil {
			return nil, err
		}
		t, err := f.pull(ctx, "kucoin-perp", "/api/v1/allTickers", nil)
		if err != nil {
			return nil, err
		}
		tick := map[string]any{}
		for _, r := range list(t, "data") {
			tick[text(r, "symbol")] = r
		}
		w := wideRows{venue: "kucoin", kind: "perp"}
		for _, r := range list(v, "data") {
			if at(r, "isInverse") == true || text(r, "status") != "Open" || text(r, "expireDate") != "" {
				continue
			}
			s := text(r, "symbol")
			m := w.add(s, text(r, "baseCurrency"), text(r, "quoteCurrency"), amount(tick[s], "bestBidPrice"), amount(tick[s], "bestAskPrice"))
			m.Rate, m.Hours, m.Next, m.Volume = amount(r, "fundingFeeRate"), amount(r, "fundingRateGranularity")/3.6e6, milli(flexNumber(amount(r, "nextFundingRateDateTime"))), amount(r, "turnoverOf24h")
		}
		return onlyFunded(w.out), nil
	}},
	{"gate", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "gate", "/api/v4/futures/usdt/tickers", nil)
		if err != nil {
			return nil, err
		}
		secs, err := f.table(ctx, "gate", "/api/v4/futures/usdt/contracts", nil, nil, "name", "funding_interval")
		if err != nil {
			return nil, err
		}
		w := wideRows{venue: "gate", kind: "perp"}
		for _, r := range list(v) {
			s := text(r, "contract")
			b, q := cut2(s, "_")
			m := w.add(s, b, q, amount(r, "highest_bid"), amount(r, "lowest_ask"))
			m.Rate, m.Hours, m.Volume = amount(r, "funding_rate"), secs[s]/3600, amount(r, "volume_24h_quote")
			m.Next = nextFunding(m.Hours)
		}
		return onlyFunded(w.out), nil
	}},
	{"mexc", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "mexc-perp", "/api/v1/contract/ticker", nil)
		if err != nil {
			return nil, err
		}
		p, err := f.pull(ctx, "mexc-perp", "/api/v1/contract/funding_rate", nil)
		if err != nil {
			return nil, err
		}
		info := map[string]any{}
		for _, r := range list(p, "data") {
			info[text(r, "symbol")] = r
		}
		w := wideRows{venue: "mexc", kind: "perp"}
		for _, r := range list(v, "data") {
			s := text(r, "symbol")
			b, q := cut2(s, "_")
			if q == "USD" { // coin-margined
				continue
			}
			m := w.add(s, b, q, amount(r, "bid1"), amount(r, "ask1"))
			m.Rate, m.Hours, m.Next, m.Volume = amount(info[s], "fundingRate"), amount(info[s], "collectCycle"), milli(flexNumber(amount(info[s], "nextSettleTime"))), amount(r, "amount24")
		}
		return onlyFunded(w.out), nil
	}},
	{"bitget", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		q := url.Values{"productType": {"USDT-FUTURES"}}
		v, err := f.pull(ctx, "bitget", "/api/v2/mix/market/tickers", q)
		if err != nil {
			return nil, err
		}
		p, err := f.pull(ctx, "bitget", "/api/v2/mix/market/current-fund-rate", q)
		if err != nil {
			return nil, err
		}
		info := map[string]any{}
		for _, r := range list(p, "data") {
			info[text(r, "symbol")] = r
		}
		w := wideRows{venue: "bitget", kind: "perp"}
		for _, r := range list(v, "data") {
			s := text(r, "symbol")
			b, c := splitPair(s)
			m := w.add(s, b, c, amount(r, "bidPr"), amount(r, "askPr"))
			m.Rate, m.Hours, m.Next, m.Volume = amount(info[s], "fundingRate"), amount(info[s], "fundingRateInterval"), milli(flexNumber(amount(info[s], "nextUpdate"))), amount(r, "usdtVolume")
		}
		return onlyFunded(w.out), nil
	}},
	{"htx", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "htx-perp", "/v2/linear-swap-ex/market/detail/batch_merged", nil)
		if err != nil {
			return nil, err
		}
		p, err := f.pull(ctx, "htx-perp", "/linear-swap-api/v1/swap_batch_funding_rate", nil)
		if err != nil {
			return nil, err
		}
		hours, err := f.table(ctx, "htx-perp", "/linear-swap-api/v1/swap_contract_info", nil, fields("data"), "contract_code", "settlement_period")
		if err != nil {
			return nil, err
		}
		info := map[string]any{}
		for _, r := range list(p, "data") {
			info[text(r, "contract_code")] = r
		}
		w := wideRows{venue: "htx", kind: "perp"}
		for _, r := range list(v, "ticks") {
			s := text(r, "contract_code")
			if strings.Count(s, "-") != 1 {
				continue
			}
			b, q := cut2(s, "-")
			m := w.add(s, b, q, amount(r, "bid", 0), amount(r, "ask", 0))
			m.Rate, m.Hours, m.Next = amount(info[s], "funding_rate"), hours[s], milli(flexNumber(amount(info[s], "funding_time")))
		}
		return onlyFunded(w.out), nil
	}},
	{"kraken", "spot", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		names, err := memo(f, "kraken-pairs", time.Hour, func() (map[string]any, error) {
			v, err := f.pull(ctx, "kraken", "/0/public/AssetPairs", nil)
			m, _ := at(v, "result").(map[string]any)
			return m, err
		})
		if err != nil {
			return nil, err
		}
		v, err := f.pull(ctx, "kraken", "/0/public/Ticker", nil)
		w := wideRows{venue: "kraken", kind: "spot"}
		rows, _ := at(v, "result").(map[string]any)
		for k, r := range rows {
			if b, q := cut2(text(names, k, "wsname"), "/"); text(names, k, "status") == "online" {
				w.add(k, b, q, amount(r, "b", 0), amount(r, "a", 0))
			}
		}
		return w.out, err
	}},
	{"kraken", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "kraken-perp", "/derivatives/api/v3/tickers", nil)
		w := wideRows{venue: "kraken", kind: "perp"}
		for _, r := range list(v, "tickers") {
			s, mark := text(r, "symbol"), amount(r, "markPrice")
			if !strings.HasPrefix(s, "PF_") || text(r, "tag") != "perpetual" || at(r, "suspended") == true || mark <= 0 {
				continue
			}
			b, q := cut2(text(r, "pair"), ":")
			m := w.add(s, b, q, amount(r, "bid"), amount(r, "ask"))
			// Dollars per contract and hour, so divide by the price.
			m.Rate, m.Hours, m.Next, m.Volume = amount(r, "fundingRate")/mark, 1, nextFunding(1), amount(r, "volumeQuote")
		}
		return w.out, err
	}},
	{"coinbase", "spot", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "coinbase-list", "/api/v3/brokerage/market/products", url.Values{"product_type": {"SPOT"}})
		w := wideRows{venue: "coinbase", kind: "spot"}
		for _, r := range list(v, "products") {
			// USDC pairs share the USD order book.
			if at(r, "trading_disabled") == true || at(r, "is_disabled") == true || at(r, "view_only") == true || at(r, "auction_mode") == true || text(r, "quote_currency_id") == "USDC" {
				continue
			}
			p := amount(r, "price")
			m := w.add(text(r, "product_id"), text(r, "base_currency_id"), text(r, "quote_currency_id"), p, p)
			m.Rough, m.Volume = true, amount(r, "approximate_quote_24h_volume")
		}
		return w.out, err
	}},
	{"bitfinex", "spot", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "bitfinex", "/v2/tickers", url.Values{"symbols": {"ALL"}})
		w := wideRows{venue: "bitfinex", kind: "spot"}
		for _, r := range list(v) {
			s := text(r, 0)
			if !strings.HasPrefix(s, "t") || strings.Contains(s, "F0") {
				continue
			}
			b, q := cut2(s[1:], ":")
			if q == "" && len(s) == 7 {
				b, q = s[1:4], s[4:]
			}
			if n := bitfinexNames[b]; n != "" {
				b = n
			}
			if n := bitfinexNames[q]; n != "" {
				q = n
			}
			w.add(s, b, q, amount(r, 1), amount(r, 3))
		}
		return w.out, err
	}},
	{"upbit", "spot", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		names, err := memo(f, "upbit-markets", time.Hour, func() ([]string, error) {
			v, err := f.pull(ctx, "upbit", "/v1/market/all", nil)
			out := []string{}
			for _, r := range list(v) {
				if s := text(r, "market"); strings.HasPrefix(s, "KRW-") {
					out = append(out, s)
				}
			}
			return out, err
		})
		if err != nil {
			return nil, err
		}
		v, err := f.pull(ctx, "upbit", "/v1/orderbook", url.Values{"markets": {strings.Join(names, ",")}, "count": {"1"}})
		w := wideRows{venue: "upbit", kind: "spot"}
		for _, r := range list(v) {
			q, b := cut2(text(r, "market"), "-")
			w.add(text(r, "market"), b, q, amount(r, "orderbook_units", 0, "bid_price"), amount(r, "orderbook_units", 0, "ask_price"))
		}
		return w.out, err
	}},
	{"coinone", "spot", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "coinone", "/public/v2/ticker_new/KRW", nil)
		w := wideRows{venue: "coinone", kind: "spot"}
		for _, r := range list(v, "tickers") {
			c := strings.ToUpper(text(r, "target_currency"))
			w.add(c, c, "KRW", amount(r, "best_bids", 0, "price"), amount(r, "best_asks", 0, "price"))
		}
		return w.out, err
	}},
	{"bitflyer", "spot", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		w := wideRows{venue: "bitflyer", kind: "spot"}
		for _, c := range []string{"BTC", "ETH", "XRP", "XLM", "MONA", "ELF"} {
			v, err := f.pull(ctx, "bitflyer", "/v1/ticker", url.Values{"product_code": {c + "_JPY"}})
			if err != nil {
				return w.out, err
			}
			if text(v, "state") == "RUNNING" {
				w.add(c+"_JPY", c, "JPY", amount(v, "best_bid"), amount(v, "best_ask"))
			}
		}
		return w.out, nil
	}},
	{"whitebit", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "whitebit", "/api/v4/public/futures", nil)
		w := wideRows{venue: "whitebit", kind: "perp"}
		for _, r := range list(v, "result") {
			m := w.add(text(r, "ticker_id"), text(r, "stock_currency"), text(r, "money_currency"), amount(r, "bid"), amount(r, "ask"))
			m.Rate, m.Hours, m.Next, m.Volume = amount(r, "funding_rate"), amount(r, "funding_interval_minutes")/60, milli(flexNumber(amount(r, "next_funding_rate_timestamp"))), amount(r, "money_volume")
		}
		return onlyFunded(w.out), err
	}},
	{"bingx", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "bingx", "/openApi/swap/v2/quote/premiumIndex", nil)
		w := wideRows{venue: "bingx", kind: "perp"}
		for _, r := range list(v, "data") {
			s := text(r, "symbol")
			b, q := cut2(s, "-")
			m := w.add(s, b, q, amount(r, "markPrice"), amount(r, "markPrice"))
			m.Rough, m.Rate, m.Hours, m.Next = true, amount(r, "lastFundingRate"), amount(r, "fundingIntervalHours"), milli(flexNumber(amount(r, "nextFundingTime")))
		}
		return onlyFunded(w.out), err
	}},
	{"phemex", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		secs, err := f.table(ctx, "phemex", "/public/products", nil, fields("data", "perpProductsV2"), "symbol", "fundingInterval")
		if err != nil {
			return nil, err
		}
		v, err := f.pull(ctx, "phemex", "/md/v3/ticker/24hr/all", nil)
		w := wideRows{venue: "phemex", kind: "perp"}
		for _, r := range list(v, "result") {
			s := text(r, "symbol")
			b, q := splitPair(s)
			m := w.add(s, b, q, amount(r, "bidRp"), amount(r, "askRp"))
			m.Rate, m.Hours, m.Volume = amount(r, "fundingRateRr"), secs[s]/3600, amount(r, "turnoverRv")
			m.Next = nextFunding(m.Hours)
		}
		return onlyFunded(w.out), err
	}},
	{"hyperliquid", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		var v any
		err := f.post(ctx, "hyperliquid", "/info", map[string]any{"type": "metaAndAssetCtxs"}, &v)
		w := wideRows{venue: "hyperliquid", kind: "perp"}
		for i, u := range list(v, 0, "universe") {
			c := at(v, 1, i)
			if at(u, "isDelisted") == true {
				continue
			}
			p := amount(c, "midPx")
			m := w.add(text(u, "name"), text(u, "name"), "USDC", p, p)
			m.Rough, m.Rate, m.Hours, m.Next, m.Volume = true, amount(c, "funding"), 1, nextFunding(1), amount(c, "dayNtlVlm")
		}
		return w.out, err
	}},
	{"hyperliquid", "spot", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		var v any
		err := f.post(ctx, "hyperliquid", "/info", map[string]any{"type": "spotMetaAndAssetCtxs"}, &v)
		w := wideRows{venue: "hyperliquid", kind: "spot"}
		names, prices := map[float64]string{}, map[string]any{}
		for _, t := range list(v, 0, "tokens") {
			n := text(t, "name")
			if a := hyperNames[n]; a != "" {
				n = a
			}
			names[amount(t, "index")] = n
		}
		for _, c := range list(v, 1) {
			prices[text(c, "coin")] = c
		}
		for _, u := range list(v, 0, "universe") {
			c := prices[text(u, "name")]
			// Most of these tokens never trade. Their mid price means nothing.
			if amount(c, "dayNtlVlm") < 10000 {
				continue
			}
			p := amount(c, "midPx")
			m := w.add(text(u, "name"), names[amount(u, "tokens", 0)], names[amount(u, "tokens", 1)], p, p)
			m.Rough, m.Volume = true, amount(c, "dayNtlVlm")
		}
		return w.out, err
	}},
	{"dydx", "perp", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "dydx", "/v4/perpetualMarkets", nil)
		w := wideRows{venue: "dydx", kind: "perp"}
		rows, _ := at(v, "markets").(map[string]any)
		for s, r := range rows {
			if text(r, "status") != "ACTIVE" || amount(r, "volume24H") < 1000 {
				continue
			}
			b, q := cut2(s, "-")
			b, _ = cut2(b, ",") // long-tail names carry their contract
			p := amount(r, "oraclePrice")
			m := w.add(s, b, q, p, p)
			m.Rough, m.Rate, m.Hours, m.Next, m.Volume = true, amount(r, "nextFundingRate"), 1, nextFunding(1), amount(r, "volume24H")
			if m.Quote == "USD" {
				m.Quote = "USDC" // settled in USDC
			}
		}
		return w.out, err
	}},
	{"lighter", "", func(ctx context.Context, f *wideFeeds) ([]WideMarket, error) {
		v, err := f.pull(ctx, "lighter", "/api/v1/orderBookDetails", nil)
		if err != nil {
			return nil, err
		}
		p, err := f.pull(ctx, "lighter", "/api/v1/funding-rates", nil)
		if err != nil {
			return nil, err
		}
		rates := map[string]float64{}
		for _, r := range list(p, "funding_rates") {
			if text(r, "exchange") == "lighter" {
				rates[text(r, "market_id")] = amount(r, "rate") / 8 // published per 8 h, paid hourly
			}
		}
		perp, spot := wideRows{venue: "lighter", kind: "perp"}, wideRows{venue: "lighter", kind: "spot"}
		for _, r := range list(v, "order_book_details") {
			id, x := text(r, "market_id"), amount(r, "last_trade_price")
			rate, ok := rates[id]
			if text(r, "status") != "active" || !ok || amount(r, "daily_quote_token_volume") < 1000 {
				continue
			}
			m := perp.add(id, text(r, "symbol"), "USDC", x, x)
			m.Rough, m.Rate, m.Hours, m.Next, m.Volume = true, rate, 1, nextFunding(1), amount(r, "daily_quote_token_volume")
		}
		for _, r := range list(v, "spot_order_book_details") {
			x := amount(r, "last_trade_price")
			if text(r, "status") != "active" || amount(r, "daily_quote_token_volume") < 1000 {
				continue
			}
			b, q := cut2(text(r, "symbol"), "/")
			m := spot.add(text(r, "market_id"), b, q, x, x)
			m.Rough, m.Volume = true, amount(r, "daily_quote_token_volume")
		}
		return append(perp.out, spot.out...), nil
	}},
}

// nextFunding assumes the usual schedule: intervals counted from midnight UTC.
func nextFunding(hours float64) time.Time {
	if hours < 1 {
		return time.Time{}
	}
	d := time.Duration(hours * float64(time.Hour))
	return time.Now().UTC().Truncate(d).Add(d)
}

// ---- sweep --------------------------------------------------------------

type wideReply struct {
	name string
	rows []WideMarket
	err  error
}

// sweepAll asks every venue at once. One failing venue never blocks another.
func (f *wideFeeds) sweepAll(ctx context.Context) *WideSweep {
	// Rates have their own time limit: without them no market can be compared,
	// so one slow list must not use up their time.
	rates := make(chan map[string]VenueRate, 1)
	go func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		rates <- f.wideRates(ctx)
	}(ctx)
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	replies := make(chan wideReply, len(wideAdapters)+1)
	for _, a := range wideAdapters {
		go func() {
			rows, err := a.fetch(ctx, f)
			good := rows[:0]
			for _, r := range rows {
				if r.Bid > 0 && r.Ask > 0 {
					good = append(good, r)
				}
			}
			if err == nil && len(good) == 0 {
				err = errors.New("no markets returned")
			}
			replies <- wideReply{strings.TrimSpace(a.venue + " " + a.kinds), good, err}
		}()
	}
	go func() { replies <- wideReply{name: "on chain", rows: f.chainSweep(ctx)} }()
	s := &WideSweep{Venues: map[string]WideVenue{}}
	all, failed := []WideMarket{}, 0
	for i := 0; i < len(wideAdapters)+1; i++ {
		r := <-replies
		v := WideVenue{Markets: len(r.rows)}
		if r.err != nil {
			v.Error = r.err.Error()
			failed++
		}
		s.Venues[r.name] = v
		all = append(all, r.rows...)
	}
	// When most lists fail, the fault is our connection. Keep the last reading.
	s.Rates = <-rates
	usdt, ok := s.Rates["USDT"]
	if old := f.latest(); !ok || old != nil && failed > len(wideAdapters)/2 {
		return old
	}
	for _, m := range all {
		if m.Venue == "binance" && m.Kind == "spot" && m.Quote == "USDT" && (m.Coin == "FDUSD" || m.Coin == "USD1") {
			s.Rates[m.Coin] = VenueRate{(m.Bid + m.Ask) / 2 * usdt.USD, usdt.At}
		}
	}
	// A coin listed once cannot be compared with anything.
	where := map[string]map[string]bool{}
	for _, m := range all {
		if where[m.Coin] == nil {
			where[m.Coin] = map[string]bool{}
		}
		where[m.Coin][m.Venue+m.Kind] = true
	}
	for _, m := range all {
		if _, ok := s.Rates[m.Quote]; ok && len(where[m.Coin]) > 1 {
			s.Markets = append(s.Markets, m)
		}
	}
	for _, n := range where {
		if len(n) > 1 {
			s.Coins++
		}
	}
	sort.Slice(s.Markets, func(i, j int) bool { return s.Markets[i].Key() < s.Markets[j].Key() })
	index := make(map[string]WideMarket, len(s.Markets))
	for _, m := range s.Markets {
		index[m.Key()] = m
	}
	s.At = time.Now().UTC()
	f.stateMu.Lock()
	s.Tokens = len(f.tokens)
	f.sweep, f.index = s, index
	f.remember(s)
	f.stateMu.Unlock()
	return s
}

// wideRates values every quote currency in dollars. Government currencies use
// the interbank rate, never a crypto price: the premium between the two is
// exactly what a scan looks for.
func (f *wideFeeds) wideRates(ctx context.Context) map[string]VenueRate {
	out := map[string]VenueRate{"USD": {USD: 1, At: time.Now().UTC()}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range wideQuotes {
		if c == "USD" || c == "FDUSD" || c == "USD1" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := memo(f, "rate-"+c, time.Minute, func() (VenueRate, error) { return f.rate(ctx, c) })
			if err == nil {
				mu.Lock()
				out[c] = r
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

// remember updates the known listings. The caller holds stateMu.
func (f *wideFeeds) remember(s *WideSweep) {
	for k, l := range f.listed {
		if s.At.Sub(l.at) > listingKeep {
			delete(f.listed, k)
		}
	}
	for _, m := range s.Markets {
		k := listingKey(m.Venue, m.Kind, m.Coin, m.Quote)
		if l, ok := f.listed[k]; !ok || l.at.Before(s.At) || m.Unit < l.Unit {
			f.listed[k] = listing{m, s.At}
		}
	}
}
func (f *wideFeeds) latest() *WideSweep {
	f.stateMu.RLock()
	defer f.stateMu.RUnlock()
	return f.sweep
}
func (f *wideFeeds) find(key string) (WideMarket, bool) {
	f.stateMu.RLock()
	defer f.stateMu.RUnlock()
	m, ok := f.index[key]
	return m, ok
}
