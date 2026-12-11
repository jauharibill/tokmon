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
