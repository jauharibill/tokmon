package tui

import (
	"strings"
	"testing"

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
