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

func TestNormalizeRangeSubHour(t *testing.T) {
	for in, want := range map[string]string{"1h": "1h", "1": "1h", "hour": "1h", "6h": "6h", "6": "6h", "6hours": "6h"} {
		if got, err := NormalizeRange(in); err != nil || got != want {
			t.Errorf("NormalizeRange(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestPeriod1hAnd6h(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 34, 30, 0, time.Local)
	evs := []model.UsageEvent{
		{Time: now.Add(-2 * time.Hour), CostUSD: 99, Priced: true},
		{Time: now.Add(-5 * time.Hour), CostUSD: 2, Priced: true},
		{Time: now.Add(-5 * time.Minute), CostUSD: 1, Priced: true},
	}

	h1 := NewPeriod("1h", evs, evs[0].Time, now, 0)
	if len(h1.Buckets) != 60 || h1.Interval != time.Minute || h1.Unit() != "minute" || h1.Span != "last hour" {
		t.Fatalf("1h period: len=%d interval=%v unit=%q span=%q", len(h1.Buckets), h1.Interval, h1.Unit(), h1.Span)
	}
	if h1.TotalCost() != 1 || h1.Label(59) != "12:34" {
		t.Fatalf("1h total=%v last label=%q", h1.TotalCost(), h1.Label(59))
	}

	h6 := NewPeriod("6h", evs, evs[0].Time, now, 0)
	if len(h6.Buckets) != 72 || h6.Interval != 5*time.Minute || h6.Unit() != "5 minutes" || h6.Span != "last 6 hours" {
		t.Fatalf("6h period: len=%d interval=%v unit=%q span=%q", len(h6.Buckets), h6.Interval, h6.Unit(), h6.Span)
	}
	if h6.TotalCost() != 102 || h6.Label(71) != "12:30" {
		t.Fatalf("6h total=%v last label=%q", h6.TotalCost(), h6.Label(71))
	}
}
