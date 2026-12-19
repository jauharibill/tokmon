// Package format renders numbers for humans.
package format

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// Tokens shortens a token count: 1234567 -> 1.23M.
func Tokens(n int64) string {
	f := float64(n)
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", f/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", f/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%.1fk", f/1e3)
	}
	return fmt.Sprint(n)
}

// USD renders a cost with precision that suits its size.
func USD(v float64) string {
	switch {
	case v == 0:
		return "$0"
	case v < 0.01:
		return fmt.Sprintf("$%.4f", v)
	case v < 100:
		return fmt.Sprintf("$%.2f", v)
	}
	return fmt.Sprintf("$%.0f", v)
}

// Cost renders "?" for unpriced events.
func Cost(v float64, priced bool) string {
	if !priced {
		return "?"
	}
	return USD(v)
}

// Speed renders output tokens per second ("42 t/s", "8.5 t/s", "1.2k t/s");
// "—" when the tool logged no duration.
func Speed(v float64) string {
	switch {
	case v <= 0:
		return "—"
	case v >= 1000:
		return Compact(v) + " t/s"
	case v >= 10:
		return fmt.Sprintf("%.0f t/s", v)
	}
	return fmt.Sprintf("%.1f t/s", v)
}

// Until renders a countdown like "2h13m" or "3d4h".
func Until(t, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := t.Sub(now)
	if d <= 0 {
		return "reset"
	}
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dm", int(d.Minutes())+1)
}

// Project shortens a cwd: /Users/x/work/app -> ~/work/app.
func Project(p string) string {
	if p == "" {
		return "-"
	}
	if h, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, h) {
		p = "~" + p[len(h):]
	}
	return p
}

// Trunc cuts s to n runes with an ellipsis.
func Trunc(s string, n int) string {
	r := []rune(s)
	if n <= 0 {
		return ""
	}
	if len(r) <= n {
		return s
	}
	if n == 1 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

// TruncLeft keeps the end of s (useful for paths).
func TruncLeft(s string, n int) string {
	r := []rune(s)
	if len(r) <= n || n <= 1 {
		return s
	}
	return "…" + string(r[len(r)-n+1:])
}

// Ago renders how long ago t was: "5m ago", "3d ago".
func Ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours())/24)
}

// Compact renders a number in at most ~4 characters: 12, 820, 1.5k, 16M, 2.1B.
func Compact(v float64) string {
	a := v
	if a < 0 {
		a = -a
	}
	unit := ""
	switch {
	case a >= 1e9:
		v, unit = v/1e9, "B"
	case a >= 1e6:
		v, unit = v/1e6, "M"
	case a >= 1e3:
		v, unit = v/1e3, "k"
	}
	return trimNum(v) + unit
}

// USDCompact renders money in at most ~5 characters: $115, $52, $9.9, $0.32.
func USDCompact(v float64) string {
	switch {
	case v == 0:
		return "$0"
	case v >= 1000:
		return "$" + Compact(v)
	case v < 1:
		return fmt.Sprintf("$%.2f", v)
	}
	return "$" + trimNum(v)
}

func trimNum(v float64) string {
	a := v
	if a < 0 {
		a = -a
	}
	switch {
	case a >= 100 || a == float64(int64(a)):
		return fmt.Sprintf("%.0f", v)
	case a >= 10:
		return fmt.Sprintf("%.0f", v)
	}
	s := fmt.Sprintf("%.1f", v)
	return strings.TrimSuffix(s, ".0")
}
