package ledger

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// WritePathsSummary writes a short human summary of p: per run, its data
// identity, its trades grouped by outcome and exit cause, the flags, and the
// positions still open.
func WritePathsSummary(w io.Writer, p Paths) error {
	pr := &printer{w: w}
	pr.f("Trade paths v%d (ledger v%d): %s (%s, %s %s), evidence %s\n", p.Version, p.LedgerVersion,
		p.Experiment, p.Package, p.Instrument, p.Interval, p.Evidence)
	pr.f("  %s\n  %s\n", p.PathBasis, p.BarBasis)
	for _, s := range p.Problems {
		pr.f("  problem: %s\n", s)
	}
	measured := 0
	for _, r := range p.Runs {
		if r.Measured {
			measured++
		}
		pr.pathRun(r)
	}
	pr.f("\n%d of %d runs measured.\n", measured, len(p.Runs))
	return pr.err
}

func (p *printer) pathRun(r RunPaths) {
	p.f("\n%s %s %s %s\n", r.RunID, r.Phase, windowString(r.Window), params(r.Params))
	if d := r.Data; d != nil {
		state := "matches the run's data check"
		if d.Fingerprint != d.Recorded {
			state = "DOES NOT MATCH the run's data check " + d.Recorded
		}
		p.f("  bars: %s, %d bars as of %s, fingerprint %s %s; %d gap(s)\n", d.Source, d.Bars,
			d.AsOf.Format(time.RFC3339), d.Fingerprint, state, len(d.Gaps))
	}
	if !r.Measured {
		for _, s := range r.Issues {
			p.f("  not measured: %s\n", s)
		}
		return
	}
	for _, n := range r.Notes {
		p.f("  note: %s\n", n)
	}
	unmeasured := 0
	for _, t := range r.Trades {
		if !t.Measured {
			unmeasured++
		}
	}
	p.f("  %d closed trades, %d measured; distances in price per unit, %s money on the entry units\n",
		len(r.Trades), len(r.Trades)-unmeasured, r.Quote)
	tw := tabwriter.NewWriter(p.w, 0, 0, 2, ' ', tabwriter.AlignRight)
	row := func(cols ...string) {
		if p.err == nil {
			_, p.err = fmt.Fprintf(tw, "  %s\t\n", strings.Join(cols, "\t"))
		}
	}
	row("group", "trades", "mean MFE", "median MFE", "mean MAE", "median MAE", "mean giveback", "median giveback", "mean hold h",
		"hold h p50/p90", "to MFE h p50/p90", "to MAE h p50/p90", "bounded")
	for _, g := range r.Groups {
		row(g.By+"="+g.Key, fmt.Sprint(g.Trades), g.MeanMFE, g.MedianMFE, g.MeanMAE, g.MedianMAE, g.MeanGiveback,
			g.MedianGiveback, g.MeanHoldHours, midAndTail(g.Hold, g.Trades), midAndTail(g.TimeToMFE, g.Trades), midAndTail(g.TimeToMAE, g.Trades),
			fmt.Sprint(g.ExitInside))
	}
	if p.err == nil {
		p.err = tw.Flush()
	}
	flags := map[string]int{}
	for _, t := range r.Trades {
		for _, f := range t.Flags {
			flags[f]++
		}
	}
	for _, f := range slices.Sorted(maps.Keys(flags)) {
		p.f("  %d trade(s): %s\n", flags[f], f)
	}
	for _, o := range r.Open {
		mfe, mae := "-", "-"
		if o.MFE != nil {
			mfe, mae = o.MFE.Price, o.MAE.Price
		}
		bounds := ""
		if o.MFEBound != nil {
			bounds = fmt.Sprintf(" (bounds %s, %s)", o.MFEBound.Price, o.MAEBound.Price)
		}
		p.f("  open at the end: %s %s from %s @ %s, MFE %s, MAE %s to the last bar%s\n", o.Side, o.Units,
			o.EntryTime.Format(time.RFC3339), o.EntryPrice, mfe, mae, bounds)
		for _, f := range o.Flags {
			if f != FlagOpen {
				p.f("    %s\n", f)
			}
		}
	}
}

// midAndTail is a percentile set's median and 90th percentile, in hours, with
// its sample count when it is fewer than the group's trades.
func midAndTail(p Percentiles, trades int) string {
	if p.N == 0 {
		return "-"
	}
	s := hours(p.P50) + "/" + hours(p.P90)
	if p.N < trades {
		s += fmt.Sprintf(" n=%d", p.N)
	}
	return s
}

// hours writes seconds as hours to one decimal place, exactly.
func hours(s int64) string {
	tenths := (s*10 + 1800) / 3600 // rounded half up; seconds are never negative
	return fmt.Sprintf("%d.%d", tenths/10, tenths%10)
}
