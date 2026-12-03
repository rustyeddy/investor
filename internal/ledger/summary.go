package ledger

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/rustyeddy/trader/num"

	"github.com/rustyeddy/investor/internal/wfa"
)

// maxIssues is how many of a run's issues the summary lists before counting the rest.
const maxIssues = 5

// WriteSummary writes a short human summary of l: per run, its trades by exit
// cause, open positions, spread cost, and whether it reconciles with Trader.
func WriteSummary(w io.Writer, l Ledger) error {
	p := &printer{w: w}
	p.f("Trade ledger v%d: %s (%s, %s %s), evidence %s\n", l.Version, l.Experiment, l.Package, l.Instrument, l.Interval, l.Evidence)
	for _, s := range l.Problems {
		p.f("  problem: %s\n", s)
	}
	if len(l.Runs) == 0 {
		p.f("No runs assembled.\n")
	}
	reconciled, assembled := 0, 0
	for _, r := range l.Runs {
		if r.Reconciled {
			reconciled++
		}
		if r.Assembled {
			assembled++
		}
		p.run(r)
	}
	p.f("\n%d of %d runs assembled; %d of them reconcile with Trader.\n", assembled, len(l.Runs), reconciled)
	return p.err
}

type printer struct {
	w   io.Writer
	err error
}

func (p *printer) f(format string, args ...any) {
	if p.err == nil {
		_, p.err = fmt.Fprintf(p.w, format, args...)
	}
}

func (p *printer) run(r Run) {
	window := ""
	if !r.Window.From.IsZero() {
		window = fmt.Sprintf(" [%s, %s)", r.Window.From.Format(time.DateOnly), r.Window.To.Format(time.DateOnly))
	}
	p.f("\n%s %s%s %s, evidence %s, Trader status %s\n", r.RunID, r.Phase, window, params(r.Params), r.Evidence, orDash(r.Status))
	if !r.Assembled {
		for _, s := range r.Issues {
			p.f("  not assembled: %s\n", s)
		}
		return
	}
	if len(r.Trades) > 0 || len(r.Open) > 0 {
		p.trades(r)
	}
	for _, s := range r.Notes {
		p.f("  note: %s\n", s)
	}
	state := "reconciles"
	if !r.Reconciled {
		state = "DOES NOT RECONCILE"
	}
	p.f("  %s with Trader:", state)
	for _, c := range r.Reconciliation {
		mark := "ok"
		if !c.OK {
			mark = fmt.Sprintf("Trader %s, ledger %s", c.Trader, c.Ledger)
		}
		p.f(" %s %s;", c.Name, mark)
	}
	p.f("\n")
	for i, s := range r.Issues {
		if i == maxIssues {
			p.f("  … and %d more issues (see the JSON)\n", len(r.Issues)-maxIssues)
			break
		}
		p.f("  issue: %s\n", s)
	}
}

// trades writes the closed trades by exit cause, then the totals.
func (p *printer) trades(r Run) {
	type group struct {
		n        int
		realized *num.Money
		unknown  int
		hold     int64
	}
	groups := map[string]*group{}
	var causes []string
	add := func(g *group, m *wfa.Money) {
		if m == nil {
			g.unknown++
			return
		}
		v, err := num.ParseMoney(m.Amount, mustCurrency(m.Currency))
		if err != nil {
			g.unknown++
			return
		}
		if g.realized == nil {
			g.realized = &v
		} else if sum, err := g.realized.Add(v); err == nil {
			g.realized = &sum
		} else {
			g.unknown++
		}
	}
	total := &group{}
	costs := map[num.Currency]num.Money{} // estimated spread, per quote currency
	costed := map[num.Currency]int{}
	inferred := 0
	for _, t := range r.Trades {
		g := groups[t.ExitCause]
		if g == nil {
			g = &group{}
			groups[t.ExitCause] = g
			causes = append(causes, t.ExitCause)
		}
		g.n++
		total.n++
		g.hold += t.HoldSeconds
		total.hold += t.HoldSeconds
		add(g, t.Realized)
		add(total, t.Realized)
		if t.Pairing == PairedByInstrument {
			inferred++
		}
		if t.SpreadCost != nil {
			cur := mustCurrency(t.SpreadCost.Currency)
			v, err := num.ParseMoney(t.SpreadCost.Amount, cur)
			if err != nil {
				continue
			}
			if sum, ok := costs[cur]; ok {
				v, err = sum.Add(v)
			}
			if err == nil {
				costs[cur] = v
				costed[cur]++
			}
		}
	}
	slices.Sort(causes)
	tw := tabwriter.NewWriter(p.w, 0, 0, 2, ' ', tabwriter.AlignRight)
	row := func(name string, g *group) {
		if p.err != nil {
			return
		}
		realized := "unknown"
		if g.unknown == 0 && g.realized != nil {
			realized = g.realized.String()
		} else if g.realized != nil {
			realized = fmt.Sprintf("%s + %d unknown", g.realized, g.unknown)
		}
		mean := "-"
		if g.n > 0 {
			mean = (time.Duration(g.hold/int64(g.n)) * time.Second).String()
		}
		_, p.err = fmt.Fprintf(tw, "  %s\t%d\t%s\t%s\t\n", name, g.n, realized, mean)
	}
	if p.err == nil {
		_, p.err = fmt.Fprintf(tw, "  exit\ttrades\trealized\tmean hold\t\n")
	}
	for _, c := range causes {
		row(c, groups[c])
	}
	row("all closed", total)
	if p.err == nil {
		p.err = tw.Flush()
	}
	// Each quote currency is reported apart: the ledger converts nothing.
	curs := slices.Collect(maps.Keys(costs))
	slices.SortFunc(curs, func(a, b num.Currency) int { return strings.Compare(a.String(), b.String()) })
	for _, c := range curs {
		p.f("  spread cost (half spread × units, estimated): %s over %d of %d trades\n", costs[c], costed[c], len(r.Trades))
	}
	if len(curs) == 0 && len(r.Trades) > 0 {
		p.f("  spread cost: not recorded\n")
	}
	if inferred > 0 {
		p.f("  %d of %d trades paired by instrument: the journal records no open_order\n", inferred, len(r.Trades))
	}
	for _, o := range r.Open {
		p.f("  open at the end: %s %s %s from %s @ %s\n", o.Instrument, o.Side, o.Units, o.Entry.Time.Format(time.RFC3339), o.Entry.Price)
	}
}

func params(p wfa.Params) string {
	var parts []string
	if p.Lookback != 0 || p.Entry != "" {
		parts = append(parts, fmt.Sprintf("lookback=%d entry=%s", p.Lookback, p.Entry))
	}
	if p.Short != 0 || p.Long != 0 {
		parts = append(parts, fmt.Sprintf("short=%d long=%d", p.Short, p.Long))
	}
	if p.Stop != "" {
		parts = append(parts, "stop="+p.Stop)
	}
	return strings.Join(parts, " ")
}

func mustCurrency(code string) num.Currency {
	c, _ := num.ParseCurrency(code)
	return c
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
