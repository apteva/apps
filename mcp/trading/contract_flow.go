package main

import (
	"errors"
	"math"
	"time"
)

// Exposure is a point-in-time snapshot. Basis converts the underlying's
// strikes to the traded contract; prints must be aggressor classified.
type flowInput struct {
	Published time.Time `json:"published_at"`
	MaxAge    int       `json:"max_age_seconds"`
	Basis     float64   `json:"basis"`
	NetGamma  float64   `json:"net_gamma"`
	Levels    []struct {
		Strike float64 `json:"strike"`
		Gamma  float64 `json:"gamma"`
		Delta  float64 `json:"delta"`
	} `json:"levels"`
	Prints []struct {
		At    time.Time `json:"at"`
		Price float64   `json:"price"`
		Size  float64   `json:"size"`
		Side  string    `json:"side"`
	} `json:"prints"`
}
type flowState struct {
	Last   time.Time `json:"last"`
	Volume float64   `json:"volume"`
	Mean   float64   `json:"mean"`
	M2     float64   `json:"m2"`
}

func (s *flowState) add(at time.Time, dur time.Duration, x flowInput) (map[string]float64, error) {
	begin := at.Add(-dur)
	if x.MaxAge <= 0 || x.MaxAge > 86400 || x.Published.After(begin) || at.Sub(x.Published) > time.Duration(x.MaxAge)*time.Second || len(x.Levels) == 0 || len(x.Prints) == 0 {
		return nil, errors.New("fresh levels published before the bar and signed prints required")
	}
	out := map[string]float64{"net_gamma": x.NetGamma}
	type footprint struct{ price, absorbed, reversal float64 }
	var high, low footprint
	last := begin
	for _, p := range x.Prints {
		if p.At.Before(last) || !p.At.Before(at) || p.Price <= 0 || p.Size <= 0 || (p.Side != "buy" && p.Side != "sell") {
			return nil, errors.New("invalid or unordered trade print")
		}
		last = p.At
		s.Volume += p.Size
		diff := p.Price - s.Mean
		s.Mean += diff * p.Size / s.Volume
		s.M2 += diff * (p.Price - s.Mean) * p.Size
		if p.Price > high.price {
			high = footprint{price: p.Price}
		}
		if low.price == 0 || p.Price < low.price {
			low = footprint{price: p.Price}
		}
		if p.Side == "buy" {
			if p.Price == high.price {
				high.absorbed += p.Size
				high.reversal = 0
			}
			if low.absorbed > 0 && p.Price > low.price {
				low.reversal += p.Size
			}
		} else {
			if p.Price == low.price {
				low.absorbed += p.Size
				low.reversal = 0
			}
			if high.absorbed > 0 && p.Price < high.price {
				high.reversal += p.Size
			}
		}
	}
	sd := math.Sqrt(math.Max(s.M2/s.Volume, 0))
	out["vwap"] = s.Mean
	out["sigma"] = sd
	for k, v := range map[string]footprint{"high": high, "low": low} {
		dist := math.Inf(1)
		for _, l := range x.Levels {
			px := l.Strike + x.Basis
			if px <= 0 {
				return nil, errors.New("invalid converted exposure level")
			}
			if d := math.Abs(px - v.price); d < dist {
				dist = d
				out[k+"_distance"] = d
				out[k+"_gamma"] = l.Gamma
				out[k+"_delta"] = l.Delta
				out[k+"_level"] = px
			}
		}
		out[k+"_absorption"] = v.absorbed
		out[k+"_aggression"] = v.reversal
		out[k+"_price"] = v.price
		if sd > 0 {
			out[k+"_z"] = (v.price - s.Mean) / sd
		} else {
			out[k+"_z"] = 0
		}
	}
	return out, nil
}
