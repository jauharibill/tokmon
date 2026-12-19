package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/model"
)

// While the first scan runs, the header and the limits section show an
// animated "fetching" state; once data arrives the spinner stops ticking.
func TestSpinnerWhileLoading(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := app.New(app.Options{NoCache: true})
	var m tea.Model = newModel(a)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	if r := ranges[m.(Model).rangeIdx].name; r != "30d" {
		t.Fatalf("dashboard starts at range %q, want 30d", r)
	}

	v := m.View()
	frame0 := m.(Model).spin.View()
	if !strings.Contains(v, "fetching usage limits…") || !strings.Contains(v, frame0+" ") {
		t.Fatalf("first load shows no animated fetching state:\n%s", v)
	}

	// A tick while busy advances the frame and schedules the next one.
	m, cmd := m.Update(m.(Model).spin.Tick())
	if cmd == nil {
		t.Fatal("spinner stopped while loading")
	}
	if f := m.(Model).spin.View(); f == frame0 {
		t.Fatalf("frame did not advance: %q", f)
	}

	// Data arrives: the fetching line goes away and the next tick is dropped.
	m, _ = m.Update(refreshedMsg{limits: []model.LimitStatus{{Provider: "codex", Window: "5h", Note: "n/a", Source: "estimate"}}})
	if v := m.View(); strings.Contains(v, "fetching usage limits…") || strings.Contains(v, "scanning logs…") {
		t.Fatalf("still loading after refresh:\n%s", v)
	}
	m, cmd = m.Update(spinner.TickMsg{})
	if cmd != nil || m.(Model).spinning {
		t.Fatal("spinner keeps ticking while idle")
	}

	// A manual refresh restarts it.
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	if !m.(Model).spinning || cmd == nil {
		t.Fatal("refresh did not restart the spinner")
	}
	if v := m.View(); !strings.Contains(v, "refreshing…") {
		t.Fatalf("no refreshing status:\n%s", v)
	}
}
