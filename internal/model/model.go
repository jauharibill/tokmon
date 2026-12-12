// Package model holds the provider-neutral types every source produces.
package model

import "time"

// UsageEvent is one billed model call, normalised across providers.
//
// Token fields are disjoint so cost = sum(field * price):
//   - In          uncached input tokens
//   - CacheRead   input tokens served from cache
//   - CacheWrite  input tokens written to cache (5-minute TTL or provider default)
//   - CacheWrite1h input tokens written to a 1-hour cache (Claude only)
//   - Out         output tokens, reasoning/thinking INCLUDED
//   - Reasoning   informational subset of Out, never priced separately
type UsageEvent struct {
	ID           string // dedupe key, unique per provider call
	Time         time.Time
	Provider     string // claude-code, codex, opencode, pi, omp, copilot
	Model        string
	Session      string
	Project      string
	In           int64
	CacheRead    int64
	CacheWrite   int64
	CacheWrite1h int64
	Out          int64
	Reasoning    int64
	Fast         bool    // Claude fast mode (priced at 2x)
	Advisor      bool    // Claude advisor-tool sub-call, billed on top of the main call
	CostUSD      float64 // API-equivalent cost; valid only when Priced
	Priced       bool    // false when the model is missing from the price table
	ReportedCost float64 // cost the tool itself logged, if any (opencode)
}

// TotalTokens is every token the call touched.
func (e UsageEvent) TotalTokens() int64 {
	return e.In + e.CacheRead + e.CacheWrite + e.CacheWrite1h + e.Out
}

// InputTokens is all prompt-side tokens, cached or not.
func (e UsageEvent) InputTokens() int64 {
	return e.In + e.CacheRead + e.CacheWrite + e.CacheWrite1h
}

// LimitStatus is one usage-limit window of one provider.
type LimitStatus struct {
	Provider string
	Window   string // "5h", "weekly", ...
	UsedPct  float64
	HasPct   bool // false when only usage (no percentage) is known
	ResetsAt time.Time
	Source   string // "exact" or "estimate"
	Plan     string
	Note     string
	Updated  time.Time
}

// AsOf adjusts a recorded window for the current time. Once a window has
// passed its reset, the logged percentage is stale and the real usage is
// unknown (not 0%): no new observation has been written since.
func (l LimitStatus) AsOf(now time.Time) LimitStatus {
	if l.HasPct && !l.ResetsAt.IsZero() && !now.Before(l.ResetsAt) {
		l.HasPct = false
		l.UsedPct = 0
		l.Note = "no data since " + l.Updated.Local().Format("2006-01-02 15:04") + " (window has reset)"
		l.ResetsAt = time.Time{}
	}
	return l
}
