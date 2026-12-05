package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/rustyeddy/investor/internal/ledger"
	"github.com/rustyeddy/investor/internal/market"
	"github.com/rustyeddy/investor/internal/portfolio"
	"github.com/rustyeddy/investor/internal/wfa"
)

// newPortfolioCommand is `investor portfolio`: reading archived experiments in the
// Portfolio repository and archiving runs into an experiment's worktree. All logic
// is in internal/portfolio.
func newPortfolioCommand(stdout io.Writer) *cobra.Command {
	root := os.Getenv(portfolio.RootEnv)
	if root == "" {
		root = portfolio.DefaultRoot
	}
	cmd := &cobra.Command{
		Use:   "portfolio",
		Short: "Read and archive experiments in the Portfolio repository",
		Long: "Lists, summarizes and opens archived experiment packages, verifying every file against the package's\n" +
			"checksums.sha256; only archive writes, and only into an experiment's worktree. See docs/portfolio.md.",
	}
	cmd.PersistentFlags().StringVar(&root, "root", root, "Portfolio checkout or worktree; for archive, the main checkout (default from "+portfolio.RootEnv+")")
	withRepo := func(f func(*portfolio.Repo, []string) error) func(*cobra.Command, []string) error {
		return func(_ *cobra.Command, args []string) error {
			repo, err := portfolio.Open(root)
			if err != nil {
				return err
			}
			defer repo.Close()
			return f(repo, args)
		}
	}
	encode := func(v any) error {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}

	list := &cobra.Command{
		Use:   "list",
		Short: "List experiments with their status, completeness and problems",
		Args:  cobra.NoArgs,
		RunE: withRepo(func(repo *portfolio.Repo, _ []string) error {
			all, err := repo.List()
			if err != nil {
				return err
			}
			return printList(stdout, all)
		}),
	}
	summary := &cobra.Command{
		Use:   "summary <experiment-id> [run-id]",
		Short: "Print an experiment, or one of its runs, as JSON",
		Args:  cobra.RangeArgs(1, 2),
		RunE: withRepo(func(repo *portfolio.Repo, args []string) error {
			if len(args) == 1 {
				e, err := repo.Experiment(args[0])
				if err != nil {
					return err
				}
				return encode(e)
			}
			_, run, err := repo.Run(args[0], args[1])
			if err != nil {
				return err
			}
			return encode(run)
		}),
	}
	cat := &cobra.Command{
		Use:   "cat <experiment-id> <run-id> <" + strings.Join(portfolio.Artifacts, "|") + ">",
		Short: "Write one verified Trader file of a run to stdout",
		Args:  cobra.ExactArgs(3),
		RunE: withRepo(func(repo *portfolio.Repo, args []string) error {
			f, err := repo.OpenArtifact(args[0], args[1], args[2])
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.Copy(stdout, f)
			return err
		}),
	}
	reconcile := &cobra.Command{
		Use:   "reconcile <experiment-id> <run-id>",
		Short: "Reconcile a run's archived account journal with its recorded summary; print the equity curve as JSON",
		Args:  cobra.ExactArgs(2),
		RunE: withRepo(func(repo *portfolio.Repo, args []string) error {
			curve, err := repo.Reconcile(args[0], args[1])
			if err != nil {
				return err
			}
			return json.NewEncoder(stdout).Encode(curve)
		}),
	}
	var ledgerJSON bool
	ledgerCmd := &cobra.Command{
		Use:   "ledger <experiment-id> [run-id...]",
		Short: "Assemble a run's trades from its verified fills and reconcile them with Trader",
		Long: "Pairs each run's recorded open and close fills into trades, with exit cause, hold time, realized\n" +
			"P&L and spread cost where recorded, keeps open positions separate, and reconciles the trades with\n" +
			"Trader's result. Prints a summary, or the versioned ledger with --json. Exits non-zero when any run\n" +
			"is not assembled or does not reconcile. See docs/portfolio.md#trade-ledger.",
		Args: cobra.MinimumNArgs(1),
		RunE: withRepo(func(repo *portfolio.Repo, args []string) error {
			l, err := ledger.Build(repo, args[0], args[1:]...)
			if err != nil {
				return err
			}
			if ledgerJSON {
				err = encode(l)
			} else {
				err = ledger.WriteSummary(stdout, l)
			}
			if err != nil {
				return err
			}
			return ledger.Verdict(l)
		}),
	}
	ledgerCmd.Flags().BoolVar(&ledgerJSON, "json", false, "print the versioned ledger as JSON")
	var clusterJSON bool
	opts := ledger.ClusterOptions{Seed: ledger.DefaultSeed, Shuffles: ledger.DefaultShuffles}
	clustersCmd := &cobra.Command{
		Use:   "clusters <experiment-id> [run-id...]",
		Short: "Measure when a run's wins and losses came: streaks, weeks, drawdowns and a seeded shuffle",
		Long: "Orders each run's ledger trades by close time and reports win, loss and scratch counts, streaks,\n" +
			"weekly realized P&L, drawdowns of Trader's equity series and of realized P&L alone, and how the\n" +
			"streaks and worst week compare with the same outcomes shuffled across the run's close times.\n" +
			"By default the experiment's out-of-sample runs. Exits non-zero unless every run is analysed.\n" +
			"See docs/portfolio.md#win-and-loss-clustering.",
		Args: cobra.MinimumNArgs(1),
		RunE: withRepo(func(repo *portfolio.Repo, args []string) error {
			if opts.Shuffles < 0 {
				return fmt.Errorf("--shuffles must not be negative")
			}
			c, err := ledger.BuildClusters(repo, args[0], opts, args[1:]...)
			if err != nil {
				return err
			}
			if clusterJSON {
				err = encode(c)
			} else {
				err = ledger.WriteClusterSummary(stdout, c)
			}
			if err != nil {
				return err
			}
			return ledger.ClusterVerdict(c)
		}),
	}
	clustersCmd.Flags().BoolVar(&clusterJSON, "json", false, "print the versioned result as JSON")
	clustersCmd.Flags().Uint64Var(&opts.Seed, "seed", ledger.DefaultSeed, "seed of the shuffle comparison")
	clustersCmd.Flags().IntVar(&opts.Shuffles, "shuffles", ledger.DefaultShuffles, "number of shuffles per run; 0 skips the comparison")
	var compareJSON bool
	compare := &cobra.Command{
		Use:   "compare <baseline> <variant>",
		Short: "Compare a variant's out-of-sample runs with a baseline's, window by window",
		Long: "Aligns the out-of-sample runs of two experiments, or of two rolling experiments' windows, by test\n" +
			"window, and sets their net return, equity drawdown, trades, position sizes, estimated spread cost,\n" +
			"exit causes and stop moves side by side, with every recorded difference in instrument, data,\n" +
			"capital, execution settings, design and builds. Prints a report, or the versioned comparison with\n" +
			"--json. Exits non-zero when no window aligns or a compared run does not reconcile. See\n" +
			"docs/portfolio.md#run-comparison.",
		Args: cobra.ExactArgs(2),
		RunE: withRepo(func(repo *portfolio.Repo, args []string) error {
			c, err := ledger.Compare(repo, args[0], args[1])
			if err != nil {
				return err
			}
			if compareJSON {
				err = encode(c)
			} else {
				err = ledger.WriteComparison(stdout, c)
			}
			if err != nil {
				return err
			}
			return ledger.CompareVerdict(c)
		}),
	}
	compare.Flags().BoolVar(&compareJSON, "json", false, "print the versioned comparison as JSON")
	var pathsJSON bool
	var pathsTrader string
	pathsCmd := &cobra.Command{
		Use:   "paths <experiment-id> [run-id...]",
		Short: "Measure each trade's path between entry and exit against the run's verified bars",
		Long: "Reads each run's bars from Trader's REST API with the request the data preflight made, checks them\n" +
			"against the fingerprint the run's data check recorded, and measures every ledger trade's holding time,\n" +
			"maximum favorable and adverse excursion and giveback from its actual fills, with bounds where a fill\n" +
			"falls inside a bar. By default the experiment's out-of-sample runs. Prints a summary, or the versioned\n" +
			"result with --json. Exits non-zero unless every run is measured. See docs/portfolio.md#trade-paths.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			repo, err := portfolio.Open(root)
			if err != nil {
				return err
			}
			defer repo.Close()
			source := func(sp wfa.Spec) (market.Source, error) { return sp.Source(pathsTrader, os.Getenv) }
			p, err := ledger.BuildPaths(c.Context(), repo, args[0], source, args[1:]...)
			if err != nil {
				return err
			}
			if pathsJSON {
				err = encode(p)
			} else {
				err = ledger.WritePathsSummary(stdout, p)
			}
			if err != nil {
				return err
			}
			return ledger.PathsVerdict(p)
		},
	}
	pathsCmd.Flags().BoolVar(&pathsJSON, "json", false, "print the versioned result as JSON")
	pathsCmd.Flags().StringVar(&pathsTrader, "trader", "", "Trader API base URL, overriding trader_api.base_url in the experiment's spec")
	var entriesJSON bool
	var entriesTrader string
	entriesCmd := &cobra.Command{
		Use:   "entries <experiment-id> [run-id...]",
		Short: "Group trades by entry conditions known at the decision: spread to ATR, volatility, MA slope",
		Long: "Reads each run's bars from Trader's REST API, verified against the experiment's data checks (the\n" +
			"window, and the window before it for history), computes each trade's entry features from bars available\n" +
			"at its decision cutoff only, and groups the trades into terciles per feature with counts, realized P&L\n" +
			"and loss concentration. Exploratory. By default the experiment's out-of-sample runs. Prints a summary,\n" +
			"or the versioned result with --json. Exits non-zero unless every run is measured. See\n" +
			"docs/portfolio.md#entry-conditions.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			repo, err := portfolio.Open(root)
			if err != nil {
				return err
			}
			defer repo.Close()
			source := func(sp wfa.Spec) (market.Source, error) { return sp.Source(entriesTrader, os.Getenv) }
			x, err := ledger.BuildEntries(c.Context(), repo, args[0], source, args[1:]...)
			if err != nil {
				return err
			}
			if entriesJSON {
				err = encode(x)
			} else {
				err = ledger.WriteEntriesSummary(stdout, x)
			}
			if err != nil {
				return err
			}
			return ledger.EntriesVerdict(x)
		},
	}
	entriesCmd.Flags().BoolVar(&entriesJSON, "json", false, "print the versioned result as JSON")
	entriesCmd.Flags().StringVar(&entriesTrader, "trader", "", "Trader API base URL, overriding trader_api.base_url in the experiment's spec")
	var riskJSON bool
	riskCmd := &cobra.Command{
		Use:   "risk <experiment-id> [run-id...]",
		Short: "Audit how each run's risk was planned and what it turned into",
		Long: "Reads each run's journal and account journal and reports, per trade, the requested stop, Trader's\n" +
			"sizing (units, binding limit, planned risk, risk at the bound and at fill), realized P&L as a multiple\n" +
			"of planned risk and any recorded excess loss; per run, the settings in force, sizing by binding limit,\n" +
			"rejections by reason, the risk-multiple distribution, excess losses, the unrealized range and the most\n" +
			"positions open at once. Every figure is Trader's recorded value, a count, a ratio of recorded values or a\n" +
			"distance between recorded prices; what the archive does not record is reported as unavailable. By default\n" +
			"the experiment's out-of-sample runs. Prints a summary, or the versioned result with --json. Exits non-zero\n" +
			"unless every run is analysed. See docs/portfolio.md#risk-and-exposure.",
		Args: cobra.MinimumNArgs(1),
		RunE: withRepo(func(repo *portfolio.Repo, args []string) error {
			x, err := ledger.BuildRisk(repo, args[0], args[1:]...)
			if err != nil {
				return err
			}
			if riskJSON {
				err = encode(x)
			} else {
				err = ledger.WriteRiskSummary(stdout, x)
			}
			if err != nil {
				return err
			}
			return ledger.RiskVerdict(x)
		}),
	}
	riskCmd.Flags().BoolVar(&riskJSON, "json", false, "print the versioned result as JSON")
	var packagePath string
	archive := &cobra.Command{
		Use:   "archive <worktree> <report.json>",
		Short: "Copy a report's finished Trader runs into the experiment's worktree",
		Long: "Copies the report as experiment.json and each Trader run it names, byte for byte, from\n" +
			"<root>/" + portfolio.IngressDir + " into a package in <worktree>, which must be a linked worktree of --root\n" +
			"on branch " + portfolio.BranchPrefix + "<experiment-id>. A new experiment needs --path. A partial package that already\n" +
			"has the report's id is completed without changing anything in it, and only if that makes it complete.\n" +
			"Nothing is committed.",
		Args: cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			report, err := os.ReadFile(args[1])
			if err != nil {
				return err
			}
			e, rec, err := portfolio.Archive(portfolio.ArchiveRequest{Portfolio: root, Worktree: args[0], Report: report, Path: packagePath})
			if err != nil {
				return err
			}
			return printArchive(stdout, e, rec)
		},
	}
	archive.Flags().StringVar(&packagePath, "path", "", "new package: backtests/<strategy>/<INSTRUMENT>/<Interval>/<experiment>/<run>")
	cmd.AddCommand(list, summary, cat, reconcile, ledgerCmd, clustersCmd, compare, pathsCmd, entriesCmd, riskCmd, archive)
	return cmd
}

// printList writes one line per experiment, then each experiment's problems.
func printList(w io.Writer, all []portfolio.Experiment) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tEVIDENCE\tSTATUS\tSTRATEGY\tINSTRUMENT\tINTERVAL\tRUNS\tNOTES\tPATH")
	for _, e := range all {
		notes := "missing"
		if e.Notes {
			notes = "present"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d/%d complete\t%s\t%s\n", orDash(e.ID), e.Evidence, orDash(e.Status),
			orDash(e.Strategy), orDash(e.Instrument), orDash(e.Interval), e.CompleteRunCount(), len(e.Runs), notes, e.Path)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, e := range all {
		for _, p := range e.Problems {
			fmt.Fprintf(w, "%s: %s\n", orDash(e.ID), p)
		}
	}
	return nil
}

// printArchive says what was archived and how complete the package now is.
func printArchive(w io.Writer, e portfolio.Experiment, rec portfolio.ArchiveRecord) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RUN\tTRADER STATUS\tCOPIED\tMISSING")
	for _, run := range rec.Runs {
		var copied []string
		for _, f := range run.Files {
			if f.Origin == portfolio.OriginCopied {
				copied = append(copied, f.Name)
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", run.RunID, orDash(run.TraderStatus),
			orDash(strings.Join(copied, ",")), orDash(strings.Join(run.Missing, ",")))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "%s: evidence %s, %d/%d runs complete, at %s (not committed)\n",
		e.ID, e.Evidence, e.CompleteRunCount(), len(e.Runs), e.Path)
	return err
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
