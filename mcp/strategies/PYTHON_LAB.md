# Python strategy lab

Strategies 0.13.0 and Trading 0.29.0 support Python **paper only** for single-leg linear USDT perpetuals on the four-hour feed. A program can decide on any completed bar. The engine executes at a later close. No broker credentials, live placement, partial fills, tick prices or intrabar stops are available in this lab.

## Run a comparison

1. Open **Strategies → Python** and load a template or saved program. **Check syntax and save version** validates source and records the parameters in this project. A fresh run always pins the source version, lookback, parameters, market list, simulated costs and fill delay.
2. Select **Replay** on an existing completed ranked book to reuse its original observations, market order, dates and defaults. Trading refreshes the initial lookback from public data because older books only stored the evaluated bars. A replay fails on a missing or changed source or a gap. Newly downloaded history uses the same public feed as the other ranked portfolios.
3. Give the run a unique name and choose **Save and backtest**. Compare equity, drawdown, costs and fills with the reference. **Hedges** shows positions, risk, errors and configurable Monte Carlo. The shortcut in Python uses 10,000 seeded paths of 365 days and resamples 14-day blocks of daily net returns. It cannot simulate new signals on alternative prices.
4. For forward testing, use **Start separate forward paper book**. It starts flat at the next UTC boundary, with public data and a new ledger. The scheduler evaluates new observations, catching up after downtime. Pausing an existing forward book requests a simulated flatten. Code edits never replace a running program.

## Contract

Define a plain function with one argument. This example holds one market when its return exceeds the configured threshold.

```python
def on_bar(ctx):
    bars = ctx["bars"]
    first = bars[0][1][0]
    last = bars[-1][1][0]
    if first <= 0 or last <= 0:
        return {}
    if last / first - 1 > ctx["params"]["min_return"]:
        return {ctx["symbols"][0]: ctx["gross"]}
    return {}
```

| Key | Meaning |
| --- | --- |
| bars | Trailing tuple of 1–1,200 observations ending at the current close. Each contains Unix seconds, close prices, quote volumes, and summed signed funding rates for that interval. Missing prices and volumes are zero. |
| symbols | Ordered tuple matching the numeric columns of every bar. Up to 100 distinct USDT perpetuals. |
| start, at | UTC Unix seconds at the first strategy observation and the current close. |
| equity, positions | Equity after settlement and pending fills, and a dictionary of signed contract quantities by symbol. |
| gross | Maximum absolute sum of target weights, up to 1. |
| params | Up to 64 named numeric inputs. Convert integer periods with int(). |
| state | Editable JSON dictionary persisted at the Trading checkpoint, up to 8 KiB. Only this state carries across calls. |
| block | Append symbols to block pending shorts and close existing shorts at the next observation. Refresh each bar while needed. |

Return a dictionary of absolute target weights keyed by symbol. Omitted symbols target zero. Negative weights go short. An empty dictionary requests cash. Returning None keeps the previous plan. A new decision supersedes unfilled targets. A fill delay of 1–5 bars applies. The shared Trading model rounds to contract lots and independently enforces exposure, position marks, margin, funding, costs and maintenance. Execution remains subject to [the model assumptions](../trading/HEDGES.md).

The runner accepts a restricted CPython subset with plain functions, arithmetic, indexing, dictionaries, lists, tuples, conditionals, for loops and comprehensions. Available functions include abs, min, max, sum, round, len, range, enumerate, zip, sorted, reversed, all, any, float, int, bool, list, tuple, dict, sqrt, log, exp, floor, ceil and isfinite. Methods are limited to get, items, keys, values, append, pop, index, count, copy and setdefault. Use explicit numeric multiplication and remainder. Imports, custom classes, introspection, dynamic evaluation and third-party packages are disabled. Keep source under 24 KiB. The editor checks syntax and allowed operations. A backtest also checks the actual parameters, state and outputs.

## Optimization and validation

Select a completed Python result. Specify a grid such as `{"momentum":[0.25,0.5,1],"carry":[-1,-0.5]}`. The worker considers up to 24 combinations and the original settings. Use 1–12 non-overlapping test periods, with a preceding rolling training period for each. The final test ends on the last historical close. Allow enough past observations for warmup. The total budget is 15,000 candidate days including the two test runs per fold.

Selection maximizes training return after simulated costs, with original settings preferred on ties. The selected settings and fixed reference are each tested against the next period. Every period starts with fresh cash and empty state, uses only preceding warmup observations, and exits at the boundary. The combined figures compound independent held-out returns. Exits and resets can make them differ from uninterrupted paper performance. A liquidation or invalid candidate fails the study. A server restart requeues incomplete searches. Repeated hand tuning on these results can introduce selection bias.

## Runtime and operations

Install CPython 3.9 or newer in a supported path on the Strategies host. The runner tries /opt/homebrew/bin/python3, /usr/local/bin/python3 and /usr/bin/python3 in order. Linux requires libseccomp.so.2 and support for process filters. macOS requires the system sandbox and /bin/ps. A disposable interpreter starts with isolated mode, a minimal environment, a private pipe, and no inherited application keys. It applies the OS sandbox before reading strategy input. A missing runtime or sandbox fails the run. The worker limits CPU to 60 seconds and wall time to 90 seconds per batch. Linux limits address space to 256 MiB. macOS samples resident memory every 250 ms and stops the process above 256 MiB. This sampled limit can be exceeded briefly. Use a dedicated resource-limited host for untrusted workloads.

The source digest covers Python text and the embedded runner. Parameters are pinned separately in the book. Strategies records the interpreter version at save time. Keep interpreter and app builds consistent for reproducibility. Changes to the embedded runner require a new version. Back up the Strategies database alongside Trading for recovery. A Trading archive includes the source reference and program state. Save the original source in the destination Strategies project before activating transferred Python books.

The `strategy_hedge` tool and POST /hedge-books accept the following actions.

| Action | Inputs |
| --- | --- |
| python_library | Lists editable examples and recent versions. |
| python_save | name, source, window, delay_bars, params. Returns version and interpreter. |
| backtest, start | book, symbols or explicit groups, spec with policy rank, empty ranking object, python object containing version, window, delay_bars, params. Backtests also take start, end and optional replay_book. |
| get, health, events, series, simulate | Same as [other paper portfolios](HEDGES.md). |
| python_study | Completed Python book and config with grid, train_days, test_days and folds. |
| python_studies | Shows ten most recent searches, source hashes and window results. |
