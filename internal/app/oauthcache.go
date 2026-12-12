package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/jauharibill/tokmon/internal/limits"
	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/store"
)

// sharedUsage is the Claude OAuth usage result shared by every tokmon process
// (dashboard, --once, statusline, doctor), so together they call the endpoint
// at most once per interval and back off together after a 429. It holds the
// utilisation percentages only, never the token.
type sharedUsage struct {
	FetchedAt time.Time           `json:"fetched_at"`
	Limits    []model.LimitStatus `json:"limits"`
	NextTry   time.Time           `json:"next_try"`
	Fails     int                 `json:"fails"`
	LastError string              `json:"last_error,omitempty"`
}

// fetchOAuth is the usage call (a variable so tests can count calls).
var fetchOAuth = limits.ClaudeOAuth

func sharedUsagePath() string {
	return filepath.Join(filepath.Dir(store.DefaultCachePath()), "claude_usage.json")
}

func loadShared() sharedUsage {
	var s sharedUsage
	if b, err := os.ReadFile(sharedUsagePath()); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func saveShared(s sharedUsage) {
	p := sharedUsagePath()
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

// OAuthInterval is the normal time between usage calls.
func (a *App) OAuthInterval() time.Duration { return a.oauthInterval() }

// oauthInterval is the normal time between usage calls.
func (a *App) oauthInterval() time.Duration {
	sec := a.Cfg.ClaudeOAuthInterval
	if sec == 0 {
		sec = 300
	}
	return time.Duration(max(60, sec)) * time.Second
}

// backoff is the wait after the n-th consecutive failure: the server's
// Retry-After when given, else 2, 4, 8, 16, 30 minutes.
func backoff(n int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return max(retryAfter, time.Minute)
	}
	d := time.Minute << min(n, 5)
	return min(d, 30*time.Minute)
}

// LimitsOffline returns limits without touching the Keychain or the network:
// Codex from logs, Claude from the shared OAuth result when OAuth is on and
// a result exists (Updated = when it was fetched), else the log estimate.
// Exports and the MCP server use this so a headless call never blocks on a
// macOS keychain prompt.
func (a *App) LimitsOffline(now time.Time) []model.LimitStatus {
	out := append([]model.LimitStatus(nil), a.Store.Limits()...)
	if !a.SourceEnabled("claude-code") {
		return out
	}
	if a.OAuthEnabled() {
		if sh := loadShared(); len(sh.Limits) > 0 {
			for _, l := range sh.Limits {
				l.Updated = sh.FetchedAt
				out = append(out, l)
			}
			return out
		}
	}
	return append(out, limits.ClaudeEstimate(a.Store.Events(), now, a.Cfg))
}

// EnabledSources lists the sources that are on.
func (a *App) EnabledSources() []string {
	var on []string
	for _, n := range SourceNames {
		if a.SourceEnabled(n) {
			on = append(on, n)
		}
	}
	return on
}
