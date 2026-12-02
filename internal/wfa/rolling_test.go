package wfa

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// windowRunner answers by window start, phase and params, so each window can
// have its own training winner and OOS results. It records every call.
type windowRunner struct {
	equity map[string]string // key(...) -> equity; missing means the run failed
	trades map[string]int    // key(...) -> trades; missing means 50
	calls  []RunSpec
}

func key(p Phase, from time.Time, c Params) string {
	return fmt.Sprintf("%s %s %d/%d/%s", p, from.Format("2006"), c.Short, c.Long, c.Stop)
}

func (f *windowRunner) Run(_ context.Context, s RunSpec) Run {
	f.calls = append(f.calls, s)
	r := Run{Phase: s.Phase, Params: s.Params, Window: s.Window, Started: day(2026, 1, 1)}
	k := key(s.Phase, s.Window.From, s.Params)
	eq, ok := f.equity[k]
	if !ok {
		r.ExitCode, r.Err = 1, "strategy exited with status 1"
		return r
	}
	trades, ok := f.trades[k]
	if !ok {
		trades = 50
	}
	r.Outcome = &Outcome{RunID: fmt.Sprintf("run-%d", len(f.calls)), Status: StatusCompleted,
		Summary: &Summary{InitialBalance: Money{"10000", "USD"}, Equity: Money{eq, "USD"}, Trades: trades,
			Settings: json.RawMessage(`{"fill_price_policy":"trading_side"}`)}}
	return r
}

var (
	pA = Params{Short: 2, Long: 4, Stop: "0.01"}
	pB = Params{Short: 2, Long: 10, Stop: "0.01"}
	pC = Params{Short: 5, Long: 10, Stop: "0.01"}
)

// testRolling is two windows: train 2010-2014 -> test 2015, train 2011-2015 -> test 2016.
func testRolling() RollingSpec {
	base := testSpec()
	base.ID, base.Train, base.Test = "", Window{}, Window{}
	return RollingSpec{ID: "roll", Base: base, Windows: []RollingWindow{
		{Train: Window{day(2010, 1, 1), day(2015, 1, 1)}, Test: Window{day(2015, 1, 1), day(2016, 1, 1)}},
		{Train: Window{day(2011, 1, 1), day(2016, 1, 1)}, Test: Window{day(2016, 1, 1), day(2017, 1, 1)}},
	}}
}

// fullGrid gives every training configuration of both windows a result; win
// names each window's training winner, which scores 10500.
func fullGrid(win1, win2 Params) map[string]string {
	m := map[string]string{}
	for _, w := range []struct {
		from time.Time
		win  Params
	}{{day(2010, 1, 1), win1}, {day(2011, 1, 1), win2}} {
		for _, c := range []Params{pC, pA, pB} {
			eq := "9000"
			if c == w.win {
				eq = "10500"
			}
			m[key(PhaseTrain, w.from, c)] = eq
		}
	}
	return m
}

func rolling(r Runner) Rolling {
	return Rolling{Spec: testRolling(), Runner: r, Now: func() time.Time { return day(2026, 12, 1) },
		Identify: func(string) string { return "rev" }, TraderVersion: func(context.Context, string) string { return "v0" }}
}

func TestRolling_EachWindowIsChosenFromItsOwnTrainingWindowAlone(t *testing.T) {
	eq := fullGrid(pA, pB)
	// Out of sample, the configuration not chosen would have done far better:
	// the choice must not see it.
	eq[key(PhaseTest, day(2015, 1, 1), pA)] = "9900"
	eq[key(PhaseTest, day(2015, 1, 1), pB)] = "20000"
	eq[key(PhaseTest, day(2016, 1, 1), pB)] = "10200"
	eq[key(PhaseTest, day(2016, 1, 1), pA)] = "20000"
	f := &windowRunner{equity: eq}

	rep, reports, err := rolling(f).Execute(context.Background())

	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != RollingComplete || len(rep.Windows) != 2 || len(reports) != 2 {
		t.Fatalf("status %s, %d windows, %d reports", rep.Status, len(rep.Windows), len(reports))
	}
	if *rep.Windows[0].Selected != pA || *rep.Windows[1].Selected != pB {
		t.Errorf("selected %v then %v, want %v then %v", *rep.Windows[0].Selected, *rep.Windows[1].Selected, pA, pB)
	}
	if rep.Windows[0].OOSNetReturn != "-0.01000000" || rep.Windows[1].OOSNetReturn != "0.02000000" {
		t.Errorf("OOS returns %s, %s", rep.Windows[0].OOSNetReturn, rep.Windows[1].OOSNetReturn)
	}
	if rep.Windows[0].OOSFillPricePolicy != "trading_side" {
		t.Errorf("fill price policy %q", rep.Windows[0].OOSFillPricePolicy)
	}
	for _, r := range reports {
		if r.Rolling != "roll" {
			t.Errorf("window %s: rolling %q", r.ID, r.Rolling)
		}
	}
	if reports[0].ID != "roll-oos20150101" || reports[1].ID != "roll-oos20160101" {
		t.Errorf("window IDs %s, %s", reports[0].ID, reports[1].ID)
	}
}

// Every run stays inside its own window, and the windows run in time order:
// window 1's training grid, then its one OOS run, then window 2's.
func TestRolling_WindowsAreIsolatedAndInTimeOrder(t *testing.T) {
	eq := fullGrid(pA, pB)
	eq[key(PhaseTest, day(2015, 1, 1), pA)] = "10000"
	eq[key(PhaseTest, day(2016, 1, 1), pB)] = "10000"
	f := &windowRunner{equity: eq}
	sp := testRolling()

	if _, _, err := rolling(f).Execute(context.Background()); err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, c := range f.calls {
		got = append(got, fmt.Sprintf("%s %s-%s %d/%d", c.Phase, c.Window.From.Format("2006"), c.Window.To.Format("2006"), c.Params.Short, c.Params.Long))
	}
	want := []string{
		"train 2010-2015 2/4", "train 2010-2015 2/10", "train 2010-2015 5/10", "oos 2015-2016 2/4",
		"train 2011-2016 2/4", "train 2011-2016 2/10", "train 2011-2016 5/10", "oos 2016-2017 2/10",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, c := range f.calls {
		w := sp.Windows[0]
		if c.Window.From.Year() >= 2011 && c.Window.From.Year() != 2015 {
			w = sp.Windows[1]
		}
		if c.Phase == PhaseTrain && c.Window != w.Train || c.Phase == PhaseTest && c.Window != w.Test {
			t.Errorf("%s run on %v, outside its window %v", c.Phase, c.Window, w)
		}
	}
}

func TestRolling_TiesAreBrokenTheSameWayEveryTime(t *testing.T) {
	eq := fullGrid(pA, pA)
	for _, from := range []time.Time{day(2010, 1, 1), day(2011, 1, 1)} {
		for _, c := range []Params{pA, pB, pC} {
			eq[key(PhaseTrain, from, c)] = "10500" // all tie
		}
	}
	eq[key(PhaseTest, day(2015, 1, 1), pA)] = "10000"
	eq[key(PhaseTest, day(2016, 1, 1), pA)] = "10000"
	for i := 0; i < 2; i++ {
		rep, _, err := rolling(&windowRunner{equity: eq}).Execute(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range rep.Windows {
			if *w.Selected != pA { // smaller long wins: 2/4 over 2/10 and 5/10
				t.Errorf("run %d, %s: selected %v, want %v", i, w.ID, *w.Selected, pA)
			}
		}
	}
}

func TestRolling_NoSelectionIsRecordedAndTheNextWindowRuns(t *testing.T) {
	eq := fullGrid(pA, pB)
	eq[key(PhaseTest, day(2016, 1, 1), pB)] = "11000"
	trades := map[string]int{}
	for _, c := range []Params{pA, pB, pC} {
		trades[key(PhaseTrain, day(2010, 1, 1), c)] = 1 // below min_trades: nothing eligible
	}
	f := &windowRunner{equity: eq, trades: trades}

	rep, reports, err := rolling(f).Execute(context.Background())

	if err != nil {
		t.Fatal(err)
	}
	w1 := rep.Windows[0]
	if w1.Status != StatusNoEligible || w1.Selected != nil || w1.OOSRunID != "" || reports[0].OOS != nil {
		t.Errorf("window 1: %+v", w1)
	}
	for _, c := range f.calls {
		if c.Phase == PhaseTest && c.Window.From.Equal(day(2015, 1, 1)) {
			t.Errorf("window 1's OOS window was used: %+v", c)
		}
	}
	if rep.Windows[1].Status != StatusComplete || rep.Aggregate == nil {
		t.Fatalf("window 2 %s, aggregate %v", rep.Windows[1].Status, rep.Aggregate)
	}
	a := rep.Aggregate
	if a.Windows != 1 || a.NoSelection != 1 || a.CompoundedReturn != "0.10000000" || a.CapitalResetTotalPnL.Amount != "1000.00000000" {
		t.Errorf("aggregate %+v", a)
	}
}

func TestRolling_AFailedWindowStopsTheRest(t *testing.T) {
	eq := fullGrid(pA, pB) // window 1's OOS run has no result: it fails
	f := &windowRunner{equity: eq}

	rep, reports, err := rolling(f).Execute(context.Background())

	if err == nil || rep.Status != RollingIncomplete || rep.Aggregate != nil {
		t.Fatalf("err %v, status %s, aggregate %v", err, rep.Status, rep.Aggregate)
	}
	if len(reports) != 1 || reports[0].Status != StatusTestFailed {
		t.Fatalf("%d reports, first %s", len(reports), reports[0].Status)
	}
	for _, c := range f.calls {
		if c.Window.From.Year() == 2011 || c.Window.From.Year() == 2016 {
			t.Errorf("window 2 ran: %+v", c)
		}
	}
}

// One failed training run stops its window before any choice: the failed
// candidate cannot drop out of the grid and hand the OOS run to another.
func TestRolling_AFailedTrainingRunStopsTheWindowBeforeAnyChoice(t *testing.T) {
	eq := fullGrid(pB, pB)
	delete(eq, key(PhaseTrain, day(2010, 1, 1), pA)) // the first candidate fails
	eq[key(PhaseTest, day(2015, 1, 1), pB)] = "10000"
	f := &windowRunner{equity: eq}

	rep, reports, err := rolling(f).Execute(context.Background())

	if err == nil || rep.Status != RollingIncomplete || rep.Aggregate != nil {
		t.Fatalf("err %v, status %s, aggregate %v", err, rep.Status, rep.Aggregate)
	}
	if len(reports) != 1 {
		t.Fatalf("%d reports", len(reports))
	}
	w := reports[0]
	if w.Status != StatusTrainFailed || w.Selected != nil || w.OOS != nil {
		t.Errorf("window 1: status %s, selected %v, oos %v", w.Status, w.Selected, w.OOS)
	}
	// The failed candidate's details are kept.
	if len(w.Training) != 1 || w.Training[0].Params != pA || w.Training[0].Err == "" ||
		len(w.Scores) != 1 || !strings.Contains(w.Scores[0].Reason, "strategy exited") ||
		!strings.Contains(w.Rationale, "short=2 long=4 stop=0.01") {
		t.Errorf("failed candidate: training %+v, scores %+v, rationale %q", w.Training, w.Scores, w.Rationale)
	}
	for _, c := range f.calls {
		if c.Phase == PhaseTest || c.Window.From.Year() != 2010 {
			t.Errorf("ran after the failure: %+v", c)
		}
	}
}

func TestAggregate_RulesAreExact(t *testing.T) {
	m := func(s string) *Money { return &Money{s, "USD"} }
	ws := []WindowResult{
		{ID: "a", Status: StatusComplete, Selected: &pA, OOSInitialBalance: m("10000"), OOSEquity: m("11000"), OOSMaxDrawdownPct: "3.5"},
		{ID: "b", Status: StatusNoEligible},
		{ID: "c", Status: StatusComplete, Selected: &pA, OOSInitialBalance: m("10000"), OOSEquity: m("9500"), OOSMaxDrawdownPct: "7.25"},
	}

	a, err := aggregate(ws)

	if err != nil {
		t.Fatal(err)
	}
	// Capital reset: 1000 - 500; mean of 10% and -5%. Compounded: 1.1 x 0.95 - 1.
	want := Aggregate{Windows: 2, NoSelection: 1, CapitalResetTotalPnL: Money{"500.00000000", "USD"},
		CapitalResetMeanReturn: "0.02500000", CompoundedReturn: "0.04500000", WorstWindowDrawdownPct: "7.25000000", DistinctSelections: 1}
	if a != want {
		t.Errorf("aggregate\n%+v\nwant\n%+v", a, want)
	}
	// A window that does not report its drawdown leaves the worst unknown.
	ws[0].OOSMaxDrawdownPct = ""
	if a, err := aggregate(ws); err != nil || a.WorstWindowDrawdownPct != "" {
		t.Errorf("worst drawdown %q with one window unmeasured (%v)", a.WorstWindowDrawdownPct, err)
	}
	if _, err := aggregate([]WindowResult{{ID: "x", Status: StatusComplete}}); err == nil {
		t.Error("a window with no OOS summary was aggregated")
	}
}

func TestRollingSpec_Validate(t *testing.T) {
	cases := map[string]func(*RollingSpec){
		"no id":       func(s *RollingSpec) { s.ID = "" },
		"no windows":  func(s *RollingSpec) { s.Windows = nil },
		"base has id": func(s *RollingSpec) { s.Base.ID = "x" },
		"base has a test window": func(s *RollingSpec) {
			s.Base.Test = Window{day(2015, 1, 1), day(2016, 1, 1)}
		},
		"test does not follow training": func(s *RollingSpec) { s.Windows[0].Test.From = day(2015, 2, 1) },
		"tests overlap": func(s *RollingSpec) {
			s.Windows[1] = RollingWindow{Train: Window{day(2010, 7, 1), day(2015, 7, 1)}, Test: Window{day(2015, 7, 1), day(2016, 7, 1)}}
		},
		"tests out of order": func(s *RollingSpec) { s.Windows[0], s.Windows[1] = s.Windows[1], s.Windows[0] },
		"two tests start the same day": func(s *RollingSpec) {
			h := func(n int) time.Time { return day(2015, 1, 1).Add(time.Duration(n) * time.Hour) }
			s.Windows[0] = RollingWindow{Train: Window{day(2010, 1, 1), h(0)}, Test: Window{h(0), h(1)}}
			s.Windows[1] = RollingWindow{Train: Window{day(2010, 1, 1), h(1)}, Test: Window{h(1), h(2)}}
		},
		"reaches the holdout": func(s *RollingSpec) {
			s.Windows[1] = RollingWindow{Train: Window{day(2018, 1, 1), day(2023, 1, 1)}, Test: Window{day(2023, 1, 1), day(2024, 1, 1)}}
		},
	}
	if err := testRolling().Validate(); err != nil {
		t.Fatalf("valid spec: %v", err)
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			s := testRolling()
			s.Windows = append([]RollingWindow(nil), s.Windows...)
			mutate(&s)
			if err := s.Validate(); err == nil {
				t.Error("accepted")
			}
		})
	}
}

// The checked-in WFA-03 spec loads, and is the precommitted schedule.
func TestRollingSpec_TheWFA03ExampleIsTheIssueSchedule(t *testing.T) {
	s, err := LoadRollingSpec(filepath.Join("..", "..", "examples", "wfa03-emax-eurusd-rolling.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range s.Windows {
		got = append(got, fmt.Sprintf("%s-%s/%s-%s", dateOnly(w.Train.From), dateOnly(w.Train.To), dateOnly(w.Test.From), dateOnly(w.Test.To)))
	}
	want := []string{
		"2010-01-01-2015-01-01/2015-01-01-2016-01-01", "2011-01-01-2016-01-01/2016-01-01-2017-01-01",
		"2012-01-01-2017-01-01/2017-01-01-2018-01-01", "2013-01-01-2018-01-01/2018-01-01-2019-01-01",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") || !s.Base.Holdout.Equal(day(2023, 1, 1)) {
		t.Errorf("windows %v, holdout %s", got, s.Base.Holdout)
	}
}

// fakeEMAX writes a strategy executable that completes every run with the given
// number of trades.
func fakeEMAX(t *testing.T, trades int) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "emax")
	script := fmt.Sprintf(`#!/bin/sh
echo 'run r-1: completed'
echo '{"trades":%d,"initial_balance":{"amount":"10000","currency":"USD"},"equity":{"amount":"10000","currency":"USD"}}'
`, trades)
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestRunRolling_WritesEveryWindowAndTheConsolidatedReport(t *testing.T) {
	dir := t.TempDir()
	sp := testRolling()
	sp.Base.Strategy.Executable = fakeEMAX(t, 1) // every grid completes, below min_trades: nothing is eligible

	rep, path, err := RunRolling(context.Background(), sp, nil, dir)

	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "roll.json") || rep.Status != RollingComplete {
		t.Fatalf("path %q, status %s", path, rep.Status)
	}
	if a := rep.Aggregate; a == nil || a.Windows != 0 || a.NoSelection != 2 || a.CompoundedReturn != "0.00000000" {
		t.Errorf("aggregate %+v", rep.Aggregate)
	}
	for _, f := range []string{"roll.json", "roll-oos20150101.json", "roll-oos20160101.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	if _, _, err := RunRolling(context.Background(), sp, nil, dir); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Errorf("a second run overwrote the reports: %v", err)
	}
}

// A strategy that cannot run is a failure, not a window with nothing eligible:
// the first window stops incomplete and the next is not run.
func TestRunRolling_AMissingExecutableStopsTheFirstWindow(t *testing.T) {
	dir := t.TempDir()
	sp := testRolling()
	sp.Base.Strategy.Executable = filepath.Join(dir, "missing-emax")

	rep, path, err := RunRolling(context.Background(), sp, nil, dir)

	if err == nil || rep.Status != RollingIncomplete || rep.Aggregate != nil {
		t.Fatalf("err %v, status %s, aggregate %v", err, rep.Status, rep.Aggregate)
	}
	if len(rep.Windows) != 1 || rep.Windows[0].Status != StatusTrainFailed {
		t.Fatalf("windows %+v", rep.Windows)
	}
	if path != filepath.Join(dir, "roll.json") {
		t.Errorf("consolidated report at %q", path)
	}
	if _, err := os.Stat(filepath.Join(dir, "roll-oos20160101.json")); err == nil {
		t.Error("window 2 was run")
	}
}

// A window report left by an earlier attempt stops the run before any backtest,
// so no consolidated report can disagree with it.
func TestRunRolling_RefusesToStartOverAnExistingWindowReport(t *testing.T) {
	dir := t.TempDir()
	sp := testRolling()
	sp.Base.Strategy.Executable = filepath.Join(dir, "missing-emax")
	old := filepath.Join(dir, "roll-oos20160101.json")
	if err := os.WriteFile(old, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, path, err := RunRolling(context.Background(), sp, nil, dir)

	if err == nil || !strings.Contains(err.Error(), "nothing was run") || path != "" {
		t.Fatalf("path %q, err %v", path, err)
	}
	for _, f := range []string{"roll.json", "roll-oos20150101.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("%s was written", f)
		}
	}
}
