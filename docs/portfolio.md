# Portfolio repository

The Portfolio repository (`rustyeddy/portfolio`, checked out at `/srv/portfolio`)
is the source of truth for backtest runs and studies once their evidence is
finalized and archived. [AGENTS.md](../AGENTS.md#investor-and-portfolio) holds
the rules; this page holds the layout and the commands. Tracked in
[Investor #48](https://github.com/rustyeddy/investor/issues/48).

## Layout

```
backtests/<strategy>/<INSTRUMENT>/<Interval>/<experiment>/<run>/
  experiment.json      Investor's report (wfa.Report), byte for byte
  report.md            human summary of the result (not checksummed)
  checksums.sha256     sha256sum format, relative paths, every file but itself, report.md and notes.org
  archive.json         what an archive added to the package, and from where
  notes.org            questions, observations, hypotheses (editable)
  runs/<RunID>/
    run.json           Trader's run record
    events.jsonl       Trader's event journal
    account.jsonl      Trader's account journal
```

- The **experiment id** is the `id` field of `experiment.json`, for example
  `wfa01-emax-eurusd-h1-run1`. It is unique across the repository, and it is not
  the path. Duplicate ids make every package that carries them invalid.
- A **RunID** is Trader's `run_` followed by a 26-character ULID. Every run
  attempt in the manifest (training runs, then the OOS run) should name one, and
  its directory is `runs/<RunID>/`. A run directory the manifest does not name is
  a problem. An attempt that ended before Trader assigned a RunID is still
  counted, as a run with no RunID and `missing` evidence, so its experiment can
  never read complete.
- Trader writes runs to `/srv/portfolio/.incoming/runs` (its `results.root`).
  That directory, and `.staging-*` directories used while archiving, are
  gitignored and skipped by the reader. Directories whose names start with a dot
  are never read as packages.

## Three statuses, kept apart

- **Experiment status:** the report's `status` (`complete`,
  `no_eligible_selection`, ...), as Investor recorded it.
- **Run status:** Trader's `run.json` status, which must be terminal:
  `completed`, `failed` or `cancelled`. A failed or cancelled run can be
  complete evidence and stays labeled failed or cancelled. Any other status,
  `running` or empty included, is not evidence, and the run reads invalid.
- **Evidence:** whether the files are there and match `checksums.sha256`:
  - `complete`: `run.json`, `events.jsonl` and `account.jsonl` all verified;
  - `partial`: some verified, the rest absent;
  - `missing`: none present;
  - `invalid`: a file is unlisted, differs from its checksum, is not a regular
    file (a symlink, for example), or the package has a problem.

An experiment's evidence is `invalid` if the manifest is not verified, any run is
invalid or the package has a problem, `missing` if the manifest lists no runs,
`partial` if any run is not complete, and otherwise `complete`. The historical WFA-01 and WFA-02 packages read `partial`:
they predate `account.jsonl`, and WFA-02 has no Trader files at all.

## Workflow

One branch, worktree and PR per experiment, in this order:

1. **Prepare**, before the run: a branch `research/<experiment>` and a worktree
   for it in `/srv/portfolio.worktrees/<experiment>`. The main checkout is never
   switched or written.
2. **Run** the study with Trader writing to `.incoming/runs`.
3. **Archive** with `investor portfolio archive`: each run whose `run.json` reports
   a terminal status is copied, byte for byte, into the prepared worktree, with
   `experiment.json`, `checksums.sha256` and `archive.json`.
4. **Publish:** commit, push and open the Portfolio PR. Merge it as any PR is
   merged: after review, with Rusty's approval (see AGENTS.md).

`<experiment>` is the report's `id`, or for a window of a rolling experiment (WFA-03) its `rolling` id: all its windows share that one branch, worktree and PR, one package per window (see [wfa.md](wfa.md)). `investor` does step 3; prepare and publish
are automated in a later PR. Until then:

```sh
git -C /srv/portfolio fetch origin
git -C /srv/portfolio worktree add -b research/<experiment> /srv/portfolio.worktrees/<experiment> origin/main
# run the study (Trader's results.root is /srv/portfolio/.incoming/runs)
investor portfolio archive /srv/portfolio.worktrees/<experiment> <report.json> \
  --path backtests/<strategy>/<INSTRUMENT>/<Interval>/<experiment-dir>/<run-dir>
# add report.md (and notes.org if wanted), commit, push, open the PR
```

## Archive

`investor portfolio archive <worktree> <report.json>` reads Trader's runs from
`<root>/.incoming/runs`, where `--root` is the **main** checkout. It writes only
into `<worktree>`, which must be the top of a linked worktree of that repository
with branch `research/<experiment>` checked out. It commits nothing.

- A new experiment needs `--path`. Its instrument and interval segments must match
  the report, and nothing may be there already.
- A run is copied only when its `run.json` is that run's and says `completed`,
  `failed` or `cancelled`. A run still `running` (a crashed run looks the same),
  or with no readable `run.json`, stops the whole archive.
- A run with no directory in the ingress, or a finished run without a journal, is
  listed as missing, and the package reads `partial`.
- A source file that changes while it is read stops the archive, as does a
  symlink. If no run file at all is found, nothing is written.
- The package is assembled in a `.staging-<experiment>` directory, checked by the
  reader and renamed into place. If an archive is killed part way, see
  [Recovery](#recovery).
- The ingress is left as it was. Clearing it is manual.

`archive.json` (schema version 1) records the experiment id, package path, time,
source directory, whether an existing package was completed and, per run, Trader's
status, each file's SHA-256, size and origin (`copied` or `already_archived`) and
the missing files.

### Completing a partial package

A package merged without its Trader files, such as WFA-02, is completed in a new
worktree from current `main`, on branch `research/<experiment>`, by giving the
same report (the package's own `experiment.json` will do) and no `--path`:

```sh
investor portfolio archive /srv/portfolio.worktrees/<experiment> \
  /srv/portfolio.worktrees/<experiment>/<package>/experiment.json
```

This is the one way an existing package gains files. The report must be byte for
byte the package's `experiment.json`, the package must verify, and it must have no
`archive.json` yet. Existing files are not changed; a copy in the ingress that
differs from an archived file stops the archive. `checksums.sha256` keeps its
lines and gains lines for the added files.

Completion happens only when the result reads `complete`: every run attempt in
the manifest with all three of Trader's files. If any is lacking, the command says
which and leaves the package unchanged, so it can be run again when they arrive.
There is no override. A manifest with an attempt that never got a RunID therefore
cannot be completed. Once a package has `archive.json` it is closed, including a
new experiment that was archived partial.

The run files must be in the ingress. Runs written elsewhere, as WFA-02's were,
are first copied there unchanged (`cp -a <results-root>/run_... <root>/.incoming/runs/`).

## Notes

`notes.org` is Emacs Org mode, started from
[notes-template.org](notes-template.org). It is the place for observations,
questions, hypotheses and follow-up; the evidence files never change, and
`report.md` states the result, not ideas. Edit `notes.org` in the experiment's open PR, or later in a notes-only PR. Tie
each point to the evidence it rests on (a RunID, a file, a figure), and label a
hypothesis as one until evidence supports it:

```org
* Questions
** Why did OOS (run_01M8600S0W2PX33XJXVGXV770B) beat every training window?
* Hypotheses
** HYPOTHESIS: 2015 trended more than the training years
   Untested. Compare ADX by year before acting on it.
```

### Recovery

An archive killed part way can leave directories beside the package, in its parent
directory. They are ignored by Git, so look with `ls -a`:

| Left behind | Package directory | What to do |
|---|---|---|
| `.staging-<experiment>` only | as before (absent for a new experiment) | remove the staging directory |
| `.staging-<experiment>.old` and `.staging-<experiment>` | **absent** | `.old` is the package as it was: `mv .staging-<experiment>.old <run-dir>`, then remove `.staging-<experiment>` |
| `.staging-<experiment>.old` only | present | the completed package is in place: check it with `investor portfolio --root <worktree> summary <experiment>` (evidence `complete`), then remove `.old` |

Never remove `.old` while the package directory is absent: it may be the only copy
of uncommitted files such as `notes.org`. Then run the archive again if the
package is not complete. `archive` refuses to run while `.old` exists.

## Reading the repository

`list`, `summary`, `cat`, `reconcile`, `ledger` and `clusters` never write. `--root` (or
`INVESTOR_PORTFOLIO_ROOT`, default `/srv/portfolio`) points at the checkout or a
worktree. Every file is opened through a root that cannot escape it, must be a
regular file, and is hashed against `checksums.sha256` before it is used.

```sh
investor portfolio list                                    # experiments, evidence, run counts, problems
investor portfolio summary <experiment-id> [run-id]        # JSON, with each file's state
investor portfolio cat <experiment-id> <run-id> run.json   # one verified Trader file
investor portfolio reconcile <experiment-id> <run-id>      # account journal against the recorded summary
investor portfolio ledger <experiment-id> [run-id...]      # trades from the fills, reconciled with Trader (--json)
investor portfolio clusters <experiment-id> [run-id...]    # streaks, weeks, drawdowns and a seeded shuffle (--json)
```

`cat` and `reconcile` refuse a file that is missing, unlisted or changed, and
refuse every file of a package whose manifest does not verify.

## Trade ledger

`investor portfolio ledger` turns the archived runs of one experiment package into
trades, offline and without Trader. It reads each run's verified `run.json` and
`events.jsonl` through the same checks as `cat`, keeps every run separate with its
phase, parameters and window, and prints a summary per run, or with `--json` the
ledger itself (`ledger_version` 1, from `internal/ledger`). It exits non-zero
unless every run was assembled and reconciles.

**Trades.** Only filled orders count. Each `close` fill is paired with the `open`
fill it closed:

- by the `open_order` the fill records (pairing `open_order`); or
- in older journals that do not record it, with the only position open on the
  instrument, which is flagged on the trade (pairing `instrument`). With more than
  one open position the close is ambiguous: it is reported and not paired.

Several closes of one position are a partial exit each, and the trade ends when
the units are all closed (exit cause `mixed` when the closes' causes differ).
Positions still open at the end are listed separately, with any partial exits.
Applied `amend` fills move a stop and are skipped. Any other fill (`add`,
`reduce`), a fill without its order id, instrument or time, a close that names
an unknown open, contradicts its side or exceeds the units still open, an
unparseable line and an out-of-order line are **issues**: the ledger never
guesses a fill.

**Each trade** has the RunID's fills (seq, order, id, time, units, price, price
basis and spread when recorded), side, exit cause, hold time in simulated
seconds, and:

- **Realized P&L**: Trader's, when the close records it in the account currency
  (`pnl_source` `trader`, converted instruments); otherwise from the fills, when
  the instrument is quoted in the account currency (`fills`), in Trader's
  operation order: the price distance × units, rounded once, signed by side and
  direction. Otherwise it is unknown, which is an issue.
- **Spread cost**: half the recorded spread × units over every fill, in the quote
  currency, an estimate against the mid price. It is left out, and the trade
  flagged, when any fill has no spread (journals before Trader #761). The
  summary totals it per quote currency and converts nothing. Trader records no
  commission or financing for these runs.

A quote currency the run's settings do not record (older runs) is read from a
six-letter pair's name and noted on the run. Notes do not fail a run.

**Stop moves.** Each run counts the stop changes its journal records
(`stop_moves`): amends the strategy requested, applied (`filled`) and refused
(`rejected`), and moves of Trader's own trailing stops (`submitted` stop orders
whose reason is `trailed to …`). A journal written before Trader supported amends
records none, which reads the same as a run that made none.

**Reconciliation** compares the ledger with Trader's result in `run.json`: closed
trades (one per close fill), realized P&L, wins, losses, break-even, and the open
positions. Each of those figures must be in the result (only `open` may be
`null`): a missing one is not read as zero, and the run is not assembled. A run
reconciles when every check matches and it has no issues.

A package whose evidence is `invalid` has no runs assembled, and its problems,
including each changed run file, are listed. A run without a RunID, a verified
`run.json` or its journal is listed as not assembled, with the reason. Reference
cases: WFA-02 EUR/USD `run1` and the AUD/USD H1 baseline and fixed-trail windows
all assemble and reconcile in every run.

## Win and loss clustering

`investor portfolio clusters` measures when a run's gains and losses came. It
reads the trade ledger of the experiment's out-of-sample runs (or the runs named),
and Trader's equity series from each run's verified account journal, and prints a
summary per run, or with `--json` the result (`cluster_version` 1). It analyses
only runs whose ledger reconciles, and exits non-zero unless every run is
analysed. By default it takes every out-of-sample attempt, including one that
ended before Trader assigned a RunID, which is reported as not analysed. A run
that does not reconcile lists the ledger's issues and each failed check with
Trader's and the ledger's values. It never writes.

- **Order.** Trades are taken in the close time of their last exit fill; trades
  that close at the same time keep the journal order of those fills (`seq`), so
  the order is stable and reproducible.
- **Outcomes.** A trade is a win or a loss by the sign of its realized P&L, and
  a scratch when it is exactly zero. A scratch ends any streak and starts none,
  and is counted on its own. `sequence` lists every outcome in order (`W`, `L`,
  `S`).
- **Streaks.** The longest win and loss streaks, with their dates and realized
  P&L, and how many streaks there were of each length.
- **Weeks.** Realized P&L by trading week, from every exit fill at its own time:
  a partial exit counts in its week, and so does an exit from a position still
  open at the end. The week's trade, win, loss and scratch counts are of trades
  whose final exit was in it. A week starts at the Sunday 17:00 New York rollover
  (the FX week), whatever the daylight-saving offset; `start` is in UTC. The worst
  and best weeks and the number of losing weeks are reported.
- **Drawdowns.** From Trader's archived equity series (`equity_drawdowns`):
  every fall below a running peak, its trough, and the recovery to the peak's
  value, or none when the run ends below it. Depth is in money and as a percentage
  of the peak, rounded once to eight places as Trader rounds its maximum
  percentage drawdown, and duration runs from the peak to the recovery or the
  series' end. The five deepest by amount are kept, deepest first; the largest
  percentage fall can rank lower, and Trader's result records it. When the account journal
  is not archived or does not reconcile, this is `unavailable` with the reason. The
  same is reported for the running realized P&L of closed trades alone, without
  marks, and labelled trade-only (`trade_only_drawdowns`), never as equity.
- **Shuffle.** The run's realized outcomes are shuffled across its fixed close
  times (so the weeks keep their trade counts) `--shuffles` times (default 1000),
  from a generator seeded with `--seed` (default 1) separately for each run, so
  a run's result does not depend on the others. For the longest win and loss
  streaks and the worst week it reports the observed value, the shuffled 5th,
  50th and 95th percentiles (nearest rank), and the share of shuffles at least
  as extreme. The comparison is descriptive: one run's trades are not independent
  draws. It moves completed trades, so its worst week is completed-trade P&L
  booked at each trade's final close (`week_basis`); this differs from the
  exit-fill weeks above only when a trade exits in parts over two weeks or a
  position is still open at the end. The summary shows both. The seed,
  the number of shuffles and the trade and week counts are in the output.

## Run comparison

`investor portfolio compare <baseline> <variant>` sets a variant's out-of-sample
runs beside a baseline's, offline, from the trade ledger and Trader's results.
Each side is an experiment id or a rolling experiment id (every window whose
`experiment.json` names it in `rolling`). It prints a side-by-side report, or with
`--json` the comparison (`compare_version` 1). It exits non-zero when no window
aligns or a compared run does not reconcile. It never writes.

- **Alignment.** Windows are matched by their exact test window. A window only one
  side has is listed as unmatched; a side with the same test window twice is
  refused. A run is used only if its out-of-sample attempt covers exactly the
  spec's test window, and so does Trader's run (`from` and `to` in `run.json`)
  where it records them; otherwise its figures are withheld with the reason, and
  the window is not comparable.
- **Figures per run.** RunID and selected parameters; Trader's net return and
  maximum percentage drawdown of equity, as its result records them (`not
  recorded` for older runs, with no delta); realized and end-of-run unrealized
  P&L; completed positions, and their wins, losses and break-even by realized
  P&L; Trader's trade count, which is one per close fill (partial exits and
  exits of positions still open included), labelled apart; positions open at the end; the
  entry size of every position opened (mean, median, minimum, maximum); closed
  trades and realized P&L by exit cause; stop moves.
- **Costs.** The ledger's estimated spread cost (half the recorded spread × units)
  per quote currency, over the trades that record a spread, and the realized P&L
  at mid (realized plus that estimate) only when the estimate covers all of it:
  every closed trade has one in the account currency, and no position still open
  at the end has a partial exit. Spread is attributed separately because the fills are already
  at bid or ask: realized P&L is after it. No other cost is recorded: Trader's
  journal has no commission or financing.
- **Deltas** are variant minus baseline, exact decimals; percentages are in
  percentage points.
- **Differences** list every recorded difference in the two runs' setup, by kind:
  `limits` (instrument, interval, the out-of-sample data check's source,
  fingerprint, bars, completeness and gaps, Trader's bar counts, initial capital,
  and each execution setting in Trader's result, for the compared instrument
  only), `design` (stop rules, training window, grid, selection rule and the
  selected parameters) and `provenance` (Trader version and build, strategy
  build). Amounts are compared as decimals and settings as JSON with sorted keys,
  so formatting is never a difference.
- **Comparability.** A window is `not comparable` when a run does not reconcile
  or a `limits` fact differs; `unverified` when nothing recorded differs but the
  evidence that would confirm parity is missing, which `unverified` names, so
  matching absences never read as parity: both archives omit a data check of
  exactly the test window (a check of another window does not count), its fingerprint, complete coverage, Trader's execution settings or
  its price series, or either run's `run.json` omits its bounds; and `verified`
  otherwise.
- **Aggregate.** Over the comparable (`verified` or `unverified`) windows, with
  the number of each and of windows left out as not comparable: completed
  positions, realized P&L and spread summed, and the stop moves. The mean net
  return and windows with a gain are given only when every included window
  records a net return, and the worst drawdown only when every one records a
  drawdown; how many do is always shown. Each window starts from its own capital,
  so none of this is a compounded equity curve; the output says so and names the
  capital, or notes that it differs between windows.

Reference case: the AUD/USD H1 baseline and the fixed 10-pip trail
(`investor portfolio compare mrv-audusd-h1-roll1 mrv-audusd-h1-stops-fixed`) align
in all four windows, 2015 to 2018, all `verified`, with only design and
provenance differences.

## Trade paths

`investor portfolio paths <experiment-id> [run-id...]` measures what each trade
did between its actual entry and exit. By default it takes the experiment's
out-of-sample runs (every attempt, as `clusters` does). It prints a summary per
run, or with `--json` the result (`paths_version` 1), and exits non-zero unless
every run is measured. It never writes and never simulates: any alternative stop
or exit is a new backtest in Trader.

**Bars and their identity.** Bars come from Trader's REST API (`--trader`, or the
experiment spec's `trader_api`), read with the request the data preflight made:
the run's window, `as_of` its end, strict coverage. Their fingerprint must equal
the one the run's data check recorded in `experiment.json` for that phase and
exact window; a run without such a check, or whose bars now fingerprint
differently, is not measured. The output records the source, window, `as_of`, bar
count, both fingerprints, coverage and gaps. Only runs whose ledger reconciles are
measured.

**Conventions** (also in the output, `path_basis` and `bar_basis`):

- Prices are on the side the position exits on: bid for a long, ask for a short.
  Excursions are measured from the actual entry fill, so the entry spread counts
  against the trade.
- Distances are price per unit, never negative. Money is the distance × the
  entry units, in the instrument's quote currency (from the run's settings, or
  read from the pair's name and noted for older runs).
- A bar is stamped with its opening time and covers `[time, available_at)`; a
  fill belongs to the bar whose span holds its time. A fill stamped with exactly
  the bar's time at that bar's open, on its side, is `open`. Any other fill is
  `inside` the bar. In the archived runs, entries and strategy
  closes fill at an open, and stops fill inside a bar at the stop price (or at an
  open when the market gaps through it).
- **MFE** and **MAE** are the best and worst excursion over the bars held whole
  (from the entry bar, through the bar before the exit) and every fill price. A
  bar held only in part (an entry or exit inside it) cannot be resolved by OHLC:
  what it did before and after the fill is unknown. So its open counts when it
  was held at the open, and its range widens `mfe_bound` and `mae_bound` (which
  are only present then). A bound can include prices after the exit.
- **Captured** is the exit's distance in the trade's favour (negative for a
  loss), against the units-weighted mean exit price for partial exits (flagged;
  their money uses the entry units). **Giveback** is MFE − captured: how much of
  the best excursion the exit did not keep, including the loss for a losing
  trade.
- **Hold** is from the entry fill to the last exit fill, in seconds, with the
  number of bars held whole.
- **Time to MFE and MAE** (`time_to_mfe_seconds`, `time_to_mae_seconds`) is the
  time from the entry fill to the first moment the exact MFE or MAE was reached,
  at bar resolution:
  - a bar's high or low is dated to the bar's opening time, so an extreme in the
    entry bar is at 0;
  - an exit fill price is dated to the fill's own time;
  - a zero excursion was reached at the entry, so its time is 0;
  - equal extremes take the earlier time;
  - a bar held only in part is dated only by its open, when the position was
    held there, and by the exit fills in it;
  - when a bar held only in part may have reached the extreme first, that
    metric is bounded only and has no time: an exit bar that goes beyond it, or
    an entry bar that reaches it at all. An exit bar that only ties the extreme
    stays timed when an earlier observation (a whole bar, or the exit bar's
    open) already reached it, or when the tying price is a stop-loss or
    take-profit fill in that bar: Trader fills those the first time the bar
    reaches the order's price. A tie with any other exit fill, such as a margin
    closeout at the bar's close, is not timed;
  - open positions are timed to the last bar they reached.

**Flags.** These leave a trade not measured, with the reason: any fill, partial
exits included, that falls in no bar; a bar it reads with no prices on the side
needed (an absent side is never read as zero); and a trade on another instrument
than the verified series. An entry or exit inside its bar, entry and exit in one
bar, partial exits, a fill outside its bar's range on its own side (ask for
buying, bid for selling, so the spread is not flagged), and a gap in the bars
during the hold are flagged. A closure gap is the market being shut; any other gap means excursions
may be understated. Positions still open at the end are kept apart, measured to
the last bar, with no exit, captured or giveback.

**Groups.** Each run's measured closed trades are summarised by outcome (win,
loss, scratch) and by exit cause: trade count, mean and median MFE, MAE and
giveback, mean hold in hours, and how many are bounded rather than exact. Each
group also has nearest-rank percentiles (p25, p50, p75, p90) of hold time and of
time to MFE and MAE, in seconds, each with its sample count `n`. Trades whose
MFE or MAE is bounded only are left out of that metric's timing percentiles, so
the trade count less `n` is how many were left out. The summary shows
their median and 90th percentile in hours, followed by `n=` when fewer than the
group's trades were timed. Runs
are windows, so comparing a baseline and a variant window by window means
setting their runs' groups side by side; the RunIDs, sample counts and data
identity are in each run's output.

Reference case: the AUD/USD H1 baseline and fixed-trail test windows, 2015 to
2018, are all measured with their bars' fingerprints matching their data checks.
The fixed trail's winners give back about 0.0010 on average, its 10-pip trail
distance.

## Entry conditions

`investor portfolio entries <experiment-id> [run-id...]` groups each run's closed
trades by what was known when the strategy decided to enter. By default it takes
the experiment's out-of-sample runs. It prints a summary per run, or with `--json`
the result (`entries_version` 1), and exits non-zero unless every run is measured.
It never writes. **Everything it reports is exploratory**: the groups describe one
sample of trades, are not evidence that a condition predicts results, and carry
no significance test. The output says so (`label`).

**Bars and their identity.** Bars come from Trader's REST API (`--trader`, or the
spec's `trader_api`), read with the data preflight's request and verified against
the data check recorded for the run's window, as for [trade paths](#trade-paths).
The features need history before the window starts. So the bars of the data check
whose window ends where the run's begins (for an out-of-sample run, its training
window) are read and verified too. History that cannot be verified is left out
and noted, and a trade too early to have enough verified history has no features.
Every data identity used is in the output, in order.

**Decision cutoff.** The ledger keeps each entry order's `requested` line
(`entry_request`). Trader stamps it with the opening time of the bar the strategy
decided on. That bar is the decision bar, and its `available_at` is the cutoff,
which Trader calls the order's decision time, however much later the order
filled. Only bars whose `available_at` is at or before the cutoff are used,
checked bar by bar rather than assumed to be in order. So the decision bar
counts, and nothing that became available later does: not a resting order's
waiting bars, not the bar it filled in, not a late bar. Tests enforce all three.
A trade that did not fill at the open of the bar after its decision bar is
flagged. An entry that fills at the next open after a market closure, such as
Friday's close to Sunday's open, is not flagged, since no bar came between. A trade has no features, with the reason, when:
- its journal records no request;
- no verified bar opened at the request's time;
- it is on another instrument than the verified series.

**Features.** All are on mid prices, over the last 25 bars available at the cutoff
(bars, not hours, so market closures are skipped), and are exact decimals to
eight places:

- `spread_atr`: the decision bar's closing spread (ask close − bid close) ÷
  ATR(14). This is the spread known at the decision, not the one the fill paid.
- `atr_pct`: ATR(14) ÷ the decision bar's mid close × 100, recent volatility as a
  percentage of price.
- `ma_slope_atr`: (SMA(20) of closes at the decision bar − SMA(20) five bars
  earlier) ÷ ATR(14), positive when it slopes in the trade's direction.

ATR(14) is the simple mean of the last 14 true ranges, each max(high, previous
close) − min(low, previous close). A trade has no features, with the reason, when
fewer than 25 bars are available, a bar lacks mid prices, the decision bar lacks a
bid or ask, or ATR is zero. A lookback that spans a gap other than a market
closure is flagged.

**Groups.** For each feature, a run's trades that have it are split into terciles
by nearest rank. `low` is at or below the first cut, `mid` above it and at or below
the second, and `high` above the second. With fewer than three such trades there
is one group, `all`. Trades without the feature are their own `missing` group.
Each group has:
- its trade count, with wins, losses and break-even;
- realized P&L summed and its mean;
- its realized losses;
- its share of the run's trades and of the run's realized losses (loss
  concentration).

Realized P&L is Trader's, after the spread the fills paid; no other cost is
recorded. Runs are windows, and the cuts are each run's own, so the cuts differ
between windows and are reported. Positions still open at the end have no result
and are counted but not grouped.

Reference case: the AUD/USD H1 baseline and fixed-trail test windows, 2015 to
2018, are all measured. Each one's training-window history and test window match
their recorded fingerprints, and every trade has features. No group stands out in
every window.

## Risk and exposure

`investor portfolio risk <experiment-id> [run-id...]` audits how each run's risk
was planned and what it turned into, from the archived journals alone. By default
it takes the experiment's out-of-sample runs. It prints a summary per run, or with
`--json` the result (`risk_version` 1), and exits non-zero unless every run is
analysed. Like `clusters`, it analyses only runs whose ledger reconciles with
Trader. It never writes, and it needs no Trader process.

**Nothing is recalculated.** Every figure is Trader's recorded value, a count, a
ratio of two recorded values, or a distance between two recorded prices. Sizing
and margin are Trader's. A figure the archive does not record is listed under
`unavailable` with the reason, never reported as zero.

**One exception: realized P&L where Trader journaled none.** Trader writes a
close's `pnl` only in a converted market (such as USD/CAD in a USD account). In a
market quoted in the account currency (such as AUD/USD) its closes have none.
There the realized P&L is the ledger's: the side-adjusted price change (exit −
entry for a long, entry − exit for a short) × units, from the recorded fills. A
run is analysed only when its realized total, all trades included, and its win
and loss counts reconcile with Trader's; the reconciliation is per run, not per
trade. Each trade's `realized_source` says which it is: `trader` (every exit
journaled), `fills` (every exit from the fills) or `mixed` (exits of each kind).
`realized_sources` counts each, and a run note states the counts when any P&L came
from the fills. The risk multiples use these figures. `excess_loss` is always
Trader's.

**A planned risk of 1% is not a maximum loss.** Trader sizes an entry so that a
stop-out at the requested stop would lose the planned risk (`risk_per_trade` of
the balance, or less when another limit binds). A trade can still lose more: the
entry can fill worse than the price it was sized at (within its price bound), and
the exit can fill beyond the stop on a gap. Trader records the difference as
`excess_loss` on the close.

**Per trade** (closed trades; positions open at the end are counted):

- from the entry order's `requested` line: the strategy's reference `price` and
  its `stop_loss`, and the stop's distance from the reference and from the entry
  fill;
- from the `sized` line: `units`, the `binding_limit` (for example `risk` or
  `order_leverage`), `planned_risk`, `entry_buffer`, `price_bound` and
  `risk_at_bound`;
- from the open fill: `risk_at_fill`;
- realized P&L, with its `realized_source`, and the **risk multiple**, realized ÷
  planned risk, when both are in the account currency. It is shown to four
  places; the distributions and the count below −1 use the exact ratio;
- `excess_loss`, summed over the trade's exits, when recorded;
- the exit cause.

**Per run:**

- `settings`: the risk and execution settings Trader recorded in `run.json`,
  verbatim. The summary lists the scalar settings and the instrument's own row.
- `sizing`: entry orders by binding limit, and whether each filled, was rejected,
  or neither. An entry rejected before sizing counts under the limit Trader
  recorded on its rejection, such as `margin`.
- `rejections`: rejected orders by action and reason (the text before the first
  colon), with the first full reason, such as an entry whose fill would fall
  outside its price bound, or a close with no position.
- `risk_multiples`: the distribution over all trades with a planned risk, then
  by exit cause: count, minimum, nearest-rank p10, p25, p50, p75 and p90, maximum,
  mean, and how many fell below −1.
- `excess_loss`: of the trades with a planned risk, how many lost, how many lost
  more than planned (and that share of the losses), the total excess and the
  largest, with its trade. Trader records `excess_loss` only when it records
  planned risk, and only when the loss exceeded it, so an absent value means no
  excess for those trades.
- `account`, from the reconciled account journal (`account.jsonl`): the number of
  frames (the observations after the initial balance), how many had positions
  open, the most positions open at once and when first, and the largest
  unrealized loss and gain, each with its time and as a percentage of that frame's
  balance. Unrealized is equity less balance as Trader recorded it. The
  open-position figures are given only when every frame records its open count;
  otherwise they are unavailable, with how many frames record it.

**Unavailable.** Trader's account journal records balance, unrealized, equity and
the open position count per frame, and no margin or exposure figure, so margin
and exposure are always unavailable from these archives. Journals written before
Trader #749 lack the binding limit, planned risk, risk at fill and excess loss, and
those before #746 lack the price bound and risk at the bound. The output says for
how many trades each is missing, and their risk multiples are absent. A run
without `settings` in `run.json` or without an account journal reports those as
unavailable too.

Reference case: the AUD/USD H1 baseline and fixed-trail test windows, 2015 to
2018, are all analysed, with the same trades, exit causes and losses as their
ledgers. In each window, the trades that lost more than planned are exactly those
with a risk multiple below −1. Margin and exposure are unavailable, as for every
run archived so far.
