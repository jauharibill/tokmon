package tui

import (
	"strings"
	"testing"

	"github.com/jauharibill/tokmon/internal/agg"
	"github.com/jauharibill/tokmon/internal/format"
)

func TestNiceCeil(t *testing.T) {
	for in, want := range map[float64]float64{13.1: 15, 31: 40, 4.7e6: 5e6, 0.07: 0.08, 100: 100, 0: 0} {
		if got := niceCeil(in); got < want*0.999 || got > want*1.001 {
			t.Errorf("niceCeil(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestChartTicksAndLabels(t *testing.T) {
	spec := chartSpec{
		cols:     []map[string]float64{{"x": 10}, {"x": 52.4}, {"x": 0}},
		order:    []string{"x"},
		height:   12,
		colW:     6,
		gap:      1,
		yfmt:     format.USDCompact,
		vfmt:     format.USDCompact,
		xlabels:  []string{"01 Dec", "02 Dec", "03 Dec"},
		selected: 1,
	}
	out := strings.Join(spec.render(), "\n")
	for _, want := range []string{"$60 ┤", "$45 ┤", "$30 ┤", "$15 ┤", "$0 └", "▲", "03 Dec", "$52"} {
		if !strings.Contains(out, want) {
			t.Errorf("chart missing %q:\n%s", want, out)
		}
	}
}

func TestPeriodMetric(t *testing.T) {
	p := period{
		bs: []agg.Bucket{
			{Cost: map[string]float64{"x": 1.5}, TotalCost: 1.5, Tokens: map[string]int64{"x": 1_500_000}, TotalToken: 1_500_000},
			{Cost: map[string]float64{"x": 0.5}, TotalCost: 0.5, Tokens: map[string]int64{"x": 500_000}, TotalToken: 500_000},
		},
		colW: 4, gap: 1, unitName: "day", metric: 1,
	}
	if got := p.title(); got != "Tokens per day" {
		t.Errorf("title = %q, want Tokens per day", got)
	}
	if got := p.caption(); !strings.Contains(got, "Y: tokens") {
		t.Errorf("caption = %q, want Y: tokens", got)
	}
	if got := p.fmtTotal(p.total()); got != format.Tokens(2_000_000) {
		t.Errorf("total = %q, want %q", got, format.Tokens(2_000_000))
	}
	out := strings.Join(p.chart([]string{"x"}, 6, -1).render(), "\n")
	if strings.Contains(out, "$") {
		t.Errorf("tokens chart shows $:\n%s", out)
	}
	if !strings.Contains(out, "1.6M") || !strings.Contains(out, "800k") {
		t.Errorf("tokens chart missing token ticks:\n%s", out)
	}
	ro := p.readout(0, []string{"x"})
	if !strings.Contains(ro, format.Tokens(1_500_000)) || strings.Contains(ro, "tokens · ") {
		t.Errorf("tokens readout wrong: %q", ro)
	}

	p.metric = 0
	if got := p.title(); got != "Cost per day" {
		t.Errorf("title = %q, want Cost per day", got)
	}
	if got := p.fmtTotal(p.total()); got != format.USD(2.0) {
		t.Errorf("total = %q, want $2", got)
	}
}

func TestMetricName(t *testing.T) {
	if metricName(0) != "cost" || metricName(1) != "tokens" {
		t.Fatal("metricName")
	}
}

func TestPulseAmountAndLiveMarker(t *testing.T) {
	if a := pulseAmount(0); a != 0 {
		t.Fatalf("pulseAmount(0) = %v, want 0", a)
	}
	if a := pulseAmount(5); a != 1 {
		t.Fatalf("pulseAmount(5) = %v, want 1", a)
	}
	spec := chartSpec{
		cols: []map[string]float64{{"x": 10}, {"x": 0}}, order: []string{"x"},
		height: 3, colW: 1, gap: 0, yfmt: format.USDCompact, xlabels: []string{"a", "b"},
	}
	live := strings.Join(append(spec.render(), ""), "\n")
	if strings.Contains(live, "●") {
		t.Fatal("static chart has a live marker")
	}
	spec.pulse = 5
	if out := strings.Join(spec.render(), "\n"); !strings.Contains(out, "●") {
		t.Fatalf("pulsing chart missing live marker on empty newest column:\n%s", out)
	}
}
