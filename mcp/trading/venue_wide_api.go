package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func readWide(db *sql.DB, pid string) (enabled bool, interval int, err error) {
	err = db.QueryRow("SELECT enabled,interval_seconds FROM venue_wide WHERE project=?", pid).Scan(&enabled, &interval)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 60, nil
	}
	return
}

const (
	coinRefresh = 20 * time.Minute
	coinRetry   = 3 * time.Minute
)

// wideTick sweeps every venue when due. Coin lists load on their own because
// some venues take half a minute to send them.
func wideTick(ctx context.Context, app *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	pid, err := resolveProjectFromArgs(nil)
	if err != nil {
		return nil
	}
	enabled, interval, err := readWide(app.AppDB(), pid)
	if err != nil || !enabled {
		return err
	}
	f := liveWideFeeds
	if !f.running.TryLock() {
		return nil
	}
	defer f.running.Unlock()
	s := f.latest()
	if s != nil && time.Since(s.At) < time.Duration(interval)*time.Second {
		return nil
	}
	f.sweepAll(ctx)
	f.stateMu.RLock()
	age, bad := time.Since(f.coinsAt), len(f.coinErr) > 0
	f.stateMu.RUnlock()
	if (age > coinRefresh || bad && age > coinRetry) && f.loading.TryLock() {
		go func() {
			defer f.loading.Unlock()
			call, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			f.loadCoins(call)
		}()
	}
	return nil
}

func wideAction(db *sql.DB, pid, action string, args map[string]any) (any, error) {
	enabled, interval, err := readWide(db, pid)
	if err != nil {
		return nil, err
	}
	f := liveWideFeeds
	switch action {
	case "wide_start":
		c := struct {
			Interval int `json:"interval_seconds"`
		}{interval}
		if args["config"] != nil {
			if err := decodeContract(args["config"], &c); err != nil {
				return nil, err
			}
		}
		if c.Interval < 30 || c.Interval > 3600 {
			return nil, errors.New("interval_seconds must be 30 to 3600")
		}
		_, err := db.Exec("INSERT INTO venue_wide(project,enabled,interval_seconds) VALUES(?,1,?) ON CONFLICT(project) DO UPDATE SET enabled=1,interval_seconds=excluded.interval_seconds", pid, c.Interval)
		return map[string]any{"enabled": true, "interval_seconds": c.Interval}, err
	case "wide_stop":
		_, err := db.Exec("UPDATE venue_wide SET enabled=0 WHERE project=?", pid)
		return map[string]any{"enabled": false}, err
	case "coverage", "wide":
		s := f.latest()
		out := map[string]any{"enabled": enabled, "interval_seconds": interval}
		if s == nil || !enabled {
			return out, nil
		}
		f.stateMu.RLock()
		out["coin_errors"], out["coins_at"], out["wallet_lists"] = f.coinErr, f.coinsAt.UTC(), len(f.coins)
		f.stateMu.RUnlock()
		out["at"], out["venues"], out["coins"], out["markets"], out["tokens"] = s.At, s.Venues, s.Coins, len(s.Markets), s.Tokens
		if action == "wide" {
			blob, err := sealPaper(s)
			if err != nil {
				return nil, err
			}
			out["data"] = base64.StdEncoding.EncodeToString(blob)
		}
		return out, nil
	case "wide_check":
		var keys []string
		if err := decodeContract(args["keys"], &keys); err != nil {
			return nil, err
		}
		if len(keys) == 0 || len(keys) > wideCheckLimit {
			return nil, fmt.Errorf("check 1 to %d markets", wideCheckLimit)
		}
		if !enabled {
			return nil, errors.New("following every market is off")
		}
		if enabled, _ := args["hour_turnover"].(bool); enabled {
			if len(keys) > 16 {
				return nil, errors.New("hourly turnover allows up to 16 markets")
			}
			turnover := f.hourTurnover(keys, time.Now())
			blob, err := sealPaper(f.check(context.Background(), keys))
			return map[string]any{"data": base64.StdEncoding.EncodeToString(blob), "turnover": turnover}, err
		}
		blob, err := sealPaper(f.check(context.Background(), keys))
		return map[string]any{"data": base64.StdEncoding.EncodeToString(blob)}, err
	}
	return nil, errors.New("invalid action")
}

// ---- paper books on any venue -------------------------------------------

func (f *wideFeeds) pick(m VenueMarket) (WideMarket, error) {
	f.stateMu.RLock()
	defer f.stateMu.RUnlock()
	if f.sweep == nil || time.Since(f.sweep.At) > listingKeep {
		return WideMarket{}, errors.New("turn on following every market first")
	}
	l, ok := f.listed[listingKey(m.Venue, m.Kind, m.Base, m.Quote)]
	if !ok {
		return WideMarket{}, fmt.Errorf("%s is not listed", m.Key())
	}
	return l.WideMarket, nil
}

// renamed says that a venue lists this market under a name the plain feeds
// would not guess, such as 1000PEPE or BTCPERP.
func (f *wideFeeds) renamed(m VenueMarket) bool {
	w, err := f.pick(m)
	return err == nil && (w.Unit > 1 || m.Venue == "bybit" && m.Kind == "perp" && m.Quote != "USDT")
}
func (f *wideFeeds) snapshot(ctx context.Context, m VenueMarket) (VenueSnap, error) {
	w, err := f.pick(m)
	if err != nil {
		return VenueSnap{}, err
	}
	s, err := f.book(ctx, w)
	if err == nil && m.Kind == "perp" {
		s.Mark, s.Rate, s.Hours, s.Next = s.Mid(), w.Rate, w.Hours, w.Next
	}
	return s, err
}
func (f *wideFeeds) settledFor(ctx context.Context, m VenueMarket, from, to time.Time) ([]VenueFunding, error) {
	w, err := f.pick(m)
	if err != nil {
		return nil, err
	}
	out, err := f.funding(ctx, w, from, to)
	for i := range out {
		out[i].Market = m.Key()
	}
	return out, err
}

var tokenAddress = regexp.MustCompile(`^(0x[0-9a-fA-F]{40}|[1-9A-HJ-NP-Za-km-z]{32,44})$`)

// chainVenue reports a swap on a followed chain, in the chain's dollar token.
func chainVenue(m VenueMarket) bool {
	d, ok := wideDollars[strings.TrimPrefix(m.Venue, "dex-")]
	return ok && m.Kind == "swap" && strings.HasPrefix(m.Venue, "dex-") && d.quote == m.Quote
}

// pinnedSwap prices one token contract. The last known price is kept: a held
// token must stay sellable after it drops off the list of liquid ones, and
// recall finds that price again after a restart.
func (f *wideFeeds) pinnedSwap(ctx context.Context, m VenueMarket, token string, recall func() float64) (VenueSnap, error) {
	if f == nil {
		return VenueSnap{}, errors.New("swap prices are unavailable")
	}
	key := m.Key() + ":" + token
	f.stateMu.RLock()
	w, ok := f.index[key]
	old, had := f.pinned[key]
	f.stateMu.RUnlock()
	if had { // fresher than the slow token sweep
		w = old
	} else if !ok {
		if w = (WideMarket{Venue: m.Venue, Kind: m.Kind, Coin: m.Base, Quote: m.Quote, Symbol: token, Bid: recall()}); w.Bid <= 0 {
			return VenueSnap{}, fmt.Errorf("%s is not listed yet", m.Key())
		}
	}
	s, err := f.swapBook(ctx, w)
	f.stateMu.Lock()
	defer f.stateMu.Unlock()
	if err != nil {
		if had && ok { // the price may have run away from the kept one
			delete(f.pinned, key)
		}
		return s, err
	}
	w.Bid = s.Mid()
	w.Ask = w.Bid
	f.pinned[key] = w
	return s, nil
}
