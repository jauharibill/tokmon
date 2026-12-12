package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jauharibill/tokmon/internal/app"
)

func TestToggleSourceFromMenu(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a := app.New(app.Options{NoCache: true})
	var m tea.Model = newModel(a)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown}) // Source: Codex
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if a.SourceEnabled("codex") {
		t.Fatal("codex still on after toggle")
	}
	if v := m.View(); !strings.Contains(v, "sources 2/3") || !strings.Contains(v, "○ off") {
		t.Fatalf("header/menu do not show codex off:\n%s", v)
	}
	b, err := os.ReadFile(filepath.Join(home, ".config", "tokmon", "config.json"))
	if err != nil || !strings.Contains(string(b), `"codex"`) {
		t.Fatalf("config not saved: %v %s", err, b)
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight}) // flip back on
	if !a.SourceEnabled("codex") {
		t.Fatal("codex not back on")
	}
}
