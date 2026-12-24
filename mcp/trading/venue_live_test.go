package main

import (
	"context"
	"os"
	"testing"
	"time"
)

// Opt-in: reads every public feed once. VENUE_LIVE=1 go test -run TestVenueFeedsLive
func TestVenueFeedsLive(t *testing.T) {
	if os.Getenv("VENUE_LIVE") != "1" {
		t.Skip("set VENUE_LIVE=1 to read public venues")
	}
	ctx := context.Background()
	v := newVenueFeeds()
	rates := map[string]float64{"USD": 1}
	for _, c := range []string{"USDT", "USDC", "EUR", "JPY", "KRW"} {
		r, err := v.rate(ctx, c)
		if err != nil {
			t.Errorf("%s: %v", c, err)
			continue
		}
		rates[c] = r.USD
		t.Logf("%s %.8f age %s", c, r.USD, time.Since(r.At).Round(time.Second))
	}
	for _, k := range []string{"binance:spot:BTC-USDT", "binance:perp:BTC-USDT", "bybit:spot:BTC-USDT", "bybit:perp:BTC-USDT", "okx:spot:BTC-USDT", "okx:perp:BTC-USDT", "hyperliquid:perp:BTC-USDC", "kraken:spot:BTC-USD", "coinbase:spot:BTC-USD", "bitflyer:spot:BTC-JPY", "upbit:spot:BTC-KRW", "binance:spot:ETH-USDT", "kraken:spot:ETH-USD", "uniswap-base:swap:ETH-USDC"} {
		m, err := validVenueMarket(k)
		if err != nil {
			t.Fatal(err)
		}
		s, err := v.snap(ctx, m)
		if err != nil {
			t.Errorf("%s: %v", k, err)
			continue
		}
		size := 0.0
		for _, l := range s.Asks {
			size += l[1] * l[0] * rates[m.Quote]
		}
		t.Logf("%-28s usd %.2f spread %.2fbps depth $%.0f levels %d rate %.6f/%gh next %s gas %.4f", k, s.Mid()*rates[m.Quote], (s.Asks[0][0]/s.Bids[0][0]-1)*1e4, size, len(s.Asks), s.Rate, s.Hours, s.Next.Format("15:04"), s.Gas)
		if m.Kind == "perp" {
			f, err := v.settled(ctx, m, time.Now().Add(-48*time.Hour), time.Now())
			if err != nil || len(f) == 0 {
				t.Errorf("%s funding %d %v", k, len(f), err)
				continue
			}
			t.Logf("   %d settlements, last %+v", len(f), f[len(f)-1])
		}
	}
}
