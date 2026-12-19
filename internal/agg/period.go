package agg

import (
	"fmt"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
)

// RangeNames are the ranges every view understands, in cycle order.
// "1h", "6h" and "24h" are rolling windows, not calendar days.
var RangeNames = []string{"1h", "6h", "24h", "7d", "30d", "90d", "all"}

// DefaultRange is the range used when none is given: the dashboard on
// start, `tokmon export` and the MCP tools.
const DefaultRange = "30d"

// RangeDays is the fixed day count of a range (0 for "all"; 1 for "24h",
// which is read as a rolling 24-hour window).
func RangeDays(name string) (int, bool) {
	switch name {
	case "24h":
		return 1, true
	case "7d":
		return 7, true
	case "30d":
		return 30, true
	case "90d":
		return 90, true
	case "all":
		return 0, true
	}
	return 0, false
}

// Period is the cost series for a range: one bar per minute or five minutes
// for the shortest windows, one per hour of the last 24 hours, one per day,
// or one per K days when the range has more days than maxBars.
type Period struct {
	Range    string        `json:"range"`
	Buckets  []Bucket      `json:"-"`
	Interval time.Duration `json:"interval"`
	K        int           `json:"days_per_bar"`
	Span     string        `json:"span"` // "last hour", "last 24 hours", "last 7 days", "all time, since 25 May 2026"
	Start    time.Time
	End      time.Time
}

// NewPeriod buckets evs for a range. first is the time of the earliest event
// overall (used by "all"); maxBars limits the bar count (<=0: unlimited).
func NewPeriod(rangeName string, evs []model.UsageEvent, first, now time.Time, maxBars int) Period {
	p := Period{Range: rangeName, Interval: 24 * time.Hour, K: 1, End: now}
	switch rangeName {
	case "1h":
		p.Interval, p.Span = time.Minute, "last hour"
		p.Buckets = Series(evs, now, p.Interval, 60)
	case "6h":
		p.Interval, p.Span = 5*time.Minute, "last 6 hours"
		p.Buckets = Series(evs, now, p.Interval, 72)
	case "24h", "today": // "today" is the old name of this range
		p.Interval, p.Span = time.Hour, "last 24 hours"
		p.Buckets = Series(evs, now, p.Interval, 24)
	default:
		n, _ := RangeDays(rangeName)
		if n == 0 {
			n = 7
			if !first.IsZero() {
				n = DaysBetween(first.Local(), now) + 1
			}
		}
		if maxBars > 0 && n > maxBars {
			p.K = (n + maxBars - 1) / maxBars
		}
		p.Buckets = Merge(Series(evs, now, p.Interval, n), p.K)
		if rangeName == "all" {
			p.Span = "all time, since " + DayStart(now).AddDate(0, 0, -(n-1)).Format("02 Jan 2006")
		} else {
			p.Span = fmt.Sprintf("last %d days", n)
		}
	}
	if len(p.Buckets) > 0 {
		p.Start = p.Buckets[0].Start
	}
	return p
}

// Unit is "minute", "5 minutes", "hour", "day" or "N days".
func (p Period) Unit() string {
	switch {
	case p.Interval > 0 && p.Interval < 24*time.Hour:
		if p.Interval == time.Hour {
			return "hour"
		}
		if p.Interval%time.Minute == 0 {
			n := int(p.Interval / time.Minute)
			if n == 1 {
				return "minute"
			}
			return fmt.Sprintf("%d minutes", n)
		}
		return p.Interval.String()
	case p.K == 1:
		return "day"
	}
	return fmt.Sprintf("%d days", p.K)
}

// Label names bucket i ("15:00", "07 Dec", "07 Dec–09 Dec").
func (p Period) Label(i int) string {
	b := p.Buckets[i]
	switch {
	case p.Interval > 0 && p.Interval < 24*time.Hour:
		return b.Start.Local().Format("15:04")
	case p.K > 1:
		return b.Start.Format("02 Jan") + "–" + b.End.AddDate(0, 0, -1).Format("02 Jan")
	}
	return b.Start.Format("02 Jan")
}

// TotalCost sums every bucket.
func (p Period) TotalCost() float64 {
	t := 0.0
	for _, b := range p.Buckets {
		t += b.TotalCost
	}
	return t
}

// Peak is the index of the costliest bucket (-1 when all are zero).
func (p Period) Peak() int {
	peak := -1
	for i, b := range p.Buckets {
		if b.TotalCost > 0 && (peak < 0 || b.TotalCost > p.Buckets[peak].TotalCost) {
			peak = i
		}
	}
	return peak
}

// NormalizeRange maps user input ("7", "7 days", "week") to a range name.
func NormalizeRange(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "":
		return DefaultRange, nil
	case "1", "1h", "hour":
		return "1h", nil
	case "6", "6h", "6hours":
		return "6h", nil
	case "7", "7d", "week", "7days":
		return "7d", nil
	case "1d", "day", "24h", "today":
		return "24h", nil
	case "30", "month", "30days":
		return "30d", nil
	case "90", "90days":
		return "90d", nil
	}
	if _, ok := RangeDays(s); ok {
		return s, nil
	}
	return "", fmt.Errorf("unknown range %q (use 1h, 6h, 24h, 7d, 30d, 90d or all)", s)
}
