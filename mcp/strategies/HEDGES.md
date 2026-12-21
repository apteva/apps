# Funded multi-leg strategies

[Paper transfer guide](../trading/PAPER_TRANSFER.md)

Check transferred rule programs, expected market coverage, pending targets and overdue observations with the read-only strategy_hedge health action. Requires Trading 0.29.0 or later.

## Existing paper books

Upgrade Trading to 0.29.0 first and Strategies to 0.13.0 in the same project. Keep both running. Strategies discovers active and queued books by their existing identifiers. There is no import or new starting balance. A paused book stays paused. Inspect the same book under Hedges in either app.

Strategies computes the warmup and evaluates rules, rankings, filters, allocation and exit conditions. Trading supplies the observations and checks the resulting targets against its own market snapshot. Strategies forecasts execution using the same execution code as Trading so that later decisions can account for fills. Only Trading commits positions, funding, fees and balances. Neither app can route these paper targets to a broker.

If either service stops before commit, the last saved revision remains authoritative. Restart both to continue. A failed historical book can be retried after correcting a feed problem. Forward books catch up in batches of up to a week. A digest mismatch blocks the entire update. Check that the releases are compatible before retrying.


See [multi-strategy allocation](../trading/ALLOCATION.md) for combined portfolios and [ranked portfolios and market regimes](../trading/RANKING.md) for cross-sectional selection and optional exposure filters across all paper basket policies.

Choose **Hedges** to test a basket on public spot, perpetual and funding data. Use the same settings for a separate, explicitly started forward paper account. See [Trading's model, risks and group format](../trading/HEDGES.md). The regular spot and single-futures assignments are unchanged.

Example for strategy_hedge

```json
{"action":"backtest","book":"rotation-paper","symbols":["BTCUSDT","ETHUSDT"],"start":"2025-01-01","end":"2026-01-01","spec":{"capital":10000,"gross":1,"policy":"funding","top":1,"lookback_days":14,"min_bps":0,"band_bps":500,"fee_bps":6,"slippage_bps":4,"initial_margin":0.2,"maintenance_margin":0.08}}
```

Each symbol expands to a long spot and short perpetual pair in matched base quantities, with a simulated base lot of 0.000001. For custom ratios, multipliers or rounding use spec.groups in place of symbols. A positive trailing score can still lead to negative funding on the next settlement.

Poll get with the book name. After completion, simulate on the book. Daily equity changes retain all legs, funding, costs, exits and inactive days. The circular block method samples consecutive UTC days with replacement. It cannot infer unobserved crises or rerun intraday margin calls. The latest report is attached to the captured book hash in Trading. Save the returned report separately to keep earlier runs. Percentiles use percentage points. loss, gain_50, breach and ruin are fractions. gain_50 measures the fraction ending at least 50% up at the selected horizon.

```json
{"action":"simulate","book":"rotation-paper","config":{"method":"block","paths":10000,"seed":42,"horizon":365,"block":14,"drawdown_pct":10,"floor_pct":50}}
```

## Explicit funding in rule tapes

The general event simulator also accepts contract.funding for configured linear contracts. Provide a unique symbol/time pair, source, synchronous event and availability timestamps, positive settlement mark and signed fractional rate. The event posts to cash and realized P&L before any fills at that timestamp. Do not mix rate features with settlement events. A feature by itself never transfers cash. Use block sampling for funded runs. Custom rule tapes require explicit funding history and do not have the dedicated book's liquidation checks.

```json
{"id":"settle-1","type":"contract.funding","symbol":"EXAMPLEPERP","source":"example","event_time":"2025-01-01T08:00:00Z","available_at":"2025-01-01T08:00:00Z","data":{"mark":100,"rate":0.0001}}
```

### Configurable rotation

Select **Hedges → New multi-leg strategy → Ranked rotation**. Set the market list, scoring weights, exposure switch, target averaging and optional concentration, volatility and short protection controls. Adjust and copy a book in either app to rerun it without changing its prior record. A copied book defaults to a backtest. The strategy_hedge tool accepts the same settings inside spec.ranking.rotation. Trading validates and executes the submitted rule. Strategies runs block Monte Carlo on the resulting daily returns and saves the report on that exact history. See the [complete parameter guide](../trading/RANKING.md#adjustable-rotation).

### Python programs

Open **Strategies → Python** to save and compare paper programs. See the [runtime and validation guide](PYTHON_LAB.md).
