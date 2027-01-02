package venuearb

import "math"

// decideMove runs one buy, move, sell round: buy on A while the gap pays for
// everything, send the coins at once, and sell on B whatever the price is when
// they arrive. Stopping still brings coins that were bought to their sale.
func decideMove(b *VenueBook, f VenueFrame, stopping bool) []VenueDecision {
	r := b.Spec.Routes[0]
	if b.Busy(r.Name) || len(b.Transit) > 0 {
		return nil
	}
	x, _ := ParseVenueMarket(r.A)
	y, _ := ParseVenueMarket(r.B)
	if _, held := b.Holds[r.Name]; held {
		if coins := b.Balances[x.Venue][x.Base]; coins > b.Spec.Lanes[0].FeeFlat && b.floor(coins) > 0 {
			return []VenueDecision{{Seq: f.Seq, Action: "transfer", Lane: 0, Amount: coins}}
		}
		if b.Spec.Execution != "" {
			snap, ok := b.Quote(f, r.B)
			if !ok || len(b.available(r.B, -1, snap.Bids)) == 0 {
				return nil
			}
		}
		return []VenueDecision{{Seq: f.Seq, Action: "close", Route: r.Name}}
	}
	if len(b.Spec.Lanes) > 1 && b.Stats.Trades > 0 {
		if l, cash := b.Spec.Lanes[1], b.Balances[y.Venue][y.Quote]; cash > 2*l.FeeFlat {
			return []VenueDecision{{Seq: f.Seq, Action: "transfer", Lane: 1, Amount: cash}}
		}
	}
	if stopping || b.Resume[r.Name].After(f.At) {
		return nil
	}
	if o, ok := MoveEdge(b, f, r); ok && o.Net > b.Spec.EntryBps {
		return []VenueDecision{{Seq: f.Seq, Action: "open", Route: r.Name, Dir: 1, Qty: o.Qty}}
	}
	return nil
}

// MoveEdge is what a round would earn if both prices stood still until the
// coins arrive. It picks the size that earns the most dollars.
func MoveEdge(b *VenueBook, f VenueFrame, r VenueRoute) (Opportunity, bool) {
	best, found := Opportunity{}, false
	for _, share := range []float64{1, 0.5, 0.25, 0.1} {
		x, y, ok := b.legs(f, r)
		if !ok {
			return best, false
		}
		if b.Spec.Execution != "" {
			x.s.Asks = b.available(r.A, 1, x.s.Asks)
			y.s.Bids = b.available(r.B, -1, y.s.Bids)
		}
		room := (1 + b.Spec.SlipBps/1e4) * 1.002
		want := math.Min(share*b.Spec.Notional/math.Max(x.mid, y.mid), b.Affordable(x.m, 1, x.s.Mid()*room, x.fee, false))
		qty := b.size(&x, &y, 1, want)
		if qty <= 0 {
			continue
		}
		if b.Spec.Execution != "" && (qty+1e-9 < b.floor(want) || qty <= b.Spec.Lanes[0].FeeFlat || x.value < 50 || x.value > qty*x.mid*1.006 || y.value < qty*y.mid*.994) {
			continue
		}
		base := x.value
		moving := b.Spec.Lanes[0].FeeFlat*y.mid + base*b.Spec.Lanes[0].FeeBps/1e4
		if len(b.Spec.Lanes) > 1 {
			moving += b.Spec.Lanes[1].FeeFlat*y.usd + y.value*b.Spec.Lanes[1].FeeBps/1e4
		}
		o := Opportunity{Route: r.Name, A: r.A, B: r.B, Policy: "move", Dir: 1, Qty: qty, USD: base,
			Gross: (y.mid/x.mid - 1) * 1e4, Fees: (x.value*x.fee + y.value*y.fee) / base * 1e4,
			Gas: (x.s.Gas + y.s.Gas) / base * 1e4, Transfer: moving / base * 1e4}
		executable := (y.value - x.value) / base * 1e4
		o.Impact = o.Gross - executable
		o.Net = executable - o.Fees - o.Gas - o.Transfer
		if b.Spec.Execution != "" && (o.Net <= b.Spec.EntryBps || o.Net*o.USD/1e4 < b.Spec.MinEdgeUSD) {
			continue
		}
		if !found || o.Net*o.USD > best.Net*best.USD {
			best, found = o, true
		}
	}
	return best, found
}
