package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// Historical frames use hourly closes and actually settled funding. There is
// no historical order book, so each close gets a fixed one basis point half
// spread and unlimited size. That is acceptable for funding differences held
// for days and useless for price gaps, which need recorded books instead.
const venueHistoryHalfSpread = 0.0001

func (v *venueFeeds) hourly(ctx context.Context, m VenueMarket, start, end time.Time) (map[int64]float64, error) {
	out := map[int64]float64{}
	ms := func(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 10) }
	sym := m.Base + m.Quote
	put := func(open flexNumber, px flexNumber) {
		at := milli(open).Add(time.Hour)
		// Only prices on the hourly grid count towards coverage.
		if px > 0 && at.Equal(at.Truncate(time.Hour)) && !at.Before(start) && !at.After(end) {
			out[at.Unix()] = float64(px)
		}
	}
	size := map[string]int{"binance": 1000, "bybit": 1000, "okx": 100, "hyperliquid": 4000, "coinbase": 300}[m.Venue]
	if size == 0 {
		return nil, fmt.Errorf("%s has no hourly history", m.Venue)
	}
	for from := start.Add(-time.Hour); from.Before(end); from = from.Add(time.Duration(size) * time.Hour) {
		to := from.Add(time.Duration(size) * time.Hour)
		if to.After(end) {
			to = end
		}
		switch m.Venue {
		case "binance":
			var rows [][]json.RawMessage
			venue, path := "binance-perp", "/fapi/v1/klines"
			if m.Kind == "spot" {
				venue, path = "binance", "/api/v3/klines"
			}
			if err := v.get(ctx, venue, path, url.Values{"symbol": {sym}, "interval": {"1h"}, "startTime": {ms(from)}, "endTime": {strconv.FormatInt(to.UnixMilli()-1, 10)}, "limit": {"1000"}}, &rows); err != nil {
				return nil, err
			}
			for _, r := range rows {
				var at, px flexNumber
				if len(r) < 5 || json.Unmarshal(r[0], &at) != nil || json.Unmarshal(r[4], &px) != nil {
					return nil, errors.New("binance: invalid candle")
				}
				put(at, px)
			}
		case "bybit":
			var r struct {
				RetCode int
				RetMsg  string
				Result  struct{ List [][]flexNumber }
			}
			category := "linear"
			if m.Kind == "spot" {
				category = "spot"
			}
			if err := v.get(ctx, "bybit", "/v5/market/kline", url.Values{"category": {category}, "symbol": {sym}, "interval": {"60"}, "start": {ms(from)}, "end": {strconv.FormatInt(to.UnixMilli()-1, 10)}, "limit": {"1000"}}, &r); err != nil {
				return nil, err
			}
			if r.RetCode != 0 { // sent as a normal reply
				return nil, fmt.Errorf("bybit %s: %s", sym, r.RetMsg)
			}
			for _, x := range r.Result.List {
				if len(x) > 4 {
					put(x[0], x[4])
				}
			}
		case "okx":
			var r struct{ Data [][]flexNumber }
			inst := m.Base + "-" + m.Quote
			if m.Kind == "perp" {
				inst += "-SWAP"
			}
			if err := v.get(ctx, "okx", "/api/v5/market/history-candles", url.Values{"instId": {inst}, "bar": {"1H"}, "after": {ms(to)}, "before": {strconv.FormatInt(from.UnixMilli()-1, 10)}, "limit": {"100"}}, &r); err != nil {
				return nil, err
			}
			for _, x := range r.Data {
				if len(x) > 4 {
					put(x[0], x[4])
				}
			}
			if err := waitForRetry(ctx, 120*time.Millisecond); err != nil {
				return nil, err
			}
		case "hyperliquid":
			var rows []struct {
				Open flexNumber `json:"t"`
				// Named so the decoder, which ignores case, cannot store the
				// closing time "T" in Open.
				End   flexNumber `json:"T"`
				Close flexNumber `json:"c"`
			}
			if err := v.post(ctx, "hyperliquid", "/info", map[string]any{"type": "candleSnapshot", "req": map[string]any{"coin": m.Base, "interval": "1h", "startTime": from.UnixMilli(), "endTime": to.UnixMilli() - 1}}, &rows); err != nil {
				return nil, err
			}
			for _, x := range rows {
				put(x.Open, x.Close)
			}
		case "coinbase":
			var rows [][]flexNumber
			if err := v.get(ctx, "coinbase", "/products/"+m.Base+"-"+m.Quote+"/candles", url.Values{"granularity": {"3600"}, "start": {from.Format(time.RFC3339)}, "end": {to.Add(-time.Second).Format(time.RFC3339)}}, &rows); err != nil {
				return nil, err
			}
			for _, x := range rows {
				if len(x) > 4 {
					put(x[0]*1000, x[4])
				}
			}
			if err := waitForRetry(ctx, 120*time.Millisecond); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (v *venueFeeds) history(ctx context.Context, markets []string, start, end time.Time) ([]VenueFrame, error) {
	hours := int(end.Sub(start) / time.Hour)
	if hours < 24 || hours > 90*24 || len(markets) < 2 || len(markets) > 12 {
		return nil, errors.New("history covers 1 to 90 days and 2 to 12 markets")
	}
	usdt, err := v.hourly(ctx, VenueMarket{"coinbase", "spot", "USDT", "USD"}, start, end)
	if err != nil {
		return nil, err
	}
	cross, err := v.hourly(ctx, VenueMarket{"binance", "spot", "USDC", "USDT"}, start, end)
	if err != nil {
		return nil, err
	}
	type series struct {
		px       map[int64]float64
		funding  []VenueFunding
		next     int
		rate, hr float64
	}
	all := map[string]*series{}
	for _, k := range markets {
		m, err := validVenueMarket(k)
		if err != nil {
			return nil, err
		}
		switch m.Venue + ":" + m.Kind {
		case "binance:perp", "bybit:perp", "okx:perp", "hyperliquid:perp", "binance:spot", "bybit:spot", "okx:spot", "coinbase:spot":
		default:
			return nil, fmt.Errorf("%s %s has no price history here; use Binance, Bybit or OKX, Hyperliquid perpetuals or Coinbase spot, or start a live paper book", m.Venue, m.Kind)
		}
		s := &series{}
		if s.px, err = v.hourly(ctx, m, start, end); err != nil {
			return nil, err
		}
		if len(s.px)*100 < hours*98 {
			return nil, fmt.Errorf("%s has %d of %d hourly prices", k, len(s.px), hours)
		}
		if all[k] = s; m.Kind != "perp" {
			continue // a coin pays no funding
		}
		if s.funding, err = v.settled(ctx, m, start.Add(-72*time.Hour), end); err != nil {
			return nil, err
		}
		if len(s.funding) < 2 || s.funding[0].At.After(start) {
			return nil, fmt.Errorf("%s does not publish funding back to %s", k, start.Format(time.DateOnly))
		}
		for i := 1; i < len(s.funding); i++ {
			if s.funding[i].At.Sub(s.funding[i-1].At) > 9*time.Hour {
				return nil, fmt.Errorf("%s has a funding gap at %s", k, s.funding[i].At.Format(time.RFC3339))
			}
		}
	}
	frames := []VenueFrame{}
	rates := map[string]VenueRate{}
	for at := start; !at.After(end); at = at.Add(time.Hour) {
		f := VenueFrame{At: at, Snaps: map[string]VenueSnap{}, Rates: map[string]VenueRate{}}
		if p := usdt[at.Unix()]; p > 0 {
			rates["USDT"] = VenueRate{p, at}
			if c := cross[at.Unix()]; c > 0 {
				rates["USDC"] = VenueRate{p * c, at}
			}
		}
		for c, r := range rates {
			f.Rates[c] = r
		}
		for _, k := range markets {
			s := all[k]
			for s.next < len(s.funding) && !s.funding[s.next].At.After(at) {
				x := s.funding[s.next]
				if s.next > 0 {
					s.hr = x.At.Sub(s.funding[s.next-1].At).Hours()
				}
				s.rate = x.Rate
				if x.At.After(start) {
					f.Funding = append(f.Funding, x)
				}
				s.next++
			}
			if p := s.px[at.Unix()]; p > 0 {
				// The latest settled rate stands in for the estimate, so a
				// decision never sees a payment before it happened.
				f.Snaps[k] = VenueSnap{Bids: []VenueLevel{{p * (1 - venueHistoryHalfSpread), 1e9}}, Asks: []VenueLevel{{p * (1 + venueHistoryHalfSpread), 1e9}}, Mark: p, Rate: s.rate, Hours: s.hr, At: at}
			}
		}
		if len(f.Snaps) > 0 {
			frames = append(frames, f)
		}
	}
	return frames, nil
}
