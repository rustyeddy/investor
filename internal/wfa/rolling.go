package wfa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rustyeddy/investor/internal/market"
)

// RollingSpec is a rolling walk-forward experiment: the same experiment (Base)
// run on a fixed list of train/test windows, each chosen from its own training
// window alone. The windows are written out in full, fixed before any
// out-of-sample result exists; none is added by rule. See docs/wfa.md.
type RollingSpec struct {
	ID      string          `json:"id"`
	Base    Spec            `json:"base"`
	Windows []RollingWindow `json:"windows"`
}

// RollingWindow is one train/test pair. The test window starts where training
// ends.
type RollingWindow struct {
	Train Window `json:"train"`
	Test  Window `json:"test"`
}

// LoadRollingSpec reads and validates a rolling spec file. Unknown fields are
// errors.
func LoadRollingSpec(path string) (RollingSpec, error) {
	f, err := os.Open(path)
	if err != nil {
		return RollingSpec{}, err
	}
	defer f.Close()
	var s RollingSpec
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return RollingSpec{}, fmt.Errorf("rolling spec %s: %w", path, err)
	}
	if err := s.Validate(); err != nil {
		return RollingSpec{}, fmt.Errorf("rolling spec %s: %w", path, err)
	}
	return s, nil
}

// Validate checks the schedule and every window's experiment. Besides what
// Spec.Validate guarantees for each window (ordered, clear of the holdout), each
// test window starts exactly where its training ends, and the test windows are
// in time order and do not overlap.
func (s RollingSpec) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if strings.TrimSpace(s.ID) == "" {
		bad("id is required")
	}
	if s.Base.ID != "" || !s.Base.Train.From.IsZero() || !s.Base.Train.To.IsZero() ||
		!s.Base.Test.From.IsZero() || !s.Base.Test.To.IsZero() {
		bad("base must not set id, train or test: each window sets them")
	}
	if len(s.Windows) == 0 {
		bad("windows: at least one is required")
	}
	for i, w := range s.Windows {
		if !w.Test.From.Equal(w.Train.To) {
			bad("window %d: test starts %s, not where training ends (%s)", i+1, dateOnly(w.Test.From), dateOnly(w.Train.To))
		}
		if i > 0 && w.Test.From.Before(s.Windows[i-1].Test.To) {
			bad("window %d: test starts %s, before window %d's test ends (%s)", i+1, dateOnly(w.Test.From), i, dateOnly(s.Windows[i-1].Test.To))
		}
	}
	ids := map[string]int{}
	for i, sp := range s.Specs() {
		if err := sp.Validate(); err != nil {
			bad("window %d: %w", i+1, err)
		}
		if j, dup := ids[sp.ID]; dup {
			bad("window %d: id %s is window %d's too: test windows must start on different days", i+1, sp.ID, j)
		}
		ids[sp.ID] = i + 1
	}
	return errors.Join(errs...)
}

// Specs is one experiment spec per window, with the window's dates and an ID
// made from the rolling ID and the test window's start: <id>-oos<YYYYMMDD>.
func (s RollingSpec) Specs() []Spec {
	out := make([]Spec, len(s.Windows))
	for i, w := range s.Windows {
		sp := s.Base
		sp.ID = s.ID + "-oos" + w.Test.From.UTC().Format("20060102")
		sp.Train, sp.Test = w.Train, w.Test
		out[i] = sp
	}
	return out
}

func dateOnly(t time.Time) string { return t.UTC().Format(time.DateOnly) }

// Rolling statuses.
const (
	RollingComplete   = "complete"   // Every window ended complete or with no selection.
	RollingIncomplete = "incomplete" // A window failed; later windows were not run.
)

// WindowResult is one window's outcome, read from its report.
type WindowResult struct {
	ID       string  `json:"id"`
	Status   string  `json:"status"`
	Train    Window  `json:"train"`
	Test     Window  `json:"test"`
	Selected *Params `json:"selected,omitempty"`
	// The OOS run, from Trader's summary: absent when nothing was selected.
	OOSRunID           string `json:"oos_run_id,omitempty"`
	OOSTrades          int    `json:"oos_trades,omitempty"`
	OOSInitialBalance  *Money `json:"oos_initial_balance,omitempty"`
	OOSEquity          *Money `json:"oos_equity,omitempty"`
	OOSRealized        *Money `json:"oos_realized,omitempty"`
	OOSUnrealized      *Money `json:"oos_unrealized,omitempty"`
	OOSNetReturn       string `json:"oos_net_return,omitempty"` // (equity - initial) / initial, 8 places.
	OOSMaxDrawdownPct  string `json:"oos_max_percent_drawdown,omitempty"`
	OOSFillPricePolicy string `json:"oos_fill_price_policy,omitempty"`
}

// Aggregate combines the windows with an OOS run. Trader values each window's
// account; these are research-level combinations of those values, defined here
// and in docs/wfa.md, never a spliced equity curve.
type Aggregate struct {
	Windows     int `json:"windows"`      // Windows with an OOS run.
	NoSelection int `json:"no_selection"` // Windows where nothing was eligible.
	// CapitalReset: every window starts from Trader's initial balance, as each
	// run does. Total P&L is the sum of (equity - initial balance); the mean
	// return is the plain average of the window returns.
	CapitalResetTotalPnL   Money  `json:"capital_reset_total_pnl"`
	CapitalResetMeanReturn string `json:"capital_reset_mean_return"`
	// Compounded is prod(1 + r_i) - 1 over the windows in time order: the return
	// if each window's ending equity had been the next window's capital, assuming
	// returns scale with capital. A no-selection window counts as cash, r = 0.
	// Hypothetical: Trader did not run it.
	CompoundedReturn string `json:"compounded_return"`
	// WorstWindowDrawdownPct is the largest of the windows' own maximum
	// percentage drawdowns, not a drawdown of any combined curve. It is empty
	// unless every window with an OOS run reports its drawdown.
	WorstWindowDrawdownPct string `json:"worst_window_max_percent_drawdown"`
	DistinctSelections     int    `json:"distinct_selections"`
}

// RollingReport is the consolidated record of a rolling experiment. Each
// window's full report is written separately, under its own ID.
type RollingReport struct {
	ID        string         `json:"id"`
	Status    string         `json:"status"`
	CreatedAt time.Time      `json:"created_at"`
	Spec      RollingSpec    `json:"spec"`
	Windows   []WindowResult `json:"windows"`
	Aggregate *Aggregate     `json:"aggregate,omitempty"`
	Rationale string         `json:"rationale,omitempty"`
	Notes     []string       `json:"notes"`
}

// Rolling is everything ExecuteRolling needs; the fields are those of
// Experiment, shared by every window.
type Rolling struct {
	Spec          RollingSpec
	Runner        Runner
	Source        market.Source
	Now           func() time.Time
	Identify      func(dir string) string
	TraderVersion func(ctx context.Context, exe string) string
}

// Execute runs the windows in time order, each as an independent Experiment:
// its own preflight, training grid, choice from its own training window, and one
// OOS run. A window whose grid completed with nothing eligible is recorded and
// the next window runs. A failed training run stops its window before any
// choice (StrictTraining). Any failure stops the experiment: the windows so far are returned and
// the rest are not run. It returns the consolidated report and every window's
// report, which carries the rolling ID.
func (r Rolling) Execute(ctx context.Context) (RollingReport, []Report, error) {
	now := r.Now
	if now == nil {
		now = time.Now
	}
	rep := RollingReport{ID: r.Spec.ID, CreatedAt: now().UTC(), Spec: r.Spec, Notes: []string{
		"Each window is chosen from its own training window alone; no OOS result informs another window's choice.",
		"Aggregates combine Trader-valued windows by the rules stated with them; no equity curves are spliced.",
	}}
	if st := r.Spec.Base.Strategy.Stops; st != nil {
		rep.Notes = append(rep.Notes, "Stops: "+st.String()+" for every run of every window.")
	}
	for _, x := range r.Spec.Base.HoldoutExposure {
		rep.Notes = append(rep.Notes, "Holdout already viewed: "+x)
	}
	if err := r.Spec.Validate(); err != nil {
		return rep, nil, fmt.Errorf("rolling spec: %w", err)
	}
	var reports []Report
	for _, sp := range r.Spec.Specs() {
		e := Experiment{Spec: sp, Runner: r.Runner, Source: r.Source, Now: r.Now, Identify: r.Identify, TraderVersion: r.TraderVersion, StrictTraining: true}
		wr, err := e.Execute(ctx)
		wr.Rolling = r.Spec.ID
		reports = append(reports, wr)
		rep.Windows = append(rep.Windows, windowResult(wr))
		if err != nil {
			rep.Status = RollingIncomplete
			rep.Rationale = fmt.Sprintf("window %s ended %s; later windows were not run", wr.ID, wr.Status)
			return rep, reports, fmt.Errorf("window %s: %w", wr.ID, err)
		}
	}
	agg, err := aggregate(rep.Windows)
	if err != nil {
		rep.Status = RollingIncomplete
		rep.Rationale = "aggregate: " + err.Error()
		return rep, reports, err
	}
	rep.Status, rep.Aggregate = RollingComplete, &agg
	return rep, reports, nil
}

func windowResult(r Report) WindowResult {
	w := WindowResult{ID: r.ID, Status: r.Status, Train: r.Spec.Train, Test: r.Spec.Test, Selected: r.Selected}
	if r.OOS == nil || r.OOS.Outcome == nil {
		return w
	}
	o := r.OOS.Outcome
	w.OOSRunID = o.RunID
	if s := o.Summary; s != nil {
		init, eq, real := s.InitialBalance, s.Equity, s.Realized
		w.OOSTrades, w.OOSInitialBalance, w.OOSEquity, w.OOSRealized, w.OOSUnrealized = s.Trades, &init, &eq, &real, s.Unrealized
		w.OOSNetReturn = Score(*r.OOS, Selection{}).Score
		if d := s.MaxPercentDrawdown; d != nil {
			w.OOSMaxDrawdownPct = d.Pct
		}
		var set struct {
			FillPricePolicy string `json:"fill_price_policy"`
		}
		if json.Unmarshal(s.Settings, &set) == nil {
			w.OOSFillPricePolicy = set.FillPricePolicy
		}
	}
	return w
}

// aggregate applies the rules documented on Aggregate, in exact arithmetic.
func aggregate(ws []WindowResult) (Aggregate, error) {
	a := Aggregate{}
	pnl, sumR, growth := new(big.Rat), new(big.Rat), big.NewRat(1, 1)
	var worst *big.Rat
	allDrawdowns := true
	currency := ""
	seen := map[Params]bool{}
	for _, w := range ws {
		if w.Status == StatusNoEligible {
			a.NoSelection++
			continue
		}
		if w.OOSEquity == nil || w.OOSInitialBalance == nil {
			return a, fmt.Errorf("window %s has no OOS summary", w.ID)
		}
		init, err := decimal(w.OOSInitialBalance.Amount)
		if err != nil || init.Sign() <= 0 {
			return a, fmt.Errorf("window %s: initial balance %q", w.ID, w.OOSInitialBalance.Amount)
		}
		eq, err := decimal(w.OOSEquity.Amount)
		if err != nil {
			return a, fmt.Errorf("window %s: equity %q", w.ID, w.OOSEquity.Amount)
		}
		if currency == "" {
			currency = w.OOSEquity.Currency
		} else if w.OOSEquity.Currency != currency {
			return a, fmt.Errorf("window %s is in %q, not %q", w.ID, w.OOSEquity.Currency, currency)
		}
		diff := new(big.Rat).Sub(eq, init)
		r := new(big.Rat).Quo(diff, init)
		pnl.Add(pnl, diff)
		sumR.Add(sumR, r)
		growth.Mul(growth, new(big.Rat).Add(big.NewRat(1, 1), r))
		if w.OOSMaxDrawdownPct == "" {
			allDrawdowns = false
		} else {
			d, err := decimal(w.OOSMaxDrawdownPct)
			if err != nil {
				return a, fmt.Errorf("window %s: drawdown %q", w.ID, w.OOSMaxDrawdownPct)
			}
			if worst == nil || d.Cmp(worst) > 0 {
				worst = d
			}
		}
		if w.Selected != nil {
			seen[*w.Selected] = true
		}
		a.Windows++
	}
	a.DistinctSelections = len(seen)
	a.CapitalResetTotalPnL = Money{Amount: pnl.FloatString(8), Currency: currency}
	if a.Windows > 0 {
		a.CapitalResetMeanReturn = new(big.Rat).Quo(sumR, big.NewRat(int64(a.Windows), 1)).FloatString(8)
	}
	a.CompoundedReturn = new(big.Rat).Sub(growth, big.NewRat(1, 1)).FloatString(8)
	if worst != nil && allDrawdowns {
		a.WorstWindowDrawdownPct = worst.FloatString(8)
	}
	return a, nil
}

// Summary is the concise human-readable account of a rolling report.
func (r RollingReport) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "WFA rolling %s: %s %s\n", r.ID, r.Status, r.Rationale)
	for _, w := range r.Windows {
		sel := "none"
		if w.Selected != nil {
			sel = w.Selected.String()
		}
		fmt.Fprintf(&b, "%s train [%s, %s) test [%s, %s) %s selected %s oos=%s trades=%d net_return=%s max_dd%%=%s\n",
			w.ID, dateOnly(w.Train.From), dateOnly(w.Train.To), dateOnly(w.Test.From), dateOnly(w.Test.To), w.Status, sel,
			orDash(w.OOSRunID), w.OOSTrades, orDash(w.OOSNetReturn), orDash(w.OOSMaxDrawdownPct))
	}
	if a := r.Aggregate; a != nil {
		fmt.Fprintf(&b, "aggregate over %d windows (%d no selection): capital-reset total P&L %s %s, mean return %s; compounded return %s (hypothetical); worst window max dd%% %s; %d distinct selections\n",
			a.Windows, a.NoSelection, a.CapitalResetTotalPnL.Amount, a.CapitalResetTotalPnL.Currency,
			orDash(a.CapitalResetMeanReturn), a.CompoundedReturn, orDash(a.WorstWindowDrawdownPct), a.DistinctSelections)
	}
	return b.String()
}

// RunRolling is the whole command: execute the rolling experiment with the
// process runner and write every window's report and the consolidated report to
// outDir, whatever the outcome. No report is overwritten: it refuses to start if
// any of them already exists, and writes the consolidated report only after
// every window's report is saved, so the two never disagree. It returns the
// consolidated report's path.
func RunRolling(ctx context.Context, spec RollingSpec, src market.Source, outDir string) (RollingReport, string, error) {
	if err := spec.Validate(); err != nil {
		return RollingReport{}, "", fmt.Errorf("rolling spec: %w", err)
	}
	ids := []string{spec.ID}
	for _, sp := range spec.Specs() {
		ids = append(ids, sp.ID)
	}
	for _, id := range ids {
		path := filepath.Join(outDir, id+".json")
		if _, err := os.Lstat(path); err == nil {
			return RollingReport{}, "", fmt.Errorf("report %s already exists: nothing was run", path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return RollingReport{}, "", fmt.Errorf("report %s: %w", path, err)
		}
	}
	r := Rolling{
		Spec: spec, Source: src,
		Runner: &Process{Strategy: spec.Base.Strategy, Instr: spec.Base.Instrument, Interval: spec.Base.Interval, Timeout: time.Duration(spec.Base.RunTimeout)},
	}
	rep, reports, runErr := r.Execute(ctx)
	if rep.Status == "" && len(reports) == 0 { // Rejected before it started.
		return rep, "", runErr
	}
	if rep.Status == "" {
		rep.Status = RollingIncomplete
	}
	var errs []error
	for _, wr := range reports {
		if wr.Status == "" {
			continue
		}
		if _, err := Write(outDir, wr); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 { // A consolidated report must match the saved window reports.
		return rep, "", errors.Join(append(errs, runErr, errors.New("consolidated report not written: a window report was not saved"))...)
	}
	path, err := writeRolling(outDir, rep)
	return rep, path, errors.Join(runErr, err)
}

func writeRolling(dir string, r RollingReport) (string, error) { return writeNew(dir, r.ID, r) }
