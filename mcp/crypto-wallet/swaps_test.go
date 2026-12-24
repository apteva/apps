package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"math/big"
	"strings"
	"testing"
	"time"
)

// pool answers quotes at $3,000 per ETH and reports the stored allowance.
func (h *harness) pool() {
	h.app.receiptPoll = time.Millisecond
	h.chain.call = func(_ [20]byte, data []byte) ([]byte, error) {
		if bytes.Equal(data[:4], selAllowance) {
			return make([]byte, 32), nil
		}
		if !bytes.Equal(data[:4], selQuoteSingle) || new(big.Int).SetBytes(data[100:132]).Int64() != 3000 {
			return nil, &rpcCallError{Method: "eth_call", Message: "execution reverted"}
		}
		in := new(big.Int).SetBytes(data[68:100])
		weth := swapChains["base-sepolia"].WETH
		out := new(big.Int)
		if bytes.Equal(data[16:36], weth[:]) {
			out.Div(out.Mul(in, big.NewInt(3000)), big.NewInt(1_000_000_000_000))
		} else {
			out.Div(out.Mul(in, big.NewInt(1_000_000_000_000)), big.NewInt(3000))
		}
		return word(out.Bytes()), nil
	}
}
func (h *harness) enableSwaps(w *Wallet, on bool) {
	h.t.Helper()
	p := defaultPolicy()
	p.Tokens, p.SwapsEnabled = []string{"USDC", "ETH"}, on
	if _, err := h.app.setPolicy(w.ID, p, 7); err != nil {
		h.t.Fatal(err)
	}
}
func (h *harness) swap(w *Wallet, token, amount string) *Proposal {
	h.t.Helper()
	p, err := h.app.proposeSwap(context.Background(), swapRequest{WalletID: w.ID, TokenIn: token, Amount: amount, Caller: transferRequest{AgentID: 42}})
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

func TestSwapsAreOffAndAlwaysNeedAPerson(t *testing.T) {
	h := newHarness(t)
	w := h.wallet()
	h.pool()
	if p := h.swap(w, "USDC", "1"); p.State != "refused" || p.RefusalRule != "swaps_disabled" {
		t.Fatalf("default wallet: %s %s", p.State, p.RefusalRule)
	}
	h.enableSwaps(w, true)
	p := h.swap(w, "ETH", "0.001") // $3, far below the $25 approval threshold
	if p.State != "pending_approval" || p.Kind != "swap" || p.OutMinimum != "2.985" {
		t.Fatalf("%+v", p)
	}
	if _, err := h.app.toolProposalDecide(agentCtx(9, "x"), nil, map[string]any{"proposal_id": float64(p.ID), "decision": "approve"}); err == nil {
		t.Fatal("an agent approved a swap")
	}
	if len(h.chain.sent) != 0 {
		t.Fatal("something was sent without a person")
	}
	got, err := h.app.decideProposal(context.Background(), p.ID, true, "user:7", "panel", "", 7, 0)
	if err != nil || got.State != "sent" || len(h.chain.sent) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	raw := hex.EncodeToString(h.chain.sent[0])
	if !strings.Contains(raw, strings.ToLower(w.Address[2:])) || !strings.Contains(raw, hex.EncodeToString(word(big.NewInt(2_985_000).Bytes()))) {
		t.Fatal("the wallet or the approved minimum is missing from the calldata")
	}
}

func TestUSDCSwapApprovesExactAmountFirst(t *testing.T) {
	h := newHarness(t)
	w := h.wallet()
	h.pool()
	h.enableSwaps(w, true)
	p := h.swap(w, "USDC", "30")
	done := make(chan struct{})
	go func() { // mine the approval once it appears
		defer close(done)
		for range 2000 {
			h.chain.mu.Lock()
			if len(h.chain.sent) == 1 {
				h.chain.receipts["0x"+hex.EncodeToString(keccak256(h.chain.sent[0]))] = &txReceipt{Status: 1}
				h.chain.mu.Unlock()
				return
			}
			h.chain.mu.Unlock()
			time.Sleep(time.Millisecond)
		}
	}()
	got, err := h.app.decideProposal(context.Background(), p.ID, true, "user:7", "panel", "", 7, 0)
	<-done
	if err != nil || got.State != "sent" || len(h.chain.sent) != 2 || got.Nonce != 1 {
		t.Fatalf("%+v sent=%d %v", got, len(h.chain.sent), err)
	}
	if !bytes.Contains(h.chain.sent[0], abiCall(selApprove, mustSlice(swapChains["base-sepolia"].Router), big.NewInt(30_000_000).Bytes())) {
		t.Fatal("approval is not for exactly 30 USDC to the router")
	}
}
func mustSlice(a [20]byte) []byte { return a[:] }

func TestSwapApprovalRechecks(t *testing.T) {
	h := newHarness(t)
	w := h.wallet()
	h.pool()
	h.enableSwaps(w, true)
	decide := func(p *Proposal) *Proposal {
		got, err := h.app.decideProposal(context.Background(), p.ID, true, "user:7", "panel", "", 7, 0)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	old := h.swap(w, "ETH", "0.001")
	h.clock = h.clock.Add(16 * time.Minute)
	if got := decide(old); got.RefusalRule != "quote_expired" {
		t.Fatal(got.State, got.RefusalRule)
	}
	p := h.swap(w, "ETH", "0.001")
	h.enableSwaps(w, false)
	if got := decide(p); got.RefusalRule != "swaps_disabled" {
		t.Fatal(got.State, got.RefusalRule)
	}
	h.enableSwaps(w, true)
	if p := h.swap(w, "ETH", "0.05"); p.RefusalRule != "per_transfer_cap" { // $150 over the $100 cap
		t.Fatal(p.State, p.RefusalRule)
	}
	p = h.swap(w, "ETH", "0.03")
	if _, err := h.app.setFrozen(w.ID, true, "stop", "user:7"); err != nil {
		t.Fatal(err)
	}
	if got := decide(p); got.RefusalRule != "frozen" || len(h.chain.sent) != 0 {
		t.Fatal(got.State, got.RefusalRule)
	}
}

func TestSwapRefusesABadPoolPrice(t *testing.T) {
	h := newHarness(t)
	h.pool()
	h.app.prices = fixedPrices{ethUSD: 3100} // the pool pays 3.2% less
	h.app.clients["base"] = h.chain
	if _, err := h.app.quoteSwap(context.Background(), chains["base"], "ETH", "0.01", 0); err == nil || !strings.Contains(err.Error(), "below the market price") {
		t.Fatal(err)
	}
	if _, err := h.app.quoteSwap(context.Background(), chains["base-sepolia"], "ETH", "0.01", 500); err == nil {
		t.Fatal("5% slippage accepted")
	}
}

func TestSwapContractsMatchOnChain(t *testing.T) {
	liveOnly(t)
	for slug, sc := range swapChains {
		c := newRPCClient(chains[slug].DefaultRPC)
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		for _, sel := range []string{"factory()", "WETH9()"} {
			s := keccak256([]byte(sel))[:4]
			a, e1 := c.Call(ctx, sc.Router, s)
			b, e2 := c.Call(ctx, sc.Quoter, s)
			if e1 != nil || e2 != nil || len(a) != 32 || !bytes.Equal(a, b) {
				t.Fatalf("%s %s: router %x quoter %x %v %v", slug, sel, a, b, e1, e2)
			}
			if sel == "WETH9()" && !bytes.Equal(a[12:], sc.WETH[:]) {
				t.Fatalf("%s WETH %x", slug, a)
			}
		}
	}
}

// Runs the real router on Base in a read-only call, in both directions. The
// sender's USDC balance and allowance exist only inside the simulation.
func TestSwapCalldataRunsOnTheRealRouter(t *testing.T) {
	liveOnly(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	a := newApp()
	chain, sc := chains["base"], swapChains["base"]
	c := newRPCClient(chain.DefaultRPC)
	from := mustAddress(alice)
	usdc := mustAddress(chain.Tokens["USDC"].Contract)
	slot := func(key []byte, base []byte) string { return "0x" + hex.EncodeToString(keccak256(word(key), base)) }
	big1 := "0x" + hex.EncodeToString(word(big.NewInt(1_000_000_000).Bytes()))
	allowances := keccak256(word(from[:]), word([]byte{10}))
	override := map[string]any{
		hexAddr(from): map[string]any{"balance": "0xde0b6b3a7640000"},
		hexAddr(usdc): map[string]any{"stateDiff": map[string]any{slot(from[:], word([]byte{9})): big1, slot(sc.Router[:], allowances): big1}},
	}
	for _, x := range []struct{ token, amount string }{{"ETH", "0.01"}, {"USDC", "25"}} {
		q, err := a.quoteSwap(ctx, chain, x.token, x.amount, 100)
		if err != nil {
			t.Fatal(err)
		}
		in, out, value := sc.WETH, usdc, q.in
		if x.token == "USDC" {
			in, out, value = usdc, sc.WETH, new(big.Int)
		}
		run := func(min *big.Int) (string, error) {
			data := swapCalldata(sc, in, out, from, q.FeeTier, q.in, min, x.token == "USDC", time.Now().Add(time.Hour))
			var res string
			return res, c.call(ctx, "eth_call", []any{map[string]any{"from": hexAddr(from), "to": hexAddr(sc.Router), "value": hexBig(value), "data": "0x" + hex.EncodeToString(data)}, "latest", override}, &res)
		}
		if _, err := run(q.min); err != nil {
			t.Fatalf("%s: router rejected the swap: %v", x.token, err)
		}
		if _, err := run(new(big.Int).Mul(q.out, big.NewInt(2))); err == nil {
			t.Fatalf("%s: router ignored the minimum output", x.token)
		}
		t.Logf("%s %s -> %s %s (minimum %s), pool fee %d", q.AmountIn, q.TokenIn, q.Expected, q.TokenOut, q.Minimum, q.FeeTier)
	}
}
