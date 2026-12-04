package ledger

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rustyeddy/investor/internal/portfolio"
	"github.com/rustyeddy/investor/internal/wfa"
)

var opts = ClusterOptions{Seed: 7, Shuffles: 200}

// tradeAt is a closed trade with realized amount closing at t, its exit fill
// at journal seq.
func tradeAt(id string, t time.Time, seq int, amount string) Trade {
	m := wfa.Money{Amount: amount, Currency: "USD"}
	x := m
	return Trade{Entry: Fill{ID: id}, Exits: []Fill{{ID: id + "-x", Seq: seq, Time: t, PnL: &x}}, Realized: &m}
}

// exitAt is an exit fill realizing amount at t.
func exitAt(id string, t time.Time, seq int, amount string) Fill {
	return Fill{ID: id, Seq: seq, Time: t, PnL: &wfa.Money{Amount: amount, Currency: "USD"}}
}

func reconciledRun(trades ...Trade) Run {
	return Run{RunID: "run_x", Phase: wfa.PhaseTest, AccountCurrency: "USD", Reconciled: true, Trades: trades}
}

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestClosesAreOrderedByTimeThenJournalSeq(t *testing.T) {
	at := utc("2015-01-06T10:00:00Z")
	// Listed out of order: the two closes at the same time are ordered by seq.
	rc := Cluster(reconciledRun(
		tradeAt("c", at.Add(time.Hour), 9, "3"),
		tradeAt("b", at, 8, "-2"),
		tradeAt("a", at, 5, "1"),
	), nil, nil, ClusterOptions{})
	if !rc.Analysed || rc.Sequence != "WLW" {
		t.Fatalf("sequence = %q, %+v", rc.Sequence, rc)
	}
}

func TestScratchesEndStreaksAndCountApart(t *testing.T) {
	at := utc("2015-01-06T10:00:00Z")
	var trades []Trade
	for k, amt := range []string{"1", "2", "0", "3", "-1", "-1", "0", "-1", "4", "5", "6"} {
		trades = append(trades, tradeAt(string(rune('a'+k)), at.Add(time.Duration(k)*time.Hour), k+1, amt))
	}
	rc := Cluster(reconciledRun(trades...), nil, nil, ClusterOptions{})
	if rc.Sequence != "WWSWLLSLWWW" || rc.Wins != 6 || rc.Losses != 3 || rc.Scratches != 2 {
		t.Fatalf("counts: %+v", rc)
	}
	if rc.LongestWin.Length != 3 || rc.LongestWin.Realized.Amount != "15" || !rc.LongestWin.From.Equal(at.Add(8*time.Hour)) {
		t.Fatalf("longest win = %+v", rc.LongestWin)
	}
	if rc.LongestLoss.Length != 2 || rc.LongestLoss.Realized.Amount != "-2" {
		t.Fatalf("longest loss = %+v", rc.LongestLoss)
	}
	want := []StreakCount{{1, 1}, {2, 1}, {3, 1}}
	if len(rc.WinStreaks) != 3 || rc.WinStreaks[0] != want[0] || rc.WinStreaks[1] != want[1] || rc.WinStreaks[2] != want[2] {
		t.Fatalf("win streaks = %+v", rc.WinStreaks)
	}
	if len(rc.LossStreaks) != 2 || rc.LossStreaks[0] != (StreakCount{1, 1}) || rc.LossStreaks[1] != (StreakCount{2, 1}) {
		t.Fatalf("loss streaks = %+v", rc.LossStreaks)
	}
}

func TestWeeksStartSundayAtTheNewYorkRollover(t *testing.T) {
	for _, c := range []struct{ close, week string }{
		{"2015-01-04T21:59:00Z", "2014-12-28T22:00:00Z"}, // Sunday 16:59 EST: still last week
		{"2015-01-04T22:00:00Z", "2015-01-04T22:00:00Z"}, // Sunday 17:00 EST
		{"2015-01-09T21:59:00Z", "2015-01-04T22:00:00Z"}, // Friday 16:59 EST
		{"2015-03-08T21:00:00Z", "2015-03-08T21:00:00Z"}, // Sunday 17:00 EDT, the day clocks change
		{"2015-03-08T20:59:00Z", "2015-03-01T22:00:00Z"}, // before it: the week began under EST
		{"2015-11-01T22:00:00Z", "2015-11-01T22:00:00Z"}, // Sunday 17:00 EST, back from EDT
	} {
		if got := weekStart(utc(c.close)); !got.Equal(utc(c.week)) {
			t.Errorf("week of %s = %s, want %s", c.close, got.Format(time.RFC3339), c.week)
		}
	}
	rc := Cluster(reconciledRun(
		tradeAt("a", utc("2015-01-05T10:00:00Z"), 1, "5"),
		tradeAt("b", utc("2015-01-09T21:00:00Z"), 2, "-8"),
		tradeAt("c", utc("2015-01-12T10:00:00Z"), 3, "2"),
		tradeAt("d", utc("2015-01-13T10:00:00Z"), 4, "0"),
	), nil, nil, ClusterOptions{})
	if len(rc.Weeks) != 2 || rc.LosingWeeks != 1 || rc.Weeks[0].Realized.Amount != "-3" || rc.Weeks[0].Trades != 2 ||
		rc.Weeks[1].Scratches != 1 || rc.WorstWeek.Realized.Amount != "-3" || rc.BestWeek.Realized.Amount != "2" {
		t.Fatalf("weeks = %+v", rc.Weeks)
	}
}

// A trade that exits in part one week and closes the next realizes in both
// weeks; the shuffle, which moves completed trades, books it at its final close.
// An exit from a position still open at the end is realized too.
func TestWeeksRealizeExitFillsAcrossWeeks(t *testing.T) {
	week1, week2 := utc("2015-01-07T10:00:00Z"), utc("2015-01-14T10:00:00Z")
	m := wfa.Money{Amount: "-60", Currency: "USD"}
	split := Trade{Entry: Fill{ID: "a"}, Exits: []Fill{exitAt("a1", week1, 1, "40"), exitAt("a2", week2, 2, "-100")}, Realized: &m}
	run := reconciledRun(split, tradeAt("b", week2.Add(time.Hour), 3, "10"))
	run.Open = []Position{{Entry: Fill{ID: "c"}, Exits: []Fill{exitAt("c1", week2.Add(2*time.Hour), 4, "5")}}}
	rc := Cluster(run, nil, nil, opts)
	if !rc.Analysed || len(rc.Weeks) != 2 {
		t.Fatalf("run = %+v", rc)
	}
	w1, w2 := rc.Weeks[0], rc.Weeks[1]
	if w1.Realized.Amount != "40" || w1.Exits != 1 || w1.Trades != 0 ||
		w2.Realized.Amount != "-85" || w2.Exits != 3 || w2.Trades != 2 || w2.Wins != 1 || w2.Losses != 1 {
		t.Fatalf("weeks = %+v", rc.Weeks)
	}
	if rc.LosingWeeks != 1 || rc.WorstWeek.Realized.Amount != "-85" || rc.BestWeek.Realized.Amount != "40" {
		t.Fatalf("worst %+v, best %+v", rc.WorstWeek, rc.BestWeek)
	}
	s := rc.Shuffle
	if s.Weeks != 1 || s.WeekBasis != ShuffleWeekBasis || s.WorstWeek.Observed != "-50" {
		t.Fatalf("shuffle = %+v", s)
	}
	var out bytes.Buffer
	if err := WriteClusterSummary(&out, Clusters{Runs: []RunClusters{rc}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "worst week of 2015-01-11: -85 USD; by final close -50") {
		t.Fatalf("summary:\n%s", out.String())
	}
}

func equityPoints(values ...string) []wfa.EquityPoint {
	start := utc("2015-01-05T00:00:00Z")
	var out []wfa.EquityPoint
	for k, v := range values {
		out = append(out, wfa.EquityPoint{Seq: k + 1, Time: start.Add(time.Duration(k) * time.Hour), Equity: wfa.Money{Amount: v, Currency: "USD"}})
	}
	return out
}

func TestDrawdownEpisodesFromTheEquitySeries(t *testing.T) {
	rc := Cluster(reconciledRun(tradeAt("a", utc("2015-01-05T01:00:00Z"), 1, "1")),
		equityPoints("100", "90", "95", "100", "120", "120", "60", "80"), nil, ClusterOptions{})
	d := rc.Equity
	if d.Unavailable != "" || d.Points != 8 || d.Episodes != 2 || len(d.Deepest) != 2 {
		t.Fatalf("equity drawdowns = %+v", d)
	}
	deep, first := d.Deepest[0], d.Deepest[1]
	start := utc("2015-01-05T00:00:00Z")
	if deep.Depth.Amount != "60" || deep.DepthPct != "50" || deep.Recovered != nil || !deep.Peak.Equal(start.Add(5*time.Hour)) ||
		!deep.Trough.Equal(start.Add(6*time.Hour)) || deep.DurationSeconds != 2*3600 {
		t.Fatalf("deepest = %+v", deep)
	}
	if first.Depth.Amount != "10" || first.DepthPct != "10" || first.Recovered == nil || !first.Recovered.Equal(start.Add(3*time.Hour)) ||
		first.DurationSeconds != 3*3600 {
		t.Fatalf("first = %+v", first)
	}
}

// The percentage is rounded once, as Trader rounds it: dividing first and
// rounding the ratio to eight places would give 9.99595.
func TestDrawdownPercentIsRoundedOnce(t *testing.T) {
	rc := Cluster(reconciledRun(tradeAt("a", utc("2015-01-05T01:00:00Z"), 1, "1")),
		equityPoints("12345", "11111"), nil, ClusterOptions{})
	if d := rc.Equity.Deepest; len(d) != 1 || d[0].Depth.Amount != "1234" || d[0].DepthPct != "9.99594978" {
		t.Fatalf("deepest = %+v", d)
	}
}

func TestMissingEquityIsLabelledAndTradeOnlyStillReported(t *testing.T) {
	at := utc("2015-01-05T00:00:00Z")
	rc := Cluster(reconciledRun(
		tradeAt("a", at, 1, "10"), tradeAt("b", at.Add(time.Hour), 2, "-15"), tradeAt("c", at.Add(2*time.Hour), 3, "20"),
	), nil, errors.New("account.jsonl is missing"), ClusterOptions{})
	if !rc.Analysed || rc.Equity.Unavailable != "account.jsonl is missing" || len(rc.Equity.Deepest) != 0 {
		t.Fatalf("equity = %+v", rc.Equity)
	}
	tr := rc.TradeOnly
	if !strings.HasPrefix(tr.Source, "trade-only") || tr.Episodes != 1 || tr.Deepest[0].Depth.Amount != "15" ||
		tr.Deepest[0].DepthPct != "" || tr.Deepest[0].Recovered == nil {
		t.Fatalf("trade-only = %+v", tr)
	}
}

func shuffleRun() Run {
	at := utc("2015-01-05T00:00:00Z")
	var trades []Trade
	for k, amt := range []string{"1", "-1", "2", "-3", "-1", "-1", "-2", "4", "1", "1", "-5", "2", "0", "3", "-1", "1"} {
		trades = append(trades, tradeAt(string(rune('a'+k)), at.Add(time.Duration(k)*13*time.Hour), k+1, amt))
	}
	return reconciledRun(trades...)
}

func TestShuffleIsSeededAndDeterministic(t *testing.T) {
	a := Cluster(shuffleRun(), nil, nil, opts)
	b := Cluster(shuffleRun(), nil, nil, opts)
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if !bytes.Equal(x, y) {
		t.Fatal("the same seed gave different results")
	}
	s := a.Shuffle
	if s.Seed != 7 || s.Shuffles != 200 || s.Trades != 16 || s.Weeks != len(a.Weeks) || s.LongestLoss.Observed != "4" {
		t.Fatalf("shuffle = %+v", s)
	}
	other := Cluster(shuffleRun(), nil, nil, ClusterOptions{Seed: 8, Shuffles: 200})
	if *other.Shuffle == *s {
		t.Fatal("another seed gave identical shuffles")
	}
	if none := Cluster(shuffleRun(), nil, nil, ClusterOptions{Seed: 7}); none.Shuffle != nil {
		t.Fatal("zero shuffles still compared")
	}
}

func TestShuffleOfIdenticalOutcomesIsFixed(t *testing.T) {
	at := utc("2015-01-05T00:00:00Z")
	rc := Cluster(reconciledRun(tradeAt("a", at, 1, "1"), tradeAt("b", at.Add(time.Hour), 2, "1"), tradeAt("c", at.Add(2*time.Hour), 3, "1")),
		nil, nil, opts)
	w := rc.Shuffle.LongestWin
	if w.Observed != "3" || w.P5 != "3" || w.P50 != "3" || w.P95 != "3" || w.AsExtreme != "1" {
		t.Fatalf("longest win = %+v", w)
	}
	if l := rc.Shuffle.LongestLoss; l.Observed != "0" || l.P95 != "0" || l.AsExtreme != "1" {
		t.Fatalf("longest loss = %+v", l)
	}
	if ww := rc.Shuffle.WorstWeek; ww.Observed != "3" || ww.P50 != "3" || ww.AsExtreme != "1" {
		t.Fatalf("worst week = %+v", ww)
	}
}

func TestNearestRank(t *testing.T) {
	for _, c := range []struct{ p, n, want int }{{5, 1000, 49}, {50, 1000, 499}, {95, 1000, 949}, {5, 3, 0}, {95, 3, 2}, {50, 2, 0}} {
		if got := rank(c.p, c.n); got != c.want {
			t.Errorf("rank(%d, %d) = %d, want %d", c.p, c.n, got, c.want)
		}
	}
}

func TestUnreconciledRunIsNotAnalysed(t *testing.T) {
	run := shuffleRun()
	run.Reconciled, run.Issues = false, []string{"seq 4: something"}
	rc := Cluster(run, nil, nil, opts)
	if rc.Analysed || len(rc.Issues) != 2 || rc.Shuffle != nil || rc.Trades != 0 || rc.Equity.Unavailable == "" {
		t.Fatalf("run = %+v", rc)
	}
	// A failed check with no issue of its own still says what disagreed.
	run.Issues = nil
	run.Reconciliation = []Check{{Name: "wins", Trader: "9", Ledger: "9", OK: true}, {Name: "realized P&L", Trader: "5 USD", Ledger: "4 USD"}}
	rc = Cluster(run, nil, nil, opts)
	if len(rc.Issues) != 2 || rc.Issues[1] != "realized P&L: Trader 5 USD, ledger 4 USD" {
		t.Fatalf("issues = %q", rc.Issues)
	}
	if err := ClusterVerdict(Clusters{Runs: []RunClusters{rc}}); err == nil {
		t.Fatal("verdict passed an unanalysed run")
	}
}

// The WFA-01 OOS run has no archived account journal: equity drawdowns are
// unavailable and labelled, and the trade-only series stands alone.
func TestHistoricalRunClusters(t *testing.T) {
	r, err := portfolio.Open(testPortfolio)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c, err := BuildClusters(r, wfa01, opts)
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != ClusterVersion || c.Seed != 7 || c.Shuffles != 200 || len(c.Runs) != 1 || ClusterVerdict(c) != nil {
		t.Fatalf("clusters = %+v", c)
	}
	rc := c.Runs[0]
	if rc.RunID != wfa01OOS || !rc.Analysed || rc.Trades != 172 || rc.Wins != 52 || rc.Losses != 119 || rc.Scratches != 1 ||
		len(rc.Sequence) != 172 || rc.Shuffle == nil || rc.Shuffle.Trades != 172 {
		t.Fatalf("run = %+v", rc)
	}
	if !strings.Contains(rc.Equity.Unavailable, "account.jsonl") || len(rc.TradeOnly.Deepest) == 0 {
		t.Fatalf("drawdowns: equity %+v, trade-only %+v", rc.Equity, rc.TradeOnly)
	}
	var out bytes.Buffer
	if err := WriteClusterSummary(&out, c); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"seed 7, 200 shuffles", "172 trades: 52 wins, 119 losses, 1 scratches", "equity drawdown: unavailable",
		"deepest trade-only drawdown", "1 of 1 runs analysed"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("summary lacks %q:\n%s", want, out.String())
		}
	}
	if _, err := BuildClusters(r, wfa01, opts, "run_01M8600S0W2PX33XJXVGXV7700"); err == nil {
		t.Fatal("an unknown run was accepted")
	}
}

// An out-of-sample attempt that ended before Trader assigned a RunID is kept
// in the default selection and fails the verdict.
func TestUnassignedOutOfSampleAttemptFailsTheVerdict(t *testing.T) {
	root := copyPortfolio(t)
	dir := filepath.Join(root, filepath.FromSlash(wfa01Dir))
	p := filepath.Join(dir, portfolio.ManifestFile)
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte(`"run_id": "`+wfa01OOS+`"`), []byte(`"run_id": ""`), 1)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, portfolio.RunsDir, wfa01OOS)); err != nil {
		t.Fatal(err)
	}
	resign(t, dir)
	r, err := portfolio.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c, err := BuildClusters(r, wfa01, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Runs) != 1 || c.Runs[0].Analysed || c.Runs[0].RunID != "" ||
		!strings.Contains(strings.Join(c.Runs[0].Issues, "; "), "no Trader RunID") || ClusterVerdict(c) == nil {
		t.Fatalf("clusters = %+v", c.Runs)
	}
}
