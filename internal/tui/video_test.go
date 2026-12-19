package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/table"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/demo"
	"github.com/jauharibill/tokmon/internal/update"
	"github.com/jauharibill/tokmon/internal/version"
)

// TestVideos renders the animated demo GIFs frame by frame from made-up demo
// data (same renderer as TestScreenshots). Assemble them with ffmpeg:
//
//	TOKMON_VIDEOS=docs/demo/frames go test ./internal/tui -run Videos -count=1
//	for v in overview charts; do … palettegen/paletteuse …; done
func TestVideos(t *testing.T) {
	dir := os.Getenv("TOKMON_VIDEOS")
	if dir == "" {
		t.Skip("set TOKMON_VIDEOS=<dir>")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join("..", "..", dir) // relative to the repo root
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	now := time.Now()
	if err := demo.WriteHome(home, now); err != nil {
		t.Fatal(err)
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	_ = os.RemoveAll(dir) // fresh run: drop frames from an earlier one

	a := app.New(app.Options{NoCache: true})
	oldV := version.Version
	version.Version = "v0.10.1" // a release build, up to date (no network in tests)
	defer func() { version.Version = oldV }()
	nm := newModel(a)
	nm.upd.st = update.State{Latest: version.Version, CheckedAt: now}
	nm.filter = textinput.New()
	nm.table = table.New()
	var m tea.Model = nm
	m, _ = m.Update(tea.WindowSizeMsg{Width: 150, Height: 44})
	m, _ = m.Update(refreshCmd(a)())

	key := func(k string) {
		switch k {
		case "left":
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyLeft})
		default:
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		}
	}
	// hold writes `frames` pulse frames of the current screen.
	hold := func(video string, frames int) {
		t.Helper()
		d := filepath.Join(dir, video)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		first := frameCount(d)
		for i := range frames {
			nm.pulse = i % pulseFrames
			p := filepath.Join(d, fmt.Sprintf("%04d.png", first+i))
			if err := savePNG(p, ansiImage(m.View())); err != nil {
				t.Fatal(err)
			}
		}
	}

	// overview: ranges cycle, then the token metric on the Overview tab.
	key("1")
	hold("overview", 12)
	key("r") // 90d
	hold("overview", 8)
	key("r") // all
	hold("overview", 8)
	key("r") // 1h
	hold("overview", 10)
	key("r") // 6h
	key("T") // total tokens
	hold("overview", 12)
	key("T") // cost
	hold("overview", 8)

	// charts: bar cursor, stacked view, metric toggle.
	key("3")
	hold("charts", 12)
	key("left")
	hold("charts", 6)
	key("left")
	hold("charts", 6)
	key("v") // stacked
	hold("charts", 10)
	key("T") // total tokens
	hold("charts", 10)
	key("v") // per provider
	key("t") // back to now
	hold("charts", 8)
}

// frameCount counts frames already in dir so consecutive holds continue the
// numbering. The caller wipes dir at the start of a run.
func frameCount(dir string) int {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range ents {
		if filepath.Ext(e.Name()) == ".png" {
			n++
		}
	}
	return n
}
