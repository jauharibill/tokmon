package tui

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/table"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/jauharibill/tokmon/internal/app"
)

// TestSnapshot renders every tab against the real logs on this machine.
// Run with: TOKMON_SNAPSHOT=1 go test ./internal/tui -run Snapshot -v
func TestSnapshot(t *testing.T) {
	if os.Getenv("TOKMON_SNAPSHOT") == "" {
		t.Skip("set TOKMON_SNAPSHOT=1")
	}
	w, h := 140, 46
	if v, err := strconv.Atoi(os.Getenv("TOKMON_W")); err == nil {
		w = v
	}
	if v, err := strconv.Atoi(os.Getenv("TOKMON_H")); err == nil {
		h = v
	}
	a := app.New(app.Options{})
	a.Store.Load()
	a.Refresh()
	lims, _ := a.Limits(context.Background(), time.Now())
	var m tea.Model = Model{a: a, filter: textinput.New(), table: table.New(), rangeIdx: 1, providers: []string{""}}
	m, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m, _ = m.Update(refreshedMsg{limits: lims})
	for i := 0; i < 4; i++ {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{rune('1' + i)}})
		if i == 1 {
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		}
		fmt.Printf("=================== TAB %d ===================\n%s\n", i+1, m.View())
		if i == 2 {
			for _, k := range []tea.KeyMsg{{Type: tea.KeyLeft}, {Type: tea.KeyLeft}, {Type: tea.KeyRunes, Runes: []rune{'['}}} {
				m, _ = m.Update(k)
			}
			fmt.Printf("=================== TAB 3 cursor (2 days, 1 hour back) ===================\n%s\n", m.View())
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}})
			fmt.Printf("=================== TAB 3 stacked ===================\n%s\n", m.View())
		}
	}
	// Every range on Overview and Charts: header range must match the charts.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}}) // back to split
	for r := 0; r < len(ranges); r++ {
		for _, tb := range []rune{'1', '3'} {
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{tb}})
			fmt.Printf("=================== RANGE %s TAB %c ===================\n%s\n", ranges[m.(Model).rangeIdx].name, tb, m.View())
		}
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	}
	// Metric toggle: the graphs show total tokens instead of cost.
	for _, tb := range []rune{'1', '3'} {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{tb}})
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'T'}})
		fmt.Printf("=================== TAB %c metric tokens ===================\n%s\n", tb, m.View())
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'T'}})
	}
	// Menu, help and diagnostics (OAuth stays off: no keychain, no config write).
	key := func(r rune) { m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}) }
	key('1')
	key('S')
	fmt.Printf("=================== MENU ===================\n%s\n", m.View())
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	key('?')
	fmt.Printf("=================== HELP ===================\n%s\n", m.View())
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	mm := m.(Model)
	mm.overlay = overlayDiag
	cmd := mm.runDiag()
	m, _ = mm.Update(cmd())
	fmt.Printf("=================== DIAG ===================\n%s\n", m.View())
}
