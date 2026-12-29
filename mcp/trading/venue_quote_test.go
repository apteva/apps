package main

import (
	"testing"
	"time"
)

func TestReturnWallet(t *testing.T) {
	f := &wideFeeds{coinsAt: time.Now(), coins: map[string]map[string]WideCoin{"test": {"USDC": {"base": {In: 1}}}}}
	m := WideMarket{Venue: "test", Kind: "spot", Coin: "ETH", Quote: "USDC"}
	if f.quoteCoin(m)["base"].In != 1 {
		t.Fatal("missing return wallet")
	}
	f.coinErr = map[string]string{"test": "failed"}
	if f.quoteCoin(m) != nil {
		t.Fatal("used failed refresh")
	}
	f.coinErr = nil
	f.coinsAt = time.Now().Add(-2 * coinRefresh)
	if f.quoteCoin(m) != nil {
		t.Fatal("used stale wallet")
	}
	m.Venue = "dex-base"
	m.Kind = "swap"
	m.Symbol = "not-usdc"
	if f.quoteCoin(m)["base"].Address != baseUSDC {
		t.Fatal("wrong quote contract")
	}
}
