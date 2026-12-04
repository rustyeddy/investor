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

// WriteEntriesSummary writes a short human summary of x: per run, the bars it
// was measured on and its trades grouped by each entry feature.
func WriteEntriesSummary(w io.Writer, x Entries) error {
	p := &printer{w: w}
	p.f("Entry conditions v%d (ledger v%d): %s (%s, %s %s), evidence %s\n", x.Version, x.LedgerVersion,
		x.Experiment, x.Package, x.Instrument, x.Interval, x.Evidence)
	p.f("  %s\n  %s\n  %s\n", x.Label, x.CutoffRule, x.ATRRule)
	for _, d := range x.Features {
		p.f("  %s: %s\n", d.Name, d.Definition)
	}
	p.f("  %s\n", x.GroupRule)
	for _, s := range x.Problems {
		p.f("  problem: %s\n", s)
	}
	measured := 0
	for _, r := range x.Runs {
		if r.Measured {
			measured++
		}
		p.entryRun(r)
	}
	p.f("\n%d of %d runs measured.\n", measured, len(x.Runs))
	return p.err
}

func (p *printer) entryRun(r RunEntries) {
	p.f("\n%s %s %s %s\n", r.RunID, r.Phase, windowString(r.Window), params(r.Params))
	for _, d := range r.Data {
		state := "matches its data check"
		if d.Fingerprint != d.Recorded {
			state = "DOES NOT MATCH its data check " + d.Recorded
		}
		p.f("  bars %s: %s, %d bars as of %s, fingerprint %s %s\n", windowString(d.Window), d.Source, d.Bars,
			d.AsOf.Format(time.RFC3339), d.Fingerprint, state)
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
	missing := map[string]int{}
	for _, t := range r.Trades {
		if t.Missing != "" {
			missing[t.Missing]++
		}
	}
	p.f("  %d closed trades, %d with features; %d open at the end (not grouped)\n", len(r.Trades),
		len(r.Trades)-sumCounts(missing), r.OpenAtEnd)
	for _, m := range slices.Sorted(maps.Keys(missing)) {
		p.f("  %d trade(s) without features: %s\n", missing[m], m)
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
	for _, fg := range r.Groups {
		p.f("  %s\n", fg.Feature)
		tw := tabwriter.NewWriter(p.w, 0, 0, 2, ' ', tabwriter.AlignRight)
		row := func(cols ...string) {
			if p.err == nil {
				_, p.err = fmt.Fprintf(tw, "    %s\t\n", strings.Join(cols, "\t"))
			}
		}
		row("group", "range", "trades", "W/L/E", "realized", "mean", "trade share", "loss share")
		for _, g := range fg.Groups {
			row(g.Group, g.Range, fmt.Sprint(g.Trades), fmt.Sprintf("%d/%d/%d", g.Wins, g.Losses, g.BreakEven),
				g.Realized.Amount+" "+g.Realized.Currency, g.Mean, g.TradeShare, g.LossShare)
		}
		if p.err == nil {
			p.err = tw.Flush()
		}
	}
}

func sumCounts(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}
