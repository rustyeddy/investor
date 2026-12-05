---
name: backtest-post-mortem
description: Explain a finished backtest or a baseline-versus-variant study from archived Portfolio evidence with the Backtest Diagnostics, and turn what repeats into hypotheses for a fresh test.
---

# Backtest post-mortem

Use the [Backtest Diagnostics guide](../../docs/backtest-diagnostics.md) for the
commands and their data requirements, and the
[Portfolio guide](../../docs/portfolio.md) for how each figure is calculated.
A worked example is Portfolio's
`research/postmortem-mrv-audusd-h1-trail-53`
([Portfolio #22](https://github.com/rustyeddy/portfolio/pull/22)).

## Scope it first

- Name the question, the experiments (a baseline and, if comparing, a variant),
  and their test windows. Use archived, complete packages only. Rerun nothing.
- Keep reserved holdouts out. Record any evaluation data already seen.
- Prepare a Portfolio branch and worktree for a new `research/<topic>-<issue>/`
  package before running anything. Write a `run.sh` there that produces every
  output file. Never write into an archived experiment package.

## Run and check the evidence, in order

1. `investor portfolio list`: each package's evidence is `complete`.
2. `investor portfolio ledger <id> <oos-run>` per window: every run reconciles
   with Trader. A run that does not reconcile blocks every conclusion about it;
   report it and stop there for that window.
3. Only when there is a variant: `investor portfolio compare <baseline>
   <variant>`. Every window should be `verified`. For an `unverified` or `not
   comparable` window, say which fact is missing or differs, and leave it out of
   conclusions. Note `design` and `provenance` differences; selection may differ
   between the sides. A single-experiment post-mortem goes on to step 4 once its
   ledgers reconcile.
4. `investor portfolio clusters <id>` per window: whether streaks and worst weeks
   sit inside the shuffled range.
5. `investor portfolio risk <id>` per window: how stop-outs compare with the
   planned risk, how often losses exceeded plan, and which figures are
   `unavailable`. Report an unavailable figure as unavailable, never as zero.
6. `investor portfolio paths --trader <url> <id>` and
   `investor portfolio entries --trader <url> <id>` per window, with a Trader
   serving the archived data: every run's bars match its data check, both window
   and history. Count trades not measured, flagged or missing features, and keep
   bounded excursions apart from exact ones.

A zero exit is not a clean result: read each command's window- and trade-level
limits in its output (the guide lists them).

Save in `out/` the minimum evidence that the write-up stands on:

| Command | Save |
| --- | --- |
| `list` | the text rows of the packages used, as the evidence state at the time |
| `ledger` | the text summary (its inputs are in the verified archive) |
| `compare`, `clusters`, `risk`, `paths`, `entries` | the text summary, and the `--json` result the collation and write-up read |

Also save the SHA-256 of each package's `checksums.sha256`. Rerun `run.sh` from
scratch and confirm the outputs are byte-identical before relying on them.
Collating outputs into cross-window tables is fine. Compute any new numeric
metric in Investor's Go tools, not in the write-up or an ad hoc script. If a
figure you need is missing, name the tool change instead of estimating it.

## Interpret

- Read every result window by window. Call a finding repeated only when it holds
  in every window, and give each window's value. Report what did not repeat as
  plainly as what did.
- Distinguish measured outcomes, explanations and decisions. Tie every figure to
  its window and RunID.
- Treat clusters and entry groups as exploratory. Do not call a streak or a
  condition meaningful when the shuffle or the other windows do not support it.
- Write each candidate explanation as a hypothesis: the evidence, the rule change
  it implies, the unseen data that would test it, and the result that would
  refute it. Fix the rule before anyone sees a result. Name the caveats that
  could make it wrong.
- Say what research decision the evidence supports: what to stop, what not to
  build, and at most one or two fresh tests. A post-mortem never activates,
  retires or tunes a strategy.

## Report format

The package's `README.md` has these sections, in order:

1. **Question and scope:** the experiments, windows, holdout status, and the
   exploratory label.
2. **Inputs:** a table of window, packages and RunIDs; package checksums
   (`out/inputs.sha256`); data fingerprints; the Investor and Trader revisions and
   the output versions.
3. **Reproduce:** the `run.sh` command and the confirmation of byte-identical
   reruns.
4. **Evidence checks:** reconciliation, comparability, and measured, flagged and
   missing counts.
5. **What repeated in every window.**
6. **What did not repeat.**
7. **Hypotheses worth a fresh test:** each with what would refute it.
8. **Research decisions this supports.**
9. **Limits.**

Open a Portfolio PR for the package. Hand the draft to a separate challenge pass
before treating any hypothesis as accepted, and record where the reviewer
disagreed.
