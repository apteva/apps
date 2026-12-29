package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const iwvURL = "https://www.ishares.com/us/products/239714/ishares-russell-3000-etf/latest-holdings.csv"

var iwvTicker = regexp.MustCompile("^[A-Z]{1,6}([. -][A-Z]{1,2})?$")

func iwvMembers(r io.Reader, end time.Time) ([]string, string, error) {
	c := csv.NewReader(r)
	c.FieldsPerRecord = -1
	var asOf time.Time
	var list []string
	header := false
	seen := map[string]bool{}
	for {
		row, err := c.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}
		if !header {
			if len(row) >= 2 && row[0] == "Fund Holdings as of" {
				asOf, _ = time.Parse("Jan 2, 2006", row[1])
			}
			header = len(row) > 3 && row[0] == "Ticker" && row[3] == "Asset Class"
			continue
		}
		if len(row) < 4 || row[3] != "Equity" || !iwvTicker.MatchString(row[0]) {
			continue
		}
		sym := strings.NewReplacer(".", "-", " ", "-").Replace(row[0])
		if !seen[sym] {
			seen[sym] = true
			list = append(list, sym)
		}
	}
	if len(list) < 2200 || len(list) > 3500 || asOf.After(end) || end.Sub(asOf) > 8*24*time.Hour {
		return nil, "", errors.New("stale or incomplete IWV holdings")
	}
	sort.Strings(list)
	return list, asOf.Format(time.DateOnly), nil
}

type weeklyRank struct {
	Members, Priced, Eligible int
	Holdings                  string
	Leaders                   []string
	Scores                    []float64
}

// A breakout can occur on any of five completed sessions. Each high must
// have all 126 preceding closes. Use unadjusted dollars for liquidity.
func breakoutScore(c blendChart, days []int64) (float64, bool, error) {
	n := len(c.Timestamp)
	if n == 0 || len(days) != 131 || c.Timestamp[n-1]/86400 != days[130]/86400 || len(c.Indicators.Quote) != 1 || len(c.Indicators.Adjclose) != 1 {
		return 0, false, errors.New("missing daily prices")
	}
	p, q := c.Indicators.Adjclose[0].Adjclose, c.Indicators.Quote[0]
	if len(p) != n || len(q.Close) != n || len(q.Volume) != n || p[n-1] <= 0 {
		return 0, false, errors.New("incomplete daily prices")
	}
	if n < 127 {
		return 0, false, nil
	}
	var turnover [20]float64
	first := n
	for i := n - 1; i >= max(n-131, 0); i-- {
		if p[i] <= 0 || c.Timestamp[i]/86400 != days[131-n+i]/86400 {
			break
		}
		if i >= n-126 && (p[i-1] <= 0 || math.Abs(p[i]/p[i-1]-1) >= .8) {
			return 0, false, nil
		}
		if i >= n-20 {
			turnover[i-n+20] = q.Close[i] * q.Volume[i]
		}
		first = i
	}
	if n-first < 127 {
		return 0, false, nil
	}
	sort.Float64s(turnover[:])
	if turnover[9]+turnover[10] < 40e6 {
		return 0, false, nil
	}
	for i := n - 1; i >= first+126; i-- {
		high := true
		for _, prior := range p[i-126 : i] {
			if prior >= p[i] {
				high = false
				break
			}
		}
		if high {
			return p[n-1]/p[n-21] - 1, true, nil
		}
	}
	return 0, false, nil
}

func weeklyScan(end time.Time) (out weeklyRank, issue error) {
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	defer cancel()
	var list []string
	err := blendRead(ctx, iwvURL, func(r io.Reader) error { var e error; list, out.Holdings, e = iwvMembers(r, end); return e })
	if err != nil {
		return out, err
	}
	ref, err := blendSeries(ctx, "SPY", end)
	if err != nil {
		return out, err
	}
	n := len(ref.Timestamp)
	if n < 131 || ref.Timestamp[n-1]/86400 != end.Unix()/86400 {
		return out, errors.New("benchmark date mismatch")
	}
	days := ref.Timestamp[n-131:]
	type row struct {
		s     string
		score float64
		ok    bool
		err   error
	}
	out.Members = len(list)
	rows := make(chan row, len(list))
	jobs := make(chan string, len(list))
	for _, s := range list {
		jobs <- s
	}
	close(jobs)
	for range 8 {
		go func() {
			for s := range jobs {
				v := row{s: s}
				for attempt := 0; attempt < 2; attempt++ {
					if ctx.Err() != nil {
						return
					}
					time.Sleep(time.Duration(220+attempt*1400) * time.Millisecond)
					var c blendChart
					c, v.err = blendSeries(ctx, s, end)
					if v.err == nil {
						v.score, v.ok, v.err = breakoutScore(c, days)
					}
					if v.err == nil || strings.Contains(v.err.Error(), "HTTP 4") {
						break
					}
				}
				rows <- v
			}
		}()
	}
	var hits []row
	for range list {
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case v := <-rows:
			if v.err != nil {
				if strings.Contains(v.err.Error(), "HTTP 429") || strings.Contains(v.err.Error(), "HTTP 403") {
					return out, v.err
				}
				continue
			}
			out.Priced++
			if v.ok {
				hits = append(hits, v)
			}
		}
	}
	if out.Priced*100 < out.Members*98 {
		return out, fmt.Errorf("insufficient breakout coverage %d/%d", out.Priced, out.Members)
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score == hits[j].score {
			return hits[i].s < hits[j].s
		}
		return hits[i].score > hits[j].score
	})
	out.Eligible = len(hits)
	for _, v := range hits[:min(5, len(hits))] {
		out.Leaders = append(out.Leaders, v.s)
		out.Scores = append(out.Scores, v.score)
	}
	return out, nil
}

// Deduplicate bulk reads across previews and worker ticks. Never block the
// worker on hundreds of requests or use yesterday's result after a failure.
var weeklyCache struct {
	sync.Mutex
	end, until time.Time
	busy       bool
	rank       weeklyRank
	err        error
}

func weeklyLookup(end time.Time) (weeklyRank, error) {
	c := &weeklyCache
	c.Lock()
	defer c.Unlock()
	if !c.busy && c.end.Equal(end) && time.Now().Before(c.until) {
		return c.rank, c.err
	}
	if !c.busy {
		c.busy = true
		go func() {
			r, err := weeklyScan(end)
			c.Lock()
			defer c.Unlock()
			c.rank, c.err, c.end, c.busy = r, err, end, false
			c.until = time.Now().Add(24 * time.Hour)
			if err != nil {
				c.until = time.Now().Add(10 * time.Minute)
			}
		}()
	}
	return weeklyRank{}, errors.New("weekly breakout ranking in progress")
}
