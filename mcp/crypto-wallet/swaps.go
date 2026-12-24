package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// Swaps exchange ETH and USDC inside one wallet through Uniswap v3.
//
// The limits are structural, not advisory:
//   - calldata is built here from a fixed router, fixed tokens and a fixed
//     recipient (the wallet itself); no caller can supply any of them
//   - every swap waits for a person in the panel, whatever its size
//   - the minimum output a person approved is the one the router enforces
//   - USDC is approved for the exact amount, never without limit

type swapInfo struct {
	Router [20]byte // SwapRouter02
	Quoter [20]byte // QuoterV2
	WETH   [20]byte
	Fees   []int64 // pool fee tiers to compare, in hundredths of a basis point
}

func mustAddress(s string) [20]byte {
	a, err := parseAddress(s)
	if err != nil {
		panic(s + ": " + err.Error())
	}
	return a
}

// Uniswap's published deployments. TestSwapContractsMatchOnChain checks that
// router and quoter share one factory and one WETH on each chain.
var swapChains = map[string]swapInfo{
	"base": {
		Router: mustAddress("0x2626664c2603336E57B271c5C0b26F421741e481"),
		Quoter: mustAddress("0x3d4e44Eb1374240CE5F1B871ab261CD16335B76a"),
		WETH:   mustAddress("0x4200000000000000000000000000000000000006"),
		Fees:   []int64{100, 500, 3000},
	},
	"base-sepolia": {
		Router: mustAddress("0x94cC0AaC535CCDB3C01d6787D6413C739ae12bc4"),
		Quoter: mustAddress("0xC5290058841028F1614F3A6F0F5816cAd0df5E27"),
		WETH:   mustAddress("0x4200000000000000000000000000000000000006"),
		Fees:   []int64{500, 3000, 10000},
	},
}

const (
	swapExpiry        = 15 * time.Minute
	defaultSlipBps    = 50
	maxSlipBps        = 100
	maxDeviationBps   = 200 // pool price against the independent USD price
	swapGasReserveWei = 100_000_000_000_000
)

var (
	selApprove     = keccak256([]byte("approve(address,uint256)"))[:4]
	selAllowance   = keccak256([]byte("allowance(address,address)"))[:4]
	selQuoteSingle = keccak256([]byte("quoteExactInputSingle((address,address,uint256,uint24,uint160))"))[:4]
	selInputSingle = keccak256([]byte("exactInputSingle((address,address,uint24,address,uint256,uint256,uint160))"))[:4]
	selUnwrap      = keccak256([]byte("unwrapWETH9(uint256,address)"))[:4]
	selMulticall   = keccak256([]byte("multicall(uint256,bytes[])"))[:4]
)

func abiCall(selector []byte, words ...[]byte) []byte {
	out := append([]byte{}, selector...)
	for _, w := range words {
		out = append(out, word(w)...)
	}
	return out
}
func bigWord(n int64) []byte { return big.NewInt(n).Bytes() }

// swapCalldata encodes multicall(deadline, [exactInputSingle, unwrap?]). For
// USDC to ETH the router receives WETH first, then unwraps it to the wallet.
func swapCalldata(sc swapInfo, tokenIn, tokenOut, wallet [20]byte, fee int64, amountIn, minOut *big.Int, toETH bool, deadline time.Time) []byte {
	recipient := wallet[:]
	if toETH {
		recipient = []byte{2} // SwapRouter02's constant for "this router"
	}
	calls := [][]byte{abiCall(selInputSingle, tokenIn[:], tokenOut[:], bigWord(fee), recipient, amountIn.Bytes(), minOut.Bytes(), nil)}
	if toETH {
		calls = append(calls, abiCall(selUnwrap, minOut.Bytes(), wallet[:]))
	}
	out := abiCall(selMulticall, bigWord(deadline.Unix()), bigWord(64), bigWord(int64(len(calls))))
	offset := int64(32 * len(calls))
	var tail []byte
	for _, c := range calls {
		out = append(out, word(bigWord(offset+int64(len(tail))))...)
		tail = append(tail, word(bigWord(int64(len(c))))...)
		tail = append(tail, c...)
		if pad := len(c) % 32; pad != 0 {
			tail = append(tail, make([]byte, 32-pad)...)
		}
	}
	return append(out, tail...)
}

type swapQuote struct {
	TokenIn   string `json:"token_in"`
	TokenOut  string `json:"token_out"`
	AmountIn  string `json:"amount_in"`
	Expected  string `json:"expected_out"`
	Minimum   string `json:"minimum_out"`
	SlipBps   int64  `json:"slippage_bps"`
	FeeTier   int64  `json:"pool_fee"`
	USDMicros int64  `json:"usd_micros"`

	in, out, min *big.Int
}

// quoteSwap asks each pool tier what it would pay and keeps the best.
func (a *App) quoteSwap(ctx context.Context, chain *chainInfo, tokenIn, amount string, slip int64) (*swapQuote, error) {
	sc, ok := swapChains[chain.Slug]
	if !ok {
		return nil, fmt.Errorf("swaps are not supported on %s", chain.Name)
	}
	if slip == 0 {
		slip = defaultSlipBps
	}
	if slip < 1 || slip > maxSlipBps {
		return nil, fmt.Errorf("slippage_bps must be 1 to %d", maxSlipBps)
	}
	in, err := chain.token(tokenIn)
	if err != nil {
		return nil, err
	}
	other := "USDC"
	if in.Symbol == "USDC" {
		other = "ETH"
	}
	out, err := chain.token(other)
	if err != nil {
		return nil, err
	}
	units, err := parseUnits(amount, in.Decimals)
	if err != nil {
		return nil, err
	}
	addr := func(t tokenInfo) [20]byte {
		if t.Contract == "" {
			return sc.WETH
		}
		return mustAddress(t.Contract)
	}
	client := a.client(chain)
	var best *big.Int
	var tier int64
	var last error
	for _, fee := range sc.Fees {
		x, y := addr(in), addr(out)
		raw, err := client.Call(ctx, sc.Quoter, abiCall(selQuoteSingle, x[:], y[:], units.Bytes(), bigWord(fee), nil))
		if err != nil {
			last = err // most tiers simply have no pool
			continue
		}
		if len(raw) < 32 {
			continue
		}
		if got := new(big.Int).SetBytes(raw[:32]); got.Sign() > 0 && (best == nil || got.Cmp(best) > 0) {
			best, tier = got, fee
		}
	}
	if best == nil {
		if last != nil {
			return nil, fmt.Errorf("no pool could quote this swap: %w", last)
		}
		return nil, errors.New("no pool could quote this swap")
	}
	min := new(big.Int).Div(new(big.Int).Mul(best, big.NewInt(10_000-slip)), big.NewInt(10_000))
	if min.Sign() <= 0 {
		return nil, errors.New("amount is too small to swap")
	}
	value, err := a.prices.USDMicros(ctx, in.Symbol, units, in.Decimals)
	if err != nil {
		return nil, fmt.Errorf("cannot value the swap in USD, so it cannot be checked against the caps: %w", err)
	}
	if !chain.Testnet { // test-network pools have no meaningful price
		back, err := a.prices.USDMicros(ctx, out.Symbol, best, out.Decimals)
		if err != nil {
			return nil, fmt.Errorf("cannot check the pool price: %w", err)
		}
		if back < value-value*maxDeviationBps/10_000 {
			return nil, fmt.Errorf("the pool pays %s for %s of %s, more than %d%% below the market price; no swap was proposed", usd(back), usd(value), in.Symbol, maxDeviationBps/100)
		}
	}
	return &swapQuote{TokenIn: in.Symbol, TokenOut: out.Symbol, AmountIn: formatUnits(units, in.Decimals), Expected: formatUnits(best, out.Decimals),
		Minimum: formatUnits(min, out.Decimals), SlipBps: slip, FeeTier: tier, USDMicros: value, in: units, out: best, min: min}, nil
}

// evaluateSwap has no "execute" outcome before approval: size never waives it.
func evaluateSwap(in evalInput, out string) verdict {
	if in.Frozen {
		return refused("frozen", "the wallet is frozen; a person must unfreeze it in the panel")
	}
	if !in.Policy.SwapsEnabled {
		return refused("swaps_disabled", "swaps are off for this wallet; only a person can turn them on in the panel")
	}
	for _, t := range []string{in.Token, out} {
		if !in.Policy.allowsToken(t) {
			return refused("token_not_allowed", fmt.Sprintf("%s is not allowed by this wallet's policy", strings.ToUpper(t)))
		}
	}
	return evaluateCaps(in, true)
}

type swapRequest struct {
	WalletID int64
	TokenIn  string
	Amount   string
	SlipBps  int64
	Memo     string
	Caller   transferRequest // identity and tool call only
}

func (a *App) proposeSwap(ctx context.Context, req swapRequest) (*Proposal, error) {
	if req.Caller.ToolCallID != "" {
		if p, err := scanProposal(a.db.QueryRow(`SELECT `+proposalCols+` FROM proposals WHERE tool_call_id = ?`, req.Caller.ToolCallID)); err == nil {
			return p, nil
		}
	}
	w, err := getWallet(a.db, req.WalletID)
	if err != nil {
		return nil, err
	}
	chain, err := chainBySlug(w.Chain)
	if err != nil {
		return nil, err
	}
	q, err := a.quoteSwap(ctx, chain, req.TokenIn, req.Amount, req.SlipBps)
	if err != nil {
		return nil, err
	}
	l := a.walletLock(w.ID)
	l.Lock()
	defer l.Unlock()
	now := a.now()
	var p *Proposal
	err = a.withTx(func(tx *sql.Tx) error {
		in, err := evalState(tx, w.ID, now)
		if err != nil {
			return err
		}
		in.Token, in.USDMicros = q.TokenIn, q.USDMicros
		v := evaluateSwap(in, q.TokenOut)
		state := "refused"
		if v.Outcome == "needs_approval" {
			state = "pending_approval"
		}
		router := swapChains[chain.Slug].Router
		res, err := tx.Exec(`INSERT INTO proposals (wallet_id, agent_id, caller_app, tool_call_id, kind, token, to_address, amount_base,
			amount_display, usd_micros, memo, state, refusal_rule, refusal_detail, out_token, out_quote_base, out_min_base, pool_fee, expires_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, 'swap', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			w.ID, req.Caller.AgentID, req.Caller.CallerApp, req.Caller.ToolCallID, q.TokenIn, checksumAddress(router), q.in.String(), q.AmountIn,
			q.USDMicros, clip(req.Memo, 500), state, v.Rule, v.Detail, q.TokenOut, q.out.String(), q.min.String(), q.FeeTier, ts(now.Add(swapExpiry)), ts(now), ts(now))
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		if err := appendLedger(tx, w.ID, "swap.proposed", req.Caller.actor(), id, map[string]any{"quote": q, "outcome": v.Outcome, "rule": v.Rule, "detail": v.Detail, "memo": req.Memo}, now); err != nil {
			return err
		}
		p, err = getProposal(tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	if p.State == "pending_approval" {
		a.emit("crypto_wallet.approval.requested", map[string]any{
			"kind": "swap", "wallet_id": w.ID, "proposal_id": p.ID, "token": p.Token, "amount": p.Amount,
			"usd": usd(p.USDMicros), "out_token": p.OutToken, "minimum_out": p.OutMinimum, "memo": p.Memo, "requested_by": requester(p),
		})
	}
	return p, nil
}

// sendSwap approves the exact USDC amount if needed, then swaps.
func (a *App) sendSwap(ctx context.Context, w *Wallet, chain *chainInfo, p *Proposal) (string, int64, error) {
	notSent := func(e error) (string, int64, error) { return "", -1, fmt.Errorf("%w: %v", errNotSent, e) }
	sc, ok := swapChains[chain.Slug]
	if !ok || p.ToAddress != checksumAddress(sc.Router) {
		return notSent(errors.New("unknown swap router"))
	}
	in, err := chain.token(p.Token)
	if err != nil {
		return notSent(err)
	}
	out, err := chain.token(p.OutToken)
	if err != nil {
		return notSent(err)
	}
	owner, err := parseAddress(w.Address)
	if err != nil {
		return notSent(err)
	}
	amount, ok1 := parseBigDec(p.AmountBase)
	min, ok2 := parseBigDec(p.OutMinBase)
	if !ok1 || !ok2 || amount.Sign() <= 0 || min.Sign() <= 0 {
		return notSent(errors.New("invalid stored swap"))
	}
	client := a.client(chain)
	value, tokenIn, tokenOut := new(big.Int), sc.WETH, sc.WETH
	if in.Contract == "" {
		value, tokenOut = amount, mustAddress(out.Contract)
		// Leave something to pay for the network: a wallet emptied of ETH
		// could not send anything again.
		have, err := client.Balance(ctx, owner)
		if err != nil {
			return notSent(err)
		}
		if have.Cmp(new(big.Int).Add(amount, big.NewInt(swapGasReserveWei))) < 0 {
			return notSent(errors.New("not enough ETH left to pay network fees"))
		}
	} else {
		tokenIn = mustAddress(in.Contract)
		raw, err := client.Call(ctx, tokenIn, abiCall(selAllowance, owner[:], sc.Router[:]))
		if err != nil {
			return notSent(err)
		}
		if new(big.Int).SetBytes(raw).Cmp(amount) != 0 {
			if err := a.approveExact(ctx, w, chain, p, tokenIn, sc.Router, amount); err != nil {
				return notSent(err)
			}
		}
	}
	data := swapCalldata(sc, tokenIn, tokenOut, owner, p.PoolFee, amount, min, out.Contract == "", parseTS(p.ExpiresAt).Add(5*time.Minute))
	return a.signCall(ctx, w, chain, sc.Router, value, data, "gas estimate failed; the price may have moved below the approved minimum")
}

func (a *App) approveExact(ctx context.Context, w *Wallet, chain *chainInfo, p *Proposal, token, router [20]byte, amount *big.Int) error {
	hash, nonce, err := a.signCall(ctx, w, chain, token, new(big.Int), abiCall(selApprove, router[:], amount.Bytes()), "token approval failed")
	if err != nil {
		return fmt.Errorf("token approval: %w", err)
	}
	if err := appendLedger(a.db, w.ID, "swap.token_approved", "system", p.ID, map[string]any{"tx_hash": hash, "nonce": nonce, "token": p.Token, "amount": p.Amount}, a.now()); err != nil {
		return err
	}
	client := a.client(chain)
	for {
		if rc, err := client.Receipt(ctx, hash); err == nil && rc != nil {
			if rc.Status != 1 {
				return errors.New("token approval reverted")
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("token approval was not confirmed in time; nothing was swapped")
		case <-time.After(a.receiptPoll):
		}
	}
}

func (c *rpcClient) Call(ctx context.Context, to [20]byte, data []byte) ([]byte, error) {
	var s string
	if err := c.call(ctx, "eth_call", []any{map[string]any{"to": hexAddr(to), "data": "0x" + hex.EncodeToString(data)}, "latest"}, &s); err != nil {
		return nil, err
	}
	return hex.DecodeString(strings.TrimPrefix(s, "0x"))
}
