package wfa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/rustyeddy/investor/internal/market"
)

// Report statuses.
const (
	StatusComplete    = "complete"              // Train grid, choice and one OOS run all finished.
	StatusNoEligible  = "no_eligible_selection" // Nothing qualified, so no OOS run was made.
	StatusMismatch    = "settings_mismatch"     // Trader ran with a different starting balance than the spec expects.
	StatusPreflight   = "preflight_failed"      // The data was not good enough; nothing was run.
	StatusTestFailed  = "oos_failed"            // A configuration was chosen but its OOS run failed.
	StatusTrainFailed = "training_failed"       // A training run failed; nothing was chosen (StrictTraining only).
	StatusInterrupted = "interrupted"
)

// Unknown marks a provenance field the experiment could not obtain.
const Unknown = "unknown"

// DataCheck is what the preflight learned about one window's bars.
type DataCheck struct {
	Phase       Phase     `json:"phase"`
	Window      Window    `json:"window"`
	Source      string    `json:"source,omitempty"`
	Bars        int       `json:"bars"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	Complete    bool      `json:"complete"`
	Gaps        int       `json:"gaps"`
	RetrievedAt time.Time `json:"retrieved_at,omitzero"`
	Error       string    `json:"error,omitempty"`
}

// Report is the durable record of one experiment.
type Report struct {
	ID string `json:"id"`
	// Rolling is the ID of the rolling experiment this window belongs to, empty
	// for a single experiment. Its windows share one Portfolio branch.
	Rolling     string            `json:"rolling,omitempty"`
	Status      string            `json:"status"`
	CreatedAt   time.Time         `json:"created_at"`
	Spec        Spec              `json:"spec"`
	Data        []DataCheck       `json:"data"`
	Training    []Run             `json:"training"`
	Scores      []Scored          `json:"scores"`
	Selected    *Params           `json:"selected,omitempty"`
	Rationale   string            `json:"rationale"`
	OOS         *Run              `json:"oos,omitempty"`
	Provenance  map[string]string `json:"provenance"`
	Limitations []string          `json:"limitations"`
}

// Experiment is everything Execute needs. Source may be nil, which skips the
// data preflight and says so in the report.
type Experiment struct {
	Spec   Spec
	Runner Runner
	Source market.Source
	Now    func() time.Time // Defaults to time.Now.
	// Identify names the build in a checkout, such as its git commit. It defaults
	// to GitIdentity.
	Identify func(dir string) string
	// TraderVersion reports the version of a trader executable. It defaults to
	// the package's TraderVersion.
	TraderVersion func(ctx context.Context, exe string) string
	// StrictTraining stops the experiment at the first training run that fails,
	// before any choice: a failed candidate must not drop out of the grid and
	// change the winner. Without it, a failed run is scored ineligible.
	StrictTraining bool
}

// Execute runs the experiment: preflight, the training grid, the choice, and
// one out-of-sample run of the chosen configuration. It always returns the
// report. The error is non-nil when the experiment did not reach a result it
// can stand behind (preflight or OOS failure, interruption); having no eligible
// configuration is a result, not an error.
func (e Experiment) Execute(ctx context.Context) (Report, error) {
	now := e.Now
	if now == nil {
		now = time.Now
	}
	sp := e.Spec
	rep := Report{
		ID: sp.ID, CreatedAt: now().UTC(), Spec: sp,
		Provenance: map[string]string{
			"trader_version": e.traderVersion(ctx, sp.TraderExecutable),
			"trader_build":   e.identify(sp.TraderRepo), "strategy_build": e.identify(sp.StrategiesRepo),
			"trader_initial_balance": Unknown,
			"trader_risk_per_trade":  Unknown + ": absent from run summaries",
		},
		Limitations: []string{
			"The chosen configuration is the training-score maximum over a small fixed grid; the OOS result is one sample.",
			"Net return is a plumbing metric, not evidence of an edge.",
			"A build identity is the checkout's commit, assumed to be what the binaries were built from.",
			"The Trader version is what the named executable prints, assumed to be the server that ran the backtests.",
		},
	}
	if st := sp.Strategy.Stops; st != nil {
		rep.Limitations = append(rep.Limitations, "Stops: "+st.String()+" for every run; each run records the rules MRV reported it ran with.")
		if st.Rule == StopRuleATR {
			rep.Limitations = append(rep.Limitations, "With stop_rule atr the grid's percent stop is passed but unused; it is not a selected parameter.")
		}
	}
	for _, x := range sp.HoldoutExposure {
		rep.Limitations = append(rep.Limitations, "Holdout already viewed: "+x)
	}
	if err := sp.Validate(); err != nil {
		return rep, fmt.Errorf("spec: %w", err)
	}

	if e.Source == nil {
		rep.Limitations = append(rep.Limitations, "Data preflight was not performed (no market source).")
	} else {
		ok := true
		for _, w := range []struct {
			p Phase
			w Window
		}{{PhaseTrain, sp.Train}, {PhaseTest, sp.Test}} {
			c := e.preflight(ctx, w.p, w.w)
			rep.Data = append(rep.Data, c)
			ok = ok && c.Error == ""
		}
		rep.Limitations = append(rep.Limitations, "Preflight checks bars inside each window; it does not check the strategy's warm-up bars before it.")
		if !ok {
			rep.Status, rep.Rationale = StatusPreflight, "Trader's data does not cover the requested windows; no backtest was run."
			return rep, errors.New("data preflight failed")
		}
	}

	configs := sp.Configs()
	for _, p := range configs {
		if err := ctx.Err(); err != nil {
			rep.Status, rep.Rationale = StatusInterrupted, "interrupted during the training grid"
			return rep, err
		}
		run := e.Runner.Run(ctx, RunSpec{Phase: PhaseTrain, Params: p, Window: sp.Train})
		rep.Training = append(rep.Training, run)
		rep.Scores = append(rep.Scores, Score(run, sp.Selection))
		if e.StrictTraining && !run.OK() {
			rep.Status = StatusTrainFailed
			rep.Rationale = fmt.Sprintf("training run %s failed (%s); no configuration was chosen and the OOS window was not used.",
				p, runReason(run))
			return rep, fmt.Errorf("training run failed: %s", runReason(run))
		}
	}

	if bad := rep.checkBalance(rep.Training, sp.ExpectedInitialBalance, sp.ExpectedCurrency); bad != "" {
		rep.Status, rep.Rationale = StatusMismatch, bad
		return rep, errors.New(bad)
	}

	best := Choose(rep.Scores, sp.Family())
	if best < 0 {
		rep.Status = StatusNoEligible
		rep.Rationale = fmt.Sprintf("none of %d configurations was eligible (minimum %d trades, completed run required); the OOS window was not used.", len(configs), sp.Selection.MinTrades)
		return rep, nil
	}
	chosen := rep.Scores[best]
	rep.Selected = &chosen.Params
	rep.Rationale = fmt.Sprintf("highest training %s %s among %d eligible of %d (ties: %s); chosen from training only.",
		sp.Selection.Metric, chosen.Score, countEligible(rep.Scores), len(configs), TieBreak(sp.Family()))

	if err := ctx.Err(); err != nil {
		rep.Status = StatusInterrupted
		return rep, err
	}
	oos := e.Runner.Run(ctx, RunSpec{Phase: PhaseTest, Params: chosen.Params, Window: sp.Test})
	rep.OOS = &oos
	if bad := rep.checkBalance([]Run{oos}, sp.ExpectedInitialBalance, sp.ExpectedCurrency); bad != "" {
		rep.Status, rep.Rationale = StatusMismatch, bad
		return rep, errors.New(bad)
	}
	if !oos.OK() {
		rep.Status = StatusTestFailed
		return rep, fmt.Errorf("out-of-sample run failed: %s", runReason(oos))
	}
	rep.Status = StatusComplete
	return rep, nil
}

func (e Experiment) preflight(ctx context.Context, p Phase, w Window) DataCheck {
	c := DataCheck{Phase: p, Window: w}
	got, err := e.Source.Bars(ctx, market.Request{
		Instrument: e.Spec.Instrument, Interval: e.Spec.Interval, From: w.From, To: w.To, AsOf: w.To, Strict: true,
	})
	if err != nil {
		c.Error = err.Error()
		return c
	}
	c.Source, c.Bars, c.Fingerprint = got.Source, len(got.Bars), got.Fingerprint
	c.Complete, c.Gaps, c.RetrievedAt = got.Coverage.Complete, len(got.Coverage.Gaps), got.RetrievedAt
	if !c.Complete {
		c.Error = "coverage is incomplete"
	}
	return c
}

func countEligible(s []Scored) (n int) {
	for _, c := range s {
		if c.Eligible {
			n++
		}
	}
	return n
}

func runReason(r Run) string {
	switch {
	case r.Err != "":
		return r.Err
	case r.Outcome != nil && r.Outcome.Error != "":
		return r.Outcome.Error
	case r.Outcome != nil:
		return "status " + r.Outcome.Status
	}
	return "no result"
}

func (e Experiment) traderVersion(ctx context.Context, exe string) string {
	if exe == "" {
		return Unknown + ": no trader executable given"
	}
	if e.TraderVersion != nil {
		return e.TraderVersion(ctx, exe)
	}
	return TraderVersion(ctx, exe)
}

// TraderVersion is the version `exe version` prints ("trader v0.5.1"), without
// the program name, or "unknown: reason".
func TraderVersion(ctx context.Context, exe string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "version").Output()
	if err != nil {
		return Unknown + ": " + err.Error()
	}
	v, ok := strings.CutPrefix(strings.TrimSpace(string(out)), "trader ")
	if !ok || v == "" || strings.ContainsAny(v, "\n") {
		return Unknown + fmt.Sprintf(": unrecognized output %q", strings.TrimSpace(string(out)))
	}
	return v
}

func (e Experiment) identify(dir string) string {
	if dir == "" {
		return Unknown + ": no repository given"
	}
	if e.Identify != nil {
		return e.Identify(dir)
	}
	return GitIdentity(dir)
}

// checkBalance records the starting balance Trader reported and returns a
// message if any run used a different balance or currency. Trader's settings are not assumed.
func (r *Report) checkBalance(runs []Run, want, currency string) string {
	wantRat, _ := decimal(want)
	for _, run := range runs {
		if run.Outcome == nil || run.Outcome.Summary == nil {
			continue
		}
		m := run.Outcome.Summary.InitialBalance
		r.Provenance["trader_initial_balance"] = strings.TrimSpace(m.Amount + " " + m.Currency)
		sum := run.Outcome.Summary
		var settings struct {
			RiskPerTrade string `json:"risk_per_trade"`
		}
		if json.Unmarshal(sum.Settings, &settings) == nil && settings.RiskPerTrade != "" {
			key := "trader_risk_per_trade"
			switch r.Provenance[key] {
			case Unknown + ": absent from run summaries", settings.RiskPerTrade:
				r.Provenance[key] = settings.RiskPerTrade
			default:
				r.Provenance[key] = "varies by run; see run settings"
			}
		}
		if m.Currency != currency || sum.Equity.Currency != currency {
			return fmt.Sprintf("Trader ran %s/%s in %q (equity %q), expected %s; results are not comparable with the intended experiment",
				run.Phase, run.Outcome.RunID, m.Currency, sum.Equity.Currency, currency)
		}
		got, err := decimal(m.Amount)
		if err != nil || got.Cmp(wantRat) != 0 {
			return fmt.Sprintf("Trader ran %s/%s with initial balance %q, expected %s; results are not comparable with the intended experiment",
				run.Phase, run.Outcome.RunID, m.Amount, want)
		}
	}
	return ""
}

// GitIdentity is the checkout's HEAD commit, with "+dirty" when the worktree has
// uncommitted changes, or "unknown: reason".
func GitIdentity(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return Unknown + ": " + err.Error()
	}
	id := strings.TrimSpace(string(out))
	st, err := exec.Command("git", "-C", dir, "status", "--porcelain").Output()
	switch {
	case err != nil:
		return id + " (dirty state " + Unknown + ")"
	case len(strings.TrimSpace(string(st))) > 0:
		return id + "+dirty"
	}
	return id
}
