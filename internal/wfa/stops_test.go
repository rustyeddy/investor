package wfa

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	atrStops        = Stops{Rule: StopRuleATR, ATRPeriod: 14, ATRMult: "2", Trail: TrailNone}
	fixedStops      = Stops{Rule: StopRulePct, Trail: TrailFixed, TrailDist: "0.0015"}
	chandelierStops = Stops{Rule: StopRulePct, ATRPeriod: 14, Trail: TrailChandelier, ChandelierLookback: 22, ChandelierMult: "3"}
)

func withStops(st Stops) Spec {
	s := testMRVSpec()
	s.Strategy.Tick = "0.00001"
	s.Strategy.Stops = &st
	return s
}

// A spec without stops reads, validates, runs and records exactly as before.
func TestNoStopsIsTodaysSpec(t *testing.T) {
	data, err := json.Marshal(testMRVSpec())
	if err != nil {
		t.Fatal(err)
	}
	if s := string(data); strings.Contains(s, `"stops"`) || strings.Contains(s, `"holdout_exposure"`) {
		t.Errorf("spec JSON names settings it does not use: %s", s)
	}
	p := &Process{Strategy: testMRVSpec().Strategy, Instr: "EURUSD", Interval: "h1"}
	if got := strings.Join(p.Args(RunSpec{Params: m20b, Window: Window{day(2010, 1, 1), day(2015, 1, 1)}}), " "); strings.Contains(got, "-stop-rule") || strings.Contains(got, "-trail") {
		t.Errorf("args %s", got)
	}
}

func TestStopsArgs(t *testing.T) {
	for _, tc := range []struct {
		st   Stops
		want string
	}{
		{Stops{Rule: StopRulePct, Trail: TrailNone}, "--stop-rule pct --trail none"},
		{atrStops, "--stop-rule atr --atr-period 14 --atr-mult 2 --trail none"},
		{fixedStops, "--stop-rule pct --trail fixed --trail-dist 0.0015"},
		{chandelierStops, "--stop-rule pct --atr-period 14 --trail chandelier --chandelier-lookback 22 --chandelier-mult 3"},
	} {
		s := withStops(tc.st)
		if tc.st.Rule == StopRuleATR {
			s.Grid.Stop = []string{"0.01"}
		}
		if err := s.Validate(); err != nil {
			t.Errorf("%s: %v", tc.want, err)
		}
		p := &Process{Strategy: s.Strategy, Instr: "EURUSD", Interval: "h1"}
		got := strings.Join(p.Args(RunSpec{Params: m20b, Window: Window{day(2010, 1, 1), day(2015, 1, 1)}}), " ")
		want := "--trader 127.0.0.1:9100 --instrument EURUSD --interval h1 --from 2010-01-01T00:00:00Z --to 2015-01-01T00:00:00Z --lookback 20 --entry 0.004 --stop 0.01 --tick 0.00001 " + tc.want
		if got != want {
			t.Errorf("args\n got %s\nwant %s", got, want)
		}
	}
}

func TestStopsValidate(t *testing.T) {
	bad := map[string]func(*Spec){
		"unknown rule":              func(s *Spec) { s.Strategy.Stops.Rule = "trailing" },
		"empty rule":                func(s *Spec) { s.Strategy.Stops.Rule = "" },
		"unknown trail":             func(s *Spec) { s.Strategy.Stops.Trail = "sometimes" },
		"empty trail":               func(s *Spec) { s.Strategy.Stops.Trail = "" },
		"atr without a multiple":    func(s *Spec) { *s.Strategy.Stops = Stops{Rule: StopRuleATR, ATRPeriod: 14, Trail: TrailNone} },
		"atr without a period":      func(s *Spec) { *s.Strategy.Stops = Stops{Rule: StopRuleATR, ATRMult: "2", Trail: TrailNone} },
		"atr multiple as a ratio":   func(s *Spec) { s.Strategy.Stops.ATRMult = "1/2" },
		"fixed without a distance":  func(s *Spec) { *s.Strategy.Stops = Stops{Rule: StopRulePct, Trail: TrailFixed} },
		"fixed off the tick":        func(s *Spec) { *s.Strategy.Stops = fixedStops; s.Strategy.Stops.TrailDist = "0.000015" },
		"chandelier without window": func(s *Spec) { *s.Strategy.Stops = chandelierStops; s.Strategy.Stops.ChandelierLookback = 0 },
		"chandelier without mult":   func(s *Spec) { *s.Strategy.Stops = chandelierStops; s.Strategy.Stops.ChandelierMult = "0" },
		"chandelier without atr":    func(s *Spec) { *s.Strategy.Stops = chandelierStops; s.Strategy.Stops.ATRPeriod = 0 },
		"unused atr period":         func(s *Spec) { *s.Strategy.Stops = fixedStops; s.Strategy.Stops.ATRPeriod = 14 },
		"unused atr mult":           func(s *Spec) { *s.Strategy.Stops = chandelierStops; s.Strategy.Stops.ATRMult = "2" },
		"unused trail distance":     func(s *Spec) { s.Strategy.Stops.TrailDist = "0.001" },
		"unused chandelier":         func(s *Spec) { s.Strategy.Stops.ChandelierLookback = 22 },
		"atr with two stops":        func(s *Spec) { s.Grid.Stop = []string{"0.005", "0.01"} },
		"emax with stops": func(s *Spec) {
			s.Strategy.Family = FamilyEMAX
			s.Grid = Grid{Short: []int{5}, Long: []int{20}, Stop: []string{"0.01"}}
		},
		"empty exposure": func(s *Spec) { s.HoldoutExposure = []string{" "} },
	}
	for name, mut := range bad {
		s := withStops(atrStops)
		mut(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// A trail uses the percent stop as its initial stop: its grid axis stays.
	s := withStops(chandelierStops)
	s.Grid.Stop = []string{"0.005", "0.01"}
	if err := s.Validate(); err != nil {
		t.Errorf("chandelier with two stops: %v", err)
	}
}

func TestLoadSpecRefusesUnknownStopsKeys(t *testing.T) {
	data, err := json.Marshal(withStops(atrStops))
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), `"stop_rule":"atr"`, `"stop_rule":"atr","atr_mutl":"3"`, 1))
	path := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSpec(path); err == nil || !strings.Contains(err.Error(), "atr_mutl") {
		t.Errorf("err %v", err)
	}
}

// fakeMRV writes an executable that prints stderr and then a completed run.
func fakeMRV(t *testing.T, stderr string) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "mrv")
	script := "#!/bin/sh\nprintf '" + stderr + "' >&2\necho 'run r-1: completed'\n" +
		`echo '{"trades":40,"initial_balance":{"amount":"10000","currency":"USD"},"equity":{"amount":"10100","currency":"USD"}}'` + "\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestProcessRecordsTheReportedStops(t *testing.T) {
	st := withStops(atrStops).Strategy
	st.Executable = fakeMRV(t, `stops: v1 stop=atr atr-period=14 atr-mult=2 trail=none\n`)
	p := &Process{Strategy: st, Instr: "EURUSD", Interval: "h1", Timeout: 5 * time.Second}
	r := p.Run(context.Background(), RunSpec{Params: m20b, Window: Window{day(2010, 1, 1), day(2015, 1, 1)}})
	if !r.OK() || r.Stops != "v1 stop=atr atr-period=14 atr-mult=2 trail=none" {
		t.Errorf("run %+v", r)
	}
}

// A strategy that does not report its stop rules fails the run: the record
// could not say what ran.
func TestProcessRequiresTheReportedStops(t *testing.T) {
	st := withStops(atrStops).Strategy
	st.Executable = fakeMRV(t, ``)
	p := &Process{Strategy: st, Instr: "EURUSD", Interval: "h1", Timeout: 5 * time.Second}
	r := p.Run(context.Background(), RunSpec{Params: m20b, Window: Window{day(2010, 1, 1), day(2015, 1, 1)}})
	if r.OK() || !strings.Contains(r.Err, "stop rules") {
		t.Errorf("run %+v", r)
	}
	// Without strategy.stops nothing is required.
	st.Stops = nil
	p.Strategy = st
	if r := p.Run(context.Background(), RunSpec{Params: m20b, Window: Window{day(2010, 1, 1), day(2015, 1, 1)}}); !r.OK() || r.Stops != "" {
		t.Errorf("run without stops %+v", r)
	}
}

func TestExecuteRecordsStopsAndHoldoutExposure(t *testing.T) {
	spec := withStops(atrStops)
	spec.HoldoutExposure = []string{"AUDUSD H1 2024-01-01 to 2024-07-01 smoke runs (strategies#19)"}
	f := &fakeRunner{trades: 9, equity: map[Params]string{m20a: "10500", m20b: "10400", m50a: "10100", {Lookback: 50, Entry: "0.004", Stop: "0.01"}: "9000"}}
	rep, err := Experiment{Spec: spec, Runner: f}.Execute(context.Background())
	if err != nil || rep.Status != StatusComplete {
		t.Fatalf("status %s, err %v", rep.Status, err)
	}
	lim := strings.Join(rep.Limitations, "\n")
	for _, want := range []string{
		"Stops: stop-rule=atr atr-period=14 atr-mult=2 trail=none for every run",
		"percent stop is passed but unused",
		"Holdout already viewed: AUDUSD H1 2024-01-01 to 2024-07-01",
	} {
		if !strings.Contains(lim, want) {
			t.Errorf("limitations lack %q:\n%s", want, lim)
		}
	}
	if sum := rep.Summary(); !strings.Contains(sum, "stops stop-rule=atr atr-period=14 atr-mult=2 trail=none\n") {
		t.Errorf("summary:\n%s", sum)
	}
	data, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(data); !strings.Contains(s, `"stops":{"stop_rule":"atr","atr_period":14,"atr_mult":"2","trail":"none"}`) || !strings.Contains(s, `"holdout_exposure":[`) {
		t.Errorf("report JSON: %s", s)
	}
}

func TestRollingNotesStopsAndHoldoutExposure(t *testing.T) {
	base := withStops(fixedStops)
	base.HoldoutExposure = []string{"seen"}
	rs := RollingSpec{ID: "roll", Base: base}
	rep, _, _ := Rolling{Spec: rs, Runner: &fakeRunner{}}.Execute(context.Background())
	notes := strings.Join(rep.Notes, "\n")
	if !strings.Contains(notes, "Stops: stop-rule=pct trail=fixed trail-dist=0.0015") || !strings.Contains(notes, "Holdout already viewed: seen") {
		t.Errorf("notes:\n%s", notes)
	}
}

// loadStops writes a spec whose strategy.stops is the raw JSON and loads it.
func loadStops(t *testing.T, tick, stops string) error {
	t.Helper()
	s := testMRVSpec()
	s.Strategy.Tick = tick
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	var strat map[string]json.RawMessage
	if err := json.Unmarshal(m["strategy"], &strat); err != nil {
		t.Fatal(err)
	}
	strat["stops"] = json.RawMessage(stops)
	if m["strategy"], err = json.Marshal(strat); err != nil {
		t.Fatal(err)
	}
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

// An unused key is refused whatever its value: zero, empty and null decode to
// nothing, and would otherwise vanish from the record.
func TestLoadSpecRefusesUnusedStopsKeysEvenZero(t *testing.T) {
	for _, extra := range []string{
		`"atr_period":0`, `"atr_period":null`, `"atr_mult":""`, `"atr_mult":null`,
		`"trail_dist":""`, `"trail_dist":null`, `"chandelier_lookback":0`, `"chandelier_mult":null`,
		`"ATR_Period":0`,
	} {
		err := loadStops(t, "0.00001", `{"stop_rule":"pct","trail":"none",`+extra+`}`)
		if err == nil || !strings.Contains(err.Error(), "used only with") {
			t.Errorf("%s: err %v", extra, err)
		}
	}
	if err := loadStops(t, "0.00001", `{"stop_rule":"pct","trail":"none"}`); err != nil {
		t.Errorf("pct/none: %v", err)
	}
	if err := loadStops(t, "0.00001", `{"stop_rule":"pct","trail":"chandelier","atr_period":14,"chandelier_lookback":22,"chandelier_mult":"3"}`); err != nil {
		t.Errorf("chandelier: %v", err)
	}
}

// A fixed trail is checked against the spec's tick, so the spec must give one.
func TestFixedTrailNeedsTheTick(t *testing.T) {
	for _, tick := range []string{"", "0", "x"} {
		err := loadStops(t, tick, `{"stop_rule":"pct","trail":"fixed","trail_dist":"0.0015"}`)
		if err == nil || !strings.Contains(err.Error(), "tick") {
			t.Errorf("tick %q: err %v", tick, err)
		}
	}
}

func TestCheckReported(t *testing.T) {
	ok := []struct {
		st   Stops
		stop string
		line string
	}{
		{atrStops, "0.01", "v1 stop=atr atr-period=14 atr-mult=2 trail=none"},
		{atrStops, "0.01", "v1 stop=atr atr-period=14 atr-mult=2.0 trail=none"}, // numbers by value
		// A leading plus is a valid decimal (Trader's grammar), in the spec or the report.
		{Stops{Rule: StopRuleATR, ATRPeriod: 14, ATRMult: "+2.0", Trail: TrailNone}, "0.01", "v1 stop=atr atr-period=14 atr-mult=2 trail=none"},
		{Stops{Rule: StopRulePct, Trail: TrailFixed, TrailDist: "+0.0015"}, "+0.005", "v1 stop=pct stop-pct=0.005 trail=fixed trail-dist=0.0015"},
		{fixedStops, "0.005", "v1 stop=pct stop-pct=0.005 trail=fixed trail-dist=0.0015"},
		{chandelierStops, "0.01", "v1 stop=pct stop-pct=0.01 trail=chandelier atr-period=14 chandelier-lookback=22 chandelier-mult=3"},
		{Stops{Rule: StopRuleATR, ATRPeriod: 10, ATRMult: "1.5", Trail: TrailChandelier, ChandelierLookback: 22, ChandelierMult: "3"}, "0.01",
			"v1 stop=atr atr-period=10 atr-mult=1.5 trail=chandelier chandelier-lookback=22 chandelier-mult=3"},
	}
	for _, tc := range ok {
		if err := tc.st.checkReported(tc.line, tc.stop); err != nil {
			t.Errorf("%q: %v", tc.line, err)
		}
	}
	for _, line := range []string{
		"v1 stop=pct stop-pct=0.01 trail=none",                    // another rule
		"v1 stop=atr atr-period=20 atr-mult=2 trail=none",         // another period
		"v1 stop=atr atr-period=14 atr-mult=3 trail=none",         // another multiple
		"v1 stop=atr atr-period=14 atr-mult=2 trail=fixed",        // another trail
		"v1 stop=atr atr-period=14 atr-mult=2",                    // a field missing
		"v1 stop=atr atr-period=14 atr-mult=2 trail=none extra=1", // a field more
		"v1 stop=atr atr-period=14 atr-period=14 atr-mult=2 trail=none",
		"v2 stop=atr atr-period=14 atr-mult=2 trail=none",
		"stop=atr atr-period=14 atr-mult=2 trail=none",
		"v1 stop=atr atr-period=1e1 atr-mult=2 trail=none",
	} {
		if err := atrStops.checkReported(line, "0.01"); err == nil {
			t.Errorf("%q: no error", line)
		}
	}
	// A pct run must report the grid stop it was given.
	if err := fixedStops.checkReported("v1 stop=pct stop-pct=0.01 trail=fixed trail-dist=0.0015", "0.005"); err == nil {
		t.Error("another percent stop: no error")
	}
}

// A run that reports other stop rules than were asked for fails, and keeps its
// line and RunID for diagnosis.
func TestProcessFailsARunWithOtherStops(t *testing.T) {
	st := withStops(atrStops).Strategy
	st.Executable = fakeMRV(t, `stops: v1 stop=pct stop-pct=0.01 trail=none\n`)
	p := &Process{Strategy: st, Instr: "EURUSD", Interval: "h1", Timeout: 5 * time.Second}
	r := p.Run(context.Background(), RunSpec{Params: m20b, Window: Window{day(2010, 1, 1), day(2015, 1, 1)}})
	if r.OK() || !strings.Contains(r.Err, "not the requested") {
		t.Errorf("run %+v", r)
	}
	if r.Stops != "v1 stop=pct stop-pct=0.01 trail=none" || r.Outcome == nil || r.Outcome.RunID != "r-1" {
		t.Errorf("kept stops %q, outcome %+v", r.Stops, r.Outcome)
	}
}

// A spec value with a leading plus validates, and MRV's normalized report of it
// matches: the run is not thrown out.
func TestProcessAcceptsASignedSpecValue(t *testing.T) {
	spec := withStops(Stops{Rule: StopRuleATR, ATRPeriod: 14, ATRMult: "+2.0", Trail: TrailNone})
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	st := spec.Strategy
	st.Executable = fakeMRV(t, `stops: v1 stop=atr atr-period=14 atr-mult=2 trail=none\n`)
	p := &Process{Strategy: st, Instr: "EURUSD", Interval: "h1", Timeout: 5 * time.Second}
	if r := p.Run(context.Background(), RunSpec{Params: m20b, Window: Window{day(2010, 1, 1), day(2015, 1, 1)}}); !r.OK() {
		t.Errorf("run %+v", r)
	}
}
