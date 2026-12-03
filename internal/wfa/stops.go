package wfa

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strconv"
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

	// written holds the keys a decoded spec wrote, whatever their values (zero,
	// empty and null included), so an unused key is refused even when it decodes
	// to nothing.
	written []string
}

// stopsKeys are the keys of Stops in a spec, and the rules that use each:
// stop_rule and trail are always used.
var stopsKeys = []string{"stop_rule", "atr_period", "atr_mult", "trail", "trail_dist", "chandelier_lookback", "chandelier_mult"}

// UnmarshalJSON decodes the settings, refusing unknown keys, and remembers which
// keys were written.
func (s *Stops) UnmarshalJSON(b []byte) error {
	type plain Stops // without this method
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
	*s = Stops(p)
	s.written = nil
	for k := range keys { // encoding/json matches keys without regard to case
		if k := strings.ToLower(k); slices.Contains(stopsKeys, k) {
			s.written = append(s.written, k)
		}
	}
	slices.Sort(s.written)
	return nil
}

// set reports whether the key was written, or holds a value.
func (s Stops) set(key string, nonzero bool) bool {
	return nonzero || slices.Contains(s.written, key)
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
	if s.Rule != StopRuleATR && s.set("atr_mult", s.ATRMult != "") {
		bad("atr_mult is used only with stop_rule %q", StopRuleATR)
	}
	switch s.Trail {
	case TrailNone:
	case TrailFixed:
		// The distance must be whole ticks, so the tick must be the spec's, not
		// one the strategy defaults to.
		d, err := num.ParsePrice(s.TrailDist)
		t, terr := num.ParsePrice(tick)
		switch {
		case err != nil || d.IsZero():
			bad("trail_dist %q must be a price distance above 0", s.TrailDist)
		case terr != nil || t.IsZero():
			bad("trail %q needs strategy.tick, a price above 0, to check trail_dist against", TrailFixed)
		default:
			if ok, err := d.DivisibleBy(t); err != nil || !ok {
				bad("trail_dist %s must be a whole number of ticks of %s", s.TrailDist, tick)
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
	if s.Trail != TrailFixed && s.set("trail_dist", s.TrailDist != "") {
		bad("trail_dist is used only with trail %q", TrailFixed)
	}
	if s.Trail != TrailChandelier && (s.set("chandelier_lookback", s.ChandelierLookback != 0) || s.set("chandelier_mult", s.ChandelierMult != "")) {
		bad("chandelier_lookback and chandelier_mult are used only with trail %q", TrailChandelier)
	}
	switch {
	case s.usesATR() && s.ATRPeriod < 1:
		bad("atr_period must be at least 1 with stop_rule %q or trail %q", StopRuleATR, TrailChandelier)
	case !s.usesATR() && s.set("atr_period", s.ATRPeriod != 0):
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

// wantReported is the fields MRV's v1 "stops:" line has for these settings and
// a run whose percent stop is stop: the rules, and the settings each uses.
func (s Stops) wantReported(stop string) map[string]string {
	w := map[string]string{"stop": s.Rule, "trail": s.Trail}
	if s.Rule == StopRulePct {
		w["stop-pct"] = stop
	}
	if s.usesATR() {
		w["atr-period"] = fmt.Sprint(s.ATRPeriod)
	}
	if s.Rule == StopRuleATR {
		w["atr-mult"] = s.ATRMult
	}
	switch s.Trail {
	case TrailFixed:
		w["trail-dist"] = s.TrailDist
	case TrailChandelier:
		w["chandelier-lookback"] = fmt.Sprint(s.ChandelierLookback)
		w["chandelier-mult"] = s.ChandelierMult
	}
	return w
}

// checkReported reports whether line, a run's "stops:" line without the prefix,
// says the run used exactly these settings with the percent stop stop: version
// v1, the same fields, and equal values, numbers compared by value (so 2 and
// 2.0 agree).
func (s Stops) checkReported(line, stop string) error {
	f := strings.Fields(line)
	if len(f) == 0 || f[0] != "v1" {
		return fmt.Errorf("the strategy reported stop rules %q, not version v1", line)
	}
	got := map[string]string{}
	for _, kv := range f[1:] {
		k, v, ok := strings.Cut(kv, "=")
		if _, dup := got[k]; !ok || dup {
			return fmt.Errorf("the strategy reported stop rules %q, which do not parse", line)
		}
		got[k] = v
	}
	want := s.wantReported(stop)
	same := len(got) == len(want)
	for k, w := range want {
		same = same && equalValue(got[k], w)
	}
	if !same {
		return fmt.Errorf("the strategy reported stop rules %q, not the requested %s with stop %s", line, s, stop)
	}
	return nil
}

// equalValue compares two reported values: as numbers when both are decimals,
// otherwise as text.
func equalValue(a, b string) bool {
	x, okx := new(big.Rat).SetString(a)
	y, oky := new(big.Rat).SetString(b)
	if okx && oky && decimalText(a) && decimalText(b) {
		return x.Cmp(y) == 0
	}
	return a == b
}

// decimalText reports whether v is plain decimal digits with at most one point.
func decimalText(v string) bool {
	if v == "" || strings.Trim(v, "0123456789.") != "" || strings.Count(v, ".") > 1 {
		return false
	}
	_, err := strconv.ParseFloat(v, 64)
	return err == nil
}
