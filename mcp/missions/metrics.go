package main

import (
	"database/sql"
	"errors"
	"math"
	"slices"
)

type MetricInputs struct {
	Samples     []float64 `json:"samples,omitempty"`
	Numerator   *float64  `json:"numerator,omitempty"`
	Denominator *float64  `json:"denominator,omitempty"`
}

// Only accept raw inputs for derived metrics. Never average pre-rounded rates.
func (o Objective) calculate(x *Observation) error {
	if o.Aggregation == "" {
		if len(x.Samples) > 0 || x.Numerator != nil || x.Denominator != nil {
			return errors.New("raw inputs require an aggregation")
		}
		return nil
	}
	if x.Value != nil {
		return errors.New("send raw inputs instead of a computed value")
	}
	if x.Health == unknown && len(x.Samples) == 0 && x.Numerator == nil && x.Denominator == nil {
		return nil
	}
	var v float64
	switch o.Aggregation {
	case "ratio", "percent":
		if x.Numerator == nil || x.Denominator == nil || len(x.Samples) > 0 || *x.Denominator < 0 {
			return errors.New("supply numerator and nonnegative denominator")
		}
		if *x.Denominator == 0 {
			x.Health = unknown
			return nil
		}
		v = *x.Numerator / *x.Denominator
		if o.Aggregation == "percent" {
			v *= 100
		}
	default:
		if len(x.Samples) == 0 || len(x.Samples) > 512 || x.Numerator != nil || x.Denominator != nil {
			return errors.New("supply 1 to 512 samples")
		}
		switch o.Aggregation {
		case "min":
			v = slices.Min(x.Samples)
		case "max":
			v = slices.Max(x.Samples)
		case "sum", "mean":
			for _, n := range x.Samples {
				v += n
			}
			if o.Aggregation == "mean" {
				v /= float64(len(x.Samples))
			}
		default:
			return errors.New("invalid aggregation")
		}
	}
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return errors.New("invalid metric")
	}
	x.Value = &v
	return nil
}

type Point struct {
	At       string   `json:"observed_at"`
	Verified string   `json:"verified_at"`
	Value    *float64 `json:"value"`
	Health   string   `json:"health"`
}
type Trend struct {
	Objective int      `json:"objective"`
	Points    []Point  `json:"points"`
	Delta     *float64 `json:"delta,omitempty"`
}

func recordPoints(tx *sql.Tx, m *Mission) error {
	r := m.Last
	if r.Corrects != "" {
		if _, err := tx.Exec("UPDATE mission_metric_points SET superseded=1 WHERE mission_id=? AND revision=? AND request_id=?", m.ID, m.Revision, r.Corrects); err != nil {
			return err
		}
	}
	for _, x := range r.Observations {
		if _, err := tx.Exec("INSERT INTO mission_metric_points(mission_id,revision,objective,request_id,observed_at,verified_at,value,health) VALUES(?,?,?,?,?,?,?,?)", m.ID, m.Revision, x.Objective, r.Request, x.ObservedAt, m.VerifiedAt, x.Value, x.Health); err != nil {
			return err
		}
	}
	return nil
}
func (s *store) trends(b *Bundle) error {
	m := b.Mission
	for i := range m.Objectives {
		rows, err := s.db.Query("SELECT observed_at,verified_at,value,health FROM mission_metric_points WHERE mission_id=? AND revision=? AND objective=? AND superseded=0 ORDER BY id DESC LIMIT 30", m.ID, m.Revision, i+1)
		if err != nil {
			return err
		}
		t := Trend{Objective: i + 1}
		for rows.Next() {
			var p Point
			if err = rows.Scan(&p.At, &p.Verified, &p.Value, &p.Health); err != nil {
				rows.Close()
				return err
			}
			t.Points = append(t.Points, p)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		if len(t.Points) == 0 {
			continue
		}
		if len(t.Points) > 1 && t.Points[0].Value != nil && t.Points[1].Value != nil {
			d := *t.Points[0].Value - *t.Points[1].Value
			if !math.IsInf(d, 0) {
				t.Delta = &d
			}
		}
		slices.Reverse(t.Points)
		b.Trends = append(b.Trends, t)
	}
	return nil
}
