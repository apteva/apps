# Ranked perpetual paper books

Use **Strategies → Hedges → New multi-leg strategy → Cross-sectional perpetuals**. Choose historical UTC dates or forward paper mode. Trading stores the book and its events in the project's hedge tables. Use the Hedges tab of either app to review positions, fees and closed trades. Run Monte Carlo from the completed historical book in Strategies. Trading shows the same saved report. There is no broker, order routing or real-money mode on this path.

The Strategies tool `strategy_hedge` accepts this example. Change the book name for a new run.

```json
{
  "action": "backtest",
  "book": "perp-example",
  "start": "2025-01-01",
  "end": "2025-04-01",
  "symbols": ["BTCUSDT","ETHUSDT","SOLUSDT","ADAUSDT","BNBUSDT","XRPUSDT"],
  "spec": {
    "capital": 10000, "gross": 1, "policy": "rank",
    "lookback_days": 14, "fee_bps": 6, "slippage_bps": 9,
    "ranking": {
      "long_count": 1, "short_count": 1,
      "funding_weight": -1, "momentum_weight": 0.5,
      "momentum_days": 14, "min_daily_quote": 10000000,
      "history_days": 28, "volatility_days": 0,
      "rebalance_days": 1, "delay_bars": 1,
      "short_min_bps": 0, "trend_filter": false,
      "exit_on_reversal": false
    }
  }
}
```

Trading's `hedge_paper` accepts the expanded spec. Replace the symbols array with one entry per symbol inside `spec.groups`, for example `{"name":"BTCUSDT","step":0.000001,"legs":[{"symbol":"BTCUSDT","kind":"perp","ratio":1,"multiplier":1}]}`. The example step is a simulated lot in underlying units. Contract multipliers convert lots to contracts. Use explicit groups to specify other rounding steps.

For a completed book, call `strategy_hedge` again with `{"action":"simulate","book":"perp-example","config":{"method":"block","paths":10000,"horizon":365,"block":14,"floor_pct":50,"drawdown_pct":25,"seed":42}}`. Each block preserves simultaneous price, funding and cost effects in the daily account returns. Resampling does not rerun orders or intraday margin checks.

## Rules

* Up to 100 distinct linear USDT perpetuals and 700,000 four-hour instrument observations per history including warmup. End dates are exclusive. Use finalized public candles and signed historical funding. An unavailable retired contract can use Binance monthly candle archives. Malformed input and gaps within a traded series fail the request.
* Require complete positive-volume observations across the history and signal windows, plus the seven-day minimum average daily quote volume. Each UTC midnight rank trailing cumulative funding and simple price return independently. Percentiles range from −1 to +1, with ties sharing an average rank. Multiply by the signal weights and add. Negative funding weight favors lower funding for longs. Set momentum weight to zero for pure carry.
* Take long slots from the highest scores and short slots from the lowest. Stable input order breaks ties. If there are too few eligible markets the next target is cash. A side can have zero slots. Long and short dollar targets depend on relative slot counts and can have different price risks. This strategy has directional and basis risk.
* Allocate gross exposure by slot. Nonzero volatility days apply inverse sample standard deviation of daily returns within each side, with a 1% daily volatility floor. Optional trend and minimum short funding checks leave rejected allocations in cash. A zero minimum disables the funding check. Between rebalances, the optional exit rule drops positions with a nonconfirming price trend or lost eligibility.
* Orders fill at the close 1–5 four-hour intervals later. The book settles funding on old positions first. It converts target weights to quantities at fill prices and charges fees and slippage on absolute turnover. A band in basis points of desired quantity suppresses small same-side trades. Exposure can drift between decisions. Count a closed trade on a flat exit or reversal, excluding size adjustments.
* Historical loss of a held price triggers an exit at the last observed close with a 10% notional penalty and ordinary fees. This approximates a missing settlement. Forward books wait on missing held prices. Paper margin is sampled every four hours and cannot model every intrabar loss.

## Regime filters

The optional `spec.regime` object works with rank, funding and static paper books. For example, the following condition targets cash following a benchmark decline of more than 10% over 14 days.

```json
{"days":14,"benchmark":"BTCUSDT","min_return_pct":-10,"off_scale":0}
```

Choose 2–120 days and at least one threshold. Limits are inclusive percentage points. Leave unused limits absent. Zero is a valid bound. All enabled limits must pass.

* `min_return_pct` and `max_return_pct` bound the benchmark's simple return over the full window. Choose a perpetual already in the book.
* `max_daily_vol_pct` limits the sample standard deviation of daily percentage returns on that benchmark. Volatility is measured per day.
* `min_breadth_pct` and `max_breadth_pct` limit the percentage of markets with a positive lookback return. Use `min_markets` to require coverage. Ranked books use eligible markets. Other books use the distinct perpetual legs. Missing benchmark observations or insufficient breadth coverage force a zero target.
* `off_scale` multiplies gross exposure outside the limits, from zero to less than one. The default is zero. Each change in scale triggers a new basket decision, overriding the normal cadence and size tolerance. A transition back to full exposure can therefore happen between scheduled rebalances. Decisions take effect after the normal delay. Funding settles on the old holdings before execution. Inspect the decision time, reason, readings and target multiplier under Hedges or in the event stream.

Forward ranked books start evaluating at the first midnight UTC on or after the first observation. Use currently available symbols for forward pricing. Retired symbols can have historical archives without any current quote. Starting a new book can change the phase of a multi-day schedule.

## Adjustable rotation

In Strategies open **Hedges → New multi-leg strategy → Ranked rotation**. Select the dates, symbols and budget. On either dashboard open the resulting book and choose **Adjust and copy rotation** to change the inputs. Use a unique book name. The copy has separate cash and history. Copies default to historical testing. Check forward paper explicitly to begin a new forward book. The two apps use the same Trading ranking and execution code for both modes.

The following object is an example of `spec.ranking.rotation` for a single ranked strategy. The market list, long and short counts, funding and momentum weights, fee rates, gross cap and fill delay are supplied separately as above. These settings are independent of any particular universe. They do not apply to multi-strategy allocation books.

```json
{
  "volume_weight": 0.75, "volume_days": 3, "base_days": 28,
  "average_days": 3, "liquidity_days": 7, "max_markets": 0,
  "benchmark": "ETHUSDT", "switch_days": 28, "switch_pct": 0,
  "above_long_pct": 75, "below_long_pct": 25,
  "risk_days": 14, "target_vol_pct": 100,
  "squeeze_bars": 6, "squeeze_pct": 20
}
```

* Add the weighted percentile of recent quote volume divided by total base-window quote volume. The windows end at the same completed midnight close. The recent window must be shorter than the base, up to 120 days. Zero volume weight disables this signal.
* Require average daily quote volume over 1–90 liquidity days, default seven. With a positive market cap, keep that many of the most liquid qualifying names before ranking. Set max_markets to zero for all. The benchmark can sit outside this subset but must be a perpetual in the book.
* A benchmark return strictly above the threshold selects above_long_pct, otherwise below_long_pct. The remaining percentage goes short. Missing benchmark coverage at the current decision targets cash. To retain slot-based sizing omit the benchmark and set all switch and side percentages to zero.
* At each scheduled decision, average 1–30 daily baskets, including the current close. Reconstruct previous baskets using their own histories, including before the start of the book. Each observation uses the same eligibility, signal and sizing logic. Removed names can roll off over the averaging window. With a positive market cap or volatility limit, recheck current eligibility after averaging. Apply the current regime scale and leave unused exposure in cash.
* To limit each asset's contribution during volatile markets set risk_days (2–90) and target_vol_pct (up to 1000). Multiply its net weight by the smaller of one and the limit divided by its annualized sample deviation of daily returns, using 365.25 days. The combined portfolio has no guaranteed volatility level. Set both to zero to disable.
* At each four-hour close compare the price to the lowest of the preceding squeeze_bars closes (1–180). A rise of at least squeeze_pct cancels queued shorts and targets an exit for existing shorts at the next observation. This check is independent of normal rebalance timing. The rolling check can unblock a market as the low expires. Set both to zero to disable. Gaps and intrabar moves can still cause losses.
* The state and event stream include rotation_decision with the last eligible count, benchmark move, long and short target fractions, and number of volatility reductions. short_blocks lists the instruments currently blocked. Targets can differ from marked positions before delayed fills.


## Custom scoring in Strategies 0.11.0

In a single ranked book, **Custom ranking expression** accepts a bounded rule expression. The form clears all three scoring weights when you supply an expression. In the API, set funding, momentum and any rotation volume weight to zero and put the expression in `spec.ranking.score_expr`. Higher values rank first.

```json
{"op":"cs_points","args":[{"metric":"feature","feature":"portfolio","field":"momentum"}]}
```

`cs_points` counts markets with a lower value and subtracts the number with a higher value. Ties have equal scores. Other portfolio fields are `funding_rate`, `quote_total`, `relative_volume` and `annual_vol_pct`. Configure rotation windows when using relative volume or annual volatility. Multi-strategy allocations use the scoring weights of each sleeve. Selection, risk controls and delayed fills still apply.
