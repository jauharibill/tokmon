package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jauharibill/tokmon/internal/accounts"
	"github.com/jauharibill/tokmon/internal/limits"
	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/store"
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
	if off := a.disabledList(); !slices.Equal(off, []string{"claude-code", "codex", "pi", "omp", "copilot", "hermes", "kilocode", "cline", "qwen", "deepseek"}) {
		t.Fatalf("disabledList %v", off)
	}
	// pi and omp are their own sources, and their spellings normalise.
	if got, err := ParseSources("pi,omp,copilot,all"); err != nil || !slices.Contains(got, "pi") || !slices.Contains(got, "omp") || !slices.Contains(got, "copilot") {
		t.Fatalf("pi/omp/copilot: %v %v", got, err)
	}
}

var mainClaude = accounts.Account{Provider: accounts.Claude, Name: accounts.Main}

func TestOAuthCallRateAndBackoff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	calls := 0
	var next limits.OAuthResult
	fetchClaude = func(context.Context, string, accounts.Account) limits.OAuthResult { calls++; return next }
	defer func() { fetchClaude = limits.ClaudeOAuthFor }()

	a := &App{Opts: Options{ClaudeOAuth: true}}
	ok := []model.LimitStatus{{Provider: "claude-code", Window: "5h", UsedPct: 80, HasPct: true, Source: "exact"}}
	t0 := time.Date(2026, 12, 12, 8, 0, 0, 0, time.Local)

	next = limits.OAuthResult{Limits: ok}
	if l, err := a.exact(context.Background(), t0, mainClaude); err != nil || len(l) != 1 || calls != 1 {
		t.Fatalf("first: %v %v calls=%d", l, err, calls)
	}
	// Within the 5-minute interval: served from the shared cache. A second
	// process (fresh App) shares it too.
	for _, x := range []*App{a, {Opts: Options{ClaudeOAuth: true}}} {
		if l, _ := x.exact(context.Background(), t0.Add(4*time.Minute), mainClaude); len(l) != 1 || calls != 1 {
			t.Fatalf("cached: calls=%d", calls)
		}
	}
	// After the interval a 429 keeps the last values and backs off.
	next = limits.OAuthResult{Err: errors.New("usage endpoint: HTTP 429"), Status: 429, RetryAfter: 10 * time.Minute}
	l, err := a.exact(context.Background(), t0.Add(6*time.Minute), mainClaude)
	if err == nil || len(l) != 1 || l[0].UsedPct != 80 || calls != 2 {
		t.Fatalf("429: %v %v calls=%d", l, err, calls)
	}
	// No call during the backoff, even long after the normal interval.
	if _, err := a.exact(context.Background(), t0.Add(15*time.Minute), mainClaude); err == nil || calls != 2 {
		t.Fatalf("backoff not respected: calls=%d", calls)
	}
	// After Retry-After it calls again; success clears the failure.
	next = limits.OAuthResult{Limits: ok}
	if _, err := a.exact(context.Background(), t0.Add(17*time.Minute), mainClaude); err != nil || calls != 3 {
		t.Fatalf("after backoff: %v calls=%d", err, calls)
	}
	if sh := loadShared(mainClaude); sh.Fails != 0 || !sh.NextTry.IsZero() {
		t.Fatalf("failure state not cleared: %+v", sh)
	}
}

// writeAswap writes an aswap config with a Claude and a Codex profile.
func writeAswap(t *testing.T, home string) {
	t.Helper()
	cfg := `{"profiles":[{"name":"main"},
	 {"name":"work","dir":"` + filepath.Join(home, ".aswap/profiles/work") + `"},
	 {"name":"cx2","provider":"codex","dir":"` + filepath.Join(home, ".aswap/codex/cx2") + `"},
	 {"name":"oc","provider":"opencode","integration":"opencode","credential":"x"}]}`
	if err := os.MkdirAll(filepath.Join(home, ".aswap"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".aswap", "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLimitsPerAccount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ASWAP_HOME", "")
	writeAswap(t, home)

	var asked []string
	fetchClaude = func(_ context.Context, _ string, acct accounts.Account) limits.OAuthResult {
		asked = append(asked, acct.ID())
		if acct.Name == "work" {
			return limits.OAuthResult{Err: errors.New("credentials: no valid token"), NeedsUser: true}
		}
		return limits.OAuthResult{Limits: []model.LimitStatus{{Provider: "claude-code", Account: acct.Name, Window: "5h", UsedPct: 40, HasPct: true, Source: "exact"}}}
	}
	fetchCodex = func(_ context.Context, _ string, acct accounts.Account) limits.OAuthResult {
		asked = append(asked, acct.ID())
		if acct.Name == "cx2" {
			return limits.OAuthResult{Err: errors.New("usage endpoint: HTTP 500"), Status: 500}
		}
		return limits.OAuthResult{Limits: []model.LimitStatus{{Provider: "codex", Account: acct.Name, Window: "5h", UsedPct: 10, HasPct: true, Source: "exact"}}}
	}
	defer func() { fetchClaude, fetchCodex = limits.ClaudeOAuthFor, limits.CodexUsage }()

	a := &App{Store: store.New(nil, nil, ""), Opts: Options{ClaudeOAuth: true}, home: home}
	a.Cfg.CodexUsageAPI = true
	ls, err := a.Limits(context.Background(), time.Now())
	if want := []string{"codex/main", "codex/cx2", "claude-code/main", "claude-code/work"}; !slices.Equal(asked, want) {
		t.Fatalf("fetched %v, want %v", asked, want)
	}
	// A real endpoint failure is reported; an idle (signed-out) profile is
	// not a provider failure, only a note on its own row.
	if err == nil || !strings.Contains(err.Error(), "Codex cx2: usage endpoint: HTTP 500") || strings.Contains(err.Error(), "work") {
		t.Fatalf("error: %v", err)
	}
	got := map[string]bool{}
	notes := map[string]string{}
	for _, l := range ls {
		got[l.Provider+"/"+l.Account+"/"+l.Window] = l.HasPct
		notes[l.Provider+"/"+l.Account] = l.Note
	}
	if !strings.Contains(notes["claude-code/work"], "signed out") || !strings.Contains(notes["codex/cx2"], "not available") {
		t.Fatalf("row notes: %v", notes)
	}
	for k, pct := range map[string]bool{"codex/main/5h": true, "codex/cx2/": false, "claude-code/main/5h": true, "claude-code/work/": false} {
		if v, ok := got[k]; !ok || v != pct {
			t.Fatalf("missing %s (pct %v) in %v", k, pct, got)
		}
	}
	// The default Claude account has exact values, so no estimate row.
	for _, l := range ls {
		if l.Source == "estimate" {
			t.Fatalf("unexpected estimate: %+v", l)
		}
	}
	// Offline (MCP, export) reads the same per-account caches without
	// calling anything.
	asked = nil
	off := a.LimitsOffline(time.Now())
	if len(asked) != 0 || len(off) != len(ls) {
		t.Fatalf("offline: asked %v, %d rows vs %d", asked, len(off), len(ls))
	}
}

func TestLegacyClaudeCacheIsMain(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	old := `{"fetched_at":"2026-12-12T08:00:00Z","limits":[{"Provider":"claude-code","Window":"5h","UsedPct":55,"HasPct":true,"Source":"exact"}]}`
	p := sharedUsagePath(mainClaude)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	sh := loadShared(mainClaude)
	if len(sh.Limits) != 1 || sh.Limits[0].Account != "main" || sh.Limits[0].UsedPct != 55 {
		t.Fatalf("legacy cache: %+v", sh)
	}
	work := accounts.Account{Provider: accounts.Claude, Name: "work/../x", Dir: "/tmp/w"}
	if b := filepath.Base(sharedUsagePath(work)); b != "usage-claude-code-work_.._x.json" {
		t.Fatalf("path %s", b)
	}
}

func TestLogCodexWithSeveralAccounts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ASWAP_HOME", "")
	a := &App{Store: store.New(nil, nil, ""), home: home}
	in := []model.LimitStatus{{Provider: "codex", Window: "5h"}}
	if got := a.logCodex(in); got[0].Account != "" {
		t.Fatalf("one account: %+v", got)
	}
	writeAswap(t, home)
	b := &App{Store: store.New(nil, nil, ""), home: home}
	if got := b.logCodex(in); got[0].Account != "last used" {
		t.Fatalf("several accounts: %+v", got)
	}
	if e := b.claudeEstimate(time.Now()); e.Account != "all accounts" {
		t.Fatalf("estimate with several Claude accounts: %+v", e)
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
