# Multi-strategy paper portfolios

Strategies computes the sleeve signals, risk budgets and net targets. Trading handles pricing, execution and accounting.

In **Strategies → Hedges**, select **Multi-strategy perpetuals**. Provide two to eight independently named ranking strategies. Choose historical dates or start a separate forward paper account. The same account appears under **Trading → Hedges**, including its last target, portfolio risk estimate and strategy weights. After a historical test finishes, run the linked Monte Carlo simulation in Strategies. The paper engine has no broker or order routing path.

Example for the Strategies tool `strategy_hedge`

```json
{
 "action":"backtest", "book":"mix-example", "start":"2024-01-01", "end":"2025-01-01",
 "symbols":["BTCUSDT","ETHUSDT","SOLUSDT","XRPUSDT","BNBUSDT","ADAUSDT"],
 "spec":{
  "capital":10000, "gross":1, "policy":"rank", "lookback_days":14,
  "fee_bps":6, "slippage_bps":9,
  "ranking":{"long_count":1,"short_count":1,"history_days":28,"min_daily_quote":10000000,
   "rebalance_days":3,"volatility_days":14,"delay_bars":1},
  "allocation":{
   "method":"inverse_vol","risk_days":30,"max_weight":0.5,"target_vol_pct":20,
   "sleeves":[
    {"name":"Carry","budget":1,"funding_weight":-1,"momentum_weight":0,"momentum_days":14},
    {"name":"Trend","budget":1,"funding_weight":0,"momentum_weight":1,"momentum_days":28,"direction":"trend"},
    {"name":"Reversion","budget":1,"funding_weight":0,"momentum_weight":-1,"momentum_days":3,"direction":"reversal"}
   ]
  },
  "regime":{"days":14,"benchmark":"BTCUSDT","min_return_pct":-10,"off_scale":0}
 }
}
```

Trading accepts the expanded `spec.groups` representation described in [Ranked paper portfolios](RANKING.md). All strategies share the universe, eligibility, number of slots, funding window, per-instrument sizing, settlement clock and execution delay. They use the longest required history. Keep band, signal weights and individual exits out of the shared ranking settings. Each strategy has its own signal weights and momentum window. Names identify strategies and do not determine their behavior. The optional direction test accepts either direction by default. Trend requires price changes in the direction of the position. Reversal requires the opposite.

## Allocation decisions

* Each strategy runs a separate reference simulation at 1× gross, before the portfolio regime filter. Reference accounts continue to update when their real allocation is zero. They use the same pricing, funding, trading costs and delay. They never send orders. A failed reference simulation stops the update.
* Until a complete risk window exists, the allocator uses relative budgets subject to the weight cap. Windows range from 5 to 180 daily returns. Only completed returns as of the UTC decision close enter a decision. A forward resume starts a new risk window.
* With `fixed`, weights follow relative budgets. With `inverse_vol`, divide each budget by the strategy's annualized sample volatility using a 5% volatility floor. Optional `min_strategy_return_pct` excludes strategies below a compounded net return threshold over the same window. Zero excludes losing strategies and omitting the field disables the threshold.
* Normalize positive budgets and redistribute amounts above `max_weight` among eligible strategies. If remaining capacity is insufficient, unused budget stays in cash. Volatility of the weighted daily return series includes co-movement. An optional positive `target_vol_pct` reduces total sizing when this estimate exceeds the annual target. It cannot guarantee realized risk or increase leverage. A value of zero disables the target.
* Combine signed targets per market, multiply by gross, risk and regime factors, and round to lots at the delayed fill. Opposite orders cancel. The portfolio pays costs once on the net change. The latest decision shows the pre-scaling weights and gross target after offsets. Realized exposure can drift. The decision remains visible after final liquidation for inspection.
* A completed book can be simulated with `{"action":"simulate","book":"mix-example","config":{"method":"block","paths":10000,"block":14,"horizon":365,"seed":42,"drawdown_pct":25,"floor_pct":50}}`. Each sampled day contains the whole account's net return. This does not recalculate decisions under new market histories. Frequencies are conditional on the observed period.
