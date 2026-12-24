package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type venueRecorder struct {
	Markets  []string `json:"markets"`
	Interval int      `json:"interval_seconds"`
	Days     int      `json:"retain_days"`
	// Tokens pins each on-chain market to one contract. Unrelated tokens share
	// names, so a name alone could switch token halfway through a trade.
	Tokens map[string]string `json:"tokens,omitempty"`
}

func (c *venueRecorder) normalize() error {
	if c.Interval == 0 {
		c.Interval = 30
	}
	if c.Days == 0 {
		c.Days = 30
	}
	if c.Interval < 10 || c.Interval > 3600 || c.Days < 1 || c.Days > 365 || len(c.Markets) < 1 || len(c.Markets) > 60 {
		return errors.New("record 1 to 60 markets every 10 to 3600 seconds and keep 1 to 365 days")
	}
	set, tokens := map[string]bool{}, map[string]string{}
	for _, k := range c.Markets {
		m, err := validVenueMarket(k)
		if err != nil {
			return err
		}
		if set[k] = true; chainVenue(m) {
			if tokens[k] = c.Tokens[k]; !tokenAddress.MatchString(tokens[k]) {
				return fmt.Errorf("%s needs its token contract in tokens", k)
			}
		}
	}
	c.Tokens = tokens
	c.Markets = venueSorted(set)
	return nil
}

var defaultVenueMarkets = []string{
	"binance:perp:BTC-USDT", "bybit:perp:BTC-USDT", "okx:perp:BTC-USDT", "hyperliquid:perp:BTC-USDC",
	"binance:perp:ETH-USDT", "bybit:perp:ETH-USDT", "okx:perp:ETH-USDT", "hyperliquid:perp:ETH-USDC",
	"binance:spot:BTC-USDT", "kraken:spot:BTC-USD", "bitflyer:spot:BTC-JPY", "upbit:spot:BTC-KRW",
	"kraken:spot:ETH-USD", "uniswap-base:swap:ETH-USDC",
}

var venueRecording sync.Mutex

func readVenueRecorder(db *sql.DB, pid string) (c venueRecorder, enabled bool, last int64, status string, err error) {
	var raw string
	err = db.QueryRow("SELECT enabled,config,last_at,status FROM venue_recorders WHERE project=?", pid).Scan(&enabled, &raw, &last, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return c, false, 0, "{}", nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &c)
	}
	return
}

// venueFeedTick records one synchronized observation when due.
func venueFeedTick(ctx context.Context, app *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	pid, err := resolveProjectFromArgs(nil)
	if err != nil {
		return nil
	}
	if !venueRecording.TryLock() {
		return nil
	}
	defer venueRecording.Unlock()
	return recordVenues(ctx, app.AppDB(), pid, liveVenueFeeds, time.Now().UTC())
}

var venueLoading sync.Mutex

func venueHistoryTick(ctx context.Context, app *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	pid, err := resolveProjectFromArgs(nil)
	if err != nil {
		return nil
	}
	if !venueLoading.TryLock() {
		return nil
	}
	defer venueLoading.Unlock()
	return loadVenueHistory(ctx, app.AppDB(), pid, liveVenueFeeds)
}

type venueResult struct {
	key  string
	snap VenueSnap
	rate VenueRate
	pay  []VenueFunding
	fx   bool
	err  error
}

func recordVenues(ctx context.Context, db *sql.DB, pid string, feeds *venueFeeds, now time.Time) error {
	c, enabled, last, _, err := readVenueRecorder(db, pid)
	if err != nil || !enabled || now.Unix()-last < int64(c.Interval) {
		return err
	}
	deadline, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	// Settlements publish with a delay, so look again shortly after the hour.
	since := map[string]time.Time{}
	if m := now.Minute(); last == 0 || now.Truncate(time.Hour).Unix() > last || m < 25 {
		for _, k := range c.Markets {
			if x, _ := ParseVenueMarket(k); x.Kind != "perp" {
				continue
			}
			var at sql.NullInt64
			if err := db.QueryRow("SELECT max(at) FROM venue_settlements WHERE project=? AND market=?", pid, k).Scan(&at); err != nil {
				return err
			}
			if !at.Valid {
				since[k] = time.Time{}
			} else if now.Unix()-at.Int64 >= 3600 {
				since[k] = time.Unix(at.Int64, 0).UTC()
			}
		}
	}
	currencies := map[string]bool{}
	for _, k := range c.Markets {
		if x, _ := ParseVenueMarket(k); x.Quote != "USD" {
			currencies[x.Quote] = true
		}
	}
	results := make(chan venueResult, len(c.Markets)+len(currencies))
	for _, k := range c.Markets {
		go func() {
			m, _ := ParseVenueMarket(k)
			r := venueResult{key: k}
			if token := c.Tokens[k]; token != "" {
				r.snap, r.err = feeds.wide.pinnedSwap(deadline, m, token, func() float64 { return lastRecorded(db, pid, k, now) })
			} else {
				r.snap, r.err = feeds.snap(deadline, m)
			}
			if from, ok := since[k]; ok && r.err == nil {
				if from.IsZero() {
					from = now.Add(-25 * time.Hour)
				}
				// Losing this call only delays the payment to a later frame.
				r.pay, _ = feeds.settled(deadline, m, from, time.Now().UTC())
			}
			results <- r
		}()
	}
	for cur := range currencies {
		go func() {
			r := venueResult{key: cur, fx: true}
			r.rate, r.err = feeds.rate(deadline, cur)
			results <- r
		}()
	}
	f := VenueFrame{Snaps: map[string]VenueSnap{}, Rates: map[string]VenueRate{}}
	problems := map[string]string{}
	pays := []VenueFunding{}
	for i := 0; i < len(c.Markets)+len(currencies); i++ {
		r := <-results
		switch {
		case r.err != nil:
			problems[r.key] = r.err.Error()
		case r.fx:
			f.Rates[r.key] = r.rate
		default:
			f.Snaps[r.key] = r.snap
			pays = append(pays, r.pay...)
		}
	}
	f.At = time.Now().UTC()
	status, _ := json.Marshal(map[string]any{"markets": len(f.Snaps), "errors": problems, "took_ms": f.At.Sub(now).Milliseconds()})
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	sort.Slice(pays, func(i, j int) bool {
		return pays[i].Market < pays[j].Market || pays[i].Market == pays[j].Market && pays[i].At.Before(pays[j].At)
	})
	for _, p := range pays {
		res, err := tx.Exec("INSERT OR IGNORE INTO venue_settlements(project,market,at) VALUES(?,?,?)", pid, p.Market, p.At.Unix())
		if err != nil {
			return err
		}
		// A first look back only seeds the table. Nothing was held then.
		if n, _ := res.RowsAffected(); n == 1 && !since[p.Market].IsZero() {
			f.Funding = append(f.Funding, p)
		}
	}
	if len(f.Snaps) > 0 {
		if err := insertVenueFrame(tx, pid, "live", f); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE venue_recorders SET last_at=?,status=? WHERE project=?", now.Unix(), string(status), pid); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM venue_frames WHERE project=? AND dataset='live' AND at<?", pid, now.AddDate(0, 0, -c.Days).Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func insertVenueFrame(tx *sql.Tx, pid, dataset string, f VenueFrame) error {
	blob, err := sealPaper(f)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO venue_frames(project,dataset,at,data) VALUES(?,?,?,?)", pid, dataset, f.At.Unix(), blob)
	return err
}

func readVenueFrames(db *sql.DB, pid, dataset string, after int64, from, to time.Time, limit int) ([]VenueFrame, error) {
	stop := int64(1 << 60)
	if !to.IsZero() {
		stop = to.Unix()
	}
	rows, err := db.Query("SELECT seq,data FROM venue_frames WHERE project=? AND dataset=? AND seq>? AND at>=? AND at<=? ORDER BY seq LIMIT ?", pid, dataset, after, from.Unix(), stop, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VenueFrame{}
	for rows.Next() {
		var seq int64
		var blob []byte
		if err := rows.Scan(&seq, &blob); err != nil {
			return nil, err
		}
		var f VenueFrame
		if err := openPaper(blob, &f, 8<<20); err != nil {
			return nil, err
		}
		f.Seq = seq
		out = append(out, f)
	}
	return out, rows.Err()
}

func latestVenueFrame(db *sql.DB, pid string) (*VenueFrame, error) {
	var seq int64
	var blob []byte
	err := db.QueryRow("SELECT seq,data FROM venue_frames WHERE project=? AND dataset='live' ORDER BY seq DESC LIMIT 1", pid).Scan(&seq, &blob)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f VenueFrame
	if err := openPaper(blob, &f, 8<<20); err != nil {
		return nil, err
	}
	f.Seq = seq
	return &f, nil
}

func loadVenueHistory(ctx context.Context, db *sql.DB, pid string, feeds *venueFeeds) error {
	var name string
	err := db.QueryRow("SELECT book FROM venue_books WHERE project=? AND status='queued' ORDER BY rowid LIMIT 1", pid).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	b, err := readVenueBook(db, pid, name)
	if err != nil {
		return err
	}
	markets := b.Spec.Markets()
	b.Dataset = "history:" + VenueDigest([]any{markets, b.Start, b.End})[:24]
	var have int
	if err := db.QueryRow("SELECT count(*) FROM venue_frames WHERE project=? AND dataset=?", pid, b.Dataset).Scan(&have); err != nil {
		return err
	}
	if have == 0 {
		deadline, cancel := context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
		frames, err := feeds.history(deadline, markets, b.Start, b.End)
		if err != nil {
			b.Status, b.Error = "failed", err.Error()
			return saveVenueBook(db, pid, b, nil, nil)
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, f := range frames {
			if err := insertVenueFrame(tx, pid, b.Dataset, f); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	b.Status = "active"
	return saveVenueBook(db, pid, b, nil, nil)
}

func readVenueBook(db *sql.DB, pid, name string) (*VenueBook, error) {
	var raw string
	if err := db.QueryRow("SELECT state FROM venue_books WHERE project=? AND book=?", pid, name).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("no arbitrage book named %q", name)
		}
		return nil, err
	}
	var b VenueBook
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return nil, err
	}
	return &b, nil
}

func saveVenueBook(db *sql.DB, pid string, b *VenueBook, events []VenueEvent, points map[int64]float64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	prev := b.Revision
	b.Revision++
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if prev == 0 {
		if _, err = tx.Exec("INSERT INTO venue_books(project,book,revision,status,state) VALUES(?,?,?,?,?)", pid, b.Book, b.Revision, b.Status, string(raw)); err != nil {
			return errors.New("a book with this name already exists")
		}
	} else {
		r, err := tx.Exec("UPDATE venue_books SET revision=?,status=?,state=? WHERE project=? AND book=? AND revision=?", b.Revision, b.Status, string(raw), pid, b.Book, prev)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return errors.New("book changed, reload before retrying")
		}
	}
	for _, e := range events {
		data, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO venue_events(project,book,at,kind,event) VALUES(?,?,?,?,?)", pid, b.Book, e.At.Unix(), e.Kind, string(data)); err != nil {
			return err
		}
	}
	for at, v := range points {
		if _, err := tx.Exec("INSERT INTO venue_equity(project,book,at,equity) VALUES(?,?,?,?) ON CONFLICT(project,book,at) DO UPDATE SET equity=excluded.equity", pid, b.Book, at, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// lastRecorded is the newest price of a market in the past day, or zero.
func lastRecorded(db *sql.DB, pid, market string, now time.Time) float64 {
	rows, err := db.Query("SELECT data FROM venue_frames WHERE project=? AND dataset='live' AND at>=? ORDER BY seq DESC LIMIT 500", pid, now.Add(-24*time.Hour).Unix())
	if err != nil {
		return 0
	}
	defer rows.Close()
	for rows.Next() {
		var blob []byte
		var f VenueFrame
		if rows.Scan(&blob) != nil || openPaper(blob, &f, 8<<20) != nil {
			return 0
		}
		if s, ok := f.Snaps[market]; ok {
			return s.Mid()
		}
	}
	return 0
}
