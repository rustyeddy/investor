// Package wfa runs one walk-forward experiment: every configuration of a small
// grid is backtested on the training window, one is chosen from training
// evidence alone, and exactly that one is backtested out of sample. Trader runs
// the backtests; Investor defines the experiment, chooses, and records. See
// docs/wfa.md.
package wfa

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"

	"github.com/rustyeddy/trader/num"
)

// Window is a UTC range: From inclusive, To exclusive.
type Window struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Strategy families: which standalone strategy the experiment runs, and so
// which parameters its grid has.
const (
	FamilyEMAX = "emax" // EMA crossover: short, long, stop.
	FamilyMRV  = "mrv"  // Mean reversion: lookback, entry, stop.
)

// Params is one configuration of the experiment's family: EMAX sets Short and
// Long, MRV sets Lookback and Entry, and both set Stop. Entry and Stop are
// decimal fractions, kept as the strings passed on the command line. The
// fields of the other family are zero and omitted from JSON, so EMAX
// configurations read and write as they always have.
type Params struct {
	Short    int    `json:"short,omitempty"`
	Long     int    `json:"long,omitempty"`
	Lookback int    `json:"lookback,omitempty"`
	Entry    string `json:"entry,omitempty"`
	Stop     string `json:"stop"`
}

// String names the configuration by its parameters.
func (p Params) String() string {
	if p.Lookback != 0 || p.Entry != "" {
		return fmt.Sprintf("lookback=%d entry=%s stop=%s", p.Lookback, p.Entry, p.Stop)
	}
	return fmt.Sprintf("short=%d long=%d stop=%s", p.Short, p.Long, p.Stop)
}

// Grid lists the values to combine; the keys allowed depend on the family
// (see Spec.Validate). Configurations are the cross product, in the order
// written: EMAX short x long x stop, skipping those whose short window is not
// below the long; MRV lookback x entry x stop.
type Grid struct {
	Short    []int    `json:"short,omitempty"`
	Long     []int    `json:"long,omitempty"`
	Lookback []int    `json:"lookback,omitempty"`
	Entry    []string `json:"entry,omitempty"`
	Stop     []string `json:"stop"`

	// written holds the keys a decoded spec wrote, even as [] or null, so a key
	// of the other family is refused whatever its value.
	written uint8
}

const (
	wroteShort uint8 = 1 << iota
	wroteLong
	wroteLookback
	wroteEntry
)

// UnmarshalJSON decodes the grid, refusing unknown keys, and remembers which
// keys were written.
func (g *Grid) UnmarshalJSON(b []byte) error {
	type plain Grid // without this method
	var p plain
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		return err
	}
	*g = Grid(p)
	g.written = 0
	for k := range keys { // encoding/json matches keys without regard to case
		switch strings.ToLower(k) {
		case "short":
			g.written |= wroteShort
		case "long":
			g.written |= wroteLong
		case "lookback":
			g.written |= wroteLookback
		case "entry":
			g.written |= wroteEntry
		}
	}
	return nil
}

// emaxKeys and mrvKeys report whether the grid uses, or a spec file wrote, a key
// only that family has.
func (g Grid) emaxKeys() bool {
	return len(g.Short) > 0 || len(g.Long) > 0 || g.written&(wroteShort|wroteLong) != 0
}

func (g Grid) mrvKeys() bool {
	return len(g.Lookback) > 0 || len(g.Entry) > 0 || g.written&(wroteLookback|wroteEntry) != 0
}

// Selection is the training-only rule that picks the configuration. See Score.
type Selection struct {
	Metric    string `json:"metric"`     // Only "net_return".
	MinTrades int    `json:"min_trades"` // Fewer closed trades are ineligible.
}

// Strategy says how to run the standalone strategy process.
type Strategy struct {
	// Family is FamilyEMAX or FamilyMRV; empty means EMAX, so specs written
	// before MRV keep their meaning. See Spec.Family.
	Family     string `json:"family,omitempty"`
	Executable string `json:"executable"`
	Trader     string `json:"trader"` // Trader's strategy address, loopback.
	Tick       string `json:"tick,omitempty"`
	// Stops fixes MRV's stop and trail rules for every run; nil is MRV's
	// default, the grid's percent stop that does not move, with no stop flags
	// passed. EMAX has no such setting. See Stops.
	Stops *Stops `json:"stops,omitempty"`
}

// TraderAPI is where Investor reads Trader's market data for the preflight.
// The token, if Trader needs one, comes from the named environment variable and
// is never written in a file.
type TraderAPI struct {
	BaseURL  string `json:"base_url"`            // e.g. http://127.0.0.1:8080
	TokenEnv string `json:"token_env,omitempty"` // Defaults to TRADER_API_TOKEN.
}

// Spec is the whole experiment, fixed before any out-of-sample result exists.
type Spec struct {
	ID         string    `json:"id"`
	Instrument string    `json:"instrument"`
	Interval   string    `json:"interval"`
	Train      Window    `json:"train"`
	Test       Window    `json:"test"`
	Holdout    time.Time `json:"holdout_start"` // No window may reach this instant.
	TraderAPI  TraderAPI `json:"trader_api"`
	Strategy   Strategy  `json:"strategy"`
	Grid       Grid      `json:"grid"`
	Selection  Selection `json:"selection"`
	RunTimeout Duration  `json:"run_timeout"`
	// ExpectedInitialBalance is the starting capital the experiment is meant to
	// run with, as a decimal. Trader reports what it used; a difference stops the
	// experiment before the out-of-sample run.
	ExpectedInitialBalance string `json:"expected_initial_balance"`
	// ExpectedCurrency is the account currency of the experiment, such as USD.
	ExpectedCurrency string `json:"expected_currency"`
	// TraderRepo and StrategiesRepo are the checkouts the binaries were built
	// from; their git commits go in the report.
	// TraderExecutable is the trader binary being used; the report records the
	// version it prints.
	TraderExecutable string `json:"trader_executable,omitempty"`
	TraderRepo       string `json:"trader_repo,omitempty"`
	StrategiesRepo   string `json:"strategies_repo,omitempty"`
	// HoldoutExposure records each earlier look at data from the holdout that
	// bears on this experiment, such as a smoke run, so the record says what was
	// already seen. Every entry is repeated in the report's limitations.
	HoldoutExposure []string `json:"holdout_exposure,omitempty"`
}

// Duration is a time.Duration written as a string such as "10m".
type Duration time.Duration

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("duration: want a string such as \"10m\"")
	}
	v, err := time.ParseDuration(s)
	*d = Duration(v)
	return err
}

// LoadSpec reads and validates a spec file. Unknown fields are errors.
func LoadSpec(path string) (Spec, error) {
	f, err := os.Open(path)
	if err != nil {
		return Spec{}, err
	}
	defer f.Close()
	var s Spec
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Spec{}, fmt.Errorf("spec %s: %w", path, err)
	}
	if err := s.Validate(); err != nil {
		return Spec{}, fmt.Errorf("spec %s: %w", path, err)
	}
	return s, nil
}

// Validate checks everything that can be known before running. It makes the
// guarantees the experiment depends on: the windows are ordered, do not
// overlap, and stay clear of the final holdout.
func (s Spec) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if strings.TrimSpace(s.ID) == "" {
		bad("id is required")
	}
	if strings.TrimSpace(s.Instrument) == "" {
		bad("instrument is required")
	}
	if s.Interval != "h1" && s.Interval != "d1" {
		bad("interval %q (want h1 or d1)", s.Interval)
	}
	for name, w := range map[string]Window{"train": s.Train, "test": s.Test} {
		if w.From.IsZero() || w.To.IsZero() || !w.From.Before(w.To) {
			bad("%s: from must be before to", name)
		}
	}
	if s.Test.From.Before(s.Train.To) {
		bad("test starts %s, before training ends %s", s.Test.From.Format(time.DateOnly), s.Train.To.Format(time.DateOnly))
	}
	if s.Holdout.IsZero() {
		bad("holdout_start is required")
	} else if s.Test.To.After(s.Holdout) || s.Train.To.After(s.Holdout) {
		bad("a window reaches the holdout starting %s", s.Holdout.Format(time.DateOnly))
	}
	if strings.TrimSpace(s.Strategy.Executable) == "" || strings.TrimSpace(s.Strategy.Trader) == "" {
		bad("strategy.executable and strategy.trader are required")
	}
	switch s.Family() {
	case FamilyEMAX:
		if s.Grid.mrvKeys() {
			bad("grid: lookback and entry are MRV parameters, not EMAX's (short, long, stop)")
		}
		if s.Strategy.Stops != nil {
			bad("strategy.stops is an MRV setting; EMAX has none")
		}
	case FamilyMRV:
		if s.Grid.emaxKeys() {
			bad("grid: short and long are EMAX parameters, not MRV's (lookback, entry, stop)")
		}
		for _, n := range s.Grid.Lookback {
			if n < 2 {
				bad("grid lookback %d must be at least 2", n)
			}
		}
		for _, e := range s.Grid.Entry {
			if !fraction(e) {
				bad("grid entry %q must be a decimal fraction of the average, above 0 and below 1, with at most 8 decimal places", e)
			}
		}
		if st := s.Strategy.Stops; st != nil {
			errs = append(errs, st.validate(s.Strategy.Tick)...)
			// An ATR stop does not use the percent stop: more than one value would
			// run each candidate again, and selection could name an unused stop.
			if st.Rule == StopRuleATR && len(s.Grid.Stop) != 1 {
				bad("grid: with stop_rule %q the percent stop is unused, so grid stop must have exactly one value (it has %d)", StopRuleATR, len(s.Grid.Stop))
			}
		}
	default:
		bad("strategy.family %q (want %q or %q)", s.Strategy.Family, FamilyEMAX, FamilyMRV)
	}
	if len(s.Configs()) == 0 {
		bad("the grid has no valid configuration")
	}
	if s.Selection.Metric != MetricNetReturn {
		bad("selection.metric %q (want %q)", s.Selection.Metric, MetricNetReturn)
	}
	if s.Selection.MinTrades < 1 {
		bad("selection.min_trades must be at least 1")
	}
	if r, err := decimal(s.ExpectedInitialBalance); err != nil || r.Sign() <= 0 {
		bad("expected_initial_balance %q must be a positive decimal", s.ExpectedInitialBalance)
	}
	if s.ExpectedCurrency == "" {
		bad("expected_currency is required (e.g. USD)")
	}
	if s.Strategy.Tick != "" {
		if r, ok := new(big.Rat).SetString(s.Strategy.Tick); !ok || r.Sign() <= 0 {
			bad("strategy.tick %q must be a positive decimal", s.Strategy.Tick)
		}
	}
	for _, st := range s.Grid.Stop {
		// Both families take a stop that is a fraction of the price: 0 < stop < 1.
		// This is the price distance of the stop, not Trader's per-trade risk.
		if !fraction(st) {
			bad("grid stop %q must be a decimal fraction of the price, above 0 and below 1, with at most 8 decimal places", st)
		}
	}
	if s.RunTimeout <= 0 {
		bad("run_timeout is required")
	}
	for _, x := range s.HoldoutExposure {
		if strings.TrimSpace(x) == "" {
			bad("holdout_exposure entries must not be empty")
		}
	}
	return errors.Join(errs...)
}

// fraction reports whether v is a rate strictly between 0 and 1, in the exact
// decimal grammar the strategies parse it with (Trader's num.ParseRate: digits,
// at most eight fraction digits, no fractions such as 1/250, no exponents).
func fraction(v string) bool {
	r, err := num.ParseRate(v)
	return err == nil && r.Sign() > 0 && r.Cmp(num.MustParseRate("1")) < 0
}

// Family is the spec's strategy family, FamilyEMAX when none is given.
func (s Spec) Family() string {
	if s.Strategy.Family == "" {
		return FamilyEMAX
	}
	return s.Strategy.Family
}

// Configs expands the grid of the spec's family.
func (s Spec) Configs() []Params {
	var out []Params
	if s.Family() == FamilyMRV {
		for _, lb := range s.Grid.Lookback {
			for _, e := range s.Grid.Entry {
				for _, st := range s.Grid.Stop {
					out = append(out, Params{Lookback: lb, Entry: e, Stop: st})
				}
			}
		}
		return out
	}
	if s.Family() != FamilyEMAX {
		return nil
	}
	for _, sh := range s.Grid.Short {
		for _, lg := range s.Grid.Long {
			if sh < 1 || sh >= lg {
				continue
			}
			for _, st := range s.Grid.Stop {
				out = append(out, Params{Short: sh, Long: lg, Stop: st})
			}
		}
	}
	return out
}
