package tui

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"

	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/demo"
	"github.com/jauharibill/tokmon/internal/report"
	"github.com/jauharibill/tokmon/internal/update"
	"github.com/jauharibill/tokmon/internal/version"
)

// TestScreenshots renders README screenshots from made-up demo data:
//
//	TOKMON_SCREENSHOTS=docs/screenshots go test ./internal/tui -run Screenshots -count=1
func TestScreenshots(t *testing.T) {
	dir := os.Getenv("TOKMON_SCREENSHOTS")
	if dir == "" {
		t.Skip("set TOKMON_SCREENSHOTS=<dir>")
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join("..", "..", dir) // relative to the repo root
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	now := time.Now()
	if err := demo.WriteHome(home, now); err != nil {
		t.Fatal(err)
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)

	a := app.New(app.Options{NoCache: true})
	oldV := version.Version
	version.Version = "v0.10.1" // a release build, up to date (no network in tests)
	defer func() { version.Version = oldV }()
	nm := newModel(a)
	nm.upd.st = update.State{Latest: version.Version, CheckedAt: now}
	var m tea.Model = nm
	m, _ = m.Update(tea.WindowSizeMsg{Width: 150, Height: 44})
	m, _ = m.Update(refreshCmd(a)())
	key := func(k string) {
		switch k {
		case "down":
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
		case "enter":
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		case "esc":
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		case "left":
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyLeft})
		default:
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		}
	}
	shot := func(name string) {
		t.Helper()
		if err := savePNG(filepath.Join(dir, name+".png"), ansiImage(m.View())); err != nil {
			t.Fatal(err)
		}
	}
	shot("overview")
	key("2")
	for range 3 {
		key("down")
	}
	shot("calls")
	key("3")
	key("left")
	shot("charts")
	key("4")
	shot("breakdown")
	key("1")
	key("m")
	shot("menu")
	key("esc")

	ov := report.Build(a.Store.Events(), a.LimitsOffline(now), a.EnabledSources(), now, report.Options{Range: "30d"})
	img, err := report.PNG(ov)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "export-30d.png"), img, 0o644); err != nil {
		t.Fatal(err)
	}
}

func savePNG(p string, img image.Image) error {
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// ---- a small ANSI (SGR) terminal renderer ----

const (
	cellH    = 20
	fontSize = 14.5
	padPx    = 18
)

var (
	termBG = color.RGBA{0x16, 0x18, 0x1d, 255}
	termFG = color.RGBA{0xd4, 0xd6, 0xdb, 255}
)

func termFaces() (regular, bold font.Face) {
	mk := func(f *sfnt.Font) font.Face {
		fc, _ := opentype.NewFace(f, &opentype.FaceOptions{Size: fontSize, DPI: 72, Hinting: font.HintingFull})
		return fc
	}
	// Menlo (macOS) covers box drawing and geometric shapes; Go Mono is the fallback.
	if b, err := os.ReadFile("/System/Library/Fonts/Menlo.ttc"); err == nil {
		if col, err := opentype.ParseCollection(b); err == nil {
			for i := 0; i < col.NumFonts(); i++ {
				f, err := col.Font(i)
				if err != nil {
					continue
				}
				name, _ := f.Name(nil, sfnt.NameIDFull)
				switch name {
				case "Menlo Regular":
					regular = mk(f)
				case "Menlo Bold":
					bold = mk(f)
				}
			}
		}
	}
	if regular == nil || bold == nil {
		r, _ := opentype.Parse(gomono.TTF)
		b, _ := opentype.Parse(gomonobold.TTF)
		regular, bold = mk(r), mk(b)
	}
	return regular, bold
}

type cell struct {
	r          rune
	fg, bg     color.RGBA
	bold, hasB bool
}

func parseANSI(s string) [][]cell {
	var rows [][]cell
	fg, bg, bold, faint, hasBG := termFG, termBG, false, false, false
	for _, line := range strings.Split(s, "\n") {
		var row []cell
		rs := []rune(line)
		for i := 0; i < len(rs); i++ {
			if rs[i] == 0x1b && i+1 < len(rs) && rs[i+1] == '[' {
				j := i + 2
				for j < len(rs) && !(rs[j] >= '@' && rs[j] <= '~') {
					j++
				}
				if j < len(rs) && rs[j] == 'm' {
					fg, bg, bold, faint, hasBG = applySGR(string(rs[i+2:j]), fg, bg, bold, faint, hasBG)
				}
				i = j
				continue
			}
			c := fg
			if faint {
				c = mix(fg, termBG, 0.45)
			}
			row = append(row, cell{rs[i], c, bg, bold, hasBG})
		}
		rows = append(rows, row)
	}
	return rows
}

func applySGR(params string, fg, bg color.RGBA, bold, faint, hasBG bool) (color.RGBA, color.RGBA, bool, bool, bool) {
	if params == "" {
		params = "0"
	}
	p := strings.Split(params, ";")
	for i := 0; i < len(p); i++ {
		n, _ := strconv.Atoi(p[i])
		switch {
		case n == 0:
			fg, bg, bold, faint, hasBG = termFG, termBG, false, false, false
		case n == 1:
			bold = true
		case n == 2:
			faint = true
		case n == 22:
			bold, faint = false, false
		case n == 39:
			fg = termFG
		case n == 49:
			bg, hasBG = termBG, false
		case (n == 38 || n == 48) && i+1 < len(p):
			var c color.RGBA
			if p[i+1] == "2" && i+4 < len(p) {
				r, _ := strconv.Atoi(p[i+2])
				g, _ := strconv.Atoi(p[i+3])
				b, _ := strconv.Atoi(p[i+4])
				c = color.RGBA{uint8(r), uint8(g), uint8(b), 255}
				i += 4
			} else if p[i+1] == "5" && i+2 < len(p) {
				k, _ := strconv.Atoi(p[i+2])
				c = xterm256(k)
				i += 2
			}
			if n == 38 {
				fg = c
			} else {
				bg, hasBG = c, true
			}
		case n >= 30 && n <= 37:
			fg = xterm256(n - 30)
		case n >= 90 && n <= 97:
			fg = xterm256(n - 90 + 8)
		case n >= 40 && n <= 47:
			bg, hasBG = xterm256(n-40), true
		}
	}
	return fg, bg, bold, faint, hasBG
}

func xterm256(k int) color.RGBA {
	base := []color.RGBA{{0, 0, 0, 255}, {205, 49, 49, 255}, {13, 188, 121, 255}, {229, 229, 16, 255},
		{36, 114, 200, 255}, {188, 63, 188, 255}, {17, 168, 205, 255}, {229, 229, 229, 255},
		{102, 102, 102, 255}, {241, 76, 76, 255}, {35, 209, 139, 255}, {245, 245, 67, 255},
		{59, 142, 234, 255}, {214, 112, 214, 255}, {41, 184, 219, 255}, {255, 255, 255, 255}}
	switch {
	case k < 16:
		return base[k]
	case k < 232:
		k -= 16
		lv := func(v int) uint8 {
			if v == 0 {
				return 0
			}
			return uint8(55 + v*40)
		}
		return color.RGBA{lv(k / 36), lv(k / 6 % 6), lv(k % 6), 255}
	}
	g := uint8(8 + (k-232)*10)
	return color.RGBA{g, g, g, 255}
}

func mix(a, b color.RGBA, t float64) color.RGBA {
	f := func(x, y uint8) uint8 { return uint8(float64(x)*(1-t) + float64(y)*t) }
	return color.RGBA{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B), 255}
}

func ansiImage(s string) image.Image {
	regular, bold := termFaces()
	adv, _ := regular.GlyphAdvance('M')
	cw := adv.Ceil()
	rows := parseANSI(s)
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	img := image.NewRGBA(image.Rect(0, 0, cols*cw+2*padPx, len(rows)*cellH+2*padPx))
	draw.Draw(img, img.Bounds(), &image.Uniform{termBG}, image.Point{}, draw.Src)
	ascent := regular.Metrics().Ascent.Ceil()
	base := (cellH-regular.Metrics().Height.Ceil())/2 + ascent
	for y, row := range rows {
		for x, c := range row {
			x0, y0 := padPx+x*cw, padPx+y*cellH
			if c.hasB {
				draw.Draw(img, image.Rect(x0, y0, x0+cw, y0+cellH), &image.Uniform{c.bg}, image.Point{}, draw.Src)
			}
			if c.r == ' ' || drawBlock(img, c.r, x0, y0, cw, c.fg) {
				continue
			}
			f := regular
			if c.bold {
				f = bold
			}
			d := &font.Drawer{Dst: img, Src: &image.Uniform{c.fg}, Face: f, Dot: fixed.P(x0, y0+base)}
			d.DrawString(string(c.r))
		}
	}
	return img
}

// drawBlock paints box-drawing and block characters as exact cell shapes,
// so bars and borders join without gaps between rows.
func drawBlock(img *image.RGBA, r rune, x0, y0, w int, col color.RGBA) bool {
	fill := func(x1, y1, x2, y2 int) {
		draw.Draw(img, image.Rect(x1, y1, x2, y2), &image.Uniform{col}, image.Point{}, draw.Src)
	}
	cx, cy, h := x0+w/2, y0+cellH/2, cellH
	switch {
	case r == '█':
		fill(x0, y0, x0+w, y0+h)
	case r >= '▁' && r <= '▇':
		n := int(r-'▁') + 1
		fill(x0, y0+h-h*n/8, x0+w, y0+h)
	case r == '▀':
		fill(x0, y0, x0+w, y0+h/2)
	default:
		// up, down, left, right segments of light box-drawing lines.
		seg := map[rune][4]bool{
			'─': {false, false, true, true}, '│': {true, true, false, false},
			'┌': {false, true, false, true}, '┐': {false, true, true, false},
			'└': {true, false, false, true}, '┘': {true, false, true, false},
			'╭': {false, true, false, true}, '╮': {false, true, true, false},
			'╰': {true, false, false, true}, '╯': {true, false, true, false},
			'├': {true, true, false, true}, '┤': {true, true, true, false},
			'┬': {false, true, true, true}, '┴': {true, false, true, true}, '┼': {true, true, true, true},
		}
		if r == '┄' || r == '┈' {
			for x := x0; x < x0+w; x += 4 {
				fill(x, cy, min(x+2, x0+w), cy+1)
			}
			return true
		}
		s, ok := seg[r]
		if !ok {
			return false
		}
		if s[0] {
			fill(cx, y0, cx+1, cy+1)
		}
		if s[1] {
			fill(cx, cy, cx+1, y0+h)
		}
		if s[2] {
			fill(x0, cy, cx+1, cy+1)
		}
		if s[3] {
			fill(cx, cy, x0+w, cy+1)
		}
	}
	return true
}
