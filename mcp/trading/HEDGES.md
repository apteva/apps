# Paper hedge books

[Paper transfer guide](PAPER_TRANSFER.md)

Move selected paper hedge books across projects using a revision lock, staged import and verified activation. Preserve the full event ledger, open positions, pending targets and saved simulation reports. The dashboard identifies frozen, staged and delayed books.

## Existing paper books

Upgrade Trading to 0.28.0 first and Strategies to 0.12.0 in the same project. Keep both running. Strategies discovers active and queued books by their existing identifiers. There is no import or new starting balance. A paused book stays paused. Inspect the same book under Hedges in either app.

Strategies computes the warmup and evaluates rules, rankings, filters, allocation and exit conditions. Trading supplies the observations and checks the resulting targets against its own market snapshot. Strategies forecasts execution using the same execution code as Trading so that later decisions can account for fills. Only Trading commits positions, funding, fees and balances. Neither app can route these paper targets to a broker.

If either service stops before commit, the last saved revision remains authoritative. Restart both to continue. A failed historical book can be retried after correcting a feed problem. Forward books catch up in batches of up to a week. A digest mismatch blocks the entire update. Check that the releases are compatible before retrying.


See [multi-strategy allocation](../trading/ALLOCATION.md) for combined portfolios and [ranked portfolios and market regimes](../trading/RANKING.md) for cross-sectional selection and optional exposure filters across all paper basket policies.

Trading 0.28.0 and Strategies 0.12.0 each have a **Hedges** tab. Create the book and run simulations in Strategies. Inspect funding, execution costs, open inventory, imbalance, margin and the latest Monte Carlo report in either app. These accounts have no broker identifier, live mode, or conversion to an execution portfolio.

## Public pricing and execution

A book uses synchronized Binance spot and USD-M linear perpetual 4h closes in USDT. The public endpoints are [spot klines](https://developers.binance.com/docs/binance-spot-api-docs/rest-api/market-data-endpoints), [futures klines](https://developers.binance.com/en/docs/products/derivatives-trading-usds-futures/market-data/rest-api/Kline-Candlestick-Data) and [funding history](https://developers.binance.com/en/docs/products/derivatives-trading-usds-futures/market-data/rest-api/Get-Funding-Rate-History). No keys are needed. Availability varies by region. Missing or zero-volume bars, funding gaps over eight hours, duplicate events and invalid marks stop the batch. Missing funding marks can use the contemporaneous close at a 4h boundary. The audit marks those proxies. Timestamps within the first minute of a settlement hour map to that hour.

Every four hours the worker marks the previous holdings, applies each signed funding payment on the old perpetual quantity, checks maintenance, then fills the previously decided basket or rejects it as a unit. Positive rates pay shorts. A fill's cost separately charges fee and slippage assumptions on the absolute change in notional. Funding equals minus signed contracts times multiplier times settlement mark times fractional rate. Equity equals initial USDT plus the change in asset values plus funding less fees and slippage. Spot principal is reserved separately from the derivatives collateral. Perpetual P&L is marked to market. If equity less marked spot falls to maintenance or below, all positions close at the observation with modeled costs and the book is locked. No cross-book margin.

At the first observation and each UTC midnight, the funding policy ranks groups by trailing cumulative funding received in basis points, weighted by signed underlying ratios and divided by total absolute perpetual ratios. Groups must exceed min_bps. Equal scores retain input order. Static holds the first top groups. Each selected group is sized to gross times current equity divided by top. Empty slots stay in cash. The common base lot rounds down before applying all leg ratios and multipliers. Existing groups within band_bps of desired units keep their current size. Gross is a sizing target up to 1. Prices can change before fills and between rebalances. Neutral groups require a common underlying with zero summed ratios. Other groups can carry directional risk.

The funding screen uses the trailing window through the signal close. The next 4h close provides the fill. The end boundary flattens without new entries. Forward books start at the next UTC 4h boundary, with closed data sampled after a five-minute delay. A restart can process missed observations in timestamp order. Pause cancels future targets and requests a flat book at the next available close after the request. Resume starts a new observation segment while retaining equity and the ledger.

This model assumes sufficient shared liquidity, atomic fills, continuous linear contracts and no tax or collateral yield. Four-hour closes can miss intrabar liquidation, funding changes, outages, spikes or legging risk. Venue lot sizes, margin tiers, index/mark divergence, funding corrections and precision are not automatically calibrated. USDT is the unit of account.

## Tools

Use Trading's hedge_paper or Strategies' strategy_hedge. The latter also expands symbols into matched pairs and runs simulations. Both panels call /hedge-books in their own app. Actions include list, get, backtest, start, pause, resume, retry for failed downloads, events with after in Unix seconds, and series for historical equity. The market tool action accepts the same spec with start and end for up to seven completed days of public observations. Historical backtest dates are UTC, end exclusive. Use unique book identifiers. A queued job runs via the hedge_feed worker. Review feed_error and status. Book updates and ledger rows commit in one revision-checked transaction per batch.

Example for the Trading tool

```json
{"action":"backtest","book":"btc-paper","start":"2025-01-01","end":"2026-01-01","spec":{"capital":10000,"gross":1,"policy":"funding","top":1,"lookback_days":14,"min_bps":0,"band_bps":500,"fee_bps":6,"slippage_bps":4,"initial_margin":0.2,"maintenance_margin":0.08,"groups":[{"name":"BTC","step":0.000001,"neutral":true,"legs":[{"symbol":"BTCUSDT","kind":"spot","ratio":1},{"symbol":"BTCUSDT","kind":"perp","ratio":-1,"multiplier":1}]}]}}
```

Use one or more groups with distinct instruments across all legs. Specify two or more legs per group, at least one perpetual. Spot quantities must be positive. The maximum is 32 legs and 150,000 historical leg observations including warmup. Use smaller requests for long downloads. Backtests support 2–2,200 days and a 1–90 day lookback. The status liquidated represents an early termination and is excluded from daily Monte Carlo.
