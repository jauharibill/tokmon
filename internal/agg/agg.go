// Package agg summarises usage events for display.
package agg

import (
	"sort"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
)

// Totals is a usage sum over some set of events.
type Totals struct {
	Calls        int
	In           int64
	CacheRead    int64
	CacheWrite   int64
	Out          int64
	Cost         float64
	UnpricedCall int
}

func (t *Totals) Add(e model.UsageEvent) {
	t.Calls++
	t.In += e.In
	t.CacheRead += e.CacheRead
	t.CacheWrite += e.CacheWrite + e.CacheWrite1h
	t.Out += e.Out
	if e.Priced {
		t.Cost += e.CostUSD
	} else {
		t.UnpricedCall++
	}
}

// Tokens is every token counted in the totals.
func (t Totals) Tokens() int64 { return t.In + t.CacheRead + t.CacheWrite + t.Out }

// CacheHit is the share of prompt tokens served from cache.
func (t Totals) CacheHit() float64 {
	in := t.In + t.CacheRead + t.CacheWrite
	if in == 0 {
		return 0
	}
	return float64(t.CacheRead) / float64(in)
}

// Filter keeps events at/after since matching provider ("" = all).
func Filter(evs []model.UsageEvent, since time.Time, provider string) []model.UsageEvent {
	i := sort.Search(len(evs), func(i int) bool { return !evs[i].Time.Before(since) })
	if provider == "" {
		return evs[i:]
	}
	var out []model.UsageEvent
	for _, e := range evs[i:] {
		if e.Provider == provider {
			out = append(out, e)
		}
	}
	return out
}

// Sum totals a slice.
func Sum(evs []model.UsageEvent) Totals {
	var t Totals
	for _, e := range evs {
		t.Add(e)
	}
	return t
}

// Group is a named Totals row.
type Group struct {
	Key string
	Totals
}

// By groups events by a key function, sorted by cost then tokens.
func By(evs []model.UsageEvent, key func(model.UsageEvent) string) []Group {
	m := map[string]*Totals{}
	for _, e := range evs {
		k := key(e)
		if m[k] == nil {
			m[k] = &Totals{}
		}
		m[k].Add(e)
	}
	out := make([]Group, 0, len(m))
	for k, t := range m {
		out = append(out, Group{k, *t})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cost != out[j].Cost {
			return out[i].Cost > out[j].Cost
		}
		return out[i].Tokens() > out[j].Tokens()
	})
	return out
}

// Bucket is one time slot of a series, split per provider.
type Bucket struct {
	Start      time.Time
	End        time.Time // exclusive
	Cost       map[string]float64
	Tokens     map[string]int64
	TotalCost  float64
	TotalToken int64
	Calls      map[string]int
	TotalCalls int
}

// Series buckets events into n slots of size step ending at the slot
// containing now (local time, slots aligned to step boundaries; days align
// to local midnight).
func Series(evs []model.UsageEvent, now time.Time, step time.Duration, n int) []Bucket {
	end := align(now, step).Add(step)
	start := end.Add(-time.Duration(n) * step)
	if step == 24*time.Hour {
		start = dayStart(now).AddDate(0, 0, -(n - 1))
	}
	bs := make([]Bucket, n)
	for i := range bs {
		bs[i].Start = slotStart(start, step, i)
		bs[i].End = slotStart(start, step, i+1)
		bs[i].Cost = map[string]float64{}
		bs[i].Tokens = map[string]int64{}
		bs[i].Calls = map[string]int{}
	}
	for _, e := range Filter(evs, start, "") {
		var i int
		if step == 24*time.Hour {
			i = daysBetween(start, e.Time)
		} else {
			i = int(e.Time.Sub(start) / step)
		}
		if i < 0 || i >= n {
			continue
		}
		b := &bs[i]
		if e.Priced {
			b.Cost[e.Provider] += e.CostUSD
			b.TotalCost += e.CostUSD
		}
		tk := e.TotalTokens()
		b.Tokens[e.Provider] += tk
		b.TotalToken += tk
		b.Calls[e.Provider]++
		b.TotalCalls++
	}
	return bs
}

func align(t time.Time, step time.Duration) time.Time {
	if step == 24*time.Hour {
		return dayStart(t)
	}
	return t.Truncate(step)
}

func slotStart(start time.Time, step time.Duration, i int) time.Time {
	if step == 24*time.Hour {
		return start.AddDate(0, 0, i)
	}
	return start.Add(time.Duration(i) * step)
}

func dayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

func daysBetween(start, t time.Time) int {
	t = t.In(start.Location())
	d0 := dayStart(start)
	d1 := dayStart(t)
	n := 0
	for d0.Before(d1) && n < 10000 {
		d0 = d0.AddDate(0, 0, 1)
		n++
	}
	return n
}

// DayStart is local midnight of t.
func DayStart(t time.Time) time.Time { return dayStart(t) }

// MonthStart is local 1st of the month of t.
func MonthStart(t time.Time) time.Time {
	y, m, _ := t.Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, t.Location())
}

// Providers lists providers present in events, sorted.
func Providers(evs []model.UsageEvent) []string {
	m := map[string]bool{}
	for _, e := range evs {
		m[e.Provider] = true
	}
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// UnpricedModels lists model ids that had no price.
func UnpricedModels(evs []model.UsageEvent) map[string]int {
	m := map[string]int{}
	for _, e := range evs {
		if !e.Priced {
			m[e.Provider+" "+e.Model]++
		}
	}
	return m
}

// Merge groups k consecutive buckets into one, aligned so the newest group
// ends at the newest bucket (the oldest group may be partial).
func Merge(bs []Bucket, k int) []Bucket {
	if k <= 1 || len(bs) == 0 {
		return bs
	}
	n := (len(bs) + k - 1) / k
	out := make([]Bucket, n)
	for i := range out {
		out[i] = Bucket{Cost: map[string]float64{}, Tokens: map[string]int64{}, Calls: map[string]int{}}
	}
	for j, b := range bs {
		o := &out[n-1-(len(bs)-1-j)/k]
		if o.Start.IsZero() || b.Start.Before(o.Start) {
			o.Start = b.Start
		}
		if b.End.After(o.End) {
			o.End = b.End
		}
		for p, v := range b.Cost {
			o.Cost[p] += v
		}
		for p, v := range b.Tokens {
			o.Tokens[p] += v
		}
		for p, v := range b.Calls {
			o.Calls[p] += v
		}
		o.TotalCost += b.TotalCost
		o.TotalToken += b.TotalToken
		o.TotalCalls += b.TotalCalls
	}
	return out
}

// DaysBetween counts calendar days from a to b (local dates of each).
func DaysBetween(a, b time.Time) int { return daysBetween(a, b) }
