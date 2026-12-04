package ledger

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rustyeddy/investor/internal/portfolio"
)

// variantOf copies the WFA-01 package to dir under a new id and rolling
// experiment, edits its experiment.json with edit, and re-signs it.
func variantOf(t *testing.T, root, dir, id, rolling string, edit func(m map[string]any)) {
	t.Helper()
	src := filepath.Join(root, filepath.FromSlash(wfa01Dir))
	dst := filepath.Join(root, filepath.FromSlash(dir))
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{portfolio.ArchiveFile, portfolio.NotesFile} {
		os.Remove(filepath.Join(dst, name))
	}
	p := filepath.Join(dst, portfolio.ManifestFile)
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	m["id"], m["rolling"] = id, rolling
	spec := m["spec"].(map[string]any)
	spec["id"] = id
	edit(m)
	if data, err = json.MarshalIndent(m, "", "  "); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	resign(t, dst)
}

func comparePortfolio(t *testing.T) *portfolio.Repo {
	t.Helper()
	root := copyPortfolio(t)
	// The 2015 window of rolling experiment "var": the same run, recorded with
	// another Trader build and another data fingerprint.
	variantOf(t, root, "backtests/emax/EURUSD/H1/var/run1-oos2015", "var-oos2015", "var", func(m map[string]any) {
		m["provenance"].(map[string]any)["trader_build"] = "0000000"
		for _, d := range m["data"].([]any) {
			if d := d.(map[string]any); d["phase"] == "oos" {
				d["fingerprint"] = "ffff"
			}
		}
	})
	// A 2016 window the baseline does not have.
	variantOf(t, root, "backtests/emax/EURUSD/H1/var/run1-oos2016", "var-oos2016", "var", func(m map[string]any) {
		spec := m["spec"].(map[string]any)
		spec["test"] = map[string]any{"from": "2016-01-01T00:00:00Z", "to": "2017-01-01T00:00:00Z"}
	})
	r, err := portfolio.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func TestCompareAlignsWindowsAndReportsDifferences(t *testing.T) {
	repo := comparePortfolio(t)
	c, err := Compare(repo, wfa01, "var")
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != CompareVersion || len(c.Baseline.Experiments) != 1 || len(c.Variant.Experiments) != 2 || len(c.Windows) != 1 {
		t.Fatalf("comparison = %+v", c)
	}
	if len(c.Unmatched) != 1 || c.Unmatched[0].Side != "variant" || c.Unmatched[0].Experiment != "var-oos2016" {
		t.Fatalf("unmatched = %+v", c.Unmatched)
	}
	w := c.Windows[0]
	b, v := w.Baseline, w.Variant
	if !b.Reconciled || !v.Reconciled || b.RunID != wfa01OOS || v.RunID != wfa01OOS || b.Experiment != wfa01 || v.Experiment != "var-oos2015" {
		t.Fatalf("runs = %+v / %+v", b, v)
	}
	if b.Trades != 172 || b.OpenAtEnd != 1 || b.Wins != 52 || b.Losses != 119 || b.BreakEven != 1 ||
		b.Realized.Amount != "1004.69216" || b.Units.Positions != 173 || b.SpreadTrades != 0 || len(b.Spread) != 0 || b.AtMid != nil {
		t.Fatalf("baseline = %+v", b)
	}
	// The run predates Trader's net return and drawdown figures: not recorded,
	// so there is no delta for them, but the rest compares.
	if b.NetReturnPct != "" || b.MaxDrawdownPct != "" || w.Delta.NetReturnPct != "" || w.Delta.Realized != "0 USD" || *w.Delta.Trades != 0 {
		t.Fatalf("delta = %+v", w.Delta)
	}
	if len(b.Exits) != 2 || b.Exits[0].Cause != "stop loss" || b.Exits[0].Trades != 9 || b.Exits[1].Trades != 163 {
		t.Fatalf("exits = %+v", b.Exits)
	}
	kinds := map[string]string{}
	for _, d := range w.Differences {
		kinds[d.Field] = d.Kind
	}
	if len(kinds) != 2 || kinds["data.fingerprint"] != Limits || kinds["trader_build"] != Provenance || w.Comparable {
		t.Fatalf("differences = %+v", w.Differences)
	}
	if ag := c.Aggregate; ag == nil || ag.Windows != 1 || ag.Baseline.Trades != 172 || ag.Variant.Realized.Amount != "1004.69216" ||
		ag.Baseline.MeanNetReturnPct != "" || !strings.Contains(ag.Basis, "10000 USD") {
		t.Fatalf("aggregate = %+v", c.Aggregate)
	}
	if err := CompareVerdict(c); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := WriteComparison(&out, c); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Run comparison v1", "unmatched: variant var-oos2016 has [2016-01-01, 2017-01-01)",
		"Window [2015-01-01, 2016-01-01): NOT COMPARABLE", "net return %", "not recorded", "exit: stop loss",
		"differs (limits) data.fingerprint", "differs (provenance) trader_build", "Aggregate over 1 windows"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("report lacks %q:\n%s", want, out.String())
		}
	}
}

func TestCompareResolvesSidesAndRefusesUnknownOnes(t *testing.T) {
	repo := comparePortfolio(t)
	all, err := repo.List()
	if err != nil {
		t.Fatal(err)
	}
	if es, err := Resolve(all, "var-oos2016"); err != nil || len(es) != 1 {
		t.Fatalf("one window: %v, %v", es, err)
	}
	if es, err := Resolve(all, "var"); err != nil || len(es) != 2 {
		t.Fatalf("rolling: %v, %v", es, err)
	}
	if _, err := Compare(repo, wfa01, "nothing"); err == nil {
		t.Fatal("an unknown side was accepted")
	}
}

// Two windows of one side with the same test window cannot be aligned.
func TestCompareRefusesASideWithTheSameWindowTwice(t *testing.T) {
	root := copyPortfolio(t)
	same := func(map[string]any) {}
	variantOf(t, root, "backtests/emax/EURUSD/H1/dup/a", "dup-a", "dup", same)
	variantOf(t, root, "backtests/emax/EURUSD/H1/dup/b", "dup-b", "dup", same)
	repo, err := portfolio.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	if _, err := Compare(repo, wfa01, "dup"); err == nil || !strings.Contains(err.Error(), "same test window") {
		t.Fatalf("err = %v", err)
	}
}

func TestCompareVerdict(t *testing.T) {
	if CompareVerdict(Comparison{}) == nil {
		t.Fatal("no aligned window passed")
	}
	c := Comparison{Windows: []Aligned{{Baseline: Metrics{Reconciled: true}, Variant: Metrics{Issues: []string{"x"}}}}}
	if err := CompareVerdict(c); err == nil || !strings.Contains(err.Error(), "1 of 2") {
		t.Fatalf("verdict = %v", err)
	}
}

func TestStopMovesAreCounted(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","order":1,"id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"10","fill_price":"0.8"}`,
		`{"seq":2,"time":"2015-01-05T01:00:00Z","order":2,"id":"sim-2","state":"submitted","reason":"trailed to 0.79"}`,
		`{"seq":3,"time":"2015-01-05T02:00:00Z","order":3,"state":"requested","instrument":"AUDUSD","action":"amend","stop_loss":"0.795"}`,
		`{"seq":4,"time":"2015-01-05T02:00:00Z","order":3,"id":"sim-3","state":"filled","instrument":"AUDUSD","action":"amend","reason":"stop 0.79 to 0.795"}`,
		`{"seq":5,"time":"2015-01-05T03:00:00Z","order":4,"state":"requested","instrument":"AUDUSD","action":"amend","stop_loss":"0.9"}`,
		`{"seq":6,"time":"2015-01-05T03:00:00Z","order":4,"id":"sim-4","state":"rejected","instrument":"AUDUSD","action":"amend","reason":"stop above the market"}`,
		`{"seq":7,"time":"2015-01-05T04:00:00Z","order":2,"id":"sim-2","state":"submitted"}`,
	), usdResult(0, 0, 0, 0, "0", `[{"instrument":"AUDUSD","direction":"long","units":"10","entry_price":"0.8"}]`))
	if got := r.StopMoves; got != (StopMoves{AmendsRequested: 2, AmendsApplied: 1, AmendsRefused: 1, Trailed: 1}) || !r.Reconciled {
		t.Fatalf("stop moves = %+v, run = %+v", got, r)
	}
}
