# Paper futures

Trading 0.21 owns single-instrument simulation accounts created by Strategies 0.5. A book has no broker identifier, live mode, or conversion to a broker portfolio. The existing spot order path stays separate. Open **Futures** in Strategies to pin a saved, intraday, closed-bar program. Use **Futures** in Trading to inspect positions, recent fills and equity, pause, or resume.

## Instruments and execution

Start with `strategy_contract_assign` in Strategies. Provide a unique book, a saved strategy ID and a spec like this example. The example uses illustrative amounts.

```json
{"book":"research-1","strategy_id":1,"spec":{"symbol":"TEST","source":"stream","timeframe":"5m","timezone":"America/New_York","session_start":"09:30","flatten_at":"15:55","tick":0.25,"multiplier":10,"currency_rate":1,"margin_fraction":0.1,"starting_cash":100000,"fee_per_side":2,"slippage_ticks":1,"max_contracts":5,"expiry":"2028-03-16T19:00:00Z"}}
```

The program's symbol, timeframe and timezone must match. Multiplier is settlement currency per point per contract. Currency rate converts to USD. Margin is the reserved fraction of marked notional. Entry risk is sized before fees, slippage and gaps. Quantity rounds down to whole contracts. Fees are USD per contract per side. Prices round to the tick. Each partial fill has its own bracket. Reducing the lot reduces both exit quantities. Stops can slip. Resting targets receive the target price. An exit cancels any unfilled entry remainder. New entries require a flat account. A margin breach, pause, expiry or session boundary requests liquidation at the next available observation. No liquidity is fabricated during outages. An observation gap exceeding two bar durations cancels pending entries and flattens held risk when prices return.

Use Trading's `contract_paper` tool. Actions are `list`, `get`, `events` (page by revision with `after`), `publish`, `history`, `pause`, `resume`, and `roll`. Specify `book` for account actions. Provide a replacement spec for an explicit flat-only roll to a new symbol. This clears indicator history and latches and leaves the book paused. The strategy symbol remains its logical identifier. Set an expiry on dated contracts. A continuous ticker follows its vendor's series. No exchange settlement, automatic rollover, funding or exchange-specific margin schedule is assumed.

## Market observations

For `stream`, submit one `publish` per observation with book, symbol and frame. Supply RFC3339 timestamps in increasing order. Quotes drive exits independently of the strategy worker. Add complete OHLCV at bar close to trigger evaluation. A bar stamped 14:35 covers [14:30,14:35) for a five-minute program. Size is available lots shared across fills, omitted or zero for unrestricted capacity. No stale feature carry-forward. Publish data at its actual availability and never include future information.

```json
{"action":"publish","book":"research-1","symbol":"TEST","frame":{"at":"2026-10-05T13:35:00Z","source":"example","open":100,"high":101,"low":99,"close":100,"volume":20,"bid":99.75,"ask":100,"size":2,"features":{"custom":{"value":3}}}}
```

Past timestamps belong in `history` with `spec` and an ordered `frames` array. The tool returns sourced backtest inputs, without creating any accounts or orders. Forward observations older than 90 seconds are refused. Published levels must predate the bar. For computed order flow, include `flow` instead of `features.flow` in every session bar, starting at session open. An illustrative flow object follows.

```json
{"published_at":"2026-10-05T13:20:00Z","max_age_seconds":3600,"basis":1,"net_gamma":5,"levels":[{"strike":100,"gamma":9,"delta":12}],"prints":[{"at":"2026-10-05T13:30:05Z","price":101,"size":10,"side":"buy"},{"at":"2026-10-05T13:31:00Z","price":99,"size":10,"side":"sell"}]}
```

Each level maps to strike plus basis. Session VWAP and volume-weighted population sigma use supplied prints. Read the resulting `flow` feature fields `vwap`, `sigma`, `net_gamma` and the following fields with a high_ or low_ prefix: price, z, level, distance, gamma, delta, absorption, aggression. At the high, absorption measures aggressive buys at that extreme. Aggression measures subsequent sells below it since the last such buy. A new extreme resets both. The low mirrors these rules. This is a measurable proxy for absorption. Choose and document thresholds for the dataset's units. The app does not license data or infer dealer exposure from price bars.

For `yahoo_delayed`, Trading polls public five-minute futures data every minute, uses a 15-minute publication cushion and suppresses entries older than 25 minutes. Market signals fill at the following bar's open. OHLC protection checks the stop first where both levels trade. Trails use observed open and close marks. The feed has no bid/ask or signed prints. Missing feed observations cannot trigger fills. Use stream data for tick-sensitive work.
