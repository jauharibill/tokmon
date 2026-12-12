package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/update"
	"github.com/jauharibill/tokmon/internal/version"
)

func updatesIndex(t *testing.T) int {
	for i, it := range menuItems() {
		if it.label == "Updates" {
			return i
		}
	}
	t.Fatal("no Updates menu item")
	return 0
}

func TestUpdatesMenuFlow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := version.Version
	version.Version = "v0.4.0"
	defer func() { version.Version = old }()

	a := app.New(app.Options{NoCache: true})
	m := newModel(a)
	m.w, m.h = 160, 44
	m.upd.plan = update.Plan{Reason: "development build; update the source and rebuild"}

	// a check finds a newer release: toast, header badge, menu value
	var tm tea.Model = m
	tm, _ = tm.Update(updateCheckedMsg{st: update.State{Latest: "v0.5.0"}})
	m = tm.(Model)
	if !strings.Contains(m.toast, "v0.5.0 is available") || !strings.Contains(m.viewHeader(), "update v0.5.0") {
		t.Fatalf("toast %q header %q", m.toast, m.viewHeader())
	}
	m.overlay, m.menuIdx = overlayMenu, updatesIndex(t)
	if v := m.View(); !strings.Contains(v, "v0.5.0 available") || !strings.Contains(v, "Cannot install here") {
		t.Fatalf("menu does not offer the update:\n%s", v)
	}

	// enter with no install method explains instead of installing
	tm, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = tm.(Model)
	if cmd != nil || !m.toastBad || m.upd.installing {
		t.Fatalf("unknown method should not install: cmd=%v toast=%q", cmd != nil, m.toast)
	}

	// ←/→ toggles the daily check and saves it
	tm, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = tm.(Model)
	if a.UpdateCheckEnabled() {
		t.Fatal("auto-check still on")
	}

	// after an install, enter restarts into the new binary
	tm, _ = m.Update(updateInstalledMsg{res: update.Result{Version: "v0.5.0", Exe: "/tmp/tokmon"}})
	m = tm.(Model)
	if !strings.Contains(m.viewHeader(), "restart for v0.5.0") {
		t.Fatalf("header: %q", m.viewHeader())
	}
	tm, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = tm.(Model)
	if !m.upd.restart || cmd == nil {
		t.Fatal("enter did not request a restart")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("restart does not quit the program first")
	}
}

func TestUpdateCheckQuietWhenCurrent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := version.Version
	version.Version = "v0.5.0"
	defer func() { version.Version = old }()
	var tm tea.Model = newModel(app.New(app.Options{NoCache: true}))
	tm, _ = tm.Update(updateCheckedMsg{st: update.State{Latest: "v0.5.0"}})
	if m := tm.(Model); m.toast != "" || m.updateBadge() != "" {
		t.Fatalf("background check on the latest version should be silent: %q", m.toast)
	}
	tm, _ = tm.Update(updateCheckedMsg{st: update.State{Latest: "v0.5.0"}, manual: true})
	if m := tm.(Model); !strings.Contains(m.toast, "up to date") {
		t.Fatalf("manual check: %q", m.toast)
	}
}

func TestHelpShowsUpdatesAndUKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := version.Version
	version.Version = "v0.4.1"
	defer func() { version.Version = old }()

	m := newModel(app.New(app.Options{NoCache: true}))
	m.w, m.h = 170, 60
	m.upd.plan = update.Plan{Method: update.GoInstall}
	m.upd.st = update.State{Latest: "v0.4.2"}
	key := func(tm tea.Model, r rune) Model {
		tm, _ = tm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		return tm.(Model)
	}

	m = key(m, '?')
	v := m.View()
	for _, want := range []string{"Updates", "U ", "v0.4.1 → v0.4.2 available", "via go install", "tokmon update --check", "U open Updates"} {
		if !strings.Contains(v, want) {
			t.Fatalf("help lacks %q:\n%s", want, v)
		}
	}
	// U inside help jumps to the Updates row of the menu
	m = key(m, 'U')
	if m.overlay != overlayMenu || m.menuIdx != updatesIndex(t) {
		t.Fatalf("U from help: overlay=%v idx=%d", m.overlay, m.menuIdx)
	}
	// U from the dashboard does the same; the footer advertises it
	m.overlay = overlayNone
	if !strings.Contains(m.viewFooter(), "U update v0.4.2") {
		t.Fatalf("footer: %q", m.viewFooter())
	}
	m = key(m, 'U')
	if m.overlay != overlayMenu || m.menuIdx != updatesIndex(t) {
		t.Fatalf("U from dashboard: overlay=%v idx=%d", m.overlay, m.menuIdx)
	}
}
