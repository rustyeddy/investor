package ledger

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/rustyeddy/trader/marketdata"

	"github.com/rustyeddy/investor/internal/market"
	"github.com/rustyeddy/investor/internal/portfolio"
	"github.com/rustyeddy/investor/internal/wfa"
)

// EntriesVersion is the entry-conditions output format. Change it when a field
// changes meaning or is removed.
const EntriesVersion = 1

// Feature lookbacks, in bars.
const (
	ATRPeriod = 14
	SMAPeriod = 20
	SlopeLag  = 5
	// lookbackBars is how many available bars every feature needs.
	lookbackBars = SMAPeriod + SlopeLag
)

// Feature names.
const (
	FeatureSpreadATR = "spread_atr"
	FeatureATRPct    = "atr_pct"
	FeatureSlopeATR  = "ma_slope_atr"
)

// The rules every result follows; they are written into the output.
const (
	CutoffRule = "The decision bar is the one that opened at the entry order's requested time, which Trader stamps " +
		"with the opening of the bar the strategy decided on; the decision cutoff is that bar's available_at, " +
		"whenever the order later filled. Only bars whose available_at is at or before the cutoff are used, so the " +
		"decision bar counts and nothing that became available later, such as the bars a resting order waited " +
		"through or the bar it filled in, does."
	GroupRule = "Each feature splits a run's trades with that feature into terciles by nearest rank: low is at or " +
		"below the first cut, mid above it and at or below the second, high above the second. Runs with fewer than " +
		"three such trades have one group, all. Trades without the feature are grouped as missing."
	Exploratory = "Exploratory: the groups describe this sample of trades. They are not evidence that a condition " +
		"predicts results, and no test of significance is made."
)

// FeatureDefs say how each feature is calculated.
var FeatureDefs = []FeatureDef{
	{FeatureSpreadATR, "the decision bar's closing spread (ask close − bid close) ÷ ATR(14)"},
	{FeatureATRPct, "ATR(14) ÷ the decision bar's mid close × 100: recent volatility as a percentage of price"},
	{FeatureSlopeATR, "(SMA(20) of mid closes at the decision bar − SMA(20) five bars earlier) ÷ ATR(14), " +
		"positive when it slopes in the trade's direction"},
}

// FeatureDef names a feature and how it is calculated.
type FeatureDef struct {
	Name       string `json:"name"`
	Definition string `json:"definition"`
}

// Entries are an experiment's trades grouped by their entry conditions.
type Entries struct {
	Version       int                `json:"entries_version"`
	LedgerVersion int                `json:"ledger_version"`
	Experiment    string             `json:"experiment"`
	Package       string             `json:"package"`
	Instrument    string             `json:"instrument"`
	Interval      string             `json:"interval"`
	Evidence      portfolio.Evidence `json:"evidence"`
	CutoffRule    string             `json:"cutoff_rule"`
	ATRRule       string             `json:"atr_rule"`
	Features      []FeatureDef       `json:"features"`
	GroupRule     string             `json:"group_rule"`
	Label         string             `json:"label"`
	Problems      []string           `json:"problems,omitempty"`
	Runs          []RunEntries       `json:"runs"`
}

// ATRRule is how ATR is calculated.
const ATRRule = "ATR(14) is the simple mean of the last 14 true ranges on mid prices, each max(high, previous close) − " +
	"min(low, previous close), over available bars in order (bars, not hours: closed hours are skipped)."

// RunEntries is one run's closed trades with their entry features and groups.
type RunEntries struct {
	RunID  string     `json:"run_id"`
	Phase  wfa.Phase  `json:"phase"`
	Params wfa.Params `json:"params"`
	Window wfa.Window `json:"window"`
	// Measured is whether the run's ledger reconciles and its window's bars
	// were verified; when not, Issues say why and there are no trades.
	Measured bool     `json:"measured"`
	Issues   []string `json:"issues,omitempty"`
	// Notes disclose what limits the features, such as history before the
	// window that could not be verified.
	Notes  []string       `json:"notes,omitempty"`
	Data   []DataIdentity `json:"data"` // the verified history and window, in order
	Trades []EntryTrade   `json:"trades"`
	// OpenAtEnd counts positions still open at the end; they have no realized
	// result and are left out of the groups.
	OpenAtEnd int             `json:"open_at_end"`
	Groups    []FeatureGroups `json:"groups"`
}

// EntryTrade is one closed trade's entry features.
type EntryTrade struct {
	Entry     string     `json:"entry_order"`
	Side      string     `json:"side"`
	EntryTime time.Time  `json:"entry_time"`
	ExitCause string     `json:"exit_cause"`
	Realized  *wfa.Money `json:"realized"`
	// RequestType is the entry order's type (market, limit, stop, ...).
	RequestType string `json:"request_type,omitempty"`
	// DecisionBar is the opening time of the bar the strategy decided on, and
	// Cutoff its availability: the decision time.
	DecisionBar time.Time `json:"decision_bar,omitzero"`
	Cutoff      time.Time `json:"cutoff,omitzero"`
	SpreadATR   string    `json:"spread_atr,omitempty"`
	ATRPct      string    `json:"atr_pct,omitempty"`
	SlopeATR    string    `json:"ma_slope_atr,omitempty"`
	// Missing says why the features are absent.
	Missing string   `json:"missing,omitempty"`
	Flags   []string `json:"flags,omitempty"`
}

// FeatureGroups are a run's trades grouped by one feature.
type FeatureGroups struct {
	Feature string       `json:"feature"`
	Cuts    []string     `json:"cuts"` // the tercile boundaries; empty for one group
	Groups  []EntryGroup `json:"groups"`
}

// EntryGroup is the trades in one group. Realized P&L is Trader's, after the
// spread the fills paid; no other cost is recorded. LossShare is the group's
// share of the run's realized losses, to compare with TradeShare.
type EntryGroup struct {
	Group      string    `json:"group"` // low, mid, high, all or missing
	Range      string    `json:"range"`
	Trades     int       `json:"trades"`
	Wins       int       `json:"wins"`
	Losses     int       `json:"losses"`
	BreakEven  int       `json:"break_even"`
	Realized   wfa.Money `json:"realized"`
	Mean       string    `json:"mean_realized"`
	LossAmount wfa.Money `json:"losses_realized"`
	TradeShare string    `json:"trade_share"`
	LossShare  string    `json:"loss_share"`
}

// BuildEntries groups experiment id's out-of-sample trades, or those of the
// runs named in runIDs, by their entry features, from bars read from source
// and verified against the experiment's data checks.
func BuildEntries(ctx context.Context, repo *portfolio.Repo, id string, source BarSource, runIDs ...string) (Entries, error) {
	e, err := repo.Experiment(id)
	if err != nil {
		return Entries{}, err
	}
	l, err := buildSelected(repo, e, runIDs)
	if err != nil {
		return Entries{}, err
	}
	out := Entries{Version: EntriesVersion, LedgerVersion: l.Version, Experiment: l.Experiment, Package: l.Package,
		Instrument: l.Instrument, Interval: l.Interval, Evidence: l.Evidence, CutoffRule: CutoffRule, ATRRule: ATRRule,
		Features: FeatureDefs, GroupRule: GroupRule, Label: Exploratory, Problems: l.Problems, Runs: []RunEntries{}}
	rep := e.Report()
	var src market.Source
	var srcErr error
	if len(l.Runs) > 0 {
		src, srcErr = source(rep.Spec)
	}
	cache := map[windowKey]market.Bars{}
	for _, run := range l.Runs {
		re := RunEntries{RunID: run.RunID, Phase: run.Phase, Params: run.Params, Window: run.Window,
			Data: []DataIdentity{}, Trades: []EntryTrade{}, Groups: []FeatureGroups{}}
		switch {
		case !run.Reconciled:
			re.Issues = append([]string{"the run's ledger does not reconcile with Trader; not measured"}, run.Issues...)
		case srcErr != nil:
			re.Issues = []string{"no bar source: " + srcErr.Error()}
		default:
			bars, gaps, issue := historyAndWindow(ctx, src, rep, run, cache, &re)
			if issue != "" {
				re.Issues = []string{issue}
				break
			}
			measureEntries(&re, run, rep.Spec.Instrument, bars, gaps)
		}
		out.Runs = append(out.Runs, re)
	}
	return out, nil
}

// EntriesVerdict is nil when there are runs and every one was measured.
func EntriesVerdict(x Entries) error {
	bad := 0
	for _, r := range x.Runs {
		if !r.Measured {
			bad++
		}
	}
	switch {
	case len(x.Runs) == 0:
		return fmt.Errorf("ledger: %s: no runs measured (evidence %s)", x.Experiment, x.Evidence)
	case bad > 0:
		return fmt.Errorf("ledger: %s: %d of %d runs not measured", x.Experiment, bad, len(x.Runs))
	}
	return nil
}

// historyAndWindow is the run's verified window bars, preceded by the verified
// bars of another data check whose window ends where the run's begins (for an
// out-of-sample run, its training window), so features at the window's start
// have history. History that cannot be verified is left out and noted.
func historyAndWindow(ctx context.Context, src market.Source, rep wfa.Report, run Run, cache map[windowKey]market.Bars, re *RunEntries) ([]marketdata.Bar, []market.Gap, string) {
	win, id, issue := verifiedBars(ctx, src, rep, run.Phase, run.Window, cache)
	if issue != "" {
		if id != nil {
			re.Data = append(re.Data, *id)
		}
		return nil, nil, issue
	}
	var before *wfa.DataCheck
	for k := range rep.Data {
		if d := rep.Data[k]; d.Window.To.Equal(run.Window.From) && d.Window.From.Before(d.Window.To) {
			before = &rep.Data[k]
			break
		}
	}
	var bars []marketdata.Bar
	var gaps []market.Gap
	if before == nil {
		re.Notes = append(re.Notes, "no data check ends where the window begins: features need "+fmt.Sprint(lookbackBars)+
			" bars of the window itself, so its first trades have none")
	} else {
		hist, hid, hissue := verifiedBars(ctx, src, rep, before.Phase, before.Window, cache)
		if hissue != "" {
			re.Notes = append(re.Notes, "history before the window is not used: "+hissue)
		} else {
			re.Data = append(re.Data, *hid)
			bars = append(bars, hist.Bars...)
			gaps = append(gaps, hist.Coverage.Gaps...)
		}
	}
	re.Data = append(re.Data, *id)
	bars = append(bars, win.Bars...)
	gaps = append(gaps, win.Coverage.Gaps...)
	return bars, gaps, ""
}

// measureEntries computes each closed trade's features from bars, the verified
// series of instrument.
func measureEntries(re *RunEntries, run Run, instrument string, bars []marketdata.Bar, gaps []market.Gap) {
	re.Measured = true
	re.OpenAtEnd = len(run.Open)
	for _, t := range run.Trades {
		et := EntryTrade{Entry: t.Entry.ID, Side: t.Side, EntryTime: t.Entry.Time, ExitCause: t.ExitCause, Realized: t.Realized}
		if t.Request != nil {
			et.RequestType = t.Request.Type
		}
		switch {
		case !strings.EqualFold(t.Instrument, instrument):
			et.Missing = fmt.Sprintf("instrument %s, not the verified series' %s", t.Instrument, instrument)
		case t.Request == nil:
			et.Missing = "the journal records no request for the entry order: its decision time is unknown"
		default:
			f, err := entryFeatures(bars, t.Request.Time, t.Side == "long")
			if err != nil {
				et.Missing = err.Error()
				break
			}
			et.DecisionBar, et.Cutoff = f.decision, f.cutoff
			et.SpreadATR, et.ATRPct, et.SlopeATR = f.spreadATR, f.atrPct, f.slopeATR
			if !f.next.Equal(t.Entry.Time) {
				// A closed market only delays the next open; anything else filled later.
				addFlagTo(&et.Flags, "did not fill at the open of the bar after its decision bar")
			}
			for _, g := range gaps {
				if g.Kind != "closure" && g.Start.Before(f.cutoff) && g.End.After(f.first) {
					addFlagTo(&et.Flags, fmt.Sprintf("the lookback spans a %s gap of %d bars", g.Kind, g.Bars))
				}
			}
		}
		re.Trades = append(re.Trades, et)
	}
	for _, name := range []string{FeatureSpreadATR, FeatureATRPct, FeatureSlopeATR} {
		re.Groups = append(re.Groups, groupBy(name, re.Trades, run.AccountCurrency))
	}
}

func addFlagTo(flags *[]string, f string) {
	if !slices.Contains(*flags, f) {
		*flags = append(*flags, f)
	}
}

type features struct {
	decision, cutoff, first     time.Time
	next                        time.Time // the opening of the bar after the decision bar; zero if none
	spreadATR, atrPct, slopeATR string
}

// entryFeatures computes the features of an entry decided on the bar that opened
// at decision, from the bars available by that bar's availability (the cutoff),
// and from nothing later. bars are in opening order; their availability is
// checked bar by bar, never assumed to be in order.
func entryFeatures(bars []marketdata.Bar, decision time.Time, long bool) (features, error) {
	d := sort.Search(len(bars), func(k int) bool { return !bars[k].Time.Before(decision) })
	if d == len(bars) || !bars[d].Time.Equal(decision) {
		return features{}, fmt.Errorf("no verified bar opened at the decision time %s", decision.UTC().Format(time.RFC3339))
	}
	cutoff := bars[d].AvailableAt
	w := make([]marketdata.Bar, 0, lookbackBars)
	for k := d; k >= 0 && len(w) < lookbackBars; k-- {
		if !bars[k].AvailableAt.After(cutoff) {
			w = append(w, bars[k])
		}
	}
	if len(w) < lookbackBars {
		return features{}, fmt.Errorf("%d bars available at the cutoff; the features need %d", len(w), lookbackBars)
	}
	slices.Reverse(w)
	for _, b := range w {
		if b.Mid.IsZero() {
			return features{}, fmt.Errorf("the bar at %s has no mid prices", b.Time.UTC().Format(time.RFC3339))
		}
	}
	last := w[len(w)-1]
	if last.Bid.IsZero() || last.Ask.IsZero() {
		return features{}, fmt.Errorf("the decision bar at %s has no bid or ask: no spread", last.Time.UTC().Format(time.RFC3339))
	}
	atr := new(big.Rat)
	for k := len(w) - ATRPeriod; k < len(w); k++ {
		prev := priceRat(w[k-1].Mid.Close)
		hi, lo := priceRat(w[k].Mid.High), priceRat(w[k].Mid.Low)
		if prev.Cmp(hi) > 0 {
			hi = prev
		}
		if prev.Cmp(lo) < 0 {
			lo = prev
		}
		atr.Add(atr, new(big.Rat).Sub(hi, lo))
	}
	atr.Quo(atr, big.NewRat(ATRPeriod, 1))
	if atr.Sign() == 0 {
		return features{}, fmt.Errorf("ATR(%d) is zero", ATRPeriod)
	}
	sma := func(end int) *big.Rat { // mean of the SMAPeriod closes ending at w[end]
		sum := new(big.Rat)
		for k := end - SMAPeriod + 1; k <= end; k++ {
			sum.Add(sum, priceRat(w[k].Mid.Close))
		}
		return sum.Quo(sum, big.NewRat(SMAPeriod, 1))
	}
	slope := new(big.Rat).Sub(sma(len(w)-1), sma(len(w)-1-SlopeLag))
	slope.Quo(slope, atr)
	if !long {
		slope.Neg(slope)
	}
	spread := new(big.Rat).Sub(priceRat(last.Ask.Close), priceRat(last.Bid.Close))
	pct := new(big.Rat).Quo(atr, priceRat(last.Mid.Close))
	pct.Mul(pct, big.NewRat(100, 1))
	var next time.Time
	if d+1 < len(bars) {
		next = bars[d+1].Time
	}
	return features{decision: last.Time, cutoff: cutoff, first: w[0].Time, next: next,
		spreadATR: places(new(big.Rat).Quo(spread, atr)), atrPct: places(pct), slopeATR: places(slope)}, nil
}

// places writes r to eight decimal places, without trailing zeros.
func places(r *big.Rat) string { return trim(r.FloatString(8)) }

// groupBy splits trades into terciles of one feature, plus those without it.
func groupBy(name string, trades []EntryTrade, currency string) FeatureGroups {
	value := func(t EntryTrade) string {
		switch name {
		case FeatureSpreadATR:
			return t.SpreadATR
		case FeatureATRPct:
			return t.ATRPct
		}
		return t.SlopeATR
	}
	var vals []*big.Rat
	for _, t := range trades {
		if v := value(t); v != "" {
			vals = append(vals, rat(v))
		}
	}
	slices.SortFunc(vals, func(a, b *big.Rat) int { return a.Cmp(b) })
	fg := FeatureGroups{Feature: name, Cuts: []string{}}
	groupOf := func(string) string { return "all" }
	if n := len(vals); n >= 3 {
		c1, c2 := vals[(n+2)/3-1], vals[(2*n+2)/3-1] // nearest rank of 1/3 and 2/3
		fg.Cuts = []string{places(c1), places(c2)}
		groupOf = func(v string) string {
			r := rat(v)
			switch {
			case r.Cmp(c1) <= 0:
				return "low"
			case r.Cmp(c2) <= 0:
				return "mid"
			}
			return "high"
		}
	}
	members := map[string][]EntryTrade{}
	for _, t := range trades {
		g := "missing"
		if v := value(t); v != "" {
			g = groupOf(v)
		}
		members[g] = append(members[g], t)
	}
	totalLoss := new(big.Rat)
	for _, t := range trades {
		if t.Realized != nil {
			if r := rat(t.Realized.Amount); r != nil && r.Sign() < 0 {
				totalLoss.Add(totalLoss, r)
			}
		}
	}
	ranges := map[string]string{"all": "every trade with the feature", "missing": "trades without the feature"}
	if len(fg.Cuts) == 2 {
		ranges["low"] = "≤ " + fg.Cuts[0]
		ranges["mid"] = "> " + fg.Cuts[0] + " and ≤ " + fg.Cuts[1]
		ranges["high"] = "> " + fg.Cuts[1]
	}
	for _, g := range []string{"low", "mid", "high", "all", "missing"} {
		ts, ok := members[g]
		if !ok {
			continue
		}
		fg.Groups = append(fg.Groups, summariseEntries(g, ranges[g], ts, len(trades), totalLoss, currency))
	}
	return fg
}

func summariseEntries(group, rng string, ts []EntryTrade, total int, totalLoss *big.Rat, currency string) EntryGroup {
	g := EntryGroup{Group: group, Range: rng, Trades: len(ts)}
	sum, loss := new(big.Rat), new(big.Rat)
	for _, t := range ts {
		r := new(big.Rat)
		if t.Realized != nil {
			if x := rat(t.Realized.Amount); x != nil {
				r = x
			}
		}
		sum.Add(sum, r)
		switch r.Sign() {
		case 1:
			g.Wins++
		case -1:
			g.Losses++
			loss.Add(loss, r)
		default:
			g.BreakEven++
		}
	}
	g.Realized = wfa.Money{Amount: ratString(sum), Currency: currency}
	g.LossAmount = wfa.Money{Amount: ratString(loss), Currency: currency}
	g.Mean = trim(new(big.Rat).Quo(sum, big.NewRat(int64(len(ts)), 1)).FloatString(8))
	g.TradeShare = places(big.NewRat(int64(len(ts)), int64(total)))
	g.LossShare = "0"
	if totalLoss.Sign() != 0 {
		g.LossShare = places(new(big.Rat).Quo(loss, totalLoss))
	}
	return g
}
