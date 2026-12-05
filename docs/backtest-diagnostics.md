# Backtest Diagnostics

Backtest Diagnostics are five `investor portfolio` commands that study finished
backtests offline, from archived Portfolio evidence, without rerunning anything.
They answer what a run's trades did, when its gains and losses came, what the
trades had in common at entry and along the way, and how a variant differs from
a baseline window by window. Everything they report is descriptive. A pattern
they show is a hypothesis to test in a new backtest on unseen data, not a result.

Each command prints a human summary, or with `--json` a versioned result from the
same Go calculation. None writes anything, and none submits or simulates an
order.

A zero exit is not a clean result. Each command fails only on the run-level
condition below. Window- and trade-level limits are reported in the output, and
the caller must read them in the text or JSON.

| Command | Exits non-zero when | Reported, with a zero exit |
| --- | --- | --- |
| `ledger` | any run is not assembled or does not reconcile | notes, such as quote currencies read from a name; trades paired by instrument |
| `clusters` | any run is not analysed | equity drawdowns `unavailable`, with the reason |
| `compare` | no window aligns, or a compared run does not reconcile | windows that are `unverified` or `not comparable`; unmatched windows; aggregate coverage notes |
| `paths` | any run is not measured | trades not measured, flagged, or with bounds instead of exact excursions |
| `entries` | any run is not measured | trades with no features (`missing`, with the reason); flags; unverified history |
| `risk` | any run is not analysed | figures the archive does not record (`unavailable`, with the reason) | The details of every calculation are in the
[Portfolio guide](portfolio.md); this page is how to use them together.

## The commands

| Command | Question | Needs | Output version |
| --- | --- | --- | --- |
| [`ledger <experiment> [run...]`](portfolio.md#trade-ledger) | What trades did each run make, and do they add up to Trader's result? | Archived `run.json` and `events.jsonl` | `ledger_version` 1 |
| [`clusters <experiment> [run...]`](portfolio.md#win-and-loss-clustering) | Did wins and losses cluster in streaks or weeks more than a shuffle of the same outcomes would? Where were the drawdowns? | The ledger, plus `account.jsonl` for equity drawdowns | `cluster_version` 1 |
| [`compare <baseline> <variant>`](portfolio.md#run-comparison) | How does a variant differ from a baseline, window by window, and can the windows be compared at all? | The ledger and run results of both sides | `compare_version` 1 |
| [`paths <experiment> [run...]`](portfolio.md#trade-paths) | How far did each trade go for and against it between entry and exit, and how much did the exit give back? | The ledger, plus verified bars of the run's window from Trader | `paths_version` 1 |
| [`entries <experiment> [run...]`](portfolio.md#entry-conditions) | What did the market look like at each entry decision, and how did trades in each condition do? | The ledger, plus verified bars of the run's window and the window before it from Trader | `entries_version` 1 |
| [`risk <experiment> [run...]`](portfolio.md#risk-and-exposure) | How was each trade's risk planned, what did it turn into, and how did equity move against balance? | The ledger, `run.json` settings, and `account.jsonl` for the account figures | `risk_version` 1 |

`<experiment>` is an experiment id from `investor portfolio list`; for `compare`,
either side may also be a rolling experiment id, which takes all its windows.
`clusters`, `paths`, `entries` and `risk` take the experiment's out-of-sample runs unless
RunIDs are named.

## Data requirements

- **Archived evidence.** The commands read only packages whose files verify
  against `checksums.sha256` (see [Reading the repository](portfolio.md#reading-the-repository)).
  The Portfolio root is `/srv/portfolio` unless `--root` or
  `INVESTOR_PORTFOLIO_ROOT` names another checkout or worktree. A run whose ledger
  does not reconcile with Trader's result is reported, and not analysed further by
  any command.
- **Bars, for `paths` and `entries` only.** These read bars from Trader's REST API:
  `--trader <url>`, or the experiment spec's `trader_api` (the token comes from the
  spec's `token_env`, by default `TRADER_API_TOKEN`). They are read with the
  request the run's data preflight made. They must reproduce the fingerprint that
  the data check in `experiment.json` recorded, or the run is not measured. So a
  run archived without a fingerprinted data check cannot be measured. A Trader
  serving a different revision of the data fails the check rather than giving
  different numbers. `entries` also verifies the history before the window
  against the data check that ends where it begins (for a test window, its
  training window).
- **No Trader process is needed** for `ledger`, `clusters`, `compare` and `risk`.
- **Older runs.** Runs archived before Trader recorded some fields have less to
  say. Without `open_order`, closes pair by instrument and are flagged. Without
  `spread`, there is no cost estimate. Without settings or a net return, those
  figures are reported as not recorded. Without planned risk (journals before
  Trader #749), `risk` has no risk multiples or excess losses for those trades.
  Nothing missing is ever read as zero.

## A post-mortem, in order

1. **List and pick.** Run `investor portfolio list`. Note the experiment ids and
   check that their evidence is `complete`.
2. **Ledger.** `investor portfolio ledger <id>` for each window. Every run must
   reconcile; stop and report any that does not.
3. **Compare**, when there is a variant. `investor portfolio compare <baseline>
   <variant>`. Check that each window is `verified`; read any `limits`, `design`
   and `provenance` differences before reading results. A post-mortem of a
   single experiment skips this step.
4. **Clusters.** `investor portfolio clusters <id>` per window. Check whether the
   worst streaks and weeks are inside the shuffled range before calling anything a
   cluster.
5. **Risk.** `investor portfolio risk <id>` per window. Check how stop-outs
   compare with the planned risk (multiples near −1), how often and by how much
   losses exceeded plan, and which figures are unavailable for older runs.
6. **Paths and entries.** With a Trader serving the archived data,
   `investor portfolio paths --trader <url> <id>` and
   `investor portfolio entries --trader <url> <id>` per window. Check that every
   run's bars matched their data check and how many trades were not measured or
   flagged.
7. **Write it up.** Tie every figure to its RunID and window. Separate what
   repeated in every window from what happened once. Write each candidate
   explanation as a hypothesis with the test that would refute it, on data the
   post-mortem has not seen.

The [backtest post-mortem skill](../skills/backtest-post-mortem/SKILL.md) is this
procedure for an agent, with its evidence checks and report format. A worked
example is Portfolio's
[`research/postmortem-mrv-audusd-h1-trail-53`](https://github.com/rustyeddy/portfolio/tree/main/research/postmortem-mrv-audusd-h1-trail-53).

## Rules that hold for all of them

- Trader is authoritative for fills, realized P&L and equity. The commands
  reconcile with it and never recompute its accounting.
- Archived evidence is read-only. A post-mortem goes in a new `research/` package
  in Portfolio, which cites the archived packages it used.
- Keep reserved holdouts (the 2023+ period for the AUD/USD studies) out of a
  post-mortem.
