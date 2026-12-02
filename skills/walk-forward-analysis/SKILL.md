---
name: walk-forward-analysis
description: Design, run, and interpret reproducible historical backtests and walk-forward experiments for Investor.
---

# Walk-forward analysis

Use the [WFA guide](../../docs/wfa.md) for spec fields and commands, and the
[Portfolio guide](../../docs/portfolio.md) for reconciliation and archiving.
Load the relevant instructions through an authorized tool when available.

## Design the experiment

- State the research question, baseline, what could disprove the hypothesis,
  and what result would justify another test.
- Record the strategy family and revision, instruments, interval, data source,
  windows, grid, eligibility and selection rules, execution assumptions, and
  effective risk settings. Use a single configuration for a fixed baseline.
- Define training and out-of-sample windows before reviewing results. Keep any
  reserved holdout outside the experiment. Record prior exposure to evaluation
  data. Freeze the spec and decision criteria in the research record before
  launch and use the operator's approved research scope.

## Run and verify

- Use `investor wfa run` for one train/test pair or `investor wfa rolling` for
  a fixed schedule. Use the approved spec and a fresh output ID. Investor
  runs the training grid and selects using training results alone. Trader
  supplies the authoritative fills, sizing, accounting, and RunIDs.
- Check the data preflight, window dates, effective settings, and every run
  status. Record failed, incomplete, and no-selection windows with their
  reasons. If a required run or journal is missing or fails verification,
  report the affected conclusion as blocked and preserve the available evidence.
- Reconcile the account journals, then archive finalized evidence using
  `investor portfolio archive` when authorized. Cite the experiment ID, RunIDs,
  and versioned artifact paths. Use Portfolio checksums to verify the cited
  evidence.

## Interpret and hand off

- Report the selection and key outcomes by window, including net return, max
  drawdown, trade count, and comparison to the declared baseline. State how
  aggregate returns were calculated and label hypothetical compounding.
- Distinguish measured outcomes from explanations. Note how much the verdict
  depends on one window, low trade counts, or incomplete cost assumptions.
- The researcher who oversaw the run can write the first analysis. Hand the
  frozen spec, evidence, and draft conclusion to a separate challenge pass.
  Record who performed the review and where the reviewer disagreed.
- Turn any post-result rule change into a new hypothesis with a new experiment
  ID. Treat the results that motivated it as exploratory evidence and use data
  unseen for that change to evaluate it.

Use this procedure for historical research within the tools and permissions
provided by the host. When the runner or evidence is unavailable, return the
spec or analysis you can support and identify the blocked step.
