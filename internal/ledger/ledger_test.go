package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/rustyeddy/investor/internal/portfolio"
	"github.com/rustyeddy/investor/internal/wfa"
)

const (
	testPortfolio = "../portfolio/testdata/portfolio"
	wfa01         = "wfa01-emax-eurusd-h1-run1"
	wfa01OOS      = "run_01M8600S0W2PX33XJXVGXV770B"
)

// journal joins events lines into an events.jsonl.
func journal(lines ...string) *strings.Reader {
	return strings.NewReader(strings.Join(lines, "\n") + "\n")
}

// usdResult is a run.json result in USD with AUDUSD quoted in USD.
func usdResult(trades, wins, losses, even int, realized string, open string) json.RawMessage {
	if open == "" {
		open = "[]"
	}
	return json.RawMessage(`{"initial_balance":{"amount":"10000","currency":"USD"},"trades":` + itoa(trades) +
		`,"wins":` + itoa(wins) + `,"losses":` + itoa(losses) + `,"break_even":` + itoa(even) +
		`,"realized":{"amount":"` + realized + `","currency":"USD"},"open":` + open +
		`,"settings":{"instruments":[{"instrument":"AUDUSD","quote_currency":"USD"},{"instrument":"USDCAD","quote_currency":"CAD"}]}}`)
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func check(t *testing.T, r Run, name string) Check {
	t.Helper()
	for _, c := range r.Reconciliation {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %q check in %+v", name, r.Reconciliation)
	return Check{}
}

func TestPairsByOpenOrderWithCostsCausesAndHold(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","order":1,"state":"requested","instrument":"AUDUSD","action":"open","direction":"long"}`,
		`{"seq":2,"time":"2015-01-05T01:00:00Z","order":1,"id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","cause":"strategy","units":"10000","fill_price":"0.80010","price_basis":"ask","spread":"0.00020"}`,
		`{"seq":3,"time":"2015-01-05T02:00:00Z","order":2,"id":"sim-2","state":"filled","instrument":"AUDUSD","action":"amend","cause":"strategy"}`,
		`{"seq":4,"time":"2015-01-05T04:00:00Z","order":3,"id":"sim-3","state":"filled","instrument":"AUDUSD","action":"close","direction":"long","cause":"strategy","units":"10000","fill_price":"0.80110","price_basis":"bid","spread":"0.0001","open_order":"sim-1"}`,
		`{"seq":5,"time":"2015-01-06T00:00:00Z","order":4,"id":"sim-4","state":"filled","instrument":"AUDUSD","action":"open","direction":"short","cause":"strategy","units":"5000","fill_price":"0.80000","spread":"0.00020"}`,
		`{"seq":6,"time":"2015-01-06T00:30:00Z","order":5,"id":"sim-5","state":"filled","instrument":"AUDUSD","action":"close","direction":"short","cause":"stop loss","units":"5000","fill_price":"0.80400","spread":"0.00020","open_order":"sim-4"}`,
	), usdResult(2, 1, 1, 0, "-10", ""))
	if !r.Assembled || !r.Reconciled || len(r.Issues) != 0 || len(r.Trades) != 2 || len(r.Open) != 0 {
		t.Fatalf("run = %+v", r)
	}
	long, short := r.Trades[0], r.Trades[1]
	if long.Side != "long" || long.ExitCause != "strategy" || long.Pairing != PairedByOpenOrder || long.HoldSeconds != 3*3600 ||
		*long.Realized != (wfa.Money{Amount: "10", Currency: "USD"}) || long.Exits[0].Source != PnLFromFills ||
		*long.SpreadCost != (wfa.Money{Amount: "1.5", Currency: "USD"}) || long.Entry.Price != "0.8001" || long.Entry.PriceBasis != "ask" {
		t.Fatalf("long = %+v", long)
	}
	if short.Side != "short" || short.ExitCause != "stop loss" || short.HoldSeconds != 1800 ||
		*short.Realized != (wfa.Money{Amount: "-20", Currency: "USD"}) || *short.SpreadCost != (wfa.Money{Amount: "1", Currency: "USD"}) {
		t.Fatalf("short = %+v", short)
	}
}

func TestPartialFillsAndOpenPositions(t *testing.T) {
	open := `[{"instrument":"AUDUSD","direction":"long","units":"70","entry_price":"0.9000"}]`
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"short","units":"100","fill_price":"0.80000"}`,
		`{"seq":2,"time":"2015-01-05T01:00:00Z","id":"sim-2","state":"filled","instrument":"AUDUSD","action":"close","cause":"strategy","units":"40","fill_price":"0.79000","open_order":"sim-1"}`,
		`{"seq":3,"time":"2015-01-05T03:00:00Z","id":"sim-3","state":"filled","instrument":"AUDUSD","action":"close","cause":"stop loss","units":"60","fill_price":"0.81000","open_order":"sim-1"}`,
		`{"seq":4,"time":"2015-01-06T00:00:00Z","id":"sim-4","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"100","fill_price":"0.90000"}`,
		`{"seq":5,"time":"2015-01-06T01:00:00Z","id":"sim-5","state":"filled","instrument":"AUDUSD","action":"close","cause":"strategy","units":"30","fill_price":"0.91000","open_order":"sim-4"}`,
	), usdResult(3, 2, 1, 0, "0.1", open))
	if !r.Reconciled || len(r.Trades) != 1 || len(r.Open) != 1 {
		t.Fatalf("run = %+v", r)
	}
	tr := r.Trades[0]
	// 40 × 0.01 = 0.4, then 60 × -0.01 = -0.6.
	if len(tr.Exits) != 2 || tr.ExitCause != Mixed || *tr.Realized != (wfa.Money{Amount: "-0.2", Currency: "USD"}) || tr.HoldSeconds != 3*3600 {
		t.Fatalf("trade = %+v", tr)
	}
	if tr.SpreadCost != nil || !slices.Contains(tr.Flags, flagNoSpread) {
		t.Fatalf("a trade without recorded spread has a cost: %+v", tr)
	}
	p := r.Open[0]
	if p.Units != "70" || p.Side != "long" || len(p.Exits) != 1 || *p.Realized != (wfa.Money{Amount: "0.3", Currency: "USD"}) {
		t.Fatalf("open position = %+v", p)
	}
}

func TestTraderPnLIsUsedForAConvertedClose(t *testing.T) {
	res := usdResult(1, 0, 1, 0, "-7.5", "")
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","id":"sim-1","state":"filled","instrument":"USDCAD","action":"open","direction":"long","units":"1000","fill_price":"1.20000","spread":"0.0002"}`,
		`{"seq":2,"time":"2015-01-05T01:00:00Z","id":"sim-2","state":"filled","instrument":"USDCAD","action":"close","cause":"stop loss","units":"1000","fill_price":"1.19100","spread":"0.0002","open_order":"sim-1","pnl_quote":{"amount":"-9","currency":"CAD"},"pnl":{"amount":"-7.5","currency":"USD"}}`,
	), res)
	if !r.Reconciled || len(r.Trades) != 1 {
		t.Fatalf("run = %+v", r)
	}
	tr := r.Trades[0]
	if tr.Exits[0].Source != PnLFromTrader || *tr.Realized != (wfa.Money{Amount: "-7.5", Currency: "USD"}) ||
		*tr.SpreadCost != (wfa.Money{Amount: "0.2", Currency: "CAD"}) {
		t.Fatalf("trade = %+v", tr)
	}
}

func TestUnknownPnLForAnotherQuoteCurrencyIsAnIssue(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","id":"sim-1","state":"filled","instrument":"USDCAD","action":"open","direction":"long","units":"1000","fill_price":"1.2"}`,
		`{"seq":2,"time":"2015-01-05T01:00:00Z","id":"sim-2","state":"filled","instrument":"USDCAD","action":"close","cause":"strategy","units":"1000","fill_price":"1.3","open_order":"sim-1"}`,
	), usdResult(1, 1, 0, 0, "76.92307692", ""))
	if r.Reconciled || r.Trades[0].Realized != nil || len(r.Issues) != 1 || !strings.Contains(r.Issues[0], "P&L unknown") {
		t.Fatalf("run = %+v", r)
	}
	if c := check(t, r, "realized P&L"); c.OK || c.Ledger != "unknown for 1 closes" {
		t.Fatalf("realized check = %+v", c)
	}
}

func TestCloseWithoutOpenOrderIsPairedOnlyWhenUnambiguous(t *testing.T) {
	// The only open position: paired, and flagged.
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"10","fill_price":"1"}`,
		`{"seq":2,"time":"2015-01-05T01:00:00Z","id":"sim-2","state":"filled","instrument":"AUDUSD","action":"close","cause":"strategy","units":"10","fill_price":"1.1"}`,
	), usdResult(1, 1, 0, 0, "1", ""))
	if !r.Reconciled || r.Trades[0].Pairing != PairedByInstrument || !slices.Contains(r.Trades[0].Flags, flagInferredPairing) {
		t.Fatalf("run = %+v", r)
	}
	// Two open positions on the instrument: ambiguous, not paired.
	r = Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"10","fill_price":"1"}`,
		`{"seq":2,"time":"2015-01-05T00:00:00Z","id":"sim-2","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"10","fill_price":"1"}`,
		`{"seq":3,"time":"2015-01-05T01:00:00Z","id":"sim-3","state":"filled","instrument":"AUDUSD","action":"close","cause":"strategy","units":"10","fill_price":"1.1"}`,
	), usdResult(1, 1, 0, 0, "1", ""))
	if r.Reconciled || len(r.Trades) != 0 || len(r.Open) != 2 || len(r.Issues) != 1 || !strings.Contains(r.Issues[0], "ambiguous") {
		t.Fatalf("run = %+v", r)
	}
}

func TestFillsTheLedgerCannotPlaceAreIssues(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"10","fill_price":"1"}`,
		`{"seq":2,"time":"2015-01-05T01:00:00Z","id":"sim-2","state":"filled","instrument":"AUDUSD","action":"close","cause":"strategy","units":"10","fill_price":"1.1","open_order":"sim-9"}`,
		`{"seq":3,"time":"2015-01-05T01:00:00Z","id":"sim-3","state":"filled","instrument":"AUDUSD","action":"close","cause":"strategy","units":"11","fill_price":"1.1","open_order":"sim-1"}`,
		`{"seq":4,"time":"2015-01-05T01:00:00Z","id":"sim-4","state":"filled","instrument":"AUDUSD","action":"add","direction":"long","units":"5","fill_price":"1"}`,
		`{"seq":5,"time":"2015-01-05T01:00:00Z","id":"sim-5","state":"filled","instrument":"EURUSD","action":"close","cause":"strategy","units":"5","fill_price":"1"}`,
		`{"seq":6,"time":"2015-01-05T01:00:00Z","id":"sim-6","state":"filled","instrument":"AUDUSD","action":"close","direction":"short","cause":"strategy","units":"10","fill_price":"1","open_order":"sim-1"}`,
		`not json`,
	), usdResult(0, 0, 0, 0, "0", `[{"instrument":"AUDUSD","direction":"long","units":"10","entry_price":"1"}]`))
	want := []string{"not an open position", "exceeds the 10 still open", `filled "add"`, "matches no open position", "names open sim-1 of long AUDUSD", "does not parse"}
	if r.Reconciled || len(r.Issues) != len(want) {
		t.Fatalf("issues = %q", r.Issues)
	}
	for i, w := range want {
		if !strings.Contains(r.Issues[i], w) {
			t.Fatalf("issue %d = %q, want %q", i, r.Issues[i], w)
		}
	}
	if len(r.Open) != 1 || r.Open[0].Units != "10" {
		t.Fatalf("open = %+v", r.Open)
	}
}

func TestOutOfOrderJournalIsAnIssue(t *testing.T) {
	r := Assemble(journal(
		`{"seq":2,"time":"2015-01-05T01:00:00Z","state":"requested"}`,
		`{"seq":1,"time":"2015-01-05T02:00:00Z","state":"requested"}`,
		`{"seq":3,"time":"2015-01-05T00:00:00Z","state":"requested"}`,
	), usdResult(0, 0, 0, 0, "0", ""))
	if r.Reconciled || len(r.Issues) != 2 || !strings.Contains(r.Issues[0], "out of order") || !strings.Contains(r.Issues[1], "out of order") {
		t.Fatalf("issues = %q", r.Issues)
	}
}

func TestDisagreementWithTraderFailsTheRun(t *testing.T) {
	events := []string{
		`{"seq":1,"time":"2015-01-05T00:00:00Z","id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"10","fill_price":"1"}`,
		`{"seq":2,"time":"2015-01-05T01:00:00Z","id":"sim-2","state":"filled","instrument":"AUDUSD","action":"close","cause":"strategy","units":"10","fill_price":"1.1","open_order":"sim-1"}`,
	}
	if r := Assemble(journal(events...), usdResult(1, 1, 0, 0, "1.00", "")); !r.Reconciled {
		t.Fatalf("1.00 and 1 should agree: %+v", r.Reconciliation)
	}
	for name, res := range map[string]json.RawMessage{
		"closed trades":  usdResult(2, 1, 0, 0, "1", ""),
		"realized P&L":   usdResult(1, 1, 0, 0, "1.01", ""),
		"wins":           usdResult(1, 0, 1, 0, "1", ""),
		"open positions": usdResult(1, 1, 0, 0, "1", `[{"instrument":"AUDUSD","direction":"short","units":"1","entry_price":"1"}]`),
	} {
		r := Assemble(journal(events...), res)
		if r.Reconciled || check(t, r, name).OK || len(r.Issues) != 0 {
			t.Fatalf("%s: run = %+v", name, r)
		}
	}
	if r := Assemble(journal(events...), json.RawMessage(`{"trades":1}`)); r.Assembled || r.Reconciled || len(r.Issues) != 1 {
		t.Fatalf("a result without an account currency: %+v", r)
	}
}

// The WFA-01 OOS run is the historical format: no open_order, no spread and
// no quote currency in the settings.
func TestHistoricalRunReconciles(t *testing.T) {
	r, err := portfolio.Open(testPortfolio)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	l, err := Build(r, wfa01)
	if err != nil {
		t.Fatal(err)
	}
	if l.Version != Version || l.Evidence != portfolio.Partial || len(l.Runs) != 9 {
		t.Fatalf("ledger = %+v", l)
	}
	for _, run := range l.Runs {
		if run.RunID == wfa01OOS {
			continue
		}
		if run.Assembled || run.Reconciled || len(run.Issues) != 1 || !strings.Contains(run.Issues[0], "run.json is not verified: missing") {
			t.Fatalf("%s = %+v", run.RunID, run)
		}
	}
	run := l.Runs[8]
	if run.RunID != wfa01OOS || run.Phase != wfa.PhaseTest || run.Window.From.Year() != 2015 || !run.Assembled || !run.Reconciled ||
		len(run.Trades) != 172 || len(run.Open) != 1 || len(run.Notes) != 1 || run.AccountCurrency != "USD" {
		t.Fatalf("OOS = %+v", run.Reconciliation)
	}
	if c := check(t, run, "realized P&L"); c.Ledger != "1004.69216 USD" {
		t.Fatalf("realized = %+v", c)
	}
	causes := map[string]int{}
	for _, tr := range run.Trades {
		causes[tr.ExitCause]++
		if tr.Pairing != PairedByInstrument || tr.SpreadCost != nil || tr.Exits[0].Source != PnLFromFills {
			t.Fatalf("trade = %+v", tr)
		}
	}
	if causes["stop loss"] != 9 || causes["strategy"] != 163 {
		t.Fatalf("causes = %v", causes)
	}
	if o := run.Open[0]; o.Side != "short" || o.Units != "10068" || o.Entry.Price != "1.09309" {
		t.Fatalf("open = %+v", o)
	}
	if Verdict(l) == nil {
		t.Fatal("a ledger with unassembled runs has no verdict error")
	}
	only, err := Build(r, wfa01, wfa01OOS)
	if err != nil || len(only.Runs) != 1 || Verdict(only) != nil {
		t.Fatalf("one run: %+v, %v, %v", only, err, Verdict(only))
	}
	if _, err := Build(r, wfa01, "run_01M8600S0W2PX33XJXVGXV7700"); err == nil {
		t.Fatal("an unknown run was accepted")
	}

	var out bytes.Buffer
	if err := WriteSummary(&out, only); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Trade ledger v1: " + wfa01, "stop loss", "1004.69216 USD", "172 of 172 trades paired by instrument",
		"open at the end: EURUSD short 10068", "spread cost: not recorded", "reconciles with Trader", "1 of 1 runs assembled; 1 of them reconcile"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("summary lacks %q:\n%s", want, out.String())
		}
	}
}

// copyPortfolio copies the historical packages to a temporary root, so a test
// can damage them.
func copyPortfolio(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS(testPortfolio)); err != nil {
		t.Fatal(err)
	}
	return dst
}

const wfa01Dir = "backtests/emax/EURUSD/H1/wfa01/run1"

func TestCorruptArchivesAreNotAssembled(t *testing.T) {
	for name, damage := range map[string]func(dir string){
		"changed journal": func(dir string) {
			p := filepath.Join(dir, "runs", wfa01OOS, "events.jsonl")
			data, _ := os.ReadFile(p)
			os.WriteFile(p, bytes.Replace(data, []byte(`"fill_price":"1.`), []byte(`"fill_price":"2.`), 1), 0o644)
		},
		"changed manifest": func(dir string) {
			p := filepath.Join(dir, "experiment.json")
			data, _ := os.ReadFile(p)
			os.WriteFile(p, append(data, ' '), 0o644)
		},
	} {
		root := copyPortfolio(t)
		damage(filepath.Join(root, filepath.FromSlash(wfa01Dir)))
		r, err := portfolio.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		l, err := Build(r, wfa01)
		r.Close()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if l.Evidence != portfolio.Untrusted || len(l.Problems) == 0 || len(l.Runs) != 0 || Verdict(l) == nil ||
			(name == "changed journal" && !slices.Contains(l.Problems, "runs/"+wfa01OOS+"/events.jsonl is mismatch")) {
			t.Fatalf("%s: ledger = %+v", name, l)
		}
	}
}

// A journal that is listed and verified but missing from a run with its
// run.json leaves the run unassembled, and the others are still read.
func TestRunWithoutItsJournalIsNotAssembled(t *testing.T) {
	root := copyPortfolio(t)
	dir := filepath.Join(root, filepath.FromSlash(wfa01Dir))
	if err := os.Remove(filepath.Join(dir, "runs", wfa01OOS, "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	resign(t, dir)
	r, err := portfolio.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	l, err := Build(r, wfa01, wfa01OOS)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Runs) != 1 || l.Runs[0].Assembled || len(l.Runs[0].Issues) != 1 || !strings.Contains(l.Runs[0].Issues[0], "events.jsonl") {
		t.Fatalf("ledger = %+v", l)
	}
}

// resign rewrites dir's checksums.sha256 for the files now present.
func resign(t *testing.T, dir string) {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel = filepath.ToSlash(rel); rel == portfolio.ChecksumFile {
			return nil
		}
		data, err := os.ReadFile(p)
		sum := sha256.Sum256(data)
		lines = append(lines, hex.EncodeToString(sum[:])+"  "+rel)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	if err := os.WriteFile(filepath.Join(dir, portfolio.ChecksumFile), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Trader multiplies the price distance by the units and rounds once; rounding
// each notional first would make this 0.00000001 and a win.
func TestFractionalQuantityPnLMatchesTraderRounding(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"0.5","fill_price":"0.80000001"}`,
		`{"seq":2,"time":"2015-01-05T01:00:00Z","id":"sim-2","state":"filled","instrument":"AUDUSD","action":"close","cause":"strategy","units":"0.5","fill_price":"0.80000002","open_order":"sim-1"}`,
		`{"seq":3,"time":"2015-01-06T00:00:00Z","id":"sim-3","state":"filled","instrument":"AUDUSD","action":"open","direction":"short","units":"1.5","fill_price":"0.80000001"}`,
		`{"seq":4,"time":"2015-01-06T01:00:00Z","id":"sim-4","state":"filled","instrument":"AUDUSD","action":"close","cause":"stop loss","units":"1.5","fill_price":"0.80000002","open_order":"sim-3"}`,
	), usdResult(2, 0, 1, 1, "-0.00000002", ""))
	if !r.Reconciled || len(r.Trades) != 2 {
		t.Fatalf("run = %+v", r)
	}
	if *r.Trades[0].Realized != (wfa.Money{Amount: "0", Currency: "USD"}) || *r.Trades[1].Realized != (wfa.Money{Amount: "-0.00000002", Currency: "USD"}) {
		t.Fatalf("realized = %+v, %+v", *r.Trades[0].Realized, *r.Trades[1].Realized)
	}
}

func TestFillsWithoutIdentityOrTimeAreNotAssembled(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"10","fill_price":"1"}`,
		`{"seq":2,"time":"2015-01-05T01:00:00Z","state":"filled","instrument":"AUDUSD","action":"close","cause":"strategy","units":"10","fill_price":"1.1","open_order":"sim-1"}`,
		`{"seq":3,"id":"sim-3","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"10","fill_price":"1"}`,
	), usdResult(1, 1, 0, 0, "1", ""))
	want := []string{"close fill - records no order id: not assembled", "out of order", "open fill sim-3 records no time: not assembled"}
	if r.Reconciled || len(r.Trades) != 0 || len(r.Open) != 1 || len(r.Issues) != len(want) {
		t.Fatalf("run = %+v, issues %q", r, r.Issues)
	}
	for i, w := range want {
		if !strings.Contains(r.Issues[i], w) {
			t.Fatalf("issue %d = %q, want %q", i, r.Issues[i], w)
		}
	}
	if c := check(t, r, "closed trades"); c.OK {
		t.Fatalf("a close without its id was counted: %+v", c)
	}
}

func TestSummaryReportsSpreadCostPerQuoteCurrency(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"10000","fill_price":"0.8","spread":"0.0002"}`,
		`{"seq":2,"time":"2015-01-05T01:00:00Z","id":"sim-2","state":"filled","instrument":"AUDUSD","action":"close","cause":"strategy","units":"10000","fill_price":"0.801","spread":"0.0002","open_order":"sim-1"}`,
		`{"seq":3,"time":"2015-01-06T00:00:00Z","id":"sim-3","state":"filled","instrument":"USDCAD","action":"open","direction":"long","units":"1000","fill_price":"1.2","spread":"0.0002"}`,
		`{"seq":4,"time":"2015-01-06T01:00:00Z","id":"sim-4","state":"filled","instrument":"USDCAD","action":"close","cause":"strategy","units":"1000","fill_price":"1.2","spread":"0.0002","open_order":"sim-3","pnl":{"amount":"0","currency":"USD"}}`,
	), usdResult(2, 1, 0, 1, "10", ""))
	if !r.Reconciled {
		t.Fatalf("run = %+v", r)
	}
	var out bytes.Buffer
	if err := WriteSummary(&out, Ledger{Version: Version, Runs: []Run{r}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"estimated): 0.2 CAD over 1 of 2 trades", "estimated): 2 USD over 1 of 2 trades"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("summary lacks %q:\n%s", want, out.String())
		}
	}
}

// A result missing a figure reconciliation needs is missing evidence, not zero.
func TestResultWithoutItsFiguresIsNotReconciled(t *testing.T) {
	full := map[string]any{}
	if err := json.Unmarshal(usdResult(0, 0, 0, 0, "0", ""), &full); err != nil {
		t.Fatal(err)
	}
	for _, field := range resultFields {
		for _, value := range []any{nil, "absent"} {
			res := map[string]any{}
			for k, v := range full {
				res[k] = v
			}
			if value == "absent" {
				delete(res, field)
			} else {
				res[field] = nil
			}
			raw, _ := json.Marshal(res)
			r := Assemble(journal(), raw)
			if field == "open" && value == nil {
				if !r.Reconciled {
					t.Fatalf("open: null is no open positions: %+v", r)
				}
				continue
			}
			if r.Assembled || r.Reconciled || len(r.Issues) != 1 || !strings.Contains(r.Issues[0], "lacks "+field) {
				t.Fatalf("%s %v: run = %+v", field, value, r)
			}
		}
	}
}
