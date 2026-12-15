package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Read each instrument separately so pre-listing and post-delisting periods
// do not reduce the rest of the universe. Reject holes within an active series.
func (h hedgeFeed) rankedMarket(ctx context.Context, l hedgeLeg, fs []hedgeFrame) error {
	k := l.key()
	first, last := -1, -1
	for off := 0; off < len(fs); off += 1000 {
		end := min(len(fs), off+1000)
		start := fs[off].At.Add(-hedgeInterval).UnixMilli()
		var rows [][]json.RawMessage
		if err := h.page(ctx, h.perp, "klines", l.Symbol, start, fs[end-1].At.UnixMilli()-1, &rows); err != nil {
			if off != 0 || h.perp != "https://fapi.binance.com/fapi/v1" || !strings.Contains(err.Error(), `"code":-1121`) {
				return err
			}
			rows, err = h.archiveCandles(ctx, l.Symbol, fs)
			if err != nil {
				return err
			}
			end = len(fs)
			off = end // The archive spans the whole window.
		}
		previous := start - 1
		for _, row := range rows {
			var at, closeAt int64
			var px, volume, quote string
			if len(row) < 8 || json.Unmarshal(row[0], &at) != nil || json.Unmarshal(row[6], &closeAt) != nil || json.Unmarshal(row[4], &px) != nil || json.Unmarshal(row[5], &volume) != nil || json.Unmarshal(row[7], &quote) != nil || at <= previous || at%hedgeInterval.Milliseconds() != 0 || closeAt != at+hedgeInterval.Milliseconds()-1 || at >= fs[end-1].At.UnixMilli() {
				return fmt.Errorf("invalid ranked candle for %s", k)
			}
			previous = at
			i := int((at - fs[0].At.Add(-hedgeInterval).UnixMilli()) / hedgeInterval.Milliseconds())
			p, err := strconv.ParseFloat(px, 64)
			v, errV := strconv.ParseFloat(volume, 64)
			q, errQ := strconv.ParseFloat(quote, 64)
			if err != nil || errV != nil || errQ != nil || !finite(p) || !finite(v) || !finite(q) || p <= 0 || v < 0 || q < 0 {
				return fmt.Errorf("invalid quote or volume for %s", k)
			}
			if v == 0 || q == 0 {
				continue
			}
			if first < 0 {
				first = i
			} else if i != last+1 {
				return fmt.Errorf("gap in active history for %s", k)
			}
			last = i
			fs[i].Marks = map[string]float64{k: p}
			fs[i].Quote = map[string]float64{k: q}
			fs[i].Funding = map[string][]hedgeRate{}
		}
	}
	if first < 0 {
		return nil
	}
	if first > 0 {
		// The first trade can precede the first funding record. Start the
		// eligibility clock at the first bar with funding coverage throughout.
		lo := fs[first].At.Add(-hedgeInterval)
		var rows []publicRate
		if err := h.page(ctx, h.perp, "fundingRate", l.Symbol, lo.Add(-8*time.Hour).UnixMilli(), fs[min(first+5, last)].At.UnixMilli()+59999, &rows); err != nil {
			return err
		}
		ready, err := firstCoveredBar(l, fs[first:last+1], rows)
		if err != nil {
			return err
		}
		for i := first; i < first+ready; i++ {
			fs[i].Marks = nil
			fs[i].Quote = nil
			fs[i].Funding = nil
		}
		first += ready
		if first > last {
			return nil
		}
	}
	return h.rates(ctx, l, fs[first:last+1])
}

// Only the merge touches the shared frames. Keep concurrent public requests bounded.
func (h hedgeFeed) ranked(parent context.Context, s hedgeSpec, frames []hedgeFrame) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var wg sync.WaitGroup
	var merge sync.Mutex
	var failure error
	tasks := make(chan hedgeLeg, len(s.Groups))
	for _, g := range s.Groups {
		tasks <- g.Legs[0]
	}
	close(tasks)
	for i := 0; i < min(4, len(s.Groups)); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for l := range tasks {
				if ctx.Err() != nil {
					return
				}
				local := make([]hedgeFrame, len(frames))
				for i := range frames {
					local[i].At = frames[i].At
				}
				err := h.rankedMarket(ctx, l, local)
				merge.Lock()
				if err != nil {
					if failure == nil {
						failure = err
						cancel()
					}
					merge.Unlock()
					return
				}
				k := l.key()
				for i, f := range local {
					if f.Marks == nil {
						continue
					}
					if frames[i].Quote == nil {
						frames[i].Quote = map[string]float64{}
					}
					frames[i].Quote[k] = f.Quote[k]
					frames[i].Marks[k] = f.Marks[k]
					if len(f.Funding[k]) > 0 {
						frames[i].Funding[k] = f.Funding[k]
					}
				}
				merge.Unlock()
			}
		}()
	}
	wg.Wait()
	if failure != nil {
		return failure
	}
	if parent.Err() != nil {
		return parent.Err()
	}
	for _, f := range frames {
		if len(f.Marks) > 0 {
			return nil
		}
	}
	return errors.New("no ranked markets with volume for this window")
}

func firstCoveredBar(l hedgeLeg, fs []hedgeFrame, rows []publicRate) (int, error) {
	if len(rows) == 0 && len(fs) > 6 {
		return 0, fmt.Errorf("no initial funding for %s", l.Symbol)
	}
	var latest time.Time
	j := 0
	for i, f := range fs {
		ok := true
		for at := f.At.Add(-3 * time.Hour); !at.After(f.At); at = at.Add(time.Hour) {
			for j < len(rows) {
				r := rows[j]
				nominal := time.UnixMilli(r.FundingTime).UTC().Truncate(time.Hour)
				if nominal.After(at) {
					break
				}
				if r.Symbol != l.Symbol || !nominal.After(latest) || r.FundingTime-nominal.UnixMilli() >= 60000 {
					return 0, errors.New("invalid initial funding history")
				}
				latest = nominal
				j++
			}
			if at.Sub(latest) >= 8*time.Hour {
				ok = false
			}
		}
		if ok {
			return i, nil
		}
	}
	if len(fs) > 6 {
		return 0, fmt.Errorf("missing initial coverage for %s", l.Symbol)
	}
	return len(fs), nil
}
