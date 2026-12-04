package ledger

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"time"
	_ "time/tzdata" // the week boundary is New York time on any host

	"github.com/rustyeddy/trader/num"

	"github.com/rustyeddy/investor/internal/portfolio"
	"github.com/rustyeddy/investor/internal/wfa"
)

// ClusterVersion is the clustering output format. Change it when a field
// changes meaning or is removed.
const ClusterVersion = 1

// Outcomes of a closed trade, by the sign of its realized P&L.
const (
	Win     = "win"
	Loss    = "loss"
	Scratch = "scratch" // realized exactly zero; it ends any streak and starts none
)

// WeekBoundary documents how trades are grouped into weeks: the FX trading week,
// which opens at the 17:00 New York rollover on Sunday.
const WeekBoundary = "weeks start Sunday 17:00 America/New_York (the FX rollover), realized by each exit fill's time"

// Order documents the order trades are analysed in.
const Order = "close time of the last exit fill; ties by that fill's journal seq"

// Defaults for the shuffle comparison.
const (
	DefaultSeed     = 1
	DefaultShuffles = 1000
	// ShuffleWeekBasis is what the shuffle's worst week sums.
	ShuffleWeekBasis = "completed-trade P&L booked at each trade's final close"
	topDrawdowns     = 5
)

var newYork = mustLocation("America/New_York")

func mustLocation(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return l
}

// ClusterOptions sets the shuffle comparison.
type ClusterOptions struct {
	Seed     uint64
	Shuffles int
}

// Clusters is when an experiment's runs won and lost.
type Clusters struct {
	Version       int                `json:"cluster_version"`
	LedgerVersion int                `json:"ledger_version"`
	Experiment    string             `json:"experiment"`
	Package       string             `json:"package"`
	Instrument    string             `json:"instrument"`
	Interval      string             `json:"interval"`
	Evidence      portfolio.Evidence `json:"evidence"`
	Order         string             `json:"order"`
	WeekBoundary  string             `json:"week_boundary"`
	Seed          uint64             `json:"seed"`
	Shuffles      int                `json:"shuffles"`
	Problems      []string           `json:"problems,omitempty"`
	Runs          []RunClusters      `json:"runs"`
}

// RunClusters is one run's outcomes in close order.
type RunClusters struct {
	RunID  string     `json:"run_id"`
	Phase  wfa.Phase  `json:"phase"`
	Params wfa.Params `json:"params"`
	Window wfa.Window `json:"window"`
	// Analysed is whether the run's ledger reconciled; when it did not, Issues
	// say why and nothing else is filled.
	Analysed bool     `json:"analysed"`
	Issues   []string `json:"issues,omitempty"`

	Trades    int    `json:"trades"`
	Wins      int    `json:"wins"`
	Losses    int    `json:"losses"`
	Scratches int    `json:"scratches"`
	Sequence  string `json:"sequence"` // one letter per trade in close order: W, L or S

	LongestWin  *Streak       `json:"longest_win,omitempty"`
	LongestLoss *Streak       `json:"longest_loss,omitempty"`
	WinStreaks  []StreakCount `json:"win_streaks"`
	LossStreaks []StreakCount `json:"loss_streaks"`

	Weeks       []Week `json:"weeks"`
	LosingWeeks int    `json:"losing_weeks"`
	WorstWeek   *Week  `json:"worst_week,omitempty"`
	BestWeek    *Week  `json:"best_week,omitempty"`

	// Equity is from Trader's archived account journal; TradeOnly is the running
	// realized P&L of closed trades alone, with no marks, and is labelled so.
	Equity    Drawdowns `json:"equity_drawdowns"`
	TradeOnly Drawdowns `json:"trade_only_drawdowns"`

	Shuffle *Shuffle `json:"shuffle,omitempty"`
}

// Streak is a run of consecutive wins or losses.
type Streak struct {
	Length   int       `json:"length"`
	From     time.Time `json:"from"` // close time of its first trade
	To       time.Time `json:"to"`   // close time of its last trade
	Realized wfa.Money `json:"realized"`
}

// StreakCount is how many streaks of one length there were.
type StreakCount struct {
	Length int `json:"length"`
	Count  int `json:"count"`
}

// Week is one trading week. Realized is the P&L of every exit fill in the week,
// partial exits and exits of positions still open at the end included, so a
// trade that closes over two weeks counts in both. Trades, Wins, Losses and
// Scratches count the trades whose final exit was in the week.
type Week struct {
	Start     time.Time `json:"start"` // in UTC
	Exits     int       `json:"exits"` // exit fills
	Realized  wfa.Money `json:"realized"`
	Trades    int       `json:"trades"`
	Wins      int       `json:"wins"`
	Losses    int       `json:"losses"`
	Scratches int       `json:"scratches"`
}

// Drawdowns are the falls of one series from a peak.
type Drawdowns struct {
	Source string `json:"source"`
	// Unavailable says why there is no series; the rest is then empty.
	Unavailable string     `json:"unavailable,omitempty"`
	Points      int        `json:"points"`
	Episodes    int        `json:"episodes"`
	Deepest     []Drawdown `json:"deepest"` // up to five, deepest by amount first; the largest percentage fall can rank lower
}

// Drawdown is one fall from a peak to its trough and back.
type Drawdown struct {
	Peak        time.Time  `json:"peak"`
	PeakValue   wfa.Money  `json:"peak_value"`
	Trough      time.Time  `json:"trough"`
	TroughValue wfa.Money  `json:"trough_value"`
	Depth       wfa.Money  `json:"depth"`
	DepthPct    string     `json:"depth_pct,omitempty"` // of the peak; equity only
	Recovered   *time.Time `json:"recovered,omitempty"` // nil when the series ends below the peak
	// DurationSeconds is from the peak to the recovery, or to the series' end.
	DurationSeconds int64 `json:"duration_seconds"`
}

// Shuffle compares the observed streaks and worst week with the same realized
// outcomes shuffled across the run's fixed close times. It is descriptive: the
// trades of one run are not independent draws. It shuffles completed trades,
// so its worst week is completed-trade P&L booked at each trade's final close
// (WeekBasis), which differs from the exit-fill weeks when a trade exits in
// parts over two weeks or a position is still open at the end.
type Shuffle struct {
	Seed        uint64     `json:"seed"`
	Shuffles    int        `json:"shuffles"`
	Trades      int        `json:"trades"`
	Weeks       int        `json:"weeks"` // weeks with a final close
	WeekBasis   string     `json:"week_basis"`
	LongestWin  Comparison `json:"longest_win"`
	LongestLoss Comparison `json:"longest_loss"`
	WorstWeek   Comparison `json:"worst_week"`
}

// Comparison places an observed value among the shuffled ones. Percentiles are
// nearest-rank. AsExtreme is the share of shuffles at least as extreme as the
// observed value: as long or longer for a streak, as low or lower for a week.
type Comparison struct {
	Observed  string `json:"observed"`
	P5        string `json:"p5"`
	P50       string `json:"p50"`
	P95       string `json:"p95"`
	AsExtreme string `json:"as_extreme"`
}

// BuildClusters reads experiment id's ledger and equity series and analyses its
// out-of-sample runs, or the runs named in runIDs.
func BuildClusters(repo *portfolio.Repo, id string, opts ClusterOptions, runIDs ...string) (Clusters, error) {
	e, err := repo.Experiment(id)
	if err != nil {
		return Clusters{}, err
	}
	// By default every out-of-sample attempt is analysed, including one that
	// ended before Trader assigned a RunID: it is reported as not analysed, so
	// the verdict fails rather than the attempt being left out.
	var unassigned []portfolio.Run
	if len(runIDs) == 0 {
		for _, r := range e.Runs {
			switch {
			case r.Phase != wfa.PhaseTest:
			case r.RunID == "":
				unassigned = append(unassigned, r)
			default:
				runIDs = append(runIDs, r.RunID)
			}
		}
		if len(runIDs) == 0 && len(unassigned) == 0 {
			return Clusters{}, fmt.Errorf("ledger: experiment %q has no out-of-sample run", e.ID)
		}
	}
	l, err := build(repo, e, runIDs)
	if err != nil {
		return Clusters{}, err
	}
	if len(runIDs) == 0 {
		l.Runs = []Run{} // build reads every run when none is named
	}
	c := Clusters{Version: ClusterVersion, LedgerVersion: l.Version, Experiment: l.Experiment, Package: l.Package,
		Instrument: l.Instrument, Interval: l.Interval, Evidence: l.Evidence, Order: Order, WeekBoundary: WeekBoundary,
		Seed: opts.Seed, Shuffles: opts.Shuffles, Problems: l.Problems, Runs: []RunClusters{}}
	for _, run := range l.Runs {
		var curve []wfa.EquityPoint
		var cerr error
		if run.Reconciled {
			curve, cerr = repo.ReconcileRun(e, run.RunID)
		}
		c.Runs = append(c.Runs, Cluster(run, curve, cerr, opts))
	}
	for _, pr := range unassigned {
		c.Runs = append(c.Runs, Cluster(buildRun(repo, e, pr), nil, nil, opts))
	}
	return c, nil
}

// ClusterVerdict is nil when there are runs and every one was analysed.
func ClusterVerdict(c Clusters) error {
	bad := 0
	for _, r := range c.Runs {
		if !r.Analysed {
			bad++
		}
	}
	switch {
	case len(c.Runs) == 0:
		return fmt.Errorf("ledger: %s: no runs analysed (evidence %s)", c.Experiment, c.Evidence)
	case bad > 0:
		return fmt.Errorf("ledger: %s: %d of %d runs not analysed", c.Experiment, bad, len(c.Runs))
	}
	return nil
}

// closed is a trade reduced to what clustering uses.
type closed struct {
	at  time.Time
	seq int
	pnl num.Money
}

// Cluster analyses one run's trades and equity series. curve is Trader's
// equity series from the account journal, and curveErr why it could not be read.
func Cluster(run Run, curve []wfa.EquityPoint, curveErr error, opts ClusterOptions) RunClusters {
	rc := RunClusters{RunID: run.RunID, Phase: run.Phase, Params: run.Params, Window: run.Window,
		WinStreaks: []StreakCount{}, LossStreaks: []StreakCount{}, Weeks: []Week{}}
	rc.Equity = Drawdowns{Source: "Trader account journal equity (" + portfolio.AccountFile + ")", Deepest: []Drawdown{}}
	rc.TradeOnly = Drawdowns{Source: "trade-only: running realized P&L of closed trades, without marks", Deepest: []Drawdown{}}
	if !run.Reconciled {
		rc.Issues = append([]string{"the run's ledger does not reconcile with Trader; not analysed"}, run.Issues...)
		for _, c := range run.Reconciliation {
			if !c.OK {
				rc.Issues = append(rc.Issues, fmt.Sprintf("%s: Trader %s, ledger %s", c.Name, c.Trader, c.Ledger))
			}
		}
		rc.Equity.Unavailable, rc.TradeOnly.Unavailable = "run not analysed", "run not analysed"
		return rc
	}
	cur, err := num.ParseCurrency(run.AccountCurrency)
	if err != nil {
		rc.Issues = append(rc.Issues, "the run has no account currency")
		return rc
	}
	trades := make([]closed, 0, len(run.Trades))
	for _, t := range run.Trades {
		if t.Realized == nil || len(t.Exits) == 0 {
			rc.Issues = append(rc.Issues, fmt.Sprintf("trade from %s has no realized P&L", t.Entry.ID))
			return rc
		}
		last := t.Exits[len(t.Exits)-1]
		m, err := num.ParseMoney(t.Realized.Amount, cur)
		if err != nil {
			rc.Issues = append(rc.Issues, fmt.Sprintf("trade from %s has realized P&L %q", t.Entry.ID, t.Realized.Amount))
			return rc
		}
		trades = append(trades, closed{at: last.Time, seq: last.Seq, pnl: m})
	}
	slices.SortStableFunc(trades, func(a, b closed) int {
		if c := a.at.Compare(b.at); c != 0 {
			return c
		}
		return a.seq - b.seq
	})
	rc.Analysed = true
	rc.Trades = len(trades)

	pnls := make([]num.Money, len(trades))
	times := make([]time.Time, len(trades))
	for k, t := range trades {
		pnls[k], times[k] = t.pnl, t.at
	}
	seq := make([]byte, len(trades))
	for k, p := range pnls {
		switch outcome(p) {
		case Win:
			rc.Wins++
			seq[k] = 'W'
		case Loss:
			rc.Losses++
			seq[k] = 'L'
		default:
			rc.Scratches++
			seq[k] = 'S'
		}
	}
	rc.Sequence = string(seq)
	rc.LongestWin, rc.WinStreaks = streaks(seq, 'W', pnls, times, cur)
	rc.LongestLoss, rc.LossStreaks = streaks(seq, 'L', pnls, times, cur)

	// Weeks realize each exit fill when it happened; their trade counts are of
	// final closes.
	weeks := map[time.Time]*Week{}
	weekAt := func(at time.Time) *Week {
		start := weekStart(at)
		w := weeks[start]
		if w == nil {
			w = &Week{Start: start, Realized: toMoney(zero(cur))}
			weeks[start] = w
		}
		return w
	}
	exits := func(xs []Fill) bool {
		for _, x := range xs {
			if x.PnL == nil {
				rc.Issues = append(rc.Issues, fmt.Sprintf("exit %s has no realized P&L", x.ID))
				return false
			}
			m, err := num.ParseMoney(x.PnL.Amount, cur)
			if err != nil {
				rc.Issues = append(rc.Issues, fmt.Sprintf("exit %s has realized P&L %q", x.ID, x.PnL.Amount))
				return false
			}
			w := weekAt(x.Time)
			w.Exits++
			w.Realized = addMoney(w.Realized, m, cur)
		}
		return true
	}
	for _, t := range run.Trades {
		if !exits(t.Exits) {
			rc.Analysed = false
			return rc
		}
	}
	for _, o := range run.Open {
		if !exits(o.Exits) {
			rc.Analysed = false
			return rc
		}
	}
	// The shuffle moves completed trades, so it compares weeks of final closes.
	weekOf := make([]int, len(trades)) // index of the trade's final-close week
	var closeWeeks []num.Money
	for k, t := range trades {
		w := weekAt(t.at)
		w.Trades++
		switch seq[k] {
		case 'W':
			w.Wins++
		case 'L':
			w.Losses++
		default:
			w.Scratches++
		}
		if k == 0 || !weekStart(trades[k-1].at).Equal(w.Start) {
			closeWeeks = append(closeWeeks, zero(cur))
		}
		weekOf[k] = len(closeWeeks) - 1
		closeWeeks[weekOf[k]], _ = closeWeeks[weekOf[k]].Add(t.pnl)
	}
	for _, w := range weeks {
		rc.Weeks = append(rc.Weeks, *w)
	}
	slices.SortFunc(rc.Weeks, func(a, b Week) int { return a.Start.Compare(b.Start) })
	for k := range rc.Weeks {
		w := rc.Weeks[k]
		m := money(w.Realized, cur)
		if sign(m) < 0 {
			rc.LosingWeeks++
		}
		if rc.WorstWeek == nil || less(m, money(rc.WorstWeek.Realized, cur)) {
			rc.WorstWeek = &rc.Weeks[k]
		}
		if rc.BestWeek == nil || less(money(rc.BestWeek.Realized, cur), m) {
			rc.BestWeek = &rc.Weeks[k]
		}
	}

	rc.TradeOnly = tradeOnlyDrawdowns(rc.TradeOnly, pnls, times, cur)
	rc.Equity = equityDrawdowns(rc.Equity, curve, curveErr, cur)
	if len(trades) > 0 && opts.Shuffles > 0 {
		rc.Shuffle = shuffle(rc, pnls, weekOf, closeWeeks, cur, opts)
	}
	return rc
}

func outcome(m num.Money) string {
	switch sign(m) {
	case 1:
		return Win
	case -1:
		return Loss
	}
	return Scratch
}

// streaks finds the runs of letter in seq: the longest (the first, on a tie)
// and how many there were of each length.
func streaks(seq []byte, letter byte, pnls []num.Money, times []time.Time, cur num.Currency) (*Streak, []StreakCount) {
	var longest *Streak
	counts := map[int]int{}
	for k := 0; k < len(seq); {
		if seq[k] != letter {
			k++
			continue
		}
		end := k
		sum := zero(cur)
		for end < len(seq) && seq[end] == letter {
			sum, _ = sum.Add(pnls[end])
			end++
		}
		n := end - k
		counts[n]++
		if longest == nil || n > longest.Length {
			longest = &Streak{Length: n, From: times[k], To: times[end-1], Realized: toMoney(sum)}
		}
		k = end
	}
	out := []StreakCount{}
	for n, c := range counts {
		out = append(out, StreakCount{Length: n, Count: c})
	}
	slices.SortFunc(out, func(a, b StreakCount) int { return a.Length - b.Length })
	return longest, out
}

// weekStart is the start of the trading week holding t: the latest Sunday 17:00
// New York at or before t, in UTC.
func weekStart(t time.Time) time.Time {
	local := t.In(newYork)
	day := time.Date(local.Year(), local.Month(), local.Day()-int(local.Weekday()), 17, 0, 0, 0, newYork)
	if day.After(t) {
		day = day.AddDate(0, 0, -7)
	}
	return day.UTC()
}

// series is one value series for drawdowns.
type point struct {
	at time.Time
	v  num.Money
}

func tradeOnlyDrawdowns(d Drawdowns, pnls []num.Money, times []time.Time, cur num.Currency) Drawdowns {
	run := zero(cur)
	pts := make([]point, 0, len(pnls)+1)
	if len(times) > 0 {
		pts = append(pts, point{at: times[0], v: run}) // before the first close
	}
	for k, p := range pnls {
		run, _ = run.Add(p)
		pts = append(pts, point{at: times[k], v: run})
	}
	return drawdowns(d, pts, false)
}

func equityDrawdowns(d Drawdowns, curve []wfa.EquityPoint, err error, cur num.Currency) Drawdowns {
	if err != nil {
		d.Unavailable = err.Error()
		return d
	}
	if len(curve) == 0 {
		d.Unavailable = "the account journal has no equity points"
		return d
	}
	pts := make([]point, 0, len(curve))
	for _, p := range curve {
		m, err := num.ParseMoney(p.Equity.Amount, cur)
		if err != nil || p.Equity.Currency != cur.String() {
			d.Unavailable = fmt.Sprintf("equity at seq %d is %s %s, not an amount in %s", p.Seq, p.Equity.Amount, p.Equity.Currency, cur)
			return d
		}
		pts = append(pts, point{at: p.Time, v: m})
	}
	return drawdowns(d, pts, true)
}

// drawdowns finds every fall below a running peak, from the peak to the lowest
// point and back to the peak's value, and keeps the deepest.
func drawdowns(d Drawdowns, pts []point, pct bool) Drawdowns {
	d.Points = len(pts)
	if len(pts) == 0 {
		return d
	}
	var all []Drawdown
	peak := pts[0]
	var trough *point
	closeEpisode := func(end time.Time, recovered bool) {
		depth, _ := peak.v.Sub(trough.v)
		dd := Drawdown{Peak: peak.at, PeakValue: toMoney(peak.v), Trough: trough.at, TroughValue: toMoney(trough.v),
			Depth: toMoney(depth), DurationSeconds: int64(end.Sub(peak.at) / time.Second)}
		if recovered {
			t := end
			dd.Recovered = &t
		}
		if pct && sign(peak.v) > 0 {
			// Rounded once, as Trader rounds its maximum percentage drawdown.
			if p, err := wfa.PercentOf(dd.Depth.Amount, dd.PeakValue.Amount); err == nil {
				dd.DepthPct = p
			}
		}
		all = append(all, dd)
	}
	for k := 1; k < len(pts); k++ {
		p := pts[k]
		switch {
		case !less(p.v, peak.v): // at or above the peak
			if trough != nil {
				closeEpisode(p.at, true)
				trough = nil
			}
			peak = p
		case trough == nil || less(p.v, trough.v):
			q := p
			trough = &q
		}
	}
	if trough != nil {
		closeEpisode(pts[len(pts)-1].at, false)
	}
	d.Episodes = len(all)
	slices.SortStableFunc(all, func(a, b Drawdown) int {
		x, _ := num.ParseRate(a.Depth.Amount)
		y, _ := num.ParseRate(b.Depth.Amount)
		return y.Cmp(x)
	})
	d.Deepest = all[:min(len(all), topDrawdowns)]
	return d
}

// shuffle permutes the realized outcomes across the fixed close times and
// weeks, opts.Shuffles times, from a generator seeded with opts.Seed for each
// run, so a run's result does not depend on the other runs.
func shuffle(rc RunClusters, pnls []num.Money, weekOf []int, closeWeeks []num.Money, cur num.Currency, opts ClusterOptions) *Shuffle {
	weeks := len(closeWeeks)
	rng := rand.New(rand.NewPCG(opts.Seed, opts.Seed^0x9e3779b97f4a7c15))
	perm := slices.Clone(pnls)
	wins, losses := make([]int, opts.Shuffles), make([]int, opts.Shuffles)
	worst := make([]num.Money, opts.Shuffles)
	sums := make([]num.Money, weeks)
	seq := make([]byte, len(perm))
	for s := 0; s < opts.Shuffles; s++ {
		rng.Shuffle(len(perm), func(a, b int) { perm[a], perm[b] = perm[b], perm[a] })
		for w := range sums {
			sums[w] = zero(cur)
		}
		for k, p := range perm {
			sums[weekOf[k]], _ = sums[weekOf[k]].Add(p)
			switch outcome(p) {
			case Win:
				seq[k] = 'W'
			case Loss:
				seq[k] = 'L'
			default:
				seq[k] = 'S'
			}
		}
		wins[s], losses[s] = longestRun(seq, 'W'), longestRun(seq, 'L')
		worst[s] = sums[0]
		for _, m := range sums[1:] {
			if less(m, worst[s]) {
				worst[s] = m
			}
		}
	}
	obsWin, obsLoss := 0, 0
	if rc.LongestWin != nil {
		obsWin = rc.LongestWin.Length
	}
	if rc.LongestLoss != nil {
		obsLoss = rc.LongestLoss.Length
	}
	obsWorst := closeWeeks[0]
	for _, m := range closeWeeks[1:] {
		if less(m, obsWorst) {
			obsWorst = m
		}
	}
	return &Shuffle{Seed: opts.Seed, Shuffles: opts.Shuffles, Trades: len(pnls), Weeks: weeks, WeekBasis: ShuffleWeekBasis,
		LongestWin:  compareInts(obsWin, wins),
		LongestLoss: compareInts(obsLoss, losses),
		WorstWeek:   compareMoney(obsWorst, worst)}
}

func longestRun(seq []byte, letter byte) int {
	best, n := 0, 0
	for _, c := range seq {
		if c == letter {
			n++
			best = max(best, n)
		} else {
			n = 0
		}
	}
	return best
}

// rank is the nearest-rank index of percentile p in n sorted values.
func rank(p, n int) int {
	k := (p*n + 99) / 100
	return max(k, 1) - 1
}

func compareInts(observed int, xs []int) Comparison {
	s := slices.Clone(xs)
	slices.Sort(s)
	extreme := 0
	for _, x := range xs {
		if x >= observed {
			extreme++
		}
	}
	return Comparison{Observed: fmt.Sprint(observed), P5: fmt.Sprint(s[rank(5, len(s))]), P50: fmt.Sprint(s[rank(50, len(s))]),
		P95: fmt.Sprint(s[rank(95, len(s))]), AsExtreme: share(extreme, len(xs))}
}

func compareMoney(observed num.Money, xs []num.Money) Comparison {
	s := slices.Clone(xs)
	slices.SortFunc(s, func(a, b num.Money) int { c, _ := a.Cmp(b); return c })
	extreme := 0
	for _, x := range xs {
		if !less(observed, x) { // x <= observed
			extreme++
		}
	}
	amt := func(m num.Money) string { return toMoney(m).Amount }
	return Comparison{Observed: amt(observed), P5: amt(s[rank(5, len(s))]), P50: amt(s[rank(50, len(s))]),
		P95: amt(s[rank(95, len(s))]), AsExtreme: share(extreme, len(xs))}
}

// share is k/n as a decimal fraction to four places.
func share(k, n int) string {
	r, err := num.ParseRate(fmt.Sprint(k))
	if err != nil || n == 0 {
		return ""
	}
	d, _ := num.ParseRate(fmt.Sprint(n))
	q, err := r.DivRate(d)
	if err != nil {
		return ""
	}
	return q.String()
}

// sign is -1, 0 or 1 as m is below, at or above zero.
func sign(m num.Money) int {
	c, _ := m.Cmp(zero(m.Currency()))
	return c
}

// less reports a < b; both are in one currency.
func less(a, b num.Money) bool {
	c, _ := a.Cmp(b)
	return c < 0
}

func zero(cur num.Currency) num.Money { m, _ := num.ParseMoney("0", cur); return m }

func money(m wfa.Money, cur num.Currency) num.Money {
	v, _ := num.ParseMoney(m.Amount, cur)
	return v
}

func addMoney(m wfa.Money, add num.Money, cur num.Currency) wfa.Money {
	sum, _ := money(m, cur).Add(add)
	return toMoney(sum)
}
