package wfa

import (
	"fmt"
	"strings"

	"github.com/rustyeddy/trader/num"
)

// MRV stop and trail rules, as strategies/cmd/mrv names them.
const (
	StopRulePct = "pct" // the stop is the grid's stop fraction of the entry
	StopRuleATR = "atr" // the stop is ATRMult ATRs of ATRPeriod bars from the entry

	TrailNone       = "none"       // the stop does not move
	TrailFixed      = "fixed"      // Trader trails the stop by TrailDist
	TrailChandelier = "chandelier" // MRV amends the stop to the Chandelier level
)

// Stops fixes how an MRV experiment places and manages its protective stops,
// for every run of the experiment: it is a setting of the experiment, not a grid
// axis, so a stop variant is compared with a baseline as its own experiment with
// the same grid. Every setting a rule uses must be written, and none it does not
// use may be: the spec states exactly what ran. Trader still sizes the position
// and places, moves and executes every stop.
type Stops struct {
	Rule               string `json:"stop_rule"`
	ATRPeriod          int    `json:"atr_period,omitempty"`
	ATRMult            string `json:"atr_mult,omitempty"`
	Trail              string `json:"trail"`
	TrailDist          string `json:"trail_dist,omitempty"`
	ChandelierLookback int    `json:"chandelier_lookback,omitempty"`
	ChandelierMult     string `json:"chandelier_mult,omitempty"`
}

// usesATR reports whether a rule needs the ATR.
func (s Stops) usesATR() bool { return s.Rule == StopRuleATR || s.Trail == TrailChandelier }

// validate reports what is wrong with the settings; tick is the strategy's
// price tick, empty when the spec leaves it to the strategy.
func (s Stops) validate(tick string) []error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf("strategy.stops: "+format, a...)) }
	positive := func(v string) bool {
		r, err := num.ParseRate(v)
		return err == nil && r.Sign() > 0
	}
	switch s.Rule {
	case StopRulePct:
	case StopRuleATR:
		if !positive(s.ATRMult) {
			bad("atr_mult %q must be a decimal above 0 with at most 8 decimal places", s.ATRMult)
		}
	default:
		bad("stop_rule %q (want %q or %q)", s.Rule, StopRulePct, StopRuleATR)
	}
	if s.Rule != StopRuleATR && s.ATRMult != "" {
		bad("atr_mult is used only with stop_rule %q", StopRuleATR)
	}
	switch s.Trail {
	case TrailNone:
	case TrailFixed:
		d, err := num.ParsePrice(s.TrailDist)
		switch {
		case err != nil || d.IsZero():
			bad("trail_dist %q must be a price distance above 0", s.TrailDist)
		case tick != "":
			if t, err := num.ParsePrice(tick); err == nil && !t.IsZero() {
				if ok, err := d.DivisibleBy(t); err != nil || !ok {
					bad("trail_dist %s must be a whole number of ticks of %s", s.TrailDist, tick)
				}
			}
		}
	case TrailChandelier:
		if s.ChandelierLookback < 1 {
			bad("chandelier_lookback must be at least 1")
		}
		if !positive(s.ChandelierMult) {
			bad("chandelier_mult %q must be a decimal above 0 with at most 8 decimal places", s.ChandelierMult)
		}
	default:
		bad("trail %q (want %q, %q or %q)", s.Trail, TrailNone, TrailFixed, TrailChandelier)
	}
	if s.Trail != TrailFixed && s.TrailDist != "" {
		bad("trail_dist is used only with trail %q", TrailFixed)
	}
	if s.Trail != TrailChandelier && (s.ChandelierLookback != 0 || s.ChandelierMult != "") {
		bad("chandelier_lookback and chandelier_mult are used only with trail %q", TrailChandelier)
	}
	switch {
	case s.usesATR() && s.ATRPeriod < 1:
		bad("atr_period must be at least 1 with stop_rule %q or trail %q", StopRuleATR, TrailChandelier)
	case !s.usesATR() && s.ATRPeriod != 0:
		bad("atr_period is used only with stop_rule %q or trail %q", StopRuleATR, TrailChandelier)
	}
	return errs
}

// args are MRV's flags for the settings, in a fixed order.
func (s Stops) args() []string {
	a := []string{"-stop-rule", s.Rule}
	if s.usesATR() {
		a = append(a, "-atr-period", fmt.Sprint(s.ATRPeriod))
	}
	if s.Rule == StopRuleATR {
		a = append(a, "-atr-mult", s.ATRMult)
	}
	a = append(a, "-trail", s.Trail)
	switch s.Trail {
	case TrailFixed:
		a = append(a, "-trail-dist", s.TrailDist)
	case TrailChandelier:
		a = append(a, "-chandelier-lookback", fmt.Sprint(s.ChandelierLookback), "-chandelier-mult", s.ChandelierMult)
	}
	return a
}

// String names the settings as the flags they are passed as, without dashes.
func (s Stops) String() string {
	a := s.args()
	parts := make([]string, 0, len(a)/2)
	for i := 0; i+1 < len(a); i += 2 {
		parts = append(parts, strings.TrimPrefix(a[i], "-")+"="+a[i+1])
	}
	return strings.Join(parts, " ")
}

// stopsLine is the prefix of the line MRV prints to stderr naming the stop
// rules it ran with and their version.
const stopsLine = "stops: "

// reportedStops is the stop rules a run's stderr reports, without the prefix,
// or empty when it reports none.
func reportedStops(stderr string) string {
	for _, l := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(l, stopsLine) {
			return strings.TrimSpace(strings.TrimPrefix(l, stopsLine))
		}
	}
	return ""
}
