package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jauharibill/tokmon/internal/update"
	"github.com/jauharibill/tokmon/internal/version"
)

// updateEvery is how often the dashboard looks at the update state. The
// network is only used when the shared cache is older than update.CheckEvery.
const updateEvery = time.Hour

type updateTickMsg struct{}

type updateCheckedMsg struct {
	st     update.State
	err    error
	manual bool
}

type updateInstalledMsg struct {
	res update.Result
	err error
}

// updates is the dashboard's view of the update state.
type updates struct {
	st         update.State
	plan       update.Plan
	checking   bool
	installing bool
	notified   string // latest tag a toast was shown for
	installed  string // tag installed this session, waiting for a restart
	restartExe string
	restart    bool // quit and exec restartExe
}

func updateTick() tea.Cmd {
	return tea.Tick(updateEvery, func(time.Time) tea.Msg { return updateTickMsg{} })
}

func checkUpdateCmd(force, manual bool) tea.Cmd {
	return func() tea.Msg {
		st, err := update.Check(context.Background(), force, time.Now())
		return updateCheckedMsg{st, err, manual}
	}
}

func installUpdateCmd(plan update.Plan, st update.State) tea.Cmd {
	return func() tea.Msg {
		res, err := update.Install(context.Background(), plan, st, st.Latest)
		return updateInstalledMsg{res, err}
	}
}

func (m *Model) handleUpdate(msg tea.Msg) tea.Cmd {
	u := &m.upd
	switch msg := msg.(type) {
	case updateTickMsg:
		if m.a.UpdateCheckEnabled() && !u.checking && !u.installing {
			u.checking = true
			return tea.Batch(checkUpdateCmd(false, false), updateTick())
		}
		return updateTick()
	case updateCheckedMsg:
		u.checking = false
		u.st = msg.st
		cur := version.String()
		switch {
		case msg.st.Newer(cur) && u.installed == "" && (msg.manual || u.notified != msg.st.Latest):
			u.notified = msg.st.Latest
			m.setToast("tokmon "+msg.st.Latest+" is available (you have "+cur+") · m → Updates to install", false)
		case msg.manual && msg.err != nil:
			m.setToast("update check failed: "+msg.err.Error(), true)
		case msg.manual && cur == "dev":
			m.setToast("latest release is "+msg.st.Latest+"; this is a development build", false)
		case msg.manual:
			m.setToast("tokmon "+cur+" is up to date", false)
		}
	case updateInstalledMsg:
		u.installing = false
		if msg.err != nil {
			m.setToast("update failed: "+msg.err.Error(), true)
			return nil
		}
		u.installed, u.restartExe = msg.res.Version, msg.res.Exe
		m.setToast("installed tokmon "+msg.res.Version+" · m → Updates → enter to restart into it", false)
	}
	return nil
}

func updatesItem() menuItem {
	return menuItem{
		label: "Updates",
		value: func(m Model) string {
			u := m.upd
			cur := version.String()
			auto := ""
			if !m.a.UpdateCheckEnabled() {
				auto = " · auto-check off"
			}
			switch {
			case u.installed != "":
				return "restart into " + u.installed
			case u.installing:
				return "installing " + u.st.Latest + "…"
			case u.checking:
				return "checking…"
			case u.st.Newer(cur):
				return u.st.Latest + " available"
			case u.st.LastError != "" && u.st.Latest == "":
				return cur + " · check failed" + auto
			case u.st.Latest == "":
				return cur + auto
			}
			return cur + " · up to date" + auto
		},
		hintFn: func(m Model) string {
			u := m.upd
			switch {
			case u.installed != "":
				return "enter: restart tokmon now to run " + u.installed
			case u.st.Newer(version.String()):
				if u.plan.Method == update.Unknown {
					return "Cannot install here: " + u.plan.Reason
				}
				return "enter: install " + u.st.Latest + " via " + u.plan.Method.String() + " (" + u.plan.Command(u.st.Latest) + ") · ←→ auto-check on/off"
			}
			last := "never"
			if !u.st.CheckedAt.IsZero() {
				last = u.st.CheckedAt.Local().Format("02 Jan 15:04")
			}
			return "enter: check GitHub now (last check " + last + ", automatic once a day) · ←→ auto-check on/off"
		},
		act: func(m *Model, dir int) tea.Cmd {
			u := &m.upd
			if dir != 0 {
				on := !m.a.UpdateCheckEnabled()
				if err := m.a.SetUpdateCheck(on); err != nil {
					m.setToast("could not save config: "+err.Error(), true)
				} else if on {
					m.setToast("daily update check on", false)
				} else {
					m.setToast("daily update check off (enter still checks on demand)", false)
				}
				return nil
			}
			switch {
			case u.installed != "":
				u.restart = true
				return tea.Quit
			case u.installing || u.checking:
				return nil
			case u.st.Newer(version.String()):
				if u.plan.Method == update.Unknown {
					m.setToast("cannot install here: "+u.plan.Reason, true)
					return nil
				}
				u.installing = true
				m.setToast("installing "+u.st.Latest+" via "+u.plan.Method.String()+"… (this can take a minute)", false)
				return installUpdateCmd(u.plan, u.st)
			}
			u.checking = true
			m.setToast("checking for updates…", false)
			return checkUpdateCmd(true, true)
		},
	}
}

// updateBadge is shown in the header while an update waits.
func (m Model) updateBadge() string {
	switch {
	case m.upd.installed != "":
		return okStyle.Render("restart for "+m.upd.installed) + "  "
	case m.upd.installing:
		return warnStyle.Render("installing "+m.upd.st.Latest+"…") + "  "
	case m.upd.st.Newer(version.String()):
		return warnStyle.Render("update "+m.upd.st.Latest) + "  "
	}
	return ""
}

// updatesItemIndex is the menu row of Updates.
func updatesItemIndex() int {
	for i, it := range menuItems() {
		if it.label == "Updates" {
			return i
		}
	}
	return 0
}

// updateStatus is one line for the help panel.
func (m Model) updateStatus() string {
	u := m.upd
	cur := version.String()
	how := "via " + u.plan.Method.String()
	if u.plan.Method == update.Unknown {
		how = u.plan.Reason
	}
	last := "not checked yet"
	if !u.st.CheckedAt.IsZero() {
		last = "checked " + u.st.CheckedAt.Local().Format("02 Jan 15:04")
	}
	auto := "daily check on"
	if !m.a.UpdateCheckEnabled() {
		auto = "daily check off"
	}
	state := cur
	switch {
	case u.installed != "":
		state = cur + " → " + u.installed + " installed, restart to use it"
	case u.st.Newer(cur):
		state = cur + " → " + u.st.Latest + " available"
	case u.st.Latest != "":
		state = cur + " · up to date"
	}
	return state + " · " + last + " · " + auto + " · " + how
}

// updateKey is the footer hint while an update waits.
func (m Model) updateKey() string {
	switch {
	case m.upd.installed != "":
		return okStyle.Render("U restart into " + m.upd.installed)
	case m.upd.installing:
		return ""
	case m.upd.st.Newer(version.String()):
		return warnStyle.Render("U update " + m.upd.st.Latest)
	}
	return ""
}
