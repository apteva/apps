package main

import (
	"fmt"
	"math"
	"sort"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type ratePoint struct {
	at   time.Time
	rate float64
}
type rateBook map[[2]string][]ratePoint

// Load once per report. An inverse quote can be newer than a direct quote.
func loadRates(ctx *sdk.AppCtx) (rateBook, error) {
	rows, err := ctx.AppDB().Query("SELECT base,quote,as_of,rate FROM fx_rates ORDER BY as_of")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	book := rateBook{}
	for rows.Next() {
		var a, b, s string
		var r float64
		if err := rows.Scan(&a, &b, &s, &r); err != nil {
			return nil, err
		}
		at, err := parseFlexibleTime(s)
		if err != nil || r <= 0 || math.IsNaN(r) || math.IsInf(r, 0) {
			continue
		}
		key := [2]string{a, b}
		book[key] = append(book[key], ratePoint{at, r})
	}
	for _, p := range book {
		sort.SliceStable(p, func(i, j int) bool { return p[i].at.Before(p[j].at) })
	}
	return book, rows.Err()
}
func (book rateBook) convert(amount int64, from, to string, at time.Time) (int64, error) {
	if from == to || amount == 0 {
		return amount, nil
	}
	var best ratePoint
	for i, key := range [][2]string{{from, to}, {to, from}} {
		p := book[key]
		n := sort.Search(len(p), func(i int) bool { return p[i].at.After(at) })
		if n > 0 && p[n-1].at.After(best.at) {
			best = p[n-1]
			if i == 1 {
				best.rate = 1 / best.rate
			}
		}
	}
	if best.rate == 0 {
		return 0, fmt.Errorf("missing exchange rate %s/%s on %s", from, to, at.Format("2006-01-02"))
	}
	return int64(math.Round(float64(amount) * best.rate)), nil
}

type valuation struct {
	cash, holdings, total int64
	missing               []int64
}

func (a *historyAccount) valueAt(book rateBook, at time.Time, base string) (valuation, error) {
	v := valuation{}
	if at.Before(a.started) {
		return v, nil
	}
	v.cash = a.opening + int64(historySum(a.cash, at))
	for _, h := range a.holdings {
		qty := h.baseline + historySum(h.quantityChanges, at)
		if qty <= 1e-9 {
			continue
		}
		price := lastHistoryPrice(h.storedPrices, at)
		currency := h.quoteCurrency
		// Trades are recorded in the account currency, unlike instrument quotes.
		if trade := lastHistoryPrice(h.tradePrices, at); trade.at.After(price.at) {
			price = trade
			currency = a.currency
		}
		if price.at.IsZero() {
			v.missing = append(v.missing, h.instrumentID)
			continue
		}
		value, err := book.convert(int64(math.Round(qty*float64(price.value))), currency, a.currency, at)
		if err != nil {
			return v, err
		}
		v.holdings += value
	}
	var err error
	v.total, err = book.convert(v.cash+v.holdings, a.currency, base, at)
	return v, err
}

func validateCurrency(currency string) error {
	if len(currency) != 3 {
		return fmt.Errorf("three-letter currency required")
	}
	for _, ch := range currency {
		if ch < 'A' || ch > 'Z' {
			return fmt.Errorf("invalid currency")
		}
	}
	if _, err := enableMinor("0", currency); err != nil {
		return fmt.Errorf("unsupported currency scale for %s", currency)
	}
	return nil
}
