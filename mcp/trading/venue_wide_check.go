package main

// The second half of a wide scan: real order books, on-chain quotes, funding
// history, and what each venue says about moving a coin in and out.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---- order books --------------------------------------------------------

type wideBook struct {
	host, path string
	query      url.Values
	rows       []any // where the sides live
	bids, asks string
	size       float64 // coins in one unit of size, before Unit
}

func (f *wideFeeds) bookRequest(ctx context.Context, m WideMarket) (wideBook, error) {
	s := m.Symbol
	q := func(kv ...string) url.Values {
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	b := wideBook{bids: "bids", asks: "asks", size: 1}
	var err error
	contract := func(host, path string, args url.Values, rows []any, key, value string) {
		var sizes map[string]float64
		if sizes, err = f.table(ctx, host, path, args, rows, key, value); err == nil {
			if b.size = sizes[s]; b.size <= 0 {
				err = fmt.Errorf("%s: contract size missing", s)
			}
		}
	}
	switch m.Venue + ":" + m.Kind {
	case "binance:spot", "binanceus:spot", "mexc:spot":
		b.host, b.path, b.query = m.Venue, "/api/v3/depth", q("symbol", s, "limit", "20")
	case "binance:perp":
		b.host, b.path, b.query = "binance-perp", "/fapi/v1/depth", q("symbol", s, "limit", "20")
	case "aster:perp":
		b.host, b.path, b.query = "aster", "/fapi/v1/depth", q("symbol", s, "limit", "20")
	case "bybit:spot", "bybit:perp":
		b.host, b.path, b.query = "bybit", "/v5/market/orderbook", q("category", map[string]string{"spot": "spot", "perp": "linear"}[m.Kind], "symbol", s, "limit", "50")
		b.rows, b.bids, b.asks = fields("result"), "b", "a"
	case "okx:spot", "okx:perp":
		b.host, b.path, b.query, b.rows = "okx", "/api/v5/market/books", q("instId", s, "sz", "20"), fields("data", 0)
		if m.Kind == "perp" {
			contract("okx", "/api/v5/public/instruments", q("instType", "SWAP"), fields("data"), "instId", "ctVal")
		}
	case "kucoin:spot":
		b.host, b.path, b.query, b.rows = "kucoin", "/api/v1/market/orderbook/level2_20", q("symbol", s), fields("data")
	case "kucoin:perp":
		b.host, b.path, b.query, b.rows = "kucoin-perp", "/api/v1/level2/depth20", q("symbol", s), fields("data")
		contract("kucoin-perp", "/api/v1/contracts/active", nil, fields("data"), "symbol", "multiplier")
	case "gate:spot":
		b.host, b.path, b.query = "gate", "/api/v4/spot/order_book", q("currency_pair", s, "limit", "20")
	case "gate:perp":
		b.host, b.path, b.query = "gate", "/api/v4/futures/usdt/order_book", q("contract", s, "limit", "20")
		contract("gate", "/api/v4/futures/usdt/contracts", nil, nil, "name", "quanto_multiplier")
	case "mexc:perp":
		b.host, b.path, b.query, b.rows = "mexc-perp", "/api/v1/contract/depth/"+url.PathEscape(s), q("limit", "20"), fields("data")
		contract("mexc-perp", "/api/v1/contract/detail", nil, fields("data"), "symbol", "contractSize")
	case "bitget:spot":
		b.host, b.path, b.query, b.rows = "bitget", "/api/v2/spot/market/orderbook", q("symbol", s, "limit", "20"), fields("data")
	case "bitget:perp":
		b.host, b.path, b.query, b.rows = "bitget", "/api/v2/mix/market/merge-depth", q("productType", "USDT-FUTURES", "symbol", s, "limit", "15"), fields("data")
	case "htx:spot":
		b.host, b.path, b.query, b.rows = "htx", "/market/depth", q("symbol", s, "type", "step0", "depth", "20"), fields("tick")
	case "htx:perp":
		b.host, b.path, b.query, b.rows = "htx-perp", "/linear-swap-ex/market/depth", q("contract_code", s, "type", "step0"), fields("tick")
		contract("htx-perp", "/linear-swap-api/v1/swap_contract_info", nil, fields("data"), "contract_code", "contract_size")
	case "kraken:spot":
		b.host, b.path, b.query, b.rows = "kraken", "/0/public/Depth", q("pair", s, "count", "20"), fields("result", s)
	case "kraken:perp":
		b.host, b.path, b.query, b.rows = "kraken-perp", "/derivatives/api/v3/orderbook", q("symbol", s), fields("orderBook")
	case "coinbase:spot":
		b.host, b.path, b.query = "coinbase", "/products/"+url.PathEscape(s)+"/book", q("level", "2")
	case "bitstamp:spot":
		b.host, b.path = "bitstamp", "/api/v2/order_book/"+strings.ToLower(strings.ReplaceAll(s, "/", ""))+"/"
	case "bitfinex:spot":
		b.host, b.path, b.query = "bitfinex", "/v2/book/"+url.PathEscape(s)+"/P0", q("len", "25")
	case "cryptocom:spot":
		b.host, b.path, b.query, b.rows = "cryptocom", "/exchange/v1/public/get-book", q("instrument_name", s, "depth", "20"), fields("result", "data", 0)
	case "upbit:spot":
		b.host, b.path, b.query = "upbit", "/v1/orderbook", q("markets", s)
	case "coinone:spot":
		b.host, b.path, b.query = "coinone", "/public/v2/orderbook/KRW/"+url.PathEscape(s), q("size", "15")
	case "bitflyer:spot":
		b.host, b.path, b.query = "bitflyer", "/v1/board", q("product_code", s)
	case "bitbank:spot":
		b.host, b.path, b.rows = "bitbank", "/"+url.PathEscape(s)+"/depth", fields("data")
	case "bitvavo:spot":
		b.host, b.path, b.query = "bitvavo", "/v2/"+url.PathEscape(s)+"/book", q("depth", "20")
	case "whitebit:spot", "whitebit:perp":
		b.host, b.path, b.query = "whitebit", "/api/v4/public/orderbook/"+url.PathEscape(s), q("limit", "20", "level", "0")
	case "poloniex:spot":
		b.host, b.path, b.query = "poloniex", "/markets/"+url.PathEscape(s)+"/orderBook", q("limit", "20")
	case "xt:spot":
		b.host, b.path, b.query, b.rows = "xt", "/v4/public/depth", q("symbol", s, "limit", "20"), fields("result")
	case "bingx:spot":
		b.host, b.path, b.query, b.rows = "bingx", "/openApi/spot/v1/market/depth", q("symbol", s, "limit", "20"), fields("data")
	case "bingx:perp":
		b.host, b.path, b.query, b.rows = "bingx", "/openApi/swap/v2/quote/depth", q("symbol", s, "limit", "20"), fields("data")
		b.bids, b.asks = "bidsCoin", "asksCoin"
	case "btcturk:spot":
		b.host, b.path, b.query, b.rows = "btcturk", "/api/v2/orderbook", q("pairSymbol", strings.ReplaceAll(s, "_", ""), "limit", "20"), fields("data")
	case "bitso:spot":
		b.host, b.path, b.query, b.rows = "bitso", "/v3/order_book", q("book", s, "aggregate", "true"), fields("payload")
	case "luno:spot":
		b.host, b.path, b.query = "luno", "/api/1/orderbook_top", q("pair", s)
	case "phemex:perp":
		b.host, b.path, b.query, b.rows = "phemex", "/md/v2/orderbook", q("symbol", s), fields("result", "orderbook_p")
	case "dydx:perp":
		b.host, b.path = "dydx", "/v4/orderbooks/perpetualMarket/"+url.PathEscape(s)
	case "lighter:perp", "lighter:spot":
		b.host, b.path, b.query = "lighter", "/api/v1/orderBookOrders", q("market_id", s, "limit", "50")
	default:
		err = fmt.Errorf("%s %s has no order book feed", m.Venue, m.Kind)
	}
	return b, err
}

var priceNames, sizeNames = []string{"price", "p", "px"}, []string{"remaining_base_amount", "size", "qty", "amount", "volume", "s", "sz"}

// level reads one row in any of the shapes venues use.
func level(r any) (VenueLevel, bool) {
	if l, ok := r.([]any); ok {
		return VenueLevel{amount(l, 0), amount(l, 1)}, len(l) >= 2
	}
	out := VenueLevel{}
	for _, k := range priceNames {
		if out[0] == 0 {
			out[0] = amount(r, k)
		}
	}
	for _, k := range sizeNames {
		if out[1] == 0 {
			out[1] = amount(r, k)
		}
	}
	return out, true
}

// tidy orders both sides, converts them to coins and rejects impossible books.
func tidy(bids, asks []VenueLevel, unit, size float64, at time.Time) (VenueSnap, error) {
	if unit <= 0 {
		unit = 1
	}
	side := func(in []VenueLevel, down bool) []VenueLevel {
		out := []VenueLevel{}
		for _, l := range in {
			if l[0] > 0 && l[1] > 0 && finite(l[0]) && finite(l[1]) {
				out = append(out, VenueLevel{l[0] / unit, l[1] * size * unit})
			}
		}
		sort.SliceStable(out, func(i, j int) bool { return down == (out[i][0] > out[j][0]) && out[i][0] != out[j][0] })
		return out[:min(len(out), venueDepth)]
	}
	s := VenueSnap{Bids: side(bids, true), Asks: side(asks, false), At: at.UTC()}
	if len(s.Bids) == 0 || len(s.Asks) == 0 {
		return s, errors.New("empty order book side")
	}
	if s.Bids[0][0] >= s.Asks[0][0] {
		return s, errors.New("crossed order book")
	}
	return s, nil
}

func (f *wideFeeds) book(ctx context.Context, m WideMarket) (VenueSnap, error) {
	if m.Venue == "hyperliquid" {
		var v any
		if err := f.post(ctx, "hyperliquid", "/info", map[string]any{"type": "l2Book", "coin": m.Symbol}, &v); err != nil {
			return VenueSnap{}, err
		}
		return tidy(levels(list(v, "levels", 0)), levels(list(v, "levels", 1)), m.Unit, 1, time.Now())
	}
	b, err := f.bookRequest(ctx, m)
	if err != nil {
		return VenueSnap{}, err
	}
	v, err := f.pull(ctx, b.host, b.path, b.query)
	if err != nil {
		return VenueSnap{}, err
	}
	now := time.Now()
	switch m.Venue {
	case "upbit":
		bids, asks := []VenueLevel{}, []VenueLevel{}
		for _, u := range list(v, 0, "orderbook_units") {
			bids = append(bids, VenueLevel{amount(u, "bid_price"), amount(u, "bid_size")})
			asks = append(asks, VenueLevel{amount(u, "ask_price"), amount(u, "ask_size")})
		}
		return tidy(bids, asks, m.Unit, 1, now)
	case "bitfinex": // price, count, signed amount
		bids, asks := []VenueLevel{}, []VenueLevel{}
		for _, r := range list(v) {
			if x := amount(r, 2); x > 0 {
				bids = append(bids, VenueLevel{amount(r, 0), x})
			} else {
				asks = append(asks, VenueLevel{amount(r, 0), -x})
			}
		}
		return tidy(bids, asks, m.Unit, 1, now)
	case "poloniex": // price, size, price, size
		flat := func(l []any) []VenueLevel {
			out := []VenueLevel{}
			for i := 0; i+1 < len(l); i += 2 {
				out = append(out, VenueLevel{amount(l, i), amount(l, i+1)})
			}
			return out
		}
		return tidy(flat(list(v, "bids")), flat(list(v, "asks")), m.Unit, 1, now)
	}
	x := at(v, b.rows...)
	return tidy(levels(list(x, b.bids)), levels(list(x, b.asks)), m.Unit, b.size, now)
}
func levels(rows []any) []VenueLevel {
	out := []VenueLevel{}
	for _, r := range rows {
		if l, ok := level(r); ok {
			out = append(out, l)
		}
	}
	return out
}

// ---- funding history ----------------------------------------------------

// funding lists payments in (from, to]. Rates are per payment.
func (f *wideFeeds) funding(ctx context.Context, m WideMarket, from, to time.Time) ([]VenueFunding, error) {
	host, p, rows, when, rate := m.Venue, "", fields("data"), "fundingTime", "fundingRate"
	q := url.Values{"symbol": {m.Symbol}}
	scale := 1.0
	switch m.Venue {
	case "binance":
		host, p, rows = "binance-perp", "/fapi/v1/fundingRate", nil
		q.Set("startTime", strconv.FormatInt(from.UnixMilli(), 10))
		q.Set("limit", "1000")
	case "aster":
		p, rows = "/fapi/v1/fundingRate", nil
		q.Set("startTime", strconv.FormatInt(from.UnixMilli(), 10))
		q.Set("limit", "1000")
	case "bybit":
		p, rows, when = "/v5/market/funding/history", fields("result", "list"), "fundingRateTimestamp"
		q.Set("category", "linear")
		q.Set("limit", "200")
	case "okx":
		p, rate = "/api/v5/public/funding-rate-history", "realizedRate"
		q = url.Values{"instId": {m.Symbol}, "limit": {"100"}}
	case "gate":
		p, rows, when, rate = "/api/v4/futures/usdt/funding_rate", nil, "t", "r"
		q = url.Values{"contract": {m.Symbol}, "limit": {"200"}}
	case "bitget":
		p = "/api/v2/mix/market/history-fund-rate"
		q.Set("productType", "USDT-FUTURES")
		q.Set("pageSize", "100")
	case "mexc":
		host, p, rows, when = "mexc-perp", "/api/v1/contract/funding_rate/history", fields("data", "resultList"), "settleTime"
		q.Set("page_num", "1")
		q.Set("page_size", "100")
	case "kucoin":
		host, p, when = "kucoin-perp", "/api/v1/contract/funding-rates", "timepoint"
		q.Set("from", strconv.FormatInt(from.UnixMilli(), 10))
		q.Set("to", strconv.FormatInt(to.UnixMilli(), 10))
	case "htx":
		host, p, rows, when, rate = "htx-perp", "/linear-swap-api/v1/swap_historical_funding_rate", fields("data", "data"), "funding_time", "funding_rate"
		q = url.Values{"contract_code": {m.Symbol}, "page_size": {"50"}}
	case "kraken":
		host, p, rows, when, rate = "kraken-perp", "/derivatives/api/v4/historicalfundingrates", fields("rates"), "timestamp", "relativeFundingRate"
	case "bingx":
		p = "/openApi/swap/v2/quote/fundingRate"
		q.Set("limit", "200")
	case "phemex":
		p, rows = "/api-data/public/data/funding-rate-history", fields("data", "rows")
		q = url.Values{"symbol": {"." + m.Symbol + "FR8H"}, "start": {strconv.FormatInt(from.UnixMilli(), 10)}, "end": {strconv.FormatInt(to.UnixMilli(), 10)}, "limit": {"100"}}
	case "lighter":
		p, rows, when, rate = "/api/v1/fundings", fields("fundings"), "timestamp", "rate"
		scale = 0.01 // published in percent
		q = url.Values{"market_id": {m.Symbol}, "resolution": {"1h"}, "start_timestamp": {strconv.FormatInt(from.Unix(), 10)}, "end_timestamp": {strconv.FormatInt(to.Unix(), 10)}, "count_back": {"200"}}
	case "dydx":
		p, rows, when, rate = "/v4/historicalFunding/"+url.PathEscape(m.Symbol), fields("historicalFunding"), "effectiveAt", "rate"
		q = url.Values{"limit": {"200"}}
	case "whitebit":
		p, rows = "/api/v4/public/funding-history/"+url.PathEscape(m.Symbol), nil
		q = url.Values{"limit": {"100"}}
	case "hyperliquid":
	default:
		return nil, fmt.Errorf("%s has no funding history", m.Venue)
	}
	var v any
	var err error
	if m.Venue == "hyperliquid" {
		rows, when = nil, "time"
		err = f.post(ctx, "hyperliquid", "/info", map[string]any{"type": "fundingHistory", "coin": m.Symbol, "startTime": from.UnixMilli()}, &v)
	} else {
		v, err = f.pull(ctx, host, p, q)
	}
	if err != nil {
		return nil, err
	}
	out, seen := []VenueFunding{}, map[int64]bool{}
	for _, r := range list(v, rows...) {
		var t time.Time
		if s, ok := at(r, when).(string); ok && strings.Contains(s, "T") {
			t, _ = time.Parse(time.RFC3339, s)
		} else if n := amount(r, when); n > 1e11 {
			t = milli(flexNumber(n))
		} else {
			t = time.Unix(int64(n), 0)
		}
		t = t.UTC().Round(time.Minute) // venues stamp payments a few seconds late
		x := amount(r, rate) * scale
		if m.Venue == "lighter" && text(r, "direction") == "short" { // shorts pay
			x = -x
		}
		if t.After(from) && !t.After(to) && !seen[t.Unix()] {
			seen[t.Unix()] = true
			out = append(out, VenueFunding{Market: m.Key(), At: t, Rate: x})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

func (f *wideFeeds) history(ctx context.Context, m WideMarket) (WideHistory, error) {
	return memo(f, "history-"+m.Key(), time.Hour, func() (WideHistory, error) {
		now := time.Now().UTC()
		rows, err := f.funding(ctx, m, now.Add(-7*24*time.Hour), now)
		if err != nil {
			return WideHistory{}, err
		}
		return averageFunding(rows, m.Hours)
	})
}
func averageFunding(rows []VenueFunding, interval float64) (WideHistory, error) {
	if len(rows) == 0 {
		return WideHistory{}, errors.New("no funding history")
	}
	first, last := rows[0].At, rows[len(rows)-1].At
	h := WideHistory{Hours: last.Sub(first).Hours() + interval}
	sum := 0.0
	for _, r := range rows {
		sum += r.Rate
	}
	h.Hourly = sum / h.Hours
	return h, nil
}

// ---- moving coins -------------------------------------------------------

var wideChains = map[string]string{
	"eth": "ethereum", "erc20": "ethereum", "ethereum": "ethereum", "bsc": "bsc", "bep20": "bsc", "bnb smart chain": "bsc", "bep20(bsc)": "bsc", "binance smart chain": "bsc", "bnbsmartchain": "bsc",
	"sol": "solana", "solana": "solana", "spl": "solana", "base": "base", "baseevm": "base", "arbitrum": "arbitrum", "arbitrumone": "arbitrum", "arbevm": "arbitrum", "arb": "arbitrum", "arbitrum one": "arbitrum",
	"matic": "polygon", "polygon": "polygon", "avax_c": "avalanche", "avaxc": "avalanche", "avaxc-chain": "avalanche", "avaxcchain": "avalanche", "avalanche c-chain": "avalanche", "avax c-chain": "avalanche", "avalanche": "avalanche",
	"optimism": "optimism", "opeth": "optimism", "op": "optimism", "trx": "tron", "trc20": "tron", "tron": "tron", "ton2": "ton", "ton": "ton", "btc": "bitcoin", "bitcoin": "bitcoin", "ada": "cardano", "cardano": "cardano", "aptos": "aptos", "apt": "aptos", "sui": "sui", "xrp": "ripple", "ripple": "ripple",
}
var evmAddress = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)

func netName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if n := wideChains[s]; n != "" {
		return n
	}
	return s
}
func state(open bool) int {
	if open {
		return 1
	}
	return -1
}
func says(v any, yes ...string) int {
	s := strings.ToLower(text(v))
	if s == "" {
		return 0
	}
	for _, y := range yes {
		if s == y {
			return 1
		}
	}
	return -1
}

type coinList struct {
	venue, host, path string
	rows              []any
	coin              string
	nets              []any
	net               func(coin, net any) (string, WideNet)
}

var coinLists = []coinList{
	{"kucoin", "kucoin", "/api/v3/currencies", fields("data"), "currency", fields("chains"), func(_, n any) (string, WideNet) {
		return text(n, "chainId"), WideNet{text(n, "contractAddress"), says(at(n, "isDepositEnabled"), "true"), says(at(n, "isWithdrawEnabled"), "true"), amount(n, "withdrawalMinFee")}
	}},
	{"gate", "gate", "/api/v4/spot/currencies", nil, "currency", fields("chains"), func(_, n any) (string, WideNet) {
		return text(n, "name"), WideNet{text(n, "addr"), says(at(n, "deposit_disabled"), "false"), says(at(n, "withdraw_disabled"), "false"), 0}
	}},
	{"bitget", "bitget", "/api/v2/spot/public/coins", fields("data"), "coin", fields("chains"), func(_, n any) (string, WideNet) {
		return text(n, "chain"), WideNet{text(n, "contractAddress"), says(at(n, "rechargeable"), "true"), says(at(n, "withdrawable"), "true"), amount(n, "withdrawFee")}
	}},
	{"htx", "htx", "/v2/reference/currencies", fields("data"), "currency", fields("chains"), func(_, n any) (string, WideNet) {
		name := text(n, "baseChain")
		if name == "" {
			name = text(n, "displayName")
		}
		return name, WideNet{text(n, "contractAddress"), says(at(n, "depositStatus"), "allowed"), says(at(n, "withdrawStatus"), "allowed"), amount(n, "transactFeeWithdraw")}
	}},
	{"xt", "xt", "/v4/public/wallet/support/currency", fields("result"), "currency", fields("supportChains"), func(_, n any) (string, WideNet) {
		return text(n, "chain"), WideNet{text(n, "contract"), says(at(n, "depositEnabled"), "true"), says(at(n, "withdrawEnabled"), "true"), amount(n, "withdrawFeeAmount")}
	}},
	{"poloniex", "poloniex", "/v2/currencies", nil, "coin", fields("networkList"), func(_, n any) (string, WideNet) {
		return text(n, "blockchain"), WideNet{text(n, "contractAddress"), says(at(n, "depositEnable"), "true"), says(at(n, "withdrawalEnable"), "true"), amount(n, "withdrawFee")}
	}},
	{"coinbase", "coinbase", "/currencies", nil, "id", fields("supported_networks"), func(_, n any) (string, WideNet) {
		on := says(at(n, "status"), "online")
		return text(n, "id"), WideNet{text(n, "contract_address"), on, on, 0}
	}},
	{"bitstamp", "bitstamp", "/api/v2/currencies/", nil, "currency", fields("networks"), func(_, n any) (string, WideNet) {
		return text(n, "network"), WideNet{"", says(at(n, "deposit"), "enabled"), says(at(n, "withdrawal"), "enabled"), 0}
	}},
	// Only the contract is public here, without a network.
	{"mexc", "mexc", "/api/v3/exchangeInfo", fields("symbols"), "baseAsset", nil, func(c, _ any) (string, WideNet) {
		return "?", WideNet{Address: text(c, "contractAddress")}
	}},
	{"bitvavo", "bitvavo", "/v2/assets", nil, "symbol", nil, func(c, _ any) (string, WideNet) {
		return "*", WideNet{"", says(at(c, "depositStatus"), "ok"), says(at(c, "withdrawalStatus"), "ok"), amount(c, "withdrawalFee")}
	}},
	{"coinone", "coinone", "/public/v2/currencies", fields("currencies"), "symbol", nil, func(c, _ any) (string, WideNet) {
		return "*", WideNet{"", says(at(c, "deposit_status"), "normal"), says(at(c, "withdraw_status"), "normal"), amount(c, "withdrawal_fee")}
	}},
}

func readCoins(l coinList, v any) map[string]WideCoin {
	out := map[string]WideCoin{}
	put := func(coin string, unit float64, name string, n WideNet) {
		if out[coin] == nil {
			out[coin] = WideCoin{}
		}
		if n.Address = strings.TrimSpace(n.Address); evmAddress.MatchString(n.Address) {
			n.Address = strings.ToLower(n.Address)
		} else if len(n.Address) < 20 { // placeholders such as "0x0" or "native"
			n.Address = ""
		}
		n.Fee *= unit
		k := netName(name)
		if old, ok := out[coin][k]; ok && old.In+old.Out > n.In+n.Out {
			return
		}
		out[coin][k] = n
	}
	for _, r := range list(v, l.rows...) {
		coin, unit, ok := wideCoin(text(r, l.coin))
		if !ok {
			continue
		}
		if l.nets == nil {
			name, n := l.net(r, nil)
			put(coin, unit, name, n)
			continue
		}
		for _, x := range list(r, l.nets...) {
			name, n := l.net(r, x)
			put(coin, unit, name, n)
		}
	}
	return out
}

// loadCoins refreshes every coin list. Some take half a minute, so this runs
// apart from the sweep. A list that fails keeps its last version for 3 hours:
// an old "open" must not hide a wallet that has since closed.
func (f *wideFeeds) loadCoins(ctx context.Context) {
	slow := *f.client
	slow.Timeout = 75 * time.Second
	type reply struct {
		venue string
		coins map[string]WideCoin
		err   error
	}
	replies := make(chan reply, len(coinLists)+1)
	for _, l := range coinLists {
		go func() {
			raw := &wideFeeds{venueFeeds: &venueFeeds{client: &slow, base: f.base}, hosts: f.hosts}
			v, err := raw.pull(ctx, l.host, l.path, nil)
			r := reply{l.venue, nil, err}
			if err == nil {
				if r.coins = readCoins(l, v); len(r.coins) == 0 {
					r.err = errors.New("empty coin list")
				}
			}
			replies <- r
		}()
	}
	go func() { // keyed by coin rather than listed
		v, err := f.pull(ctx, "whitebit", "/api/v4/public/assets", nil)
		r := reply{"whitebit", map[string]WideCoin{}, err}
		rows, _ := v.(map[string]any)
		for k, x := range rows {
			if coin, _, ok := wideCoin(k); ok {
				r.coins[coin] = WideCoin{"*": {In: says(at(x, "can_deposit"), "true"), Out: says(at(x, "can_withdraw"), "true")}}
			}
		}
		replies <- r
	}()
	fresh, problems := map[string]map[string]WideCoin{}, map[string]string{}
	for i := 0; i < len(coinLists)+1; i++ {
		if r := <-replies; r.err != nil {
			problems[r.venue] = r.err.Error()
		} else {
			fresh[r.venue] = r.coins
		}
	}
	f.stateMu.Lock()
	defer f.stateMu.Unlock()
	for v := range problems {
		if old := f.coins[v]; old != nil && time.Since(f.coinsAt) < 3*time.Hour {
			fresh[v] = old
		}
	}
	f.coins, f.coinErr, f.coinsAt = fresh, problems, time.Now()
	f.tokens = wideTokens(fresh, f.sweep)
}

// ---- on chain -----------------------------------------------------------

type wideToken struct{ coin, chain, address string }
type wideDollar struct {
	address, quote string
	decimals       int
}

// The dollar token each chain trades most.
var wideDollars = map[string]wideDollar{
	"ethereum":  {"0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48", "USDC", 6},
	"bsc":       {"0x55d398326f99059fF775485246999027B3197955", "USDT", 18},
	"base":      {baseUSDC, "USDC", 6},
	"arbitrum":  {"0xaf88d065e77c8cC2239327C5EDb3A432268e5831", "USDC", 6},
	"polygon":   {"0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359", "USDC", 6},
	"avalanche": {"0xB97EF9Ef8734C71904D8002F8b6Bc66Dd9c48a6E", "USDC", 6},
	"optimism":  {"0x0b2C639c533813f4Aa9D7837CAf62653d097Ff85", "USDC", 6},
	"solana":    {"EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", "USDC", 6},
}

// wideTokens lists the contracts of coins that also trade on an exchange.
func wideTokens(coins map[string]map[string]WideCoin, s *WideSweep) []wideToken {
	traded := map[string]bool{}
	if s != nil {
		for _, m := range s.Markets {
			traded[m.Coin] = true
		}
	}
	seen, out := map[wideToken]bool{}, []wideToken{}
	for _, venue := range coins {
		for coin, nets := range venue {
			for chain, n := range nets {
				t := wideToken{coin, chain, n.Address}
				if _, ok := wideDollars[chain]; ok && n.Address != "" && !seen[t] && (s == nil || traded[coin]) {
					seen[t] = true
					out = append(out, t)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		return a.chain+a.address+a.coin < b.chain+b.address+b.coin
	})
	return out
}

const (
	chainBatches   = 40    // price requests per sweep; the free limit is 300 a minute
	chainLiquidity = 25000 // dollars; smaller pools cannot fill a useful trade
	chainStale     = 15 * time.Minute
)

// chainSweep refreshes a slice of the token list and returns every token whose
// price is recent. A full round takes a few minutes.
func (f *wideFeeds) chainSweep(ctx context.Context) []WideMarket {
	f.stateMu.Lock()
	tokens := f.tokens
	batches := [][]wideToken{}
	for i := 0; i < len(tokens); {
		j := i
		for j < len(tokens) && j-i < 30 && tokens[j].chain == tokens[i].chain {
			j++
		}
		batches = append(batches, tokens[i:j])
		i = j
	}
	todo := [][]wideToken{}
	for i := 0; i < min(chainBatches, len(batches)); i++ {
		todo = append(todo, batches[(f.cursor+i)%len(batches)])
	}
	if len(batches) > 0 {
		f.cursor = (f.cursor + chainBatches) % len(batches)
	}
	f.stateMu.Unlock()
	var wg sync.WaitGroup
	for _, b := range todo {
		wg.Add(1)
		go func() {
			defer wg.Done()
			names := []string{}
			for _, t := range b {
				names = append(names, t.address)
			}
			v, err := f.pull(ctx, "dexscreener", "/tokens/v1/"+b[0].chain+"/"+strings.Join(names, ","), nil)
			if err != nil {
				return
			}
			best := map[string]any{}
			for _, p := range list(v) {
				a := text(p, "baseToken", "address")
				if evmAddress.MatchString(a) {
					a = strings.ToLower(a)
				}
				if amount(p, "liquidity", "usd") > amount(best[a], "liquidity", "usd") {
					best[a] = p
				}
			}
			now := time.Now().UTC()
			f.stateMu.Lock()
			defer f.stateMu.Unlock()
			for _, t := range b {
				m := WideMarket{Venue: "dex-" + t.chain, Kind: "swap", Coin: t.coin, Quote: wideDollars[t.chain].quote, Symbol: t.address, Rough: true, Next: now}
				m.Bid, m.Volume = amount(best[t.address], "priceUsd"), amount(best[t.address], "liquidity", "usd")
				m.Ask = m.Bid
				if m.Bid > 0 && m.Volume >= chainLiquidity {
					f.chain[m.Key()] = m
				} else {
					delete(f.chain, m.Key())
				}
			}
		}()
	}
	wg.Wait()
	f.stateMu.Lock()
	defer f.stateMu.Unlock()
	out := []WideMarket{}
	for k, m := range f.chain {
		if time.Since(m.Next) > chainStale {
			delete(f.chain, k)
			continue
		}
		m.Next = time.Time{}
		out = append(out, m)
	}
	return out
}

// swapQuote asks an aggregator what a trade would really return, across every
// pool it knows. It returns the raw output and the network cost in dollars.
func (f *wideFeeds) swapQuote(ctx context.Context, chain, in, out string, raw *big.Int) (*big.Int, float64, error) {
	var got string
	var gas float64
	if chain == "solana" {
		v, err := f.pull(ctx, "jupiter", "/swap/v1/quote", url.Values{"inputMint": {in}, "outputMint": {out}, "amount": {raw.String()}, "slippageBps": {"50"}})
		if err != nil {
			return nil, 0, err
		}
		got, gas = text(v, "outAmount"), 0.02
	} else {
		v, err := f.pull(ctx, "kyber", "/"+chain+"/api/v1/routes", url.Values{"tokenIn": {in}, "tokenOut": {out}, "amountIn": {raw.String()}})
		if err != nil {
			return nil, 0, err
		}
		got, gas = text(v, "data", "routeSummary", "amountOut"), amount(v, "data", "routeSummary", "gasUsd")+amount(v, "data", "routeSummary", "l1FeeUsd")
	}
	n, ok := new(big.Int).SetString(got, 10)
	if !ok || n.Sign() <= 0 {
		return nil, 0, errors.New("no route")
	}
	return n, gas, nil
}

var swapSizes = []float64{1000, 5000}

// swapBook turns quotes at two sizes into order-book levels. Prices already
// include pool fees and price impact.
func (f *wideFeeds) swapBook(ctx context.Context, m WideMarket) (VenueSnap, error) {
	chain := strings.TrimPrefix(m.Venue, "dex-")
	d, ok := wideDollars[chain]
	if !ok || m.Bid <= 0 {
		return VenueSnap{}, errors.New("unknown chain or price")
	}
	s := VenueSnap{}
	var decimals int
	pastQty, pastUSD, pastOut := 0.0, 0.0, 0.0
	for i, usd := range swapSizes {
		bought, gas, err := f.swapQuote(ctx, chain, d.address, m.Symbol, toUnits(usd, d.decimals))
		if err != nil {
			if i > 0 {
				break // the larger size is only extra depth
			}
			return s, err
		}
		if i == 0 {
			// Token decimals follow from the price, because the answer is always a
			// whole power of ten away.
			x := math.Log10(fromUnits(bought, 0) * m.Bid / usd)
			decimals = int(math.Round(x))
			if decimals < 0 || decimals > 30 || math.Abs(x-math.Round(x)) > 0.2 {
				return s, errors.New("quote does not match the listed price")
			}
		}
		back, gas2, err := f.swapQuote(ctx, chain, m.Symbol, d.address, bought)
		if err != nil {
			if i > 0 {
				break
			}
			return s, err
		}
		qty, out := fromUnits(bought, decimals), fromUnits(back, d.decimals)
		if i > 0 && (qty <= pastQty || out <= pastOut) {
			break
		}
		ask, bid := (usd-pastUSD)/(qty-pastQty), (out-pastOut)/(qty-pastQty)
		if i > 0 && (ask < s.Asks[0][0] || bid > s.Bids[0][0]) { // routing noise
			ask, bid = max(ask, s.Asks[0][0]), min(bid, s.Bids[0][0])
		}
		s.Asks, s.Bids = append(s.Asks, VenueLevel{ask, qty - pastQty}), append(s.Bids, VenueLevel{bid, qty - pastQty})
		s.Gas = max(s.Gas, gas, gas2)
		pastQty, pastUSD, pastOut = qty, usd, out
	}
	s.At = time.Now().UTC()
	return s, nil
}

// ---- check --------------------------------------------------------------

const wideCheckLimit = 400

func (f *wideFeeds) check(ctx context.Context, keys []string) map[string]WideCheck {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out := map[string]WideCheck{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, k := range keys {
		m, ok := f.find(k)
		if !ok {
			mu.Lock()
			out[k] = WideCheck{Error: "no longer listed"}
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := WideCheck{Market: m, Coin: f.coin(m), QuoteCoin: f.quoteCoin(m)}
			var s VenueSnap
			var err error
			if m.Kind == "swap" {
				s, err = f.swapBook(ctx, m)
			} else {
				s, err = f.book(ctx, m)
			}
			if err != nil {
				c.Error = err.Error()
			} else {
				c.Snap = &s
				if m.Kind == "perp" {
					if h, err := f.history(ctx, m); err == nil {
						c.History = &h
					}
				}
			}
			mu.Lock()
			out[k] = c
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}
func (f *wideFeeds) coin(m WideMarket) WideCoin {
	if m.Kind == "perp" {
		return nil
	}
	if m.Kind == "swap" { // a wallet can always send and receive
		return WideCoin{strings.TrimPrefix(m.Venue, "dex-"): {Address: m.Symbol, In: 1, Out: 1}}
	}
	f.stateMu.RLock()
	defer f.stateMu.RUnlock()
	if f.coinErr[m.Venue] != "" || time.Since(f.coinsAt) > coinRefresh+time.Minute {
		return nil
	}
	return f.coins[m.Venue][m.Coin]
}

func (f *wideFeeds) quoteCoin(m WideMarket) WideCoin {
	if m.Kind == "swap" {
		d, ok := wideDollars[strings.TrimPrefix(m.Venue, "dex-")]
		if !ok || d.quote != m.Quote {
			return nil
		}
		m.Symbol = d.address
	}
	m.Coin = m.Quote
	return f.coin(m)
}
