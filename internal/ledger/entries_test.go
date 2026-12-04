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
	f, err := entryFeatures(bars, at(25), true)
	if err != nil {
		t.Fatal(err)
	}
	// Available at 25:00 are bars 0-24; the decision bar is bar 24.
	if !f.decision.Equal(at(24)) || !f.first.Equal(at(0)) || f.spreadATR != "0.5" || f.slopeATR != "1.25" {
		t.Fatalf("features = %+v", f)
	}
	short, _ := entryFeatures(bars, at(25), false)
	if short.slopeATR != "-1.25" || short.spreadATR != f.spreadATR || short.atrPct != f.atrPct {
		t.Fatalf("short = %+v", short)
	}
}

// The issue's guard: nothing available after the cutoff can change a feature,
// including the bar the entry fills in, which opens at the cutoff.
func TestLaterBarsCannotInfluenceEntryFeatures(t *testing.T) {
	bars := rising(30)
	cutoff := at(25)
	want, err := entryFeatures(bars, cutoff, true)
	if err != nil {
		t.Fatal(err)
	}
	changed := slices.Clone(rising(30))
	for k := range changed {
		if changed[k].AvailableAt.After(cutoff) { // bar 25 (the fill's bar) and later
			changed[k] = hbar(k, "2.00000", "2.50000", "1.50000", "2.40000")
		}
	}
	got, err := entryFeatures(changed, cutoff, true)
	if err != nil || got != want {
		t.Fatalf("a later bar changed the features: %+v vs %+v (%v)", got, want, err)
	}
	// Changing a bar that was available does change them.
	changed[24] = hbar(24, "1.00240", "1.01000", "1.00200", "1.00900")
	if moved, _ := entryFeatures(changed, cutoff, true); moved == want {
		t.Fatal("the decision bar did not count")
	}
}

func TestEntryFeaturesNeedHistoryAndPrices(t *testing.T) {
	if _, err := entryFeatures(rising(30), at(24), true); err == nil || !strings.Contains(err.Error(), "24 bars available at the cutoff; the features need 25") {
		t.Fatalf("short history: %v", err)
	}
	bars := rising(30)
	bars[10].Mid = marketdata.OHLC{}
	if _, err := entryFeatures(bars, at(25), true); err == nil || !strings.Contains(err.Error(), "no mid prices") {
		t.Fatalf("no mid: %v", err)
	}
	bars = rising(30)
	bars[24].Ask = marketdata.OHLC{}
	if _, err := entryFeatures(bars, at(25), true); err == nil || !strings.Contains(err.Error(), "no spread") {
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
