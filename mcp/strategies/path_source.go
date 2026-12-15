package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"math"
	"math/rand"
	"sort"
	"time"
)

type pathSource struct {
	run     *BacktestRun
	rec     *simulationRecord
	days    []string
	returns []float64
	loc     *time.Location
}

func pathLoad(db *sql.DB, pid string, id int64) (*pathSource, error) {
	run, err := dbGetBacktestRun(db, pid, id)
	if err != nil || run == nil || run.Status != "completed" || run.StrategyID <= 0 {
		return nil, errors.New("select a completed rule backtest in this project")
	}
	var size int
	if err = db.QueryRow("SELECT length(inputs_json) FROM backtest_simulations WHERE run_id=?", id).Scan(&size); err != nil || size > 64<<20 {
		return nil, errors.New("need a captured event tape up to 64 MiB")
	}
	rec, err := loadSimulation(db, id)
	if err != nil {
		return nil, err
	}
	def, _, err := validateStrategyDefinition(rec.Spec.Strategy)
	if err != nil || def.Program == nil || rec.Spec.DecisionMode == "agent" || rec.Spec.DecisionMode == "recorded_orders" || rec.Spec.Config.StartingCash <= 0 {
		return nil, errors.New("only reproducible rule programs supported")
	}
	loc, err := time.LoadLocation(def.Program.Timezone)
	if err != nil {
		return nil, err
	}
	src := &pathSource{run: run, rec: rec, loc: loc}
	rows, err := db.Query("SELECT step,equity FROM backtest_snapshots WHERE run_id=? ORDER BY step", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []float64
	for rows.Next() {
		var step int
		var eq float64
		if err = rows.Scan(&step, &eq); err != nil {
			return nil, err
		}
		if step < 1 || step > len(rec.Inputs) {
			return nil, errors.New("snapshot outside source tape")
		}
		d := src.day(rec.Inputs[step-1].AvailableAt)
		if len(src.days) == 0 || d != src.days[len(src.days)-1] {
			src.days = append(src.days, d)
			values = append(values, eq)
		} else {
			values[len(values)-1] = eq
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	last := rec.Spec.Config.StartingCash
	for _, v := range values {
		if last <= 0 {
			return nil, errors.New("source exhausted equity")
		}
		src.returns = append(src.returns, v/last-1)
		last = v
	}
	return src, nil
}
func (s *pathSource) day(t time.Time) string { return t.In(s.loc).Format("2006-01-02") }
func (s *pathSource) trades(db *sql.DB) ([]float64, error) {
	for _, in := range s.rec.Inputs {
		if in.Type == "contract.funding" {
			return nil, errors.New("choose block sampling to retain financing in net returns")
		}
	}
	rows, err := db.Query("SELECT output_json FROM backtest_simulation_outputs WHERE run_id=? AND json_extract(output_json,'$.type')='fill' ORDER BY sequence", s.run.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var x []float64
	var symbol string
	var net, pos float64
	for rows.Next() {
		var raw string
		var o struct {
			Data struct {
				Symbol, Side    string
				Price, Qty, Fee float64
			}
		}
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &o); err != nil {
			return nil, err
		}
		f := o.Data
		if symbol != "" && symbol != f.Symbol {
			return nil, errors.New("overlapping trades require session block resampling")
		}
		symbol = f.Symbol
		mult := 1.
		if contract, ok := s.rec.Spec.Config.Contracts[symbol]; ok {
			mult = contract.Multiplier * contract.CurrencyRate
		}
		q := f.Qty
		if f.Side == "sell" {
			q = -q
		}
		if pos*(pos+q) < -1e-8 {
			return nil, errors.New("position reversals require session block resampling")
		}
		net -= q*f.Price*mult + f.Fee
		pos += q
		if math.Abs(pos) < 1e-9 {
			x = append(x, net/s.rec.Spec.Config.StartingCash)
			net = 0
			pos = 0
			symbol = ""
		}
	}
	if symbol != "" {
		return nil, errors.New("open trades require session block resampling")
	}
	return x, rows.Err()
}
func alignSessions(s, b *pathSource) ([]float64, []float64) {
	byDate := map[string]float64{}
	for i, d := range b.days {
		byDate[d] = b.returns[i]
	}
	var a, z []float64
	for i, d := range s.days {
		if v, ok := byDate[d]; ok {
			a = append(a, s.returns[i])
			z = append(z, v)
		}
	}
	return a, z
}

// Rows are simultaneous session returns. Sampling whole rows retains cross-asset dependence.
func (s *pathSource) basket(c *pathConfig) ([][]float64, []float64, error) {
	names := append([]string{}, s.rec.Spec.Symbols...)
	sort.Strings(names)
	if len(names) == 0 || len(names) > 500 {
		return nil, nil, errors.New("require 1–500 instruments")
	}
	if len(c.Weights) == 0 {
		c.Weights = map[string]float64{}
		for _, name := range names {
			c.Weights[name] = 1 / float64(len(names))
		}
	}
	for name, w := range c.Weights {
		if !contains(names, name) || w < 0 || w > 1 {
			return nil, nil, errors.New("choose long weights for captured symbols")
		}
	}
	var weights []float64
	sum := 0.
	for _, name := range names {
		w := c.Weights[name]
		weights = append(weights, w)
		sum += w
	}
	if math.Abs(sum-1) > 1e-7 {
		return nil, nil, errors.New("weights must sum to 1")
	}
	last := map[string]float64{}
	closes := map[string]map[string]float64{}
	for _, v := range s.rec.Inputs {
		if v.Type == "market.bar.close" {
			d := s.day(v.AvailableAt)
			if closes[d] == nil {
				closes[d] = map[string]float64{}
			}
			closes[d][v.Symbol] = v.Data["price"]
		}
	}
	var rows [][]float64
	for _, d := range s.days {
		row := make([]float64, len(names))
		for j, name := range names {
			if weights[j] == 0 {
				continue
			}
			v := closes[d][name]
			if v <= 0 {
				return nil, nil, fmt.Errorf("missing synchronized close for %s on %s", name, d)
			}
			if last[name] > 0 {
				row[j] = v/last[name] - 1
			}
			last[name] = v
		}
		if len(last) > 0 && d != s.days[0] {
			rows = append(rows, row)
		}
	}
	return rows, weights, nil
}
func basketReturns(rows [][]float64, w []float64) []float64 {
	x := make([]float64, len(rows))
	for i, row := range rows {
		for j, v := range row {
			x[i] += v * w[j]
		}
	}
	return x
}
func independentPath(c pathConfig, rows [][]float64, w []float64, r *rand.Rand) []float64 {
	x := make([]float64, c.Horizon)
	for j, weight := range w {
		if weight == 0 {
			continue
		}
		for i, k := range pathIndices(c, len(rows), r) {
			x[i] += rows[k][j] * weight
		}
	}
	idx := make([]int, c.Horizon)
	for i := range idx {
		idx[i] = i
	}
	return compoundPath(idx, x, c.Scale, false)
}
