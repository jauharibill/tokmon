package tui

import (
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var partial = []rune{' ', '▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

// stackedBars renders columns of per-provider values as a vertical stacked
// bar chart. Returns `height` lines, each colW*len(cols)+gap*(len-1) wide.
func stackedBars(cols []map[string]float64, order []string, height, colW, gap int) []string {
	maxV := 0.0
	for _, c := range cols {
		t := 0.0
		for _, v := range c {
			t += v
		}
		maxV = math.Max(maxV, t)
	}
	lines := make([]strings.Builder, height)
	for ci, c := range cols {
		type seg struct {
			p    string
			from float64
			to   float64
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
		total := acc
		for row := 0; row < height; row++ {
			b := float64(height - 1 - row) // bottom index of this cell
			cell := strings.Repeat(" ", colW)
			switch {
			case total >= b+1:
				mid := b + 0.5
				p := ""
				for _, s := range segs {
					if mid >= s.from && mid < s.to {
						p = s.p
						break
					}
				}
				if p == "" && len(segs) > 0 {
					p = segs[len(segs)-1].p
				}
				cell = providerStyle(p).Render(strings.Repeat("█", colW))
			case total > b:
				frac := total - b
				idx := int(math.Round(frac * 8))
				if idx == 0 && total > 0 && b == 0 {
					idx = 1 // keep tiny non-zero values visible
				}
				if idx > 0 {
					p := segs[len(segs)-1].p
					cell = providerStyle(p).Render(strings.Repeat(string(partial[min(idx, 8)]), colW))
				}
			case b == 0 && total == 0 && c != nil:
				cell = dim.Render(strings.Repeat("·", colW))
			}
			lines[row].WriteString(cell)
			if ci < len(cols)-1 {
				lines[row].WriteString(strings.Repeat(" ", gap))
			}
		}
	}
	out := make([]string, height)
	for i := range lines {
		out[i] = lines[i].String()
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
