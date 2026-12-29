package main

// S&P 500 paper selector. The index snapshot and adjusted ranking histories
// are public inputs only. Portfolio state, execution prices and orders stay
// on Trading's standard paper path.
import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const blendIndexURL = "https://raw.githubusercontent.com/fja05680/sp500/master/S%26P%20500%20Historical%20Components.csv"

var blendSymbol = regexp.MustCompile("^[A-Z]{1,5}([.][A-Z])?$")

func blendClose(now time.Time) time.Time {
	loc, _ := time.LoadLocation("America/New_York")
	for i := 0; i <= 10; i++ {
		s := usEquitySessionAt(now.In(loc).AddDate(0, 0, -i))
		if s.OpenDay && !s.Close.After(now) {
			return s.Close
		}
	}
	return time.Time{}
}
func blendMembers(r io.Reader, end time.Time) ([]string, error) {
	c := csv.NewReader(r)
	var last string
	var list []string
	for {
		row, err := c.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(row) != 2 {
			return nil, errors.New("invalid membership columns")
		}
		if row[0] > last && row[0] <= end.Format(time.DateOnly) {
			last = row[0]
			list = strings.Split(row[1], ",")
		}
	}
	d, err := time.Parse(time.DateOnly, last)
	if err != nil || end.Sub(d) > 120*24*time.Hour || len(list) < 490 || len(list) > 515 {
		return nil, errors.New("incomplete or stale S&P 500 list")
	}
	sort.Strings(list)
	for i, s := range list {
		if !blendSymbol.MatchString(s) || i > 0 && list[i-1] == s {
			return nil, errors.New("invalid or duplicate member")
		}
	}
	return list, nil
}

type blendChart struct {
	Timestamp  []int64
	Meta       struct{ Symbol, Currency string }
	Indicators struct {
		Quote    []struct{ Close, Volume []float64 }
		Adjclose []struct{ Adjclose []float64 }
	}
}

func blendScore(c blendChart, days []int64) (float64, bool, error) {
	n := len(c.Timestamp)
	if n == 0 || len(days) != 253 || c.Timestamp[n-1]/86400 != days[252]/86400 {
		return 0, false, errors.New("missing latest close")
	}
	if n < 253 {
		return 0, false, nil
	}
	if len(c.Indicators.Quote) != 1 || len(c.Indicators.Adjclose) != 1 {
		return 0, false, errors.New("missing bar data")
	}
	q := c.Indicators.Quote[0]
	p := c.Indicators.Adjclose[0].Adjclose
	if len(p) != n || len(q.Close) != n || len(q.Volume) != n || p[n-1] <= 0 {
		return 0, false, errors.New("incomplete series")
	}
	p = p[n-253:]
	turn := make([]float64, 20)
	for i, x := range p {
		j := n - 253 + i
		if c.Timestamp[j]/86400 != days[i]/86400 || x <= 0 || i > 0 && math.Abs(x/p[i-1]-1) >= .8 {
			return 0, false, nil
		}
		if i >= 233 {
			turn[i-233] = q.Close[j] * q.Volume[j]
			if turn[i-233] <= 0 {
				return 0, false, nil
			}
		}
	}
	sort.Float64s(turn)
	if (turn[9]+turn[10])/2 < 20e6 || p[252] <= p[126] {
		return 0, false, nil
	}
	return ((p[252]/p[189] - 1) + (p[252]/p[126] - 1) + (p[252]/p[0] - 1)) / 3, true, nil
}

var blendHTTP = &http.Client{Timeout: 16 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func blendRead(ctx context.Context, url string, parse func(io.Reader) error) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := blendHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("public history HTTP %d", resp.StatusCode)
	}
	return parse(io.LimitReader(resp.Body, 4<<20))
}
func blendSeries(ctx context.Context, s string, end time.Time) (blendChart, error) {
	ticker := strings.ReplaceAll(s, ".", "-")
	url := fmt.Sprintf("https://query1.finance.yahoo.com/v8/finance/chart/%s?period1=%d&period2=%d&interval=1d", ticker, end.AddDate(0, 0, -420).Unix()/86400*86400, (end.Unix()/86400+1)*86400)
	var response struct{ Chart struct{ Result []blendChart } }
	err := blendRead(ctx, url, func(r io.Reader) error { return json.NewDecoder(r).Decode(&response) })
	if err != nil {
		return blendChart{}, err
	}
	if len(response.Chart.Result) != 1 {
		return blendChart{}, errors.New("missing chart")
	}
	c := response.Chart.Result[0]
	if c.Meta.Symbol != ticker || c.Meta.Currency != "USD" {
		return blendChart{}, errors.New("unexpected chart identity")
	}
	return c, nil
}

type blendRank struct {
	Leader            string
	Score             float64
	Members, Eligible int
}

func blendScan(end time.Time) (blendRank, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var list []string
	err := blendRead(ctx, blendIndexURL, func(r io.Reader) error { var e error; list, e = blendMembers(r, end); return e })
	if err != nil {
		return blendRank{}, err
	}
	ref, err := blendSeries(ctx, "SPY", end)
	if err != nil {
		return blendRank{}, err
	}
	n := len(ref.Timestamp)
	if n < 253 || ref.Timestamp[n-1]/86400 != end.Unix()/86400 {
		return blendRank{}, errors.New("benchmark date mismatch")
	}
	days := ref.Timestamp[n-253:]
	type row struct {
		s     string
		score float64
		ok    bool
		err   error
	}
	rows := make(chan row, len(list))
	jobs := make(chan string, len(list))
	for _, s := range list {
		jobs <- s
	}
	close(jobs)
	for range 6 {
		go func() {
			for s := range jobs {
				var v row
				v.s = s
				for attempt := 0; attempt < 3; attempt++ {
					if ctx.Err() != nil {
						return
					}
					time.Sleep(time.Duration(300+attempt*2000) * time.Millisecond)
					var c blendChart
					c, v.err = blendSeries(ctx, s, end)
					if v.err == nil {
						v.score, v.ok, v.err = blendScore(c, days)
					}
					if v.err == nil {
						break
					}
					if strings.Contains(v.err.Error(), "HTTP 429") {
						break
					}
				}
				rows <- v
			}
		}()
	}
	out := blendRank{Members: len(list)}
	for range list {
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case v := <-rows:
			if v.err != nil {
				return out, fmt.Errorf("%s: %w", v.s, v.err)
			}
			if !v.ok {
				continue
			}
			out.Eligible++
			if out.Leader == "" || v.score > out.Score || v.score == out.Score && v.s < out.Leader {
				out.Leader, out.Score = v.s, v.score
			}
		}
	}
	return out, nil
}

// Deduplicate bulk reads across previews and worker ticks. Never block the
// worker on hundreds of requests or use yesterday's result after a failure.
var blendCache struct {
	sync.Mutex
	end, until time.Time
	busy       bool
	rank       blendRank
	err        error
}

func blendLookup(end time.Time) (blendRank, error) {
	c := &blendCache
	c.Lock()
	defer c.Unlock()
	if !c.busy && c.end.Equal(end) && time.Now().Before(c.until) {
		return c.rank, c.err
	}
	if !c.busy {
		c.busy = true
		go func() {
			r, err := blendScan(end)
			c.Lock()
			defer c.Unlock()
			c.rank, c.err, c.end, c.busy = r, err, end, false
			c.until = time.Now().Add(24 * time.Hour)
			if err != nil {
				c.until = time.Now().Add(10 * time.Minute)
			}
		}()
	}
	return blendRank{}, errors.New("S&P 500 ranking in progress")
}

func blendQuoteWindow(now, signal time.Time) bool {
	session := usEquitySessionAt(now)
	return session.OpenDay && !signal.IsZero() && signal.Month() != session.Open.Month() &&
		!now.Before(session.Close.Add(-20*time.Minute)) && now.Before(session.Close)
}
