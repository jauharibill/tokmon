package tui

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/format"
	"github.com/jauharibill/tokmon/internal/pricing"
	"github.com/jauharibill/tokmon/internal/report"
)

type overlayKind int

const (
	overlayNone overlayKind = iota
	overlayMenu
	overlayHelp
	overlayDiag
)

type pricesUpdatedMsg struct {
	n   int
	err error
}

type diagMsg struct{ checks []app.Check }

var (
	boxStyle   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Padding(1, 2)
	selRow     = lipgloss.NewStyle().Foreground(lipgloss.Color("#1A1A1A")).Background(accent).Bold(true)
	valueStyle = lipgloss.NewStyle().Foreground(accent).Bold(true)
)

// menuItem is one row of the menu. act gets dir 0 for enter, -1/+1 for ←/→.
type menuItem struct {
	label  string
	value  func(m Model) string
	hint   string
	hintFn func(m Model) string // overrides hint when set
	act    func(m *Model, dir int) tea.Cmd
}

func cycle(i, n, dir int) int {
	if dir == 0 {
		dir = 1
	}
	return ((i+dir)%n + n) % n
}

var sourceLabels = map[string]string{"claude-code": "Claude Code", "codex": "Codex", "opencode": "opencode", "pi": "pi", "omp": "omp", "copilot": "Copilot CLI", "hermes": "Hermes", "kilocode": "Kilo Code", "cline": "Cline", "qwen": "Qwen Code", "deepseek": "DeepSeek Harness"}

func sourceItem(name string) menuItem {
	return menuItem{
		label: "Source: " + sourceLabels[name],
		value: func(m Model) string {
			if m.a.SourceEnabled(name) {
				return okStyle.Render("● on")
			}
			return dim.Render("○ off")
		},
		hint: "Read and show " + sourceLabels[name] + " usage (off = not scanned, hidden everywhere; cached data is kept). Saved to config · CLI: tokmon sources on|off " + name,
		act: func(m *Model, dir int) tea.Cmd {
			on := !m.a.SourceEnabled(name)
			if err := m.a.SetSourceEnabled(name, on); err != nil {
				m.setToast("could not save config: "+err.Error(), true)
			}
			state := "off"
			if on {
				state = "on"
			}
			m.setToast(sourceLabels[name]+" "+state, false)
			m.applyEvents()
			return m.startRefresh()
		},
	}
}

// firstSourceItem is the menu index of the first source toggle.
func firstSourceItem() int {
	for i, it := range menuItems() {
		if strings.HasPrefix(it.label, "Source: ") {
			return i
		}
	}
	return 0
}

func menuItems() []menuItem {
	items := []menuItem{
		{
			label: "Range",
			value: func(m Model) string { return ranges[m.rangeIdx].name },
			hint:  "Time span for every tab: charts, calls and breakdown",
			act: func(m *Model, dir int) tea.Cmd {
				m.rangeIdx, m.dayCur = cycle(m.rangeIdx, len(ranges), dir), 0
				m.rebuildCalls()
				return nil
			},
		},
		{
			label: "Provider",
			value: func(m Model) string {
				if p := m.provider(); p != "" {
					return p
				}
				return "all"
			},
			hint: "Show one provider or all of them",
			act: func(m *Model, dir int) tea.Cmd {
				m.provIdx = cycle(m.provIdx, len(m.providers), dir)
				m.rebuildCalls()
				return nil
			},
		},
		sourceItem("claude-code"),
		sourceItem("codex"),
		sourceItem("opencode"),
		sourceItem("pi"),
		sourceItem("omp"),
		sourceItem("copilot"),
		sourceItem("hermes"),
		sourceItem("kilocode"),
		sourceItem("cline"),
		sourceItem("qwen"),
		sourceItem("deepseek"),
		{
			label: "Claude limits",
			value: func(m Model) string {
				if !m.a.OAuthEnabled() {
					return "estimate"
				}
				fetched, _ := m.a.OAuthShared()
				switch {
				case errPart(m.oauthErr, "Claude ") != "":
					return "OAuth (exact) · FAILED"
				case fetched.IsZero():
					return "OAuth (exact) · checking…"
				}
				return "OAuth (exact) · ok"
			},
			hint: "Exact 5h/weekly % per account via Claude's OAuth usage endpoint (each account's token read from the macOS Keychain), or an estimate from logs",
			act: func(m *Model, dir int) tea.Cmd {
				if dir == 0 && m.a.OAuthEnabled() && m.a.OAuthStatus().NeedsUser {
					m.a.RetryOAuth()
					m.setToast("retrying Claude OAuth (macOS may ask to allow keychain access)…", false)
					return m.startRefresh()
				}
				on := !m.a.OAuthEnabled()
				if err := m.a.SetClaudeOAuth(on); err != nil {
					m.setToast("could not save config: "+err.Error(), true)
				} else if on {
					m.setToast("Claude OAuth on — checking (macOS may ask to allow keychain access)…", false)
				} else {
					m.setToast("Claude limits: estimate from logs", false)
				}
				return m.startRefresh()
			},
		},
		{
			label: "Codex limits",
			value: func(m Model) string {
				if !m.a.CodexAPIEnabled() {
					return "from logs"
				}
				fetched, _, _ := m.a.UsageState("codex")
				switch {
				case errPart(m.oauthErr, "Codex ") != "":
					return "API (exact) · FAILED"
				case fetched.IsZero():
					return "API (exact) · checking…"
				}
				return "API (exact) · ok"
			},
			hint: "Exact 5h/weekly % per Codex account via the ChatGPT usage endpoint Codex /status uses (experimental), or the newest value in the Codex logs, which shows only the account that ran last",
			act: func(m *Model, dir int) tea.Cmd {
				if dir == 0 && m.a.CodexAPIEnabled() {
					m.a.RetryOAuth()
					m.setToast("retrying Codex limits…", false)
					return m.startRefresh()
				}
				on := !m.a.CodexAPIEnabled()
				if err := m.a.SetCodexAPI(on); err != nil {
					m.setToast("could not save config: "+err.Error(), true)
				} else if on {
					m.setToast("Codex limits: per account from the usage API — checking…", false)
				} else {
					m.setToast("Codex limits: from logs", false)
				}
				return m.startRefresh()
			},
		},
		{
			label: "Claude 5h budget",
			value: func(m Model) string {
				if m.editing {
					return m.numInput.View()
				}
				if v := m.a.Cfg.ClaudeBlockCostLimit; v > 0 {
					return format.USD(v)
				}
				return "not set"
			},
			hint: "API-equivalent $ per 5h block that counts as 100% for the estimate · ←→ ±$5 · enter to type",
			act: func(m *Model, dir int) tea.Cmd {
				if dir == 0 {
					m.editing = true
					m.numInput.SetValue(strconv.FormatFloat(m.a.Cfg.ClaudeBlockCostLimit, 'f', -1, 64))
					m.numInput.CursorEnd()
					m.numInput.Focus()
					return nil
				}
				return m.setBudget(max(0, m.a.Cfg.ClaudeBlockCostLimit+5*float64(dir)))
			},
		},
		{
			label: "Charts view",
			value: func(m Model) string {
				if m.stacked {
					return "stacked"
				}
				return "per provider"
			},
			hint: "One panel per provider (own scale) or all providers stacked",
			act: func(m *Model, dir int) tea.Cmd {
				m.stacked = !m.stacked
				return nil
			},
		},
		{
			label: "Chart metric",
			value: func(m Model) string { return metricName(m.metric) },
			hint:  "The graphs show cost (USD) or total tokens",
			act: func(m *Model, dir int) tea.Cmd {
				m.metric = (m.metric + 1) % 2
				return nil
			},
		},
		{
			label: "Refresh now",
			value: func(m Model) string { return "updated " + m.updated.Format("15:04:05") },
			hint:  "Re-read logs and limits now (also on log activity, and every 5s)",
			act: func(m *Model, dir int) tea.Cmd {
				if m.loading {
					return nil
				}
				m.loading = true
				m.setToast("refreshing…", false)
				return refreshCmd(m.a)
			},
		},
		{
			label: "Update prices",
			value: func(m Model) string { return shortSource(m.a.Prices.Source) },
			hint:  "Download the latest model prices from LiteLLM (GitHub) and re-price every call",
			act: func(m *Model, dir int) tea.Cmd {
				m.setToast("downloading prices…", false)
				return func() tea.Msg {
					n, err := pricing.Update()
					return pricesUpdatedMsg{n, err}
				}
			},
		},
		updatesItem(),
		{
			label: "Export overview",
			value: func(m Model) string { return "PNG + JSON · " + ranges[m.rangeIdx].name },
			hint:  "Save the dashboard image and JSON for the current range and provider (for chat, reports, agents) · CLI: tokmon export",
			act: func(m *Model, dir int) tea.Cmd {
				now := time.Now()
				ov := report.Build(m.evs, m.limits, m.a.EnabledSources(), now,
					report.Options{Range: ranges[m.rangeIdx].name, Provider: m.provider()})
				img, err := report.PNG(ov)
				if err != nil {
					m.setToast("export failed: "+err.Error(), true)
					return nil
				}
				p, err := report.SaveImage(img, "overview-"+ranges[m.rangeIdx].name, now)
				if err != nil {
					m.setToast("export failed: "+err.Error(), true)
					return nil
				}
				js, _ := report.Render(ov, "json")
				jp := strings.TrimSuffix(p, ".png") + ".json"
				_ = os.WriteFile(jp, js, 0o600)
				m.setToast("saved "+p+" (+ .json)", false)
				return nil
			},
		},
		{
			label: "Diagnostics",
			value: func(m Model) string { return "" },
			hint:  "Check every data source and the Claude OAuth chain step by step",
			act: func(m *Model, dir int) tea.Cmd {
				m.overlay = overlayDiag
				return m.runDiag()
			},
		},
		{
			label: "Keyboard shortcuts",
			value: func(m Model) string { return "?" },
			hint:  "All keys per tab",
			act: func(m *Model, dir int) tea.Cmd {
				m.overlay = overlayHelp
				return nil
			},
		},
		{
			label: "Quit",
			value: func(m Model) string { return "q" },
			hint:  "Exit tokmon",
			act:   func(m *Model, dir int) tea.Cmd { return tea.Quit },
		},
	}
	return items
}

func shortSource(s string) string {
	if s == "embedded" {
		return "built-in table"
	}
	return "downloaded table"
}

func (m *Model) setToast(s string, bad bool) {
	m.toast, m.toastBad, m.toastAt = s, bad, time.Now()
}

func (m *Model) setBudget(v float64) tea.Cmd {
	m.a.Cfg.ClaudeBlockCostLimit = v
	if err := m.a.SaveConfig(); err != nil {
		m.setToast("could not save config: "+err.Error(), true)
		return nil
	}
	if v == 0 {
		m.setToast("Claude 5h budget cleared", false)
	} else {
		m.setToast("Claude 5h budget set to "+format.USD(v)+" (saved to config)", false)
	}
	return m.startRefresh()
}

func (m *Model) runDiag() tea.Cmd {
	m.diagBusy = true
	a := m.a
	return func() tea.Msg { return diagMsg{a.Diagnose(context.Background(), false)} }
}

// updateOverlay handles keys while a panel is open.
func (m Model) updateOverlay(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if k == "ctrl+c" {
		return m, tea.Quit
	}
	if m.overlay == overlayMenu && m.editing {
		switch k {
		case "enter":
			m.editing = false
			m.numInput.Blur()
			v, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(m.numInput.Value()), "$"), 64)
			if err != nil || v < 0 {
				m.setToast("not a number: "+m.numInput.Value(), true)
				return m, nil
			}
			return m, m.setBudget(v)
		case "esc":
			m.editing = false
			m.numInput.Blur()
			return m, nil
		}
		var cmd tea.Cmd
		m.numInput, cmd = m.numInput.Update(msg)
		return m, cmd
	}
	switch m.overlay {
	case overlayMenu:
		items := menuItems()
		switch k {
		case "esc", "m", "q":
			m.overlay = overlayNone
		case "up", "k":
			m.menuIdx = (m.menuIdx + len(items) - 1) % len(items)
		case "down", "j":
			m.menuIdx = (m.menuIdx + 1) % len(items)
		case "left", "h":
			return m, items[m.menuIdx].act(&m, -1)
		case "right", "l":
			return m, items[m.menuIdx].act(&m, 1)
		case "enter", " ":
			return m, items[m.menuIdx].act(&m, 0)
		}
	case overlayHelp:
		switch k {
		case "esc", "?", "q", "enter":
			m.overlay = overlayNone
		case "U":
			m.overlay, m.menuIdx = overlayMenu, updatesItemIndex()
		}
	case overlayDiag:
		switch k {
		case "esc", "q", "enter":
			m.overlay = overlayNone
		case "r":
			if !m.diagBusy {
				return m, m.runDiag()
			}
		case "o":
			// Toggle OAuth from the diagnostics panel and re-run the check.
			// Diagnose does the one fetch and the dashboard reuses it.
			_ = m.a.SetClaudeOAuth(!m.a.OAuthEnabled())
			return m, m.runDiag()
		}
	}
	m.layoutTable()
	return m, nil
}

func (m Model) viewOverlay(h int) string {
	var box string
	switch m.overlay {
	case overlayMenu:
		box = m.viewMenu()
	case overlayHelp:
		box = m.viewHelp()
	case overlayDiag:
		box = m.viewDiag()
	}
	return lipgloss.Place(m.w, h, lipgloss.Center, lipgloss.Center, box)
}

func (m Model) viewMenu() string {
	items := menuItems()
	labelW, valueW := 20, 34
	var b strings.Builder
	b.WriteString(title.Render("Menu") + "\n\n")
	for i, it := range items {
		v := it.value(m)
		if it.label == "Claude 5h budget" && m.editing {
			v = "$ " + v
		}
		if it.label == "Claude limits" && strings.Contains(v, "FAILED") {
			v = badStyle.Render(v)
		}
		row := padRight(it.label, labelW) + padLeft(v, valueW)
		if i == m.menuIdx {
			b.WriteString(selRow.Render("› "+padRight(it.label, labelW)) + valueStyle.Render(padLeft(v, valueW)) + "\n")
		} else {
			b.WriteString("  " + row + "\n")
		}
	}
	hint := items[m.menuIdx].hint
	if f := items[m.menuIdx].hintFn; f != nil {
		hint = f(m)
	}
	if items[m.menuIdx].label == "Claude limits" && m.a.OAuthEnabled() {
		if e := errPart(m.oauthErr, "Claude "); e != "" {
			hint = "Last error: " + e + " · ←→ switch to estimate · Diagnostics for details"
		}
	}
	if items[m.menuIdx].label == "Codex limits" && m.a.CodexAPIEnabled() {
		if e := errPart(m.oauthErr, "Codex "); e != "" {
			hint = "Last error: " + e + " · ←→ switch to logs · Diagnostics for details"
		}
	}
	b.WriteString("\n" + dim.Width(labelW+valueW+2).Render(hint) + "\n\n")
	if m.editing {
		b.WriteString(dim.Render("type an amount · enter save · esc cancel"))
	} else {
		b.WriteString(dim.Render("↑↓ select · ←→ change · enter apply · esc close"))
	}
	return boxStyle.Render(b.String())
}

func (m Model) viewHelp() string {
	rows := [][2]string{
		{"Everywhere", ""},
		{"m", "open the menu"},
		{"?", "this help"},
		{"1-4 / tab", "switch tab"},
		{"r", "cycle range (today, 7d, 30d, 90d, all)"},
		{"p", "cycle provider"},
		{"S", "switch sources on/off (Claude Code, Codex, opencode, pi, omp, Copilot CLI, Hermes, Kilo Code, Cline, Qwen Code, DeepSeek)"},
		{"U", "updates: check, install, restart (menu → Updates)"},
		{"u", "refresh now"},
		{"q", "quit"},
		{"Calls", ""},
		{"↑↓ / pgup pgdn", "move"},
		{"/", "filter by model, project, provider"},
		{"s", "sort by time, cost, tokens"},
		{"enter", "details of the selected call"},
		{"esc", "clear filter / close details"},
		{"Charts", ""},
		{"← →", "select a bar (day or hour, per range)"},
		{"[ ]", "select an hour in the tokens chart"},
		{"t", "back to now"},
		{"v", "per provider / stacked"},
		{"T", "metric: cost / tokens"},
		{"Updates", ""},
		{"status", m.updateStatus()},
		{"enter", "on Updates: check now · install the new release · restart into it"},
		{"← →", "on Updates: daily check on/off"},
		{"CLI", "tokmon update · tokmon update --check · tokmon update --auto off"},
	}
	var b strings.Builder
	b.WriteString(title.Render("Keyboard shortcuts") + "\n")
	for _, r := range rows {
		if r[1] == "" {
			b.WriteString("\n" + section.Render(r[0]) + "\n")
			continue
		}
		b.WriteString("  " + valueStyle.Render(padRight(r[0], 16)) + r[1] + "\n")
	}
	b.WriteString("\n" + dim.Render("U open Updates · esc close"))
	return boxStyle.Render(b.String())
}

func (m Model) viewDiag() string {
	var b strings.Builder
	b.WriteString(title.Render("Diagnostics") + dim.Render("  (the access token is never shown)") + "\n")
	if m.diagBusy {
		b.WriteString("\n" + m.spinView() + warnStyle.Render("running… (macOS may ask to allow keychain access)") + "\n")
	}
	w := min(110, max(60, m.w-12))
	group := ""
	for _, c := range m.diag {
		if c.Group != group {
			group = c.Group
			b.WriteString("\n" + section.Render(strings.ToUpper(group)) + "\n")
		}
		mark := app.Mark(c.State)
		switch c.State {
		case "ok":
			mark = okStyle.Render(mark)
		case "warn":
			mark = warnStyle.Render(mark)
		case "fail":
			mark = badStyle.Render(mark)
		default:
			mark = dim.Render(mark)
		}
		line := fmt.Sprintf("%s %s %s", mark, padRight(c.Name, 18), c.Detail)
		b.WriteString("  " + lipgloss.NewStyle().Width(w).Render(line) + "\n")
	}
	oauth := "o enable Claude OAuth"
	if m.a.OAuthEnabled() {
		oauth = "o disable Claude OAuth"
	}
	b.WriteString("\n" + dim.Render("r run again · "+oauth+" · esc close"))
	return boxStyle.Render(b.String())
}
