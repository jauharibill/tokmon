package tui

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var partial = []rune{' ', '▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

var (
	gridStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
	selBg       = lipgloss.NewStyle().Background(lipgloss.Color("237"))
	markerStyle = lipgloss.NewStyle().Foreground(accent).Bold(true)
)

// barOpts tunes stackedBars.
type barOpts struct {
	maxV     float64      // value of the top of the plot (0 = data max)
	selected int          // highlighted column, -1 for none
	grid     map[int]bool // rows that get a dotted gridline
	pulse    int          // live-pulse phase for the newest column (0 = static)
}

// stackedBars renders columns of per-provider values as a vertical stacked
// bar chart. Returns `height` lines, each colW*len(cols)+gap*(len-1) wide.
func stackedBars(cols []map[string]float64, order []string, height, colW, gap int, o barOpts) []string {
	maxV := o.maxV
	if maxV <= 0 {
		for _, c := range cols {
			t := 0.0
			for _, v := range c {
				t += v
			}
			maxV = math.Max(maxV, t)
		}
	}
	lines := make([]strings.Builder, height)
	for ci, c := range cols {
		type seg struct {
			p        string
			from, to float64
		}
		var segs []seg
		acc := 0.0
		for _, p := range order {
			v := c[p]
			if v <= 0 || maxV == 0 {
				continue
			}
			h := v / maxV * float64(height)
			segs = append(segs, seg{p, acc, acc + h})
			acc += h
		}
		total := math.Min(acc, float64(height))
		sel := ci == o.selected
		live := o.pulse > 0 && ci == len(cols)-1
		for row := 0; row < height; row++ {
			b := float64(height - 1 - row) // bottom index of this cell
			var cell string
			switch {
			case total >= b+1:
				mid := b + 0.5
				p := segs[len(segs)-1].p
				for _, sg := range segs {
					if mid >= sg.from && mid < sg.to {
						p = sg.p
						break
					}
				}
				style := providerStyle(p)
				if live {
					style = liveStyle(p, o.pulse)
				}
				cell = style.Render(strings.Repeat("█", colW))
			case total > b && int(math.Round((total-b)*8)) > 0:
				idx := min(int(math.Round((total-b)*8)), 8)
				p := segs[len(segs)-1].p
				style := providerStyle(p)
				if live {
					style = liveStyle(p, o.pulse)
				}
				cell = style.Render(strings.Repeat(string(partial[idx]), colW))
			case total > 0 && b == 0:
				// keep tiny non-zero values visible
				p := segs[len(segs)-1].p
				style := providerStyle(p)
				if live {
					style = liveStyle(p, o.pulse)
				}
				cell = style.Render(strings.Repeat(string(partial[1]), colW))
			case sel:
				cell = selBg.Render(strings.Repeat(" ", colW))
			case live && b == 0:
				cell = liveMarker(o.pulse, colW)
			case o.grid[row]:
				cell = gridStyle.Render(strings.Repeat("┄", colW))
			default:
				cell = strings.Repeat(" ", colW)
			}
			lines[row].WriteString(cell)
			if ci < len(cols)-1 {
				if o.grid[row] {
					lines[row].WriteString(gridStyle.Render(strings.Repeat("┄", gap)))
				} else {
					lines[row].WriteString(strings.Repeat(" ", gap))
				}
			}
		}
	}
	out := make([]string, height)
	for i := range lines {
		out[i] = lines[i].String()
	}
	return out
}

// niceCeil rounds v up to a "round" number (1, 1.5, 2, 2.5, 3, 4, 5, 6, 8
// times a power of ten) so axis ticks read cleanly.
func niceCeil(v float64) float64 {
	if v <= 0 {
		return 0
	}
	exp := math.Pow(10, math.Floor(math.Log10(v)))
	for _, f := range []float64{1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10} {
		if f*exp >= v*0.9999 {
			return f * exp
		}
	}
	return 10 * exp
}

const axisW = 9 // tick label (7) + space + axis glyph

// chartSpec is one bar chart with labelled axes.
type chartSpec struct {
	cols     []map[string]float64
	order    []string
	height   int
	colW     int
	gap      int
	yfmt     func(float64) string // axis tick labels
	vfmt     func(float64) string // per-bar value labels; nil = none
	xlabels  []string             // one per column, "" = no label
	selected int                  // -1 = none
	pulse    int                  // live-pulse phase for the newest column (0 = static)
}

func (c chartSpec) width() int { return axisW + len(c.cols)*(c.colW+c.gap) - c.gap }

// render returns the plot rows, the baseline, an optional value row and the
// x-label row, all padded to width().
func (c chartSpec) render() []string {
	dataMax := 0.0
	totals := make([]float64, len(c.cols))
	for i, col := range c.cols {
		for _, v := range col {
			totals[i] += v
		}
		dataMax = math.Max(dataMax, totals[i])
	}
	h := max(2, c.height)
	// Ticks are round multiples of a nice step; the top of the plot is the
	// last tick, so the scale reads directly (e.g. $15, $30, $45, $60).
	div := 2
	if h >= 12 {
		div = 4
	}
	step := niceCeil(dataMax / float64(div))
	top := step * float64(div)
	ticks := map[int]float64{}
	for k := 1; k <= div && top > 0; k++ {
		v := step * float64(k)
		row := h - int(math.Round(v/top*float64(h)))
		if row >= 0 && row < h {
			ticks[row] = v
		}
	}
	grid := map[int]bool{}
	for r := range ticks {
		if r > 0 {
			grid[r] = true
		}
	}
	bars := stackedBars(c.cols, c.order, h, c.colW, c.gap, barOpts{maxV: top, selected: c.selected, grid: grid, pulse: c.pulse})
	plotW := len(c.cols)*(c.colW+c.gap) - c.gap
	out := make([]string, 0, h+3)
	for r, l := range bars {
		if v, ok := ticks[r]; ok {
			out = append(out, dim.Render(padLeft(c.yfmt(v), axisW-2)+" ┤")+l)
		} else {
			out = append(out, dim.Render(strings.Repeat(" ", axisW-1)+"│")+l)
		}
	}
	// Baseline with a marker under the selected column.
	base := []rune(strings.Repeat("─", plotW))
	var baseLine string
	if c.selected >= 0 && c.selected < len(c.cols) {
		pos := c.selected*(c.colW+c.gap) + (c.colW-1)/2
		baseLine = dim.Render(string(base[:pos])) + markerStyle.Render("▲") + dim.Render(string(base[pos+1:]))
	} else {
		baseLine = dim.Render(string(base))
	}
	out = append(out, dim.Render(padLeft(c.yfmt(0), axisW-2)+" └")+baseLine)
	// Value labels when every one fits in its column slot.
	if c.vfmt != nil {
		slot := c.colW + c.gap
		vals := make([]string, len(c.cols))
		fits := true
		for i, t := range totals {
			if t > 0 {
				vals[i] = c.vfmt(t)
			}
			if len([]rune(vals[i])) > slot-1 {
				fits = false
			}
		}
		if fits {
			row := []rune(strings.Repeat(" ", plotW+slot))
			for i, v := range vals {
				copy(row[i*slot:], []rune(v))
			}
			out = append(out, strings.Repeat(" ", axisW)+string(row[:plotW]))
		}
	}
	out = append(out, strings.Repeat(" ", axisW)+xLabels(c.xlabels, c.colW, c.gap, plotW))
	for i := range out {
		out[i] = padRight(out[i], c.width())
	}
	return out
}

// labelEvery returns x labels for n columns spaced to fit labels of length
// ln, counted back from the newest column so it is always labelled.
func labelEvery(n, colW, gap, ln int, label func(i int) string) []string {
	step := max(1, (ln+1+colW+gap-1)/(colW+gap))
	out := make([]string, n)
	for i := 0; i < n; i++ {
		if (n-1-i)%step == 0 {
			out[i] = label(i)
		}
	}
	return out
}

// xLabels places labels under columns, right to left so the newest (rightmost)
// label always shows; labels that would overlap a placed one are skipped.
func xLabels(labels []string, colW, gap, width int) string {
	buf := []rune(strings.Repeat(" ", width))
	limit := width // labels must end before this column
	for i := len(labels) - 1; i >= 0; i-- {
		l := labels[i]
		if l == "" {
			continue
		}
		r := []rune(l)
		pos := i * (colW + gap)
		if pos+len(r) > limit {
			if limit != width { // only the rightmost label may shift left
				continue
			}
			pos = limit - len(r)
		}
		if pos < 0 {
			continue
		}
		copy(buf[pos:], r)
		limit = pos - 1
	}
	return dim.Render(string(buf))
}

// gauge renders a horizontal usage bar coloured by severity.
func gauge(pct float64, width int) string {
	if width < 3 {
		width = 3
	}
	p := math.Max(0, math.Min(pct, 100))
	fill := int(math.Round(p / 100 * float64(width)))
	st := okStyle
	switch {
	case pct >= 90:
		st = badStyle
	case pct >= 70:
		st = warnStyle
	}
	return st.Render(strings.Repeat("█", fill)) + dim.Render(strings.Repeat("░", width-fill))
}

// shareBar is a thin proportional bar for tables.
func shareBar(frac float64, width int, p string) string {
	n := int(math.Round(math.Max(0, math.Min(frac, 1)) * float64(width)))
	return providerStyle(p).Render(strings.Repeat("▇", n)) + strings.Repeat(" ", width-n)
}

func legend(order []string) string {
	var parts []string
	for _, p := range order {
		parts = append(parts, providerStyle(p).Render("■")+" "+p)
	}
	return strings.Join(parts, "   ")
}

func padRight(s string, w int) string {
	if d := w - lipgloss.Width(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}

func padLeft(s string, w int) string {
	if d := w - lipgloss.Width(s); d > 0 {
		return strings.Repeat(" ", d) + s
	}
	return s
}

// pulseAmount is a triangular 0→1→0 breath across pulseFrames.
func pulseAmount(phase int) float64 {
	if pulseFrames <= 1 {
		return 0
	}
	x := float64(phase%pulseFrames) / float64(pulseFrames)
	return 1 - math.Abs(2*x-1)
}

// brighten blends a hex colour toward white by f (0 keeps it unchanged).
func brighten(c lipgloss.Color, f float64) lipgloss.Color {
	r, g, b, ok := hexColor(string(c))
	if !ok || f <= 0 {
		return c
	}
	f = math.Min(f, 1)
	r = uint8(float64(r) + (255-float64(r))*f)
	g = uint8(float64(g) + (255-float64(g))*f)
	b = uint8(float64(b) + (255-float64(b))*f)
	return lipgloss.Color(fmt.Sprintf("#%02X%02X%02X", r, g, b))
}

func liveStyle(p string, phase int) lipgloss.Style {
	amount := pulseAmount(phase)
	return lipgloss.NewStyle().Foreground(brighten(providerColor(p), amount*0.65)).Bold(amount > 0.5)
}

func liveMarker(phase, colW int) string {
	frames := []string{"·", "•", "●", "•"}
	glyph := frames[(phase/2)%len(frames)]
	left := max(0, (colW-1)/2)
	s := strings.Repeat(" ", left) + glyph
	if pad := colW - left - 1; pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	st := lipgloss.NewStyle().Foreground(accent)
	if pulseAmount(phase) > 0.5 {
		st = st.Bold(true)
	}
	return st.Render(s)
}
