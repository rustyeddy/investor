package ledger

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rustyeddy/trader/marketdata"

	"github.com/rustyeddy/investor/internal/market"
	"github.com/rustyeddy/investor/internal/portfolio"
	"github.com/rustyeddy/investor/internal/wfa"
)

// rising is n hourly bars from hour 0, each bid 0.00010 above the last with a
// 0.00040 range; the ask is 0.0002 above the bid.
func rising(n int) []marketdata.Bar {
	var bars []marketdata.Bar
	for k := 0; k < n; k++ {
		o := 1.0 + float64(k)*0.0001
		f := func(x float64) string { return fmt.Sprintf("%.5f", x) }
		bars = append(bars, hbar(k, f(o), f(o+0.0003), f(o-0.0001), f(o+0.0001)))
	}
	return bars
}

// Each true range is 0.0004 (high − low, the previous close inside it), so
// ATR(14) is 0.0004; the spread is 0.0002; the SMA(20) rises 0.0001 a bar.
func TestEntryFeaturesOnAKnownSeries(t *testing.T) {
	bars := rising(30)
	f, err := entryFeatures(bars, at(24), true)
	if err != nil {
		t.Fatal(err)
	}
	// Decided on bar 24, so the cutoff is 25:00 and bars 0-24 are used.
	if !f.decision.Equal(at(24)) || !f.cutoff.Equal(at(25)) || !f.first.Equal(at(0)) || f.spreadATR != "0.5" || f.slopeATR != "1.25" {
		t.Fatalf("features = %+v", f)
	}
	short, _ := entryFeatures(bars, at(24), false)
	if short.slopeATR != "-1.25" || short.spreadATR != f.spreadATR || short.atrPct != f.atrPct {
		t.Fatalf("short = %+v", short)
	}
}

// The issue's guard: nothing available after the cutoff can change a feature,
// including the bar the entry fills in, which opens at the cutoff.
func TestLaterBarsCannotInfluenceEntryFeatures(t *testing.T) {
	bars := rising(30)
	cutoff := at(25)
	want, err := entryFeatures(bars, at(24), true)
	if err != nil {
		t.Fatal(err)
	}
	changed := slices.Clone(rising(30))
	for k := range changed {
		if changed[k].AvailableAt.After(cutoff) { // bar 25 (the fill's bar) and later
			changed[k] = hbar(k, "2.00000", "2.50000", "1.50000", "2.40000")
		}
	}
	got, err := entryFeatures(changed, at(24), true)
	if err != nil || got != want {
		t.Fatalf("a later bar changed the features: %+v vs %+v (%v)", got, want, err)
	}
	// Changing a bar that was available does change them.
	changed[24] = hbar(24, "1.00240", "1.01000", "1.00200", "1.00900")
	if moved, _ := entryFeatures(changed, at(24), true); moved == want {
		t.Fatal("the decision bar did not count")
	}
}

// Availability is checked bar by bar: a bar that opened before the decision but
// became available after it is skipped, so changing it changes nothing.
func TestALateAvailableBarIsSkipped(t *testing.T) {
	late := func(price string) []marketdata.Bar {
		bars := rising(40)
		bars[30] = hbar(30, price, price, price, price)
		bars[30].AvailableAt = at(36) // after the cutoff at 35:00
		return bars
	}
	a, err := entryFeatures(late("1.00300"), at(34), true)
	if err != nil {
		t.Fatal(err)
	}
	b, err := entryFeatures(late("1.90000"), at(34), true)
	if err != nil || a != b || !a.first.Equal(at(9)) {
		t.Fatalf("an unavailable bar counted: %+v vs %+v (%v)", a, b, err)
	}
}

// A resting entry decided on bar 30 that fills at 33:00 is profiled at its
// decision: the bars it waited through and the one it filled in do not count.
func TestADelayedFillIsProfiledAtItsDecision(t *testing.T) {
	trade := func(bars []marketdata.Bar) EntryTrade {
		win := wfa.Money{Amount: "5", Currency: "USD"}
		run := Run{AccountCurrency: "USD", Trades: []Trade{{Instrument: "AUDUSD", Side: "long",
			Entry: Fill{ID: "e", Time: at(33)}, Request: &Request{Time: at(30), Type: "limit"}, Realized: &win}}}
		var re RunEntries
		measureEntries(&re, run, "AUDUSD", bars, nil)
		return re.Trades[0]
	}
	bars := rising(40)
	want := trade(bars)
	for k := 31; k <= 33; k++ {
		bars[k] = hbar(k, "1.50000", "1.60000", "1.40000", "1.55000")
	}
	got := trade(bars)
	if got.Missing != "" || !got.Cutoff.Equal(at(31)) || !got.DecisionBar.Equal(at(30)) || got.RequestType != "limit" ||
		got.SpreadATR != want.SpreadATR || got.ATRPct != want.ATRPct || got.SlopeATR != want.SlopeATR ||
		!slices.Contains(got.Flags, "did not fill at the open of the bar after its decision bar") {
		t.Fatalf("delayed fill: %+v vs %+v", got, want)
	}
}

// A trade on another instrument, or without a recorded request, has no features.
func TestEntriesNeedTheInstrumentAndARequest(t *testing.T) {
	win := wfa.Money{Amount: "5", Currency: "USD"}
	run := Run{AccountCurrency: "USD", Trades: []Trade{
		{Instrument: "USDCAD", Side: "long", Entry: Fill{ID: "a", Time: at(25)}, Request: &Request{Time: at(24)}, Realized: &win},
		{Instrument: "AUDUSD", Side: "long", Entry: Fill{ID: "b", Time: at(25)}, Realized: &win},
		{Instrument: "AUDUSD", Side: "long", Entry: Fill{ID: "c", Time: at(25)}, Request: &Request{Time: at(24), Type: "market"}, Realized: &win},
	}}
	var re RunEntries
	measureEntries(&re, run, "AUDUSD", rising(30), nil)
	// Across a closure the next bar opens later than the cutoff: still the next open, not flagged.
	closed := rising(30)
	for k := 25; k < 30; k++ {
		closed[k].Time, closed[k].AvailableAt = closed[k].Time.Add(48*time.Hour), closed[k].AvailableAt.Add(48*time.Hour)
	}
	var weekend RunEntries
	friday := Run{AccountCurrency: "USD", Trades: []Trade{{Instrument: "AUDUSD", Side: "long", Entry: Fill{ID: "d", Time: closed[25].Time},
		Request: &Request{Time: at(24), Type: "market"}, Realized: &win}}}
	measureEntries(&weekend, friday, "AUDUSD", closed, nil)
	if wt := weekend.Trades[0]; wt.Missing != "" || len(wt.Flags) != 0 || !wt.Cutoff.Equal(at(25)) {
		t.Fatalf("weekend entry: %+v", wt)
	}
	if re.Trades[0].Missing != "instrument USDCAD, not the verified series' AUDUSD" ||
		!strings.Contains(re.Trades[1].Missing, "no request for the entry order") ||
		re.Trades[2].Missing != "" || len(re.Trades[2].Flags) != 0 || !re.Trades[2].Cutoff.Equal(at(25)) {
		t.Fatalf("trades = %+v", re.Trades)
	}
}

func TestEntryFeaturesNeedHistoryAndPrices(t *testing.T) {
	if _, err := entryFeatures(rising(30), at(23), true); err == nil || !strings.Contains(err.Error(), "24 bars available at the cutoff; the features need 25") {
		t.Fatalf("short history: %v", err)
	}
	if _, err := entryFeatures(rising(30), at(24).Add(30*time.Minute), true); err == nil || !strings.Contains(err.Error(), "no verified bar opened at the decision time") {
		t.Fatalf("no decision bar: %v", err)
	}
	bars := rising(30)
	bars[10].Mid = marketdata.OHLC{}
	if _, err := entryFeatures(bars, at(24), true); err == nil || !strings.Contains(err.Error(), "no mid prices") {
		t.Fatalf("no mid: %v", err)
	}
	bars = rising(30)
	bars[24].Ask = marketdata.OHLC{}
	if _, err := entryFeatures(bars, at(24), true); err == nil || !strings.Contains(err.Error(), "no spread") {
		t.Fatalf("no ask: %v", err)
	}
}

func entryTrade(v, realized string) EntryTrade {
	return EntryTrade{SpreadATR: v, Realized: &wfa.Money{Amount: realized, Currency: "USD"}}
}

func TestTercilesLossShareAndMissing(t *testing.T) {
	trades := []EntryTrade{
		entryTrade("0.1", "-10"), entryTrade("0.2", "5"), entryTrade("0.3", "-30"),
		entryTrade("0.4", "0"), entryTrade("0.5", "-60"), entryTrade("0.6", "20"),
		{Missing: "too early", Realized: &wfa.Money{Amount: "-100", Currency: "USD"}},
	}
	fg := groupBy(FeatureSpreadATR, trades, "USD")
	if len(fg.Cuts) != 2 || fg.Cuts[0] != "0.2" || fg.Cuts[1] != "0.4" || len(fg.Groups) != 4 {
		t.Fatalf("groups = %+v", fg)
	}
	low, mid, high, missing := fg.Groups[0], fg.Groups[1], fg.Groups[2], fg.Groups[3]
	if low.Group != "low" || low.Trades != 2 || low.Realized.Amount != "-5" || low.LossShare != "0.05" || low.Wins != 1 || low.Losses != 1 {
		t.Fatalf("low = %+v", low)
	}
	if mid.Trades != 2 || mid.BreakEven != 1 || mid.LossShare != "0.15" || high.LossShare != "0.3" || high.Range != "> 0.4" {
		t.Fatalf("mid %+v high %+v", mid, high)
	}
	if missing.Group != "missing" || missing.LossShare != "0.5" || missing.TradeShare != "0.14285714" {
		t.Fatalf("missing = %+v", missing)
	}
	if one := groupBy(FeatureSpreadATR, trades[:2], "USD"); len(one.Cuts) != 0 || one.Groups[0].Group != "all" || one.Groups[0].Trades != 2 {
		t.Fatalf("two trades = %+v", one)
	}
}

// entriesPortfolio copies WFA-01 as "n-oos2015" with its data checks set to
// fingerprint hist (the training window) and win (the test window).
func entriesPortfolio(t *testing.T, hist, win []marketdata.Bar) *portfolio.Repo {
	t.Helper()
	root := copyPortfolio(t)
	variantOf(t, root, "backtests/emax/EURUSD/H1/n/oos2015", "n-oos2015", "n", func(m map[string]any) {
		for _, d := range m["data"].([]any) {
			d := d.(map[string]any)
			if d["phase"] == "oos" {
				d["fingerprint"] = market.Fingerprint(win)
			} else {
				d["fingerprint"] = market.Fingerprint(hist)
			}
		}
	})
	r, err := portfolio.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func dated(b marketdata.Bar, t time.Time) marketdata.Bar {
	b.Time, b.AvailableAt = t, t.Add(time.Hour)
	return b
}

func TestBuildEntriesVerifiesHistoryAndWindow(t *testing.T) {
	hist := []marketdata.Bar{dated(hbar(0, "1.10000", "1.10100", "1.09900", "1.10050"), utc("2014-12-31T10:00:00Z"))}
	win := []marketdata.Bar{dated(hbar(0, "1.10000", "1.10100", "1.09900", "1.10050"), utc("2015-01-02T00:00:00Z"))}
	repo := entriesPortfolio(t, hist, win)
	all := append(slices.Clone(hist), win...)
	x, err := BuildEntries(context.Background(), repo, "n-oos2015", fixtureSource(all))
	if err != nil {
		t.Fatal(err)
	}
	r := x.Runs[0]
	if x.Version != EntriesVersion || x.Label != Exploratory || !r.Measured || len(r.Data) != 2 || r.Data[0].Bars != 1 ||
		r.Data[1].Fingerprint != r.Data[1].Recorded || len(r.Trades) != 172 || r.OpenAtEnd != 1 || EntriesVerdict(x) != nil {
		t.Fatalf("run = %+v", r)
	}
	// Two bars are not enough history for any trade: every one is missing, and
	// the groups say so.
	if r.Trades[0].Missing == "" || len(r.Groups) != 3 || r.Groups[0].Groups[0].Group != "missing" || r.Groups[0].Groups[0].Trades != 172 {
		t.Fatalf("groups = %+v", r.Groups)
	}

	// History whose bars differ from the training check is left out and noted;
	// the window is still measured.
	other := slices.Clone(all)
	other[0].Volume = 9
	x, _ = BuildEntries(context.Background(), repo, "n-oos2015", fixtureSource(other))
	if r := x.Runs[0]; !r.Measured || len(r.Data) != 1 || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "history before the window is not used") {
		t.Fatalf("unverified history = %+v", r)
	}
	// A window whose bars differ is not measured.
	other = slices.Clone(all)
	other[1].Volume = 9
	x, _ = BuildEntries(context.Background(), repo, "n-oos2015", fixtureSource(other))
	if r := x.Runs[0]; r.Measured || !strings.Contains(r.Issues[0], "not the run's data") || EntriesVerdict(x) == nil {
		t.Fatalf("unverified window = %+v", r)
	}

	var out bytes.Buffer
	if err := WriteEntriesSummary(&out, x); err != nil || !strings.Contains(out.String(), "Exploratory") || !strings.Contains(out.String(), "not measured") {
		t.Fatalf("summary: %v\n%s", err, out.String())
	}
}

// The ledger keeps the entry order's requested line, for trades and positions.
func TestLedgerRecordsTheEntryRequest(t *testing.T) {
	r := Assemble(journal(
		`{"seq":1,"time":"2015-01-05T00:00:00Z","order":1,"state":"requested","instrument":"AUDUSD","action":"open","direction":"long","type":"limit"}`,
		`{"seq":2,"time":"2015-01-05T03:00:00Z","order":1,"id":"sim-1","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"10","fill_price":"0.8"}`,
		`{"seq":3,"time":"2015-01-05T04:00:00Z","order":2,"id":"sim-2","state":"filled","instrument":"AUDUSD","action":"close","direction":"long","cause":"strategy","units":"10","fill_price":"0.8","open_order":"sim-1"}`,
		`{"seq":4,"time":"2015-01-05T05:00:00Z","order":3,"id":"sim-3","state":"filled","instrument":"AUDUSD","action":"open","direction":"long","units":"10","fill_price":"0.8"}`,
	), usdResult(1, 0, 0, 1, "0", `[{"instrument":"AUDUSD","direction":"long","units":"10","entry_price":"0.8"}]`))
	if !r.Reconciled || r.Trades[0].Request == nil || *r.Trades[0].Request != (Request{Time: utc("2015-01-05T00:00:00Z"), Type: "limit"}) ||
		r.Open[0].Request != nil {
		t.Fatalf("run = %+v", r)
	}
}
