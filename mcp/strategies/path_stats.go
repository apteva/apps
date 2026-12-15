package main

import (
	"errors"
	"math"
	"math/rand"
	"sort"
)

type pathConfig struct {
	Method      string             `json:"method"`
	Seed        int64              `json:"seed"`
	Paths       int                `json:"paths"`
	Horizon     int                `json:"horizon"`
	Block       int                `json:"block"`
	Scale       float64            `json:"scale"`
	Floor       float64            `json:"floor_pct"`
	Breach      float64            `json:"drawdown_pct"`
	Baseline    int64              `json:"baseline_id,omitempty"`
	Weights     map[string]float64 `json:"weights,omitempty"`
	Independent bool               `json:"independent,omitempty"`
}

func (c *pathConfig) defaults(n int) error {
	if n < 2 {
		return errors.New("need at least two observations")
	}
	if c.Seed == 0 {
		c.Seed = 42
	}
	if c.Paths == 0 {
		c.Paths = 10000
		if c.Method == "replay" {
			c.Paths = 20
		}
	}
	if c.Horizon == 0 {
		c.Horizon = min(n, 252)
		if c.Method == "shuffle" || c.Method == "replay" {
			c.Horizon = n
		}
	}
	if c.Scale == 0 {
		c.Scale = 1
	}
	if c.Floor == 0 {
		c.Floor = 50
	}
	if c.Breach == 0 {
		c.Breach = 10
	}
	if c.Block == 0 {
		c.Block = 1
		if c.Method == "block" {
			c.Block = min(5, n, c.Horizon)
		}
	}
	if c.Paths < 2 || c.Paths > 20000 || c.Horizon < 1 || c.Horizon > 1000 || c.Paths*c.Horizon > 10000000 || c.Block < 1 || c.Block > min(n, c.Horizon) || c.Scale <= 0 || c.Scale > 5 || c.Floor <= 0 || c.Floor >= 100 || c.Breach <= 0 || c.Breach > 100 || c.Seed < 1 || c.Seed > 9007199254740991 {
		return errors.New("invalid parameters: 2–20000 paths, 1–1000 steps, up to 10M observations, scale (0,5], floor (0,100), drawdown (0,100], positive safe integer seed")
	}
	if c.Method != "portfolio" && (c.Independent || len(c.Weights) > 0) {
		return errors.New("weights and independence require portfolio mode")
	}
	if c.Method != "block" && c.Baseline != 0 {
		return errors.New("use block mode for matched session comparison")
	}
	if (c.Method == "shuffle" || c.Method == "replay") && c.Horizon != n {
		return errors.New("shuffle and strategy replay require the source horizon")
	}
	if c.Method == "replay" && (c.Paths > 100 || c.Scale != 1) {
		return errors.New("strategy replay uses original sizing and at most 100 paths")
	}
	if (c.Method == "shuffle" || c.Method == "trades") && c.Block != 1 {
		return errors.New("trade methods require block 1")
	}
	return nil
}
func pathIndices(c pathConfig, n int, r *rand.Rand) []int {
	if c.Method == "shuffle" {
		return r.Perm(n)
	}
	x := make([]int, c.Horizon)
	for i := range x {
		if i%c.Block == 0 {
			x[i] = r.Intn(n)
		} else {
			x[i] = (x[i-1] + 1) % n
		}
	}
	return x
}

type pathStats struct {
	end, dd, worstStreak, recovery, ruinAt []float64
	loss, breach, unrecovered              int
	cuts                                   []int
	columns                                [][]float64
}

func (s *pathStats) add(c pathConfig, equity []float64) error {
	if len(equity) != c.Horizon+1 || equity[0] != 100 {
		return errors.New("invalid normalized path")
	}
	if s.cuts == nil {
		for i := 0; i <= min(c.Horizon, 80); i++ {
			s.cuts = append(s.cuts, i*c.Horizon/min(c.Horizon, 80))
			s.columns = append(s.columns, []float64{})
		}
	}
	peak, dd := 100., 0.
	streak, maxStreak, under, longest, col := 0, 0, 0, 0, 0
	ruined := false
	for i, v := range equity {
		if !finite(v) || math.Abs(v) > 1e18 {
			return errors.New("extreme simulated value, shorten horizon or reduce exposure")
		}
		if col < len(s.cuts) && i == s.cuts[col] {
			s.columns[col] = append(s.columns[col], v-100)
			col++
		}
		if v >= peak {
			peak = v
			under = 0
		} else {
			under++
			longest = max(longest, under)
		}
		dd = math.Max(dd, 100*(1-v/peak))
		if !ruined && v <= c.Floor {
			ruined = true
			s.ruinAt = append(s.ruinAt, float64(i))
		}
		if i > 0 && v < equity[i-1] {
			streak++
			maxStreak = max(streak, streak)
		} else {
			streak = 0
		}
	}
	if under > 0 {
		s.unrecovered++
	}
	if dd+1e-10 >= c.Breach {
		s.breach++
	}
	end := equity[c.Horizon] - 100
	if end < -1e-10 {
		s.loss++
	}
	s.end = append(s.end, end)
	s.dd = append(s.dd, dd)
	s.worstStreak = append(s.worstStreak, float64(maxStreak))
	s.recovery = append(s.recovery, float64(longest))
	return nil
}
func pathQ(sorted []float64, p float64) float64 {
	k := p * float64(len(sorted)-1)
	i := int(k)
	return sorted[i] + (sorted[min(i+1, len(sorted)-1)]-sorted[i])*(k-float64(i))
}
func pathDist(x []float64) map[string]any {
	if len(x) == 0 {
		return nil
	}
	sort.Float64s(x)
	counts := make([]int, 24)
	lo, hi := x[0], x[len(x)-1]
	if hi-lo < 1e-9 {
		lo -= 0.5
		hi += 0.5
	}
	for _, v := range x {
		counts[min(23, int((v-lo)/(hi-lo)*24))]++
	}
	return map[string]any{"p05": pathQ(x, .05), "p50": pathQ(x, .5), "p95": pathQ(x, .95), "min": x[0], "max": x[len(x)-1], "low": lo, "high": hi, "counts": counts}
}
func (s *pathStats) report() map[string]any {
	fan := [][4]float64{}
	for j, col := range s.columns {
		sort.Float64s(col)
		fan = append(fan, [4]float64{float64(s.cuts[j]), pathQ(col, .05), pathQ(col, .5), pathQ(col, .95)})
	}
	n := float64(len(s.end))
	dist := pathDist(s.end)
	tail := n * .05
	es := 0.
	for j := 0; float64(j) < tail; j++ {
		es -= s.end[j] * math.Min(1, tail-float64(j)) / tail
	}
	return map[string]any{"gain_50": float64(len(s.end)-sort.SearchFloat64s(s.end, 50)) / n, "fan": fan, "return_pct": dist, "max_drawdown_pct": pathDist(s.dd), "longest_loss_streak": pathDist(s.worstStreak), "longest_underwater": pathDist(s.recovery), "ending_underwater": float64(s.unrecovered) / n, "loss": float64(s.loss) / n, "ruin": float64(len(s.ruinAt)) / n, "first_ruin_step": pathDist(s.ruinAt), "breach": float64(s.breach) / n, "var95_pct": -pathQ(s.end, .05), "es95_pct": es}
}
func compoundPath(indices []int, x []float64, scale float64, additive bool) []float64 {
	y := make([]float64, len(indices)+1)
	y[0] = 100
	for j, k := range indices {
		v := y[j]
		if v <= 0 {
			break
		}
		base := v
		if additive {
			base = 100
		}
		y[j+1] = math.Max(0, v+base*scale*x[k])
	}
	return y
}
