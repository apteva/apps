# Arbitrage between venues

Paper only. Trading records public prices and owns every balance. Strategies
decides. Neither app has a code path from these books to a broker or a wallet.

## Start

1. Open **Arbitrage** in Strategies (or Trading) and choose **Start recording**.
2. Read **Differences right now**: every pair, after fees, spread, visible depth
   and network cost.
3. Test a pair, then run it as live paper before drawing any conclusion.

| Test | Tool action | Policy | Prices | Use it for |
|---|---|---|---|---|
| Past funding | `backtest` | funding | hourly closes and settled funding, up to 90 days | is the difference large and stable enough? |
| Replay | `replay` | both | your own recorded order books | price gaps, delays, failed legs |
| Live paper | `start` | both | order books as they are recorded | the only realistic result |

## Policies

**funding** holds one perpetual long and another short and collects the funding
difference. It enters when the smoothed difference over `horizon_hours`, less
the cost of opening and closing both legs, exceeds `entry_bps`.

**gap** buys on one venue and sells coins already held on the other. It enters
when the executable difference exceeds all modelled costs plus `entry_bps`,
including a share of the cost of moving cash and coins back.

## What is modelled

- One balance per venue and currency. USD, USDT and USDC are three currencies,
  converted at observed rates. A gain on one venue never supports a loss on another.
- Orders fill on a later observation, from visible depth, within a price limit.
- Each leg can fail or fill in part. The filled side is then reversed at market.
- Margin and liquidation per venue; funding on the quantity held at settlement.
- Transfers leave at once and arrive after `minutes`, less fees.
- JPY and KRW rates go stale at weekends. Gaps against a stale rate are ignored.
- Profit is measured against holding the starting accounts, with one price per coin.

## What is not

- Prices are polled every 10 seconds or slower, not streamed. Differences that
  last milliseconds are invisible, and this must not be read as evidence about them.
- Queue position, rebates, volume tiers, withdrawal suspensions, taxes, account
  eligibility and capital controls. A Korean price gap can persist because
  money cannot freely leave.
- Venue failure. Every balance here assumes the venue pays out.
- Coinbase shows its best level only, so its size is understated.
- Past-funding tests move in hourly steps and have no historical order books.
  They assume 1 bp half
  spread and unlimited size, and a failed leg stays open for hours, so set
  `leg_failure_pct` to 0 to judge funding alone.
- Default fees are entry-level estimates. Set `fee_bps` to your own schedule.

## Accounting check

Strategies runs a byte-identical copy of Trading's kernel
(`mcp/trading/sync-paper.sh`). Trading replays each batch of decisions on its own
observations and saves it only when the full state digest matches.
