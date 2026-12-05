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

// RiskVersion is the risk audit's output format. Change it when a field changes
// meaning or is removed.
const RiskVersion = 1

// RiskMultipleBasis says what a risk multiple is.
const RiskMultipleBasis = "realized P&L ÷ Trader's planned risk, in the account currency; realized P&L is Trader's " +
	"journaled figure, or where Trader journaled none, the ledger's from the recorded fills (realized_source)"

// RealizedMixed is the realized_source of a trade whose exits' P&L came from
// both Trader and the fills.
const RealizedMixed = "mixed"

// Risk is how each run's risk was planned and what it turned into, from the
// archived journals alone. Every figure is Trader's recorded value, a count, a
// ratio of recorded values, or a distance between two recorded prices, except
// realized P&L that Trader did not journal: that is the ledger's, from the
// recorded fills, labelled by realized_source and reconciled with Trader's
// total. Nothing recomputes sizing or margin. See
// docs/portfolio.md#risk-and-exposure.
type Risk struct {
	Version       int                `json:"risk_version"`
	LedgerVersion int                `json:"ledger_version"`
	Experiment    string             `json:"experiment"`
	Package       string             `json:"package"`
	Instrument    string             `json:"instrument"`
	Interval      string             `json:"interval"`
	Evidence      portfolio.Evidence `json:"evidence"`
	MultipleBasis string             `json:"risk_multiple_basis"`
	Problems      []string           `json:"problems,omitempty"`
	Runs          []RunRisk          `json:"runs"`
}

// RunRisk is one run's audit. A run whose ledger does not reconcile with
// Trader is not analysed.
type RunRisk struct {
	RunID    string     `json:"run_id"`
	Phase    wfa.Phase  `json:"phase"`
	Params   wfa.Params `json:"params"`
	Window   wfa.Window `json:"window"`
	Analysed bool       `json:"analysed"`
	Issues   []string   `json:"issues,omitempty"`

	AccountCurrency string `json:"account_currency,omitempty"`
	// Settings is the risk and execution settings Trader recorded in run.json,
	// verbatim; absent when the run records none.
	Settings json.RawMessage `json:"settings,omitempty"`

	// Trades are the closed trades; OpenAtEnd counts positions still open at
	// the end, which have no realized result.
	Trades    []TradeRisk `json:"trades"`
	OpenAtEnd int         `json:"open_at_end"`

	Sizing        []LimitCount     `json:"sizing"`         // entry orders by binding limit
	Rejections    []RejectionCount `json:"rejections"`     // rejected orders by action and reason
	RiskMultiples []MultipleGroup  `json:"risk_multiples"` // all trades, then by exit cause
	Excess        ExcessLosses     `json:"excess_loss"`
	Account       *AccountRisk     `json:"account,omitempty"`
	// Unavailable names figures the archive does not record, with the reason;
	// they are never reported as zero.
	Unavailable []Unavailable `json:"unavailable,omitempty"`
	// Sources counts the trades by where their realized P&L came from (see
	// TradeRisk.RealizedSource).
	Sources RealizedSources `json:"realized_sources"`
	// Notes disclose figures that are not Trader's own records, such as
	// realized P&L from the fills.
	Notes []string `json:"notes,omitempty"`
}

// RealizedSources counts closed trades by the source of their realized P&L.
type RealizedSources struct {
	Trader int `json:"trader"`
	Fills  int `json:"fills"`
	Mixed  int `json:"mixed"`
}

// TradeRisk is one closed trade's planned and realized risk. A field the
// journal does not record is absent.
type TradeRisk struct {
	Entry      string    `json:"entry"` // the open fill's order id
	Instrument string    `json:"instrument"`
	Side       string    `json:"side"`
	EntryTime  time.Time `json:"entry_time"`
	ExitCause  string    `json:"exit_cause"`
	// ReferencePrice is the strategy's price on the requested line, and
	// StopLoss the stop it requested; the distances are from the stop to the
	// reference and to the entry fill.
	ReferencePrice    string `json:"reference_price,omitempty"`
	StopLoss          string `json:"stop_loss,omitempty"`
	EntryPrice        string `json:"entry_price"`
	StopFromReference string `json:"stop_from_reference,omitempty"`
	StopFromFill      string `json:"stop_from_fill,omitempty"`
	// Sizing, from the sized line.
	Units        string     `json:"units"`
	BindingLimit string     `json:"binding_limit,omitempty"`
	EntryBuffer  string     `json:"entry_buffer,omitempty"`
	PriceBound   string     `json:"price_bound,omitempty"`
	PlannedRisk  *wfa.Money `json:"planned_risk,omitempty"`
	RiskAtBound  *wfa.Money `json:"risk_at_bound,omitempty"`
	RiskAtFill   *wfa.Money `json:"risk_at_fill,omitempty"` // from the open fill
	Realized     *wfa.Money `json:"realized,omitempty"`
	// RealizedSource is where Realized came from: trader (journaled on every
	// exit), fills (the ledger's side-adjusted price change × units from the
	// recorded fills, on every exit, where Trader journaled none), or mixed
	// (exits of each kind).
	RealizedSource string `json:"realized_source,omitempty"`
	// RiskMultiple is Realized ÷ PlannedRisk, to four places.
	RiskMultiple string `json:"risk_multiple,omitempty"`
	// ExcessLoss is the sum of the exits' recorded excess_loss: how much more
	// than planned the trade lost. Absent when none was recorded.
	ExcessLoss *wfa.Money `json:"excess_loss,omitempty"`

	// multiple is the exact risk multiple, which the distributions and the
	// count below −1 use; RiskMultiple is only its display.
	multiple *big.Rat
}

// LimitNotRecorded is the binding limit of an order whose sized line has none.
const LimitNotRecorded = "not recorded"

// LimitCount is the entry orders under one binding limit, as Trader recorded
// it when sizing, or on a rejection before sizing, and how they ended.
type LimitCount struct {
	Limit    string `json:"binding_limit"` // LimitNotRecorded when the sized line has none
	Orders   int    `json:"orders"`
	Filled   int    `json:"filled"`
	Rejected int    `json:"rejected"`
	Other    int    `json:"other"` // cancelled, or still waiting at the end
}

// RejectionCount is the orders Trader rejected with one reason. Reason is the
// text before the first colon; Example is the first full reason.
type RejectionCount struct {
	Action  string `json:"action"`
	Reason  string `json:"reason"`
	Count   int    `json:"count"`
	Example string `json:"example"`
}

// MultipleGroup is the distribution of risk multiples over a group of trades
// with a planned risk recorded. Percentiles are nearest-rank, to four places.
type MultipleGroup struct {
	By    string `json:"by"` // all or exit_cause
	Key   string `json:"key"`
	N     int    `json:"n"`
	Min   string `json:"min"`
	P10   string `json:"p10"`
	P25   string `json:"p25"`
	P50   string `json:"p50"`
	P75   string `json:"p75"`
	P90   string `json:"p90"`
	Max   string `json:"max"`
	Mean  string `json:"mean"`
	Below int    `json:"below_minus_one"` // trades that lost more than planned
}

// ExcessLosses is how often, and by how much, losses exceeded plan, over the
// trades whose journal records planned risk (Trader records excess_loss only
// when it records planned risk).
type ExcessLosses struct {
	Trades     int        `json:"trades"` // with planned risk recorded
	Losses     int        `json:"losses"`
	WithExcess int        `json:"with_excess"`
	Share      string     `json:"share_of_losses_pct,omitempty"`
	Total      *wfa.Money `json:"total,omitempty"`
	Largest    *wfa.Money `json:"largest,omitempty"`
	LargestOf  string     `json:"largest_of,omitempty"` // the trade's entry order id
}

// AccountRisk is the gap between balance and equity over the run, from
// Trader's reconciled account journal: unrealized is equity less balance at
// each frame, as Trader recorded it. Frames are the observations after the
// initial balance. The open-position figures are present only when every frame
// records its open count; OpenMissing counts the frames that do not.
type AccountRisk struct {
	Source      string     `json:"source"`
	Frames      int        `json:"frames"`
	FramesOpen  *int       `json:"frames_with_open_positions,omitempty"`
	WorstOpen   *Mark      `json:"largest_unrealized_loss,omitempty"`
	BestOpen    *Mark      `json:"largest_unrealized_gain,omitempty"`
	MaxOpen     *int       `json:"max_open_positions,omitempty"`
	MaxOpenAt   *time.Time `json:"max_open_positions_at,omitempty"`
	OpenMissing int        `json:"frames_without_open_count,omitempty"`
}

// Mark is one frame's unrealized P&L, and as a percentage of that frame's
// balance.
type Mark struct {
	Time       time.Time `json:"time"`
	Unrealized wfa.Money `json:"unrealized"`
	Balance    wfa.Money `json:"balance"`
	PctBalance string    `json:"pct_of_balance"`
}

// Unavailable is a figure the archive cannot give, and why.
type Unavailable struct {
	Figure string `json:"figure"`
	Reason string `json:"reason"`
}

// NoMarginFigure is why margin and exposure are unavailable from these
// archives.
const NoMarginFigure = "Trader's account journal records balance, unrealized, equity and open positions per frame, " +
	"and no margin or exposure figure"

// BuildRisk audits experiment id's out-of-sample runs, or the runs named in
// runIDs.
func BuildRisk(repo *portfolio.Repo, id string, runIDs ...string) (Risk, error) {
	e, err := repo.Experiment(id)
	if err != nil {
		return Risk{}, err
	}
	l, err := buildSelected(repo, e, runIDs)
	if err != nil {
		return Risk{}, err
	}
	x := Risk{Version: RiskVersion, LedgerVersion: l.Version, Experiment: l.Experiment, Package: l.Package,
		Instrument: l.Instrument, Interval: l.Interval, Evidence: l.Evidence, MultipleBasis: RiskMultipleBasis,
		Problems: l.Problems, Runs: []RunRisk{}}
	for _, run := range l.Runs {
		var settings json.RawMessage
		for _, pr := range e.Runs {
			if pr.RunID == run.RunID && pr.RunID != "" && pr.Record != nil {
				settings = recordedSettings(pr.Record.Result)
			}
		}
		var curve []wfa.EquityPoint
		var cerr error
		if run.Reconciled {
			curve, cerr = repo.ReconcileRun(e, run.RunID)
		}
		x.Runs = append(x.Runs, AuditRisk(run, settings, curve, cerr))
	}
	return x, nil
}

// recordedSettings is the settings object of Trader's run result, nil when
// it records none.
func recordedSettings(result json.RawMessage) json.RawMessage {
	var r struct {
		Settings json.RawMessage `json:"settings"`
	}
	if json.Unmarshal(result, &r) != nil {
		return nil
	}
	if t := bytes.TrimSpace(r.Settings); len(t) == 0 || string(t) == "null" {
		return nil
	}
	return r.Settings
}

// RiskVerdict is nil when there are runs and every one was analysed.
func RiskVerdict(x Risk) error {
	bad := 0
	for _, r := range x.Runs {
		if !r.Analysed {
			bad++
		}
	}
	switch {
	case len(x.Runs) == 0:
		return fmt.Errorf("ledger: %s: no runs analysed (evidence %s)", x.Experiment, x.Evidence)
	case bad > 0:
		return fmt.Errorf("ledger: %s: %d of %d runs not analysed", x.Experiment, bad, len(x.Runs))
	}
	return nil
}

// AuditRisk audits one run from its ledger, the settings Trader recorded, and
// its account journal's equity series (curveErr is why it could not be read).
func AuditRisk(run Run, settings json.RawMessage, curve []wfa.EquityPoint, curveErr error) RunRisk {
	rr := RunRisk{RunID: run.RunID, Phase: run.Phase, Params: run.Params, Window: run.Window,
		AccountCurrency: run.AccountCurrency, Settings: settings, Trades: []TradeRisk{},
		Sizing: []LimitCount{}, Rejections: []RejectionCount{}, RiskMultiples: []MultipleGroup{}}
	if !run.Reconciled {
		rr.Issues = append([]string{"the run's ledger does not reconcile with Trader; not analysed"}, run.Issues...)
		for _, c := range run.Reconciliation {
			if !c.OK {
				rr.Issues = append(rr.Issues, fmt.Sprintf("%s: Trader %s, ledger %s", c.Name, c.Trader, c.Ledger))
			}
		}
		return rr
	}
	rr.Analysed = true
	rr.OpenAtEnd = len(run.Open)
	if settings == nil {
		rr.unavailable("settings", "run.json records no settings")
	}
	for _, t := range run.Trades {
		tr := tradeRisk(t)
		switch tr.RealizedSource {
		case PnLFromTrader:
			rr.Sources.Trader++
		case PnLFromFills:
			rr.Sources.Fills++
		case RealizedMixed:
			rr.Sources.Mixed++
		}
		rr.Trades = append(rr.Trades, tr)
	}
	if s := rr.Sources; s.Fills+s.Mixed > 0 {
		rr.Notes = append(rr.Notes, fmt.Sprintf("realized P&L of %d trades is Trader's journaled figure, %d the ledger's "+
			"from the recorded fills (the side-adjusted price change × units, in a market quoted in the account currency) "+
			"where Trader journaled none, and %d mixed, with exits of each kind; the risk multiples use these figures, "+
			"and the run's realized total, all of them included, reconciles with Trader's", s.Trader, s.Fills, s.Mixed))
	}
	rr.sizing(run.orders)
	rr.rejections(run.orders)
	rr.multiples()
	rr.excess()
	rr.missing()
	rr.unavailable("margin and exposure", NoMarginFigure)
	if curveErr != nil || curve == nil {
		reason := "no account journal"
		if curveErr != nil {
			reason = curveErr.Error()
		}
		rr.unavailable("balance against equity, and open positions", reason)
	} else {
		rr.Account = accountRisk(curve)
		if a := rr.Account; a.OpenMissing > 0 {
			rr.unavailable("open positions", fmt.Sprintf("the account journal records the open count in %d of %d frames",
				a.Frames-a.OpenMissing, a.Frames))
		}
	}
	return rr
}

func (rr *RunRisk) unavailable(figure, reason string) {
	rr.Unavailable = append(rr.Unavailable, Unavailable{Figure: figure, Reason: reason})
}

func tradeRisk(t Trade) TradeRisk {
	tr := TradeRisk{Entry: t.Entry.ID, Instrument: t.Instrument, Side: t.Side, EntryTime: t.Entry.Time,
		ExitCause: t.ExitCause, EntryPrice: t.Entry.Price, Units: t.Units, Realized: t.Realized}
	if t.Realized != nil {
		tr.RealizedSource = realizedSource(t.Exits)
	}
	if o := t.entry; o != nil {
		tr.ReferencePrice, tr.StopLoss = canonical(o.reference), canonical(o.stopLoss)
		tr.BindingLimit, tr.EntryBuffer, tr.PriceBound = o.limit, canonical(o.buffer), canonical(o.bound)
		tr.PlannedRisk, tr.RiskAtBound, tr.RiskAtFill = o.planned, o.atBound, o.atFill
		stop := rat(o.stopLoss)
		tr.StopFromReference = distance(stop, rat(o.reference))
		tr.StopFromFill = distance(stop, rat(t.Entry.Price))
	}
	if m := multiple(t.Realized, tr.PlannedRisk); m != nil {
		tr.multiple, tr.RiskMultiple = m, trim(m.FloatString(4))
	}
	var total *big.Rat
	var cur string
	for _, x := range t.Exits {
		if x.excess == nil {
			continue
		}
		if a := rat(x.excess.Amount); a != nil {
			if total == nil {
				total = new(big.Rat)
			}
			total.Add(total, a)
			cur = x.excess.Currency
		}
	}
	if total != nil {
		tr.ExcessLoss = &wfa.Money{Amount: ratString(total), Currency: cur}
	}
	return tr
}

// realizedSource is where the exits' P&L came from: one source, or mixed.
func realizedSource(exits []Fill) string {
	src := ""
	for _, x := range exits {
		switch {
		case src == "":
			src = x.Source
		case x.Source != src:
			return RealizedMixed
		}
	}
	return src
}

// distance is |a − b|, empty when either is unknown.
func distance(a, b *big.Rat) string {
	if a == nil || b == nil {
		return ""
	}
	return ratString(new(big.Rat).Abs(new(big.Rat).Sub(a, b)))
}

// multiple is realized ÷ planned, nil unless both are recorded in one currency
// and planned is positive.
func multiple(realized, planned *wfa.Money) *big.Rat {
	if realized == nil || planned == nil || realized.Currency != planned.Currency {
		return nil
	}
	r, p := rat(realized.Amount), rat(planned.Amount)
	if r == nil || p == nil || p.Sign() <= 0 {
		return nil
	}
	return new(big.Rat).Quo(r, p)
}

func (rr *RunRisk) sizing(orders []*orderLog) {
	by := map[string]*LimitCount{}
	var keys []string
	for _, o := range orders {
		// An entry Trader sized, or rejected before sizing with the limit that
		// left no room (margin, gross leverage, aggregate risk).
		if o.action != "open" || !o.sized && (o.state != "rejected" || o.limit == "") {
			continue
		}
		k := o.limit
		if k == "" {
			k = LimitNotRecorded
		}
		c := by[k]
		if c == nil {
			c = &LimitCount{Limit: k}
			by[k] = c
			keys = append(keys, k)
		}
		c.Orders++
		switch o.state {
		case "filled":
			c.Filled++
		case "rejected":
			c.Rejected++
		default:
			c.Other++
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		rr.Sizing = append(rr.Sizing, *by[k])
	}
}

func (rr *RunRisk) rejections(orders []*orderLog) {
	by := map[[2]string]*RejectionCount{}
	var keys [][2]string
	for _, o := range orders {
		if o.state != "rejected" {
			continue
		}
		reason, _, _ := strings.Cut(o.reason, ": ")
		k := [2]string{o.action, reason}
		c := by[k]
		if c == nil {
			c = &RejectionCount{Action: o.action, Reason: reason, Example: o.reason}
			by[k] = c
			keys = append(keys, k)
		}
		c.Count++
	}
	slices.SortFunc(keys, func(a, b [2]string) int {
		if c := strings.Compare(a[0], b[0]); c != 0 {
			return c
		}
		return strings.Compare(a[1], b[1])
	})
	for _, k := range keys {
		rr.Rejections = append(rr.Rejections, *by[k])
	}
}

func (rr *RunRisk) multiples() {
	all := []*big.Rat{}
	byCause := map[string][]*big.Rat{}
	for _, t := range rr.Trades {
		m := t.multiple
		if m == nil {
			continue
		}
		all = append(all, m)
		byCause[t.ExitCause] = append(byCause[t.ExitCause], m)
	}
	if len(all) == 0 {
		return
	}
	rr.RiskMultiples = append(rr.RiskMultiples, multipleGroup("all", "all", all))
	for _, k := range slices.Sorted(maps.Keys(byCause)) {
		rr.RiskMultiples = append(rr.RiskMultiples, multipleGroup("exit_cause", k, byCause[k]))
	}
}

func multipleGroup(by, key string, xs []*big.Rat) MultipleGroup {
	s := slices.Clone(xs)
	slices.SortFunc(s, func(a, b *big.Rat) int { return a.Cmp(b) })
	n := len(s)
	at := func(p int) string { return trim(s[rank(p, n)].FloatString(4)) }
	sum, minusOne := new(big.Rat), big.NewRat(-1, 1)
	g := MultipleGroup{By: by, Key: key, N: n, Min: trim(s[0].FloatString(4)), P10: at(10), P25: at(25), P50: at(50),
		P75: at(75), P90: at(90), Max: trim(s[n-1].FloatString(4))}
	for _, x := range s {
		sum.Add(sum, x)
		if x.Cmp(minusOne) < 0 {
			g.Below++
		}
	}
	g.Mean = trim(sum.Quo(sum, big.NewRat(int64(n), 1)).FloatString(4))
	return g
}

func (rr *RunRisk) excess() {
	var total, largest *big.Rat
	cur := ""
	for _, t := range rr.Trades {
		if t.PlannedRisk == nil {
			continue
		}
		rr.Excess.Trades++
		if r := rat(amountOf(t.Realized)); r != nil && r.Sign() < 0 {
			rr.Excess.Losses++
		}
		if t.ExcessLoss == nil {
			continue
		}
		a := rat(t.ExcessLoss.Amount)
		if a == nil {
			continue
		}
		rr.Excess.WithExcess++
		if total == nil {
			total = new(big.Rat)
		}
		total.Add(total, a)
		cur = t.ExcessLoss.Currency
		if largest == nil || a.Cmp(largest) > 0 {
			largest, rr.Excess.LargestOf = a, t.Entry
		}
	}
	if total != nil {
		rr.Excess.Total = &wfa.Money{Amount: ratString(total), Currency: cur}
		rr.Excess.Largest = &wfa.Money{Amount: ratString(largest), Currency: cur}
	}
	if rr.Excess.Losses > 0 {
		rr.Excess.Share, _ = wfa.PercentOf(fmt.Sprint(rr.Excess.WithExcess), fmt.Sprint(rr.Excess.Losses))
	}
}

func amountOf(m *wfa.Money) string {
	if m == nil {
		return ""
	}
	return m.Amount
}

// missing reports the per-trade figures the run's journal lacks, with the
// Trader change that added them.
func (rr *RunRisk) missing() {
	n := len(rr.Trades)
	count := func(has func(TradeRisk) bool) int {
		k := 0
		for _, t := range rr.Trades {
			if !has(t) {
				k++
			}
		}
		return k
	}
	report := func(figure, why string, has func(TradeRisk) bool) {
		if k := count(has); k > 0 {
			rr.unavailable(figure, fmt.Sprintf("not journaled for %d of %d trades%s", k, n, why))
		}
	}
	report("stop loss and its distances", "", func(t TradeRisk) bool { return t.StopLoss != "" })
	report("binding limit", " (journals before Trader #749)", func(t TradeRisk) bool { return t.BindingLimit != "" })
	report("planned risk, risk multiple and excess loss", " (journals before Trader #749)",
		func(t TradeRisk) bool { return t.PlannedRisk != nil })
	report("risk at fill", " (journals before Trader #749)", func(t TradeRisk) bool { return t.RiskAtFill != nil })
	report("price bound and risk at the bound", " (journals before Trader #746)", func(t TradeRisk) bool { return t.RiskAtBound != nil })
}

// accountRisk reads the reconciled equity series.
func accountRisk(curve []wfa.EquityPoint) *AccountRisk {
	a := &AccountRisk{Source: "Trader account journal (" + portfolio.AccountFile + ")"}
	var worst, best *big.Rat
	framesOpen, maxOpen := 0, -1
	for _, p := range curve {
		if p.Kind == "initial" {
			continue
		}
		a.Frames++
		if u := rat(p.Unrealized.Amount); u != nil {
			if u.Sign() < 0 && (worst == nil || u.Cmp(worst) < 0) {
				worst, a.WorstOpen = u, mark(p)
			}
			if u.Sign() > 0 && (best == nil || u.Cmp(best) > 0) {
				best, a.BestOpen = u, mark(p)
			}
		}
		if p.Open == nil {
			a.OpenMissing++
			continue
		}
		if *p.Open > 0 {
			framesOpen++
		}
		if *p.Open > maxOpen {
			maxOpen = *p.Open
			at := p.Time
			a.MaxOpenAt = &at
		}
	}
	if a.OpenMissing == 0 && a.Frames > 0 {
		a.FramesOpen, a.MaxOpen = &framesOpen, &maxOpen
	} else {
		a.MaxOpenAt = nil
	}
	return a
}

func mark(p wfa.EquityPoint) *Mark {
	m := &Mark{Time: p.Time, Unrealized: p.Unrealized, Balance: p.Balance}
	m.PctBalance, _ = wfa.PercentOf(p.Unrealized.Amount, p.Balance.Amount)
	return m
}
