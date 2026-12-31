package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
)

// Rank only the unlevered funds, in the same tie order as the research panel.
var etfPairs = [][2]string{{"SPY", "SPXL"}, {"QQQ", "TQQQ"}, {"SMH", "SOXL"}, {"XLK", "TECL"}, {"IWM", "TNA"}, {"XLF", "FAS"}, {"XLV", "CURE"}, {"XLE", "ERX"}, {"EEM", "EDC"}, {"IYR", "DRN"}, {"TLT", "TMF"}, {"GLD", "UGL"}, {"SLV", "AGQ"}}

type etfRank struct {
	Leader, Target    string
	Members, Eligible int
	Score             float64
	Geared            bool
}

func etfMean(p []float64) float64 {
	var sum float64
	for _, v := range p {
		sum += v
	}
	return sum / float64(len(p))
}
func etfVariance(p []float64) float64 {
	// Sample variance of close-to-close simple returns.
	var mean, sum float64
	for i := 1; i < len(p); i++ {
		v := p[i]/p[i-1] - 1
		d := v - mean
		mean += d / float64(i)
		sum += d * (v - mean)
	}
	return sum / float64(len(p)-2)
}
func etfScore(panel map[string][]float64) (etfRank, error) {
	var r etfRank
	var market bool
	for _, pair := range etfPairs {
		p := panel[pair[0]]
		if len(p) != 200 {
			return etfRank{}, errors.New("incomplete ETF panel")
		}
		for i, v := range p {
			if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) || i > 0 && math.Abs(v/p[i-1]-1) >= .8 {
				return etfRank{}, errors.New("invalid ETF close")
			}
		}
		r.Members++
		slow := etfMean(p)
		if pair[0] == "SPY" {
			market = p[199] > slow
		}
		score := p[199]/p[136] - 1
		if score <= 0 || p[199] <= slow {
			continue
		}
		r.Eligible++
		if score <= r.Score {
			continue
		}
		fast := etfMean(p[150:])
		r.Leader, r.Score, r.Target = pair[0], score, pair[0]
		r.Geared = market && p[199] > fast && fast > slow && etfVariance(p[178:]) < etfVariance(p[73:])
		if r.Geared {
			r.Target = pair[1]
		}
	}
	return r, nil
}
func etfScan(end time.Time) (etfRank, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	panel := map[string][]float64{}
	var days []int64
	for _, pair := range etfPairs {
		name := pair[0]
		c, err := blendSeries(ctx, name, end)
		if err != nil {
			return etfRank{}, fmt.Errorf("ETF history unavailable for %s", name)
		}
		n := len(c.Timestamp)
		if n < 200 || len(c.Indicators.Adjclose) != 1 || len(c.Indicators.Adjclose[0].Adjclose) != n || c.Timestamp[n-1]/86400 != end.Unix()/86400 {
			return etfRank{}, fmt.Errorf("incomplete ETF history for %s", name)
		}
		ts := c.Timestamp[n-200:]
		if days == nil {
			days = ts
		}
		for i, v := range ts {
			if v/86400 != days[i]/86400 || i > 0 && v/86400 <= ts[i-1]/86400 {
				return etfRank{}, errors.New("misaligned ETF history")
			}
		}
		panel[name] = c.Indicators.Adjclose[0].Adjclose[n-200:]
	}
	return etfScore(panel)
}

var etfCache struct {
	sync.Mutex
	busy       bool
	end, until time.Time
	rank       etfRank
	err        error
}

func etfLookup(end time.Time) (etfRank, error) {
	c := &etfCache
	c.Lock()
	defer c.Unlock()
	if c.end.Equal(end) && time.Now().Before(c.until) {
		return c.rank, c.err
	}
	if !c.busy {
		c.busy = true
		go func() {
			r, err := etfScan(end)
			c.Lock()
			defer c.Unlock()
			c.rank, c.err, c.end, c.busy = r, err, end, false
			c.until = time.Now().Add(20 * time.Hour)
			if err != nil {
				c.until = time.Now().Add(time.Minute)
			}
		}()
	}
	return etfRank{}, errors.New("ETF ranking in progress")
}

func etfPaperCosts(p *VenueExecutionProfile, symbol string) {
	p.MakerFeeBps, p.TakerFeeBps, p.SlippageBps = 5, 5, 5
	for _, pair := range etfPairs {
		if pair[1] == symbol {
			p.SlippageBps = 15
			break
		}
	}
}
