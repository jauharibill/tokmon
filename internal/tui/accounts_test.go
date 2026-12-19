package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/model"
)

func TestViewLimitsShowsAccounts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ASWAP_HOME", "")
	now := time.Now()
	a := app.New(app.Options{NoCache: true})
	m := Model{a: a, w: 140, limits: []model.LimitStatus{
		{Provider: "claude-code", Account: "main", Window: "5h", UsedPct: 30, HasPct: true, Source: "exact", ResetsAt: now.Add(time.Hour)},
		{Provider: "claude-code", Account: "work", Window: "5h", UsedPct: 90, HasPct: true, Source: "exact", ResetsAt: now.Add(2 * time.Hour)},
		{Provider: "claude-code", Account: "batu", Source: "exact", Note: "not available — m → Diagnostics"},
		{Provider: "codex", Account: "last used", Window: "weekly", UsedPct: 5, HasPct: true, Source: "exact", ResetsAt: now.Add(48 * time.Hour), Updated: now},
	}}
	out := ansi.Strip(m.viewLimits(now))
	for _, want := range []string{"claude-code (main) 5h", "claude-code (work) 5h", "claude-code (batu)", "not available", "codex (last used) weekly", "90%"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	// Rows line up: the gauge starts in the same column on every row.
	var cols []int
	for _, l := range strings.Split(out, "\n") {
		if i := strings.Index(l, "%"); i > 0 && strings.Contains(l, "resets") {
			cols = append(cols, strings.Index(l, "resets"))
		}
	}
	for _, c := range cols[1:] {
		if c != cols[0] {
			t.Fatalf("rows not aligned (%v):\n%s", cols, out)
		}
	}
}

func TestErrPart(t *testing.T) {
	err := errors.New("Codex cx: usage endpoint: HTTP 429 · next try 10:00 · Claude work: credentials: no valid token · Claude batu: HTTP 500 · next try 11:00")
	if got := errPart(err, "Claude "); got != "Claude work: credentials: no valid token · Claude batu: HTTP 500 · next try 11:00" {
		t.Fatalf("claude: %q", got)
	}
	if got := errPart(err, "Codex "); got != "Codex cx: usage endpoint: HTTP 429 · next try 10:00" {
		t.Fatalf("codex: %q", got)
	}
	if errPart(nil, "Claude ") != "" {
		t.Fatal("nil")
	}
}
