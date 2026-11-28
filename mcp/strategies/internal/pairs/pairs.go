// Package pairs implements the distance-method pairs selection of Gatev,
// Goetzmann & Rouwenhorst (2006) and compiles the selected portfolios into a
// trading-rules/1 program, so the backtest and any later run use the one rule
// engine.
//
// For each monthly portfolio: over the formation window, every symbol with a
// close on every trading day is normalized to a cumulative return index; the
// pairs with the smallest sum of squared deviations between their indices are
// selected. During the following trading window each pair's spread (both
// prices renormalized at the formation close) opens when it exceeds EntrySD
// formation standard deviations — short the rich leg, long the cheap one —
// and closes when the prices cross or the window ends. Portfolios start every
// month and overlap, as in the paper.
package pairs

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
)

// Close is one daily close; Date is YYYYMMDD in the exchange timezone.
type Close struct {
	Date  int
	Close float64
}

type Config struct {
	Start           time.Time // first trading month (its first trading day starts portfolio 0)
	End             time.Time // last day of data used for trading
	FormationMonths int       // default 12
	TradingMonths   int       // default 6
	Pairs           int       // default 20
	EntrySD         float64   // default 2
	Gross           float64   // book gross exposure if every pair in every live portfolio were open; default 1.5
	MinTradePct     float64   // turnover band, percent of equity; default 0.1
	Timezone        string    // default America/New_York
}

type Pair struct {
	A     string  `json:"a"`
	B     string  `json:"b"`
	SSD   float64 `json:"ssd"`
	Sigma float64 `json:"sigma"`
	BaseA float64 `json:"base_a"`
	BaseB float64 `json:"base_b"`
}

type Portfolio struct {
	FormationStart int    `json:"formation_start"`
	FormationEnd   int    `json:"formation_end"`
	TradeStart     int    `json:"trade_start"`
	TradeEnd       int    `json:"trade_end"` // exclusive
	Eligible       int    `json:"eligible_symbols"`
	Pairs          []Pair `json:"pairs"`
}

func (c *Config) defaults() error {
	if c.FormationMonths == 0 {
		c.FormationMonths = 12
	}
	if c.TradingMonths == 0 {
		c.TradingMonths = 6
	}
	if c.Pairs == 0 {
		c.Pairs = 20
	}
	if c.EntrySD == 0 {
		c.EntrySD = 2
	}
	if c.Gross == 0 {
		c.Gross = 1.5
	}
	if c.MinTradePct == 0 {
		c.MinTradePct = 0.1
	}
	if c.Timezone == "" {
		c.Timezone = "America/New_York"
	}
	switch {
	case c.FormationMonths < 1 || c.FormationMonths > 60, c.TradingMonths < 1 || c.TradingMonths > 24:
		return errors.New("formation_months must be 1-60 and trading_months 1-24")
	case c.Pairs < 1 || c.Pairs > 100:
		return errors.New("pairs must be 1-100")
	case c.EntrySD <= 0 || c.Gross <= 0 || c.Gross > 2 || c.MinTradePct < 0:
		return errors.New("entry_sd must be positive, gross in (0, 2], min_trade_pct >= 0")
	case !c.End.After(c.Start):
		return errors.New("end must be after start")
	}
	return nil
}

func ymd(t time.Time) int { return t.Year()*10000 + int(t.Month())*100 + t.Day() }

// FormationStart is the first day of data Select needs.
func FormationStart(c Config) time.Time {
	m := time.Date(c.Start.Year(), c.Start.Month(), 1, 0, 0, 0, 0, time.UTC)
	return m.AddDate(0, -max(c.FormationMonths, 1), 0)
}

// Select forms one portfolio per month from Start to End.
func Select(c Config, closes map[string][]Close) ([]Portfolio, error) {
	if err := c.defaults(); err != nil {
		return nil, err
	}
	byDate := map[string]map[int]float64{}
	days := map[int]bool{}
	for symbol, series := range closes {
		m := map[int]float64{}
		for _, x := range series {
			if x.Close > 0 && !math.IsInf(x.Close, 0) {
				m[x.Date] = x.Close
				days[x.Date] = true
			}
		}
		byDate[symbol] = m
	}
	calendar := make([]int, 0, len(days))
	for d := range days {
		calendar = append(calendar, d)
	}
	sort.Ints(calendar)
	symbols := make([]string, 0, len(byDate))
	for s := range byDate {
		symbols = append(symbols, s)
	}
	sort.Strings(symbols)
	if len(symbols) < 2 {
		return nil, errors.New("need at least two symbols")
	}
	end := ymd(c.End)
	month := time.Date(c.Start.Year(), c.Start.Month(), 1, 0, 0, 0, 0, time.UTC)
	var out []Portfolio
	for ; ymd(month) <= end; month = month.AddDate(0, 1, 0) {
		formStart, tradeStart := ymd(month.AddDate(0, -c.FormationMonths, 0)), ymd(month)
		tradeEnd := ymd(month.AddDate(0, c.TradingMonths, 0))
		var window []int
		first := -1
		for i, d := range calendar {
			if d >= formStart && d < tradeStart {
				window = append(window, d)
			}
			if first < 0 && d >= tradeStart && d <= end {
				first = i
			}
		}
		if first < 0 || len(window) < 20 {
			continue
		}
		p := Portfolio{FormationStart: window[0], FormationEnd: window[len(window)-1], TradeStart: calendar[first], TradeEnd: tradeEnd}
		var eligible []string
		index := map[string][]float64{}
		for _, s := range symbols {
			series := make([]float64, len(window))
			ok := true
			for i, d := range window {
				v, has := byDate[s][d]
				if !has {
					ok = false
					break
				}
				series[i] = v
			}
			if !ok {
				continue
			}
			for i := len(series) - 1; i >= 0; i-- {
				series[i] /= series[0]
			}
			eligible = append(eligible, s)
			index[s] = series
		}
		p.Eligible = len(eligible)
		var all []Pair
		for i := 0; i < len(eligible); i++ {
			for j := i + 1; j < len(eligible); j++ {
				a, b := index[eligible[i]], index[eligible[j]]
				ssd, sum, sq := 0.0, 0.0, 0.0
				for t := range a {
					d := a[t] - b[t]
					ssd += d * d
					sum += d
					sq += d * d
				}
				n := float64(len(a))
				mean := sum / n
				sigma := math.Sqrt(math.Max(sq/n-mean*mean, 0))
				if sigma == 0 {
					continue
				}
				all = append(all, Pair{A: eligible[i], B: eligible[j], SSD: ssd, Sigma: sigma})
			}
		}
		sort.SliceStable(all, func(i, j int) bool {
			if all[i].SSD != all[j].SSD {
				return all[i].SSD < all[j].SSD
			}
			return all[i].A+"/"+all[i].B < all[j].A+"/"+all[j].B
		})
		if len(all) > c.Pairs {
			all = all[:c.Pairs]
		}
		last := window[len(window)-1]
		for k := range all {
			all[k].BaseA, all[k].BaseB = byDate[all[k].A][last], byDate[all[k].B][last]
		}
		p.Pairs = all
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, errors.New("no portfolio has a full formation window and a trading day in range")
	}
	return out, nil
}

func num(v float64) rules.Expr { return rules.Number(v) }
func op(o string, args ...rules.Expr) rules.Expr {
	return rules.Operation(o, args...)
}
func ref(name string) rules.Expr { return rules.Expr{Name: name} }

func sum(terms []rules.Expr) rules.Expr {
	switch len(terms) {
	case 0:
		return num(0)
	case 1:
		return terms[0]
	}
	mid := len(terms) / 2
	return op("+", sum(terms[:mid]), sum(terms[mid:]))
}

// Program compiles the portfolios into one program. Each pair slot keeps a
// direction variable (+1 long A / short B, -1 the reverse, 0 flat); the book
// rule targets Gross/(2*TradingMonths*Pairs) of equity per open leg.
func Program(c Config, portfolios []Portfolio) (*rules.Program, error) {
	if err := c.defaults(); err != nil {
		return nil, err
	}
	leg := c.Gross / float64(2*c.TradingMonths*c.Pairs)
	initial := map[string]float64{}
	longTerms, shortTerms := map[string][]rules.Expr{}, map[string][]rules.Expr{}
	var sets []rules.Action
	for k, p := range portfolios {
		inWindow := op("and", op(">=", rules.Expr{Metric: "date"}, num(float64(p.TradeStart))), op("<", rules.Expr{Metric: "date"}, num(float64(p.TradeEnd))))
		for n, pair := range p.Pairs {
			name := fmt.Sprintf("d%d_%d", k, n)
			initial[name] = 0
			d := ref(name)
			spread := op("-", op("/", rules.Expr{Metric: "close", Symbol: pair.A}, num(pair.BaseA)), op("/", rules.Expr{Metric: "close", Symbol: pair.B}, num(pair.BaseB)))
			band := c.EntrySD * pair.Sigma
			open := op("if", op(">", spread, num(band)), num(-1), op("if", op("<", spread, num(-band)), num(1), num(0)))
			hold := op("if", op(">=", op("*", d, spread), num(0)), num(0), d)
			next := op("if", inWindow, op("if", op("==", d, num(0)), open, hold), num(0))
			sets = append(sets, rules.Action{Kind: "set", Name: name, Value: &next})
			longTerms[pair.A] = append(longTerms[pair.A], d)
			shortTerms[pair.B] = append(shortTerms[pair.B], d)
		}
	}
	if len(sets) == 0 {
		return nil, errors.New("no pairs selected")
	}
	// 128 rules of 32 actions, one rule kept for the book.
	if len(sets) > 32*127 {
		return nil, fmt.Errorf("%d pair slots exceed the program limit of %d", len(sets), 32*127)
	}
	var program rules.Program
	program.Version = rules.Version
	program.Timeframe = "1d"
	program.Timezone = c.Timezone
	program.Initial = initial
	seen := map[string]bool{}
	for s := range longTerms {
		seen[s] = true
	}
	for s := range shortTerms {
		seen[s] = true
	}
	for s := range seen {
		program.Symbols = append(program.Symbols, s)
	}
	sort.Strings(program.Symbols)
	if len(program.Symbols) > rules.MaxSymbols {
		return nil, fmt.Errorf("selected pairs use %d symbols; the limit is %d", len(program.Symbols), rules.MaxSymbols)
	}
	for i := 0; i < len(sets); i += 32 {
		program.Rules = append(program.Rules, rules.Rule{ID: fmt.Sprintf("pairs_%d", i/32), On: "bar.close", Actions: sets[i:min(i+32, len(sets))]})
	}
	weights := map[string]rules.Expr{}
	for _, s := range program.Symbols {
		weights[s] = op("*", num(leg), op("-", sum(longTerms[s]), sum(shortTerms[s])))
	}
	program.Rules = append(program.Rules, rules.Rule{ID: "book", On: "bar.close", Actions: []rules.Action{{Kind: "target", Weights: weights, Construct: &rules.Construct{Normalize: "none", MaxGross: c.Gross, MinTradePct: c.MinTradePct}}}})
	return &program, nil
}
