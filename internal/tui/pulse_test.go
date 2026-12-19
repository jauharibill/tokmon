package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// The live pulse ticks only while a graph tab is visible; stale ticks from a
// previous tab must not stop or duplicate the ticker.
func TestPulseTickerFollowsGraphTabs(t *testing.T) {
	m := Model{tab: tabOverview, pulseGen: 1, pulseRunning: true}
	m2, cmd := m.Update(pulseTickMsg{gen: 1})
	got := m2.(Model)
	if got.pulse != 1 || cmd == nil || !got.pulseRunning {
		t.Fatalf("graph tick did not advance: pulse=%d cmd=%v running=%v", got.pulse, cmd, got.pulseRunning)
	}
	m3, cmd := got.Update(pulseTickMsg{gen: 99})
	if cmd != nil || !m3.(Model).pulseRunning {
		t.Fatal("stale tick changed the live ticker state")
	}

	// Leaving the graph stops the ticker and invalidates its generation.
	m4, cmd := m3.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	if g := m4.(Model); g.tab != tabCalls || g.pulseRunning || cmd != nil {
		t.Fatalf("calls tab kept pulse running: tab=%v running=%v cmd=%v", g.tab, g.pulseRunning, cmd)
	}
	m5, cmd := m4.Update(pulseTickMsg{gen: m3.(Model).pulseGen})
	if cmd != nil {
		t.Fatal("tick kept running on the calls tab")
	}

	// Back on a graph tab a fresh ticker starts.
	m6, cmd := m5.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if g := m6.(Model); g.tab != tabOverview || !g.pulseRunning || cmd == nil {
		t.Fatalf("overview tab did not restart pulse: tab=%v running=%v cmd=%v", g.tab, g.pulseRunning, cmd)
	}
}
