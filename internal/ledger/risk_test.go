package ledger

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/rustyeddy/investor/internal/portfolio"
	"github.com/rustyeddy/investor/internal/wfa"
)

// riskJournal is a run in today's journal format: a long stopped out for more
// than planned (excess loss), a short sized by the order-leverage limit and
// closed by the strategy, an entry rejected outside its price bound, and a
// close rejected with no position.
func riskJournal() *strings.Reader {
	return journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","order":1,"state":"requested","instrument":"AUDUSD","action":"open","direction":"long","type":"market","cause":"strategy","price":"0.80000","stop_loss":"0.79500"}`,
		`{"seq":2,"time":"2015-01-05T00:00:00Z","order":1,"state":"sized","price":"0.80005","units":"10000","binding_limit":"risk","planned_risk":{"amount":"50.00","currency":"USD"},"entry_buffer":"0.0003","price_bound":"0.80030","risk_at_bound":{"amount":"53","currency":"USD"}}`,
		`{"seq":3,"time":"2015-01-05T01:00:00Z","order":1,"id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","cause":"strategy","units":"10000","fill_price":"0.80010","price_basis":"ask","spread":"0.0002","risk_at_fill":{"amount":"51","currency":"USD"}}`,
		`{"seq":4,"time":"2015-01-05T01:00:00Z","order":2,"id":"sim-2","state":"requested","instrument":"AUDUSD","action":"close","direction":"long","type":"stop","cause":"stop loss","price":"0.79500"}`,
		`{"seq":5,"time":"2015-01-05T03:00:00Z","order":2,"id":"sim-2","state":"filled","instrument":"AUDUSD","action":"close","direction":"long","cause":"stop loss","units":"10000","fill_price":"0.79450","price_basis":"bid","spread":"0.0002","open_order":"sim-1","excess_loss":{"amount":"6","currency":"USD"}}`,
		`{"seq":6,"time":"2015-01-06T00:00:00Z","order":3,"state":"requested","instrument":"AUDUSD","action":"open","direction":"short","type":"market","cause":"strategy","price":"0.80500","stop_loss":"0.81000"}`,
		`{"seq":7,"time":"2015-01-06T00:00:00Z","order":3,"state":"sized","price":"0.80490","units":"8000","binding_limit":"order_leverage","planned_risk":{"amount":"40","currency":"USD"},"entry_buffer":"0.0003","price_bound":"0.80470","risk_at_bound":{"amount":"45","currency":"USD"}}`,
		`{"seq":8,"time":"2015-01-06T01:00:00Z","order":3,"id":"sim-3","state":"filled","instrument":"AUDUSD","action":"open","direction":"short","cause":"strategy","units":"8000","fill_price":"0.80480","price_basis":"bid","spread":"0.0002","risk_at_fill":{"amount":"41","currency":"USD"}}`,
		`{"seq":9,"time":"2015-01-06T05:00:00Z","order":4,"id":"sim-4","state":"filled","instrument":"AUDUSD","action":"close","direction":"short","cause":"strategy","units":"8000","fill_price":"0.80280","price_basis":"ask","spread":"0.0002","open_order":"sim-3"}`,
		`{"seq":10,"time":"2015-01-07T00:00:00Z","order":5,"state":"requested","instrument":"AUDUSD","action":"open","direction":"long","type":"market","cause":"strategy","price":"0.80000","stop_loss":"0.79500"}`,
		`{"seq":11,"time":"2015-01-07T00:00:00Z","order":5,"state":"sized","price":"0.80005","units":"10000","binding_limit":"risk","planned_risk":{"amount":"50","currency":"USD"},"entry_buffer":"0.0003","price_bound":"0.80030","risk_at_bound":{"amount":"53","currency":"USD"}}`,
		`{"seq":12,"time":"2015-01-07T01:00:00Z","order":5,"id":"sim-5","state":"rejected","units":"10000","reason":"fill price outside the entry bound: AUDUSD would fill at 0.80100, the bound is 0.80030","binding_limit":"risk","price_bound":"0.80030"}`,
		`{"seq":13,"time":"2015-01-08T00:00:00Z","order":6,"state":"requested","instrument":"AUDUSD","action":"close","type":"market","cause":"strategy","price":"0.80000"}`,
		`{"seq":14,"time":"2015-01-08T01:00:00Z","order":6,"id":"sim-6","state":"rejected","reason":"no position to close: AUDUSD"}`,
	)
}

func riskRun(t *testing.T) Run {
	t.Helper()
	// Realized: (0.79450 − 0.80010) × 10000 = −56, and (0.80480 − 0.80280) × 8000 = +16.
	r := Assemble(riskJournal(), usdResult(2, 1, 1, 0, "-40", ""))
	if !r.Reconciled {
		t.Fatalf("fixture does not reconcile: %+v %+v", r.Issues, r.Reconciliation)
	}
	return r
}

// equity is an account journal as ReconcileAccount returns it: the initial
// observation, then four frames at 01:00 to 04:00 with the given open counts.
// The initial row's figures are extreme so a test notices if it is counted.
func equity(open ...*int) []wfa.EquityPoint {
	usd := func(s string) wfa.Money { return wfa.Money{Amount: s, Currency: "USD"} }
	out := []wfa.EquityPoint{{Seq: 1, Time: utc("2015-01-05T00:00:00Z"), Kind: "initial", Balance: usd("10000"),
		Unrealized: usd("-999"), Open: ptr(9)}}
	for k, u := range []string{"0", "-30", "12", "-5"} {
		p := wfa.EquityPoint{Seq: k + 2, Time: utc("2015-01-05T01:00:00Z").Add(time.Duration(k) * time.Hour), Kind: "frame",
			Balance: usd("10000"), Unrealized: usd(u)}
		if k < len(open) {
			p.Open = open[k]
		}
		out = append(out, p)
	}
	return out
}

func ptr(n int) *int { return &n }

func TestRiskPerTradeFromTheJournal(t *testing.T) {
	rr := AuditRisk(riskRun(t), json.RawMessage(`{"risk_per_trade":"0.01"}`), equity(), nil)
	if !rr.Analysed || len(rr.Trades) != 2 || rr.OpenAtEnd != 0 {
		t.Fatalf("run %+v", rr)
	}
	long := rr.Trades[0]
	if long.ReferencePrice != "0.8" || long.StopLoss != "0.795" || long.StopFromReference != "0.005" || long.StopFromFill != "0.0051" ||
		long.BindingLimit != "risk" || long.EntryBuffer != "0.0003" || long.PriceBound != "0.8003" || long.Units != "10000" {
		t.Errorf("long sizing %+v", long)
	}
	if moneyText(long.PlannedRisk) != "50.00 USD" || moneyText(long.RiskAtBound) != "53 USD" || moneyText(long.RiskAtFill) != "51 USD" ||
		moneyText(long.Realized) != "-56 USD" || long.RiskMultiple != "-1.12" || moneyText(long.ExcessLoss) != "6 USD" || long.ExitCause != "stop loss" {
		t.Errorf("long risk %+v", long)
	}
	// The fixture journals no P&L, so both trades' realized P&L is the ledger's
	// from their fills, labelled as such.
	if long.RealizedSource != PnLFromFills || rr.Sources != (RealizedSources{Fills: 2}) || len(rr.Notes) != 1 ||
		!strings.HasPrefix(rr.Notes[0], "realized P&L of 0 trades is Trader's journaled figure, 2 the ledger's from the recorded fills (the side-adjusted price change") ||
		!strings.Contains(rr.Notes[0], "and 0 mixed, with exits of each kind") {
		t.Errorf("source %q, sources %+v, notes %q", long.RealizedSource, rr.Sources, rr.Notes)
	}
	// The short's fill-based P&L is entry − exit: a profit.
	if moneyText(rr.Trades[1].Realized) != "16 USD" {
		t.Errorf("short realized %s", moneyText(rr.Trades[1].Realized))
	}
	short := rr.Trades[1]
	if short.BindingLimit != "order_leverage" || short.RiskMultiple != "0.4" || short.ExcessLoss != nil || short.StopFromFill != "0.0052" {
		t.Errorf("short %+v", short)
	}
}

func TestRiskRunSummaries(t *testing.T) {
	rr := AuditRisk(riskRun(t), json.RawMessage(`{"risk_per_trade":"0.01"}`), equity(ptr(0), ptr(1), ptr(2), ptr(1)), nil)
	want := []LimitCount{{Limit: "order_leverage", Orders: 1, Filled: 1}, {Limit: "risk", Orders: 2, Filled: 1, Rejected: 1}}
	if len(rr.Sizing) != 2 || rr.Sizing[0] != want[0] || rr.Sizing[1] != want[1] {
		t.Errorf("sizing %+v", rr.Sizing)
	}
	if len(rr.Rejections) != 2 || rr.Rejections[0].Action != "close" || rr.Rejections[0].Reason != "no position to close" ||
		rr.Rejections[1] != (RejectionCount{Action: "open", Reason: "fill price outside the entry bound", Count: 1,
			Example: "fill price outside the entry bound: AUDUSD would fill at 0.80100, the bound is 0.80030"}) {
		t.Errorf("rejections %+v", rr.Rejections)
	}
	if len(rr.RiskMultiples) != 3 {
		t.Fatalf("multiples %+v", rr.RiskMultiples)
	}
	if g := rr.RiskMultiples[0]; g.Key != "all" || g.N != 2 || g.Min != "-1.12" || g.P50 != "-1.12" || g.P90 != "0.4" || g.Max != "0.4" ||
		g.Mean != "-0.36" || g.Below != 1 {
		t.Errorf("all %+v", g)
	}
	if g := rr.RiskMultiples[1]; g.By != "exit_cause" || g.Key != "stop loss" || g.N != 1 || g.Below != 1 {
		t.Errorf("stop loss %+v", g)
	}
	if e := rr.Excess; e.Trades != 2 || e.Losses != 1 || e.WithExcess != 1 || e.Share != "100" || moneyText(e.Total) != "6 USD" ||
		moneyText(e.Largest) != "6 USD" || e.LargestOf != "sim-1" {
		t.Errorf("excess %+v", e)
	}
	a := rr.Account
	if a == nil || a.Frames != 4 || *a.FramesOpen != 3 || *a.MaxOpen != 2 || !a.MaxOpenAt.Equal(utc("2015-01-05T03:00:00Z")) || a.OpenMissing != 0 {
		t.Fatalf("account %+v", a)
	}
	if a.WorstOpen.Unrealized.Amount != "-30" || a.WorstOpen.PctBalance != "-0.3" || a.BestOpen.Unrealized.Amount != "12" {
		t.Errorf("marks %+v %+v", a.WorstOpen, a.BestOpen)
	}
	if len(rr.Unavailable) != 1 || rr.Unavailable[0].Reason != NoMarginFigure {
		t.Errorf("unavailable %+v", rr.Unavailable)
	}
}

// A journal before Trader recorded sizing and risk: every figure it lacks is
// unavailable, never zero, and an account journal without open counts reports
// no position figure.
func TestRiskFromAnOlderJournal(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","order":1,"state":"requested","instrument":"AUDUSD","action":"open","direction":"long","type":"market","cause":"strategy","price":"0.80000","stop_loss":"0.79500"}`,
		`{"seq":2,"time":"2015-01-05T00:00:00Z","order":1,"state":"sized","units":"10000"}`,
		`{"seq":3,"time":"2015-01-05T01:00:00Z","order":1,"id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","cause":"strategy","units":"10000","fill_price":"0.80010"}`,
		`{"seq":4,"time":"2015-01-05T03:00:00Z","order":2,"id":"sim-2","state":"filled","instrument":"AUDUSD","action":"close","cause":"stop loss","units":"10000","fill_price":"0.79450","open_order":"sim-1"}`,
	), usdResult(1, 0, 1, 0, "-56", ""))
	rr := AuditRisk(r, nil, equity(), nil)
	if !rr.Analysed || len(rr.RiskMultiples) != 0 || rr.Excess.Trades != 0 || rr.Excess.Share != "" {
		t.Fatalf("run %+v", rr)
	}
	if tr := rr.Trades[0]; tr.PlannedRisk != nil || tr.RiskMultiple != "" || tr.BindingLimit != "" || tr.StopFromFill != "0.0051" {
		t.Errorf("trade %+v", tr)
	}
	if len(rr.Sizing) != 1 || rr.Sizing[0].Limit != LimitNotRecorded {
		t.Errorf("sizing %+v", rr.Sizing)
	}
	got := map[string]string{}
	for _, u := range rr.Unavailable {
		got[u.Figure] = u.Reason
	}
	for figure, want := range map[string]string{
		"settings":      "run.json records no settings",
		"binding limit": "not journaled for 1 of 1 trades (journals before Trader #749)",
		"risk at fill":  "not journaled for 1 of 1 trades (journals before Trader #749)",
		"planned risk, risk multiple and excess loss": "not journaled for 1 of 1 trades (journals before Trader #749)",
		"price bound and risk at the bound":           "not journaled for 1 of 1 trades (journals before Trader #746)",
		"margin and exposure":                         NoMarginFigure,
	} {
		if got[figure] != want {
			t.Errorf("%s: %q, want %q", figure, got[figure], want)
		}
	}
	if _, ok := got["stop loss and its distances"]; ok {
		t.Error("the stop loss is recorded")
	}
	if a := rr.Account; a == nil || a.Frames != 4 || a.FramesOpen != nil || a.MaxOpen != nil || a.MaxOpenAt != nil || a.OpenMissing != 4 {
		t.Errorf("account without open counts %+v", a)
	}
	if got["open positions"] != "the account journal records the open count in 0 of 4 frames" {
		t.Errorf("open positions: %q", got["open positions"])
	}
}

func TestRiskWithoutAnAccountJournal(t *testing.T) {
	rr := AuditRisk(riskRun(t), nil, nil, errors.New("account.jsonl is missing"))
	if !rr.Analysed || rr.Account != nil {
		t.Fatalf("run %+v", rr)
	}
	last := rr.Unavailable[len(rr.Unavailable)-1]
	if last.Figure != "balance against equity, and open positions" || last.Reason != "account.jsonl is missing" {
		t.Errorf("unavailable %+v", rr.Unavailable)
	}
}

func TestUnreconciledRunHasNoRiskAudit(t *testing.T) {
	r := Assemble(riskJournal(), usdResult(3, 1, 1, 0, "-40", ""))
	rr := AuditRisk(r, nil, nil, nil)
	if rr.Analysed || len(rr.Trades) != 0 || !strings.Contains(strings.Join(rr.Issues, "\n"), "closed trades: Trader 3, ledger 2") {
		t.Fatalf("run %+v", rr)
	}
	if err := RiskVerdict(Risk{Experiment: "x", Runs: []RunRisk{rr}}); err == nil {
		t.Error("verdict passes an unanalysed run")
	}
}

// WFA-01's archive: an old journal and no account journal, through the command's path.
func TestBuildRiskFromTheFixturePortfolio(t *testing.T) {
	repo, err := portfolio.Open(testPortfolio)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	x, err := BuildRisk(repo, "wfa01-emax-eurusd-h1-run1")
	if err != nil {
		t.Fatal(err)
	}
	if err := RiskVerdict(x); err != nil || x.Version != RiskVersion || len(x.Runs) != 1 {
		t.Fatalf("risk %+v: %v", x, err)
	}
	rr := x.Runs[0]
	if !rr.Analysed || rr.Account != nil || rr.Settings != nil || len(rr.Trades) == 0 || rr.Trades[0].StopLoss == "" {
		t.Fatalf("run %+v", rr)
	}
	var out bytes.Buffer
	if err := WriteRiskSummary(&out, x); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Risk and exposure v1", "a planned risk is not a maximum loss", "binding limit not recorded",
		"unavailable: balance against equity, and open positions:", "1 of 1 runs analysed."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, out.String())
		}
	}
}

func TestRiskSummaryOfAFullRun(t *testing.T) {
	rr := AuditRisk(riskRun(t), json.RawMessage(`{"risk_per_trade":"0.01","max_order_notional":{"amount":"50000000","currency":"USD"},`+
		`"instruments":[{"instrument":"AUDUSD","margin_rate":"0.05"},{"instrument":"EURUSD","margin_rate":"0.02"}]}`),
		equity(ptr(0), ptr(1), ptr(2), ptr(1)), nil)
	var out bytes.Buffer
	if err := WriteRiskSummary(&out, Risk{Version: RiskVersion, Instrument: "AUDUSD", Runs: []RunRisk{rr}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"settings: max_order_notional 50000000 USD, risk_per_trade 0.01, AUDUSD: margin_rate 0.05\n",
		"sized, binding limit order_leverage: 1 entry orders, 1 filled, 0 rejected, 0 other",
		"rejected open: 1 × fill price outside the entry bound",
		"excess loss: 1 of 1 losing trades lost more than planned (100%); total 6 USD, largest 6 USD (sim-1)",
		"account: 4 frames, 3 with positions open, at most 2 at once (first 2015-01-05T03:00:00Z)",
		"largest unrealized loss: -30 USD (-0.3% of balance 10000)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, out.String())
		}
	}
}

// Some frames without an open count: no run-wide position figures, which the
// recorded subset could understate, and the coverage is reported.
func TestRiskWithPartialOpenCounts(t *testing.T) {
	rr := AuditRisk(riskRun(t), nil, equity(ptr(0), nil, ptr(1), ptr(1)), nil)
	a := rr.Account
	if a == nil || a.Frames != 4 || a.OpenMissing != 1 || a.FramesOpen != nil || a.MaxOpen != nil || a.MaxOpenAt != nil {
		t.Fatalf("account %+v", a)
	}
	if a.WorstOpen.Unrealized.Amount != "-30" { // the initial row's -999 is not a frame
		t.Errorf("worst %+v", a.WorstOpen)
	}
	found := false
	for _, u := range rr.Unavailable {
		found = found || u == Unavailable{Figure: "open positions", Reason: "the account journal records the open count in 3 of 4 frames"}
	}
	if !found {
		t.Errorf("unavailable %+v", rr.Unavailable)
	}
}

// A loss just over plan rounds to −1 for display but is below −1 exactly.
func TestRiskJustOverPlan(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","order":1,"state":"requested","instrument":"AUDUSD","action":"open","direction":"long","type":"market","cause":"strategy","price":"0.80000","stop_loss":"0.79500"}`,
		`{"seq":2,"time":"2015-01-05T00:00:00Z","order":1,"state":"sized","units":"10000","binding_limit":"risk","planned_risk":{"amount":"49.999","currency":"USD"}}`,
		`{"seq":3,"time":"2015-01-05T01:00:00Z","order":1,"id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","cause":"strategy","units":"10000","fill_price":"0.80000","risk_at_fill":{"amount":"50","currency":"USD"}}`,
		`{"seq":4,"time":"2015-01-05T03:00:00Z","order":2,"id":"sim-2","state":"filled","instrument":"AUDUSD","action":"close","direction":"long","cause":"stop loss","units":"10000","fill_price":"0.79500","open_order":"sim-1","pnl":{"amount":"-50","currency":"USD"},"excess_loss":{"amount":"0.001","currency":"USD"}}`,
	), usdResult(1, 0, 1, 0, "-50", ""))
	rr := AuditRisk(r, nil, nil, nil)
	if tr := rr.Trades[0]; tr.RiskMultiple != "-1" || tr.multiple.Cmp(big.NewRat(-1, 1)) >= 0 || tr.RealizedSource != PnLFromTrader || rr.Notes != nil ||
		rr.Sources != (RealizedSources{Trader: 1}) {
		t.Fatalf("trade %+v, notes %q", tr, rr.Notes)
	}
	if g := rr.RiskMultiples[0]; g.Below != 1 || g.Min != "-1" {
		t.Errorf("all %+v", g)
	}
	if rr.Excess.WithExcess != 1 {
		t.Errorf("excess %+v", rr.Excess)
	}
}

// An entry Trader rejected before sizing still has the limit that left no room.
func TestRiskCountsLimitsOfEntriesRejectedBeforeSizing(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","order":1,"state":"requested","instrument":"AUDUSD","action":"open","direction":"long","type":"market","cause":"strategy","price":"0.80000","stop_loss":"0.79500"}`,
		`{"seq":2,"time":"2015-01-05T00:00:00Z","order":1,"state":"rejected","reason":"insufficient margin: AUDUSD needs 400 USD, 100 USD free","binding_limit":"margin"}`,
	), usdResult(0, 0, 0, 0, "0", ""))
	rr := AuditRisk(r, nil, nil, nil)
	if len(rr.Sizing) != 1 || rr.Sizing[0] != (LimitCount{Limit: "margin", Orders: 1, Rejected: 1}) {
		t.Errorf("sizing %+v", rr.Sizing)
	}
	if len(rr.Rejections) != 1 || rr.Rejections[0].Reason != "insufficient margin" {
		t.Errorf("rejections %+v", rr.Rejections)
	}
}

func TestRealizedSource(t *testing.T) {
	trader, fills := Fill{Source: PnLFromTrader}, Fill{Source: PnLFromFills}
	for want, exits := range map[string][]Fill{
		PnLFromTrader: {trader, trader},
		PnLFromFills:  {fills},
		RealizedMixed: {trader, fills},
	} {
		if got := realizedSource(exits); got != want {
			t.Errorf("%v: %q, want %q", exits, got, want)
		}
	}
}

// A trade closed in two parts, one with Trader's journaled P&L and one from the
// fills, is mixed, and the run note counts it apart.
func TestRiskMixedRealizedSource(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","order":1,"state":"requested","instrument":"AUDUSD","action":"open","direction":"short","type":"market","cause":"strategy","price":"0.80000","stop_loss":"0.80500"}`,
		`{"seq":2,"time":"2015-01-05T00:00:00Z","order":1,"state":"sized","units":"10000","binding_limit":"risk","planned_risk":{"amount":"50","currency":"USD"}}`,
		`{"seq":3,"time":"2015-01-05T01:00:00Z","order":1,"id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"short","cause":"strategy","units":"10000","fill_price":"0.80000"}`,
		`{"seq":4,"time":"2015-01-05T02:00:00Z","order":2,"id":"sim-2","state":"filled","instrument":"AUDUSD","action":"close","direction":"short","cause":"strategy","units":"5000","fill_price":"0.79900","open_order":"sim-1","pnl":{"amount":"5","currency":"USD"}}`,
		`{"seq":5,"time":"2015-01-05T03:00:00Z","order":3,"id":"sim-3","state":"filled","instrument":"AUDUSD","action":"close","direction":"short","cause":"strategy","units":"5000","fill_price":"0.79800","open_order":"sim-1"}`,
	), usdResult(2, 2, 0, 0, "15", "")) // Trader counts each close fill
	rr := AuditRisk(r, nil, nil, nil)
	if !rr.Analysed || rr.Trades[0].RealizedSource != RealizedMixed || moneyText(rr.Trades[0].Realized) != "15 USD" ||
		rr.Sources != (RealizedSources{Mixed: 1}) || len(rr.Notes) != 1 || !strings.Contains(rr.Notes[0], "and 1 mixed") {
		t.Fatalf("run %+v", rr)
	}
}
