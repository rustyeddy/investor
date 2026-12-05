package ledger

import (
	"bytes"
	"context"
	"errors"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rustyeddy/trader/marketdata"
	"github.com/rustyeddy/trader/num"

	"github.com/rustyeddy/investor/internal/market"
	"github.com/rustyeddy/investor/internal/portfolio"
	"github.com/rustyeddy/investor/internal/wfa"
)

var hour0 = utc("2015-01-05T00:00:00Z")

func at(k int) time.Time { return hour0.Add(time.Duration(k) * time.Hour) }

// hbar is hour k's bar with the given bid OHLC; the ask is 0.0002 above it.
func hbar(k int, o, h, l, c string) marketdata.Bar {
	ask := func(s string) num.Price {
		r, _ := new(big.Rat).SetString(s)
		return num.MustParsePrice(r.Add(r, big.NewRat(2, 10000)).FloatString(5))
	}
	b := marketdata.Bar{Time: at(k), AvailableAt: at(k + 1),
		Bid: marketdata.OHLC{Open: num.MustParsePrice(o), High: num.MustParsePrice(h), Low: num.MustParsePrice(l), Close: num.MustParsePrice(c)},
		Ask: marketdata.OHLC{Open: ask(o), High: ask(h), Low: ask(l), Close: ask(c)}}
	b.Mid, _ = marketdata.MidOf(b.Bid, b.Ask)
	return b
}

// fiveBars is a small hourly series; bar 3 is missing.
func fiveBars() ([]marketdata.Bar, map[time.Time]int) {
	bars := []marketdata.Bar{
		hbar(0, "1.00000", "1.00300", "0.99900", "1.00200"),
		hbar(1, "1.00200", "1.00800", "1.00100", "1.00700"),
		hbar(2, "1.00700", "1.00750", "0.99500", "0.99600"),
		hbar(4, "0.99600", "1.00100", "0.99400", "1.00000"),
		hbar(5, "1.00000", "1.00500", "0.99900", "1.00400"),
	}
	idx := map[time.Time]int{}
	for k, b := range bars {
		idx[b.Time] = k
	}
	return bars, idx
}

func pathFill(id string, k int, units, price string) Fill {
	return Fill{ID: id, Time: at(k), Units: units, Price: price}
}

func fiveSeries(gaps []market.Gap) series {
	bars, _ := fiveBars()
	return series{instrument: "AUDUSD", bars: bars, gaps: gaps, end: at(6), quote: "USD"}
}

func trace(t *testing.T, side string, entry Fill, exits []Fill, closed bool, gaps []market.Gap) TradePath {
	t.Helper()
	return tracePath(fiveSeries(gaps), "AUDUSD", side, entry.Units, entry, exits, closed)
}

// A long enters at bar 0's ask open and exits at bar 2's bid open: bars 0 and 1
// are held whole, on the bid, and bar 2 not at all.
func TestLongPathExitingAtAnOpen(t *testing.T) {
	tp := trace(t, "long", pathFill("e", 0, "1000", "1.00020"), []Fill{pathFill("x", 2, "1000", "1.00700")}, true, nil)
	if !tp.Measured || tp.EntryAt != AtOpen || tp.ExitAt != AtOpen || tp.BarsHeld != 2 || tp.MFEBound != nil || len(tp.Flags) != 0 {
		t.Fatalf("path = %+v", tp)
	}
	// Best bid 1.00800 and worst 0.99900, from 1.00020.
	if tp.MFE.Price != "0.0078" || tp.MAE.Price != "0.0012" || tp.MFE.Money != (wfa.Money{Amount: "7.8", Currency: "USD"}) {
		t.Fatalf("mfe %+v mae %+v", tp.MFE, tp.MAE)
	}
	if tp.Captured.Price != "0.0068" || tp.Giveback.Price != "0.001" || tp.HoldSeconds != 7200 || tp.ExitPrice != "1.007" {
		t.Fatalf("captured %+v giveback %+v", tp.Captured, tp.Giveback)
	}
}

// A short stopped inside bar 2: bars 0 and 1 are held whole on the ask, bar 2
// only from its open to the stop, so its range widens the bounds.
func TestShortPathStoppedInsideABar(t *testing.T) {
	tp := trace(t, "short", pathFill("e", 0, "1000", "1.00000"), []Fill{pathFill("x", 2, "1000", "1.00900")}, true, nil)
	if !tp.Measured || tp.EntryAt != AtOpen || tp.ExitAt != Inside || tp.BarsHeld != 2 || !slices.Contains(tp.Flags, FlagExitInside) {
		t.Fatalf("path = %+v", tp)
	}
	// Core asks: bars 0-1 low 0.99920, high 1.00820; bar 2's open 1.00720; the stop 1.00900.
	if tp.MFE.Price != "0.0008" || tp.MAE.Price != "0.009" {
		t.Fatalf("mfe %+v mae %+v", tp.MFE, tp.MAE)
	}
	// Bar 2's ask runs 0.99520 to 1.00770: the best may have come before the stop.
	if tp.MFEBound.Price != "0.0048" || tp.MAEBound.Price != "0.009" {
		t.Fatalf("bounds %+v %+v", tp.MFEBound, tp.MAEBound)
	}
	if tp.Captured.Price != "-0.009" || tp.Giveback.Price != "0.0098" {
		t.Fatalf("captured %+v giveback %+v", tp.Captured, tp.Giveback)
	}
}

func TestFillsWithoutABarAreNotMeasured(t *testing.T) {
	tp := trace(t, "long", pathFill("e", 0, "1000", "1.00020"), []Fill{pathFill("x", 3, "1000", "0.99600")}, true, nil)
	if tp.Measured || !slices.Contains(tp.Flags, FlagNoExitBar) || tp.MFE != nil {
		t.Fatalf("missing exit bar: %+v", tp)
	}
	tp = trace(t, "long", pathFill("e", 3, "1000", "0.99600"), []Fill{pathFill("x", 4, "1000", "0.99600")}, true, nil)
	if tp.Measured || !slices.Contains(tp.Flags, FlagNoEntryBar) {
		t.Fatalf("missing entry bar: %+v", tp)
	}
}

// An entry that is not at its bar's open leaves that bar to the bounds; an
// entry and exit in one bar hold no whole bar.
func TestBoundaryCases(t *testing.T) {
	tp := trace(t, "long", pathFill("e", 1, "1000", "1.00500"), []Fill{pathFill("x", 2, "1000", "1.00700")}, true, nil)
	if tp.EntryAt != Inside || tp.BarsHeld != 0 || !slices.Contains(tp.Flags, FlagEntryInside) ||
		tp.MFE.Price != "0.002" || tp.MFEBound.Price != "0.003" || tp.MAEBound.Price != "0.004" {
		t.Fatalf("entry inside: %+v %+v %+v", tp, tp.MFEBound, tp.MAEBound)
	}
	tp = trace(t, "long", pathFill("e", 4, "1000", "0.99620"), []Fill{pathFill("x", 4, "1000", "0.99500")}, true, nil)
	if tp.BarsHeld != 0 || !slices.Contains(tp.Flags, FlagSameBar) || !slices.Contains(tp.Flags, FlagExitInside) ||
		tp.MFE.Price != "0" || tp.MAE.Price != "0.0012" || tp.MFEBound.Price != "0.0048" {
		t.Fatalf("same bar: %+v %+v", tp, tp.MFEBound)
	}
	// A fill price outside its bar's range on the exit side is flagged.
	tp = trace(t, "long", pathFill("e", 0, "1000", "1.00020"), []Fill{pathFill("x", 1, "1000", "1.10000")}, true, nil)
	if !slices.Contains(tp.Flags, FlagOffRange) {
		t.Fatalf("off range: %+v", tp)
	}
}

func TestGapsDuringTheHoldAreFlagged(t *testing.T) {
	gaps := []market.Gap{{Kind: "unexplained", Start: at(3), End: at(4), Bars: 1}, {Kind: "closure", Start: at(9), End: at(20), Bars: 11}}
	tp := trace(t, "long", pathFill("e", 2, "1000", "1.00720"), []Fill{pathFill("x", 5, "1000", "1.00000")}, true, gaps)
	if !slices.Contains(tp.Flags, "unexplained gap of 1 bars during the hold: excursions may be understated") ||
		slices.Contains(tp.Flags, "market closure during the hold") {
		t.Fatalf("flags = %q", tp.Flags)
	}
}

// A position still open runs to the last bar, keeps its partial exits as
// prices it traded at, and has no exit or giveback.
func TestOpenPositionAndPartialExits(t *testing.T) {
	tp := trace(t, "long", pathFill("e", 0, "1000", "1.00020"), []Fill{pathFill("x", 1, "400", "1.00500")}, false, nil)
	if !slices.Contains(tp.Flags, FlagOpen) || tp.ExitAt != "" || tp.Captured != nil || tp.Giveback != nil || tp.BarsHeld != 5 ||
		tp.MAE.Price != "0.0062" || !tp.ExitTime.Equal(at(6)) {
		t.Fatalf("open: %+v", tp)
	}
	tp = trace(t, "long", pathFill("e", 0, "1000", "1.00020"), []Fill{pathFill("x1", 1, "400", "1.00500"), pathFill("x2", 2, "600", "1.00700")}, true, nil)
	if !slices.Contains(tp.Flags, FlagPartial) || tp.ExitPrice != "1.0062" || tp.Captured.Price != "0.006" {
		t.Fatalf("partial: %+v %+v", tp, tp.Captured)
	}
}

func TestPathGroupsByOutcomeAndCause(t *testing.T) {
	bars, _ := fiveBars()
	win, loss := wfa.Money{Amount: "6.8", Currency: "USD"}, wfa.Money{Amount: "-9", Currency: "USD"}
	run := Run{Window: wfa.Window{From: at(0), To: at(6)}, Trades: []Trade{
		{Instrument: "AUDUSD", Side: "long", Units: "1000", Entry: pathFill("a", 0, "1000", "1.00020"), Exits: []Fill{pathFill("ax", 2, "1000", "1.00700")}, ExitCause: "strategy", Realized: &win},
		{Instrument: "AUDUSD", Side: "short", Units: "1000", Entry: pathFill("b", 0, "1000", "1.00000"), Exits: []Fill{pathFill("bx", 2, "1000", "1.00900")}, ExitCause: "stop loss", Realized: &loss},
		{Instrument: "AUDUSD", Side: "long", Units: "1000", Entry: pathFill("c", 0, "1000", "1.00020"), Exits: []Fill{pathFill("cx", 3, "1000", "0.99600")}, ExitCause: "stop loss", Realized: &loss},
	}}
	var rp RunPaths
	measure(&rp, run, market.Bars{Instrument: "AUDUSD", Bars: bars}, "USD")
	if !rp.Measured || len(rp.Trades) != 3 || rp.Trades[0].Outcome != Win || rp.Trades[2].Measured {
		t.Fatalf("run = %+v", rp)
	}
	want := map[string]int{"outcome=loss": 1, "outcome=win": 1, "exit_cause=stop loss": 1, "exit_cause=strategy": 1}
	if len(rp.Groups) != 4 {
		t.Fatalf("groups = %+v", rp.Groups)
	}
	for _, g := range rp.Groups {
		if want[g.By+"="+g.Key] != g.Trades {
			t.Fatalf("group %+v", g)
		}
	}
	if g := rp.Groups[0]; g.Key != Loss || g.MeanMFE != "0.0008" || g.MeanGiveback != "0.0098" || g.MeanHoldHours != "2" || g.ExitInside != 1 {
		t.Fatalf("loss group = %+v", g)
	}
	if g := rp.Groups[0]; g.Hold != (Percentiles{N: 1, P25: 7200, P50: 7200, P75: 7200, P90: 7200}) ||
		g.TimeToMAE != (Percentiles{N: 1, P25: 7200, P50: 7200, P75: 7200, P90: 7200}) || g.TimeToMFE != (Percentiles{}) {
		t.Fatalf("loss group percentiles = %+v", g)
	}
}

// pathsPortfolio copies WFA-01 as package "p-oos2015" whose out-of-sample data
// check fingerprints bars, so a fixture source serving bars verifies.
func pathsPortfolio(t *testing.T, bars []marketdata.Bar) *portfolio.Repo {
	t.Helper()
	root := copyPortfolio(t)
	print := market.Fingerprint(bars)
	variantOf(t, root, "backtests/emax/EURUSD/H1/p/oos2015", "p-oos2015", "p", func(m map[string]any) {
		for _, d := range m["data"].([]any) {
			if d := d.(map[string]any); d["phase"] == "oos" {
				d["fingerprint"] = print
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

func fixtureSource(bars []marketdata.Bar) BarSource {
	return func(wfa.Spec) (market.Source, error) {
		return market.Fixture{Series: map[string][]marketdata.Bar{market.FixtureKey("EURUSD", "h1"): bars},
			Coverage: market.Coverage{Complete: true}}, nil
	}
}

func TestBuildPathsVerifiesTheRunsBars(t *testing.T) {
	bars := []marketdata.Bar{hbar(0, "1.10000", "1.10100", "1.09900", "1.10050")}
	bars[0].Time, bars[0].AvailableAt = utc("2015-01-02T00:00:00Z"), utc("2015-01-02T01:00:00Z")
	repo := pathsPortfolio(t, bars)
	ctx := context.Background()

	// The fingerprint matches: the run is measured, but none of its fills has
	// a bar in this one-bar fixture, so every trade is flagged, not measured.
	p, err := BuildPaths(ctx, repo, "p-oos2015", fixtureSource(bars))
	if err != nil {
		t.Fatal(err)
	}
	r := p.Runs[0]
	if p.Version != PathsVersion || len(p.Runs) != 1 || !r.Measured || r.Data.Fingerprint != r.Data.Recorded || r.Data.Bars != 1 ||
		len(r.Trades) != 172 || len(r.Open) != 1 || r.Quote != "USD" || len(r.Notes) != 1 || PathsVerdict(p) != nil {
		t.Fatalf("paths = %+v", r)
	}
	if r.Trades[0].Measured || !slices.Contains(r.Trades[0].Flags, FlagNoEntryBar) || len(r.Groups) != 0 {
		t.Fatalf("trade = %+v", r.Trades[0])
	}

	// Other bars: not the run's data.
	other := slices.Clone(bars)
	other[0].Volume = 7
	p, err = BuildPaths(ctx, repo, "p-oos2015", fixtureSource(other))
	if err != nil || p.Runs[0].Measured || !strings.Contains(p.Runs[0].Issues[0], "not the run's data") || PathsVerdict(p) == nil {
		t.Fatalf("other bars: %v %+v", err, p.Runs)
	}

	// No source.
	p, _ = BuildPaths(ctx, repo, "p-oos2015", func(wfa.Spec) (market.Source, error) { return nil, errors.New("no Trader") })
	if p.Runs[0].Measured || p.Runs[0].Issues[0] != "no bar source: no Trader" {
		t.Fatalf("no source: %+v", p.Runs)
	}

	var out bytes.Buffer
	if err := WritePathsSummary(&out, p); err != nil || !strings.Contains(out.String(), "not measured: no bar source") {
		t.Fatalf("summary: %v\n%s", err, out.String())
	}
}

func TestBuildPathsNeedsAFingerprintedDataCheck(t *testing.T) {
	root := copyPortfolio(t)
	variantOf(t, root, "backtests/emax/EURUSD/H1/q/oos2015", "q-oos2015", "q", func(m map[string]any) { m["data"] = []any{} })
	repo, err := portfolio.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	p, err := BuildPaths(context.Background(), repo, "q-oos2015", fixtureSource(nil))
	if err != nil || p.Runs[0].Measured || !strings.Contains(p.Runs[0].Issues[0], "no fingerprinted data check") {
		t.Fatalf("paths = %v %+v", err, p.Runs)
	}
}

// A partial exit with no bar leaves the whole trade unmeasured, closed or open.
func TestEveryExitNeedsABar(t *testing.T) {
	exits := []Fill{pathFill("x1", 3, "400", "0.99600"), pathFill("x2", 4, "600", "0.99700")}
	tp := trace(t, "long", pathFill("e", 0, "1000", "1.00020"), exits, true, nil)
	if tp.Measured || !slices.Contains(tp.Flags, FlagNoExitBar) || tp.MFE != nil || tp.ExitPrice != "" {
		t.Fatalf("closed: %+v", tp)
	}
	tp = trace(t, "long", pathFill("e", 0, "1000", "1.00020"), exits[:1], false, nil)
	if tp.Measured || !slices.Contains(tp.Flags, FlagNoExitBar) {
		t.Fatalf("open: %+v", tp)
	}
}

// An absent quote side is not a price of zero.
func TestABarWithoutTheNeededSideIsNotMeasured(t *testing.T) {
	s := fiveSeries(nil)
	s.bars[1].Bid = marketdata.OHLC{} // mid-only for a long's exit side
	tp := tracePath(s, "AUDUSD", "long", "1000", pathFill("e", 0, "1000", "1.00020"), []Fill{pathFill("x", 2, "1000", "1.00700")}, true)
	if tp.Measured || tp.MAE != nil || !slices.Contains(tp.Flags, "the bar at 2015-01-05T01:00:00Z has no bid prices: not measured") {
		t.Fatalf("missing bid: %+v", tp)
	}
	s = fiveSeries(nil)
	s.bars[0].Ask = marketdata.OHLC{}
	tp = tracePath(s, "AUDUSD", "long", "1000", pathFill("e", 0, "1000", "1.00020"), []Fill{pathFill("x", 2, "1000", "1.00700")}, true)
	if tp.Measured || !slices.Contains(tp.Flags, "the bar at 2015-01-05T00:00:00Z has no ask prices: not measured") {
		t.Fatalf("missing ask at entry: %+v", tp)
	}
}

// A trade on another instrument is never measured against these bars.
func TestAnotherInstrumentIsNotMeasured(t *testing.T) {
	tp := tracePath(fiveSeries(nil), "USDCAD", "long", "1000", pathFill("e", 0, "1000", "1.00020"), []Fill{pathFill("x", 2, "1000", "1.00700")}, true)
	if tp.Measured || tp.MFE != nil || !slices.Contains(tp.Flags, "instrument USDCAD, not the verified series' AUDUSD: not measured") {
		t.Fatalf("path = %+v", tp)
	}
}

// A fill stamped inside a bar is found in that bar and is never at its open;
// an entry outside its bar's range on its side is flagged.
func TestFillsInsideABarAndEntryRange(t *testing.T) {
	half := pathFill("x", 1, "1000", "1.00500")
	half.Time = at(1).Add(30 * time.Minute)
	tp := trace(t, "long", pathFill("e", 0, "1000", "1.00020"), []Fill{half}, true, nil)
	if !tp.Measured || tp.ExitAt != Inside || tp.BarsHeld != 1 || tp.MFEBound.Price != "0.0078" {
		t.Fatalf("exit at 00:30: %+v", tp)
	}
	tp = trace(t, "long", pathFill("e", 0, "1000", "1.20000"), []Fill{pathFill("x", 2, "1000", "1.00700")}, true, nil)
	if !slices.Contains(tp.Flags, FlagOffRange) || tp.EntryAt != Inside {
		t.Fatalf("entry off range: %+v", tp)
	}
	// An ask entry at the ask's open is not flagged for the spread.
	tp = trace(t, "long", pathFill("e", 0, "1000", "1.00020"), []Fill{pathFill("x", 2, "1000", "1.00700")}, true, nil)
	if slices.Contains(tp.Flags, FlagOffRange) {
		t.Fatalf("spread flagged: %+v", tp)
	}
}

// The summary keeps an open position's warnings.
func TestSummaryPrintsOpenPositionFlags(t *testing.T) {
	open := trace(t, "long", pathFill("e", 0, "1000", "1.00500"), nil, false, nil)
	rp := RunPaths{RunID: "run_x", Measured: true, Quote: "USD", Open: []TradePath{open}}
	var out bytes.Buffer
	if err := WritePathsSummary(&out, Paths{Runs: []RunPaths{rp}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "    "+FlagEntryInside) || !strings.Contains(out.String(), "(bounds ") {
		t.Fatalf("summary:\n%s", out.String())
	}
}

func secs(p *int64) int64 {
	if p == nil {
		return -1
	}
	return *p
}

// Time to MFE and MAE: a bar's extreme is dated to its opening time, an exit
// fill to its own time, a zero excursion to the entry.
func TestTimeToExcursions(t *testing.T) {
	// Long, exit at bar 2's open: the worst bid (0.99900) is in bar 0, the best
	// (1.00800) in bar 1.
	tp := trace(t, "long", pathFill("e", 0, "1000", "1.00020"), []Fill{pathFill("x", 2, "1000", "1.00700")}, true, nil)
	if secs(tp.TimeToMAE) != 0 || secs(tp.TimeToMFE) != 3600 {
		t.Fatalf("long: mfe at %d, mae at %d", secs(tp.TimeToMFE), secs(tp.TimeToMAE))
	}
	// Short stopped inside bar 2 at 1.00900: the worst is the stop fill itself,
	// above bar 2's ask high, so it is timed. Bar 2's ask low (0.99520) beats the
	// exact MFE and may have come before the stop: the MFE is bounded, not timed.
	tp = trace(t, "short", pathFill("e", 0, "1000", "1.00000"), []Fill{pathFill("x", 2, "1000", "1.00900")}, true, nil)
	if tp.TimeToMFE != nil || secs(tp.TimeToMAE) != 7200 || tp.MFE.Price != "0.0008" || tp.MFEBound.Price != "0.0048" {
		t.Fatalf("short: mfe %+v at %v, mae at %d", tp.MFE, tp.TimeToMFE, secs(tp.TimeToMAE))
	}
	// A take-profit at 01:30 at bar 1's bid high is the best price, dated to the
	// fill, not its bar: the bar's equal high is that fill's first touch.
	s := fiveSeries(nil)
	s.bars[1] = hbar(1, "1.00200", "1.00500", "1.00100", "1.00400")
	half := pathFill("x", 1, "1000", "1.00500")
	half.Time = at(1).Add(30 * time.Minute)
	half.Cause = "take profit"
	tp = tracePath(s, "AUDUSD", "long", "1000", pathFill("e", 0, "1000", "1.00020"), []Fill{half}, true)
	if tp.MFE.Price != "0.0048" || tp.MFEBound.Price != "0.0048" || secs(tp.TimeToMFE) != 5400 {
		t.Fatalf("fill extreme: %+v at %d", tp.MFE, secs(tp.TimeToMFE))
	}
	// The same fill from a margin closeout at the bar's close (equal to its
	// high) need not be the first touch: the high may have come earlier.
	s.bars[1] = hbar(1, "1.00200", "1.00500", "1.00100", "1.00500")
	half.Cause = "margin closeout"
	tp = tracePath(s, "AUDUSD", "long", "1000", pathFill("e", 0, "1000", "1.00020"), []Fill{half}, true)
	if tp.MFE.Price != "0.0048" || tp.TimeToMFE != nil {
		t.Fatalf("closeout tie: %+v at %v", tp.MFE, tp.TimeToMFE)
	}
	// An earlier whole bar at the same price resolves the tie, whatever the exit.
	s.bars[0] = hbar(0, "1.00000", "1.00500", "0.99900", "1.00200")
	tp = tracePath(s, "AUDUSD", "long", "1000", pathFill("e", 0, "1000", "1.00020"), []Fill{half}, true)
	if tp.MFE.Price != "0.0048" || secs(tp.TimeToMFE) != 0 {
		t.Fatalf("earlier tie: %+v at %v", tp.MFE, tp.TimeToMFE)
	}
	// A partly held entry bar that reaches the extreme may have done so first.
	tp = trace(t, "long", pathFill("e", 1, "1000", "1.00500"), []Fill{pathFill("x", 2, "1000", "1.00700")}, true, nil)
	if tp.TimeToMFE != nil || tp.TimeToMAE != nil {
		t.Fatalf("entry inside: mfe at %v, mae at %v", tp.TimeToMFE, tp.TimeToMAE)
	}
	// A long whose bids never reached its entry had no favorable excursion: zero, at the entry.
	s = fiveSeries(nil)
	s.bars[2] = hbar(2, "1.00700", "1.00700", "0.99500", "0.99600")
	tp = tracePath(s, "AUDUSD", "long", "1000", pathFill("e", 2, "1000", "1.00720"), []Fill{pathFill("x", 4, "1000", "0.99600")}, true)
	if tp.MFE.Price != "0" || secs(tp.TimeToMFE) != 0 || secs(tp.TimeToMAE) != 0 { // the worst bid is in the entry bar
		t.Fatalf("zero mfe: %+v at %d, mae at %d", tp.MFE, secs(tp.TimeToMFE), secs(tp.TimeToMAE))
	}
	// An open position is timed to the last bar it reached.
	tp = trace(t, "long", pathFill("e", 0, "1000", "1.00020"), nil, false, nil)
	if secs(tp.TimeToMFE) != 3600 || secs(tp.TimeToMAE) != 4*3600 {
		t.Fatalf("open: mfe at %d, mae at %d", secs(tp.TimeToMFE), secs(tp.TimeToMAE))
	}
	// An unmeasured trade has no times.
	tp = trace(t, "long", pathFill("e", 3, "1000", "0.99600"), []Fill{pathFill("x", 4, "1000", "0.99600")}, true, nil)
	if tp.TimeToMFE != nil || tp.TimeToMAE != nil {
		t.Fatalf("unmeasured: %+v", tp)
	}
}

// Equal highs on two bars date the MFE to the first.
func TestTimeToExcursionTiesTakeTheEarlierBar(t *testing.T) {
	s := fiveSeries(nil)
	s.bars[2] = hbar(2, "1.00700", "1.00800", "1.00600", "1.00700") // the same high as bar 1
	tp := tracePath(s, "AUDUSD", "long", "1000", pathFill("e", 0, "1000", "1.00020"), []Fill{pathFill("x", 4, "1000", "0.99600")}, true)
	if tp.MFE.Price != "0.0078" || secs(tp.TimeToMFE) != 3600 {
		t.Fatalf("tie: %+v at %d", tp.MFE, secs(tp.TimeToMFE))
	}
}

func TestPercentilesByNearestRank(t *testing.T) {
	if p := percentiles(nil); p != (Percentiles{}) {
		t.Fatalf("empty = %+v", p)
	}
	if p := percentiles([]int64{7}); p != (Percentiles{N: 1, P25: 7, P50: 7, P75: 7, P90: 7}) {
		t.Fatalf("one = %+v", p)
	}
	if p := percentiles([]int64{9, 3}); p != (Percentiles{N: 2, P25: 3, P50: 3, P75: 9, P90: 9}) {
		t.Fatalf("two = %+v", p)
	}
	ten := []int64{100, 90, 80, 70, 60, 50, 40, 30, 20, 10}
	if p := percentiles(ten); p != (Percentiles{N: 10, P25: 30, P50: 50, P75: 80, P90: 90}) || ten[0] != 100 {
		t.Fatalf("ten = %+v (input changed: %v)", p, ten)
	}
	if midAndTail(Percentiles{N: 2, P50: 3600, P90: 7200}, 3) != "1.0/2.0 n=2" || midAndTail(Percentiles{N: 3, P50: 3600, P90: 7200}, 3) != "1.0/2.0" ||
		midAndTail(Percentiles{}, 3) != "-" {
		t.Fatal("midAndTail")
	}
	if hours(5400) != "1.5" || hours(1799) != "0.5" || hours(0) != "0.0" {
		t.Fatalf("hours = %s %s %s", hours(5400), hours(1799), hours(0))
	}
}
