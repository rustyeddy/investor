// Package ledger assembles the trades of archived Trader runs from their
// recorded fills, and reconciles them with Trader's own results. It reads only
// verified Portfolio evidence and never infers a fill: what the journal does not
// record is reported as missing, and what it records ambiguously is reported,
// not guessed. See docs/portfolio.md#trade-ledger.
package ledger

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/rustyeddy/trader/num"

	"github.com/rustyeddy/investor/internal/portfolio"
	"github.com/rustyeddy/investor/internal/wfa"
)

// Version is the ledger's output format. Change it when a field changes meaning
// or is removed.
const Version = 1

// Ways a close was matched to its open.
const (
	PairedByOpenOrder  = "open_order" // the close's fill names the open it closed
	PairedByInstrument = "instrument" // no open_order recorded; the only open position on the instrument
)

// Sources of a realized P&L.
const (
	PnLFromTrader = "trader" // the close's fill records it, in the account currency
	PnLFromFills  = "fills"  // (exit - entry) × units × side, from the recorded fills, when quote and account currency agree
)

// Exit causes, as Trader names them; Mixed is a trade whose partial exits had
// different causes.
const Mixed = "mixed"

// Ledger is the trades of an experiment's runs, each run kept separate.
type Ledger struct {
	Version    int                `json:"ledger_version"`
	Experiment string             `json:"experiment"`
	Package    string             `json:"package"`
	Instrument string             `json:"instrument"`
	Interval   string             `json:"interval"`
	Evidence   portfolio.Evidence `json:"evidence"`
	// Problems are the package's: a package whose evidence is untrusted has no
	// runs assembled.
	Problems []string `json:"problems,omitempty"`
	Runs     []Run    `json:"runs"`
}

// Run is one Trader run's trades and how they reconcile with its result.
type Run struct {
	RunID           string             `json:"run_id"`
	Phase           wfa.Phase          `json:"phase"`
	Params          wfa.Params         `json:"params"`
	Window          wfa.Window         `json:"window"`
	Evidence        portfolio.Evidence `json:"evidence"`
	Status          string             `json:"status,omitempty"` // Trader's, from run.json
	AccountCurrency string             `json:"account_currency,omitempty"`
	Trades          []Trade            `json:"trades"`
	Open            []Position         `json:"open"`
	// Assembled is whether the run's journal was read; when it was not, Issues
	// say why and there are no trades or checks.
	Assembled bool `json:"assembled"`
	// Issues are missing, inconsistent or ambiguous evidence: a fill the ledger
	// could not place, or a run it could not read. Any issue fails the run.
	Issues []string `json:"issues,omitempty"`
	// Notes are disclosed inferences that do not fail the run, such as a quote
	// currency read from the instrument's name.
	Notes          []string `json:"notes,omitempty"`
	Reconciliation []Check  `json:"reconciliation"`
	Reconciled     bool     `json:"reconciled"` // assembled, every check passed and there are no issues
	// StopMoves counts the journal's stop changes.
	StopMoves StopMoves `json:"stop_moves"`

	// orders is every order's requested, sized and final lines, in order, for
	// the risk audit; not part of the ledger's output.
	orders []*orderLog
}

// StopMoves counts how a run's stops moved, as its journal records it: amends
// a strategy requested and what Trader did with them, and the moves of Trader's
// own trailing stops. A journal written before Trader supported amends records
// none, which reads the same as a run that made none.
type StopMoves struct {
	AmendsRequested int `json:"amends_requested"`
	AmendsApplied   int `json:"amends_applied"`
	AmendsRefused   int `json:"amends_refused"`
	Trailed         int `json:"trailed"` // a trailing stop moved ("trailed to …")
}

// Fill is one filled order as the journal records it.
type Fill struct {
	Seq        int       `json:"seq"`
	Order      int       `json:"order"`
	ID         string    `json:"id"`
	Time       time.Time `json:"time"`
	Units      string    `json:"units"`
	Price      string    `json:"price"`
	PriceBasis string    `json:"price_basis,omitempty"` // bid, ask, mid or trade, when recorded
	Spread     string    `json:"spread,omitempty"`      // the bar's opening spread, when recorded
	Cause      string    `json:"cause,omitempty"`       // a close's: strategy, stop loss, take profit, margin closeout
	// PnL is a close's realized profit or loss and Source where it came from;
	// nil when it is unknown.
	PnL    *wfa.Money `json:"pnl,omitempty"`
	Source string     `json:"pnl_source,omitempty"`

	// excess is a close's journaled excess_loss, for the risk audit; not part
	// of the ledger's output.
	excess *wfa.Money
}

// orderLog is what an order's journal lines record about its sizing and risk,
// as Trader wrote them: the requested line, the sized line, the open fill's
// risk_at_fill, and how the order ended.
type orderLog struct {
	order     int
	action    string // open or close, from the requested line
	reference string // the requested line's price: the strategy's reference
	stopLoss  string
	sized     bool
	units     string
	limit     string // binding_limit
	planned   *wfa.Money
	buffer    string // entry_buffer
	bound     string // price_bound
	atBound   *wfa.Money
	atFill    *wfa.Money // the open fill's risk_at_fill
	state     string     // the last of filled, rejected or cancelled
	reason    string     // a rejection's or cancellation's
}

// Trade is one position from its open to the close that ended it.
type Trade struct {
	Instrument string `json:"instrument"`
	Side       string `json:"side"` // long or short
	Units      string `json:"units"`
	Entry      Fill   `json:"entry"`
	Exits      []Fill `json:"exits"` // more than one for partial closes
	ExitCause  string `json:"exit_cause"`
	Pairing    string `json:"pairing"`
	// Request is the entry order's requested line, nil when the journal has none.
	Request *Request `json:"entry_request,omitempty"`
	// HoldSeconds is from the entry fill to the last exit fill, in simulated time.
	HoldSeconds int64 `json:"hold_seconds"`
	// Realized is the sum of the exits' P&L, nil when any is unknown.
	Realized *wfa.Money `json:"realized,omitempty"`
	// SpreadCost is half the recorded spread × units over every fill, in the
	// quote currency: an estimate of what crossing the spread cost against the
	// mid price. Nil when any fill has no spread recorded. Trader records no
	// commission or financing for these runs, so neither appears.
	SpreadCost *wfa.Money `json:"spread_cost,omitempty"`
	Flags      []string   `json:"flags,omitempty"`

	// entry is the entry order's journal lines and the open fill's risk, for
	// the risk audit; not part of the ledger's output.
	entry *orderLog
}

// Request is when and how an order was asked for. Trader stamps a strategy's
// order with the opening time of the bar it decided on; the decision itself is
// that bar's availability.
type Request struct {
	Time time.Time `json:"time"`
	Type string    `json:"type,omitempty"` // market, limit, stop, ...
}

// Position is a position still open at the end of the run, with any partial
// exits it had.
type Position struct {
	Instrument string     `json:"instrument"`
	Side       string     `json:"side"`
	Units      string     `json:"units"` // still open
	Entry      Fill       `json:"entry"`
	Exits      []Fill     `json:"exits,omitempty"`
	Pairing    string     `json:"pairing,omitempty"`
	Request    *Request   `json:"entry_request,omitempty"`
	Realized   *wfa.Money `json:"realized,omitempty"` // of the partial exits
	Flags      []string   `json:"flags,omitempty"`
}

// Check compares one figure of the ledger with Trader's result.
type Check struct {
	Name   string `json:"name"`
	Trader string `json:"trader"`
	Ledger string `json:"ledger"`
	OK     bool   `json:"ok"`
}

// Build assembles the ledger of experiment id, or of the runs named in runIDs,
// from the repository's verified evidence. It fails only when the experiment
// cannot be found; everything else is reported in the ledger.
func Build(repo *portfolio.Repo, id string, runIDs ...string) (Ledger, error) {
	e, err := repo.Experiment(id)
	if err != nil {
		return Ledger{}, err
	}
	return build(repo, e, runIDs)
}

// build is Build for a loaded experiment.
func build(repo *portfolio.Repo, e portfolio.Experiment, runIDs []string) (Ledger, error) {
	l := Ledger{Version: Version, Experiment: e.ID, Package: e.Path, Instrument: e.Instrument,
		Interval: e.Interval, Evidence: e.Evidence, Problems: slices.Clone(e.Problems), Runs: []Run{}}
	for _, pr := range e.Runs {
		for _, f := range pr.Files {
			if f.State != portfolio.Verified && f.State != portfolio.Absent {
				l.Problems = append(l.Problems, fmt.Sprintf("%s/%s/%s is %s", portfolio.RunsDir, pr.RunID, f.Name, fileState(pr, f.Name)))
			}
		}
	}
	for _, id := range runIDs {
		if !slices.ContainsFunc(e.Runs, func(r portfolio.Run) bool { return r.RunID == id && id != "" }) {
			return Ledger{}, fmt.Errorf("ledger: experiment %q has no run %q", e.ID, id)
		}
	}
	if e.Evidence == portfolio.Untrusted {
		return l, nil
	}
	for _, pr := range e.Runs {
		if len(runIDs) > 0 && !slices.Contains(runIDs, pr.RunID) {
			continue
		}
		l.Runs = append(l.Runs, buildRun(repo, e, pr))
	}
	return l, nil
}

// buildSelected is the ledger of the runs named in runIDs or, when none is
// named, of every out-of-sample attempt. An attempt that ended before Trader
// assigned a RunID is kept, not assembled, so a verdict fails rather than the
// attempt being left out.
func buildSelected(repo *portfolio.Repo, e portfolio.Experiment, runIDs []string) (Ledger, error) {
	if len(runIDs) > 0 {
		return build(repo, e, runIDs)
	}
	var unassigned []portfolio.Run
	for _, r := range e.Runs {
		switch {
		case r.Phase != wfa.PhaseTest:
		case r.RunID == "":
			unassigned = append(unassigned, r)
		default:
			runIDs = append(runIDs, r.RunID)
		}
	}
	if len(runIDs) == 0 && len(unassigned) == 0 {
		return Ledger{}, fmt.Errorf("ledger: experiment %q has no out-of-sample run", e.ID)
	}
	l, err := build(repo, e, runIDs)
	if err != nil {
		return Ledger{}, err
	}
	if len(runIDs) == 0 {
		l.Runs = []Run{} // build reads every run when none is named
	}
	for _, pr := range unassigned {
		l.Runs = append(l.Runs, buildRun(repo, e, pr))
	}
	return l, nil
}

// Verdict is nil when the ledger has runs and every one of them was assembled
// and reconciles, and otherwise says how many did not.
func Verdict(l Ledger) error {
	if len(l.Problems) > 0 && len(l.Runs) == 0 {
		return fmt.Errorf("ledger: %s: evidence is %s; no runs assembled", l.Experiment, l.Evidence)
	}
	if len(l.Runs) == 0 {
		return fmt.Errorf("ledger: %s: no runs", l.Experiment)
	}
	bad := 0
	for _, r := range l.Runs {
		if !r.Reconciled {
			bad++
		}
	}
	if bad > 0 {
		return fmt.Errorf("ledger: %s: %d of %d runs not assembled or not reconciled", l.Experiment, bad, len(l.Runs))
	}
	return nil
}

func buildRun(repo *portfolio.Repo, e portfolio.Experiment, pr portfolio.Run) Run {
	run := Run{RunID: pr.RunID, Phase: pr.Phase, Params: pr.Params, Window: pr.Window, Evidence: pr.Evidence,
		Trades: []Trade{}, Open: []Position{}, Reconciliation: []Check{}}
	if pr.Record != nil {
		run.Status = pr.Record.Status
	}
	switch {
	case pr.RunID == "":
		run.Issues = append(run.Issues, "no Trader RunID: "+pr.Detail)
		return run
	case pr.Record == nil:
		run.Issues = append(run.Issues, portfolio.RunFile+" is not verified: "+fileState(pr, portfolio.RunFile))
		return run
	}
	f, err := repo.OpenRunArtifact(e, pr.RunID, portfolio.EventsFile)
	if err != nil {
		run.Issues = append(run.Issues, err.Error())
		return run
	}
	defer f.Close()
	assembled := Assemble(f, pr.Record.Result)
	assembled.RunID, assembled.Phase, assembled.Params, assembled.Window = run.RunID, run.Phase, run.Params, run.Window
	assembled.Evidence, assembled.Status = run.Evidence, run.Status
	if !assembled.Assembled {
		assembled.Trades, assembled.Open = []Trade{}, []Position{}
	}
	return assembled
}

func fileState(pr portfolio.Run, name string) string {
	for _, f := range pr.Files {
		if f.Name == name {
			if f.Detail != "" {
				return string(f.State) + " (" + f.Detail + ")"
			}
			return string(f.State)
		}
	}
	return "unknown"
}

// result is the part of Trader's run result the ledger reconciles against.
type result struct {
	wfa.Summary
	BreakEven int `json:"break_even"`
	Open      []struct {
		Instrument string `json:"instrument"`
		Direction  string `json:"direction"`
		Units      string `json:"units"`
		EntryPrice string `json:"entry_price"`
	} `json:"open"`
	Settings struct {
		Instruments []struct {
			Instrument    string `json:"instrument"`
			QuoteCurrency string `json:"quote_currency"`
		} `json:"instruments"`
	} `json:"settings"`
}

// resultFields are the result fields reconciliation needs. Trader writes every
// one of them; only open may be null, for no open positions.
var resultFields = []string{"initial_balance", "trades", "wins", "losses", "break_even", "realized", "open"}

// missingResultFields names the fields of a run's result that are absent, or
// null where null is not an empty value, so a decoded zero is never taken as
// Trader's figure.
func missingResultFields(raw json.RawMessage) []string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return []string{"an object"}
	}
	var missing []string
	for _, k := range resultFields {
		v, ok := fields[k]
		if !ok || (k != "open" && string(v) == "null") {
			missing = append(missing, k)
		}
	}
	return missing
}

// line is one line of Trader's events journal; fields the ledger does not use
// are ignored, so older and newer journals both read.
type line struct {
	Seq        int        `json:"seq"`
	Time       time.Time  `json:"time"`
	Order      int        `json:"order"`
	ID         string     `json:"id"`
	State      string     `json:"state"`
	Instrument string     `json:"instrument"`
	Action     string     `json:"action"`
	Type       string     `json:"type"`
	Reason     string     `json:"reason"`
	Direction  string     `json:"direction"`
	Cause      string     `json:"cause"`
	Units      string     `json:"units"`
	FillPrice  string     `json:"fill_price"`
	PriceBasis string     `json:"price_basis"`
	Spread     string     `json:"spread"`
	OpenOrder  string     `json:"open_order"`
	PnL        *wfa.Money `json:"pnl"`

	// Sizing and risk, read only for the risk audit.
	Price        string     `json:"price"`
	StopLoss     string     `json:"stop_loss"`
	BindingLimit string     `json:"binding_limit"`
	PlannedRisk  *wfa.Money `json:"planned_risk"`
	EntryBuffer  string     `json:"entry_buffer"`
	PriceBound   string     `json:"price_bound"`
	RiskAtBound  *wfa.Money `json:"risk_at_bound"`
	RiskAtFill   *wfa.Money `json:"risk_at_fill"`
	ExcessLoss   *wfa.Money `json:"excess_loss"`
}

// open is a position being assembled.
type open struct {
	trade     Trade
	remaining num.Quantity
	entryPx   num.Price
	quote     num.Currency // the quote currency, when known
	costKnown bool
	cost      num.Money
}

// assembler holds one run's state while its journal is read.
type assembler struct {
	run      Run
	res      result
	account  num.Currency
	quotes   map[string]string // instrument -> quote currency, from the run's settings
	requests map[int]Request   // order ordinal -> its requested line
	orders   map[int]*orderLog // order ordinal -> its sizing and risk lines
	inferred map[string]bool   // instruments whose quote currency was read from their name
	open     []*open           // in the order they opened
	half     num.Rate
	closes   int
	wins     int
	losses   int
	even     int
	realized num.Money
	unknown  int // closes whose P&L is unknown
}

// Assemble reads one run's events journal and pairs its fills into trades, then
// reconciles them with resultJSON, Trader's result from run.json.
func Assemble(events io.Reader, resultJSON json.RawMessage) Run {
	a := &assembler{run: Run{Trades: []Trade{}, Open: []Position{}, Reconciliation: []Check{}},
		quotes: map[string]string{}, inferred: map[string]bool{}, requests: map[int]Request{}, orders: map[int]*orderLog{}}
	a.half, _ = num.ParseRate("0.5")
	if err := json.Unmarshal(resultJSON, &a.res); err != nil || len(resultJSON) == 0 {
		a.issue("run.json has no readable result: %v", err)
		return a.finish(false)
	}
	if missing := missingResultFields(resultJSON); len(missing) > 0 {
		a.issue("run.json result lacks %s: nothing to reconcile with", strings.Join(missing, ", "))
		return a.finish(false)
	}
	cur, err := num.ParseCurrency(a.res.InitialBalance.Currency)
	if err != nil {
		a.issue("run.json result has no account currency: %v", err)
		return a.finish(false)
	}
	a.account, a.run.AccountCurrency = cur, cur.String()
	a.realized, _ = num.ParseMoney("0", cur)
	for _, in := range a.res.Settings.Instruments {
		if in.QuoteCurrency != "" {
			a.quotes[in.Instrument] = in.QuoteCurrency
		}
	}

	scan := bufio.NewScanner(events)
	scan.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var last line
	for n := 1; scan.Scan(); n++ {
		if len(strings.TrimSpace(scan.Text())) == 0 {
			continue
		}
		var l line
		if err := json.Unmarshal(scan.Bytes(), &l); err != nil {
			a.issue("%s line %d does not parse: %v", portfolio.EventsFile, n, err)
			continue
		}
		if n > 1 && (l.Seq <= last.Seq || l.Time.Before(last.Time)) {
			a.issue("%s line %d (seq %d, %s) is out of order after seq %d, %s", portfolio.EventsFile, n,
				l.Seq, l.Time.Format(time.RFC3339), last.Seq, last.Time.Format(time.RFC3339))
		}
		last = l
		a.stopMove(l)
		a.logOrder(l)
		if l.State == "requested" && l.Order != 0 {
			a.requests[l.Order] = Request{Time: l.Time, Type: l.Type}
		}
		if l.State == "filled" {
			a.fill(l)
		}
	}
	if err := scan.Err(); err != nil {
		a.issue("%s: %v", portfolio.EventsFile, err)
	}
	for _, o := range a.open {
		a.run.Open = append(a.run.Open, Position{Instrument: o.trade.Instrument, Side: o.trade.Side,
			Units: o.remaining.String(), Entry: o.trade.Entry, Exits: o.trade.Exits, Pairing: o.trade.Pairing, Request: o.trade.Request,
			Realized: sumPnL(o.trade.Exits, a.account), Flags: o.trade.Flags})
	}
	return a.finish(true)
}

// logOrder keeps what l records about its order's sizing and risk. An order is
// known from its requested line; lines of an order never requested are not
// logged (the ledger reports fills it cannot place on its own).
func (a *assembler) logOrder(l line) {
	if l.Order == 0 {
		return
	}
	o := a.orders[l.Order]
	switch {
	case l.State == "requested" && o == nil:
		o = &orderLog{order: l.Order, action: l.Action, reference: l.Price, stopLoss: l.StopLoss}
		a.orders[l.Order] = o
		a.run.orders = append(a.run.orders, o)
	case o == nil:
	case l.State == "sized":
		o.sized, o.units, o.limit, o.planned = true, l.Units, l.BindingLimit, l.PlannedRisk
		o.buffer, o.bound, o.atBound = l.EntryBuffer, l.PriceBound, l.RiskAtBound
	case l.State == "filled":
		o.state = l.State
		if l.Action == "open" {
			o.atFill = l.RiskAtFill
		}
	case l.State == "rejected" || l.State == "cancelled":
		o.state, o.reason = l.State, l.Reason
		if l.BindingLimit != "" && o.limit == "" {
			o.limit = l.BindingLimit
		}
	}
}

// stopMove counts l when it records an amend or a trailing stop's move.
func (a *assembler) stopMove(l line) {
	m := &a.run.StopMoves
	switch {
	case l.Action == "amend" && l.State == "requested":
		m.AmendsRequested++
	case l.Action == "amend" && l.State == "filled":
		m.AmendsApplied++
	case l.Action == "amend" && l.State == "rejected":
		m.AmendsRefused++
	case l.State == "submitted" && strings.HasPrefix(l.Reason, "trailed to "):
		m.Trailed++
	}
}

func (a *assembler) issue(format string, args ...any) {
	a.run.Issues = append(a.run.Issues, fmt.Sprintf(format, args...))
}

func (a *assembler) fill(l line) {
	switch l.Action {
	case "open":
		a.opened(l)
	case "close":
		a.closed(l)
	case "amend":
		// An applied amend moves a stop; it is not an execution.
	default:
		a.issue("seq %d: filled %q order %s is not assembled (only open and close are)", l.Seq, l.Action, l.ID)
	}
}

func (a *assembler) opened(l line) {
	units, uerr := num.ParseQuantity(l.Units)
	px, perr := num.ParsePrice(l.FillPrice)
	switch {
	case !a.identified(l):
		return
	case l.Direction != "long" && l.Direction != "short":
		a.issue("seq %d: open %s has direction %q", l.Seq, l.ID, l.Direction)
		return
	case uerr != nil || units.IsZero() || perr != nil:
		a.issue("seq %d: open %s has units %q and fill price %q", l.Seq, l.ID, l.Units, l.FillPrice)
		return
	}
	if slices.ContainsFunc(a.open, func(o *open) bool { return o.trade.Entry.ID == l.ID }) {
		a.issue("seq %d: open %s is filled twice", l.Seq, l.ID)
		return
	}
	o := &open{remaining: units, entryPx: px, costKnown: true}
	o.trade = Trade{Instrument: l.Instrument, Side: l.Direction, Units: units.String(), Entry: fillOf(l), Exits: []Fill{},
		entry: a.orders[l.Order]}
	if r, ok := a.requests[l.Order]; ok && l.Order != 0 {
		o.trade.Request = &r
	}
	if q := a.quoteOf(l.Instrument); q != "" {
		if c, err := num.ParseCurrency(q); err == nil {
			o.quote = c
			o.cost, _ = num.ParseMoney("0", c)
		}
	}
	a.addCost(o, l, units)
	a.open = append(a.open, o)
}

// quoteOf is the instrument's quote currency: from the run's settings, or, for
// older runs that do not record it, the last three letters of a six-letter
// currency pair, which is flagged.
func (a *assembler) quoteOf(instrument string) string {
	if q, ok := a.quotes[instrument]; ok {
		return q
	}
	if len(instrument) == 6 && strings.ToUpper(instrument) == instrument {
		if !a.inferred[instrument] {
			a.inferred[instrument] = true
			a.run.Notes = append(a.run.Notes, fmt.Sprintf("the run's settings do not record %s's quote currency; read it from the name as %s", instrument, instrument[3:]))
		}
		return instrument[3:]
	}
	return ""
}

// identified reports whether a fill records the order id, instrument and time
// a trade record needs to trace and time it, and reports an issue when not.
func (a *assembler) identified(l line) bool {
	var missing []string
	if l.ID == "" {
		missing = append(missing, "order id")
	}
	if l.Instrument == "" {
		missing = append(missing, "instrument")
	}
	if l.Time.IsZero() {
		missing = append(missing, "time")
	}
	if len(missing) > 0 {
		a.issue("seq %d: %s fill %s records no %s: not assembled", l.Seq, l.Action, orDash(l.ID), strings.Join(missing, ", "))
		return false
	}
	return true
}

func (a *assembler) closed(l line) {
	if !a.identified(l) {
		return
	}
	o, pairing := a.match(l)
	if o == nil {
		return
	}
	units, err := num.ParseQuantity(l.Units)
	px, perr := num.ParsePrice(l.FillPrice)
	if err != nil || units.IsZero() || perr != nil {
		a.issue("seq %d: close %s has units %q and fill price %q", l.Seq, l.ID, l.Units, l.FillPrice)
		return
	}
	if units.Cmp(o.remaining) > 0 {
		a.issue("seq %d: close %s of %s units exceeds the %s still open from %s", l.Seq, l.ID, units, o.remaining, o.trade.Entry.ID)
		return
	}
	if o.trade.Pairing == "" {
		o.trade.Pairing = pairing
	} else if o.trade.Pairing != pairing {
		o.trade.Pairing = PairedByInstrument // the weaker of the two
	}
	if pairing == PairedByInstrument && !slices.Contains(o.trade.Flags, flagInferredPairing) {
		o.trade.Flags = append(o.trade.Flags, flagInferredPairing)
	}
	f := fillOf(l)
	f.PnL, f.Source = a.pnl(o, l, units, px)
	f.excess = l.ExcessLoss
	o.trade.Exits = append(o.trade.Exits, f)
	a.count(f.PnL)
	a.addCost(o, l, units)
	o.remaining, _ = o.remaining.Sub(units)
	if !o.remaining.IsZero() {
		return
	}
	t := o.trade
	t.ExitCause = t.Exits[0].Cause
	for _, x := range t.Exits[1:] {
		if x.Cause != t.ExitCause {
			t.ExitCause = Mixed
		}
	}
	t.HoldSeconds = int64(f.Time.Sub(t.Entry.Time) / time.Second)
	t.Realized = sumPnL(t.Exits, a.account)
	if o.costKnown && o.quote.IsValid() {
		m := toMoney(o.cost)
		t.SpreadCost = &m
	} else if !slices.Contains(t.Flags, flagNoSpread) {
		t.Flags = append(t.Flags, flagNoSpread)
	}
	a.run.Trades = append(a.run.Trades, t)
	a.open = slices.DeleteFunc(a.open, func(x *open) bool { return x == o })
}

const (
	flagInferredPairing = "no open_order recorded: paired with the only open position on the instrument"
	flagNoSpread        = "spread not recorded on every fill: no cost estimate"
)

// match finds the position a close fill closes.
func (a *assembler) match(l line) (*open, string) {
	if l.OpenOrder != "" {
		for _, o := range a.open {
			if o.trade.Entry.ID == l.OpenOrder {
				if (l.Instrument != "" && l.Instrument != o.trade.Instrument) || (l.Direction != "" && l.Direction != o.trade.Side) {
					a.issue("seq %d: close %s of %s %s names open %s of %s %s", l.Seq, l.ID, l.Direction, l.Instrument,
						l.OpenOrder, o.trade.Side, o.trade.Instrument)
					return nil, ""
				}
				return o, PairedByOpenOrder
			}
		}
		a.issue("seq %d: close %s names open %s, which is not an open position", l.Seq, l.ID, l.OpenOrder)
		return nil, ""
	}
	var found []*open
	for _, o := range a.open {
		if o.trade.Instrument == l.Instrument && (l.Direction == "" || l.Direction == o.trade.Side) {
			found = append(found, o)
		}
	}
	switch len(found) {
	case 0:
		a.issue("seq %d: close %s of %s matches no open position", l.Seq, l.ID, l.Instrument)
		return nil, ""
	case 1:
		return found[0], PairedByInstrument
	}
	a.issue("seq %d: close %s of %s records no open_order and %d positions are open: ambiguous, not paired", l.Seq, l.ID, l.Instrument, len(found))
	return nil, ""
}

// pnl is a close's realized P&L: Trader's when the fill records it, otherwise
// worked out from the fills when the quote currency is the account's.
func (a *assembler) pnl(o *open, l line, units num.Quantity, exit num.Price) (*wfa.Money, string) {
	if l.PnL != nil {
		if _, err := num.ParseMoney(l.PnL.Amount, a.account); err != nil || l.PnL.Currency != a.account.String() {
			a.issue("seq %d: close %s records P&L %s %s, not a decimal in the account currency %s", l.Seq, l.ID, l.PnL.Amount, l.PnL.Currency, a.account)
			return nil, ""
		}
		m := *l.PnL
		return &m, PnLFromTrader
	}
	if !o.quote.IsValid() || o.quote != a.account {
		a.issue("seq %d: close %s records no P&L and %s is not quoted in the account currency %s: P&L unknown", l.Seq, l.ID, o.trade.Instrument, a.account)
		return nil, ""
	}
	gain, err := fillPnL(o.entryPx, exit, units, o.trade.Side == "long", a.account)
	if err != nil {
		a.issue("seq %d: close %s: %v", l.Seq, l.ID, err)
		return nil, ""
	}
	m := toMoney(gain)
	return &m, PnLFromFills
}

// fillPnL is a close's P&L in the operation order Trader uses: the price
// distance times the units, rounded once, then signed by the side and the
// direction of the move. Rounding each notional first can differ from Trader
// for fractional quantities.
func fillPnL(entry, exit num.Price, units num.Quantity, long bool, cur num.Currency) (num.Money, error) {
	above := exit.Cmp(entry) >= 0
	hi, lo := exit, entry
	if !above {
		hi, lo = entry, exit
	}
	dist, err := hi.Sub(lo)
	if err != nil {
		return num.Money{}, err
	}
	magnitude, err := dist.MulQuantity(units, cur)
	if err != nil || above == long {
		return magnitude, err
	}
	return magnitude.Neg()
}

func (a *assembler) count(p *wfa.Money) {
	a.closes++
	if p == nil {
		a.unknown++
		return
	}
	m, err := num.ParseMoney(p.Amount, a.account)
	if err != nil {
		a.unknown++
		return
	}
	a.realized, _ = a.realized.Add(m)
	switch c, _ := m.Cmp(num.MustParseMoney("0", a.account)); {
	case c > 0:
		a.wins++
	case c < 0:
		a.losses++
	default:
		a.even++
	}
}

// addCost adds half the fill's recorded spread × units to the position's cost.
func (a *assembler) addCost(o *open, l line, units num.Quantity) {
	if !o.costKnown || !o.quote.IsValid() {
		o.costKnown = false
		return
	}
	s, err := num.ParsePrice(l.Spread)
	if l.Spread == "" || err != nil {
		o.costKnown = false
		return
	}
	full, err := s.MulQuantity(units, o.quote)
	if err == nil {
		full, err = full.MulRate(a.half)
	}
	if err == nil {
		o.cost, err = o.cost.Add(full)
	}
	if err != nil {
		o.costKnown = false
	}
}

// finish reconciles the assembled trades with Trader's result.
func (a *assembler) finish(read bool) Run {
	a.run.Assembled = read
	if !read {
		return a.run
	}
	add := func(name, trader, ledger string) {
		a.run.Reconciliation = append(a.run.Reconciliation, Check{Name: name, Trader: trader, Ledger: ledger, OK: trader == ledger})
	}
	add("closed trades", fmt.Sprint(a.res.Trades), fmt.Sprint(a.closes))
	realized := "unknown for " + fmt.Sprint(a.unknown) + " closes"
	if a.unknown == 0 {
		realized = toMoney(a.realized).Amount + " " + a.account.String()
	}
	want := a.res.Realized.Amount + " " + a.res.Realized.Currency
	if m, err := num.ParseMoney(a.res.Realized.Amount, a.account); err == nil && a.res.Realized.Currency == a.account.String() {
		want = toMoney(m).Amount + " " + a.account.String() // canonical, so "1.50" and "1.5" agree
	}
	add("realized P&L", want, realized)
	add("wins", fmt.Sprint(a.res.Wins), fmt.Sprint(a.wins))
	add("losses", fmt.Sprint(a.res.Losses), fmt.Sprint(a.losses))
	add("break even", fmt.Sprint(a.res.BreakEven), fmt.Sprint(a.even))
	var traderOpen, ledgerOpen []string
	for _, p := range a.res.Open {
		u, _ := num.ParseQuantity(p.Units)
		px, _ := num.ParsePrice(p.EntryPrice)
		traderOpen = append(traderOpen, fmt.Sprintf("%s %s %s @ %s", p.Instrument, p.Direction, u, px))
	}
	for _, p := range a.run.Open {
		ledgerOpen = append(ledgerOpen, fmt.Sprintf("%s %s %s @ %s", p.Instrument, p.Side, p.Units, p.Entry.Price))
	}
	slices.Sort(traderOpen)
	slices.Sort(ledgerOpen)
	add("open positions", orNone(traderOpen), orNone(ledgerOpen))
	a.run.Reconciled = len(a.run.Issues) == 0
	for _, c := range a.run.Reconciliation {
		a.run.Reconciled = a.run.Reconciled && c.OK
	}
	return a.run
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, "; ")
}

func fillOf(l line) Fill {
	f := Fill{Seq: l.Seq, Order: l.Order, ID: l.ID, Time: l.Time, Units: l.Units, PriceBasis: l.PriceBasis}
	if q, err := num.ParseQuantity(l.Units); err == nil {
		f.Units = q.String()
	}
	f.Price = l.FillPrice
	if p, err := num.ParsePrice(l.FillPrice); err == nil {
		f.Price = p.String()
	}
	f.Spread = l.Spread
	if p, err := num.ParsePrice(l.Spread); l.Spread != "" && err == nil {
		f.Spread = p.String()
	}
	if l.Action == "close" {
		f.Cause = l.Cause
	}
	return f
}

// sumPnL is the total of the exits' P&L, nil when there are none or any is unknown.
func sumPnL(exits []Fill, account num.Currency) *wfa.Money {
	if len(exits) == 0 || !account.IsValid() {
		return nil
	}
	total, _ := num.ParseMoney("0", account)
	for _, x := range exits {
		if x.PnL == nil {
			return nil
		}
		m, err := num.ParseMoney(x.PnL.Amount, account)
		if err != nil {
			return nil
		}
		if total, err = total.Add(m); err != nil {
			return nil
		}
	}
	m := toMoney(total)
	return &m
}

// toMoney is m in Investor's money record.
func toMoney(m num.Money) wfa.Money {
	amount, cur, _ := strings.Cut(m.String(), " ")
	return wfa.Money{Amount: amount, Currency: cur}
}
