package main

// Public, keyless market data for several venues. Fixed endpoints only: no
// account credentials and no order methods exist in this file.

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type venueFeeds struct {
	client *http.Client
	base   map[string]string
	mu     sync.Mutex
	okx    map[string]float64 // contract value in base units
	hours  map[string]float64 // Binance funding interval by symbol
	hoursT time.Time
	wide   *wideFeeds // every other venue
}

func newVenueFeeds() *venueFeeds {
	return &venueFeeds{client: &http.Client{Timeout: 8 * time.Second}, okx: map[string]float64{}, hours: map[string]float64{}, base: map[string]string{
		"binance": "https://api.binance.com", "binance-perp": "https://fapi.binance.com", "bybit": "https://api.bybit.com",
		"okx": "https://www.okx.com", "hyperliquid": "https://api.hyperliquid.xyz", "kraken": "https://api.kraken.com",
		"coinbase": "https://api.exchange.coinbase.com", "bitflyer": "https://api.bitflyer.com", "upbit": "https://api.upbit.com",
		"yahoo": yahooDefaultBase, "uniswap-base": "https://mainnet.base.org",
	}}
}

var liveVenueFeeds = newVenueFeeds()

// venueCatalog lists what each venue can supply.
var venueCatalog = map[string]map[string][]string{
	"binance":      {"spot": {"USDT", "USDC"}, "perp": {"USDT"}},
	"bybit":        {"spot": {"USDT", "USDC"}, "perp": {"USDT"}},
	"okx":          {"spot": {"USDT", "USDC"}, "perp": {"USDT"}},
	"hyperliquid":  {"perp": {"USDC"}},
	"kraken":       {"spot": {"USD", "EUR"}},
	"coinbase":     {"spot": {"USD"}},
	"bitflyer":     {"spot": {"JPY"}},
	"upbit":        {"spot": {"KRW"}},
	"uniswap-base": {"swap": {"USDC"}},
}

func validVenueMarket(key string) (VenueMarket, error) {
	m, err := ParseVenueMarket(key)
	if err != nil {
		return m, err
	}
	for _, q := range venueCatalog[m.Venue][m.Kind] {
		if q == m.Quote {
			if m.Venue == "uniswap-base" && m.Base != "ETH" {
				return m, errors.New("uniswap-base supports ETH-USDC only")
			}
			return m, nil
		}
	}
	if chainVenue(m) {
		return m, nil
	}
	if m.Kind != "swap" && wideKinds[m.Venue+":"+m.Kind] && wideQuoteSet[m.Quote] {
		return m, nil
	}
	return m, fmt.Errorf("%s is not a supported market", key)
}

func (v *venueFeeds) get(ctx context.Context, venue, path string, q url.Values, out any) error {
	u := v.base[venue] + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	raw, err := publicGET(ctx, v.client, venue, u, 8<<20, map[string]string{"Accept": "application/json", "User-Agent": "Mozilla/5.0"})
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
func (v *venueFeeds) post(ctx context.Context, venue, path string, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.base[venue]+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := v.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s request: %w", venue, err)
	}
	defer res.Body.Close()
	raw, err = io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%s HTTP %d", venue, res.StatusCode)
	}
	return json.Unmarshal(raw, out)
}

// flexNumber accepts numbers sent as strings or as JSON numbers.
type flexNumber float64

func (n *flexNumber) UnmarshalJSON(raw []byte) error {
	s := strings.Trim(string(raw), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	if !finite(f) {
		return errors.New("non-finite number")
	}
	*n = flexNumber(f)
	return nil
}

const venueDepth = 20

// venueLevels scales sizes to base units and enforces ordering, so a
// malformed or crossed book is never treated as a price gap.
func venueLevels(rows [][]flexNumber, scale float64, bids bool) ([]VenueLevel, error) {
	out := []VenueLevel{}
	for _, row := range rows {
		if len(row) < 2 {
			return nil, errors.New("short order book row")
		}
		px, size := float64(row[0]), float64(row[1])*scale
		if px <= 0 || size <= 0 {
			continue
		}
		if n := len(out); n > 0 && (bids && px > out[n-1][0] || !bids && px < out[n-1][0]) {
			return nil, errors.New("unsorted order book")
		}
		out = append(out, VenueLevel{px, size})
		if len(out) == venueDepth {
			break
		}
	}
	if len(out) == 0 {
		return nil, errors.New("empty order book side")
	}
	return out, nil
}
func venueSnapshot(bids, asks [][]flexNumber, scale float64, at time.Time) (VenueSnap, error) {
	b, err := venueLevels(bids, scale, true)
	if err != nil {
		return VenueSnap{}, err
	}
	a, err := venueLevels(asks, scale, false)
	if err != nil {
		return VenueSnap{}, err
	}
	if b[0][0] >= a[0][0] {
		return VenueSnap{}, errors.New("crossed order book")
	}
	return VenueSnap{Bids: b, Asks: a, At: at.UTC()}, nil
}
func milli(n flexNumber) time.Time { return time.UnixMilli(int64(n)).UTC() }

func (v *venueFeeds) okxSize(ctx context.Context, inst string) (float64, error) {
	v.mu.Lock()
	size := v.okx[inst]
	v.mu.Unlock()
	if size > 0 {
		return size, nil
	}
	var r struct {
		Data []struct {
			Val  flexNumber `json:"ctVal"`
			Mult flexNumber `json:"ctMult"`
			Type string     `json:"ctType"`
		}
	}
	if err := v.get(ctx, "okx", "/api/v5/public/instruments", url.Values{"instType": {"SWAP"}, "instId": {inst}}, &r); err != nil {
		return 0, err
	}
	if len(r.Data) != 1 || r.Data[0].Type != "linear" || r.Data[0].Val <= 0 {
		return 0, fmt.Errorf("okx: %s is not a linear contract", inst)
	}
	size = float64(r.Data[0].Val)
	if r.Data[0].Mult > 0 {
		size *= float64(r.Data[0].Mult)
	}
	v.mu.Lock()
	v.okx[inst] = size
	v.mu.Unlock()
	return size, nil
}
func (v *venueFeeds) binanceHours(ctx context.Context, symbol string) (float64, error) {
	v.mu.Lock()
	fresh := time.Since(v.hoursT) < 6*time.Hour
	h := v.hours[symbol]
	v.mu.Unlock()
	if !fresh {
		var rows []struct {
			Symbol string  `json:"symbol"`
			Hours  float64 `json:"fundingIntervalHours"`
		}
		if err := v.get(ctx, "binance-perp", "/fapi/v1/fundingInfo", nil, &rows); err != nil {
			return 0, err
		}
		v.mu.Lock()
		v.hours = map[string]float64{}
		for _, r := range rows {
			v.hours[r.Symbol] = r.Hours
		}
		v.hoursT = time.Now()
		h = v.hours[symbol]
		v.mu.Unlock()
	}
	if h <= 0 {
		h = 8 // the documented default for symbols that are not listed
	}
	return h, nil
}

func (v *venueFeeds) snap(ctx context.Context, m VenueMarket) (VenueSnap, error) {
	if v.wide != nil && v.wide.renamed(m) {
		return v.wide.snapshot(ctx, m)
	}
	depth := strconv.Itoa(venueDepth)
	now := func() time.Time { return time.Now().UTC() }
	sym := m.Base + m.Quote
	switch m.Venue + ":" + m.Kind {
	case "binance:spot", "binance:perp":
		var r struct{ Bids, Asks [][]flexNumber }
		if m.Kind == "spot" {
			if err := v.get(ctx, "binance", "/api/v3/depth", url.Values{"symbol": {sym}, "limit": {depth}}, &r); err != nil {
				return VenueSnap{}, err
			}
			return venueSnapshot(r.Bids, r.Asks, 1, now())
		}
		if err := v.get(ctx, "binance-perp", "/fapi/v1/depth", url.Values{"symbol": {sym}, "limit": {depth}}, &r); err != nil {
			return VenueSnap{}, err
		}
		s, err := venueSnapshot(r.Bids, r.Asks, 1, now())
		if err != nil {
			return s, err
		}
		var p struct {
			Mark flexNumber `json:"markPrice"`
			Rate flexNumber `json:"lastFundingRate"`
			Next flexNumber `json:"nextFundingTime"`
		}
		if err := v.get(ctx, "binance-perp", "/fapi/v1/premiumIndex", url.Values{"symbol": {sym}}, &p); err != nil {
			return s, err
		}
		s.Mark, s.Rate, s.Next = float64(p.Mark), float64(p.Rate), milli(p.Next)
		s.Hours, err = v.binanceHours(ctx, sym)
		return s, err
	case "bybit:spot", "bybit:perp":
		cat := "spot"
		if m.Kind == "perp" {
			cat = "linear"
		}
		var r struct {
			Code   int `json:"retCode"`
			Result struct {
				A, B [][]flexNumber
			}
		}
		if err := v.get(ctx, "bybit", "/v5/market/orderbook", url.Values{"category": {cat}, "symbol": {sym}, "limit": {"50"}}, &r); err != nil {
			return VenueSnap{}, err
		}
		if r.Code != 0 {
			return VenueSnap{}, fmt.Errorf("bybit code %d", r.Code)
		}
		s, err := venueSnapshot(r.Result.B, r.Result.A, 1, now())
		if err != nil || m.Kind == "spot" {
			return s, err
		}
		var t struct {
			Result struct {
				List []struct {
					Mark  flexNumber `json:"markPrice"`
					Rate  flexNumber `json:"fundingRate"`
					Next  flexNumber `json:"nextFundingTime"`
					Hours flexNumber `json:"fundingIntervalHour"`
				}
			}
		}
		if err := v.get(ctx, "bybit", "/v5/market/tickers", url.Values{"category": {"linear"}, "symbol": {sym}}, &t); err != nil {
			return s, err
		}
		if len(t.Result.List) != 1 {
			return s, errors.New("bybit: ticker missing")
		}
		x := t.Result.List[0]
		s.Mark, s.Rate, s.Next, s.Hours = float64(x.Mark), float64(x.Rate), milli(x.Next), float64(x.Hours)
		if s.Hours <= 0 {
			s.Hours, err = v.bybitHours(ctx, sym)
		}
		return s, err
	case "okx:spot", "okx:perp":
		inst, scale := m.Base+"-"+m.Quote, 1.0
		if m.Kind == "perp" {
			inst += "-SWAP"
			var err error
			if scale, err = v.okxSize(ctx, inst); err != nil {
				return VenueSnap{}, err
			}
		}
		var r struct {
			Code string
			Data []struct{ Asks, Bids [][]flexNumber }
		}
		if err := v.get(ctx, "okx", "/api/v5/market/books", url.Values{"instId": {inst}, "sz": {depth}}, &r); err != nil {
			return VenueSnap{}, err
		}
		if r.Code != "0" || len(r.Data) != 1 {
			return VenueSnap{}, fmt.Errorf("okx code %s", r.Code)
		}
		s, err := venueSnapshot(r.Data[0].Bids, r.Data[0].Asks, scale, now())
		if err != nil || m.Kind == "spot" {
			return s, err
		}
		var f struct {
			Data []struct {
				Rate flexNumber `json:"fundingRate"`
				At   flexNumber `json:"fundingTime"`
				Next flexNumber `json:"nextFundingTime"`
			}
		}
		if err := v.get(ctx, "okx", "/api/v5/public/funding-rate", url.Values{"instId": {inst}}, &f); err != nil {
			return s, err
		}
		if len(f.Data) != 1 {
			return s, errors.New("okx: funding missing")
		}
		s.Rate, s.Next = float64(f.Data[0].Rate), milli(f.Data[0].At)
		if s.Hours = milli(f.Data[0].Next).Sub(s.Next).Hours(); s.Hours <= 0 || s.Hours > 24 {
			return s, errors.New("okx: invalid funding interval")
		}
		return s, nil
	case "hyperliquid:perp":
		var r struct {
			Levels [][]struct {
				Px, Sz flexNumber
			}
		}
		if err := v.post(ctx, "hyperliquid", "/info", map[string]any{"type": "l2Book", "coin": m.Base}, &r); err != nil {
			return VenueSnap{}, err
		}
		if len(r.Levels) != 2 {
			return VenueSnap{}, errors.New("hyperliquid: book missing")
		}
		sides := [2][][]flexNumber{}
		for i := range sides {
			for _, l := range r.Levels[i] {
				sides[i] = append(sides[i], []flexNumber{l.Px, l.Sz})
			}
		}
		s, err := venueSnapshot(sides[0], sides[1], 1, now())
		if err != nil {
			return s, err
		}
		var meta []json.RawMessage
		if err := v.post(ctx, "hyperliquid", "/info", map[string]any{"type": "metaAndAssetCtxs"}, &meta); err != nil {
			return s, err
		}
		var u struct{ Universe []struct{ Name string } }
		var c []struct {
			Funding flexNumber `json:"funding"`
			Mark    flexNumber `json:"markPx"`
		}
		if len(meta) != 2 || json.Unmarshal(meta[0], &u) != nil || json.Unmarshal(meta[1], &c) != nil || len(c) < len(u.Universe) {
			return s, errors.New("hyperliquid: invalid asset data")
		}
		for i, x := range u.Universe {
			if x.Name == m.Base {
				s.Mark, s.Rate, s.Hours, s.Next = float64(c[i].Mark), float64(c[i].Funding), 1, s.At.Truncate(time.Hour).Add(time.Hour)
				return s, nil
			}
		}
		return s, fmt.Errorf("hyperliquid: %s is not listed", m.Base)
	case "kraken:spot":
		return v.krakenBook(ctx, krakenBase(m.Base)+m.Quote)
	case "coinbase:spot":
		// Best level only. The full book is large, so visible size is
		// deliberately conservative.
		var r struct{ Bids, Asks [][]flexNumber }
		if err := v.get(ctx, "coinbase", "/products/"+m.Base+"-"+m.Quote+"/book", url.Values{"level": {"1"}}, &r); err != nil {
			return VenueSnap{}, err
		}
		return venueSnapshot(r.Bids, r.Asks, 1, now())
	case "bitflyer:spot":
		var r struct {
			Bids, Asks []struct{ Price, Size flexNumber }
		}
		if err := v.get(ctx, "bitflyer", "/v1/board", url.Values{"product_code": {m.Base + "_JPY"}}, &r); err != nil {
			return VenueSnap{}, err
		}
		var bids, asks [][]flexNumber
		for _, l := range r.Bids {
			bids = append(bids, []flexNumber{l.Price, l.Size})
		}
		for _, l := range r.Asks {
			asks = append(asks, []flexNumber{l.Price, l.Size})
		}
		return venueSnapshot(bids, asks, 1, now())
	case "upbit:spot":
		var r []struct {
			Units []struct {
				Ask     flexNumber `json:"ask_price"`
				Bid     flexNumber `json:"bid_price"`
				AskSize flexNumber `json:"ask_size"`
				BidSize flexNumber `json:"bid_size"`
			} `json:"orderbook_units"`
		}
		if err := v.get(ctx, "upbit", "/v1/orderbook", url.Values{"markets": {"KRW-" + m.Base}}, &r); err != nil {
			return VenueSnap{}, err
		}
		if len(r) != 1 {
			return VenueSnap{}, errors.New("upbit: book missing")
		}
		var bids, asks [][]flexNumber
		for _, l := range r[0].Units {
			bids = append(bids, []flexNumber{l.Bid, l.BidSize})
			asks = append(asks, []flexNumber{l.Ask, l.AskSize})
		}
		return venueSnapshot(bids, asks, 1, now())
	case "uniswap-base:swap":
		return v.uniswap(ctx)
	}
	if v.wide != nil {
		return v.wide.snapshot(ctx, m)
	}
	return VenueSnap{}, fmt.Errorf("%s has no feed", m.Key())
}

func (v *venueFeeds) bybitHours(ctx context.Context, sym string) (float64, error) {
	var r struct {
		Result struct {
			List []struct {
				Minutes flexNumber `json:"fundingInterval"`
			}
		}
	}
	if err := v.get(ctx, "bybit", "/v5/market/instruments-info", url.Values{"category": {"linear"}, "symbol": {sym}}, &r); err != nil {
		return 0, err
	}
	if len(r.Result.List) != 1 || r.Result.List[0].Minutes <= 0 {
		return 0, errors.New("bybit: funding interval missing")
	}
	return float64(r.Result.List[0].Minutes) / 60, nil
}

func krakenBase(base string) string {
	if base == "BTC" {
		return "XBT"
	}
	return base
}
func (v *venueFeeds) krakenBook(ctx context.Context, pair string) (VenueSnap, error) {
	var r struct {
		Error  []string
		Result map[string]struct{ Bids, Asks [][]flexNumber }
	}
	if err := v.get(ctx, "kraken", "/0/public/Depth", url.Values{"pair": {pair}, "count": {strconv.Itoa(venueDepth)}}, &r); err != nil {
		return VenueSnap{}, err
	}
	if len(r.Error) > 0 {
		return VenueSnap{}, fmt.Errorf("kraken: %s", strings.Join(r.Error, ", "))
	}
	for _, b := range r.Result {
		return venueSnapshot(b.Bids, b.Asks, 1, time.Now().UTC())
	}
	return VenueSnap{}, errors.New("kraken: book missing")
}

// rates returns USD for one unit of each currency. Kraken trades these pairs
// around the clock. JPY and KRW have no liquid public market there, so they use
// the interbank quote with its own timestamp and go stale at weekends on
// purpose: a gap measured against Friday's rate is not a gap.
func (v *venueFeeds) rate(ctx context.Context, currency string) (VenueRate, error) {
	pairs := map[string]string{"USDT": "USDTUSD", "USDC": "USDCUSD", "EUR": "EURUSD"}
	if pair, ok := pairs[currency]; ok {
		s, err := v.krakenBook(ctx, pair)
		if err != nil {
			return VenueRate{}, err
		}
		if spread := (s.Asks[0][0] - s.Bids[0][0]) / s.Mid(); spread > 0.005 {
			return VenueRate{}, fmt.Errorf("%s spread is too wide (%.2f%%)", pair, spread*100)
		}
		return VenueRate{s.Mid(), s.At}, nil
	}
	if wideQuoteSet[currency] {
		var r struct {
			Chart struct {
				Result []struct {
					Meta struct {
						Price float64 `json:"regularMarketPrice"`
						Time  int64   `json:"regularMarketTime"`
					}
				}
			}
		}
		if err := v.get(ctx, "yahoo", "/v8/finance/chart/"+currency+"=X", url.Values{"range": {"1d"}, "interval": {"1d"}}, &r); err != nil {
			return VenueRate{}, err
		}
		if len(r.Chart.Result) != 1 || r.Chart.Result[0].Meta.Price <= 0 || r.Chart.Result[0].Meta.Time <= 0 {
			return VenueRate{}, fmt.Errorf("%s rate missing", currency)
		}
		return VenueRate{1 / r.Chart.Result[0].Meta.Price, time.Unix(r.Chart.Result[0].Meta.Time, 0).UTC()}, nil
	}
	return VenueRate{}, fmt.Errorf("no rate source for %s", currency)
}

// settled returns funding payments in (from, to].
func (v *venueFeeds) settled(ctx context.Context, m VenueMarket, from, to time.Time) ([]VenueFunding, error) {
	switch m.Venue {
	case "binance", "bybit", "okx", "hyperliquid":
		if v.wide != nil && v.wide.renamed(m) {
			return v.wide.settledFor(ctx, m, from, to)
		}
	default:
		if v.wide != nil {
			return v.wide.settledFor(ctx, m, from, to)
		}
	}
	out := []VenueFunding{}
	add := func(at time.Time, rate, mark float64) {
		// Venues stamp a settlement up to a few seconds past its hour.
		if r := at.Round(time.Minute); at.Sub(r) < 30*time.Second && r.Sub(at) < 30*time.Second {
			at = r
		}
		if at.After(from) && !at.After(to) {
			out = append(out, VenueFunding{Market: m.Key(), At: at.UTC(), Rate: rate, Mark: mark})
		}
	}
	ms := func(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 10) }
	sym := m.Base + m.Quote
	for page, cur, stop := 0, from, to; page < 60; page++ {
		n, first, last := 0, time.Time{}, time.Time{}
		see := func(at time.Time) {
			n++
			if first.IsZero() || at.Before(first) {
				first = at
			}
			if at.After(last) {
				last = at
			}
		}
		more, forward := false, false
		switch m.Venue {
		case "binance":
			var rows []struct {
				At   flexNumber `json:"fundingTime"`
				Rate flexNumber `json:"fundingRate"`
				Mark flexNumber `json:"markPrice"`
			}
			if err := v.get(ctx, "binance-perp", "/fapi/v1/fundingRate", url.Values{"symbol": {sym}, "startTime": {ms(cur.Add(time.Millisecond))}, "endTime": {ms(to.Add(30 * time.Second))}, "limit": {"1000"}}, &rows); err != nil {
				return nil, err
			}
			for _, r := range rows {
				see(milli(r.At))
				add(milli(r.At), float64(r.Rate), float64(r.Mark))
			}
			more, forward = n == 1000, true
		case "bybit":
			var r struct {
				Result struct {
					List []struct {
						At   flexNumber `json:"fundingRateTimestamp"`
						Rate flexNumber `json:"fundingRate"`
					}
				}
			}
			if err := v.get(ctx, "bybit", "/v5/market/funding/history", url.Values{"category": {"linear"}, "symbol": {sym}, "startTime": {ms(from)}, "endTime": {ms(stop.Add(30 * time.Second))}, "limit": {"200"}}, &r); err != nil {
				return nil, err
			}
			for _, x := range r.Result.List {
				see(milli(x.At))
				add(milli(x.At), float64(x.Rate), 0)
			}
			more = n == 200
		case "okx":
			var r struct {
				Data []struct {
					At   flexNumber `json:"fundingTime"`
					Rate flexNumber `json:"realizedRate"`
				}
			}
			if err := v.get(ctx, "okx", "/api/v5/public/funding-rate-history", url.Values{"instId": {m.Base + "-" + m.Quote + "-SWAP"}, "after": {ms(stop.Add(30 * time.Second))}, "limit": {"100"}}, &r); err != nil {
				return nil, err
			}
			for _, x := range r.Data {
				see(milli(x.At))
				add(milli(x.At), float64(x.Rate), 0)
			}
			more = n == 100 && first.After(from)
		case "hyperliquid":
			var rows []struct {
				Time flexNumber
				Rate flexNumber `json:"fundingRate"`
			}
			if err := v.post(ctx, "hyperliquid", "/info", map[string]any{"type": "fundingHistory", "coin": m.Base, "startTime": cur.UnixMilli() + 1, "endTime": to.Add(30 * time.Second).UnixMilli()}, &rows); err != nil {
				return nil, err
			}
			for _, x := range rows {
				see(milli(x.Time))
				add(milli(x.Time), float64(x.Rate), 0)
			}
			more, forward = n == 500, true
		default:
			return nil, fmt.Errorf("%s has no funding", m.Venue)
		}
		if !more {
			break
		}
		if forward {
			cur = last
		} else {
			stop = first.Add(-time.Minute)
		}
	}
	seen := map[int64]bool{}
	unique := out[:0]
	for _, f := range out {
		if !seen[f.At.Unix()] {
			seen[f.At.Unix()] = true
			unique = append(unique, f)
		}
	}
	sort.Slice(unique, func(i, j int) bool { return unique[i].At.Before(unique[j].At) })
	return unique, nil
}

// ---- Uniswap v3 on Base -------------------------------------------------
//
// An on-chain pool has no order book. Quoting several sizes in one block and
// taking the differences gives equivalent levels whose prices already include
// the pool fee and the price impact.

const (
	uniswapQuoterV2 = "0x3d4e44Eb1374240CE5F1B871ab261CD16335B76a"
	baseWETH        = "0x4200000000000000000000000000000000000006"
	baseUSDC        = "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913"
	uniswapPoolFee  = 500
	uniswapGasUnits = 180000

	uniswapBlocksBehind = 2
)

var uniswapSizes = []float64{0.1, 0.5, 2, 10}

func abiWord(n *big.Int) string { return fmt.Sprintf("%064x", n) }
func abiAddress(a string) string {
	return strings.Repeat("0", 24) + strings.ToLower(strings.TrimPrefix(a, "0x"))
}
func toUnits(v float64, decimals int) *big.Int {
	f := new(big.Float).SetPrec(128).SetFloat64(v)
	f.Mul(f, new(big.Float).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)))
	n, _ := f.Int(nil)
	return n
}
func fromUnits(n *big.Int, decimals int) float64 {
	f, _ := new(big.Float).Quo(new(big.Float).SetInt(n), new(big.Float).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil))).Float64()
	return f
}

type rpcCall struct {
	Version string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}
type rpcReply struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct{ Message string }
}

func (v *venueFeeds) rpc(ctx context.Context, calls []rpcCall) (map[int]string, error) {
	var replies []rpcReply
	if err := v.post(ctx, "uniswap-base", "", calls, &replies); err != nil {
		return nil, err
	}
	out := map[int]string{}
	for _, r := range replies {
		var s string
		if r.Error != nil {
			return nil, fmt.Errorf("base rpc: %s", r.Error.Message)
		}
		if json.Unmarshal(r.Result, &s) != nil {
			return nil, errors.New("base rpc: invalid result")
		}
		out[r.ID] = s
	}
	if len(out) != len(calls) {
		return nil, errors.New("base rpc: missing replies")
	}
	return out, nil
}

func (v *venueFeeds) uniswap(ctx context.Context) (VenueSnap, error) {
	head, err := v.rpc(ctx, []rpcCall{{"2.0", 1, "eth_blockNumber", []any{}}, {"2.0", 2, "eth_gasPrice", []any{}}})
	if err != nil {
		return VenueSnap{}, err
	}
	latest, ok := new(big.Int).SetString(strings.TrimPrefix(head[1], "0x"), 16)
	if !ok || latest.Cmp(big.NewInt(uniswapBlocksBehind)) <= 0 {
		return VenueSnap{}, errors.New("uniswap: invalid block number")
	}
	// The public endpoint spreads calls over nodes that may not all have the
	// newest block yet, so every quote uses one slightly older block.
	block := fmt.Sprintf("0x%x", new(big.Int).Sub(latest, big.NewInt(uniswapBlocksBehind)))
	calls := []rpcCall{}
	for i, size := range uniswapSizes {
		amount := toUnits(size, 18)
		// quoteExactInputSingle((tokenIn,tokenOut,amountIn,fee,limit)): sell ETH
		sell := "0xc6a5026a" + abiAddress(baseWETH) + abiAddress(baseUSDC) + abiWord(amount) + abiWord(big.NewInt(uniswapPoolFee)) + abiWord(new(big.Int))
		// quoteExactOutputSingle((tokenIn,tokenOut,amount,fee,limit)): buy ETH
		buy := "0xbd21704a" + abiAddress(baseUSDC) + abiAddress(baseWETH) + abiWord(amount) + abiWord(big.NewInt(uniswapPoolFee)) + abiWord(new(big.Int))
		calls = append(calls, rpcCall{"2.0", 2 * i, "eth_call", []any{map[string]string{"to": uniswapQuoterV2, "data": sell}, block}},
			rpcCall{"2.0", 2*i + 1, "eth_call", []any{map[string]string{"to": uniswapQuoterV2, "data": buy}, block}})
	}
	replies, err := v.rpc(ctx, calls)
	if err != nil {
		return VenueSnap{}, err
	}
	s := VenueSnap{At: time.Now().UTC().Add(-uniswapBlocksBehind * 2 * time.Second)} // Base makes a block every 2s
	lastSell, lastBuy, lastSize := 0.0, 0.0, 0.0
	for i, size := range uniswapSizes {
		got, e1 := abiFirstWord(replies[2*i])
		paid, e2 := abiFirstWord(replies[2*i+1])
		if err := errors.Join(e1, e2); err != nil {
			return s, err
		}
		sold, bought := fromUnits(got, 6), fromUnits(paid, 6)
		step := size - lastSize
		s.Bids = append(s.Bids, VenueLevel{(sold - lastSell) / step, step})
		s.Asks = append(s.Asks, VenueLevel{(bought - lastBuy) / step, step})
		lastSell, lastBuy, lastSize = sold, bought, size
	}
	if s.Mid() <= 0 || s.Bids[0][0] >= s.Asks[0][0] {
		return s, errors.New("uniswap: invalid pool quote")
	}
	price, ok := new(big.Int).SetString(strings.TrimPrefix(head[2], "0x"), 16)
	if !ok {
		return s, errors.New("uniswap: invalid gas price")
	}
	// Doubled to leave room for the separate data fee and priority bidding.
	s.Gas = math.Max(0.01, 2*fromUnits(price, 18)*uniswapGasUnits*s.Mid())
	return s, nil
}
func abiFirstWord(s string) (*big.Int, error) {
	raw, err := hex.DecodeString(strings.TrimPrefix(s, "0x"))
	if err != nil || len(raw) < 32 {
		return nil, errors.New("short contract reply")
	}
	n := new(big.Int).SetBytes(raw[:32])
	if n.Sign() <= 0 {
		return nil, errors.New("contract returned no amount")
	}
	return n, nil
}
