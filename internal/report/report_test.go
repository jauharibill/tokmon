package report

import (
	"bytes"
	"image/png"
	"testing"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
)

func TestBuildAndRender(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	evs := []model.UsageEvent{
		{ID: "a", Time: now.Add(-50 * time.Hour), Provider: "claude-code", Model: "claude-opus-5-5", Project: "/w/client-x", In: 10, Out: 5, CostUSD: 1, Priced: true},
		{ID: "b", Time: now.Add(-2 * time.Hour), Provider: "codex", Model: "gpt-6.1-sol", In: 100, CacheRead: 300, Out: 20, CostUSD: 2, Priced: true},
		{ID: "c", Time: now.Add(-1 * time.Hour), Provider: "opencode", Model: "frontier", In: 50, Out: 5},
	}
	lims := []model.LimitStatus{
		{Provider: "codex", Window: "5h", UsedPct: 34, HasPct: true, ResetsAt: now.Add(2 * time.Hour), Source: "exact", Updated: now},
		{Provider: "codex", Window: "weekly", UsedPct: 61, HasPct: true, ResetsAt: now.Add(72 * time.Hour), Source: "exact", Updated: now},
		{Provider: "claude-code", Window: "5h", Source: "estimate", Note: "1k tokens"},
	}
	ov := Build(evs, lims, []string{"claude-code", "codex", "opencode"}, now, Options{Range: "7d"})
	if ov.Totals.Calls != 3 || ov.Totals.CostUSD != 3 || ov.Totals.Unpriced != 1 || len(ov.Series.Points) != 7 {
		t.Fatalf("totals %+v points %d", ov.Totals, len(ov.Series.Points))
	}
	if len(ov.Projects) != 0 {
		t.Fatal("projects must be opt-in")
	}
	if ov.Limits[2].UsedPct != nil || *ov.Limits[0].UsedPct != 34 {
		t.Fatalf("limits %+v", ov.Limits)
	}
	if p := Build(evs, lims, nil, now, Options{Range: "7d", Projects: true}); len(p.Projects) == 0 {
		t.Fatal("projects requested but missing")
	}
	if today := Build(evs, lims, nil, now, Options{Range: "today"}); today.Totals.Calls != 2 || len(today.Series.Points) != 11 {
		t.Fatalf("today: %+v %d", today.Totals, len(today.Series.Points))
	}
	for _, f := range []string{"json", "text", "png"} {
		b, err := Render(ov, f)
		if err != nil || len(b) == 0 {
			t.Fatalf("%s: %v", f, err)
		}
		if f == "png" {
			if cfg, err := png.DecodeConfig(bytes.NewReader(b)); err != nil || cfg.Width != 1200 {
				t.Fatalf("png %v %+v", err, cfg)
			}
		}
	}
	if _, err := Render(ov, "pdf"); err == nil {
		t.Fatal("unknown format accepted")
	}
}
