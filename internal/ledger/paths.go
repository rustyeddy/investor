package ledger

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/rustyeddy/trader/marketdata"
	"github.com/rustyeddy/trader/num"

	"github.com/rustyeddy/investor/internal/market"
	"github.com/rustyeddy/investor/internal/portfolio"
	"github.com/rustyeddy/investor/internal/wfa"
)

// PathsVersion is the trade-path output format. Change it when a field changes
// meaning or is removed.
const PathsVersion = 1

// The conventions every figure follows; they are written into the output.
const (
	// PathBasis is how excursions are priced.
	PathBasis = "Excursions are price distances per unit from the actual entry fill, measured on the side the " +
		"position would exit on (bid for a long, ask for a short), so the entry spread counts against the trade. " +
		"Money is the distance × the entry units, in the instrument's quote currency."
	// BarBasis is how fills are placed on bars.
	BarBasis = "A bar is stamped with its opening time and covers [time, available_at). A fill stamped with a " +
		"bar's time at that bar's open on its side is at the open; any other fill is inside the bar, and OHLC " +
		"cannot tell what that bar did before and after it. Fully held bars and fill prices give the excursions; " +
		"bars held only in part widen them into bounds."
)

// Where a fill fell in its bar.
const (
	AtOpen = "open"
	Inside = "inside"
)

// Outcomes of a closed trade, by the sign of its realized P&L; OpenAtEnd for a
// position still open at the end of the run.
const OpenAtEnd = "open"

// Paths are the measured paths of an experiment's runs.
type Paths struct {
	Version       int                `json:"paths_version"`
	LedgerVersion int                `json:"ledger_version"`
	Experiment    string             `json:"experiment"`
	Package       string             `json:"package"`
	Instrument    string             `json:"instrument"`
	Interval      string             `json:"interval"`
	Evidence      portfolio.Evidence `json:"evidence"`
	PathBasis     string             `json:"path_basis"`
	BarBasis      string             `json:"bar_basis"`
	Problems      []string           `json:"problems,omitempty"`
	Runs          []RunPaths         `json:"runs"`
}

// RunPaths is one run's trades measured against its verified bars.
type RunPaths struct {
	RunID  string     `json:"run_id"`
	Phase  wfa.Phase  `json:"phase"`
	Params wfa.Params `json:"params"`
	Window wfa.Window `json:"window"`
	// Measured is whether the run's ledger reconciles and its bars were verified
	// as the ones it ran on; when not, Issues say why and there are no trades.
	Measured bool          `json:"measured"`
	Issues   []string      `json:"issues,omitempty"`
	Notes    []string      `json:"notes,omitempty"`
	Data     *DataIdentity `json:"data,omitempty"`
	Quote    string        `json:"quote_currency,omitempty"`
	Trades   []TradePath   `json:"trades"`
	Open     []TradePath   `json:"open"`
	// Groups summarise the measured closed trades by outcome and by exit cause.
	Groups []PathGroup `json:"groups"`
}

// DataIdentity is the bars a run was measured on and the check they match.
type DataIdentity struct {
	Source      string       `json:"source"`
	Window      wfa.Window   `json:"window"`
	AsOf        time.Time    `json:"as_of"`
	Bars        int          `json:"bars"`
	Fingerprint string       `json:"fingerprint"`
	Recorded    string       `json:"recorded_fingerprint"` // the run's data check, from experiment.json
	Complete    bool         `json:"complete"`
	Gaps        []market.Gap `json:"gaps"`
}

// TradePath is one trade, or a position still open, between its entry and exit.
type TradePath struct {
	Entry      string    `json:"entry_order"`
	Side       string    `json:"side"`
	Units      string    `json:"units"`
	ExitCause  string    `json:"exit_cause,omitempty"`
	Outcome    string    `json:"outcome"`
	EntryTime  time.Time `json:"entry_time"`
	EntryPrice string    `json:"entry_price"`
	EntryAt    string    `json:"entry_at,omitempty"` // open or inside its bar
	// ExitTime and ExitPrice are of the last exit; ExitPrice is the
	// units-weighted mean of the exits. For an open position, ExitTime is the end
	// of the bars and there is no price.
	ExitTime    time.Time `json:"exit_time"`
	ExitPrice   string    `json:"exit_price,omitempty"`
	ExitAt      string    `json:"exit_at,omitempty"`
	HoldSeconds int64     `json:"hold_seconds"`
	BarsHeld    int       `json:"bars_held"` // bars held from open to close
	// Measured is false when a fill has no bar; Flags say why.
	Measured bool `json:"measured"`
	// MFE and MAE are the best and worst excursions over the fully held bars and
	// the fills; never negative. The bounds also take in bars held only in part,
	// and are present only when there are such bars.
	MFE      *Excursion `json:"mfe,omitempty"`
	MAE      *Excursion `json:"mae,omitempty"`
	MFEBound *Excursion `json:"mfe_bound,omitempty"`
	MAEBound *Excursion `json:"mae_bound,omitempty"`
	// TimeToMFE and TimeToMAE are the seconds from the entry fill to the first
	// time the exact MFE and MAE were reached, at bar resolution: a bar's high or
	// low is dated to the bar's opening time, an exit fill to its own time, and a
	// zero excursion to the entry. Absent when a bar held only in part may have
	// reached the extreme first, so the time is not resolved.
	TimeToMFE *int64 `json:"time_to_mfe_seconds,omitempty"`
	TimeToMAE *int64 `json:"time_to_mae_seconds,omitempty"`
	// Captured is the exit's distance from the entry in the trade's favour
	// (negative for a loss), and Giveback is MFE − Captured: how much of the best
	// excursion the exit did not keep. Closed trades only.
	Captured *Excursion `json:"captured,omitempty"`
	Giveback *Excursion `json:"giveback,omitempty"`
	Flags    []string   `json:"flags,omitempty"`
}

// Excursion is a price distance per unit and what it is worth on the entry units.
type Excursion struct {
	Price string    `json:"price"`
	Money wfa.Money `json:"money"`
}

// PathGroup summarises the measured closed trades of one outcome or exit cause.
type PathGroup struct {
	By             string `json:"by"` // outcome or exit_cause
	Key            string `json:"key"`
	Trades         int    `json:"trades"`
	MeanMFE        string `json:"mean_mfe"`
	MedianMFE      string `json:"median_mfe"`
	MeanMAE        string `json:"mean_mae"`
	MedianMAE      string `json:"median_mae"`
	MeanGiveback   string `json:"mean_giveback"`
	MedianGiveback string `json:"median_giveback"`
	MeanHoldHours  string `json:"mean_hold_hours"`
	ExitInside     int    `json:"exit_inside_bar"` // trades whose excursions are bounded, not exact
	// Percentiles of hold time and of time to MFE and MAE, in seconds.
	Hold      Percentiles `json:"hold_seconds"`
	TimeToMFE Percentiles `json:"time_to_mfe_seconds"`
	TimeToMAE Percentiles `json:"time_to_mae_seconds"`
}

// Percentiles are nearest-rank percentiles of a group's values, over N trades.
type Percentiles struct {
	N   int   `json:"n"`
	P25 int64 `json:"p25"`
	P50 int64 `json:"p50"`
	P75 int64 `json:"p75"`
	P90 int64 `json:"p90"`
}

// percentiles of xs by nearest rank; zero values when xs is empty.
func percentiles(xs []int64) Percentiles {
	p := Percentiles{N: len(xs)}
	if len(xs) == 0 {
		return p
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	at := func(q int) int64 { return s[rank(q, len(s))] }
	p.P25, p.P50, p.P75, p.P90 = at(25), at(50), at(75), at(90)
	return p
}

// Flags on a trade.
const (
	FlagNoEntryBar  = "no bar at the entry fill's time: not measured"
	FlagNoExitBar   = "no bar at the exit fill's time: not measured"
	FlagEntryInside = "entry inside its bar: that bar's range is in the bounds only"
	FlagExitInside  = "exit inside its bar: that bar's range is in the bounds only"
	FlagSameBar     = "entry and exit in the same bar"
	FlagPartial     = "partial exits: the exit price is the units-weighted mean and money uses the entry units"
	FlagOffRange    = "a fill price is outside its bar's range on its side (ask for buying, bid for selling)"
	FlagOpen        = "open at the end: excursions run to the last bar"
)

// BarSource returns the market-data source for an experiment's spec.
type BarSource func(wfa.Spec) (market.Source, error)

// BuildPaths measures the trades of experiment id's out-of-sample runs, or the
// runs named in runIDs, against bars read from source and verified against the
// fingerprint each run's data check recorded.
func BuildPaths(ctx context.Context, repo *portfolio.Repo, id string, source BarSource, runIDs ...string) (Paths, error) {
	e, err := repo.Experiment(id)
	if err != nil {
		return Paths{}, err
	}
	l, err := buildSelected(repo, e, runIDs)
	if err != nil {
		return Paths{}, err
	}
	p := Paths{Version: PathsVersion, LedgerVersion: l.Version, Experiment: l.Experiment, Package: l.Package,
		Instrument: l.Instrument, Interval: l.Interval, Evidence: l.Evidence, PathBasis: PathBasis, BarBasis: BarBasis,
		Problems: l.Problems, Runs: []RunPaths{}}
	rep := e.Report()
	var src market.Source
	var srcErr error
	if len(l.Runs) > 0 {
		src, srcErr = source(rep.Spec)
	}
	cache := map[windowKey]market.Bars{}
	for _, run := range l.Runs {
		rp := RunPaths{RunID: run.RunID, Phase: run.Phase, Params: run.Params, Window: run.Window,
			Trades: []TradePath{}, Open: []TradePath{}, Groups: []PathGroup{}}
		switch {
		case !run.Reconciled:
			rp.Issues = append([]string{"the run's ledger does not reconcile with Trader; not measured"}, run.Issues...)
		case srcErr != nil:
			rp.Issues = []string{"no bar source: " + srcErr.Error()}
		default:
			bars, dataID, issue := verifiedBars(ctx, src, rep, run.Phase, run.Window, cache)
			rp.Data = dataID
			if issue != "" {
				rp.Issues = []string{issue}
				break
			}
			quote, note := quoteCurrency(e, run, rep.Spec.Instrument)
			if note != "" {
				rp.Notes = append(rp.Notes, note)
			}
			measure(&rp, run, bars, quote)
		}
		p.Runs = append(p.Runs, rp)
	}
	return p, nil
}

// PathsVerdict is nil when there are runs and every one was measured.
func PathsVerdict(p Paths) error {
	bad := 0
	for _, r := range p.Runs {
		if !r.Measured {
			bad++
		}
	}
	switch {
	case len(p.Runs) == 0:
		return fmt.Errorf("ledger: %s: no runs measured (evidence %s)", p.Experiment, p.Evidence)
	case bad > 0:
		return fmt.Errorf("ledger: %s: %d of %d runs not measured", p.Experiment, bad, len(p.Runs))
	}
	return nil
}

// verifiedBars reads a phase's window with the request the data preflight made
// and checks that the bars are the ones its data check fingerprinted.
func verifiedBars(ctx context.Context, src market.Source, rep wfa.Report, phase wfa.Phase, w wfa.Window, cache map[windowKey]market.Bars) (market.Bars, *DataIdentity, string) {
	var check *wfa.DataCheck
	for k := range rep.Data {
		if d := rep.Data[k]; d.Phase == phase && sameWindow(d.Window, w) {
			check = &rep.Data[k]
			break
		}
	}
	if check == nil || check.Fingerprint == "" {
		return market.Bars{}, nil, fmt.Sprintf("experiment.json records no fingerprinted data check of the %s window %s: the bars cannot be verified",
			phase, windowString(w))
	}
	k := windowKey{w.From.UTC(), w.To.UTC()}
	bars, ok := cache[k]
	if !ok {
		var err error
		bars, err = src.Bars(ctx, market.Request{Instrument: rep.Spec.Instrument, Interval: rep.Spec.Interval,
			From: w.From, To: w.To, AsOf: w.To, Strict: true})
		if err != nil {
			return market.Bars{}, nil, "bars: " + err.Error()
		}
		cache[k] = bars
	}
	id := &DataIdentity{Source: bars.Source, Window: w, AsOf: w.To, Bars: len(bars.Bars),
		Fingerprint: bars.Fingerprint, Recorded: check.Fingerprint, Complete: bars.Coverage.Complete,
		Gaps: slices.Clone(bars.Coverage.Gaps)}
	if id.Gaps == nil {
		id.Gaps = []market.Gap{}
	}
	if bars.Fingerprint != check.Fingerprint {
		return market.Bars{}, id, fmt.Sprintf("the bars read now have fingerprint %s, not the %s the run's data check recorded: not the run's data",
			bars.Fingerprint, check.Fingerprint)
	}
	return bars, id, ""
}

// quoteCurrency is the instrument's quote currency from the run's recorded
// settings or, for older runs, from a six-letter pair's name, which is noted.
func quoteCurrency(e portfolio.Experiment, run Run, instrument string) (string, string) {
	for _, pr := range e.Runs {
		if pr.RunID != run.RunID || pr.Record == nil {
			continue
		}
		var res struct {
			Settings struct {
				Instruments []struct {
					Instrument    string `json:"instrument"`
					QuoteCurrency string `json:"quote_currency"`
				} `json:"instruments"`
			} `json:"settings"`
		}
		if json.Unmarshal(pr.Record.Result, &res) == nil {
			for _, in := range res.Settings.Instruments {
				if strings.EqualFold(in.Instrument, instrument) && in.QuoteCurrency != "" {
					return in.QuoteCurrency, ""
				}
			}
		}
	}
	if len(instrument) == 6 {
		q := strings.ToUpper(instrument[3:])
		return q, fmt.Sprintf("the run's settings do not record %s's quote currency; read it from the name as %s", instrument, q)
	}
	return "", ""
}

// measure fills rp from the run's trades and its verified bars.
func measure(rp *RunPaths, run Run, bars market.Bars, quote string) {
	rp.Measured, rp.Quote = true, quote
	s := series{instrument: bars.Instrument, bars: bars.Bars, gaps: bars.Coverage.Gaps, end: run.Window.To, quote: quote}
	if n := len(bars.Bars); n > 0 {
		s.end = bars.Bars[n-1].AvailableAt
	}
	for _, t := range run.Trades {
		tp := tracePath(s, t.Instrument, t.Side, t.Units, t.Entry, t.Exits, true)
		tp.ExitCause = t.ExitCause
		tp.Outcome = outcomeOf(t.Realized)
		rp.Trades = append(rp.Trades, tp)
	}
	for _, o := range run.Open {
		tp := tracePath(s, o.Instrument, o.Side, o.Entry.Units, o.Entry, o.Exits, false)
		tp.Outcome = OpenAtEnd
		rp.Open = append(rp.Open, tp)
	}
	rp.Groups = pathGroups(rp.Trades)
}

func outcomeOf(m *wfa.Money) string {
	if m == nil {
		return ""
	}
	r, ok := new(big.Rat).SetString(m.Amount)
	switch {
	case !ok:
		return ""
	case r.Sign() > 0:
		return Win
	case r.Sign() < 0:
		return Loss
	}
	return Scratch
}

// exitSide is a bar's prices on the side a position exits on: bid for a long,
// ask for a short. entrySide is the other.
func exitSide(b marketdata.Bar, long bool) marketdata.OHLC {
	if long {
		return b.Bid
	}
	return b.Ask
}

func entrySide(b marketdata.Bar, long bool) marketdata.OHLC {
	if long {
		return b.Ask
	}
	return b.Bid
}

func rat(s string) *big.Rat {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil
	}
	return r
}

func priceRat(p num.Price) *big.Rat { return rat(p.String()) }

// extremes is the highest high and lowest low seen, and when each was first
// reached: a bar's extremes are dated to its opening time, a fill price to the
// fill's time. A tie keeps the earlier time.
type extremes struct {
	hi, lo     *big.Rat
	hiAt, loAt time.Time
}

func (x *extremes) add(hi, lo *big.Rat, at time.Time) {
	if hi != nil && (x.hi == nil || hi.Cmp(x.hi) > 0 || hi.Cmp(x.hi) == 0 && at.Before(x.hiAt)) {
		x.hi, x.hiAt = hi, at
	}
	if lo != nil && (x.lo == nil || lo.Cmp(x.lo) < 0 || lo.Cmp(x.lo) == 0 && at.Before(x.loAt)) {
		x.lo, x.loAt = lo, at
	}
}

func (x *extremes) point(p *big.Rat, at time.Time) { x.add(p, p, at) }

// firstTouch reports whether an exit filled at price px at time at, on a
// trigger: Trader fills a stop loss or take profit the first time its bar
// reaches the order's price, so a bar extreme equal to that fill was first
// reached by it. Other exits, such as a margin closeout at the bar's close, may
// trade at a price the bar had already reached.
func firstTouch(exits []Fill, px *big.Rat, at time.Time) bool {
	for _, x := range exits {
		if x.Time.Equal(at) && (x.Cause == "stop loss" || x.Cause == "take profit") && rat(x.Price).Cmp(px) == 0 {
			return true
		}
	}
	return false
}

// series is the verified bars of one instrument and window.
type series struct {
	instrument string
	bars       []marketdata.Bar
	gaps       []market.Gap
	end        time.Time // the end of the last bar
	quote      string
}

// find is the bar whose span [time, available_at) holds t.
func (s series) find(t time.Time) (int, bool) {
	k := sort.Search(len(s.bars), func(k int) bool { return s.bars[k].Time.After(t) }) - 1
	if k < 0 || !t.Before(s.bars[k].AvailableAt) {
		return 0, false
	}
	return k, true
}

// unmeasured marks tp as not measured, with why.
func unmeasured(tp TradePath, flag string) TradePath {
	tp.Measured = false
	addFlag(&tp, flag)
	return tp
}

// tracePath measures one position of instrument from its entry to its last
// exit, or, when closed is false, to the end of the bars.
func tracePath(s series, instrument, sideName, units string, entry Fill, exits []Fill, closed bool) TradePath {
	long := sideName == "long"
	bars := s.bars
	tp := TradePath{Entry: entry.ID, Side: sideName, Units: units, EntryTime: entry.Time, EntryPrice: entry.Price, Measured: true}
	if closed && len(exits) > 0 {
		tp.ExitTime = exits[len(exits)-1].Time
	} else {
		tp.ExitTime = s.end
		tp.Flags = append(tp.Flags, FlagOpen)
	}
	tp.HoldSeconds = int64(tp.ExitTime.Sub(tp.EntryTime) / time.Second)
	if closed && len(exits) > 1 {
		tp.Flags = append(tp.Flags, FlagPartial)
	}
	if !strings.EqualFold(instrument, s.instrument) {
		return unmeasured(tp, fmt.Sprintf("instrument %s, not the verified series' %s: not measured", instrument, s.instrument))
	}
	entryPx, unitsR := rat(entry.Price), rat(units)
	if entryPx == nil || unitsR == nil {
		return unmeasured(tp, fmt.Sprintf("entry price %q or units %q is not a decimal: not measured", entry.Price, units))
	}
	ei, ok := s.find(entry.Time)
	if !ok {
		return unmeasured(tp, FlagNoEntryBar)
	}
	es := entrySide(bars[ei], long)
	if es.IsZero() {
		return unmeasured(tp, noSide(bars[ei], long, true))
	}
	tp.EntryAt = Inside
	if bars[ei].Time.Equal(entry.Time) && priceRat(es.Open).Cmp(entryPx) == 0 {
		tp.EntryAt = AtOpen
	}
	if tp.EntryAt == Inside {
		tp.Flags = append(tp.Flags, FlagEntryInside)
	}
	if entryPx.Cmp(priceRat(es.High)) > 0 || entryPx.Cmp(priceRat(es.Low)) < 0 {
		addFlag(&tp, FlagOffRange)
	}
	// Every exit, partial ones included, must fall in a bar.
	exitBar := make([]int, len(exits))
	for k, x := range exits {
		i, ok := s.find(x.Time)
		if !ok {
			return unmeasured(tp, FlagNoExitBar)
		}
		if rat(x.Price) == nil || rat(x.Units) == nil {
			return unmeasured(tp, fmt.Sprintf("exit %s has price %q and units %q: not measured", x.ID, x.Price, x.Units))
		}
		exitBar[k] = i
	}
	// The last bar held: the exit's bar, or the last bar for an open position.
	xi := len(bars) - 1
	if closed && len(exits) > 0 {
		last := exits[len(exits)-1]
		xi = exitBar[len(exits)-1]
		xs := exitSide(bars[xi], long)
		tp.ExitAt = Inside
		if !xs.IsZero() && bars[xi].Time.Equal(last.Time) && priceRat(xs.Open).Cmp(rat(last.Price)) == 0 {
			tp.ExitAt = AtOpen
		}
		if tp.ExitAt == Inside {
			tp.Flags = append(tp.Flags, FlagExitInside)
		}
		if xi == ei {
			tp.Flags = append(tp.Flags, FlagSameBar)
		}
	}
	// A bar the path reads must quote the exit side; an absent side is not a
	// price of zero.
	for k := ei; k <= xi && k < len(bars); k++ {
		if exitSide(bars[k], long).IsZero() {
			return unmeasured(tp, noSide(bars[k], long, false))
		}
	}
	for _, k := range exitBar {
		if exitSide(bars[k], long).IsZero() {
			return unmeasured(tp, noSide(bars[k], long, false))
		}
	}

	// core holds the fully held bars and the fills, bound adds the bars held
	// only in part, and inEntry and inExit are those partly held bars alone.
	var core, bound, inEntry, inExit extremes
	for k := ei; k <= xi && k < len(bars); k++ {
		side := exitSide(bars[k], long)
		hi, lo := priceRat(side.High), priceRat(side.Low)
		partEntry := k == ei && tp.EntryAt == Inside
		partExit := closed && k == xi && tp.ExitAt == Inside
		switch {
		case closed && k == xi && tp.ExitAt == AtOpen:
			// The exit is at this bar's open: nothing of it after that was held.
		case partEntry || partExit:
			bound.add(hi, lo, bars[k].Time)
			if partEntry {
				inEntry.add(hi, lo, bars[k].Time)
			}
			if partExit {
				inExit.add(hi, lo, bars[k].Time)
			}
			if !partEntry {
				core.point(priceRat(side.Open), bars[k].Time) // held at its open
			}
		default:
			core.add(hi, lo, bars[k].Time)
			bound.add(hi, lo, bars[k].Time)
			tp.BarsHeld++
		}
	}
	// Every exit fill is a price the position actually traded at.
	exitUnits, exitValue := new(big.Rat), new(big.Rat)
	for k, x := range exits {
		px, u := rat(x.Price), rat(x.Units)
		core.point(px, x.Time)
		bound.point(px, x.Time)
		exitUnits.Add(exitUnits, u)
		exitValue.Add(exitValue, new(big.Rat).Mul(px, u))
		xs := exitSide(bars[exitBar[k]], long)
		if px.Cmp(priceRat(xs.High)) > 0 || px.Cmp(priceRat(xs.Low)) < 0 {
			addFlag(&tp, FlagOffRange)
		}
	}
	fav := func(x extremes) *big.Rat { // best distance, never negative
		if x.hi == nil {
			return nil
		}
		if long {
			return nonNegative(new(big.Rat).Sub(x.hi, entryPx))
		}
		return nonNegative(new(big.Rat).Sub(entryPx, x.lo))
	}
	adv := func(x extremes) *big.Rat {
		if x.hi == nil {
			return nil
		}
		if long {
			return nonNegative(new(big.Rat).Sub(entryPx, x.lo))
		}
		return nonNegative(new(big.Rat).Sub(x.hi, entryPx))
	}
	ex := func(r *big.Rat) *Excursion {
		if r == nil {
			return nil
		}
		return &Excursion{Price: ratString(r), Money: wfa.Money{Amount: ratString(new(big.Rat).Mul(r, unitsR)), Currency: s.quote}}
	}
	tp.MFE, tp.MAE = ex(fav(core)), ex(adv(core))
	// When the best or worst excursion, at price px, was first reached. A zero
	// excursion was reached at the entry itself. A bar held only in part leaves
	// the time unresolved when it may have reached the extreme first: the entry
	// bar when it reached it at all, and the exit bar when it went beyond it, or
	// tied it with no earlier observation than a fill that may have come after
	// the first touch (see firstTouch).
	when := func(r, px *big.Rat, at time.Time, pick func(extremes) *big.Rat) *int64 {
		if r == nil {
			return nil
		}
		if e := pick(inEntry); e != nil && e.Sign() > 0 && e.Cmp(r) >= 0 {
			return nil
		}
		if x := pick(inExit); x != nil {
			if c := x.Cmp(r); c > 0 || c == 0 && r.Sign() > 0 && at.After(bars[xi].Time) && !firstTouch(exits, px, at) {
				return nil
			}
		}
		d := int64(0)
		if r.Sign() > 0 {
			d = int64(at.Sub(tp.EntryTime) / time.Second)
		}
		return &d
	}
	if long {
		tp.TimeToMFE, tp.TimeToMAE = when(fav(core), core.hi, core.hiAt, fav), when(adv(core), core.lo, core.loAt, adv)
	} else {
		tp.TimeToMFE, tp.TimeToMAE = when(fav(core), core.lo, core.loAt, fav), when(adv(core), core.hi, core.hiAt, adv)
	}
	partial := tp.EntryAt == Inside || (closed && tp.ExitAt == Inside)
	if partial {
		tp.MFEBound, tp.MAEBound = ex(fav(bound)), ex(adv(bound))
	}
	if closed && exitUnits.Sign() > 0 {
		mean := new(big.Rat).Quo(exitValue, exitUnits)
		tp.ExitPrice = trim(mean.FloatString(8))
		captured := new(big.Rat).Sub(mean, entryPx)
		if !long {
			captured.Neg(captured)
		}
		tp.Captured = ex(captured)
		if m := fav(core); m != nil {
			tp.Giveback = ex(new(big.Rat).Sub(m, captured))
		}
	}
	for _, g := range s.gaps {
		if g.Start.Before(tp.ExitTime) && g.End.After(tp.EntryTime) {
			if g.Kind == "closure" {
				addFlag(&tp, "market closure during the hold")
			} else {
				addFlag(&tp, fmt.Sprintf("%s gap of %d bars during the hold: excursions may be understated", g.Kind, g.Bars))
			}
		}
	}
	return tp
}

// noSide says which bar lacks the quotes the path needs.
func noSide(b marketdata.Bar, long, entry bool) string {
	name := "bid"
	if long == entry {
		name = "ask"
	}
	return fmt.Sprintf("the bar at %s has no %s prices: not measured", b.Time.UTC().Format(time.RFC3339), name)
}

func nonNegative(r *big.Rat) *big.Rat {
	if r.Sign() < 0 {
		return new(big.Rat)
	}
	return r
}

func addFlag(tp *TradePath, f string) {
	if !slices.Contains(tp.Flags, f) {
		tp.Flags = append(tp.Flags, f)
	}
}

// pathGroups summarise the measured closed trades by outcome, then by exit cause.
func pathGroups(trades []TradePath) []PathGroup {
	out := []PathGroup{}
	for _, by := range []string{"outcome", "exit_cause"} {
		groups := map[string][]TradePath{}
		for _, t := range trades {
			if !t.Measured || t.MFE == nil || t.Giveback == nil {
				continue
			}
			key := t.Outcome
			if by == "exit_cause" {
				key = t.ExitCause
			}
			groups[key] = append(groups[key], t)
		}
		for _, key := range slices.Sorted(maps.Keys(groups)) {
			out = append(out, summarise(by, key, groups[key]))
		}
	}
	return out
}

func summarise(by, key string, ts []TradePath) PathGroup {
	g := PathGroup{By: by, Key: key, Trades: len(ts)}
	var mfe, mae, give []*big.Rat
	var holds, toMFE, toMAE []int64
	hold := new(big.Rat)
	for _, t := range ts {
		holds = append(holds, t.HoldSeconds)
		if t.TimeToMFE != nil {
			toMFE = append(toMFE, *t.TimeToMFE)
		}
		if t.TimeToMAE != nil {
			toMAE = append(toMAE, *t.TimeToMAE)
		}
		mfe = append(mfe, rat(t.MFE.Price))
		mae = append(mae, rat(t.MAE.Price))
		give = append(give, rat(t.Giveback.Price))
		hold.Add(hold, big.NewRat(t.HoldSeconds, 3600))
		if t.ExitAt == Inside || t.EntryAt == Inside {
			g.ExitInside++
		}
	}
	g.MeanMFE, g.MedianMFE = meanMedian(mfe)
	g.MeanMAE, g.MedianMAE = meanMedian(mae)
	g.MeanGiveback, g.MedianGiveback = meanMedian(give)
	g.Hold, g.TimeToMFE, g.TimeToMAE = percentiles(holds), percentiles(toMFE), percentiles(toMAE)
	g.MeanHoldHours = trim(hold.Quo(hold, big.NewRat(int64(len(ts)), 1)).FloatString(2))
	return g
}

// meanMedian of price distances, to eight places.
func meanMedian(xs []*big.Rat) (string, string) {
	if len(xs) == 0 {
		return "", ""
	}
	slices.SortFunc(xs, func(a, b *big.Rat) int { return a.Cmp(b) })
	sum := new(big.Rat)
	for _, x := range xs {
		sum.Add(sum, x)
	}
	n := len(xs)
	median := new(big.Rat).Set(xs[n/2])
	if n%2 == 0 {
		median.Add(xs[n/2-1], xs[n/2]).Quo(median, big.NewRat(2, 1))
	}
	return trim(sum.Quo(sum, big.NewRat(int64(n), 1)).FloatString(8)), trim(median.FloatString(8))
}
