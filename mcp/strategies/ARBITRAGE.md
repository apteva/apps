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
| Past funding | `backtest` | funding, carry | hourly closes and settled funding, up to 90 days | is the difference large and stable enough? |
| Replay | `replay` | both | your own recorded order books | price gaps, delays, failed legs |
| Live paper | `start` | both | order books as they are recorded | the only realistic result |

## Every coin, every exchange

Choose **Follow every market** (tool: `wide_start`, then `opportunities`). There
is nothing to configure: market lists come from the exchanges, so new coins
appear on their own.

1. Trading reads the best prices and funding of every market once a minute.
2. Strategies picks the most promising pairs, several hundred markets per minute.
   Pairs that passed are checked again on every reading; a failed pair rests 15
   minutes. A full search takes several minutes.
3. Trading reads real order books for those pairs, on-chain quotes in both
   directions, a week of funding, and each exchange's wallet state.
4. Strategies prices the size that fits and grades it.

| Grade | Meaning |
|---|---|
| `good` | profitable after known costs, and every check passed |
| `check` | profitable, but something is risky or not published; the reason is listed |
| `blocked` | looks profitable but cannot be done now, usually because transfers are closed |

| Type | Trade |
|---|---|
| `gap` | buy in one place, sell coins already held in another |
| `funding` | long one perpetual, short another |
| `carry` | buy the coin, short its perpetual, on one exchange or two |

- A result passes only with order books under 5 minutes old, both sides read
  within 2 minutes of each other. When a read fails, the pair is asked again on
  the next reading.
- When an exchange refuses a request, Trading stops asking it for 1 to 10 minutes.
  If most lists fail, the last reading stays and its time shows its age.
- Funding counts the **lower** of today's rate and last week's average.
- Coins are matched by contract address. Without one, a gap above 5% is treated
  as two coins that share a name and left out.
- Gaps above 10% and funding above 5% a week always need a human look.
- Binance, OKX, Bybit, Upbit and some others publish wallet state only to account
  holders, so their gaps can never be graded `good`.
- Bithumb, CoinEx, LBank, BitMart and AscendEX are not included: they could not be
  reached to build and test against. Indodax and Coinbase futures are not either.
- On-chain prices come from DexScreener for discovery and from KyberSwap and
  Jupiter quotes for the check. Token taxes are not detected.

## Policies

**funding** holds one perpetual long and another short and collects the funding
difference. It enters when the smoothed difference over `horizon_hours`, less
the cost of opening and closing both legs, exceeds `entry_bps`.

**carry** buys the coin on `a`, shorts its perpetual on `b` and collects the
funding while shorts are paid. The entry rule is the same as for `funding`, and
paying more for the coin than the perpetual's price counts as a cost. It never
shorts the coin, because borrowing is not modelled. One account can hold both
sides: it then pays for the coins in full and keeps the short's margin. The
coins never count as margin, although some exchanges allow that. When the short
is force-closed or one order fails, the coins are sold.

**move** needs no coins beforehand. It buys on `a`, sends the coins over
`lanes[0]` and sells on `b` at the price on arrival, whatever that is. An
optional `lanes[1]` brings the proceeds back, so a round pays for the full loop.
The book owns the coins while they travel and takes every price move. Swaps on
followed chains work here, for example `dex-solana:swap:ABC-USDC`; the recorder
then needs the exact contract in `tokens`, because unrelated tokens share names.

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

- Prices are polled every 10 seconds or slower (every market: once a minute), not streamed. Differences that
  last milliseconds are invisible, and this must not be read as evidence about them.
- Queue position, rebates, volume tiers, withdrawal suspensions, taxes, account
  eligibility and capital controls. A Korean price gap can persist because
  money cannot freely leave.
- Venue failure. Every balance here assumes the venue pays out.
- Coinbase shows its best level only, so its size is understated.
- Past-funding tests move in hourly steps and have no historical order books.
  Orders there fill at the next hourly price without a price limit.
  They assume 1 bp half
  spread and unlimited size, and a failed leg stays open for hours, so set
  `leg_failure_pct` to 0 to judge funding alone.
- Default fees are entry-level estimates. Set `fee_bps` to your own schedule.

## Accounting check

Strategies runs a byte-identical copy of Trading's kernel
(`mcp/trading/sync-paper.sh`). Trading replays each batch of decisions on its own
observations and saves it only when the full state digest matches.

## Automatic paper trader

`auto_start` keeps a fixed number of trades open without anyone choosing them.
Every 30 seconds it looks at the checked results and opens the best ones that
are graded `good`, need no local account, have lasted `min_minutes` and leave at
least `min_net_bps`. Funding and carry results must fit the full trade size.
It holds one trade per coin. Each trade is its own book, so one failure cannot
touch another. It starts from last week's measured funding and closes once the
smoothed rate turns against it. The same pair then rests for six hours.

Automatic gaps require identical quote currencies on both markets and an
open named network for returning proceeds. The order builder rechecks this
rule. A midpoint FX rate cannot stand in for an executable third trade.
A centralized return requires a published positive fee. A wallet return
budgets the greater of swap gas and the default network fee. Each direction
has its own simulated delay. Pre-check gap books remain available for audit
under `excluded`. Their marks, wins and losses are omitted from auto results.

Price gaps use up to `max_gaps` slots of their own and run as move books. A gap
may be smaller than the full trade, but must earn as many dollars as the minimum
asks of a full one. Transfers take 5 to 45 minutes depending on the network, a
typical time and not a measured one. A withdrawal fee that the venue does not
publish counts as $5 on Ethereum and $1.50 elsewhere. The pair rests for an hour.
Real exchanges can also hold a withdrawal for much longer; that is not modelled.

`auto` reports every trade, the total and, after one full day, the return per
day on all the paper money (1.1 times the trade size on each side of every
funding slot, and once for a gap slot). `auto_stop` closes everything; coins
that are travelling are still sold on arrival.

Do not read a result's `net_bps` as a forecast. It assumes funding stays as it
is for the whole horizon, and it often does not.

### Independent price-gap paper account

Open **Arbitrage → Price gaps only** to view the separate simulated balance and trade history. Use the arbitrage actions `gap_auto` for status and `gap_auto_start` or `gap_auto_stop` to control entries. Funding slots must be zero. Stopping lets existing transfers finish. Starting again retains account history.

The two paper accounts share a market recorder. Each uses its own books, capital, cooldowns and position limits. Both can simulate the same signal, so combining their gains would overstate independent opportunities. The diagnostics count route observations once per fresh scan. A persistent route can appear on multiple scans. The shorter wait and lower threshold counters do not trigger trades.

### €1,000 price gaps

**Arbitrage → €1,000 price gaps** is a third, independent paper account. Start it with `eur_gap_auto_start` without configuration, read `eur_gap_auto` and stop entries with `eur_gap_auto_stop`. Resuming preserves the ledger, initial rate and period dates.

At launch, the scanner must have a fresh EUR/USD quote. The simulation uses the USD equivalent of €1,000 at that rate. The same rate converts results for reporting. No FX trade takes place. Three slots each reserve up to a third of initial capital, including 10% above order size. The engine prices depth and transfer costs again at the smaller size. It retains the $2 minimum estimated net, 20 basis point minimum and ten-minute persistence rule.

Each 30-day period starts at launch or a multiple of 30 days after launch. A completed trade counts in the period containing its close. The €200 target uses net closed profit after simulated fills, trading fees, slippage, gas, penalties and transfer fees. The dashboard also reports open P&L, cost totals and a sensitivity with 25% higher costs. No individual exchange account tier, real wallet restrictions, currency conversion costs or tax outcomes are verified by the simulation. The same signal may appear in several accounts.

### €1,000 depth test

Use the **€1,000 depth test** tab or the actions `depth_gap_auto_start`, `depth_gap_auto` and `depth_gap_auto_stop` on Strategies arbitrage. This forward simulation owns its ledger, route cooldowns and paper books. Starting again resumes the same balance. Existing accounts keep their own rules.

The scanner pairs KuCoin and Bitget USDT spot listings, revisits positive routes and rotates discovery slots through the remaining coins. It requests up to eight paired books per sweep. A shared active network must have matching token addresses and a quoted withdrawal cost. USDT must have a priced return route. Orders must fit the current executable depth within 0.6% per leg and 20% of the smaller completed hour of turnover. Positive net must persist through ten minutes and another minute for confirmation. A missing or failed observation breaks the sequence. Each venue starts with half the converted balance less its fee-token reserve. Each transfer locks 110% of its planned size until the cash returns.

The score uses a fixed launch EUR/USD rate, 0.2% each way for conversion and $10 per exchange in simulated KCS and BGB with 0.2% conversion allowances. Venue fees model a 20% discount on 30 bp at KuCoin and 10 bp at Bitget plus replacement costs. No exchange account settings change. The 30-day score includes reserve price changes and completed trades. Equity also includes unsettled paper gains and losses. Taxes, personal banking charges and actual transfer delays are unknown. The account charges its initial conversion and estimated liquidation allowance once across continuous periods.

## Comparing price-gap execution

Use Compare execution in the arbitrage paper panel. The paired controls send
`gap_comparison_start` or `gap_comparison_stop`. Read both ledgers with
`gap_comparison`. These actions never place broker orders. Resuming preserves
the original start, closed results and calendar of successive 30-day periods.
Each account starts with €1,000 split equally between KuCoin, Bitget, Gate and
HTX. Both report the remaining amount to €200 in the current period, with open
positions shown separately. Allow 20 basis points on entry to USDT and on
liquidation, once per account. The EUR launch rate is fixed. Taxes, bank fees,
unrecoverable transfers and private fee discounts are excluded.

The accounts read the same sweep. Each checks both sides of each eligible
USDT spot route, contract identity, an open return path, available funds and
a maximum 60 basis points of book impact per leg. The scanner can select a
smaller order down to $50. Standard uses displayed depth. Conservative uses
half of each level and adds 25 basis points per side to execution costs.
KuCoin uses public fee classes, Bitget and Gate use public symbol rates and
HTX uses a 20 basis point estimate. Missing symbol terms block trial entries.
Network costs use published withdrawal quotes, with the existing outbound
allowance of $5 on Ethereum or $1.50 elsewhere when missing. A priced return
is mandatory. Actual fills and withdrawal times remain uncertain.

New automatic gap books retain prior consumption by market, side and price
throughout each round. Only displayed size exceeding cumulative use can fill
again. A new snapshot alone does not replenish depth. Entry requires a fresh
full-size check on both legs at execution. Sales can be partial and retry
against remaining depth. Each model owns its own balances and fills. Historical
results and books already open before the upgrade retain their original rules.
