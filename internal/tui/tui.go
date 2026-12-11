// Package tui is the interactive dashboard.
package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/table"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/jauharibill/tokmon/internal/agg"
	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/format"
	"github.com/jauharibill/tokmon/internal/model"
)

const refreshEvery = 5 * time.Second

type tab int

const (
	tabOverview tab = iota
	tabCalls
	tabCharts
	tabBreakdown
)

var tabNames = []string{"Overview", "Calls", "Charts", "Breakdown"}

var ranges = []struct {
	name string
	days int // 0 = special
}{{"today", 1}, {"7d", 7}, {"30d", 30}, {"90d", 90}, {"all", 0}}

var sortNames = []string{"time", "cost", "tokens"}

type refreshedMsg struct {
	limits []model.LimitStatus
}
type tickMsg time.Time

// Model is the bubbletea model.
type Model struct {
	a         *app.App
	w, h      int
	tab       tab
	rangeIdx  int
	provIdx   int
	providers []string // "" first = all
	evs       []model.UsageEvent
	limits    []model.LimitStatus
	updated   time.Time
	loading   bool
	firstLoad bool

	table     table.Model
	calls     []model.UsageEvent
	filter    textinput.Model
	filtering bool
	sortBy    int
	detail    bool
	stacked   bool // Charts tab: one stacked chart instead of a panel per provider
}

// Run starts the dashboard.
func Run(a *app.App) error {
	ti := textinput.New()
	ti.Placeholder = "model, project or provider"
	ti.Prompt = "/ "
	t := table.New(table.WithFocused(true))
	st := table.DefaultStyles()
	st.Header = st.Header.Bold(true).Foreground(lipgloss.Color("252")).BorderBottom(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(lipgloss.Color("240"))
	st.Selected = st.Selected.Foreground(lipgloss.Color("#1A1A1A")).Background(accent).Bold(false)
	t.SetStyles(st)
	m := Model{
		a: a, filter: ti, table: t, rangeIdx: 1, loading: true, firstLoad: true,
		evs: a.Store.Events(), providers: []string{""},
	}
	m.syncProviders()
	_, err := tea.NewProgram(m, tea.WithAltScreen()).Run()
	return err
}

func refreshCmd(a *app.App) tea.Cmd {
	return func() tea.Msg {
		a.Refresh()
		lims, _ := a.Limits(context.Background(), time.Now())
		return refreshedMsg{limits: lims}
	}
}

func tick() tea.Cmd {
	return tea.Tick(refreshEvery, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) Init() tea.Cmd { return tea.Batch(refreshCmd(m.a), tick()) }

func (m *Model) syncProviders() {
	ps := append([]string{""}, agg.Providers(m.evs)...)
	cur := m.provider()
	m.providers = ps
	m.provIdx = 0
	for i, p := range ps {
		if p == cur {
			m.provIdx = i
		}
	}
}

func (m Model) provider() string {
	if m.provIdx < len(m.providers) {
		return m.providers[m.provIdx]
	}
	return ""
}

func (m Model) since(now time.Time) time.Time {
	r := ranges[m.rangeIdx]
	if r.days == 0 {
		return time.Time{}
	}
	return agg.DayStart(now).AddDate(0, 0, -(r.days - 1))
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		if m.w <= 0 || m.h <= 0 { // some PTYs report 0x0
			m.w, m.h = 120, 40
		}
		m.layoutTable()
		return m, nil
	case tickMsg:
		if m.loading {
			return m, tick()
		}
		m.loading = true
		return m, tea.Batch(refreshCmd(m.a), tick())
	case refreshedMsg:
		m.loading, m.firstLoad = false, false
		m.evs = m.a.Store.Events()
		m.limits = msg.limits
		m.updated = time.Now()
		m.syncProviders()
		m.rebuildCalls()
		return m, nil
	case tea.KeyMsg:
		if m.filtering {
			switch msg.String() {
			case "enter", "esc":
				m.filtering = false
				m.filter.Blur()
				if msg.String() == "esc" {
					m.filter.SetValue("")
				}
				m.rebuildCalls()
				return m, nil
			}
			var cmd tea.Cmd
			m.filter, cmd = m.filter.Update(msg)
			m.rebuildCalls()
			return m, cmd
		}
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "1", "2", "3", "4":
			m.tab = tab(msg.String()[0] - '1')
			m.layoutTable()
			return m, nil
		case "tab", "right", "l":
			if m.tab != tabCalls || msg.String() == "tab" {
				m.tab = (m.tab + 1) % 4
				m.layoutTable()
				return m, nil
			}
		case "shift+tab", "left", "h":
			if m.tab != tabCalls || msg.String() == "shift+tab" {
				m.tab = (m.tab + 3) % 4
				m.layoutTable()
				return m, nil
			}
		case "r":
			m.rangeIdx = (m.rangeIdx + 1) % len(ranges)
			m.rebuildCalls()
			return m, nil
		case "p":
			m.provIdx = (m.provIdx + 1) % len(m.providers)
			m.rebuildCalls()
			return m, nil
		case "u":
			if !m.loading {
				m.loading = true
				return m, refreshCmd(m.a)
			}
			return m, nil
		}
		if m.tab == tabCharts && msg.String() == "v" {
			m.stacked = !m.stacked
			return m, nil
		}
		if m.tab == tabCalls {
			switch msg.String() {
			case "/":
				m.filtering = true
				m.filter.Focus()
				return m, textinput.Blink
			case "s":
				m.sortBy = (m.sortBy + 1) % len(sortNames)
				m.rebuildCalls()
				return m, nil
			case "enter":
				m.detail = !m.detail
				m.layoutTable()
				return m, nil
			case "esc":
				m.detail = false
				m.filter.SetValue("")
				m.rebuildCalls()
				m.layoutTable()
				return m, nil
			}
			var cmd tea.Cmd
			m.table, cmd = m.table.Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

func (m Model) View() string {
	if m.w == 0 {
		return "loading…"
	}
	var body string
	switch m.tab {
	case tabOverview:
		body = m.viewOverview()
	case tabCalls:
		body = m.viewCalls()
	case tabCharts:
		body = m.viewCharts()
	case tabBreakdown:
		body = m.viewBreakdown()
	}
	header := m.viewHeader()
	footer := m.viewFooter()
	bodyH := m.h - lipgloss.Height(header) - lipgloss.Height(footer)
	body = lipgloss.NewStyle().Height(bodyH).MaxHeight(bodyH).MaxWidth(m.w).Render(body)
	return lipgloss.JoinVertical(lipgloss.Left, header, body, footer)
}

func (m Model) viewHeader() string {
	var tabs []string
	for i, n := range tabNames {
		label := fmt.Sprintf("%d %s", i+1, n)
		if tab(i) == m.tab {
			tabs = append(tabs, tabOn.Render(label))
		} else {
			tabs = append(tabs, tabOff.Render(label))
		}
	}
	prov := m.provider()
	if prov == "" {
		prov = "all"
	}
	status := "updated " + m.updated.Format("15:04:05")
	switch {
	case m.firstLoad:
		status = warnStyle.Render("scanning logs…")
	case m.loading:
		status = dim.Render("refreshing…")
	}
	left := title.Render("◆ tokmon ") + strings.Join(tabs, "")
	right := dim.Render("range ") + bold.Render(ranges[m.rangeIdx].name) +
		dim.Render("  provider ") + providerStyle(prov).Bold(true).Render(prov) + "  " + status
	gap := m.w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return left + "\n" + right + "\n"
	}
	return left + strings.Repeat(" ", gap) + right + "\n"
}

func (m Model) viewFooter() string {
	keys := "1-4/tab switch · r range · p provider · u refresh · q quit"
	if m.tab == tabCharts {
		mode := "split"
		if m.stacked {
			mode = "stacked"
		}
		keys = "v view:" + mode + " · " + keys
	}
	if m.tab == tabCalls {
		keys = "↑↓ move · / filter · s sort:" + sortNames[m.sortBy] + " · enter detail · esc clear · " + keys
	}
	errs := m.a.Store.Errs()
	if len(errs) > 0 {
		keys = warnStyle.Render(fmt.Sprintf("%d read warning(s): %s", len(errs), format.Trunc(errs[0].Error(), 60))) + "  " + keys
	}
	return "\n" + dim.Render(format.Trunc(keys, max(10, m.w)))
}

// ---------- Overview ----------

func (m Model) viewOverview() string {
	now := time.Now()
	prov := m.provider()
	type span struct {
		name  string
		since time.Time
	}
	spans := []span{
		{"Today", agg.DayStart(now)},
		{"Last 7 days", agg.DayStart(now).AddDate(0, 0, -6)},
		{"This month", agg.MonthStart(now)},
		{"All time", time.Time{}},
	}
	cw := max(20, (m.w-4*2)/4-2)
	var cards []string
	for _, s := range spans {
		t := agg.Sum(agg.Filter(m.evs, s.since, prov))
		cost := format.USD(t.Cost)
		if t.UnpricedCall > 0 {
			cost += dim.Render(" +?")
		}
		c := dim.Render(s.name) + "\n" + bigNum.Render(cost) + "\n" +
			fmt.Sprintf("%s tok · %d calls", format.Tokens(t.Tokens()), t.Calls) + "\n" +
			dim.Render(fmt.Sprintf("cache hit %.0f%%", 100*t.CacheHit()))
		cards = append(cards, card.Width(cw).Render(c))
	}
	out := lipgloss.JoinHorizontal(lipgloss.Top, cards...) + "\n"

	// Today per provider chips.
	today := agg.Filter(m.evs, agg.DayStart(now), "")
	var chips []string
	for _, g := range agg.By(today, func(e model.UsageEvent) string { return e.Provider }) {
		chips = append(chips, providerStyle(g.Key).Render("■ "+g.Key)+" "+format.USD(g.Cost)+dim.Render(fmt.Sprintf(" (%d calls)", g.Calls)))
	}
	if len(chips) > 0 {
		out += " " + dim.Render("today: ") + strings.Join(chips, "   ") + "\n"
	}

	out += "\n" + section.Render(" Usage limits") + dim.Render("  (exact = reported by the tool, estimate = derived from logs)") + "\n"
	out += m.viewLimits(now) + "\n"

	// Daily cost chart for the last N days that fit.
	days := min(60, max(7, (m.w-12)/3))
	bs := agg.Series(agg.Filter(m.evs, time.Time{}, prov), now, 24*time.Hour, days)
	out += section.Render(fmt.Sprintf(" Daily cost — last %d days", days)) + "  " + legend(m.chartOrder()) + "\n"
	chartH := max(4, m.h-lipgloss.Height(out)-6)
	out += m.renderCostChart(bs, chartH, 2, 1)
	return out
}

func (m Model) viewLimits(now time.Time) string {
	if len(m.limits) == 0 {
		if m.firstLoad {
			return dim.Render("  reading…")
		}
		return dim.Render("  no limit data")
	}
	gw := max(10, min(40, m.w-70))
	var b strings.Builder
	for _, l := range m.limits {
		l = l.AsOf(now)
		name := padRight(providerStyle(l.Provider).Render(l.Provider)+" "+l.Window, 22)
		src := dim.Render("[" + l.Source + "]")
		if l.Source == "exact" {
			src = okStyle.Render("[exact]")
		}
		reset := "resets in " + format.Until(l.ResetsAt, now)
		if l.ResetsAt.IsZero() {
			reset = ""
		}
		extra := ""
		if l.Provider == "codex" && !l.Updated.IsZero() && l.HasPct {
			extra = dim.Render(" · last seen " + format.Ago(l.Updated, now))
		}
		if l.Plan != "" {
			extra += dim.Render(" · plan " + l.Plan)
		}
		if l.HasPct {
			fmt.Fprintf(&b, "  %s %s %s  %-16s %s%s", name, gauge(l.UsedPct, gw), padLeft(fmt.Sprintf("%.0f%%", l.UsedPct), 4), reset, src, extra)
			if l.Note != "" && !l.ResetsAt.IsZero() {
				b.WriteString(dim.Render("  " + l.Note))
			}
		} else {
			hint := ""
			if l.Source == "estimate" && l.Provider == "claude-code" && m.w >= 120 {
				hint = dim.Render("  (% needs a config limit or --claude-oauth)")
			}
			if reset != "" {
				reset += "  "
			}
			fmt.Fprintf(&b, "  %s %s  %s%s%s%s", name, l.Note, reset, src, extra, hint)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (m Model) chartOrder() []string {
	if p := m.provider(); p != "" {
		return []string{p}
	}
	return agg.Providers(m.evs)
}

func (m Model) renderCostChart(bs []agg.Bucket, height, colW, gap int) string {
	cols := make([]map[string]float64, len(bs))
	labels := make([]string, len(bs))
	maxV := 0.0
	for i, b := range bs {
		cols[i] = b.Cost
		maxV = max(maxV, b.TotalCost)
		if step := max(1, 7/(colW+gap)); (len(bs)-1-i)%step == 0 {
			labels[i] = b.Start.Format("02/01")
		}
	}
	lines := stackedBars(cols, m.chartOrder(), height, colW, gap)
	width := len(bs)*(colW+gap) - gap
	var out strings.Builder
	axisW := 8
	for i, l := range lines {
		lab := ""
		switch i {
		case 0:
			lab = format.USD(maxV)
		case len(lines) / 2:
			lab = format.USD(maxV / 2)
		}
		out.WriteString(dim.Render(padLeft(lab, axisW-1)) + " " + l + "\n")
	}
	out.WriteString(strings.Repeat(" ", axisW) + xLabels(labels, colW, gap, width) + "\n")
	if n := len(bs); n > 0 {
		out.WriteString(strings.Repeat(" ", axisW) + dim.Render("today ") + bold.Render(format.USD(bs[n-1].TotalCost)) +
			dim.Render(" · avg/day ") + bold.Render(format.USD(avgCost(bs))) + "\n")
	}
	return out.String()
}

func avgCost(bs []agg.Bucket) float64 {
	t := 0.0
	for _, b := range bs {
		t += b.TotalCost
	}
	return t / float64(len(bs))
}

// ---------- Calls ----------

func (m *Model) rebuildCalls() {
	now := time.Now()
	sel := agg.Filter(m.evs, m.since(now), m.provider())
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	calls := make([]model.UsageEvent, 0, len(sel))
	for _, e := range sel {
		if q != "" && !strings.Contains(strings.ToLower(e.Model+" "+e.Project+" "+e.Provider+" "+e.Session), q) {
			continue
		}
		calls = append(calls, e)
	}
	switch m.sortBy {
	case 0:
		sort.SliceStable(calls, func(i, j int) bool { return calls[i].Time.After(calls[j].Time) })
	case 1:
		sort.SliceStable(calls, func(i, j int) bool { return calls[i].CostUSD > calls[j].CostUSD })
	case 2:
		sort.SliceStable(calls, func(i, j int) bool { return calls[i].TotalTokens() > calls[j].TotalTokens() })
	}
	const maxRows = 5000
	if len(calls) > maxRows {
		calls = calls[:maxRows]
	}
	m.calls = calls
	m.layoutTable()
}

func (m *Model) layoutTable() {
	if m.w == 0 {
		return
	}
	fixed := []table.Column{
		{Title: "Time", Width: 14}, {Title: "Provider", Width: 11}, {Title: "Model", Width: 22},
		{Title: "Project", Width: 10}, {Title: "Input", Width: 7}, {Title: "Cache R", Width: 8},
		{Title: "Cache W", Width: 8}, {Title: "Output", Width: 7}, {Title: "Cost", Width: 9},
	}
	used := 0
	for _, c := range fixed {
		used += c.Width + 2
	}
	fixed[3].Width = max(10, m.w-used+fixed[3].Width-2)
	rows := make([]table.Row, len(m.calls))
	for i, e := range m.calls {
		rows[i] = table.Row{
			e.Time.Local().Format("01-02 15:04:05"),
			e.Provider,
			format.Trunc(e.Model+ifs(e.Advisor, " (advisor)"), fixed[2].Width),
			format.TruncLeft(format.Project(e.Project), fixed[3].Width),
			padLeft(format.Tokens(e.In), 7),
			padLeft(format.Tokens(e.CacheRead), 8),
			padLeft(format.Tokens(e.CacheWrite+e.CacheWrite1h), 8),
			padLeft(format.Tokens(e.Out), 7),
			padLeft(format.Cost(e.CostUSD, e.Priced), 9),
		}
	}
	m.table.SetColumns(fixed) // always 9 columns, so existing rows stay valid
	m.table.SetRows(rows)
	h := m.h - 8
	if m.detail {
		h -= 9
	}
	if m.filtering || m.filter.Value() != "" {
		h--
	}
	m.table.SetHeight(max(3, h))
	m.table.SetWidth(m.w)
	if c := m.table.Cursor(); len(rows) > 0 && (c < 0 || c >= len(rows)) {
		m.table.SetCursor(min(max(c, 0), len(rows)-1))
	}
}

func (m Model) viewCalls() string {
	var b strings.Builder
	t := agg.Sum(m.calls)
	cost := format.USD(t.Cost)
	if t.UnpricedCall > 0 {
		cost += fmt.Sprintf(" (+%d unpriced)", t.UnpricedCall)
	}
	b.WriteString(fmt.Sprintf(" %s calls · %s tokens · %s", bold.Render(fmt.Sprint(t.Calls)), bold.Render(format.Tokens(t.Tokens())), bold.Render(cost)))
	if len(m.calls) >= 5000 {
		b.WriteString(dim.Render(" · showing first 5000"))
	}
	b.WriteString("\n")
	if m.filtering || m.filter.Value() != "" {
		b.WriteString(m.filter.View() + "\n")
	}
	b.WriteString(m.table.View() + "\n")
	if m.detail {
		b.WriteString(m.viewDetail())
	}
	return b.String()
}

func (m Model) viewDetail() string {
	i := m.table.Cursor()
	if i < 0 || i >= len(m.calls) {
		return ""
	}
	e := m.calls[i]
	price := "list-price estimate"
	if e.ReportedCost > 0 {
		price = "cost reported by the tool"
	}
	if !e.Priced {
		price = "model not in price table (run `tokmon prices update`)"
	}
	lines := []string{
		fmt.Sprintf("%s  %s  %s", bold.Render(e.Time.Local().Format("2006-01-02 15:04:05")), providerStyle(e.Provider).Render(e.Provider), bold.Render(e.Model)),
		fmt.Sprintf("project  %s", format.Project(e.Project)),
		fmt.Sprintf("session  %s", e.Session),
		fmt.Sprintf("input %s · cache read %s · cache write 5m %s · cache write 1h %s", fmtInt(e.In), fmtInt(e.CacheRead), fmtInt(e.CacheWrite), fmtInt(e.CacheWrite1h)),
		fmt.Sprintf("output %s (reasoning %s)%s%s", fmtInt(e.Out), fmtInt(e.Reasoning), ifs(e.Fast, " · fast mode (2x)"), ifs(e.Advisor, " · advisor-tool sub-call")),
		fmt.Sprintf("cost %s  %s", bold.Render(format.Cost(e.CostUSD, e.Priced)), dim.Render(price)),
	}
	return card.Width(max(40, m.w-4)).Render(strings.Join(lines, "\n")) + "\n"
}

func fmtInt(n int64) string {
	s := fmt.Sprint(n)
	var out []byte
	for i := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, s[i])
	}
	return string(out)
}

func ifs(c bool, s string) string {
	if c {
		return s
	}
	return ""
}

// ---------- Charts ----------

func (m Model) viewCharts() string {
	if !m.stacked && len(m.chartOrder()) > 0 {
		return m.viewChartsSplit()
	}
	return m.viewChartsStacked()
}

// chartDays is how many daily bars fit in avail columns for the current range.
func (m Model) chartDays(avail int) (days, colW int) {
	days = ranges[m.rangeIdx].days
	if days == 0 {
		days = 90
	}
	days = max(7, min(days, avail/2))
	colW = 1
	if days*3 <= avail {
		colW = 2
	}
	return days, colW
}

// barPanel renders one provider's series with its own y scale: height bar
// rows plus an x-label row, every line padded to the same width.
func barPanel(vals []float64, labels []string, p string, height, colW int, yfmt func(float64) string) []string {
	const axisW = 8
	cols := make([]map[string]float64, len(vals))
	maxV := 0.0
	for i, v := range vals {
		cols[i] = map[string]float64{p: v}
		maxV = max(maxV, v)
	}
	bars := stackedBars(cols, []string{p}, height, colW, 1)
	width := axisW + len(vals)*(colW+1) - 1
	out := make([]string, 0, height+1)
	for i, l := range bars {
		lab := ""
		switch {
		case i == 0:
			lab = yfmt(maxV)
		case i == height/2 && height >= 5:
			lab = yfmt(maxV / 2)
		}
		out = append(out, padRight(dim.Render(padLeft(lab, axisW-1))+" "+l, width))
	}
	out = append(out, padRight(strings.Repeat(" ", axisW)+xLabels(labels, colW, 1, len(vals)*(colW+1)-1), width))
	return out
}

func (m Model) viewChartsSplit() string {
	now := time.Now()
	half := max(30, (m.w-4)/2)
	plot := half - 8 // minus y-axis
	hourColW := max(1, min(3, (plot+1)/24-1))
	days := ranges[m.rangeIdx].days
	if days == 0 {
		days = 90
	}
	days = max(7, min(days, (plot+1)/2))
	dayColW := max(1, min(4, (plot+1)/days-1))

	// Providers with no usage in the window collapse to one line so the
	// active ones get the height.
	since := agg.DayStart(now).AddDate(0, 0, -(days - 1))
	var active, idle []string
	for _, p := range m.chartOrder() {
		if len(agg.Filter(m.evs, since, p)) > 0 {
			active = append(active, p)
		} else {
			idle = append(idle, p)
		}
	}

	var out strings.Builder
	out.WriteString(section.Render(" Per provider") + dim.Render(fmt.Sprintf("  left: tokens per hour (24h) · right: cost per day (%d days) · each panel has its own scale", days)) + "\n")
	bodyH := m.h - 5 - len(idle)
	per := 5
	if len(active) > 0 {
		per = max(5, bodyH/len(active))
	}
	chartH := max(2, per-3) // header + x labels + spacer
	for _, p := range active {
		evs := agg.Filter(m.evs, time.Time{}, p)
		hb := agg.Series(evs, now, time.Hour, 24)
		db := agg.Series(evs, now, 24*time.Hour, days)

		tv := make([]float64, len(hb))
		tl := make([]string, len(hb))
		var tok24 int64
		hStep := max(1, (4+hourColW)/(hourColW+1)) // keep "15h" labels apart
		for i, b := range hb {
			tv[i] = float64(b.TotalToken)
			tok24 += b.TotalToken
			if (len(hb)-1-i)%max(hStep, 6) == 0 {
				tl[i] = b.Start.Local().Format("15h")
			}
		}
		cv := make([]float64, len(db))
		cl := make([]string, len(db))
		costN := 0.0
		dStep := max(1, (6+dayColW)/(dayColW+1))
		for i, b := range db {
			cv[i] = b.TotalCost
			costN += b.TotalCost
			if (len(db)-1-i)%dStep == 0 {
				cl[i] = b.Start.Format("02/01")
			}
		}
		today := db[len(db)-1].TotalCost
		calls := agg.Sum(agg.Filter(evs, agg.DayStart(now), "")).Calls
		out.WriteString(providerStyle(p).Bold(true).Render(" ■ "+p) +
			dim.Render("   24h ") + bold.Render(format.Tokens(tok24)+" tok") +
			dim.Render(" · today ") + bold.Render(format.USD(today)) + dim.Render(fmt.Sprintf(" (%d calls)", calls)) +
			dim.Render(fmt.Sprintf(" · %d days ", days)) + bold.Render(format.USD(costN)) + "\n")

		left := barPanel(tv, tl, p, chartH, hourColW, func(v float64) string { return format.Tokens(int64(v)) })
		right := barPanel(cv, cl, p, chartH, dayColW, format.USD)
		out.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, padRight(strings.Join(left, "\n"), half), "  ", strings.Join(right, "\n")) + "\n\n")
	}
	for _, p := range idle {
		last := ""
		if evs := agg.Filter(m.evs, time.Time{}, p); len(evs) > 0 {
			last = " · last call " + evs[len(evs)-1].Time.Local().Format("2006-01-02 15:04")
		}
		out.WriteString(providerStyle(p).Bold(true).Render(" ■ "+p) + dim.Render(fmt.Sprintf("   no usage in the last %d days%s", days, last)) + "\n")
	}
	return out.String()
}

func (m Model) viewChartsStacked() string {
	now := time.Now()
	prov := m.provider()
	evs := agg.Filter(m.evs, time.Time{}, prov)
	order := m.chartOrder()
	half := max(5, (m.h-12)/2)

	var out strings.Builder
	// Tokens per hour, last 24h.
	hours := 24
	colW := max(1, min(3, (m.w-12)/hours-1))
	hb := agg.Series(evs, now, time.Hour, hours)
	tcols := make([]map[string]float64, len(hb))
	labels := make([]string, len(hb))
	var maxT int64
	var sumT int64
	for i, b := range hb {
		tcols[i] = map[string]float64{}
		for p, v := range b.Tokens {
			tcols[i][p] = float64(v)
		}
		maxT = max(maxT, b.TotalToken)
		sumT += b.TotalToken
		if i%3 == 0 {
			labels[i] = b.Start.Local().Format("15h")
		}
	}
	out.WriteString(section.Render(" Tokens per hour — last 24h") + "  " + legend(order) + dim.Render(fmt.Sprintf("   total %s", format.Tokens(sumT))) + "\n")
	lines := stackedBars(tcols, order, half, colW, 1)
	for i, l := range lines {
		lab := ""
		if i == 0 {
			lab = format.Tokens(maxT)
		}
		out.WriteString(dim.Render(padLeft(lab, 7)) + " " + l + "\n")
	}
	out.WriteString(strings.Repeat(" ", 8) + xLabels(labels, colW, 1, hours*(colW+1)-1) + "\n\n")

	// Cost per day for the selected range (min 7, max what fits).
	days, cw := m.chartDays(m.w - 12)
	db := agg.Series(evs, now, 24*time.Hour, days)
	out.WriteString(section.Render(fmt.Sprintf(" Cost per day — last %d days", days)) + "\n")
	out.WriteString(m.renderCostChart(db, half, cw, 1))
	return out.String()
}

// ---------- Breakdown ----------

func (m Model) viewBreakdown() string {
	now := time.Now()
	sel := agg.Filter(m.evs, m.since(now), m.provider())
	tot := agg.Sum(sel)
	var out strings.Builder
	rowsAvail := max(3, (m.h-12)/2)
	out.WriteString(m.groupTable(" By model", agg.By(sel, func(e model.UsageEvent) string { return e.Provider + "\x00" + e.Model }), tot, rowsAvail))
	out.WriteString("\n")
	out.WriteString(m.groupTable(" By project", agg.By(sel, func(e model.UsageEvent) string { return e.Provider + "\x00" + format.Project(e.Project) }), tot, rowsAvail))
	return out.String()
}

func (m Model) groupTable(name string, gs []agg.Group, tot agg.Totals, limit int) string {
	var b strings.Builder
	b.WriteString(section.Render(name) + dim.Render(fmt.Sprintf("  (%d)", len(gs))) + "\n")
	keyW := max(20, m.w-78)
	b.WriteString(dim.Render(fmt.Sprintf("  %-*s %7s %9s %9s %6s %10s  %s", keyW, "name", "calls", "tokens", "output", "cache", "cost", "share")) + "\n")
	for i, g := range gs {
		if i >= limit {
			b.WriteString(dim.Render(fmt.Sprintf("  … %d more", len(gs)-limit)) + "\n")
			break
		}
		p, key, _ := strings.Cut(g.Key, "\x00")
		share := 0.0
		if tot.Cost > 0 {
			share = g.Cost / tot.Cost
		} else if tot.Tokens() > 0 {
			share = float64(g.Tokens()) / float64(tot.Tokens())
		}
		cost := format.USD(g.Cost)
		if g.UnpricedCall == g.Calls {
			cost = "?"
		} else if g.UnpricedCall > 0 {
			cost += "+?"
		}
		label := providerStyle(p).Render("■") + " " + format.TruncLeft(key, keyW-2)
		fmt.Fprintf(&b, "  %s %7d %9s %9s %5.0f%% %10s  %s %s\n",
			padRight(label, keyW), g.Calls, format.Tokens(g.Tokens()), format.Tokens(g.Out),
			100*g.CacheHit(), cost, shareBar(share, 16, p), dim.Render(fmt.Sprintf("%.0f%%", 100*share)))
	}
	return b.String()
}
