package ledger

import (
	"fmt"
	"io"
	"time"
)

// WriteClusterSummary writes a short human summary of c: per run, its
// outcomes, streaks, weeks and drawdowns, and the shuffle comparison.
func WriteClusterSummary(w io.Writer, c Clusters) error {
	p := &printer{w: w}
	p.f("Win/loss clustering v%d (ledger v%d): %s (%s, %s %s), evidence %s\n", c.Version, c.LedgerVersion,
		c.Experiment, c.Package, c.Instrument, c.Interval, c.Evidence)
	p.f("  order: %s\n  weeks: %s\n  shuffle: seed %d, %d shuffles of each run's outcomes across its close times (descriptive)\n",
		c.Order, c.WeekBoundary, c.Seed, c.Shuffles)
	for _, s := range c.Problems {
		p.f("  problem: %s\n", s)
	}
	analysed := 0
	for _, r := range c.Runs {
		if r.Analysed {
			analysed++
		}
		p.clusterRun(r)
	}
	p.f("\n%d of %d runs analysed.\n", analysed, len(c.Runs))
	return p.err
}

func (p *printer) clusterRun(r RunClusters) {
	window := ""
	if !r.Window.From.IsZero() {
		window = fmt.Sprintf(" [%s, %s)", r.Window.From.Format(time.DateOnly), r.Window.To.Format(time.DateOnly))
	}
	p.f("\n%s %s%s %s\n", r.RunID, r.Phase, window, params(r.Params))
	if !r.Analysed {
		for _, s := range r.Issues {
			p.f("  not analysed: %s\n", s)
		}
		return
	}
	p.f("  %d trades: %d wins, %d losses, %d scratches\n", r.Trades, r.Wins, r.Losses, r.Scratches)
	streak := func(name string, s *Streak, cmp *Comparison) {
		if s == nil {
			p.f("  longest %s streak: none\n", name)
			return
		}
		p.f("  longest %s streak: %d (%s to %s, %s %s)", name, s.Length, s.From.Format(time.DateOnly), s.To.Format(time.DateOnly), s.Realized.Amount, s.Realized.Currency)
		if cmp != nil {
			p.f("; shuffled p50 %s, p95 %s, %s of shuffles as long", cmp.P50, cmp.P95, cmp.AsExtreme)
		}
		p.f("\n")
	}
	var win, loss, week *Comparison
	if r.Shuffle != nil {
		win, loss, week = &r.Shuffle.LongestWin, &r.Shuffle.LongestLoss, &r.Shuffle.WorstWeek
	}
	streak("win", r.LongestWin, win)
	streak("loss", r.LongestLoss, loss)
	if r.WorstWeek != nil {
		p.f("  %d weeks, %d losing by exit-fill P&L; worst week of %s: %s %s", len(r.Weeks), r.LosingWeeks,
			r.WorstWeek.Start.Format(time.DateOnly), r.WorstWeek.Realized.Amount, r.WorstWeek.Realized.Currency)
		if week != nil {
			p.f("; by final close %s, shuffled p5 %s, p50 %s, %s of shuffles as low", week.Observed, week.P5, week.P50, week.AsExtreme)
		}
		p.f("; best week of %s: %s %s\n", r.BestWeek.Start.Format(time.DateOnly), r.BestWeek.Realized.Amount, r.BestWeek.Realized.Currency)
	}
	p.drawdowns("equity", r.Equity)
	p.drawdowns("trade-only", r.TradeOnly)
}

func (p *printer) drawdowns(name string, d Drawdowns) {
	if d.Unavailable != "" {
		p.f("  %s drawdown: unavailable (%s)\n", name, d.Unavailable)
		return
	}
	if len(d.Deepest) == 0 {
		p.f("  %s drawdown: none over %d points\n", name, d.Points)
		return
	}
	dd := d.Deepest[0]
	pct := ""
	if dd.DepthPct != "" {
		pct = " (" + dd.DepthPct + "%)"
	}
	end := "not recovered by the end"
	if dd.Recovered != nil {
		end = "recovered " + dd.Recovered.Format(time.DateOnly)
	}
	p.f("  deepest %s drawdown by amount: %s %s%s, peak %s, trough %s, %s, %s; %d episodes\n", name, dd.Depth.Amount, dd.Depth.Currency, pct,
		dd.Peak.Format(time.DateOnly), dd.Trough.Format(time.DateOnly), end, days(dd.DurationSeconds), d.Episodes)
}

// days writes a duration in seconds as days to one decimal place.
func days(seconds int64) string {
	return fmt.Sprintf("%d.%d days", seconds/86400, seconds%86400*10/86400)
}
