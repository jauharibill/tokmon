package report

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/agg"
	"github.com/jauharibill/tokmon/internal/format"
	"github.com/jauharibill/tokmon/internal/model"
)

// CostBasis explains what the dollar figures mean; every export carries it.
const CostBasis = "API-equivalent cost at list prices in USD (subscription plans are not billed this); unpriced models are excluded from costs"

// Options select what an overview covers.
type Options struct {
	Range    string // 1h, 6h, 24h, 7d, 30d, 90d, all
	Provider string // "" = all providers
	Projects bool   // include the per-project breakdown (off by default: paths can name clients)
	TopN     int    // models/projects listed (default 8)
	MaxBars  int    // bars in the series before days are grouped (default 60)
}

// Overview is one usage report, shared by JSON export, text, PNG and MCP.
type Overview struct {
	GeneratedAt time.Time     `json:"generated_at"`
	Range       string        `json:"range"`
	Span        string        `json:"span"`
	Start       time.Time     `json:"start"`
	End         time.Time     `json:"end"`
	Provider    string        `json:"provider,omitempty"`
	Sources     []string      `json:"sources"`
	CostBasis   string        `json:"cost_basis"`
	Totals      TotalsOut     `json:"totals"`
	Providers   []GroupOut    `json:"providers"`
	Models      []GroupOut    `json:"models"`
	Projects    []GroupOut    `json:"projects,omitempty"`
	Series      SeriesOut     `json:"series"`
	Limits      []LimitOut    `json:"limits"`
	Unpriced    []UnpricedOut `json:"unpriced_models,omitempty"`
}

type TotalsOut struct {
	CostUSD     float64 `json:"cost_usd"`
	Calls       int     `json:"calls"`
	Tokens      int64   `json:"tokens"`
	Input       int64   `json:"input_tokens"`
	CacheRead   int64   `json:"cache_read_tokens"`
	CacheWrite  int64   `json:"cache_write_tokens"`
	Output      int64   `json:"output_tokens"`
	CacheHitPct float64 `json:"cache_hit_pct"`
	Unpriced    int     `json:"unpriced_calls"`
}

type GroupOut struct {
	Name string `json:"name"`
	TotalsOut
}

type SeriesOut struct {
	Unit       string     `json:"unit"` // minute, "5 minutes", hour, day, "N days"
	DaysPerBar int        `json:"days_per_bar"`
	Points     []PointOut `json:"points"`
}

type PointOut struct {
	Start      time.Time               `json:"start"`
	End        time.Time               `json:"end"`
	Label      string                  `json:"label"`
	CostUSD    float64                 `json:"cost_usd"`
	Tokens     int64                   `json:"tokens"`
	Calls      int                     `json:"calls"`
	ByProvider map[string]ProviderSlot `json:"by_provider,omitempty"`
}

type ProviderSlot struct {
	CostUSD float64 `json:"cost_usd"`
	Tokens  int64   `json:"tokens"`
	Calls   int     `json:"calls"`
}

type LimitOut struct {
	Provider string     `json:"provider"`
	Account  string     `json:"account,omitempty"` // "main", "work"… when known
	Window   string     `json:"window"`
	UsedPct  *float64   `json:"used_pct"` // null when unknown
	ResetsAt *time.Time `json:"resets_at,omitempty"`
	Source   string     `json:"source"` // exact | estimate
	AsOf     *time.Time `json:"as_of,omitempty"`
	Plan     string     `json:"plan,omitempty"`
	Note     string     `json:"note,omitempty"`
}

type UnpricedOut struct {
	Model string `json:"model"`
	Calls int    `json:"calls"`
}

func totalsOut(t agg.Totals) TotalsOut {
	return TotalsOut{
		CostUSD: round(t.Cost, 4), Calls: t.Calls, Tokens: t.Tokens(), Input: t.In, CacheRead: t.CacheRead,
		CacheWrite: t.CacheWrite, Output: t.Out, CacheHitPct: round(t.CacheHit()*100, 1), Unpriced: t.UnpricedCall,
	}
}

func round(v float64, d int) float64 {
	p := 1.0
	for range d {
		p *= 10
	}
	return float64(int64(v*p+0.5)) / p
}

// Build assembles an overview. evs are all loaded events (time-sorted),
// lims the current limit windows, sources the enabled source names.
func Build(evs []model.UsageEvent, lims []model.LimitStatus, sources []string, now time.Time, o Options) Overview {
	if o.TopN <= 0 {
		o.TopN = 8
	}
	if o.MaxBars <= 0 {
		o.MaxBars = 60
	}
	var first time.Time
	if len(evs) > 0 {
		first = evs[0].Time
	}
	all := agg.Filter(evs, time.Time{}, o.Provider)
	per := agg.NewPeriod(o.Range, all, first, now, o.MaxBars)
	in := agg.Filter(all, per.Start, "")

	ov := Overview{
		GeneratedAt: now, Range: o.Range, Span: per.Span, Start: per.Start, End: now,
		Provider: o.Provider, Sources: sources, CostBasis: CostBasis,
		Totals: totalsOut(agg.Sum(in)),
	}
	for _, g := range agg.By(in, func(e model.UsageEvent) string { return e.Provider }) {
		ov.Providers = append(ov.Providers, GroupOut{g.Key, totalsOut(g.Totals)})
	}
	for i, g := range agg.By(in, func(e model.UsageEvent) string { return e.Provider + " · " + e.Model }) {
		if i == o.TopN {
			break
		}
		ov.Models = append(ov.Models, GroupOut{g.Key, totalsOut(g.Totals)})
	}
	if o.Projects {
		for i, g := range agg.By(in, func(e model.UsageEvent) string { return format.Project(e.Project) }) {
			if i == o.TopN {
				break
			}
			ov.Projects = append(ov.Projects, GroupOut{g.Key, totalsOut(g.Totals)})
		}
	}
	ov.Series = SeriesOut{Unit: per.Unit(), DaysPerBar: per.K}
	for i, b := range per.Buckets {
		pt := PointOut{Start: b.Start, End: b.End, Label: per.Label(i), CostUSD: round(b.TotalCost, 4),
			Tokens: b.TotalToken, Calls: b.TotalCalls, ByProvider: map[string]ProviderSlot{}}
		for p, c := range b.Calls {
			pt.ByProvider[p] = ProviderSlot{CostUSD: round(b.Cost[p], 4), Tokens: b.Tokens[p], Calls: c}
		}
		ov.Series.Points = append(ov.Series.Points, pt)
	}
	for _, l := range lims {
		if o.Provider != "" && l.Provider != o.Provider {
			continue
		}
		l = l.AsOf(now)
		lo := LimitOut{Provider: l.Provider, Account: l.Account, Window: l.Window, Source: l.Source, Plan: l.Plan, Note: l.Note}
		if l.HasPct {
			v := round(l.UsedPct, 1)
			lo.UsedPct = &v
		}
		if !l.ResetsAt.IsZero() {
			t := l.ResetsAt
			lo.ResetsAt = &t
		}
		if !l.Updated.IsZero() {
			t := l.Updated
			lo.AsOf = &t
		}
		ov.Limits = append(ov.Limits, lo)
	}
	for m, n := range agg.UnpricedModels(in) {
		ov.Unpriced = append(ov.Unpriced, UnpricedOut{m, n})
	}
	sort.Slice(ov.Unpriced, func(i, j int) bool { return ov.Unpriced[i].Calls > ov.Unpriced[j].Calls })
	return ov
}

// Text renders the overview as plain lines that read well in a terminal, a
// Slack/Telegram message (inside a code block) and an agent transcript.
func Text(ov Overview) string {
	var b strings.Builder
	scope := "all providers"
	if ov.Provider != "" {
		scope = ov.Provider
	}
	fmt.Fprintf(&b, "tokmon · %s · %s (%s → %s)\n", scope, ov.Span,
		ov.Start.Local().Format("02 Jan 15:04"), ov.End.Local().Format("02 Jan 15:04"))
	t := ov.Totals
	fmt.Fprintf(&b, "Total %s · %d calls · %s tokens (in %s, cache read %s, cache write %s, out %s) · cache hit %.0f%%\n",
		format.USD(t.CostUSD), t.Calls, format.Tokens(t.Tokens), format.Tokens(t.Input), format.Tokens(t.CacheRead),
		format.Tokens(t.CacheWrite), format.Tokens(t.Output), t.CacheHitPct)

	if len(ov.Providers) > 0 {
		b.WriteString("\nBy provider\n")
		for _, g := range ov.Providers {
			fmt.Fprintf(&b, "  %-12s %9s  %6d calls  %8s tokens\n", g.Name, costText(g.TotalsOut), g.Calls, format.Tokens(g.Tokens))
		}
	}

	if pts := ov.Series.Points; len(pts) > 0 {
		top := 0.0
		for _, p := range pts {
			top = max(top, p.CostUSD)
		}
		fmt.Fprintf(&b, "\nCost per %s\n", ov.Series.Unit)
		// Long series are summarised to the last 14 bars in text; the image
		// and JSON carry all of them.
		from := 0
		if len(pts) > 14 {
			from = len(pts) - 14
			fmt.Fprintf(&b, "  (last 14 of %d bars)\n", len(pts))
		}
		for _, p := range pts[from:] {
			fmt.Fprintf(&b, "  %-13s %-24s %9s  %5d calls\n", p.Label, bar(p.CostUSD, top, 24), format.USD(p.CostUSD), p.Calls)
		}
	}

	if len(ov.Models) > 0 {
		b.WriteString("\nTop models\n")
		for _, g := range ov.Models {
			fmt.Fprintf(&b, "  %-40s %9s  %6d calls\n", format.Trunc(g.Name, 40), costText(g.TotalsOut), g.Calls)
		}
	}
	if len(ov.Projects) > 0 {
		b.WriteString("\nTop projects\n")
		for _, g := range ov.Projects {
			fmt.Fprintf(&b, "  %-40s %9s  %6d calls\n", format.Trunc(g.Name, 40), costText(g.TotalsOut), g.Calls)
		}
	}

	if len(ov.Limits) > 0 {
		b.WriteString("\nLimits\n")
		for _, l := range ov.Limits {
			b.WriteString("  " + LimitLine(l, ov.GeneratedAt) + "\n")
		}
	}
	if len(ov.Unpriced) > 0 {
		var ms []string
		for _, u := range ov.Unpriced {
			ms = append(ms, fmt.Sprintf("%s (%d)", u.Model, u.Calls))
		}
		b.WriteString("\nUnpriced (not in totals): " + strings.Join(ms, ", ") + "\n")
	}
	b.WriteString("\n" + ov.CostBasis + ".\n")
	return b.String()
}

// LimitLine describes one limit window in words.
func LimitLine(l LimitOut, now time.Time) string {
	used := "unknown"
	if l.UsedPct != nil {
		used = fmt.Sprintf("%.0f%% used", *l.UsedPct)
	}
	s := fmt.Sprintf("%-18s %-12s %s", model.WhoName(l.Provider, l.Account), l.Window, used)
	if l.ResetsAt != nil {
		s += " · resets in " + format.Until(*l.ResetsAt, now)
	}
	s += " [" + l.Source
	if l.AsOf != nil && now.Sub(*l.AsOf) > 2*time.Minute {
		s += ", as of " + l.AsOf.Local().Format("15:04")
	}
	s += "]"
	if l.Note != "" {
		s += " " + l.Note
	}
	return s
}

func costText(t TotalsOut) string {
	if t.Calls > 0 && t.Unpriced == t.Calls {
		return "?"
	}
	return format.USD(t.CostUSD)
}

func bar(v, top float64, w int) string {
	if top <= 0 || v <= 0 {
		return ""
	}
	n := int(v/top*float64(w) + 0.5)
	return strings.Repeat("█", max(1, n))
}
