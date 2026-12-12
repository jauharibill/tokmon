package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jauharibill/tokmon/internal/limits"
	"github.com/jauharibill/tokmon/internal/model"
)

func TestParseSources(t *testing.T) {
	got, err := ParseSources("claude, oc,codex")
	if err != nil || !slices.Equal(got, []string{"claude-code", "opencode", "codex"}) {
		t.Fatalf("got %v %v", got, err)
	}
	if _, err := ParseSources("gemini"); err == nil {
		t.Fatal("want error for unknown source")
	}
	a := &App{Opts: Options{Sources: []string{"opencode"}}}
	if off := a.disabledList(); !slices.Equal(off, []string{"claude-code", "codex", "pi", "omp", "copilot"}) {
		t.Fatalf("disabledList %v", off)
	}
	// pi and omp are their own sources, and their spellings normalise.
	if got, err := ParseSources("pi,omp,copilot,all"); err != nil || !slices.Contains(got, "pi") || !slices.Contains(got, "omp") || !slices.Contains(got, "copilot") {
		t.Fatalf("pi/omp/copilot: %v %v", got, err)
	}
}

func TestOAuthCallRateAndBackoff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	calls := 0
	var next limits.OAuthResult
	fetchOAuth = func(context.Context) limits.OAuthResult { calls++; return next }
	defer func() { fetchOAuth = limits.ClaudeOAuth }()

	a := &App{Opts: Options{ClaudeOAuth: true}}
	ok := []model.LimitStatus{{Provider: "claude-code", Window: "5h", UsedPct: 80, HasPct: true, Source: "exact"}}
	t0 := time.Date(2026, 12, 12, 8, 0, 0, 0, time.Local)

	next = limits.OAuthResult{Limits: ok}
	if l, err := a.claudeExact(context.Background(), t0); err != nil || len(l) != 1 || calls != 1 {
		t.Fatalf("first: %v %v calls=%d", l, err, calls)
	}
	// Within the 5-minute interval: served from the shared cache. A second
	// process (fresh App) shares it too.
	for _, x := range []*App{a, {Opts: Options{ClaudeOAuth: true}}} {
		if l, _ := x.claudeExact(context.Background(), t0.Add(4*time.Minute)); len(l) != 1 || calls != 1 {
			t.Fatalf("cached: calls=%d", calls)
		}
	}
	// After the interval a 429 keeps the last values and backs off.
	next = limits.OAuthResult{Err: errors.New("usage endpoint: HTTP 429"), Status: 429, RetryAfter: 10 * time.Minute}
	l, err := a.claudeExact(context.Background(), t0.Add(6*time.Minute))
	if err == nil || len(l) != 1 || l[0].UsedPct != 80 || calls != 2 {
		t.Fatalf("429: %v %v calls=%d", l, err, calls)
	}
	// No call during the backoff, even long after the normal interval.
	if _, err := a.claudeExact(context.Background(), t0.Add(15*time.Minute)); err == nil || calls != 2 {
		t.Fatalf("backoff not respected: calls=%d", calls)
	}
	// After Retry-After it calls again; success clears the failure.
	next = limits.OAuthResult{Limits: ok}
	if _, err := a.claudeExact(context.Background(), t0.Add(17*time.Minute)); err != nil || calls != 3 {
		t.Fatalf("after backoff: %v calls=%d", err, calls)
	}
	if sh := loadShared(); sh.Fails != 0 || !sh.NextTry.IsZero() {
		t.Fatalf("failure state not cleared: %+v", sh)
	}
}

func TestBackoff(t *testing.T) {
	want := []time.Duration{2, 4, 8, 16, 30, 30}
	for i, w := range want {
		if got := backoff(i+1, 0); got != w*time.Minute {
			t.Fatalf("backoff(%d) = %v, want %v", i+1, got, w*time.Minute)
		}
	}
	if got := backoff(1, 20*time.Second); got != time.Minute {
		t.Fatalf("short Retry-After not raised to 1m: %v", got)
	}
}
