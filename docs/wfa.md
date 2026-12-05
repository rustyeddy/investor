# Walk-forward experiments (WFA-01 to WFA-03)

`investor wfa run` runs one walk-forward experiment ([#42](https://github.com/rustyeddy/investor/issues/42)):
every grid configuration is backtested on the training window, one is chosen from
training results alone, and exactly that one is backtested once out of sample.

Trader owns the data, fills, risk and accounting, and the RunIDs. The standalone
strategy (`strategies/cmd/emax` or `strategies/cmd/mrv`) connects to `trader serve` over loopback TCP/JSON
and asks for one historical run. Investor launches those processes one at a time,
reads each result, chooses, and records. All logic is in `internal/wfa`; the cobra
command in `cmd/investor/wfa.go` only turns flags into arguments and prints.

## Project responsibilities

```mermaid
flowchart TD
    A["Investor research agent"] -->|Passes approved spec| I["Investor WFA runner"]
    I -->|Checks window data via REST| T["Trader backtest engine"]
    I -->|Launches one worker per run| S["Strategies worker"]
    S <-->|Requests one run and receives its result| T
    S -->|Prints RunID and summary| I
    T -->|Writes run files to ingress| P["Portfolio evidence"]
    I -->|Archives reports and finalized runs| P
```

**Investor** owns the experiment. The Go runner expands the grid, scores the
training candidates, selects the winner, and runs one out-of-sample test per
eligible window. The **Strategies** worker supplies the strategy logic.
**Trader** owns data, simulated fills, risk, and accounting. **Portfolio**
preserves experiment reports and the original Trader artifacts with checksums.

The same researcher can draft the spec, oversee the run, and write the first
analysis. A separate challenge pass checks the conclusion against the frozen
spec and evidence. The [walk-forward analysis skill](../skills/walk-forward-analysis/SKILL.md)
describes that workflow. Add its ID to the skill catalog and to the Strategy
Researcher in a [firm configuration](skill-files.md) that needs WFA.

## Spec

`examples/wfa-emax-eurusd.json` is the first experiment. It fixes, before any
out-of-sample result exists: instrument, interval, the training and test windows
(`from` inclusive, `to` exclusive, UTC), the grid, and the selection rule.
Validation rejects overlapping windows and any window that reaches
`holdout_start` (the untouched final holdout), and unknown fields.

**Strategy family.** `strategy.family` names the standalone strategy, and with it
the grid's parameters. Every family uses the same `grid` object; the keys it allows
depend on the family, and a key of another family is an error:

| Family | Strategy | Grid keys | Configurations |
|---|---|---|---|
| `emax` (the default when `family` is absent) | `strategies/cmd/emax` | `short`, `long`, `stop` | short × long × stop in the order written, skipping those whose short window is not below the long |
| `mrv` | `strategies/cmd/mrv` | `lookback` (integer ≥ 2), `entry` (0 < x < 1), `stop` | lookback × entry × stop in the order written |

`stop` is a decimal fraction of the price, 0 < x < 1, for both. `entry` and `stop`
are validated with the grammar the strategies parse them with (Trader's
`num.ParseRate`): plain decimal digits with at most eight decimal places, so
`1/250`, `4e-3` and `0.000000001` are refused before anything runs. A key of the
other family is refused even when its value is `[]` or `null`. Investor passes a
configuration as the strategy's flags: `-short`/`-long`/`-stop` for EMAX,
`-lookback`/`-entry`/`-stop` for MRV, after `-trader`, `-instrument`, `-interval`,
`-from` and `-to`, and before `-tick`. Specs without `family`, including every
archived EMAX manifest, keep their meaning. Reports carry the family in their spec,
and each configuration names its own parameters (`{"lookback": 20, "entry":
"0.002", "stop": "0.01"}`). `examples/wfa-mrv-eurusd.json` is an example MRV spec,
not a registered experiment.

**MRV stop rules.** By default MRV's stop is the grid's `stop` fraction of the
entry, and it does not move. An MRV spec may fix other stop rules (strategies#18)
with `strategy.stops`, which applies to every run of the experiment. It is a
setting, not a grid axis: a stop variant is compared with a baseline as its own
experiment with the same grid, one variant at a time.

```json
"strategy": {"family": "mrv", "executable": "...", "trader": "127.0.0.1:9100", "tick": "0.00001",
             "stops": {"stop_rule": "pct", "atr_period": 14, "trail": "chandelier",
                       "chandelier_lookback": 22, "chandelier_mult": "3"}}
```

| Key | Values | Used with |
|---|---|---|
| `stop_rule` | `pct` (the grid's `stop`) or `atr` | always |
| `trail` | `none`, `fixed` or `chandelier` | always |
| `atr_period` | integer ≥ 1 | `stop_rule` `atr` or `trail` `chandelier` |
| `atr_mult` | decimal > 0 | `stop_rule` `atr` |
| `trail_dist` | price distance > 0, whole ticks of `strategy.tick`, which is then required | `trail` `fixed` |
| `chandelier_lookback` | integer ≥ 1 | `trail` `chandelier` |
| `chandelier_mult` | decimal > 0 | `trail` `chandelier` |

- Every key a rule uses must be written, and a key no rule uses is refused
  whatever its value, `0`, `""` and `null` included, so the spec states exactly
  what ran. Unknown keys are refused. EMAX has no `strategy.stops`.
- With `stop_rule` `atr` the percent stop is unused, so `grid.stop` must have
  exactly one value. That value is passed but not a selected parameter, and the
  report says so. A trail starts from the percent stop, so its `stop` axis is
  unrestricted.
- Investor passes the settings as MRV's flags after `-tick`: `-stop-rule`, then
  `-atr-period` and `-atr-mult` when used, then `-trail`, then `-trail-dist` or
  `-chandelier-lookback` and `-chandelier-mult`.
- Each run records the rules MRV reports it ran with (its `stops: v1 ...` line on
  stderr) as the run's `stops`, and checks them against what was asked: version
  `v1`, the same fields, and equal values, numbers compared by value with
  Trader's decimal parser (so `+2.0` and `2` agree), including
  the run's grid `stop` as `stop-pct` under `stop_rule` `pct`. A run that reports
  none, or other rules, fails (and so cannot be selected), keeping its line and
  RunID for diagnosis. The MRV build must include strategies#19.
- A spec without `strategy.stops` passes no stop flags and records exactly what it
  did before.
- Trailing stops and amends need a Trader newer than v0.6.0 (trader#776). Trader
  still sizes every position from the initial stop and places, moves and executes
  every stop.

**Holdout exposure.** `holdout_exposure` lists, in words, each earlier look at
holdout data that bears on the experiment, such as a smoke run of the same rules.
Each entry is repeated in the report's limitations (and a rolling report's
notes) as "Holdout already viewed: ...". It does not change what runs, and an
empty entry is refused.

## Selection

Score is `net_return = (equity - initial balance) / initial balance`, from Trader's
run summary, as an exact decimal. A run is ineligible, never scored as zero, if the
process failed or timed out, the status is not `completed`, the summary is missing
or unreadable, the initial balance is not positive, or it has fewer than
`min_trades` trades. The highest score wins. Ties are broken by a fixed order of
the family's parameters, so the choice never depends on run order:
- **EMAX:** the smaller long window, then the smaller short window, then the smaller
  stop.
- **MRV:** the smaller lookback, then the larger entry threshold (fewer trades,
  less spread paid), then the smaller stop. A tie between 20/0.002/0.01 and
  20/0.004/0.01 goes to 20/0.004/0.01.

The order only makes the choice deterministic; it claims nothing about which values
are better. If nothing is eligible the
report says `no_eligible_selection` and the out-of-sample window is not used. A
rolling experiment's windows are stricter: a failed training run stops the window
(see [Rolling walk-forward](#rolling-walk-forward-wfa-03)).

## Data preflight

Before any backtest, each window's bars are read through `market.Source` (Trader's
REST API) with `Strict` and `AsOf` set to the window's end. An incomplete or missing
range stops the experiment (`preflight_failed`); windows are never shortened. The
report records source, bar count, fingerprint and gaps. `--skip-preflight` omits
this and the report says so. Warm-up bars before a window are not checked.

## Report

`<out>/<id>.json` holds the spec, data checks, every training run (exit code,
stdout, stderr, RunID, Trader's summary), the scores, the selection and rationale,
the OOS run, and limitations. Unavailable build provenance is recorded as
`unknown`. An existing report is
never overwritten; reruns need a new `id`. A short summary is printed.

## Stop distance versus risk

The `stop` of EMAX and MRV is a **price-distance stop**: a fraction of the entry price, so
`0.01` is 1% of the price. It is not Trader's per-trade risk (1% of equity), which
Trader uses to size the position from that stop distance. Validation requires
every grid stop to be a decimal above 0 and below 1.

## Effective Trader settings and build identity

Trader's run summary carries the starting balance it used. The spec's
`expected_initial_balance` and `expected_currency` are compared with it on every run (the equity currency too); a difference stops the
experiment (`settings_mismatch`) before the out-of-sample run, and the observed
value is recorded. Current Trader builds return each completed run's effective
`settings`, which Investor records with the run. Older summaries may omit them.

## WFA-02 account reconciliation

[WFA-02](https://github.com/rustyeddy/investor/issues/45) uses the same checked-in
spec and training selection as WFA-01. Current Trader summaries include net
return in percent, win rate as a fraction, and two drawdown episodes with
peak/trough equity and times. The largest dollar fall and the largest percentage
fall can be different episodes. A null win rate means unavailable, while a
reported zero is a measured value. Older summaries can lack the new fields.

Given an Investor report and a journal supplied for its RunID through an
authorized export, validate the journal and emit an equity curve as JSON:

```sh
investor wfa reconcile <investor-report> <run-id> < exported-account.jsonl
```

The command checks the observation sequence and times, verifies that each
observation's equity equals its balance plus unrealized P&L, and reconciles
initial and final account figures, net return, and both drawdown episodes.
An availability frame can contain bars from multiple instruments.
The command exits with an error on discrepancies
or missing required fields. Curve points preserve the journal's simulated time,
reported equity, and stale-mark indicators. The caller supplies the matching
journal and its provenance.

The [WFA-01 baseline](https://github.com/rustyeddy/portfolio/tree/main/backtests/emax/EURUSD/H1/wfa01/run1)
selected short 5, long 50, stop 0.01, with −12.91% training and +10.66% OOS net
return. Trader's run files reach Investor through the Portfolio ingress
(`/srv/portfolio/.incoming/runs`, Trader's `results.root`) rather than a REST
interface; see [portfolio.md](portfolio.md). The WFA-02 real-data run, its
archive and the result comparison are pending
[Investor #48](https://github.com/rustyeddy/investor/issues/48).

`trader_executable` names the trader binary; the report records the version it prints
(`trader version`, for example `v0.5.1`) as `trader_version`, or `unknown`. It is
the binary named, assumed to be the server that ran the backtests.

`trader_repo` and `strategies_repo` name the checkouts; the report records their
HEAD commits, with `+dirty` for uncommitted changes. This is the checkout, not
the binary, so build the binaries from those checkouts first.

## Rolling walk-forward (WFA-03)

`investor wfa rolling --spec examples/wfa03-emax-eurusd-rolling.json --out <dir>` runs
one experiment per window of a fixed schedule
([#46](https://github.com/rustyeddy/investor/issues/46)). The spec has an `id`, a
`base` experiment (every field of a single spec except `id`, `train` and `test`) and
the `windows`, each a `train` and `test` pair, written out in full before any
out-of-sample result exists. No window is added by rule.

**Validation.** Each window is validated as a single spec: windows in order, and
clear of `holdout_start`. In addition, each test window starts exactly where its
training ends, the test windows are in time order and do not overlap, and no two
test windows start on the same day (their window IDs would collide).

**Execution.** The windows run in time order, each as an independent experiment:
- its own preflight and training grid;
- a choice from its own training window alone, with the same rule and tie-breaks;
- one OOS run on the window that follows.

No OOS result informs another window's choice. A training run that fails (the
process failed or timed out, or Trader did not complete it with a summary) stops
its window as `training_failed` before any choice, so a failed candidate cannot
drop out of the grid and change the winner. The window report keeps the failed
run and its reason. `no_eligible_selection` is only for a grid whose runs all
completed and none met the eligibility rules: it is recorded, the window's OOS
period is not used, and the next window runs. Any other failure, a failed training
run included, stops the experiment as `incomplete`; the windows so far keep their
reports.

**Reports.** Each window's report is an ordinary report, with ID
`<id>-oos<YYYYMMDD>` (the test window's start) and `rolling` set to `<id>`.
`<out>/<id>.json` is the consolidated report. It has the spec, each window's
status, selection and OOS figures as Trader reported them, and the aggregate. No
report is overwritten: the command refuses to start if any of the reports already
exists in `<out>`, and writes the consolidated report only after every window's
report is saved, so the two never disagree.

**Aggregate.** It covers the windows with an OOS run. Trader values each window's
account, and each run starts from Trader's initial balance; Investor only combines
those values, by these rules:
- **Capital reset:** the total P&L is the sum of (equity - initial balance) over the
  windows, and the mean return is the plain average of the window returns.
- **Compounded:** prod(1 + r) - 1 in time order. It is the return if each window's
  ending equity had been the next window's capital, assuming returns scale with
  capital. A no-selection window counts as cash (r = 0). This is hypothetical:
  Trader did not run it.
- **Worst window drawdown:** the largest of the windows' own maximum percentage
  drawdowns, not the drawdown of a combined curve. It is left empty unless every
  window with an OOS run reports its drawdown. No equity curves are spliced.
- **Distinct selections:** how many different configurations were chosen, as a
  measure of parameter stability.

**Portfolio.** All windows of one rolling experiment share one branch,
`research/<id>`. Each window's report archives as its own package, beside the
others:
`investor portfolio archive ... --path backtests/<strategy>/<INSTRUMENT>/<Interval>/<experiment>/<run>-oos<YYYY>`.

The consolidated report goes, as `rolling.json` with `report.md`, in
`.../<experiment>/<run>/`. That directory is not a package. Reconcile each window's
runs as for a single experiment. WFA-03 run1 is the first:
[portfolio `backtests/emax/EURUSD/H1/wfa03/run1`](https://github.com/rustyeddy/portfolio/tree/main/backtests/emax/EURUSD/H1/wfa03/run1).

## Where official results go

Official reports belong in the Portfolio repository, archived as experiment
packages with their Trader runs and checksums; see [portfolio.md](portfolio.md)
for the layout, the workflow and `investor portfolio`. Write the report to a
scratch `--out` directory, never into the main checkout, then give
`<out>/<id>.json` to `investor portfolio archive`, which copies it into the
experiment's worktree as `experiment.json`. Investor never overwrites a report.

## Reproduce

Adjacent checkouts: `../trader`, `../strategies`, `../investor`.

```sh
(cd ../strategies && go build -o bin/emax ./cmd/emax)
(cd ../trader && go build -o bin/trader ./cmd/trader && ./bin/trader serve)   # another terminal; needs the canonical data under /srv/data (--data-root)
make build
./bin/investor wfa run --spec examples/wfa-emax-eurusd.json --out /tmp/wfa-reports
./bin/investor portfolio archive /srv/portfolio.worktrees/<experiment> /tmp/wfa-reports/<id>.json --path <package>   # docs/portfolio.md
```

The preflight needs Trader's HTTP API: `trader_api.base_url` in the spec (or
`--trader`), and the token in the environment variable named by
`trader_api.token_env` (default `TRADER_API_TOKEN`) if Trader requires one. The
firm configuration is not used. Use `--strategy-listen` and `--listen` ports that match
`strategy.trader` and `trader_api.base_url` in the spec.

Smoke-tested on 2026-11-23 with Trader `6f4c276`: a single run
(`emax --trader 127.0.0.1:19100 --instrument EURUSD --interval h1 --from 2014-01-01 --to 2014-04-01 --short 5 --long 20 --stop 0.01`)
exited 0 and printed `run <RunID>: completed` and a one-line JSON summary in which
money values are `{"amount","currency"}` objects. The full grid and one OOS run
then completed in about 13 seconds.
