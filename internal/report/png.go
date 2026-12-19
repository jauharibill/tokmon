package report

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"github.com/jauharibill/tokmon/internal/format"
	"github.com/jauharibill/tokmon/internal/model"
)

var (
	bgCol     = hex("#15171C")
	panelCol  = hex("#1D2027")
	fgCol     = hex("#E8E9EC")
	dimCol    = hex("#8C919B")
	gridCol   = hex("#2C3038")
	accentCol = hex("#D97757")
	okCol     = hex("#4CAF7A")
	warnCol   = hex("#E0A030")
	badCol    = hex("#E05555")

	providerCols = map[string]color.RGBA{
		"claude-code": hex("#D97757"),
		"codex":       hex("#10A37F"),
		"opencode":    hex("#4F8EF7"),
		"pi":          hex("#B07CF0"),
		"omp":         hex("#3CC6C6"),
		"copilot":     hex("#E86A9A"),
		"hermes":      hex("#E8C547"),
		"kilocode":    hex("#F2A33C"),
		"cline":       hex("#5BC0EB"),
		"qwen":        hex("#9B8CFF"),
		"deepseek":    hex("#5A7DFF"),
	}
	fallbackCols = []color.RGBA{hex("#B07CF0"), hex("#E0A030"), hex("#3CC6C6"), hex("#E86A9A")}
)

func hex(s string) color.RGBA {
	var r, g, b uint8
	fmt.Sscanf(strings.TrimPrefix(s, "#"), "%02x%02x%02x", &r, &g, &b)
	return color.RGBA{r, g, b, 255}
}

func provColor(p string, i int) color.RGBA {
	if c, ok := providerCols[p]; ok {
		return c
	}
	return fallbackCols[i%len(fallbackCols)]
}

type fonts struct{ regular, bold *opentype.Font }

var (
	fontOnce sync.Once
	fontSet  fonts
	faceMu   sync.Mutex
	faces    = map[string]font.Face{}
)

func face(bold bool, size float64) font.Face {
	fontOnce.Do(func() {
		fontSet.regular, _ = opentype.Parse(goregular.TTF)
		fontSet.bold, _ = opentype.Parse(gobold.TTF)
	})
	key := fmt.Sprintf("%v-%.1f", bold, size)
	faceMu.Lock()
	defer faceMu.Unlock()
	if f, ok := faces[key]; ok {
		return f
	}
	f := fontSet.regular
	if bold {
		f = fontSet.bold
	}
	fc, _ := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	faces[key] = fc
	return fc
}

type canvas struct{ img *image.RGBA }

func (c canvas) rect(x0, y0, x1, y1 int, col color.Color) {
	draw.Draw(c.img, image.Rect(x0, y0, x1, y1), &image.Uniform{col}, image.Point{}, draw.Src)
}

// text draws s with its baseline at y; align is 'l', 'r' or 'c'. Returns the width.
func (c canvas) text(s string, x, y int, f font.Face, col color.Color, align byte) int {
	d := &font.Drawer{Dst: c.img, Src: &image.Uniform{col}, Face: f}
	w := d.MeasureString(s).Round()
	switch align {
	case 'r':
		x -= w
	case 'c':
		x -= w / 2
	}
	d.Dot = fixed.P(x, y)
	d.DrawString(s)
	return w
}

func textW(s string, f font.Face) int { return font.MeasureString(f, s).Round() }

// fit trims s with "…" until it is at most w pixels wide.
func fit(s string, w int, f font.Face) string {
	if textW(s, f) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 1 && textW(string(r)+"…", f) > w {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

// niceStep picks a round tick step so that div steps cover top.
func niceStep(top float64, div int) float64 {
	if top <= 0 {
		return 1
	}
	raw := top / float64(div)
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, m := range []float64{1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10} {
		if m*mag >= raw {
			return m * mag
		}
	}
	return 10 * mag
}

// limitH is the height of one limit row: title, bar, "% used" line.
const limitH = 62

// PNG renders the overview as a dashboard image (1200 px wide).
func PNG(ov Overview) ([]byte, error) {
	const W, pad = 1200, 32
	H := 1500 + limitH*len(ov.Limits) + 42*len(ov.Providers)
	c := canvas{image.NewRGBA(image.Rect(0, 0, W, H))}
	c.rect(0, 0, W, H, bgCol)

	h1, h2, body, small := face(true, 30), face(true, 18), face(false, 16), face(false, 13)
	_ = h2
	bodyB := face(true, 16)

	// Header.
	scope := "All providers"
	if ov.Provider != "" {
		scope = ov.Provider
	}
	c.text("tokmon", pad, 52, h1, accentCol, 'l')
	c.text("AI usage overview", pad+textW("tokmon", h1)+14, 52, face(false, 24), fgCol, 'l')
	c.text(fmt.Sprintf("%s · %s · %s → %s", scope, ov.Span, ov.Start.Local().Format("02 Jan 2006"),
		ov.End.Local().Format("02 Jan 2006 15:04")), pad, 80, body, dimCol, 'l')
	c.text("generated "+ov.GeneratedAt.Local().Format("02 Jan 2006 15:04"), W-pad, 52, small, dimCol, 'r')

	// KPI cards.
	t := ov.Totals
	kpis := []struct{ label, value, sub string }{
		{"Cost (USD)", format.USD(t.CostUSD), "API-equivalent, list price"},
		{"Calls", fmt.Sprintf("%d", t.Calls), fmt.Sprintf("%d unpriced", t.Unpriced)},
		{"Tokens", format.Tokens(t.Tokens), "in " + format.Tokens(t.Input) + " · out " + format.Tokens(t.Output)},
		{"Cache hit", fmt.Sprintf("%.0f%%", t.CacheHitPct), "read " + format.Tokens(t.CacheRead) + " · write " + format.Tokens(t.CacheWrite)},
	}
	cw := (W - 2*pad - 3*16) / 4
	for i, k := range kpis {
		x := pad + i*(cw+16)
		c.rect(x, 100, x+cw, 186, panelCol)
		c.text(k.label, x+16, 126, small, dimCol, 'l')
		c.text(k.value, x+16, 160, face(true, 28), fgCol, 'l')
		c.text(fit(k.sub, cw-32, small), x+16, 178, small, dimCol, 'l')
	}

	// Stacked cost chart, then tokens (shows unpriced usage too).
	order := make([]string, 0, len(ov.Providers))
	for _, p := range ov.Providers {
		order = append(order, p.Name)
	}
	unit := ov.Series.Unit
	xcap := "X: date"
	if unit == "hour" {
		xcap = "X: hour of day (local time)"
	}
	chartTop := 228
	c.chartTitle("Cost per "+unit, "Y: USD per "+unit+" · "+xcap, order, pad, W-pad, chartTop, true)
	c.drawSeries(ov.Series.Points, order, seriesSpec{
		value: func(p PointOut, prov string) float64 { return p.ByProvider[prov].CostUSD },
		total: func(p PointOut) float64 { return p.CostUSD },
		yfmt:  format.USDCompact,
		peak:  func(p PointOut) string { return format.USD(p.CostUSD) },
	}, pad, chartTop+16, W-pad, chartTop+300)
	tokTop := chartTop + 330
	c.chartTitle("Tokens per "+unit, "Y: tokens (input + cache + output) · "+xcap+" · includes unpriced models", order, pad, W-pad, tokTop, false)
	c.drawSeries(ov.Series.Points, order, seriesSpec{
		value: func(p PointOut, prov string) float64 { return float64(p.ByProvider[prov].Tokens) },
		total: func(p PointOut) float64 { return float64(p.Tokens) },
		yfmt:  func(v float64) string { return strings.Replace(format.Tokens(int64(v)), ".00", "", 1) },
		peak:  func(p PointOut) string { return format.Tokens(p.Tokens) },
	}, pad, tokTop+16, W-pad, tokTop+190)

	// Providers (left) and limits (right).
	sec := tokTop + 236
	half := (W - 2*pad - 24) / 2
	c.text("By provider", pad, sec, h2, fgCol, 'l')
	y := sec + 30
	for i, p := range ov.Providers {
		share := 0.0
		if t.CostUSD > 0 {
			share = p.CostUSD / t.CostUSD
		}
		col := provColor(p.Name, i)
		c.rect(pad, y-12, pad+12, y, col)
		c.text(p.Name, pad+20, y, bodyB, fgCol, 'l')
		c.text(fmt.Sprintf("%s · %d calls · %s tokens", costText(p.TotalsOut), p.Calls, format.Tokens(p.Tokens)),
			pad+half, y, body, fgCol, 'r')
		y += 10
		c.rect(pad, y, pad+half, y+8, gridCol)
		c.rect(pad, y, pad+int(float64(half)*share), y+8, col)
		y += 32
	}
	if len(ov.Providers) == 0 {
		c.text("no usage in this range", pad, y, body, dimCol, 'l')
	}

	rx := pad + half + 24
	c.text("Limits", rx, sec, h2, fgCol, 'l')
	y = sec + 30
	for _, l := range ov.Limits {
		c.drawLimit(l, ov.GeneratedAt, rx, y, half)
		y += limitH
	}
	if len(ov.Limits) == 0 {
		c.text("no limit data", rx, y, body, dimCol, 'l')
	}

	// Top models.
	my := max(sec+30+len(ov.Providers)*42, sec+30+len(ov.Limits)*limitH) + 16
	c.text("Top models", pad, my, h2, fgCol, 'l')
	my += 28
	for i, g := range ov.Models {
		if i == 6 {
			break
		}
		c.text(fit(g.Name, W-2*pad-360, body), pad, my, body, fgCol, 'l')
		c.text(fmt.Sprintf("%s · %d calls · %s tokens", costText(g.TotalsOut), g.Calls, format.Tokens(g.Tokens)),
			W-pad, my, body, dimCol, 'r')
		my += 24
	}

	// Footer, right under the content; the canvas is cropped there.
	H = my + 24 + 44
	foot := ov.CostBasis + "."
	if len(ov.Unpriced) > 0 {
		var ms []string
		for _, u := range ov.Unpriced {
			ms = append(ms, u.Model)
		}
		sort.Strings(ms)
		foot += "  Unpriced: " + strings.Join(ms, ", ") + "."
	}
	c.rect(0, H-44, W, H, panelCol)
	c.text(fit(foot, W-2*pad, small), pad, H-18, small, dimCol, 'l')

	var buf bytes.Buffer
	if err := png.Encode(&buf, c.img.SubImage(image.Rect(0, 0, W, H))); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type seriesSpec struct {
	value func(p PointOut, prov string) float64
	total func(p PointOut) float64
	yfmt  func(float64) string
	peak  func(p PointOut) string
}

func (c canvas) drawSeries(pts []PointOut, order []string, sp seriesSpec, x0, y0, x1, y1 int) {
	small := face(false, 13)
	axisW := 64
	px0, px1, py0, py1 := x0+axisW, x1, y0+20, y1-28 // plot area
	top := 0.0
	for _, p := range pts {
		top = max(top, sp.total(p))
	}
	div := 4
	if py1-py0 < 160 {
		div = 2
	}
	step := niceStep(top, div)
	ymax := step * float64(div)
	yOf := func(v float64) int { return py1 - int(v/ymax*float64(py1-py0)+0.5) }

	for i := 0; i <= div; i++ {
		v := step * float64(i)
		y := yOf(v)
		col := gridCol
		if i == 0 {
			col = dimCol
		}
		c.rect(px0, y, px1, y+1, col)
		c.text(sp.yfmt(v), px0-8, y+5, small, dimCol, 'r')
	}
	if len(pts) == 0 {
		return
	}
	slot := float64(px1-px0) / float64(len(pts))
	barW := max(2, int(slot*0.7))
	showVals := slot >= 46
	every := max(1, int(math.Ceil(64/slot)))
	pk := -1
	for i, p := range pts {
		cx := px0 + int(slot*(float64(i)+0.5))
		y := py1
		for j, prov := range order {
			v := sp.value(p, prov)
			if v <= 0 {
				continue
			}
			h := int(v/ymax*float64(py1-py0) + 0.5)
			c.rect(cx-barW/2, y-h, cx+barW/2+barW%2, y, provColor(prov, j))
			y -= h
		}
		if t := sp.total(p); t > 0 {
			if showVals {
				c.text(sp.yfmt(t), cx, y-5, small, fgCol, 'c')
			}
			if pk < 0 || t > sp.total(pts[pk]) {
				pk = i
			}
		}
		if (len(pts)-1-i)%every == 0 {
			c.text(shortLabel(p.Label), cx, py1+18, small, dimCol, 'c')
		}
	}
	if pk >= 0 && !showVals {
		c.text("peak "+pts[pk].Label+" "+sp.peak(pts[pk]), px1, py0-4, small, fgCol, 'r')
	}
}

func (c canvas) chartTitle(title, caption string, order []string, x0, x1, y int, legend bool) {
	h2, small := face(true, 18), face(false, 13)
	c.text(title, x0, y, h2, fgCol, 'l')
	c.text(caption, x0+textW(title, h2)+14, y, small, dimCol, 'l')
	if !legend {
		return
	}
	lx := x1
	for i := len(order) - 1; i >= 0; i-- {
		w := c.text(order[i], lx, y, small, fgCol, 'r')
		lx -= w + 6
		c.rect(lx-12, y-11, lx, y+1, provColor(order[i], i))
		lx -= 24
	}
}

func shortLabel(s string) string {
	if i := strings.Index(s, "–"); i > 0 {
		return s[:i]
	}
	return s
}

func peak(pts []PointOut) int {
	pk := -1
	for i, p := range pts {
		if p.CostUSD > 0 && (pk < 0 || p.CostUSD > pts[pk].CostUSD) {
			pk = i
		}
	}
	return pk
}

func (c canvas) drawLimit(l LimitOut, now time.Time, x, y, w int) {
	body, bodyB, small := face(false, 16), face(true, 16), face(false, 13)
	c.text(model.WhoName(l.Provider, l.Account)+" "+l.Window, x, y, bodyB, fgCol, 'l')
	src := l.Source
	if l.AsOf != nil && now.Sub(*l.AsOf) > 2*time.Minute {
		src += ", as of " + l.AsOf.Local().Format("15:04")
	}
	right := src
	if l.ResetsAt != nil {
		right = "resets in " + format.Until(*l.ResetsAt, now) + " · " + src
	}
	c.text(right, x+w, y, small, dimCol, 'r')
	y += 10
	c.rect(x, y, x+w, y+10, gridCol)
	if l.UsedPct == nil {
		note := "usage % unknown"
		if l.Note != "" {
			note = l.Note
		}
		c.text(fit(note, w, small), x, y+26, small, dimCol, 'l')
		return
	}
	pct := math.Min(100, math.Max(0, *l.UsedPct))
	col := okCol
	switch {
	case pct >= 90:
		col = badCol
	case pct >= 70:
		col = warnCol
	}
	c.rect(x, y, x+int(float64(w)*pct/100), y+10, col)
	c.text(fmt.Sprintf("%.0f%% used", pct), x, y+26, body, fgCol, 'l')
}
