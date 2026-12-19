package agg

import (
	"testing"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
)

func TestSeriesDaily(t *testing.T) {
	loc := time.FixedZone("WIB", 7*3600)
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, loc)
	evs := []model.UsageEvent{
		{Time: time.Date(2026, 12, 10, 23, 30, 0, 0, loc), Provider: "codex", In: 10, CostUSD: 1, Priced: true},
		{Time: time.Date(2026, 12, 11, 0, 30, 0, 0, loc), Provider: "codex", In: 20, CostUSD: 2, Priced: true},
		{Time: time.Date(2026, 12, 12, 9, 0, 0, 0, loc), Provider: "claude-code", Out: 5, CostUSD: 3, Priced: true},
	}
	bs := Series(evs, now, 24*time.Hour, 3)
	got := []float64{bs[0].TotalCost, bs[1].TotalCost, bs[2].TotalCost}
	want := []float64{1, 2, 3}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("daily costs %v want %v", got, want)
		}
	}
	if !bs[2].Start.Equal(time.Date(2026, 12, 12, 0, 0, 0, 0, loc)) {
		t.Fatalf("last bucket starts %v", bs[2].Start)
	}
}

func TestSeriesHourly(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 15, 0, 0, time.UTC)
	evs := []model.UsageEvent{
		{Time: now.Add(-30 * time.Minute), In: 7},  // 09:45 -> slot 22 of 24
		{Time: now.Add(-5 * time.Minute), In: 3},   // 10:10 -> slot 23
		{Time: now.Add(-48 * time.Hour), In: 1000}, // outside
	}
	bs := Series(evs, now, time.Hour, 24)
	if bs[23].TotalToken != 3 || bs[22].TotalToken != 7 {
		t.Fatalf("hourly buckets wrong: %d %d", bs[22].TotalToken, bs[23].TotalToken)
	}
}

func TestMerge(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	evs := []model.UsageEvent{
		{Time: now.AddDate(0, 0, -4), CostUSD: 1, Priced: true},
		{Time: now.AddDate(0, 0, -1), CostUSD: 2, Priced: true},
		{Time: now, CostUSD: 4, Priced: true},
	}
	bs := Merge(Series(evs, now, 24*time.Hour, 5), 2) // days -4 | -3,-2 | -1,0
	if len(bs) != 3 || bs[0].TotalCost != 1 || bs[1].TotalCost != 0 || bs[2].TotalCost != 6 || bs[2].TotalCalls != 2 {
		t.Fatalf("merge: %+v", bs)
	}
	if !bs[2].End.Equal(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("end %v", bs[2].End)
	}
}

func TestNormalizeRangeDefault(t *testing.T) {
	if r, err := NormalizeRange(""); err != nil || r != "30d" {
		t.Fatalf("empty range = %q, %v; want 30d", r, err)
	}
	if r, _ := NormalizeRange("7"); r != "7d" {
		t.Fatalf("7 = %q, want 7d", r)
	}
}
