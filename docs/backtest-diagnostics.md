# Backtest Diagnostics

Backtest Diagnostics is a planned set of reusable Go tools for people and agents to investigate completed backtests. The first question is whether wins and losses cluster and what those trades have in common. The tools help turn the observations into hypotheses for later tests.

| Tool | What it does | Inputs |
| --- | --- | --- |
| [Trade ledger](https://github.com/rustyeddy/investor/issues/71) | Reconstructs trades from recorded fills. Keeps open positions separate, flags incomplete evidence, and reconciles closed-trade totals with Trader. | Archived run records and journals |
| [Win/loss clustering](https://github.com/rustyeddy/investor/issues/75) | Measures streaks, weekly gains and losses, and equity drawdowns. Compares streaks and worst weeks with a seeded shuffle within each test window. | Trade ledger and archived account equity |
| [Entry conditions](https://github.com/rustyeddy/investor/issues/74) | Groups trades by spread relative to ATR, recent volatility, and moving-average slope. Shows sample counts and realized P&L by group and window. | Trade ledger and verified bars available at the entry decision |
| [Trade paths and exits](https://github.com/rustyeddy/investor/issues/73) | Measures hold time, favorable and adverse price excursions, and giveback. Groups results by outcome and exit reason. | Trade ledger and verified bars from the holding period |
| [Run comparison](https://github.com/rustyeddy/investor/issues/72) | Aligns baseline and variant windows and compares return, drawdown, trade count, position size, costs, and exits. Flags differences that limit comparisons. | Trade ledger, archived run summaries, and account journals |

## First implementation

Build the ledger, then win/loss clustering. Start with the WFA-02 EUR/USD fixture from [Investor #53](https://github.com/rustyeddy/investor/issues/53), and use the [AUD/USD H1 baseline](https://github.com/rustyeddy/portfolio/blob/main/backtests/mrv/AUDUSD/H1/rolling/run1/report.md) and [fixed 10-pip trail](https://github.com/rustyeddy/portfolio/pull/20) to check that the same tools work across runs. Use the archived test windows and keep the 2023+ holdout outside this work.

## Evidence and outputs

- Use Investor's verified [Portfolio reader](portfolio.md) for finalized records. Keep the source archive read-only. Trader is authoritative for fills, realized P&L, and account equity.
- Return a human-readable report and versioned machine-readable results from the same Go calculations. Include RunIDs, window boundaries, sample counts, analysis version, and data fingerprints where applicable. Mark missing costs or data as unavailable.
- Require verified historical bars for entry and trade-path metrics. Entry features use only data available at the decision time. Excursions from OHLC bars are estimates with limits at entry, exit, and inside the bar.
- Treat clusters and shared conditions as exploratory. Record the hypothesis and its evidence before choosing another pair, timeframe, or backtest to test it.
