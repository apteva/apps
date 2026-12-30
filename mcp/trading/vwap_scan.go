package main

// Delayed, simulation-only session replay. The clock comes from the exchange
// calendar, never from a caller. No live execution or latest-price fallback.
import (
	"context"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Nasdaq Trader common shares joined to the SEC issuer directory, 2026-12-30.
// Last publicly observed SEC frames are a fallback if a filing API is offline.
//
//go:embed vwap_directory.csv
var vwapDirectory string

type vwIssuer struct {
	cik           int
	date          string
	value, shares float64
}

func vwRoster() (map[string]vwIssuer, []string, error) {
	rows, err := csv.NewReader(strings.NewReader(vwapDirectory)).ReadAll()
	if err != nil || len(rows) < 5000 {
		return nil, nil, errors.New("invalid stock roster")
	}
	names := map[string]vwIssuer{}
	var symbols []string
	for _, r := range rows[1:] {
		id, err := strconv.Atoi(r[1])
		if err != nil || id <= 0 || len(r[0]) == 0 {
			return nil, nil, errors.New("invalid issuer")
		}
		value, _ := strconv.ParseFloat(r[3], 64)
		shares, _ := strconv.ParseFloat(r[4], 64)
		names[r[0]] = vwIssuer{id, r[2], value, shares}
		symbols = append(symbols, r[0])
	}
	return names, symbols, nil
}

type vwBar struct{ o, h, l, c, v float64 }
type vwSeries map[int]vwBar
type vwSource struct {
	staged   bool
	ctx      context.Context
	api      sdk.PlatformClient
	conn     int64
	progress func(string)
}

func (s *vwSource) query(tool string, args map[string]any, v any) error {
	if tool != "stock_bars" && tool != "stock_quotes" {
		return errors.New("unsupported VWAP request")
	}
	for n := 0; n < 3; n++ {
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-time.After(950 * time.Millisecond):
		}
		res, err := s.api.ExecuteIntegrationTool(s.conn, tool, args)
		if err == nil && res != nil && res.Success {
			return json.Unmarshal(res.Data, v)
		}
		code := 0
		if res != nil {
			code = res.Status
		}
		if n == 2 || (code > 0 && code < 500 && code != 429) {
			return fmt.Errorf("delayed SIP %s unavailable (%d)", tool, code)
		}
		pause := 4 * time.Second
		if code == 429 {
			pause = 65 * time.Second
		}
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-time.After(pause):
		}
	}
	return errors.New("market data unavailable")
}
func (s *vwSource) bars(names []string, open time.Time, start, end int, frame string) (map[string]vwSeries, error) {
	all := map[string]vwSeries{}
	if len(names) == 0 {
		return all, nil
	}
	args := map[string]any{"symbols": strings.Join(names, ","), "timeframe": frame, "start": open.Add(time.Duration(start) * time.Minute).UTC().Format(time.RFC3339), "end": open.Add(time.Duration(end) * time.Minute).UTC().Format(time.RFC3339), "adjustment": "raw", "asof": open.Format(time.DateOnly), "feed": "sip", "limit": 4000, "sort": "asc"}
	for page := 0; page < 100; page++ {
		var z alpacaBarsEnvelope
		if err := s.query("stock_bars", args, &z); err != nil {
			return nil, err
		}
		for sym, rows := range z.Bars {
			if all[sym] == nil {
				all[sym] = vwSeries{}
			}
			for _, r := range rows {
				t, err := time.Parse(time.RFC3339Nano, r.Time)
				if err != nil {
					return nil, err
				}
				m := int(t.Sub(open) / time.Minute)
				if m < start || m > end || r.Volume <= 0 || r.Low <= 0 || r.Low > min(r.Open, r.Close) || r.High < max(r.Open, r.Close) {
					continue
				}
				if _, ok := all[sym][m]; ok {
					return nil, errors.New("duplicate SIP bar")
				}
				all[sym][m] = vwBar{r.Open, r.High, r.Low, r.Close, r.Volume}
			}
		}
		if z.NextPageToken == "" {
			return all, nil
		}
		if z.NextPageToken == args["page_token"] {
			break
		}
		args["page_token"] = z.NextPageToken
	}
	return nil, errors.New("incomplete SIP pages")
}

type vwFact struct {
	End, Filed, Form string
	Val              float64
}

func (s *vwSource) facts(cik int, tag, unit string) ([]vwFact, error) {
	select {
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	case <-time.After(220 * time.Millisecond):
	}
	url := fmt.Sprintf("https://data.sec.gov/api/xbrl/companyconcept/CIK%010d/dei/%s.json", cik, tag)
	req, err := http.NewRequestWithContext(s.ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Apteva Trading research (https://github.com/apteva/apps)")
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return nil, errors.New("SEC unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return nil, nil
	}
	if res.StatusCode != 200 {
		return nil, errors.New("SEC request declined")
	}
	var data struct{ Units map[string][]vwFact }
	if err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&data); err != nil {
		return nil, err
	}
	return data.Units[unit], nil
}
func (s *vwSource) float(sym string, issuer vwIssuer, day time.Time) (float64, bool, error) {
	rows, err := s.facts(issuer.cik, "EntityPublicFloat", "USD")
	fallback := err != nil
	date := day.Format(time.DateOnly)
	if !fallback {
		var use vwFact
		for _, r := range rows {
			if r.Form != "10-K" && r.Form != "10-K/A" && r.Form != "20-F" && r.Form != "20-F/A" && r.Form != "10-KT" {
				continue
			}
			if r.Filed < date && r.End <= r.Filed && (r.End > use.End || r.End == use.End && r.Filed > use.Filed) {
				use = r
			}
		}
		issuer.value, issuer.date, issuer.shares = use.Val, use.End, 0
	}
	if issuer.value <= 0 || issuer.value > 4e12 || issuer.date >= date || issuer.date < day.AddDate(0, 0, -730).Format(time.DateOnly) {
		return 0, fallback, nil
	}
	measured, err := time.ParseInLocation(time.DateOnly, issuer.date, day.Location())
	if err != nil {
		return 0, fallback, err
	}
	if !fallback {
		nearby, _ := s.facts(issuer.cik, "EntityCommonStockSharesOutstanding", "shares")
		best := 101.
		for _, v := range nearby {
			dt, e := time.ParseInLocation(time.DateOnly, v.End, day.Location())
			delta := math.Round(math.Abs(dt.Sub(measured).Hours() / 24))
			if e == nil && v.Filed < date && v.Val > 0 && delta < best {
				issuer.shares = v.Val
				best = delta
			}
		}
	}
	// Retrieve the unadjusted close on or before the reported measurement day.
	data, err := s.bars([]string{sym}, measured, -4*1440, 1439, "1Day")
	if err != nil {
		return 0, fallback, err
	}
	last := -9999
	px := 0.
	for m, b := range data[sym] {
		if m > last {
			last = m
			px = b.c
		}
	}
	if px <= 0 {
		return 0, fallback, nil
	}
	est := issuer.value / px
	if est > 25e9 || issuer.shares > 0 && (est/issuer.shares > 1.3 || est/issuer.shares < .001) {
		return 0, fallback, nil
	}
	return est, fallback, nil
}

type vwStats struct {
	last                int
	close, turn, volume float64
	count               int
}

func vwSum(b vwSeries, start, end int) vwStats {
	v := vwStats{last: start - 1}
	for m := start; m <= end; m++ {
		if a, ok := b[m]; ok {
			v.count++
			v.last = m
			v.close = a.c
			v.turn += a.c * a.v
			v.volume += a.v
		}
	}
	return v
}
func vwReclaim(b vwSeries) (int, bool) {
	total, vol := 0., 0.
	below := 0
	for m := 0; m < 60; m++ {
		a, ok := b[m]
		if !ok {
			break
		}
		total += (a.h + a.l + a.c) * a.v / 3
		vol += a.v
		vwap := total / vol
		if m >= 5 && below >= 2 && a.c > vwap && a.c*a.v >= 100000 {
			return m, true
		}
		if a.c < vwap {
			below++
		} else {
			below = 0
		}
	}
	return 0, false
}
func vwMedian(a []float64) float64 {
	if len(a) == 0 {
		return 0
	}
	sort.Float64s(a)
	return (a[(len(a)-1)/2] + a[len(a)/2]) / 2
}
func vwHistory(open time.Time) []usEquitySession {
	var rows []usEquitySession
	for j := 1; j <= 45 && len(rows) < 20; j++ {
		s := usEquitySessionAt(open.AddDate(0, 0, -j))
		if s.OpenDay {
			rows = append(rows, s)
		}
	}
	return rows
}

type vwPick struct {
	sym                    string
	minute                 int
	rank, shares           float64
	px, entryClose, volume float64
}

func (s *vwSource) scan(day usEquitySession) (*vwRun, error) {
	issuers, names, err := vwRoster()
	if err != nil {
		return nil, err
	}
	open := day.Open
	hist := vwHistory(open)
	if len(hist) != 20 {
		return nil, errors.New("missing prior sessions")
	}
	result := &vwRun{Staged: s.staged, Date: open.Format(time.DateOnly), Universe: len(names), Status: "ready", Reason: "no qualifying reclaim"}
	pm := map[string]vwStats{}
	var liquid []string
	for i := 0; i < len(names); i += 115 {
		s.progress(fmt.Sprintf("premarket %d/%d", i, len(names)))
		chunk := names[i:min(i+115, len(names))]
		data, err := s.bars(chunk, open, -330, -2, "1Min")
		if err != nil {
			return nil, err
		}
		for _, sym := range chunk {
			v := vwSum(data[sym], -330, -2)
			if v.count > 0 {
				result.Printed++
			}
			if v.count >= 10 && v.close >= 2 && v.turn >= 2e6 && v.last >= -4 {
				pm[sym] = v
				liquid = append(liquid, sym)
			}
		}
	}
	if result.Printed < 500 {
		return nil, errors.New("incomplete premarket coverage")
	}
	result.Liquid = len(liquid)
	var gap []string
	for i := 0; i < len(liquid); i += 100 {
		group := liquid[i:min(i+100, len(liquid))]
		z, err := s.bars(group, hist[0].Close, -5, -1, "1Min")
		if err != nil {
			return nil, err
		}
		for _, sym := range group {
			prior := vwSum(z[sym], -5, -1).close
			if prior >= 2 && pm[sym].close >= prior*1.05 && pm[sym].close <= prior*1.30 {
				gap = append(gap, sym)
			}
		}
	}
	result.Gaps = len(gap)
	var eligible []string
	shares := map[string]float64{}
	for _, sym := range gap {
		s.progress("checking public float")
		n, fallback, err := s.float(sym, issuers[sym], open)
		if err != nil {
			return nil, err
		}
		if fallback {
			result.Cached++
		}
		if n > 0 {
			result.Known++
		}
		if n >= 50e6 {
			eligible = append(eligible, sym)
			shares[sym] = n
		}
	}
	if len(gap) > 3 && result.Known == 0 {
		return nil, errors.New("missing float coverage")
	}
	if len(eligible) == 0 {
		return result, nil
	}
	// Only survivors need full minute history. A missing premarket on an
	// otherwise usable regular session contributes zero to relative volume.
	previous := map[string][]float64{}
	turn := map[string][]float64{}
	valid := map[string]bool{}
	for i, d := range hist {
		s.progress(fmt.Sprintf("history %d/20", i+1))
		stop := int(d.Close.Sub(d.Open)/time.Minute) - 1
		data, err := s.bars(eligible, d.Open, -330, stop, "1Min")
		if err != nil {
			return nil, err
		}
		for _, sym := range eligible {
			regular := vwSum(data[sym], 0, stop)
			if regular.count < 100 || regular.last < stop-4 {
				continue
			}
			if i == 0 {
				valid[sym] = true
			}
			previous[sym] = append(previous[sym], vwSum(data[sym], -330, -2).volume)
			turn[sym] = append(turn[sym], regular.turn)
		}
	}
	s.progress("checking first-hour reclaims")
	current, err := s.bars(eligible, open, 0, 60, "1Min")
	if err != nil {
		return nil, err
	}
	var picks []vwPick
	for _, sym := range eligible {
		if !valid[sym] || len(previous[sym]) < 15 || vwMedian(turn[sym]) < 5e6 {
			continue
		}
		sum := 0.
		for _, v := range previous[sym] {
			sum += v
		}
		rv := pm[sym].volume / max(10000, sum/float64(len(previous[sym])))
		if rv < 4 {
			continue
		}
		result.Qualified++
		bars := current[sym]
		m, ok := vwReclaim(bars)
		if !ok {
			continue
		}
		picks = append(picks, vwPick{sym, m, min(rv, 50) * math.Sqrt(pm[sym].turn/1e6), shares[sym], bars[m].c, bars[m+1].c, min(bars[m].v, bars[m+1].v)})
	}
	if len(picks) == 0 {
		return result, nil
	}
	sort.Slice(picks, func(i, j int) bool {
		a, b := picks[i], picks[j]
		if a.minute != b.minute {
			return a.minute < b.minute
		}
		if a.rank != b.rank {
			return a.rank > b.rank
		}
		return a.sym < b.sym
	})
	return result, s.price(result, picks[0], open)
}
