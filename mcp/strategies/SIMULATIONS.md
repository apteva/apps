# Paper Monte Carlo simulations

Open **Strategies → Backtests**, select a completed rule backtest in a simulation portfolio, and choose **Simulations**. **Validation** still runs the original execution-cost Monte Carlo, walk-forward tests, holdouts, parameter grids and stress scenarios. Each new report includes the backtest ID, strategy version, input hash, execution engine hash, model schema, effective configuration and seed.

**Trading → Portfolios** shows the newest summary for the selected paper portfolio. **Trading → Risk** holds the latest 20 published reports for that portfolio. The strategy scorecard shows evidence for the selected strategy version. These descriptive results cannot approve trading, change risk limits, bind a broker or promote a strategy.

## Methods and assumptions

| Method | Sampling unit | Interpretation |
|---|---|---|
| block | Consecutive calendar dates with recorded marks in the program time zone, sampled in circular blocks | Compounds source equity returns, including no-trade days. A paired backtest uses the same sampled dates and an unscaled baseline. Only common dates qualify. Each return starts at its own previous mark. |
| trades | Flat-to-flat net dollar outcomes, sampled with replacement | Includes entry and exit fees and contract multipliers. Open, overlapping and reversing trades require session sampling. |
| shuffle | One permutation of every closed trade | Tests order dependence of streaks, drawdowns and capital exhaustion. Without exhaustion, realized terminal P&L stays constant. |
| portfolio | Joint close-to-close return vectors from the captured universe | Resets to equal or supplied long weights each day. Independent sampling per asset is a correlation stress test. This is hypothetical exposure to underlying prices, including for futures symbols. Excludes funding, trading costs and margin. |
| replay | Matched market sessions sampled together across symbols | Rebase donor quote and bar prices on the last synthetic price. Keep the destination clock. Run the original program, costs and portfolio constraints in memory. Individual session shapes with no matching donor repeat unchanged. Refuse external features and warmups. Skip an evaluation if computed size falls below minimum and allow later evaluations to retry. Other errors abort the report. |

The exposure multiple linearly scales sampled outcomes. It is a sensitivity test without rerounding lots or recalculating margin. Replay uses the program's own sizing. The two trade methods work in starting-equity units. Other lightweight paths compound returns. Exhausted capital is absorbing. A configurable ruin floor is a diagnostic first crossing relative to starting capital. A path may recover after crossing it.

The charts use pointwise percentiles. Maximum drawdown is a positive decline from a running peak. Loss frequency counts paths ending below their start. VaR is minus the fifth return percentile. Expected shortfall is minus the mean return of the bottom 5%, including fractional probability mass at the cutoff. Negative loss estimates indicate gains. The longest underwater streak counts observed steps below the peak, including incomplete recoveries. Results use trade or session endpoints and can miss intraday losses. Frequencies are conditional on the short recorded history and sampling model. More draws cannot fix a missing market regime. The scorecard warns at fewer than 100 observations, fewer than 30 source blocks or fewer than 1,000 draws. These are review heuristics.

## API

Use MCP tool **strategy_simulations**, or POST to **/simulations** with the following fields. Change the IDs to completed backtests on the same simulated portfolio. Omit baseline_id for a standalone simulation.

```json
{"action":"run","source_backtest_id":2,"config":{"method":"block","baseline_id":3,"paths":10000,"seed":42,"horizon":21,"block":5,"floor_pct":50,"drawdown_pct":5,"scale":1}}
```

For portfolio mode supply weights as a symbol-to-fraction object summing to one. Use independent=true only to remove cross-asset correlations. For shuffle and replay omit horizon. Paths default to 10,000 for lightweight modes and 20 for rule replay. Limit each request to 20,000 paths, 1,000 steps, 10 million total steps, 60 million independently sampled asset steps, 64 MiB per captured tape, and 45 seconds of simulation time. Rule replay also has limits of 100 paths and 1.2 million input events. One simulation runs per Strategies instance at a time.

Use action list or GET /simulations?source_backtest_id=2 for the latest 20 reports on that run. Trading receives the result through its app-only paper_risk_publish tool. Read it with paper_risk_reports or GET /paper-risk?portfolio_id=2. A delivery failure leaves the Strategies result available. Repeat the same request to retry. Equal results from identical inputs replace the same stored report.
