package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Public, fixed endpoints only. No account credentials or order methods.
type hedgeFeed struct {
	spot, perp string
	client     *http.Client
}

func publicHedgeFeed() hedgeFeed {
	return hedgeFeed{"https://api.binance.com/api/v3", "https://fapi.binance.com/fapi/v1", &http.Client{Timeout: 20 * time.Second}}
}
func (h hedgeFeed) page(ctx context.Context, base, path, symbol string, from, to int64, dst any) error {
	p := url.Values{"symbol": {symbol}, "limit": {"1000"}, "startTime": {strconv.FormatInt(from, 10)}, "endTime": {strconv.FormatInt(to, 10)}}
	if path == "klines" {
		p.Set("interval", "4h")
	}
	raw, err := publicGET(ctx, h.client, "Binance "+symbol, base+"/"+path+"?"+p.Encode(), 2<<20, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}
func (h hedgeFeed) prices(ctx context.Context, l hedgeLeg, frames []hedgeFrame) error {
	base := h.spot
	if l.Kind == "perp" {
		base = h.perp
	}
	for off := 0; off < len(frames); {
		start := frames[off].At.Add(-hedgeInterval).UnixMilli()
		stop := frames[min(off+999, len(frames)-1)].At.UnixMilli() - 1
		var rows [][]json.RawMessage
		if err := h.page(ctx, base, "klines", l.Symbol, start, stop, &rows); err != nil {
			return err
		}
		if len(rows) == 0 {
			return fmt.Errorf("%s missing 4h prices at %v", l.key(), frames[off].At)
		}
		for _, row := range rows {
			var at, end int64
			var px, v string
			if len(row) < 7 || off >= len(frames) || json.Unmarshal(row[0], &at) != nil || json.Unmarshal(row[6], &end) != nil || json.Unmarshal(row[4], &px) != nil || json.Unmarshal(row[5], &v) != nil || at != frames[off].At.Add(-hedgeInterval).UnixMilli() || end != frames[off].At.UnixMilli()-1 {
				return fmt.Errorf("invalid or discontinuous 4h candle for %s", l.key())
			}
			p, e := strconv.ParseFloat(px, 64)
			vol, e2 := strconv.ParseFloat(v, 64)
			if e != nil || e2 != nil || p <= 0 || vol <= 0 || !finite(p) || !finite(vol) {
				return fmt.Errorf("invalid price or zero liquidity at %v for %s", frames[off].At, l.key())
			}
			frames[off].Marks[l.key()] = p
			off++
		}
	}
	return nil
}

type publicRate struct {
	Symbol                 string
	FundingTime            int64
	FundingRate, MarkPrice string
}

func (h hedgeFeed) rates(ctx context.Context, l hedgeLeg, frames []hedgeFrame) error {
	// Exchange timestamps can be a few milliseconds past the nominal hour.
	lo := frames[0].At.Add(-hedgeInterval)
	hi := frames[len(frames)-1].At
	from := lo.UnixMilli() + 60000
	to := hi.UnixMilli() + 59999
	previous := lo
	for from <= to {
		var rows []publicRate
		if err := h.page(ctx, h.perp, "fundingRate", l.Symbol, from, to, &rows); err != nil {
			return err
		}
		for _, row := range rows {
			raw := time.UnixMilli(row.FundingTime).UTC()
			at := raw.Truncate(time.Hour)
			if row.Symbol != l.Symbol || row.FundingTime < from || row.FundingTime > to || !at.After(previous) || raw.Sub(at) >= time.Minute || at.Sub(previous) > 8*time.Hour {
				return fmt.Errorf("invalid or missing %s funding after %v", l.Symbol, previous)
			}
			idx := int((at.Sub(lo) - 1) / hedgeInterval)
			rate, err := strconv.ParseFloat(row.FundingRate, 64)
			if err != nil || !finite(rate) || math.Abs(rate) > 1 {
				return errors.New("invalid funding rate")
			}
			mark := frames[idx].Marks[l.key()]
			proxy := row.MarkPrice == ""
			if !proxy {
				mark, err = strconv.ParseFloat(row.MarkPrice, 64)
				if err != nil || !finite(mark) || mark <= 0 {
					return errors.New("invalid funding mark")
				}
			} else if !at.Equal(frames[idx].At) {
				return errors.New("no contemporaneous proxy for funding mark")
			}
			frames[idx].Funding[l.key()] = append(frames[idx].Funding[l.key()], hedgeRate{at, rate, mark, proxy})
			previous = at
			from = row.FundingTime + 1
		}
		if len(rows) < 1000 {
			break
		}
	}
	if hi.Sub(previous) >= 8*time.Hour {
		return fmt.Errorf("incomplete funding through %v for %s", hi, l.Symbol)
	}
	return nil
}
func (h hedgeFeed) load(ctx context.Context, s hedgeSpec, start, end time.Time) ([]hedgeFrame, error) {
	if end.Before(start) || start.Unix()%14400 != 0 || end.Unix()%14400 != 0 || end.Sub(start) > time.Hour*24*2400 {
		return nil, errors.New("invalid hedge feed range")
	}
	frames := make([]hedgeFrame, 0, 1+int(end.Sub(start)/hedgeInterval))
	for t := start; !t.After(end); t = t.Add(hedgeInterval) {
		frames = append(frames, hedgeFrame{At: t, Marks: map[string]float64{}, Funding: map[string][]hedgeRate{}})
	}
	if s.Cross != nil {
		return frames, h.ranked(ctx, s, frames)
	}
	for _, g := range s.Groups {
		for _, l := range g.Legs {
			if err := h.prices(ctx, l, frames); err != nil {
				return nil, err
			}
			if l.Kind == "perp" {
				if err := h.rates(ctx, l, frames); err != nil {
					return nil, err
				}
			}
		}
	}
	return frames, nil
}
func hedgeScores(s hedgeSpec, frames []hedgeFrame) map[string]float64 {
	scores := map[string]float64{}
	for _, g := range s.Groups {
		var gross, earned float64
		for _, l := range g.Legs {
			if l.Kind != "perp" {
				continue
			}
			gross += math.Abs(l.Ratio)
			for _, f := range frames {
				for _, r := range f.Funding[l.key()] {
					earned -= r.Rate * l.Ratio
				}
			}
		}
		scores[g.Name] = 10000 * earned / gross
	}
	return scores
}

// A small public capture for inspecting the real signed rates and mark proxies
// without opening an account. Match the same UTC boundaries as the book.
func hedgeMarketWindow(ctx context.Context, args map[string]any) (any, error) {
	var s hedgeSpec
	if e := decodeContract(args["spec"], &s); e != nil {
		return nil, e
	}
	if e := s.validate(); e != nil {
		return nil, e
	}
	start, e := time.Parse(time.DateOnly, strArg(args, "start"))
	end, e2 := time.Parse(time.DateOnly, strArg(args, "end"))
	if e != nil || e2 != nil || !end.After(start) || end.Sub(start) > 7*24*time.Hour || end.After(time.Now().Add(-5*time.Minute)) || len(s.Groups) > 4 {
		return nil, errors.New("supply up to four groups and 1–7 completed UTC days")
	}
	frames, err := publicHedgeFeed().load(ctx, s, start.Add(hedgeInterval), end)
	if err != nil {
		return nil, err
	}
	return map[string]any{"source": "Binance spot and USD-M", "frames": frames, "sha256": hedgeDigest(frames)}, nil
}
