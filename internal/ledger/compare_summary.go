package ledger

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/rustyeddy/investor/internal/wfa"
)

// WriteComparison writes c side by side: per window, each run's figures and
// the difference, then what differs in the runs' setup, then the aggregate.
func WriteComparison(w io.Writer, c RunComparison) error {
	p := &printer{w: w}
	p.f("Run comparison v%d (ledger v%d)\n", c.Version, c.LedgerVersion)
	p.f("  baseline %s: %d experiment(s), stops %s\n", c.Baseline.ID, len(c.Baseline.Experiments), c.Baseline.Stops)
	p.f("  variant  %s: %d experiment(s), stops %s\n", c.Variant.ID, len(c.Variant.Experiments), c.Variant.Stops)
	for _, u := range c.Unmatched {
		p.f("  unmatched: %s %s has %s, which the other side does not\n", u.Side, u.Experiment, windowString(u.Window))
	}
	for _, a := range c.Windows {
		p.window(a)
	}
	if ag := c.Aggregate; ag != nil {
		p.aggregate(ag)
	}
	return p.err
}

func (p *printer) window(a Aligned) {
	state := a.Comparability
	switch a.Comparability {
	case NotComparable:
		state = "NOT COMPARABLE"
	case Unverified:
		state = "unverified: neither archive records " + strings.Join(a.Unverified, "; ")
	}
	p.f("\nWindow %s: %s\n", windowString(a.Window), state)
	b, v, d := a.Baseline, a.Variant, a.Delta
	tw := tabwriter.NewWriter(p.w, 0, 0, 2, ' ', 0)
	row := func(name, x, y, dd string) {
		if p.err == nil {
			_, p.err = fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", name, x, y, dd)
		}
	}
	row("", "baseline", "variant", "variant - baseline")
	row("experiment", b.Experiment, v.Experiment, "")
	row("run", orDash(b.RunID), orDash(v.RunID), "")
	row("selected", params(b.Params), params(v.Params), "")
	if b.Reconciled && v.Reconciled {
		row("net return %", recorded(b.NetReturnPct), recorded(v.NetReturnPct), signed(d.NetReturnPct))
		row("max drawdown % (equity)", recorded(b.MaxDrawdownPct), recorded(v.MaxDrawdownPct), signed(d.MaxDrawdownPct))
		row("realized", moneyText(b.Realized), moneyText(v.Realized), signed(d.Realized))
		row("unrealized at end", moneyText(b.Unrealized), moneyText(v.Unrealized), "")
		row("closed positions", fmt.Sprint(b.Trades), fmt.Sprint(v.Trades), signedInt(d.Trades))
		row("  wins / losses / even", fmt.Sprintf("%d / %d / %d", b.Wins, b.Losses, b.BreakEven),
			fmt.Sprintf("%d / %d / %d", v.Wins, v.Losses, v.BreakEven), "")
		row("close fills (Trader's trades)", fmt.Sprint(b.CloseFills), fmt.Sprint(v.CloseFills), "")
		row("open at end", fmt.Sprint(b.OpenAtEnd), fmt.Sprint(v.OpenAtEnd), "")
		row("units mean / median", b.Units.Mean+" / "+b.Units.Median, v.Units.Mean+" / "+v.Units.Median, "")
		row("units min / max", b.Units.Min+" / "+b.Units.Max, v.Units.Min+" / "+v.Units.Max, "")
		row("spread cost (est.)", spread(b), spread(v), "")
		row("realized at mid (est.)", moneyText(b.AtMid), moneyText(v.AtMid), "")
		row("other costs", "none recorded", "none recorded", "")
		for _, cause := range causes(b.Exits, v.Exits) {
			row("exit: "+cause, exit(b.Exits, cause), exit(v.Exits, cause), "")
		}
		row("amends requested / applied / refused", amends(b.StopMoves), amends(v.StopMoves), "")
		row("trailing-stop moves", fmt.Sprint(b.StopMoves.Trailed), fmt.Sprint(v.StopMoves.Trailed), "")
	}
	if p.err == nil {
		p.err = tw.Flush()
	}
	for _, m := range []Metrics{b, v} {
		for _, s := range m.Issues {
			p.f("  %s: %s\n", m.Experiment, s)
		}
	}
	for _, x := range a.Differences {
		p.f("  differs (%s) %s: baseline %s; variant %s\n", x.Kind, x.Field, x.Baseline, x.Variant)
	}
}

func (p *printer) aggregate(ag *Aggregate) {
	p.f("\nAggregate over %d comparable windows (%d unverified; %d not comparable, left out)\n  %s\n",
		ag.Windows, ag.Unverified, ag.Excluded, ag.Basis)
	for _, n := range ag.Notes {
		p.f("  note: %s\n", n)
	}
	b, v := ag.Baseline, ag.Variant
	tw := tabwriter.NewWriter(p.w, 0, 0, 2, ' ', 0)
	row := func(name, x, y string) {
		if p.err == nil {
			_, p.err = fmt.Fprintf(tw, "  %s\t%s\t%s\n", name, x, y)
		}
	}
	row("", "baseline", "variant")
	row("mean net return %", recorded(b.MeanNetReturnPct), recorded(v.MeanNetReturnPct))
	row("windows with a gain", gains(b.WindowsWithProfit), gains(v.WindowsWithProfit))
	row("returns / drawdowns recorded", fmt.Sprintf("%d / %d", b.ReturnsRecorded, b.DrawdownsRecorded),
		fmt.Sprintf("%d / %d", v.ReturnsRecorded, v.DrawdownsRecorded))
	row("worst max drawdown %", recorded(b.WorstDrawdownPct), recorded(v.WorstDrawdownPct))
	row("closed positions", fmt.Sprint(b.Trades), fmt.Sprint(v.Trades))
	row("realized", moneyText(b.Realized), moneyText(v.Realized))
	row("spread cost (est.)", moneyList(b.Spread), moneyList(v.Spread))
	row("amends requested / applied / refused", amends(b.StopMoves), amends(v.StopMoves))
	row("trailing-stop moves", fmt.Sprint(b.StopMoves.Trailed), fmt.Sprint(v.StopMoves.Trailed))
	if p.err == nil {
		p.err = tw.Flush()
	}
}

func gains(n *int) string {
	if n == nil {
		return "not recorded"
	}
	return fmt.Sprint(*n)
}

// recorded is s, or says Trader's result does not record it.
func recorded(s string) string {
	if s == "" {
		return "not recorded"
	}
	return s
}

func moneyText(m *wfa.Money) string {
	if m == nil {
		return "-"
	}
	return m.Amount + " " + m.Currency
}

func moneyList(ms []wfa.Money) string {
	if len(ms) == 0 {
		return "not recorded"
	}
	parts := make([]string, len(ms))
	for k := range ms {
		parts[k] = moneyText(&ms[k])
	}
	return strings.Join(parts, " + ")
}

func spread(m Metrics) string {
	if m.SpreadTrades == 0 {
		return "not recorded"
	}
	s := moneyList(m.Spread)
	if m.SpreadTrades < m.Trades {
		s += fmt.Sprintf(" (%d of %d trades)", m.SpreadTrades, m.Trades)
	}
	return s
}

func signed(s string) string {
	if s == "" || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "0 ") || s == "0" {
		return s
	}
	return "+" + s
}

func signedInt(n *int) string {
	if n == nil {
		return ""
	}
	return signed(fmt.Sprint(*n))
}

func amends(m StopMoves) string {
	return fmt.Sprintf("%d / %d / %d", m.AmendsRequested, m.AmendsApplied, m.AmendsRefused)
}

func causes(a, b []Exit) []string {
	var out []string
	for _, xs := range [][]Exit{a, b} {
		for _, x := range xs {
			if !slices.Contains(out, x.Cause) {
				out = append(out, x.Cause)
			}
		}
	}
	return out
}

func exit(xs []Exit, cause string) string {
	for _, x := range xs {
		if x.Cause == cause {
			return fmt.Sprintf("%d, %s", x.Trades, moneyText(x.Realized))
		}
	}
	return "0"
}
