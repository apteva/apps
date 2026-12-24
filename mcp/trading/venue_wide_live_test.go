package main

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"sort"
	"testing"
	"time"
)

// VENUE_LIVE=1 go test -run WideLive -v .
func TestWideLive(t *testing.T) {
	if os.Getenv("VENUE_LIVE") == "" {
		t.Skip("set VENUE_LIVE=1 to call public venues")
	}
	ctx := context.Background()
	f := newWideFeeds(newVenueFeeds())
	loaded := make(chan bool)
	go func() { f.loadCoins(ctx); close(loaded) }()
	start := time.Now()
	s := f.sweepAll(ctx)
	t.Logf("sweep %s: %d coins, %d markets, rates %d", time.Since(start).Round(time.Millisecond), s.Coins, len(s.Markets), len(s.Rates))
	for k, v := range s.Venues {
		t.Logf("  %-18s %5d %s", k, v.Markets, v.Error)
		if v.Error != "" && k != "on chain" {
			t.Errorf("%s: %s", k, v.Error)
		}
	}
	<-loaded
	for v, e := range f.coinErr {
		t.Logf("coins %s: %s", v, e)
	}
	f.tokens = wideTokens(f.coins, s)
	s = f.sweepAll(ctx)
	t.Logf("tokens %d, priced on chain %d", s.Tokens, s.Venues["on chain"].Markets)
	raw, _ := json.Marshal(s)
	blob, _ := sealPaper(s)
	t.Logf("size %d KB, packed %d KB", len(raw)/1024, len(blob)/1024)
	if out := os.Getenv("WIDE_OUT"); out != "" {
		os.WriteFile(out, raw, 0600)
	}
	// One liquid market per venue and kind: the live book must agree with the
	// sweep, which proves units, symbols and field names.
	pick := map[string]WideMarket{}
	for _, m := range s.Markets {
		k := m.Venue + ":" + m.Kind
		for _, c := range []string{"SOL", "ETH", "LINK", "XRP", "PEPE"} {
			if m.Coin == c && (pick[k].Coin == "" || c == "PEPE") {
				pick[k] = m
			}
		}
	}
	keys := []string{}
	for _, m := range pick {
		keys = append(keys, m.Key())
	}
	sort.Strings(keys)
	start = time.Now()
	got := f.check(ctx, keys)
	t.Logf("checked %d in %s", len(keys), time.Since(start).Round(time.Millisecond))
	for _, k := range keys {
		c := got[k]
		if c.Error != "" {
			t.Errorf("%s: %s", k, c.Error)
			continue
		}
		usd := s.Rates[c.Market.Quote].USD
		depth := c.Snap.Asks[0][0] * c.Snap.Asks[0][1] * usd
		off := c.Snap.Mid()/((c.Market.Bid+c.Market.Ask)/2) - 1
		h := WideHistory{}
		if c.History != nil {
			h = *c.History
		}
		t.Logf("  %-52s mid $%.7g off %+.3f%% top $%.0f rate/8h %.5f%% week %.5f%% over %.0fh nets %d", k, c.Snap.Mid()*usd, off*100, depth, c.Market.Rate/math.Max(c.Market.Hours, 1)*800, h.Hourly*800, h.Hours, len(c.Coin))
		if math.Abs(off) > 0.03 {
			t.Errorf("%s: book is %.2f%% away from the sweep", k, off*100)
		}
		if c.Market.Kind == "perp" && c.History == nil {
			t.Errorf("%s: no funding history", k)
		}
	}
}
