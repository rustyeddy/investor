package ledger

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// WriteRiskSummary writes a short human summary of x: per run, the settings in
// force, sizing and rejections, the risk-multiple distribution, excess losses,
// the account's unrealized range and open positions, and what is unavailable.
// Each trade's figures are in the JSON.
func WriteRiskSummary(w io.Writer, x Risk) error {
	p := &printer{w: w}
	p.f("Risk and exposure v%d (ledger v%d): %s (%s, %s %s), evidence %s\n", x.Version, x.LedgerVersion,
		x.Experiment, x.Package, x.Instrument, x.Interval, x.Evidence)
	p.f("  risk multiple: %s\n", x.MultipleBasis)
	p.f("  a planned risk is not a maximum loss: gaps and entry slippage can exceed it, as excess loss records\n")
	for _, s := range x.Problems {
		p.f("  problem: %s\n", s)
	}
	analysed := 0
	for _, r := range x.Runs {
		if r.Analysed {
			analysed++
		}
		p.riskRun(r, x.Instrument)
	}
	p.f("\n%d of %d runs analysed.\n", analysed, len(x.Runs))
	return p.err
}

func (p *printer) riskRun(r RunRisk, instrument string) {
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
	if s := settingsText(r.Settings, instrument); s != "" {
		p.f("  settings: %s\n", s)
	}
	p.f("  %d closed trades, %d still open at the end\n", len(r.Trades), r.OpenAtEnd)
	for _, c := range r.Sizing {
		limit := "binding limit " + c.Limit
		if c.Limit == LimitNotRecorded {
			limit = "binding limit not recorded"
		}
		p.f("  sized, %s: %d entry orders, %d filled, %d rejected, %d other\n", limit, c.Orders, c.Filled, c.Rejected, c.Other)
	}
	if len(r.Rejections) == 0 {
		p.f("  rejected: none\n")
	}
	for _, c := range r.Rejections {
		p.f("  rejected %s: %d × %s (first: %s)\n", c.Action, c.Count, c.Reason, c.Example)
	}
	if len(r.RiskMultiples) > 0 {
		tw := tabwriter.NewWriter(p.w, 0, 0, 2, ' ', tabwriter.AlignRight)
		row := func(cols ...string) {
			if p.err == nil {
				_, p.err = fmt.Fprintf(tw, "  %s\t\n", strings.Join(cols, "\t"))
			}
		}
		row("risk multiple", "n", "min", "p10", "p25", "p50", "p75", "p90", "max", "mean", "below -1")
		for _, g := range r.RiskMultiples {
			name := g.Key
			if g.By != "all" {
				name = g.By + "=" + g.Key
			}
			row(name, fmt.Sprint(g.N), g.Min, g.P10, g.P25, g.P50, g.P75, g.P90, g.Max, g.Mean, fmt.Sprint(g.Below))
		}
		if p.err == nil {
			p.err = tw.Flush()
		}
	}
	if e := r.Excess; e.Trades > 0 {
		share := ""
		if e.Share != "" {
			share = fmt.Sprintf(" (%s%%)", trim(roundTo(e.Share, 2)))
		}
		p.f("  excess loss: %d of %d losing trades lost more than planned%s", e.WithExcess, e.Losses, share)
		if e.Total != nil {
			p.f("; total %s, largest %s (%s)", moneyText(e.Total), moneyText(e.Largest), e.LargestOf)
		}
		p.f("\n")
	}
	if a := r.Account; a != nil {
		p.f("  account: %d frames", a.Frames)
		if a.FramesOpen != nil {
			p.f(", %d with positions open, at most %d at once (first %s)", *a.FramesOpen, *a.MaxOpen, a.MaxOpenAt.Format(time.RFC3339))
		}
		p.f("\n")
		markText := func(name string, m *Mark) {
			if m == nil {
				p.f("  largest unrealized %s: none\n", name)
				return
			}
			p.f("  largest unrealized %s: %s (%s%% of balance %s) at %s\n", name, moneyText(&m.Unrealized),
				trim(roundTo(m.PctBalance, 2)), m.Balance.Amount, m.Time.Format(time.RFC3339))
		}
		markText("loss", a.WorstOpen)
		markText("gain", a.BestOpen)
		if a.OpenMissing > 0 {
			p.f("  %d frames do not record the open position count\n", a.OpenMissing)
		}
	}
	for _, u := range r.Unavailable {
		p.f("  unavailable: %s: %s\n", u.Figure, u.Reason)
	}
}

// settingsText is the recorded settings' scalar values in key order, then the
// instrument's own row.
func settingsText(raw json.RawMessage, instrument string) string {
	if raw == nil {
		return ""
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return "not readable"
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if k == "instruments" {
			continue
		}
		parts = append(parts, k+" "+scalarText(m[k]))
	}
	var rows []map[string]json.RawMessage
	if json.Unmarshal(m["instruments"], &rows) == nil {
		for _, row := range rows {
			if scalarText(row["instrument"]) != instrument {
				continue
			}
			var fields []string
			for _, k := range slices.Sorted(maps.Keys(row)) {
				if k != "instrument" {
					fields = append(fields, k+" "+scalarText(row[k]))
				}
			}
			parts = append(parts, instrument+": "+strings.Join(fields, ", "))
		}
	}
	return strings.Join(parts, ", ")
}

// scalarText is a JSON string without quotes, a money object as "amount
// currency", and anything else as written.
func scalarText(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	var money struct{ Amount, Currency string }
	if json.Unmarshal(v, &money) == nil && money.Amount != "" {
		return money.Amount + " " + money.Currency
	}
	return string(v)
}

// roundTo writes a decimal to places, or as recorded when it is not one.
func roundTo(s string, places int) string {
	if r := rat(s); r != nil {
		return r.FloatString(places)
	}
	return s
}
