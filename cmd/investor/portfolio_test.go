package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/rustyeddy/investor/internal/ledger"
	"github.com/rustyeddy/investor/internal/portfolio"
)

const (
	testPortfolio = "../../internal/portfolio/testdata/portfolio"
	wfa01         = "wfa01-emax-eurusd-h1-run1"
	wfa01OOS      = "run_01M8600S0W2PX33XJXVGXV770B"
)

func portfolioCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := execute(context.Background(), append([]string{"portfolio", "--root", testPortfolio}, args...), &out, &errOut)
	return out.String(), err
}

func TestPortfolioList(t *testing.T) {
	out, err := portfolioCmd(t, "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{wfa01, "wfa02-emax-eurusd-h1-run1", "partial", "0/9 complete", "backtests/emax/EURUSD/H1/wfa01/run1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list output lacks %q:\n%s", want, out)
		}
	}
}

func TestPortfolioSummaryAndCat(t *testing.T) {
	out, err := portfolioCmd(t, "summary", wfa01, wfa01OOS)
	if err != nil {
		t.Fatal(err)
	}
	var run portfolio.Run
	if err := json.Unmarshal([]byte(out), &run); err != nil || run.RunID != wfa01OOS || run.Evidence != portfolio.Partial {
		t.Fatalf("summary = %s, err = %v", out, err)
	}
	out, err = portfolioCmd(t, "cat", wfa01, wfa01OOS, portfolio.RunFile)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(out))
	for _, f := range run.Files {
		if f.Name == portfolio.RunFile && f.State != portfolio.Verified {
			t.Fatalf("run.json is %s", f.State)
		}
	}
	if !strings.HasPrefix(hex.EncodeToString(sum[:]), "35825657") {
		t.Fatalf("cat run.json hashed to %x", sum)
	}
}

func TestPortfolioRefusesMissingEvidence(t *testing.T) {
	for _, args := range [][]string{
		{"cat", wfa01, wfa01OOS, portfolio.AccountFile},
		{"reconcile", wfa01, wfa01OOS},
		{"summary", "no-such-experiment"},
		{"cat", wfa01, wfa01OOS, "../experiment.json"},
	} {
		if out, err := portfolioCmd(t, args...); err == nil || out != "" {
			t.Fatalf("%v: output %q, err %v", args, out, err)
		}
	}
}

func TestPortfolioArchiveNeedsAWorktree(t *testing.T) {
	report := testPortfolio + "/backtests/emax/EURUSD/H1/wfa01/run1/experiment.json"
	for _, args := range [][]string{
		{"archive", t.TempDir(), report},
		{"archive", t.TempDir(), "no-such-report.json"},
		{"archive", t.TempDir()},
	} {
		if out, err := portfolioCmd(t, args...); err == nil || out != "" {
			t.Fatalf("%v: output %q, err %v", args, out, err)
		}
	}
}

func TestPrintArchive(t *testing.T) {
	var out bytes.Buffer
	e := portfolio.Experiment{ID: "x", Path: "backtests/p", Evidence: portfolio.Partial, Runs: []portfolio.Run{{}}}
	rec := portfolio.ArchiveRecord{Runs: []portfolio.ArchivedRun{{RunID: "run_1", TraderStatus: "failed",
		Files:   []portfolio.ArchivedFile{{Name: "run.json", Origin: portfolio.OriginCopied}, {Name: "events.jsonl", Origin: portfolio.OriginArchived}},
		Missing: []string{"account.jsonl"}}}}
	if err := printArchive(&out, e, rec); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"run_1", "failed", "account.jsonl", "x: evidence partial, 0/1 runs complete, at backtests/p (not committed)"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "events.jsonl") {
		t.Fatal("a file that was already archived is not listed as copied")
	}
}

func TestPortfolioLedger(t *testing.T) {
	out, err := portfolioCmd(t, "ledger", wfa01, wfa01OOS)
	if err != nil || !strings.Contains(out, "1004.69216 USD") || !strings.Contains(out, "1 of 1 runs assembled; 1 of them reconcile") {
		t.Fatalf("ledger = %v:\n%s", err, out)
	}
	out, err = portfolioCmd(t, "ledger", "--json", wfa01, wfa01OOS)
	var l ledger.Ledger
	if err != nil || json.Unmarshal([]byte(out), &l) != nil || l.Version != ledger.Version || len(l.Runs) != 1 ||
		!l.Runs[0].Reconciled || len(l.Runs[0].Trades) != 172 {
		t.Fatalf("ledger --json = %v:\n%.400s", err, out)
	}
	// The other eight runs are not archived, so the whole experiment fails.
	if out, err = portfolioCmd(t, "ledger", wfa01); err == nil || !strings.Contains(err.Error(), "8 of 9 runs") ||
		!strings.Contains(out, "not assembled") {
		t.Fatalf("ledger of a partial experiment = %v:\n%s", err, out)
	}
}

func TestPortfolioClusters(t *testing.T) {
	out, err := portfolioCmd(t, "clusters", "--seed", "3", "--shuffles", "50", wfa01)
	if err != nil || !strings.Contains(out, "seed 3, 50 shuffles") || !strings.Contains(out, "172 trades: 52 wins, 119 losses, 1 scratches") ||
		!strings.Contains(out, "equity drawdown: unavailable") {
		t.Fatalf("clusters = %v:\n%s", err, out)
	}
	out, err = portfolioCmd(t, "clusters", "--json", "--shuffles", "0", wfa01)
	var c ledger.Clusters
	if err != nil || json.Unmarshal([]byte(out), &c) != nil || c.Version != ledger.ClusterVersion || c.Seed != ledger.DefaultSeed ||
		len(c.Runs) != 1 || c.Runs[0].Shuffle != nil || c.Runs[0].RunID != wfa01OOS {
		t.Fatalf("clusters --json = %v:\n%.400s", err, out)
	}
	// A training run has no account journal or run.json in the fixture: not analysed.
	if _, err := portfolioCmd(t, "clusters", wfa01, "run_01M8600D2S5GXVTPTXP5G89AYC"); err == nil || !strings.Contains(err.Error(), "not analysed") {
		t.Fatalf("clusters of an unarchived run: %v", err)
	}
	if _, err := portfolioCmd(t, "clusters", "--shuffles", "-1", wfa01); err == nil {
		t.Fatal("negative shuffles were accepted")
	}
}

func TestPortfolioRisk(t *testing.T) {
	out, err := portfolioCmd(t, "risk", wfa01)
	if err != nil || !strings.Contains(out, "172 closed trades, 1 still open at the end") ||
		!strings.Contains(out, "unavailable: planned risk, risk multiple and excess loss") {
		t.Fatalf("risk = %v:\n%s", err, out)
	}
	out, err = portfolioCmd(t, "risk", "--json", wfa01)
	var x ledger.Risk
	if err != nil || json.Unmarshal([]byte(out), &x) != nil || x.Version != ledger.RiskVersion || len(x.Runs) != 1 ||
		x.Runs[0].RunID != wfa01OOS || len(x.Runs[0].Trades) != 172 {
		t.Fatalf("risk --json = %v:\n%.400s", err, out)
	}
	// A training run has no run.json in the fixture: not analysed, and the verdict fails.
	if _, err := portfolioCmd(t, "risk", wfa01, "run_01M8600D2S5GXVTPTXP5G89AYC"); err == nil || !strings.Contains(err.Error(), "not analysed") {
		t.Fatalf("risk of an unarchived run: %v", err)
	}
}

// An experiment compared with itself aligns its one window with no difference;
// the WFA-01 run records no execution settings, so parity is unverified.
func TestPortfolioCompare(t *testing.T) {
	out, err := portfolioCmd(t, "compare", wfa01, wfa01)
	if err != nil || !strings.Contains(out, "Window [2015-01-01, 2016-01-01): unverified") || strings.Contains(out, "differs") {
		t.Fatalf("compare = %v:\n%s", err, out)
	}
	out, err = portfolioCmd(t, "compare", "--json", wfa01, wfa01)
	var c ledger.RunComparison
	if err != nil || json.Unmarshal([]byte(out), &c) != nil || c.Version != ledger.CompareVersion || len(c.Windows) != 1 ||
		c.Windows[0].Comparability != ledger.Unverified || c.Windows[0].Delta.Realized != "0 USD" {
		t.Fatalf("compare --json = %v:\n%.400s", err, out)
	}
	if _, err = portfolioCmd(t, "compare", wfa01, "nothing"); err == nil {
		t.Fatal("an unknown variant was accepted")
	}
}

// With no Trader to read bars from, the run is reported as not measured.
func TestPortfolioPathsWithoutTrader(t *testing.T) {
	out, err := portfolioCmd(t, "paths", "--trader", "http://127.0.0.1:1", wfa01)
	if err == nil || !strings.Contains(err.Error(), "1 of 1 runs not measured") || !strings.Contains(out, "not measured: bars:") {
		t.Fatalf("paths = %v:\n%s", err, out)
	}
	out, err = portfolioCmd(t, "paths", "--json", "--trader", "http://127.0.0.1:1", wfa01)
	var p ledger.Paths
	if err == nil || json.Unmarshal([]byte(out), &p) != nil || p.Version != ledger.PathsVersion || len(p.Runs) != 1 || p.Runs[0].Measured {
		t.Fatalf("paths --json = %v:\n%.400s", err, out)
	}
}

// With no Trader to read bars from, the run is reported as not measured.
func TestPortfolioEntriesWithoutTrader(t *testing.T) {
	out, err := portfolioCmd(t, "entries", "--trader", "http://127.0.0.1:1", wfa01)
	if err == nil || !strings.Contains(err.Error(), "1 of 1 runs not measured") || !strings.Contains(out, "not measured: bars:") ||
		!strings.Contains(out, "Exploratory") {
		t.Fatalf("entries = %v:\n%s", err, out)
	}
	out, err = portfolioCmd(t, "entries", "--json", "--trader", "http://127.0.0.1:1", wfa01)
	var x ledger.Entries
	if err == nil || json.Unmarshal([]byte(out), &x) != nil || x.Version != ledger.EntriesVersion || len(x.Runs) != 1 || x.Runs[0].Measured {
		t.Fatalf("entries --json = %v:\n%.400s", err, out)
	}
}
