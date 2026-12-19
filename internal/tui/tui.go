// Package tui is the interactive dashboard.
package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/table"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/jauharibill/tokmon/internal/agg"
	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/format"
	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/update"
	"github.com/jauharibill/tokmon/internal/watch"
)

// refreshEvery is the fallback poll; the log watcher drives sub-second
// refreshes while tools are writing, this catches everything else (a source
// installed while tokmon runs, missed events).
const refreshEvery = 5 * time.Second

// pulseEvery drives the chart's live pulse; pulseFrames is the number of
// frames in one breath.
const pulseEvery = 140 * time.Millisecond
const pulseFrames = 10

// activityQuiet is how long a burst of log writes must go silent before the
// watcher reports it, so streaming sessions refresh about twice a second
// instead of once per line.
const activityQuiet = 400 * time.Millisecond

type tab int

const (
	tabOverview tab = iota
	tabCalls
	tabCharts
	tabBreakdown
)

var tabNames = []string{"Overview", "Calls", "Charts", "Breakdown"}

var ranges = []struct {
	name   string
	window time.Duration // rolling window for sub-day/24h ranges
	days   int           // calendar days for daily ranges; 0 = all
}{
	{"1h", time.Hour, 0},
	{"6h", 6 * time.Hour, 0},
	{"24h", 24 * time.Hour, 0},
	{"7d", 0, 7},
	{"30d", 0, 30},
	{"90d", 0, 90},
	{"all", 0, 0},
}

// defaultRangeIdx is the index of agg.DefaultRange in ranges.
func defaultRangeIdx() int {
	for i, r := range ranges {
		if r.name == agg.DefaultRange {
			return i
		}
	}
	return 1
}

var sortNames = []string{"time", "cost", "tokens"}

type refreshedMsg struct {
	limits   []model.LimitStatus
	oauthErr error
}
type tickMsg time.Time

// pulseTickMsg advances the chart's live pulse; gen invalidates ticks left
// over from a tab that no longer shows a graph.
type pulseTickMsg struct{ gen int }

// activityMsg reports a burst of log writes seen by the file watcher.
type activityMsg struct{}

func pulseTick(gen int) tea.Cmd {
	return tea.Tick(pulseEvery, func(time.Time) tea.Msg { return pulseTickMsg{gen: gen} })
}

// activityCmd waits for the next signal from the watcher.
func activityCmd(ch <-chan struct{}) tea.Cmd {
	return func() tea.Msg {
		if _, ok := <-ch; !ok {
			return nil
		}
		return activityMsg{}
	}
}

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
	metric    int  // graph metric: 0 = cost (USD), 1 = total tokens
	dayCur    int  // Charts tab: selected day, counted back from today
	hourCur   int  // Charts tab: selected hour, counted back from now

	overlay  overlayKind
	menuIdx  int
	editing  bool
	numInput textinput.Model
	diag     []app.Check
	diagBusy bool
	toast    string
	toastBad bool
	toastAt  time.Time
	oauthErr error
	upd      updates

	spin     spinner.Model // animated while busy() (log scan, refresh, OAuth fetch, diagnostics)
	spinning bool          // a spinner tick is in flight

	pulse        int  // chart live-pulse frame
	pulseGen     int  // generation of the pulse ticker
	pulseRunning bool // a pulse tick is in flight

	watcher  *watch.Watcher // reports log writes as they happen (nil without watchable dirs)
	activity chan struct{}  // coalesced watcher signals, size 1
	pending  bool           // activity arrived while a refresh was running
}

// Run starts the dashboard.
func Run(a *app.App) error {
	m := newModel(a)
	if m.watcher != nil {
		defer m.watcher.Stop()
	}
	fm, err := tea.NewProgram(m, tea.WithAltScreen()).Run()
	if err != nil {
		return err
	}
	if m, ok := fm.(Model); ok && m.upd.restart && m.upd.restartExe != "" {
		return restart(m.upd.restartExe)
	}
	return nil
}

func newModel(a *app.App) Model {
	ti := textinput.New()
	ti.Placeholder = "model, project or provider"
	ti.Prompt = "/ "
	t := table.New(table.WithFocused(true))
	st := table.DefaultStyles()
	st.Header = st.Header.Bold(true).Foreground(lipgloss.Color("252")).BorderBottom(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(lipgloss.Color("240"))
	st.Selected = st.Selected.Foreground(lipgloss.Color("#1A1A1A")).Background(accent).Bold(false)
	t.SetStyles(st)
	ni := textinput.New()
	ni.Prompt = ""
	ni.CharLimit = 10
	ni.Width = 10
	m := Model{
		a: a, filter: ti, table: t, rangeIdx: defaultRangeIdx(), loading: true, firstLoad: true,
		evs: a.Store.Events(), providers: []string{""}, numInput: ni,
		spin: spinner.New(spinner.WithSpinner(spinner.MiniDot), spinner.WithStyle(warnStyle)), spinning: true,
		pulseGen: 1, pulseRunning: true,
		activity: make(chan struct{}, 1),
	}
	m.upd.plan = update.Detect()
	m.upd.st = update.Load()
	m.syncProviders()
	// Watch the log directories so charts move while agents are writing,
	// not only on the fallback tick.
	if dirs := a.WatchDirs(); len(dirs) > 0 {
		if w, err := watch.StartTargets(dirs, activityQuiet, func() {
			select {
			case m.activity <- struct{}{}:
			default:
			}
		}); err == nil {
			m.watcher = w
		}
	}
	return m
}

// startRefresh starts a refresh unless one is running; a setting changed
// during a refresh is picked up by the next tick.
func (m *Model) startRefresh() tea.Cmd {
	if m.loading {
		return nil
	}
	m.loading = true
	return refreshCmd(m.a)
}

func refreshCmd(a *app.App) tea.Cmd {
	return func() tea.Msg {
		a.Refresh()
		lims, err := a.Limits(context.Background(), time.Now())
		return refreshedMsg{limits: lims, oauthErr: err}
	}
}

func tick() tea.Cmd {
	return tea.Tick(refreshEvery, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{refreshCmd(m.a), tick(), updateTick(), m.spin.Tick, pulseTick(m.pulseGen)}
	if m.watcher != nil {
		cmds = append(cmds, activityCmd(m.activity))
	}
	if m.a.UpdateCheckEnabled() {
		cmds = append(cmds, checkUpdateCmd(false, false))
	}
	return tea.Batch(cmds...)
}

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
	if r.window > 0 {
		return now.Add(-r.window) // rolling window ("1h", "6h", "24h")
	}
	if r.days == 0 {
		return time.Time{}
	}
	return agg.DayStart(now).AddDate(0, 0, -(r.days - 1))
}

func (m Model) graphTab() bool { return m.tab == tabOverview || m.tab == tabCharts }

// liveBadge is the pulsing "live" marker shown beside chart titles.
func (m Model) liveBadge() string {
	frames := []string{"·", "•", "●", "•"}
	f := frames[(m.pulse/2)%len(frames)]
	amount := pulseAmount(m.pulse)
	dot := lipgloss.NewStyle().Foreground(accent)
	label := dim.Render(" live")
	if amount > 0.5 {
		dot = dot.Bold(true)
		label = lipgloss.NewStyle().Foreground(accent).Render(" live")
	}
	return dot.Render(f) + label
}

// ensurePulse starts or stops the live-pulse ticker for the current tab.
func (m *Model) ensurePulse() tea.Cmd {
	if !m.graphTab() {
		if m.pulseRunning {
			m.pulseRunning = false
			m.pulseGen++
		}
		return nil
	}
	if m.pulseRunning {
		return nil
	}
	m.pulseGen++
	m.pulseRunning = true
	return pulseTick(m.pulseGen)
}

// busy reports work the user is waiting on; the spinner runs only then.
func (m Model) busy() bool {
	return m.loading || m.diagBusy || (m.a != nil && m.a.OAuthFetching())
}

// spinView is the current spinner frame followed by a space, or "" when the
// model was built without a spinner (tests).
func (m Model) spinView() string {
	if len(m.spin.Spinner.Frames) == 0 {
		return ""
	}
	return m.spin.View() + " "
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if t, ok := msg.(spinner.TickMsg); ok {
		if !m.busy() { // idle: drop the tick so the animation stops
			m.spinning = false
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(t)
		return m, cmd
	}
	tm, cmd := m.update(msg)
	nm, ok := tm.(Model)
	if !ok || nm.spinning || !nm.busy() || len(nm.spin.Spinner.Frames) == 0 {
		return tm, cmd
	}
	nm.spinning = true
	return nm, tea.Batch(cmd, nm.spin.Tick)
}

func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		if m.w <= 0 || m.h <= 0 { // some PTYs report 0x0
			m.w, m.h = 120, 40
		}
		m.layoutTable()
		return m, nil
	case pulseTickMsg:
		if msg.gen != m.pulseGen {
			return m, nil // stale tick from a tab we already left
		}
		if !m.graphTab() {
			m.pulseRunning = false
			return m, nil
		}
		m.pulseRunning = true
		m.pulse = (m.pulse + 1) % pulseFrames
		return m, pulseTick(msg.gen)
	case tickMsg:
		if m.watcher != nil {
			// Roots created since startup (a tool installed mid-session) join
			// the watch here; it does nothing for known ones.
			m.watcher.WatchTargets(m.a.WatchDirs())
		}
		if m.loading {
			return m, tick()
		}
		m.loading = true
		return m, tea.Batch(refreshCmd(m.a), tick())
	case activityMsg:
		// The watcher coalesced a burst of log writes: refresh now instead of
		// waiting for the fallback tick. One refresh runs at a time; anything
		// that arrives during one queues a follow-up.
		if m.loading {
			m.pending = true
			return m, nil
		}
		m.loading = true
		return m, tea.Batch(refreshCmd(m.a), activityCmd(m.activity))
	case pricesUpdatedMsg:
		if msg.err != nil {
			m.setToast("price update failed: "+msg.err.Error(), true)
			return m, nil
		}
		m.a.ReloadPrices()
		m.evs = m.a.Store.Events()
		m.rebuildCalls()
		m.setToast(fmt.Sprintf("prices updated: %d models, all calls re-priced", msg.n), false)
		return m, nil
	case updateTickMsg, updateCheckedMsg, updateInstalledMsg:
		return m, m.handleUpdate(msg)
	case diagMsg:
		m.diag, m.diagBusy = msg.checks, false
		return m, nil
	case refreshedMsg:
		m.loading, m.firstLoad = false, false
		m.evs = m.a.Store.Events()
		m.limits = msg.limits
		if msg.oauthErr != nil && (m.oauthErr == nil || m.oauthErr.Error() != msg.oauthErr.Error()) {
			m.setToast("Claude OAuth failed: "+msg.oauthErr.Error(), true)
		}
		m.oauthErr = msg.oauthErr
		m.updated = time.Now()
		m.syncProviders()
		m.rebuildCalls()
		if m.pending && m.watcher != nil {
			m.pending = false
			m.loading = true
			return m, tea.Batch(refreshCmd(m.a), activityCmd(m.activity))
		}
		return m, nil
	case tea.KeyMsg:
		if m.overlay != overlayNone {
			return m.updateOverlay(msg)
		}
		if !m.filtering {
			switch msg.String() {
			case "m":
				m.overlay = overlayMenu
				return m, nil
			case "?":
				m.overlay = overlayHelp
				return m, nil
			case "S":
				m.overlay, m.menuIdx = overlayMenu, firstSourceItem()
				return m, nil
			case "U":
				m.overlay, m.menuIdx = overlayMenu, updatesItemIndex()
				return m, nil
			}
		}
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
			return m, m.ensurePulse()
		case "tab", "right", "l":
			if (m.tab != tabCalls && m.tab != tabCharts) || msg.String() == "tab" {
				m.tab = (m.tab + 1) % 4
				m.layoutTable()
				return m, m.ensurePulse()
			}
		case "shift+tab", "left", "h":
			if (m.tab != tabCalls && m.tab != tabCharts) || msg.String() == "shift+tab" {
				m.tab = (m.tab + 3) % 4
				m.layoutTable()
				return m, m.ensurePulse()
			}
		case "r":
			m.rangeIdx = (m.rangeIdx + 1) % len(ranges)
			m.dayCur = 0
			m.rebuildCalls()
			return m, nil
		case "p":
			m.provIdx = (m.provIdx + 1) % len(m.providers)
			m.rebuildCalls()
			return m, nil
		case "T":
			m.metric = (m.metric + 1) % 2
			m.toast, m.toastAt = "chart metric: "+metricName(m.metric), time.Now()
			return m, nil
		case "u":
			if !m.loading {
				m.loading = true
				return m, refreshCmd(m.a)
			}
			return m, nil
		}
		if m.tab == tabCharts {
			switch msg.String() {
			case "v":
				m.stacked = !m.stacked
			case "left", "h":
				m.dayCur = min(m.dayCur+1, m.visibleBars()-1)
			case "right", "l":
				m.dayCur = max(m.dayCur-1, 0)
			case "[":
				m.hourCur = min(m.hourCur+1, 23)
			case "]":
				m.hourCur = max(m.hourCur-1, 0)
			case "t":
				m.dayCur, m.hourCur = 0, 0
			}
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
	if m.overlay != overlayNone {
		body = m.viewOverlay(bodyH)
	}
	body = lipgloss.NewStyle().Height(bodyH).MaxHeight(bodyH).MaxWidth(m.w).Render(body)
	return lipgloss.JoinVertical(lipgloss.Left, header, body, footer)
}

func (m Model) enabledSources() int {
	n := 0
	for _, s := range app.SourceNames {
		if m.a.SourceEnabled(s) {
			n++
		}
	}
	return n
}

// applyEvents reloads events after the store changed outside a refresh.
func (m *Model) applyEvents() {
	m.evs = m.a.Store.Events()
	m.syncProviders()
	m.dayCur = 0
	m.rebuildCalls()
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
		status = m.spinView() + warnStyle.Render("scanning logs…")
	case m.loading:
		status = m.spinView() + dim.Render("refreshing…")
	}
	left := title.Render("◆ tokmon ") + strings.Join(tabs, "")
	srcs := ""
	if on := m.enabledSources(); on < len(app.SourceNames) {
		srcs = dim.Render("sources ") + warnStyle.Render(fmt.Sprintf("%d/%d", on, len(app.SourceNames))) + "  "
	}
	right := m.updateBadge() + srcs + dim.Render("range ") + bold.Render(ranges[m.rangeIdx].name) +
		dim.Render("  provider ") + providerStyle(prov).Bold(true).Render(prov) + "  " + status
	gap := m.w - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return left + "\n" + right + "\n"
	}
	return left + strings.Repeat(" ", gap) + right + "\n"
}

func (m Model) viewFooter() string {
	keys := "m menu · ? help · 1-4/tab switch · r range · p provider · S sources · u refresh · q quit"
	if b := m.updateKey(); b != "" {
		keys = b + " · " + keys
	}
	if m.tab == tabCharts {
		mode := "split"
		if m.stacked {
			mode = "stacked"
		}
		keys = "←→ bar · [ ] hour · t now · T metric:" + metricName(m.metric) + " · v view:" + mode + " · " + keys
	}
	if m.tab == tabCalls {
		keys = "↑↓ move · / filter · s sort:" + sortNames[m.sortBy] + " · enter detail · esc clear · " + keys
	}
	if m.toast != "" && time.Since(m.toastAt) < 8*time.Second {
		st := okStyle
		if m.toastBad {
			st = badStyle
		}
		return "\n" + st.Render(format.Trunc("● "+m.toast, max(10, m.w)))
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

	// Cost chart for the selected range (same range as the header).
	per := m.costPeriod(agg.Filter(m.evs, time.Time{}, prov), now, m.w-axisW-2)
	out += section.Render(" "+per.title()) + dim.Render("  "+per.caption()) + "   " + m.liveBadge() + " " + legend(m.chartOrder()) + "\n"
	chartH := max(3, m.h-lipgloss.Height(out)-9)
	out += strings.Join(per.chart(m.chartOrder(), chartH, -1).render(), "\n") + "\n"
	out += strings.Repeat(" ", axisW) + per.summary() + "\n"
	return out
}

func (m Model) viewLimits(now time.Time) string {
	if len(m.limits) == 0 {
		if m.firstLoad {
			return "  " + m.spinView() + warnStyle.Render("fetching usage limits…") + dim.Render(" (scanning logs on first run can take a while)")
		}
		return dim.Render("  no limit data")
	}
	gw := max(10, min(40, m.w-70))
	nameW := 22
	for _, l := range m.limits {
		nameW = max(nameW, lipgloss.Width(l.Who()+" "+l.Window)+1)
	}
	var b strings.Builder
	for _, l := range m.limits {
		l = l.AsOf(now)
		who := providerStyle(l.Provider).Render(l.Provider)
		if l.Account != "" {
			who += " " + accountStyle.Render("("+l.Account+")")
		}
		name := padRight(who+" "+l.Window, nameW)
		src := dim.Render("[" + l.Source + "]")
		if l.Source == "exact" {
			src = okStyle.Render("[exact]")
		}
		reset := "resets in " + format.Until(l.ResetsAt, now)
		if l.ResetsAt.IsZero() {
			reset = ""
		}
		extra := ""
		if l.ShowAge(now) {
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
			if l.Source == "estimate" && l.Provider == "claude-code" && m.w >= 120 && !m.a.OAuthEnabled() {
				hint = dim.Render("  (for a %: m → Claude limits or Claude 5h budget)")
			}
			if reset != "" {
				reset += "  "
			}
			fmt.Fprintf(&b, "  %s %s  %s%s%s%s", name, l.Note, reset, src, extra, hint)
		}
		b.WriteString("\n")
	}
	if m.a.CodexAPIEnabled() && m.a.SourceEnabled("codex") {
		fetched, next, n := m.a.UsageState("codex")
		switch {
		case m.a.Fetching("codex"):
			b.WriteString("  " + m.spinView() + warnStyle.Render("Codex: fetching exact limits…") + "\n")
		case m.oauthErr != nil && strings.Contains(m.oauthErr.Error(), "Codex "):
			b.WriteString("  " + badStyle.Render(format.Trunc("✗ "+errPart(m.oauthErr, "Codex "), max(20, m.w-40))) +
				dim.Render("  → m → Diagnostics") + "\n")
		case !fetched.IsZero():
			b.WriteString("  " + okStyle.Render("✓ Codex usage API") + dim.Render(fmt.Sprintf(" exact limits · %d account(s) · fetched %s · next %s",
				n, fetched.Local().Format("15:04:05"), next.Local().Format("15:04"))) + "\n")
		}
	}
	if m.a.OAuthEnabled() && m.a.SourceEnabled("claude-code") {
		fetched, next, n := m.a.UsageState("claude-code")
		accts := ""
		if n > 1 {
			accts = fmt.Sprintf(" · %d accounts", n)
		}
		claudeErr := errPart(m.oauthErr, "Claude ")
		switch {
		case m.a.Fetching("claude-code"):
			b.WriteString("  " + m.spinView() + warnStyle.Render("Claude OAuth: fetching exact limits…") + dim.Render(" (macOS may ask to allow keychain access)") + "\n")
		case claudeErr != "":
			fallback := "showing estimate"
			if !fetched.IsZero() {
				fallback = "showing last exact values"
			}
			b.WriteString("  " + badStyle.Render(format.Trunc("✗ Claude OAuth: "+strings.TrimPrefix(claudeErr, "Claude "), max(20, m.w-40))) +
				dim.Render("  → "+fallback+" · m → Diagnostics") + "\n")
		case fetched.IsZero():
			b.WriteString("  " + m.spinView() + warnStyle.Render("Claude OAuth: checking… (macOS may ask to allow keychain access)") + "\n")
		default:
			b.WriteString("  " + okStyle.Render("✓ Claude OAuth") + dim.Render(" exact limits"+accts+" · fetched "+fetched.Local().Format("15:04:05")+
				" · next "+next.Local().Format("15:04")+" (one call per "+m.a.OAuthInterval().String()+" per account, shared by all tokmon processes)") + "\n")
		}
	}
	return b.String()
}

// errPart picks the parts of a Limits error about one provider ("Claude ",
// "Codex "), or "".
func errPart(err error, prefix string) string {
	if err == nil {
		return ""
	}
	var keep []string
	in := false
	for _, p := range strings.Split(err.Error(), " · ") {
		switch {
		case strings.HasPrefix(p, "Claude ") || strings.HasPrefix(p, "Codex "):
			in = strings.HasPrefix(p, prefix)
			if in {
				keep = append(keep, p)
			}
		case in: // "next try …" belongs to the part before
			keep[len(keep)-1] += " · " + p
		}
	}
	return strings.Join(keep, " · ")
}

// metricName is the graph metric: 0 = cost (USD), 1 = total tokens.
func metricName(i int) string {
	if i == 0 {
		return "cost"
	}
	return "tokens"
}

func (m Model) chartOrder() []string {
	if p := m.provider(); p != "" {
		return []string{p}
	}
	return agg.Providers(m.evs)
}

// ---------- chart helpers ----------

func hourChart(bs []agg.Bucket, order []string, height, colW, gap, selected, pulse int) chartSpec {
	cols := make([]map[string]float64, len(bs))
	for i, b := range bs {
		cols[i] = map[string]float64{}
		for p, v := range b.Tokens {
			cols[i][p] = float64(v)
		}
	}
	return chartSpec{
		cols: cols, order: order, height: height, colW: colW, gap: gap,
		yfmt: format.Compact, vfmt: format.Compact, selected: selected, pulse: pulse,
		xlabels: labelEvery(len(bs), colW, gap, 5, func(i int) string { return bs[i].Start.Local().Format("15:04") }),
	}
}

func breakdown(costs map[string]float64, order []string) string {
	var parts []string
	for _, p := range order {
		if v := costs[p]; v > 0 {
			parts = append(parts, providerStyle(p).Render(p)+" "+format.USD(v))
		}
	}
	if len(parts) < 2 {
		return ""
	}
	return dim.Render(" (") + strings.Join(parts, dim.Render(", ")) + dim.Render(")")
}

// period is the cost series for the selected range: minutes, hours, one
// bar per day, or one bar per k days when the range is wider than the plot.
type period struct {
	bs       []agg.Bucket
	interval time.Duration
	unitName string
	k        int // days per bar (daily only)
	colW     int
	gap      int
	span     string // "last hour", "last 24 hours", "last 7 days", "all time, since 01 Oct 2026"
	now      time.Time
	pulse    int
	metric   int // 0 = cost (USD), 1 = total tokens
}

// firstEvent is the time of the earliest loaded event (zero when none).
func (m Model) firstEvent() time.Time {
	if len(m.evs) == 0 {
		return time.Time{}
	}
	return m.evs[0].Time
}

// costPeriod buckets evs for the selected range so it fits in plot columns.
func (m Model) costPeriod(evs []model.UsageEvent, now time.Time, plot int) period {
	ap := agg.NewPeriod(ranges[m.rangeIdx].name, evs, m.firstEvent(), now, plot)
	p := period{bs: ap.Buckets, interval: ap.Interval, unitName: ap.Unit(), k: ap.K, span: ap.Span, now: now, pulse: m.pulse, metric: m.metric}
	c := len(p.bs)
	if c*2-1 <= plot {
		p.gap = 1
		p.colW = max(1, min(10, (plot+1)/c-1))
	} else {
		p.gap, p.colW = 0, 1
	}
	return p
}

func (p period) subDay() bool { return p.interval > 0 && p.interval < 24*time.Hour }

func (p period) unit() string {
	if p.unitName != "" {
		return p.unitName
	}
	switch {
	case p.subDay():
		return "hour"
	case p.k == 1:
		return "day"
	}
	return fmt.Sprintf("%d days", p.k)
}

func (p period) title() string {
	if p.metric == 1 {
		return "Tokens per " + p.unit()
	}
	return "Cost per " + p.unit()
}

func (p period) caption() string {
	y := "USD"
	if p.metric == 1 {
		y = "tokens"
	}
	if p.subDay() {
		return "Y: " + y + " · X: " + p.unit() + ", " + p.span
	}
	if p.k > 1 {
		return fmt.Sprintf("Y: %s · X: date (each bar = %d days), %s", y, p.k, p.span)
	}
	return "Y: " + y + " · X: date, " + p.span
}

func (p period) chart(order []string, height, selected int) chartSpec {
	cols := make([]map[string]float64, len(p.bs))
	for i, b := range p.bs {
		if p.metric != 1 {
			cols[i] = b.Cost
			continue
		}
		c := make(map[string]float64, len(b.Tokens))
		for pr, v := range b.Tokens {
			c[pr] = float64(v)
		}
		cols[i] = c
	}
	yfmt := format.USDCompact
	if p.metric == 1 {
		yfmt = format.Compact
	}
	lab := func(i int) string { return p.bs[i].Start.Format("02 Jan") }
	ln := 6
	if p.subDay() {
		lab, ln = func(i int) string { return p.bs[i].Start.Local().Format("15:04") }, 5
	}
	return chartSpec{
		cols: cols, order: order, height: height, colW: p.colW, gap: p.gap,
		yfmt: yfmt, vfmt: yfmt, selected: selected,
		xlabels: labelEvery(len(p.bs), p.colW, p.gap, ln, lab), pulse: p.pulse,
	}
}

// barTotal is one bucket's value in the chart's metric.
func (p period) barTotal(b agg.Bucket) float64 {
	if p.metric == 1 {
		return float64(b.TotalToken)
	}
	return b.TotalCost
}

// fmtTotal renders a total in the chart's metric.
func (p period) fmtTotal(v float64) string {
	if p.metric == 1 {
		return format.Tokens(int64(v))
	}
	return format.USD(v)
}

func (p period) total() float64 {
	t := 0.0
	for _, b := range p.bs {
		t += p.barTotal(b)
	}
	return t
}

// summary is the one-line digest under a cost chart.
func (p period) summary() string {
	if len(p.bs) == 0 {
		return ""
	}
	peak := 0
	for i, b := range p.bs {
		if p.barTotal(b) > p.barTotal(p.bs[peak]) {
			peak = i
		}
	}
	s := dim.Render("total "+p.span+" ") + bold.Render(p.fmtTotal(p.total())) +
		dim.Render(" · avg per "+p.unit()+" ") + bold.Render(p.fmtTotal(p.total()/float64(len(p.bs))))
	if p.barTotal(p.bs[peak]) > 0 {
		s += dim.Render(" · peak ") + bold.Render(p.label(peak)+" "+p.fmtTotal(p.barTotal(p.bs[peak])))
	}
	return s
}

func (p period) label(i int) string {
	b := p.bs[i]
	switch {
	case p.subDay():
		return b.Start.Local().Format("15:04")
	case p.k > 1:
		return b.Start.Format("02 Jan") + "–" + b.End.AddDate(0, 0, -1).Format("02 Jan")
	}
	return b.Start.Format("02 Jan")
}

// readout explains the selected bar in words.
func (p period) readout(i int, order []string) string {
	b := p.bs[i]
	if p.subDay() {
		return bucketReadout(b, p.interval, order)
	}
	var d string
	if p.k > 1 {
		d = b.Start.Format("02 Jan") + " – " + b.End.AddDate(0, 0, -1).Format("02 Jan 2006")
	} else {
		d = b.Start.Format("Mon 02 Jan 2006")
		if agg.DayStart(p.now).Equal(b.Start) {
			d += " (today)"
		}
	}
	lead := p.fmtTotal(p.barTotal(b))
	extra := dim.Render(fmt.Sprintf(" · %s tokens · %d calls", format.Tokens(b.TotalToken), b.TotalCalls))
	if p.metric == 1 {
		extra = dim.Render(fmt.Sprintf(" · %s · %d calls", format.USD(b.TotalCost), b.TotalCalls))
	}
	return markerStyle.Render("▶ ") + bold.Render(d) + "  " + bold.Render(lead) + breakdown(b.Cost, order) + extra
}

// bucketReadout explains the selected sub-day bucket in words.
func bucketReadout(b agg.Bucket, interval time.Duration, order []string) string {
	st := b.Start.Local()
	return markerStyle.Render("▶ ") + bold.Render(st.Format("15:04")+"–"+st.Add(interval).Format("15:04")+" "+st.Format("Mon 02 Jan")) +
		"  " + bold.Render(format.Tokens(b.TotalToken)+" tokens") + dim.Render(" · ") + format.USD(b.TotalCost) + breakdown(b.Cost, order) +
		dim.Render(fmt.Sprintf(" · %d calls", b.TotalCalls))
}

func pick(n, cursor int) int {
	if n == 0 {
		return -1
	}
	return n - 1 - min(max(cursor, 0), n-1)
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
		{Title: "Cache W", Width: 8}, {Title: "Output", Width: 7}, {Title: "Speed", Width: 8},
		{Title: "Cost", Width: 9},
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
			padLeft(format.Speed(e.Speed()), 8),
			padLeft(format.Cost(e.CostUSD, e.Priced), 9),
		}
	}
	m.table.SetColumns(fixed) // always 10 columns, so existing rows stay valid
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
		ifs(e.Duration > 0, fmt.Sprintf("speed %s over %s", bold.Render(format.Speed(e.Speed())), e.Duration.Round(100*time.Millisecond))),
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

func hourColW(plot int) int { return max(1, min(4, (plot+1)/24-1)) }

func (m Model) splitHalf() int { return max(40, (m.w-3)/2) }

// costPlot is the plot width of the Charts tab cost chart.
func (m Model) costPlot() int {
	if m.stacked {
		return m.w - axisW - 2
	}
	return m.splitHalf() - axisW
}

// visibleBars is how many cost bars the Charts tab shows for the range.
func (m Model) visibleBars() int {
	return len(m.costPeriod(nil, time.Now(), m.costPlot()).bs)
}

func (m Model) chartsHint() string {
	return dim.Render("←→ select bar · [ ] select hour · t back to now · T metric:" + metricName(m.metric))
}

func (m Model) viewChartsSplit() string {
	now := time.Now()
	half := m.splitHalf()
	hcw := hourColW(half - axisW)
	shape := m.costPeriod(nil, now, m.costPlot())
	since := shape.bs[0].Start

	// Providers with no usage in the range collapse to one line so the
	// active ones get the height.
	var active, idle []string
	for _, p := range m.chartOrder() {
		if len(agg.Filter(m.evs, since, p)) > 0 {
			active = append(active, p)
		} else {
			idle = append(idle, p)
		}
	}

	var out strings.Builder
	out.WriteString(section.Render(" Per provider") + dim.Render("  each panel has its own Y scale · ") + m.liveBadge() + dim.Render(" · ") + m.chartsHint() + "\n\n")
	bodyH := m.h - 6 - len(idle)
	per := 10
	if len(active) > 0 {
		per = max(10, bodyH/len(active))
	}
	chartH := max(3, per-8) // header, titles, baseline, values, x labels, readout, spacer
	for _, p := range active {
		evs := agg.Filter(m.evs, time.Time{}, p)
		hb := agg.Series(evs, now, time.Hour, 24)
		cp := m.costPeriod(evs, now, m.costPlot())
		hs, cs := pick(len(hb), m.hourCur), pick(len(cp.bs), m.dayCur)
		var tok24 int64
		for _, b := range hb {
			tok24 += b.TotalToken
		}
		rangeTot := agg.Sum(agg.Filter(evs, since, ""))
		out.WriteString(providerStyle(p).Bold(true).Render(" ■ "+p) +
			dim.Render("   "+cp.span+": ") + bold.Render(cp.fmtTotal(cp.total())) +
			dim.Render(fmt.Sprintf(" · %s tokens · %d calls", format.Tokens(rangeTot.Tokens()), rangeTot.Calls)) +
			dim.Render("   last 24h: ") + bold.Render(format.Tokens(tok24)+" tokens") + "\n")

		left := hourChart(hb, []string{p}, chartH, hcw, 1, hs, m.pulse)
		right := cp.chart([]string{p}, chartH, cs)
		lt := padRight(bold.Render("Tokens per hour")+dim.Render("  Y: tokens · X: hour, last 24h (fixed)"), half)
		rt := bold.Render(cp.title()) + dim.Render("  "+cp.caption())
		out.WriteString(" " + lt + "  " + rt + "\n")
		out.WriteString(lipgloss.JoinHorizontal(lipgloss.Top,
			padRight(strings.Join(left.render(), "\n"), half), "  ", strings.Join(right.render(), "\n")) + "\n")
		out.WriteString(" " + padRight(bucketReadout(hb[hs], time.Hour, []string{p}), half) + "  " + cp.readout(cs, []string{p}) + "\n\n")
	}
	for _, p := range idle {
		last := ""
		if evs := agg.Filter(m.evs, time.Time{}, p); len(evs) > 0 {
			last = " · last call " + evs[len(evs)-1].Time.Local().Format("02 Jan 2006 15:04")
		}
		out.WriteString(providerStyle(p).Bold(true).Render(" ■ "+p) + dim.Render("   no usage "+shape.span+last) + "\n")
	}
	return out.String()
}

func (m Model) viewChartsStacked() string {
	now := time.Now()
	evs := agg.Filter(m.evs, time.Time{}, m.provider())
	order := m.chartOrder()
	chartH := max(3, (m.h-6-14)/2)

	hb := agg.Series(evs, now, time.Hour, 24)
	cp := m.costPeriod(evs, now, m.costPlot())
	hs, cs := pick(len(hb), m.hourCur), pick(len(cp.bs), m.dayCur)

	var out strings.Builder
	out.WriteString(section.Render(" All providers stacked") + "  " + legend(order) + "   " + m.liveBadge() + "   " + m.chartsHint() + "\n\n")
	out.WriteString(" " + bold.Render("Tokens per hour") + dim.Render("  Y: tokens · X: hour of day (local time), last 24h (fixed)") + "\n")
	out.WriteString(strings.Join(hourChart(hb, order, chartH, hourColW(m.w-axisW-2), 1, hs, m.pulse).render(), "\n") + "\n")
	out.WriteString(" " + bucketReadout(hb[hs], time.Hour, order) + "\n\n")
	out.WriteString(" " + bold.Render(cp.title()) + dim.Render("  "+cp.caption()) + "\n")
	out.WriteString(strings.Join(cp.chart(order, chartH, cs).render(), "\n") + "\n")
	out.WriteString(" " + cp.readout(cs, order) + "  " + dim.Render("│ ") + cp.summary() + "\n")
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
