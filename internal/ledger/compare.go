package ledger

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/rustyeddy/investor/internal/portfolio"
	"github.com/rustyeddy/investor/internal/wfa"
)

// CompareVersion is the comparison's output format. Change it when a field
// changes meaning or is removed.
const CompareVersion = 1

// How far two aligned windows can be compared.
const (
	// Verified: both runs reconcile, every setup fact that limits comparability
	// is recorded on both sides, and none differs.
	Verified = "verified"
	// Unverified: nothing recorded differs, but both sides omit a fact (Unverified
	// names it), so parity is not confirmed.
	Unverified = "unverified"
	// NotComparable: a run does not reconcile, or a fact that limits
	// comparability differs.
	NotComparable = "not comparable"
)

// Kinds of difference between two aligned windows.
const (
	// Limits is a difference that limits comparability: the runs did not see
	// the same market, capital or execution.
	Limits = "limits"
	// Design is what the variant changed on purpose, or what selection chose.
	Design = "design"
	// Provenance is a different build of Trader or the strategy.
	Provenance = "provenance"
)

// OtherCosts says what the comparison knows of costs besides the spread.
const OtherCosts = "none recorded: Trader's journal records no commission or financing"

// RunComparison sets a variant beside a baseline, window by window.
type RunComparison struct {
	Version       int         `json:"compare_version"`
	LedgerVersion int         `json:"ledger_version"`
	Baseline      Side        `json:"baseline"`
	Variant       Side        `json:"variant"`
	Windows       []Aligned   `json:"windows"`   // in test-window order
	Unmatched     []Unmatched `json:"unmatched"` // windows only one side has
	Aggregate     *Aggregate  `json:"aggregate,omitempty"`
}

// Side is one side's experiments: a single experiment, or the windows of a
// rolling experiment.
type Side struct {
	ID          string   `json:"id"`
	Experiments []string `json:"experiments"`
	Stops       string   `json:"stops"` // the spec's stop rules
}

// Unmatched is a window one side has and the other does not.
type Unmatched struct {
	Side       string     `json:"side"` // baseline or variant
	Experiment string     `json:"experiment"`
	Window     wfa.Window `json:"window"`
}

// Aligned is one test window run by both sides.
type Aligned struct {
	Window   wfa.Window `json:"window"`
	Baseline Metrics    `json:"baseline"`
	Variant  Metrics    `json:"variant"`
	Delta    Delta      `json:"delta"` // variant minus baseline; empty where either is unknown
	// Differences are every recorded difference between the two runs' setup.
	Differences []Difference `json:"differences"`
	// Comparability is Verified, Unverified or NotComparable.
	Comparability string `json:"comparability"`
	// Unverified names the facts neither archive records, so their parity is
	// unknown.
	Unverified []string `json:"unverified,omitempty"`
}

// Difference is one setting that differs between the two sides.
type Difference struct {
	Kind     string `json:"kind"`
	Field    string `json:"field"`
	Baseline string `json:"baseline"`
	Variant  string `json:"variant"`
}

// Metrics are one side's out-of-sample run in a window.
type Metrics struct {
	Experiment string     `json:"experiment"`
	Package    string     `json:"package"`
	RunID      string     `json:"run_id"`
	Params     wfa.Params `json:"params"`
	Reconciled bool       `json:"reconciled"`
	// Issues say why the run's figures cannot be used: it does not reconcile, or
	// it did not run over the window it is aligned on. Its figures are then absent.
	Issues []string `json:"issues,omitempty"`

	InitialBalance *wfa.Money `json:"initial_balance,omitempty"`
	NetReturnPct   string     `json:"net_return_pct,omitempty"`   // Trader's, from equity
	MaxDrawdownPct string     `json:"max_drawdown_pct,omitempty"` // Trader's maximum percentage drawdown of equity
	Realized       *wfa.Money `json:"realized,omitempty"`
	Unrealized     *wfa.Money `json:"unrealized,omitempty"`
	// Trades are completed positions, and Wins, Losses and BreakEven are of
	// them, by the sign of their realized P&L.
	Trades    int `json:"trades"`
	Wins      int `json:"wins"`
	Losses    int `json:"losses"`
	BreakEven int `json:"break_even"`
	// CloseFills is Trader's trade count: one per close fill, partial exits and
	// exits of positions still open included.
	CloseFills int       `json:"close_fills"`
	OpenAtEnd  int       `json:"open_at_end"`
	Units      UnitStats `json:"units"`
	Exits      []Exit    `json:"exits"`
	// Spread is the ledger's estimated spread cost per quote currency, over
	// SpreadTrades closed trades; trades without a recorded spread are left out.
	Spread       []wfa.Money `json:"spread_cost"`
	SpreadTrades int         `json:"spread_trades"`
	// AtMid is Realized plus the estimated spread: what the closed trades would
	// have made at the mid price. Only when the spread covers all of Realized:
	// every closed trade has one, in the account currency, and no position still
	// open at the end has a partial exit.
	AtMid      *wfa.Money `json:"realized_at_mid,omitempty"`
	OtherCosts string     `json:"other_costs"`
	StopMoves  StopMoves  `json:"stop_moves"`
}

// UnitStats summarise the entry size of every position the run opened.
type UnitStats struct {
	Positions int    `json:"positions"`
	Mean      string `json:"mean,omitempty"` // to two places
	Median    string `json:"median,omitempty"`
	Min       string `json:"min,omitempty"`
	Max       string `json:"max,omitempty"`
}

// Exit is the closed trades with one exit cause.
type Exit struct {
	Cause    string     `json:"cause"`
	Trades   int        `json:"trades"`
	Realized *wfa.Money `json:"realized,omitempty"`
}

// Delta is variant minus baseline. Percentages are in percentage points.
type Delta struct {
	NetReturnPct   string `json:"net_return_pct,omitempty"`
	MaxDrawdownPct string `json:"max_drawdown_pct,omitempty"`
	Realized       string `json:"realized,omitempty"`
	Trades         *int   `json:"trades,omitempty"`
}

// Aggregate sums the windows that are comparable (Verified or Unverified).
// Each window starts from its own capital, so this is not a compounded equity
// curve: Basis says so.
type Aggregate struct {
	Windows    int      `json:"windows"`
	Unverified int      `json:"unverified_windows"` // included, with parity not confirmed
	Excluded   int      `json:"excluded_windows"`   // aligned but not comparable
	Basis      string   `json:"basis"`
	Baseline   Totals   `json:"baseline"`
	Variant    Totals   `json:"variant"`
	Notes      []string `json:"notes,omitempty"`
}

// Totals are one side's figures over the aggregated windows.
// The mean return, windows with a gain and worst drawdown are given only when
// every aggregated window records them; ReturnsRecorded and DrawdownsRecorded
// say how many do.
type Totals struct {
	Trades            int         `json:"trades"`
	Realized          *wfa.Money  `json:"realized,omitempty"`
	Spread            []wfa.Money `json:"spread_cost"`
	ReturnsRecorded   int         `json:"returns_recorded"`
	MeanNetReturnPct  string      `json:"mean_net_return_pct,omitempty"`
	WindowsWithProfit *int        `json:"windows_with_profit,omitempty"`
	DrawdownsRecorded int         `json:"drawdowns_recorded"`
	WorstDrawdownPct  string      `json:"worst_max_drawdown_pct,omitempty"`
	StopMoves         StopMoves   `json:"stop_moves"`
}

// Resolve finds a side's experiments: the experiment with that id, or every
// window of the rolling experiment with that id.
func Resolve(all []portfolio.Experiment, id string) ([]portfolio.Experiment, error) {
	var exact, rolling []portfolio.Experiment
	for _, e := range all {
		switch {
		case e.ID == id:
			exact = append(exact, e)
		case e.Report().Rolling == id:
			rolling = append(rolling, e)
		}
	}
	switch {
	case len(exact) > 1:
		return nil, fmt.Errorf("ledger: experiment id %q is used by %d packages", id, len(exact))
	case len(exact) == 1:
		return exact, nil
	case len(rolling) > 0:
		return rolling, nil
	}
	return nil, fmt.Errorf("ledger: no experiment or rolling experiment %q", id)
}

// Compare aligns the out-of-sample runs of baseline and variant (each an
// experiment or a rolling experiment) by test window and compares them.
func Compare(repo *portfolio.Repo, baseline, variant string) (RunComparison, error) {
	all, err := repo.List()
	if err != nil {
		return RunComparison{}, err
	}
	base, err := Resolve(all, baseline)
	if err != nil {
		return RunComparison{}, err
	}
	vari, err := Resolve(all, variant)
	if err != nil {
		return RunComparison{}, err
	}
	bw, err := byWindow(base)
	if err != nil {
		return RunComparison{}, err
	}
	vw, err := byWindow(vari)
	if err != nil {
		return RunComparison{}, err
	}
	c := RunComparison{Version: CompareVersion, LedgerVersion: Version,
		Baseline: side(baseline, base), Variant: side(variant, vari), Windows: []Aligned{}, Unmatched: []Unmatched{}}
	keys := slices.Collect(maps.Keys(bw))
	for k := range vw {
		if _, ok := bw[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b windowKey) int {
		if c := a.from.Compare(b.from); c != 0 {
			return c
		}
		return a.to.Compare(b.to)
	})
	for _, k := range keys {
		b, inBase := bw[k]
		v, inVar := vw[k]
		switch {
		case !inVar:
			c.Unmatched = append(c.Unmatched, Unmatched{Side: "baseline", Experiment: b.ID, Window: b.Report().Spec.Test})
		case !inBase:
			c.Unmatched = append(c.Unmatched, Unmatched{Side: "variant", Experiment: v.ID, Window: v.Report().Spec.Test})
		default:
			a, err := align(repo, b, v)
			if err != nil {
				return RunComparison{}, err
			}
			c.Windows = append(c.Windows, a)
		}
	}
	c.Aggregate = aggregate(c.Windows)
	return c, nil
}

// CompareVerdict is nil when at least one window is aligned and every aligned
// run reconciles with Trader.
func CompareVerdict(c RunComparison) error {
	if len(c.Windows) == 0 {
		return fmt.Errorf("ledger: %s and %s share no test window", c.Baseline.ID, c.Variant.ID)
	}
	bad := 0
	for _, w := range c.Windows {
		if !w.Baseline.Reconciled {
			bad++
		}
		if !w.Variant.Reconciled {
			bad++
		}
	}
	if bad > 0 {
		return fmt.Errorf("ledger: %d of %d compared runs do not reconcile", bad, 2*len(c.Windows))
	}
	return nil
}

type windowKey struct{ from, to time.Time }

func byWindow(es []portfolio.Experiment) (map[windowKey]portfolio.Experiment, error) {
	out := map[windowKey]portfolio.Experiment{}
	for _, e := range es {
		t := e.Report().Spec.Test
		k := windowKey{t.From.UTC(), t.To.UTC()}
		if prev, ok := out[k]; ok {
			return nil, fmt.Errorf("ledger: %s and %s have the same test window [%s, %s)", prev.ID, e.ID,
				t.From.Format(time.DateOnly), t.To.Format(time.DateOnly))
		}
		out[k] = e
	}
	return out, nil
}

func side(id string, es []portfolio.Experiment) Side {
	s := Side{ID: id, Stops: stopsOf(es[0].Report())}
	for _, e := range es {
		s.Experiments = append(s.Experiments, e.ID)
		if st := stopsOf(e.Report()); st != s.Stops {
			s.Stops = "varies by window"
		}
	}
	return s
}

func stopsOf(r wfa.Report) string {
	if r.Spec.Strategy.Stops == nil {
		return "default"
	}
	return r.Spec.Strategy.Stops.String()
}

// oosRun is the experiment's out-of-sample run, nil when it has none.
func oosRun(e portfolio.Experiment) *portfolio.Run {
	for k := range e.Runs {
		if e.Runs[k].Phase == wfa.PhaseTest {
			return &e.Runs[k]
		}
	}
	return nil
}

// result is the part of Trader's run result the comparison reads.
type compareResult struct {
	wfa.Summary
	BreakEven   int                        `json:"break_even"`
	Settings    map[string]json.RawMessage `json:"settings"`
	PriceSeries []struct {
		Instrument string `json:"instrument"`
		Bars       int    `json:"bars"`
		QuotedBars int    `json:"quoted_bars"`
	} `json:"price_series"`
}

func align(repo *portfolio.Repo, b, v portfolio.Experiment) (Aligned, error) {
	a := Aligned{Window: b.Report().Spec.Test, Differences: []Difference{}}
	var bres, vres *compareResult
	var err error
	if a.Baseline, bres, err = metrics(repo, b); err != nil {
		return a, err
	}
	if a.Variant, vres, err = metrics(repo, v); err != nil {
		return a, err
	}
	a.Differences = differences(b, v, bres, vres)
	a.Unverified = unverified(b, v, bres, vres)
	switch {
	case !a.Baseline.Reconciled || !a.Variant.Reconciled ||
		slices.ContainsFunc(a.Differences, func(d Difference) bool { return d.Kind == Limits }):
		a.Comparability = NotComparable
	case len(a.Unverified) > 0:
		a.Comparability = Unverified
	default:
		a.Comparability = Verified
	}
	a.Delta = delta(a.Baseline, a.Variant)
	return a, nil
}

func metrics(repo *portfolio.Repo, e portfolio.Experiment) (Metrics, *compareResult, error) {
	m := Metrics{Experiment: e.ID, Package: e.Path, Exits: []Exit{}, Spread: []wfa.Money{}, OtherCosts: OtherCosts}
	pr := oosRun(e)
	switch {
	case pr == nil:
		m.Issues = []string{"no out-of-sample run: nothing was selected"}
		return m, nil, nil
	case pr.RunID == "":
		m.Params, m.Issues = pr.Params, []string{"out-of-sample attempt has no Trader RunID: " + pr.Detail}
		return m, nil, nil
	}
	m.RunID, m.Params = pr.RunID, pr.Params
	if issues := windowIssues(e.Report().Spec.Test, *pr); len(issues) > 0 {
		m.Issues = issues
		return m, nil, nil
	}
	l, err := build(repo, e, []string{pr.RunID})
	if err != nil {
		return m, nil, err
	}
	if len(l.Runs) != 1 {
		m.Issues = append([]string{"evidence is " + string(l.Evidence)}, l.Problems...)
		return m, nil, nil
	}
	run := l.Runs[0]
	m.StopMoves = run.StopMoves
	if !run.Reconciled {
		m.Issues = append([]string{"the run's ledger does not reconcile with Trader"}, run.Issues...)
		for _, c := range run.Reconciliation {
			if !c.OK {
				m.Issues = append(m.Issues, fmt.Sprintf("%s: Trader %s, ledger %s", c.Name, c.Trader, c.Ledger))
			}
		}
		return m, nil, nil
	}
	var res compareResult
	if err := json.Unmarshal(pr.Record.Result, &res); err != nil {
		m.Issues = []string{"run.json result does not parse: " + err.Error()}
		return m, nil, nil
	}
	runFigures(&m, run, res)
	return m, &res, nil
}

// windowIssues checks that the out-of-sample attempt, and Trader's run where it
// records its bounds, cover exactly the test window the experiment is aligned on.
func windowIssues(test wfa.Window, pr portfolio.Run) []string {
	var out []string
	if !sameWindow(pr.Window, test) {
		out = append(out, fmt.Sprintf("the out-of-sample attempt covers %s, not the spec's test window %s", windowString(pr.Window), windowString(test)))
	}
	if r := pr.Record; r != nil && !r.From.IsZero() && !r.To.IsZero() && !sameWindow(wfa.Window{From: r.From, To: r.To}, test) {
		out = append(out, fmt.Sprintf("Trader's run %s covers %s, not the spec's test window %s", pr.RunID,
			windowString(wfa.Window{From: r.From, To: r.To}), windowString(test)))
	}
	return out
}

func sameWindow(a, b wfa.Window) bool { return a.From.Equal(b.From) && a.To.Equal(b.To) }

// runFigures fills m from a reconciled run's ledger and Trader's result.
func runFigures(m *Metrics, run Run, res compareResult) {
	m.Reconciled = true
	m.StopMoves = run.StopMoves
	ib, realized := res.InitialBalance, res.Realized
	m.InitialBalance, m.Realized, m.Unrealized = &ib, &realized, res.Unrealized
	if res.NetReturnPct != nil {
		m.NetReturnPct = canonical(*res.NetReturnPct)
	}
	if res.MaxPercentDrawdown != nil {
		m.MaxDrawdownPct = canonical(res.MaxPercentDrawdown.Pct)
	}
	m.Trades, m.CloseFills, m.OpenAtEnd = len(run.Trades), res.Trades, len(run.Open)
	for _, t := range run.Trades {
		r, ok := new(big.Rat), false
		if t.Realized != nil {
			r, ok = r.SetString(t.Realized.Amount)
		}
		switch {
		case !ok:
		case r.Sign() > 0:
			m.Wins++
		case r.Sign() < 0:
			m.Losses++
		default:
			m.BreakEven++
		}
	}
	m.Units = unitStats(run)
	m.Exits = exits(run)
	spread := map[string]*big.Rat{}
	for _, t := range run.Trades {
		if t.SpreadCost == nil {
			continue
		}
		m.SpreadTrades++
		addTo(spread, *t.SpreadCost)
	}
	m.Spread = moneys(spread)
	partial := slices.ContainsFunc(run.Open, func(p Position) bool { return len(p.Exits) > 0 })
	if m.SpreadTrades == m.Trades && !partial && len(m.Spread) <= 1 && m.Realized != nil {
		cost := wfa.Money{Amount: "0", Currency: run.AccountCurrency}
		if len(m.Spread) == 1 {
			cost = m.Spread[0]
		}
		if cost.Currency == m.Realized.Currency {
			sum := map[string]*big.Rat{}
			addTo(sum, *m.Realized)
			addTo(sum, cost)
			mid := moneys(sum)[0]
			m.AtMid = &mid
		}
	}
}

func unitStats(run Run) UnitStats {
	var units []*big.Rat
	add := func(s string) {
		if r, ok := new(big.Rat).SetString(s); ok {
			units = append(units, r)
		}
	}
	for _, t := range run.Trades {
		add(t.Units)
	}
	for _, p := range run.Open {
		add(p.Entry.Units)
	}
	st := UnitStats{Positions: len(units)}
	if len(units) == 0 {
		return st
	}
	slices.SortFunc(units, func(a, b *big.Rat) int { return a.Cmp(b) })
	sum := new(big.Rat)
	for _, u := range units {
		sum.Add(sum, u)
	}
	n := len(units)
	median := new(big.Rat).Set(units[n/2])
	if n%2 == 0 {
		median.Add(units[n/2-1], units[n/2]).Quo(median, big.NewRat(2, 1))
	}
	st.Mean = sum.Quo(sum, big.NewRat(int64(n), 1)).FloatString(2)
	st.Median, st.Min, st.Max = ratString(median), ratString(units[0]), ratString(units[n-1])
	return st
}

func exits(run Run) []Exit {
	by := map[string]*Exit{}
	sums := map[string]map[string]*big.Rat{}
	unknown := map[string]bool{}
	for _, t := range run.Trades {
		x := by[t.ExitCause]
		if x == nil {
			x = &Exit{Cause: t.ExitCause}
			by[t.ExitCause], sums[t.ExitCause] = x, map[string]*big.Rat{}
		}
		x.Trades++
		if t.Realized == nil {
			unknown[t.ExitCause] = true
		} else {
			addTo(sums[t.ExitCause], *t.Realized)
		}
	}
	out := []Exit{}
	for _, cause := range slices.Sorted(maps.Keys(by)) {
		x := *by[cause]
		if ms := moneys(sums[cause]); !unknown[cause] && len(ms) == 1 {
			x.Realized = &ms[0]
		}
		out = append(out, x)
	}
	return out
}

// differences lists every recorded difference in the two runs' setup.
func differences(b, v portfolio.Experiment, bres, vres *compareResult) []Difference {
	br, vr := b.Report(), v.Report()
	out := []Difference{}
	diff := func(kind, field, x, y string) {
		if x != y {
			out = append(out, Difference{Kind: kind, Field: field, Baseline: x, Variant: y})
		}
	}
	diff(Limits, "instrument", br.Spec.Instrument, vr.Spec.Instrument)
	diff(Limits, "interval", br.Spec.Interval, vr.Spec.Interval)
	bd, vd := dataCheck(br), dataCheck(vr)
	diff(Limits, "data.source", bd.Source, vd.Source)
	diff(Limits, "data.fingerprint", bd.Fingerprint, vd.Fingerprint)
	diff(Limits, "data.bars", fmt.Sprint(bd.Bars), fmt.Sprint(vd.Bars))
	diff(Limits, "data.complete", fmt.Sprint(bd.Complete), fmt.Sprint(vd.Complete))
	diff(Limits, "data.gaps", fmt.Sprint(bd.Gaps), fmt.Sprint(vd.Gaps))
	if bres != nil && vres != nil {
		diff(Limits, "initial_balance", canonical(bres.InitialBalance.Amount)+" "+bres.InitialBalance.Currency,
			canonical(vres.InitialBalance.Amount)+" "+vres.InitialBalance.Currency)
		diff(Limits, "bars", fmt.Sprint(bres.Bars), fmt.Sprint(vres.Bars))
		diff(Limits, "price_series", compact(bres.PriceSeries), compact(vres.PriceSeries))
		for _, k := range slices.Sorted(maps.Keys(union(bres.Settings, vres.Settings))) {
			x, y := setting(bres.Settings, k, br.Spec.Instrument), setting(vres.Settings, k, vr.Spec.Instrument)
			diff(Limits, "settings."+k, x, y)
		}
	}
	diff(Design, "family", br.Spec.Strategy.Family, vr.Spec.Strategy.Family)
	diff(Design, "stops", stopsOf(br), stopsOf(vr))
	diff(Design, "train", windowString(br.Spec.Train), windowString(vr.Spec.Train))
	diff(Design, "grid", compact(br.Spec.Grid), compact(vr.Spec.Grid))
	diff(Design, "selection", compact(br.Spec.Selection), compact(vr.Spec.Selection))
	bp, vp := wfa.Params{}, wfa.Params{}
	if r := oosRun(b); r != nil {
		bp = r.Params
	}
	if r := oosRun(v); r != nil {
		vp = r.Params
	}
	diff(Design, "selected", params(bp), params(vp))
	for _, k := range []string{"trader_version", "trader_build", "strategy_build"} {
		diff(Provenance, k, br.Provenance[k], vr.Provenance[k])
	}
	return out
}

// unverified names the facts that limit comparability and that neither side
// records, so that matching "not recorded" never reads as confirmed parity.
// A fact one side records and the other does not is already a limits
// difference. Data must also be fingerprinted and complete on both sides, and
// each run's bounds recorded by Trader.
func unverified(b, v portfolio.Experiment, bres, vres *compareResult) []string {
	br, vr := b.Report(), v.Report()
	var out []string
	bd, vd := dataCheck(br), dataCheck(vr)
	switch {
	case !hasDataCheck(br) && !hasDataCheck(vr):
		out = append(out, "out-of-sample data check covering the test window (source, fingerprint, bars, gaps)")
	default:
		if bd.Fingerprint == "" && vd.Fingerprint == "" {
			out = append(out, "out-of-sample data fingerprint")
		}
		if !bd.Complete && !vd.Complete {
			out = append(out, "complete out-of-sample data coverage")
		}
	}
	for _, side := range []struct {
		name string
		e    portfolio.Experiment
	}{{"baseline", b}, {"variant", v}} {
		if r := oosRun(side.e); r != nil && r.Record != nil && (r.Record.From.IsZero() || r.Record.To.IsZero()) {
			out = append(out, "Trader's run bounds ("+side.name+")")
		}
	}
	if bres != nil && vres != nil {
		if bres.Settings == nil && vres.Settings == nil {
			out = append(out, "execution settings")
		}
		if bres.PriceSeries == nil && vres.PriceSeries == nil {
			out = append(out, "Trader's price series")
		}
	}
	return out
}

func hasDataCheck(r wfa.Report) bool {
	return slices.ContainsFunc(r.Data, func(d wfa.DataCheck) bool {
		return d.Phase == wfa.PhaseTest && sameWindow(d.Window, r.Spec.Test)
	})
}

// dataCheck is the report's data check of exactly the test window. A check of
// another window is not evidence for this one: it is reported as such.
func dataCheck(r wfa.Report) wfa.DataCheck {
	var other []string
	for _, d := range r.Data {
		if d.Phase != wfa.PhaseTest {
			continue
		}
		if sameWindow(d.Window, r.Spec.Test) {
			return d
		}
		other = append(other, windowString(d.Window))
	}
	if len(other) > 0 {
		return wfa.DataCheck{Source: "not recorded for the test window (checked " + strings.Join(other, ", ") + ")"}
	}
	return wfa.DataCheck{Source: "not recorded"}
}

// setting is one execution setting as compact JSON; for instruments, only the
// compared instrument's entry.
func setting(s map[string]json.RawMessage, key, instrument string) string {
	raw, ok := s[key]
	if !ok {
		return "not recorded"
	}
	if key == "instruments" {
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) == nil {
			for _, item := range list {
				var in struct {
					Instrument string `json:"instrument"`
				}
				if json.Unmarshal(item, &in) == nil && strings.EqualFold(in.Instrument, instrument) {
					return compact(item)
				}
			}
			return "not recorded for " + instrument
		}
	}
	return compact(raw)
}

func union(a, b map[string]json.RawMessage) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

// compact is v as compact JSON with object keys sorted, so neither formatting
// nor key order reads as a difference. Numbers keep their exact text.
func compact(v any) string {
	raw, ok := v.(json.RawMessage)
	if !ok {
		var err error
		if raw, err = json.Marshal(v); err != nil {
			return fmt.Sprintf("%v", v)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var x any
	if err := dec.Decode(&x); err != nil {
		return string(raw)
	}
	out, err := json.Marshal(x) // maps marshal with sorted keys
	if err != nil {
		return string(raw)
	}
	return string(out)
}

func windowString(w wfa.Window) string {
	return fmt.Sprintf("[%s, %s)", w.From.UTC().Format(time.DateOnly), w.To.UTC().Format(time.DateOnly))
}

func delta(b, v Metrics) Delta {
	var d Delta
	if !b.Reconciled || !v.Reconciled {
		return d
	}
	d.NetReturnPct = subtract(v.NetReturnPct, b.NetReturnPct)
	d.MaxDrawdownPct = subtract(v.MaxDrawdownPct, b.MaxDrawdownPct)
	if b.Realized != nil && v.Realized != nil && b.Realized.Currency == v.Realized.Currency {
		if s := subtract(v.Realized.Amount, b.Realized.Amount); s != "" {
			d.Realized = s + " " + v.Realized.Currency
		}
	}
	n := v.Trades - b.Trades
	d.Trades = &n
	return d
}

// aggregate totals the comparable windows.
func aggregate(ws []Aligned) *Aggregate {
	var used []Aligned
	unverifiedWindows := 0
	for _, w := range ws {
		switch w.Comparability {
		case Verified:
			used = append(used, w)
		case Unverified:
			used = append(used, w)
			unverifiedWindows++
		}
	}
	if len(used) == 0 {
		return nil
	}
	ag := &Aggregate{Windows: len(used), Unverified: unverifiedWindows, Excluded: len(ws) - len(used),
		Basis: "Each window starts from its own initial capital. Trades, realized P&L and spread are summed over the " +
			"windows and the net return is the mean of the windows' returns; none of this is a compounded equity curve."}
	capital := map[string]bool{}
	for _, w := range used {
		for _, m := range []Metrics{w.Baseline, w.Variant} {
			if m.InitialBalance != nil {
				capital[canonical(m.InitialBalance.Amount)+" "+m.InitialBalance.Currency] = true
			}
		}
	}
	if len(capital) == 1 {
		for k := range capital {
			ag.Basis += " Every window starts from " + k + "."
		}
	} else {
		ag.Notes = append(ag.Notes, "initial capital differs between windows ("+strings.Join(slices.Sorted(maps.Keys(capital)), ", ")+
			"): the summed P&L mixes scales; compare the mean return")
	}
	ag.Baseline = totals(used, func(w Aligned) Metrics { return w.Baseline })
	ag.Variant = totals(used, func(w Aligned) Metrics { return w.Variant })
	if ag.Excluded > 0 {
		ag.Notes = append(ag.Notes, fmt.Sprintf("%d of %d aligned windows are left out as not comparable", ag.Excluded, len(ws)))
	}
	if ag.Unverified > 0 {
		ag.Notes = append(ag.Notes, fmt.Sprintf("%d included windows are unverified: both archives omit facts that limit comparability", ag.Unverified))
	}
	for _, side := range []struct {
		name string
		t    Totals
	}{{"baseline", ag.Baseline}, {"variant", ag.Variant}} {
		if side.t.ReturnsRecorded < len(used) {
			ag.Notes = append(ag.Notes, fmt.Sprintf("the %s records a net return in %d of %d windows: no mean return or windows with a gain", side.name, side.t.ReturnsRecorded, len(used)))
		}
		if side.t.DrawdownsRecorded < len(used) {
			ag.Notes = append(ag.Notes, fmt.Sprintf("the %s records a drawdown in %d of %d windows: no worst drawdown", side.name, side.t.DrawdownsRecorded, len(used)))
		}
	}
	return ag
}

func totals(ws []Aligned, pick func(Aligned) Metrics) Totals {
	t := Totals{}
	realized, spread := map[string]*big.Rat{}, map[string]*big.Rat{}
	mean := new(big.Rat)
	gains := 0
	var worst *big.Rat
	for _, w := range ws {
		m := pick(w)
		t.Trades += m.Trades
		if m.Realized != nil {
			addTo(realized, *m.Realized)
		}
		for _, s := range m.Spread {
			addTo(spread, s)
		}
		if r, ok := new(big.Rat).SetString(m.NetReturnPct); ok && m.NetReturnPct != "" {
			mean.Add(mean, r)
			t.ReturnsRecorded++
			if r.Sign() > 0 {
				gains++
			}
		}
		if r, ok := new(big.Rat).SetString(m.MaxDrawdownPct); ok && m.MaxDrawdownPct != "" {
			t.DrawdownsRecorded++
			if worst == nil || r.Cmp(worst) > 0 {
				worst = r
			}
		}
		t.StopMoves.AmendsRequested += m.StopMoves.AmendsRequested
		t.StopMoves.AmendsApplied += m.StopMoves.AmendsApplied
		t.StopMoves.AmendsRefused += m.StopMoves.AmendsRefused
		t.StopMoves.Trailed += m.StopMoves.Trailed
	}
	if ms := moneys(realized); len(ms) == 1 {
		t.Realized = &ms[0]
	}
	t.Spread = moneys(spread)
	if t.ReturnsRecorded == len(ws) {
		t.MeanNetReturnPct = trim(mean.Quo(mean, big.NewRat(int64(len(ws)), 1)).FloatString(8))
		t.WindowsWithProfit = &gains
	}
	if t.DrawdownsRecorded == len(ws) {
		t.WorstDrawdownPct = ratString(worst)
	}
	return t
}

// addTo adds m to the per-currency sums.
func addTo(sums map[string]*big.Rat, m wfa.Money) {
	r, ok := new(big.Rat).SetString(m.Amount)
	if !ok {
		return
	}
	if sums[m.Currency] == nil {
		sums[m.Currency] = new(big.Rat)
	}
	sums[m.Currency].Add(sums[m.Currency], r)
}

func moneys(sums map[string]*big.Rat) []wfa.Money {
	out := []wfa.Money{}
	for _, c := range slices.Sorted(maps.Keys(sums)) {
		out = append(out, wfa.Money{Amount: ratString(sums[c]), Currency: c})
	}
	return out
}

// subtract is a − b as an exact decimal, empty when either is not one.
func subtract(a, b string) string {
	x, ok1 := new(big.Rat).SetString(a)
	y, ok2 := new(big.Rat).SetString(b)
	if a == "" || b == "" || !ok1 || !ok2 {
		return ""
	}
	return ratString(x.Sub(x, y))
}

// canonical writes a decimal without trailing zeros, so "1.50" and "1.5" agree.
func canonical(s string) string {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return s
	}
	return ratString(r)
}

// ratString writes a decimal exactly (the inputs are decimals, so their sums
// and differences are too), without trailing zeros.
func ratString(r *big.Rat) string {
	for places := 0; places <= 18; places++ {
		s := r.FloatString(places)
		if x, _ := new(big.Rat).SetString(s); x.Cmp(r) == 0 {
			return s
		}
	}
	return trim(r.FloatString(18))
}

func trim(s string) string {
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		return "0"
	}
	return s
}
