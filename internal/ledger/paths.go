package ledger

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"slices"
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
}

// Flags on a trade.
const (
	FlagNoEntryBar  = "no bar at the entry fill's time: not measured"
	FlagNoExitBar   = "no bar at the exit fill's time: not measured"
	FlagEntryInside = "entry inside its bar: that bar's range is in the bounds only"
	FlagExitInside  = "exit inside its bar: that bar's range is in the bounds only"
	FlagSameBar     = "entry and exit in the same bar"
	FlagPartial     = "partial exits: the exit price is the units-weighted mean and money uses the entry units"
	FlagOffRange    = "a fill price is outside its bar's range on the exit side"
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
			bars, dataID, issue := verifiedBars(ctx, src, rep, run, cache)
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

// verifiedBars reads the run's window with the request the data preflight made
// and checks that the bars are the ones the run's data check fingerprinted.
func verifiedBars(ctx context.Context, src market.Source, rep wfa.Report, run Run, cache map[windowKey]market.Bars) (market.Bars, *DataIdentity, string) {
	var check *wfa.DataCheck
	for k := range rep.Data {
		if d := rep.Data[k]; d.Phase == run.Phase && sameWindow(d.Window, run.Window) {
			check = &rep.Data[k]
			break
		}
	}
	if check == nil || check.Fingerprint == "" {
		return market.Bars{}, nil, fmt.Sprintf("experiment.json records no fingerprinted data check of the %s window %s: the bars cannot be verified",
			run.Phase, windowString(run.Window))
	}
	k := windowKey{run.Window.From.UTC(), run.Window.To.UTC()}
	bars, ok := cache[k]
	if !ok {
		var err error
		bars, err = src.Bars(ctx, market.Request{Instrument: rep.Spec.Instrument, Interval: rep.Spec.Interval,
			From: run.Window.From, To: run.Window.To, AsOf: run.Window.To, Strict: true})
		if err != nil {
			return market.Bars{}, nil, "bars: " + err.Error()
		}
		cache[k] = bars
	}
	id := &DataIdentity{Source: bars.Source, Window: run.Window, AsOf: run.Window.To, Bars: len(bars.Bars),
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
	byTime := make(map[time.Time]int, len(bars.Bars))
	for k, b := range bars.Bars {
		byTime[b.Time.UTC()] = k
	}
	end := run.Window.To
	if n := len(bars.Bars); n > 0 {
		end = bars.Bars[n-1].AvailableAt
	}
	for _, t := range run.Trades {
		tp := tracePath(t.Side, t.Units, t.Entry, t.Exits, true, bars.Bars, byTime, bars.Coverage.Gaps, end, quote)
		tp.ExitCause = t.ExitCause
		tp.Outcome = outcomeOf(t.Realized)
		rp.Trades = append(rp.Trades, tp)
	}
	for _, o := range run.Open {
		tp := tracePath(o.Side, o.Entry.Units, o.Entry, o.Exits, false, bars.Bars, byTime, bars.Coverage.Gaps, end, quote)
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

// extremes is the highest high and lowest low seen.
type extremes struct{ hi, lo *big.Rat }

func (x *extremes) add(hi, lo *big.Rat) {
	if hi != nil && (x.hi == nil || hi.Cmp(x.hi) > 0) {
		x.hi = hi
	}
	if lo != nil && (x.lo == nil || lo.Cmp(x.lo) < 0) {
		x.lo = lo
	}
}

func (x *extremes) point(p *big.Rat) { x.add(p, p) }

// tracePath measures one position from its entry to its last exit, or, when
// closed is false, to the end of the bars.
func tracePath(sideName, units string, entry Fill, exits []Fill, closed bool, bars []marketdata.Bar,
	byTime map[time.Time]int, gaps []market.Gap, end time.Time, quote string) TradePath {
	long := sideName == "long"
	tp := TradePath{Entry: entry.ID, Side: sideName, Units: units, EntryTime: entry.Time, EntryPrice: entry.Price, Measured: true}
	if closed && len(exits) > 0 {
		tp.ExitTime = exits[len(exits)-1].Time
	} else {
		tp.ExitTime = end
		tp.Flags = append(tp.Flags, FlagOpen)
	}
	tp.HoldSeconds = int64(tp.ExitTime.Sub(tp.EntryTime) / time.Second)
	if closed && len(exits) > 1 {
		tp.Flags = append(tp.Flags, FlagPartial)
	}
	entryPx, unitsR := rat(entry.Price), rat(units)
	if entryPx == nil || unitsR == nil {
		tp.Measured = false
		tp.Flags = append(tp.Flags, fmt.Sprintf("entry price %q or units %q is not a decimal: not measured", entry.Price, units))
		return tp
	}
	ei, ok := byTime[entry.Time.UTC()]
	if !ok {
		tp.Measured = false
		tp.Flags = append(tp.Flags, FlagNoEntryBar)
		return tp
	}
	tp.EntryAt = Inside
	if eb := entrySide(bars[ei], long); priceRat(eb.Open).Cmp(entryPx) == 0 {
		tp.EntryAt = AtOpen
	}
	if tp.EntryAt == Inside {
		tp.Flags = append(tp.Flags, FlagEntryInside)
	}
	// The last bar held: the exit's bar, or the last bar for an open position.
	xi := len(bars) - 1
	if closed && len(exits) > 0 {
		last := exits[len(exits)-1]
		i, ok := byTime[last.Time.UTC()]
		if !ok {
			tp.Measured = false
			tp.Flags = append(tp.Flags, FlagNoExitBar)
			return tp
		}
		xi = i
		tp.ExitAt = Inside
		if priceRat(exitSide(bars[xi], long).Open).Cmp(rat(last.Price)) == 0 {
			tp.ExitAt = AtOpen
		}
		if tp.ExitAt == Inside {
			tp.Flags = append(tp.Flags, FlagExitInside)
		}
		if xi == ei {
			tp.Flags = append(tp.Flags, FlagSameBar)
		}
	}

	var core, bound extremes
	for k := ei; k <= xi && k < len(bars); k++ {
		side := exitSide(bars[k], long)
		hi, lo := priceRat(side.High), priceRat(side.Low)
		partEntry := k == ei && tp.EntryAt == Inside
		partExit := closed && k == xi && tp.ExitAt == Inside
		switch {
		case closed && k == xi && tp.ExitAt == AtOpen:
			// The exit is at this bar's open: nothing of it after that was held.
		case partEntry || partExit:
			bound.add(hi, lo)
			if !partEntry {
				core.point(priceRat(side.Open)) // held at its open
			}
		default:
			core.add(hi, lo)
			bound.add(hi, lo)
			tp.BarsHeld++
		}
	}
	// Every exit fill is a price the position actually traded at.
	exitUnits, exitValue := new(big.Rat), new(big.Rat)
	for _, x := range exits {
		px, u := rat(x.Price), rat(x.Units)
		if px == nil || u == nil {
			continue
		}
		core.point(px)
		bound.point(px)
		exitUnits.Add(exitUnits, u)
		exitValue.Add(exitValue, new(big.Rat).Mul(px, u))
		if i, ok := byTime[x.Time.UTC()]; ok {
			s := exitSide(bars[i], long)
			if px.Cmp(priceRat(s.High)) > 0 || px.Cmp(priceRat(s.Low)) < 0 {
				addFlag(&tp, FlagOffRange)
			}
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
		return &Excursion{Price: ratString(r), Money: wfa.Money{Amount: ratString(new(big.Rat).Mul(r, unitsR)), Currency: quote}}
	}
	tp.MFE, tp.MAE = ex(fav(core)), ex(adv(core))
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
	for _, g := range gaps {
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
	hold := new(big.Rat)
	for _, t := range ts {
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
