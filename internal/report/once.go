// Package report prints a plain-text summary (tokmon --once).
package report

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jauharibill/tokmon/internal/agg"
	"github.com/jauharibill/tokmon/internal/format"
	"github.com/jauharibill/tokmon/internal/model"
)

// Once writes totals, per-day, per-model, limits and unpriced models.
func Once(w io.Writer, evs []model.UsageEvent, lims []model.LimitStatus, since time.Time, provider string, now time.Time) {
	sel := agg.Filter(evs, since, provider)
	tot := agg.Sum(sel)
	fmt.Fprintf(w, "tokmon — since %s%s\n", since.Format("2006-01-02 15:04"), provLabel(provider))
	fmt.Fprintf(w, "API-equivalent cost (list price; subscription plans are not billed this)\n\n")
	fmt.Fprintf(w, "Total  %s  · %d calls · %s tokens (in %s, cache read %s, cache write %s, out %s) · cache hit %.0f%%\n\n",
		format.USD(tot.Cost), tot.Calls, format.Tokens(tot.Tokens()), format.Tokens(tot.In),
		format.Tokens(tot.CacheRead), format.Tokens(tot.CacheWrite), format.Tokens(tot.Out), 100*tot.CacheHit())

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "DAY\tPROVIDER\tCALLS\tINPUT\tCACHE R\tCACHE W\tOUTPUT\tCOST\t")
	days := agg.By(sel, func(e model.UsageEvent) string {
		return e.Time.Local().Format("2006-01-02") + "\x00" + e.Provider
	})
	sort.Slice(days, func(i, j int) bool { return days[i].Key < days[j].Key })
	for _, g := range days {
		d, p, _ := strings.Cut(g.Key, "\x00")
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\t\n", d, p, g.Calls,
			format.Tokens(g.In), format.Tokens(g.CacheRead), format.Tokens(g.CacheWrite), format.Tokens(g.Out), costCell(g.Totals))
	}
	tw.Flush()
	fmt.Fprintln(w)

	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "MODEL\tCALLS\tTOKENS\tCACHE HIT\tCOST\t")
	for _, g := range agg.By(sel, func(e model.UsageEvent) string { return e.Provider + " " + e.Model }) {
		fmt.Fprintf(tw, "%s\t%d\t%s\t%.0f%%\t%s\t\n", g.Key, g.Calls, format.Tokens(g.Tokens()), 100*g.CacheHit(), costCell(g.Totals))
	}
	tw.Flush()
	fmt.Fprintln(w)

	fmt.Fprintln(w, "LIMITS")
	if len(lims) == 0 {
		fmt.Fprintln(w, "  (none recorded)")
	}
	whoW := 12
	for _, l := range lims {
		whoW = max(whoW, len(l.Who()))
	}
	for _, l := range lims {
		l = l.AsOf(now)
		pct := "    -"
		if l.HasPct {
			pct = fmt.Sprintf("%4.0f%%", l.UsedPct)
		}
		age := ""
		if l.ShowAge(now) {
			age = " · seen " + format.Ago(l.Updated, now)
		}
		reset := format.Until(l.ResetsAt, now)
		fmt.Fprintf(w, "  %-*s %-8s %s used · resets in %-7s [%s]%s %s\n",
			whoW, l.Who(), l.Window, pct, reset, l.Source, age, l.Note)
	}

	if un := agg.UnpricedModels(sel); len(un) > 0 {
		keys := make([]string, 0, len(un))
		for k := range un {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Fprintln(w, "\nUNPRICED MODELS (cost shown as ?, excluded from totals):")
		for _, k := range keys {
			fmt.Fprintf(w, "  %-40s %d calls\n", k, un[k])
		}
	}
}

func costCell(t agg.Totals) string {
	s := format.USD(t.Cost)
	if t.UnpricedCall > 0 {
		if t.UnpricedCall == t.Calls {
			return "?"
		}
		s += "+?"
	}
	return s
}

func provLabel(p string) string {
	if p == "" {
		return ""
	}
	return " · " + p
}
