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

var (
	m20a = Params{Lookback: 20, Entry: "0.002", Stop: "0.01"}
	m20b = Params{Lookback: 20, Entry: "0.004", Stop: "0.01"}
	m50a = Params{Lookback: 50, Entry: "0.002", Stop: "0.01"}
)

// testMRVSpec is testSpec for MRV: lookback {20, 50} x entry {0.002, 0.004} x stop {0.01}.
func testMRVSpec() Spec {
	s := testSpec()
	s.Strategy.Family = FamilyMRV
	s.Grid = Grid{Lookback: []int{20, 50}, Entry: []string{"0.002", "0.004"}, Stop: []string{"0.01"}}
	return s
}

func TestMRVConfigsAreTheCrossProductInOrder(t *testing.T) {
	got := testMRVSpec().Configs()
	want := []Params{m20a, m20b, m50a, {Lookback: 50, Entry: "0.004", Stop: "0.01"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("configs %v, want %v", got, want)
	}
	if err := testMRVSpec().Validate(); err != nil {
		t.Errorf("valid MRV spec: %v", err)
	}
}

func TestSpecValidateFamilies(t *testing.T) {
	cases := map[string]func(*Spec){
		"short and long are EMAX":       func(s *Spec) { s.Grid.Short, s.Grid.Long = []int{5}, []int{20} },
		"lookback 1 must be at least 2": func(s *Spec) { s.Grid.Lookback = []int{1, 20} },
		"grid entry \"0\"":              func(s *Spec) { s.Grid.Entry = []string{"0"} },
		"grid entry \"1\"":              func(s *Spec) { s.Grid.Entry = []string{"1"} },
		"grid entry \"abc\"":            func(s *Spec) { s.Grid.Entry = []string{"abc"} },
		"grid stop \"1.5\"":             func(s *Spec) { s.Grid.Stop = []string{"1.5"} },
		"no valid configuration":        func(s *Spec) { s.Grid.Entry = nil },
		"strategy.family \"rsi\"":       func(s *Spec) { s.Strategy.Family = "rsi" },
		"lookback and entry are MRV": func(s *Spec) {
			s.Strategy.Family = FamilyEMAX
			s.Grid.Short, s.Grid.Long = []int{5}, []int{20}
		},
	}
	for want, mutate := range cases {
		s := testMRVSpec()
		mutate(&s)
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	// No family is EMAX: the specs written before MRV keep their meaning.
	if s := testSpec(); s.Strategy.Family != "" || s.Family() != FamilyEMAX || s.Validate() != nil {
		t.Errorf("default family %q: %v", s.Family(), s.Validate())
	}
}

// An unknown or misplaced key in a spec file is an error, not ignored.
func TestLoadSpecRefusesUnknownGridKeys(t *testing.T) {
	data, err := json.Marshal(testMRVSpec())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "spec.json")
	bad := strings.Replace(string(data), `"lookback":`, `"lookbak":`, 1)
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSpec(path); err == nil || !strings.Contains(err.Error(), "lookbak") {
		t.Errorf("unknown key: %v", err)
	}
}

// Ties go to the smaller lookback, then the larger entry, then the smaller stop,
// whatever the run order.
func TestChooseMRVTieBreaks(t *testing.T) {
	sel := Selection{MinTrades: 5}
	mk := func(p Params, eq string) Scored {
		return Score(Run{Params: p, Outcome: &Outcome{RunID: "x", Status: StatusCompleted,
			Summary: &Summary{InitialBalance: Money{"10000", "USD"}, Equity: Money{eq, "USD"}, Trades: 9}}}, sel)
	}
	cases := []struct {
		name string
		a, b Params
		want Params
	}{
		{"larger entry", m20a, m20b, m20b},
		{"smaller lookback first", m50a, m20a, m20a},
		{"smaller lookback over larger entry", Params{Lookback: 50, Entry: "0.004", Stop: "0.01"}, m20a, m20a},
		{"smaller stop", Params{Lookback: 20, Entry: "0.002", Stop: "0.02"}, m20a, m20a},
		{"entry by value, not text", Params{Lookback: 20, Entry: "0.01", Stop: "0.01"}, Params{Lookback: 20, Entry: "0.009", Stop: "0.01"}, Params{Lookback: 20, Entry: "0.01", Stop: "0.01"}},
	}
	for _, c := range cases {
		for _, order := range [][]Params{{c.a, c.b}, {c.b, c.a}} {
			scored := []Scored{mk(order[0], "10500"), mk(order[1], "10500")}
			if got := scored[Choose(scored, FamilyMRV)].Params; got != c.want {
				t.Errorf("%s: chose %v from %v, want %v", c.name, got, order, c.want)
			}
		}
	}
	// The score still comes first.
	scored := []Scored{mk(m20b, "10400"), mk(m50a, "10500")}
	if got := scored[Choose(scored, FamilyMRV)].Params; got != m50a {
		t.Errorf("chose %v over the higher score", got)
	}
	if TieBreak(FamilyMRV) != "smaller lookback, larger entry, smaller stop" {
		t.Errorf("tie-break text %q", TieBreak(FamilyMRV))
	}
}

func TestProcessArgsForMRV(t *testing.T) {
	p := &Process{Strategy: Strategy{Family: FamilyMRV, Executable: "x", Trader: "127.0.0.1:9100", Tick: "0.00001"}, Instr: "EURUSD", Interval: "h1", Timeout: time.Second}
	got := strings.Join(p.Args(RunSpec{Params: m20b, Window: Window{day(2010, 1, 1), day(2015, 1, 1)}}), " ")
	want := "--trader 127.0.0.1:9100 --instrument EURUSD --interval h1 --from 2010-01-01T00:00:00Z --to 2015-01-01T00:00:00Z --lookback 20 --entry 0.004 --stop 0.01 --tick 0.00001"
	if got != want {
		t.Errorf("args\n got %s\nwant %s", got, want)
	}
}

// A fake MRV executable that completes only when called with MRV's flags.
func TestProcessRunsAnMRVExecutable(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "mrv")
	script := `#!/bin/sh
case " $* " in
*" --lookback 20 --entry 0.004 --stop 0.01 "*) ;;
*) echo "error: unexpected flags: $*"; exit 1 ;;
esac
case " $* " in *" --short "*|*" --long "*) echo "error: EMAX flags"; exit 1 ;; esac
echo 'run r-1: completed'
echo '{"trades":40,"initial_balance":{"amount":"10000","currency":"USD"},"equity":{"amount":"10100","currency":"USD"}}'
`
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p := &Process{Strategy: Strategy{Family: FamilyMRV, Executable: exe, Trader: "127.0.0.1:9100"}, Instr: "EURUSD", Interval: "h1", Timeout: 5 * time.Second}
	if r := p.Run(context.Background(), RunSpec{Params: m20b, Window: Window{day(2010, 1, 1), day(2015, 1, 1)}}); !r.OK() || r.Outcome.Summary.Trades != 40 {
		t.Errorf("run %+v", r)
	}
}

func TestExecuteMRVEndToEnd(t *testing.T) {
	spec := testMRVSpec()
	// m20a and m20b tie for the best training score; the larger entry wins.
	f := &fakeRunner{trades: 9, equity: map[Params]string{
		m20a: "10500", m20b: "10500", m50a: "10100", {Lookback: 50, Entry: "0.004", Stop: "0.01"}: "9000",
	}}

	rep, err := Experiment{Spec: spec, Runner: f, Now: func() time.Time { return day(2026, 1, 2) }}.Execute(context.Background())

	if err != nil || rep.Status != StatusComplete {
		t.Fatalf("status %s, err %v", rep.Status, err)
	}
	if rep.Selected == nil || *rep.Selected != m20b {
		t.Fatalf("selected %v, want %v", rep.Selected, m20b)
	}
	var got []string
	for _, c := range f.calls {
		got = append(got, fmt.Sprintf("%s %s", c.Phase, c.Params))
	}
	want := []string{
		"train lookback=20 entry=0.002 stop=0.01", "train lookback=20 entry=0.004 stop=0.01",
		"train lookback=50 entry=0.002 stop=0.01", "train lookback=50 entry=0.004 stop=0.01",
		"oos lookback=20 entry=0.004 stop=0.01",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(rep.Rationale, "ties: smaller lookback, larger entry, smaller stop") {
		t.Errorf("rationale %q", rep.Rationale)
	}
	sum := rep.Summary()
	if !strings.Contains(sum, "selected lookback=20 entry=0.004 stop=0.01") || strings.Contains(sum, "short=") {
		t.Errorf("summary:\n%s", sum)
	}
	// Reports name MRV parameters, and no EMAX ones.
	data, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(data); !strings.Contains(s, `"family":"mrv"`) || !strings.Contains(s, `"selected":{"lookback":20,"entry":"0.004","stop":"0.01"}`) || strings.Contains(s, `"short"`) {
		t.Errorf("report JSON: %s", s)
	}
}

func TestExecuteMRVWithNothingEligible(t *testing.T) {
	f := &fakeRunner{trades: 1, equity: map[Params]string{m20a: "10500", m20b: "10500", m50a: "10100", {Lookback: 50, Entry: "0.004", Stop: "0.01"}: "9000"}}
	rep, err := Experiment{Spec: testMRVSpec(), Runner: f}.Execute(context.Background())
	if err != nil || rep.Status != StatusNoEligible || rep.OOS != nil || len(f.calls) != 4 {
		t.Errorf("status %s, err %v, %d calls", rep.Status, err, len(f.calls))
	}
}

// In a rolling window, a failed MRV training run stops the window before any
// choice, as for EMAX.
func TestRollingMRVStopsAtAFailedTrainingRun(t *testing.T) {
	r := rolling(&fakeRunner{trades: 9, equity: map[Params]string{m20a: "10500"}}) // m20b fails
	r.Spec.Base.Strategy.Family = FamilyMRV
	r.Spec.Base.Grid = testMRVSpec().Grid

	rep, reports, err := r.Execute(context.Background())

	if err == nil || rep.Status != RollingIncomplete || len(reports) != 1 || reports[0].Status != StatusTrainFailed {
		t.Fatalf("err %v, status %s, %d reports", err, rep.Status, len(reports))
	}
	if !strings.Contains(reports[0].Rationale, "lookback=20 entry=0.004 stop=0.01") {
		t.Errorf("rationale %q", reports[0].Rationale)
	}
}

// The checked-in MRV example loads.
func TestMRVExampleSpecLoads(t *testing.T) {
	s, err := LoadSpec(filepath.Join("..", "..", "examples", "wfa-mrv-eurusd.json"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Family() != FamilyMRV || len(s.Configs()) == 0 {
		t.Errorf("family %s, %d configs", s.Family(), len(s.Configs()))
	}
}

// loadJSON writes a spec file with one grid and loads it.
func loadJSON(t *testing.T, s Spec, grid string) error {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	m["grid"] = json.RawMessage(grid)
	if data, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = LoadSpec(path)
	return err
}

// A key of the other family is refused whatever its value, empty and null
// included, in a single spec and in a rolling spec's base.
func TestSpecRefusesTheOtherFamilysKeysEvenEmpty(t *testing.T) {
	mrvGrid := `"lookback": [20], "entry": ["0.002"], "stop": ["0.01"]`
	emaxGrid := `"short": [5], "long": [20], "stop": ["0.01"]`
	cases := []struct {
		spec  Spec
		grid  string
		want  string
		valid bool
	}{
		{testMRVSpec(), `{` + mrvGrid + `}`, "", true},
		{testMRVSpec(), `{` + mrvGrid + `, "short": []}`, "short and long are EMAX", false},
		{testMRVSpec(), `{` + mrvGrid + `, "long": null}`, "short and long are EMAX", false},
		{testMRVSpec(), `{` + mrvGrid + `, "Short": []}`, "short and long are EMAX", false},
		{testSpec(), `{` + emaxGrid + `}`, "", true},
		{testSpec(), `{` + emaxGrid + `, "lookback": []}`, "lookback and entry are MRV", false},
		{testSpec(), `{` + emaxGrid + `, "entry": null}`, "lookback and entry are MRV", false},
		{testSpec(), `{` + emaxGrid + `, "lookbak": [20]}`, "unknown field", false},
	}
	for _, c := range cases {
		err := loadJSON(t, c.spec, c.grid)
		if c.valid != (err == nil) || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s grid %s: %v", c.spec.Family(), c.grid, err)
		}
	}

	// The rolling base is held to the same rule.
	r := testRolling()
	r.Base.Strategy.Family = FamilyMRV
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(string(data), `"grid":{`, `"grid":{"short":[],`, 1)
	path := filepath.Join(t.TempDir(), "rolling.json")
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRollingSpec(path); err == nil || !strings.Contains(err.Error(), "short and long are EMAX") {
		t.Errorf("rolling base: %v", err)
	}
}

// Entry and stop are validated with the grammar the strategies parse them
// with, so nothing valid here fails in the worker.
func TestSpecRatesUseTheStrategiesGrammar(t *testing.T) {
	for _, v := range []string{"1/250", "0.000000001", "4e-3", " 0.002", "0.002 ", "+-0.002", ".002", "0.", "0", "1", "-0.002"} {
		s := testMRVSpec()
		s.Grid.Entry = []string{v}
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "grid entry") {
			t.Errorf("MRV entry %q: %v", v, err)
		}
		s = testMRVSpec()
		s.Grid.Stop = []string{v}
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "grid stop") {
			t.Errorf("MRV stop %q: %v", v, err)
		}
		e := testSpec()
		e.Grid.Stop = []string{v}
		if err := e.Validate(); err == nil || !strings.Contains(err.Error(), "grid stop") {
			t.Errorf("EMAX stop %q: %v", v, err)
		}
	}
	for _, v := range []string{"0.002", "0.00000001", "0.99999999"} {
		s := testMRVSpec()
		s.Grid.Entry, s.Grid.Stop = []string{v}, []string{v}
		if err := s.Validate(); err != nil {
			t.Errorf("%q refused: %v", v, err)
		}
	}
}
