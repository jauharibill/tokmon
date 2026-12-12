// Package app wires sources, store, pricing and limits together.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jauharibill/tokmon/internal/limits"
	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/pricing"
	"github.com/jauharibill/tokmon/internal/source"
	"github.com/jauharibill/tokmon/internal/store"
)

// Options are command-line settings.
type Options struct {
	ClaudeOAuth bool // --claude-oauth; also enabled by "claude_oauth": true in config
	NoCache     bool
	// Sources, when set (--sources), are the only sources read this run;
	// otherwise "disabled_sources" in config applies.
	Sources []string
}

// SourceNames are the canonical source names.
var SourceNames = []string{"claude-code", "codex", "opencode", "pi", "omp", "copilot"}

// SourceName maps user spellings (claude, cc, oc…) to a source name.
func SourceName(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "claude", "claude-code", "claudecode", "cc":
		return "claude-code", true
	case "codex", "cx":
		return "codex", true
	case "opencode", "oc":
		return "opencode", true
	case "pi":
		return "pi", true
	case "omp", "oh-my-pi", "ohmy pi":
		return "omp", true
	case "copilot", "gh-copilot", "github-copilot", "ghcp":
		return "copilot", true
	}
	return "", false
}

// ParseSources turns "claude,opencode" into canonical names.
func ParseSources(list string) ([]string, error) {
	var out []string
	for _, f := range strings.Split(list, ",") {
		if strings.TrimSpace(f) == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(f), "all") {
			out = append(out, SourceNames...)
			continue
		}
		n, ok := SourceName(f)
		if !ok {
			return nil, fmt.Errorf("unknown source %q (use claude, codex, opencode, pi, omp, copilot or all)", f)
		}
		out = append(out, n)
	}
	return out, nil
}

// App owns the store and the derived limit view.
type App struct {
	Store  *store.Store
	Prices *pricing.Table
	Cfg    limits.Config
	Opts   Options

	mu       sync.Mutex
	oauth    limits.OAuthResult
	fetching bool
}

// ConfigPath is ~/.config/tokmon/config.json.
func ConfigPath() string {
	return filepath.Join(os.Getenv("HOME"), ".config", "tokmon", "config.json")
}

// New builds the app for the current user.
func New(opts Options) *App {
	home, _ := os.UserHomeDir()
	prices := pricing.Load()
	cache := store.DefaultCachePath()
	if opts.NoCache {
		cache = ""
	}
	a := &App{
		Store:  store.New(source.All(home), prices, cache),
		Prices: prices,
		Opts:   opts,
	}
	if b, err := os.ReadFile(ConfigPath()); err == nil {
		_ = json.Unmarshal(b, &a.Cfg)
	}
	if a.Cfg.ClaudeOAuth {
		a.Opts.ClaudeOAuth = true
	}
	a.Store.SetDisabled(a.disabledList())
	return a
}

func (a *App) disabledList() []string {
	if len(a.Opts.Sources) == 0 {
		return a.Cfg.DisabledSources
	}
	var off []string
	for _, n := range SourceNames {
		if !slices.Contains(a.Opts.Sources, n) {
			off = append(off, n)
		}
	}
	return off
}

// SourceEnabled reports whether a source is read and shown.
func (a *App) SourceEnabled(name string) bool { return !a.Store.Disabled(name) }

// SetSourceEnabled switches a source on or off now and saves the choice to
// config (any --sources restriction for this run is replaced by it).
func (a *App) SetSourceEnabled(name string, on bool) error {
	var off []string
	for _, n := range SourceNames {
		dis := a.Store.Disabled(n)
		if n == name {
			dis = !on
		}
		if dis {
			off = append(off, n)
		}
	}
	a.Opts.Sources = nil
	a.Cfg.DisabledSources = off
	a.Store.SetDisabled(off)
	return a.SaveConfig()
}

// SaveConfig writes the current config to ConfigPath.
func (a *App) SaveConfig() error {
	b, _ := json.MarshalIndent(a.Cfg, "", "  ")
	if err := os.MkdirAll(filepath.Dir(ConfigPath()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(ConfigPath(), append(b, '\n'), 0o644)
}

// SetClaudeOAuth switches exact Claude limits on/off, persists the choice,
// and forces a fresh fetch on the next Limits call.
func (a *App) SetClaudeOAuth(on bool) error {
	a.mu.Lock()
	a.Opts.ClaudeOAuth = on
	a.oauth = limits.OAuthResult{}
	a.mu.Unlock()
	a.Cfg.ClaudeOAuth = on
	return a.SaveConfig()
}

// OAuthEnabled reports whether exact Claude limits are requested.
func (a *App) OAuthEnabled() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Opts.ClaudeOAuth
}

// claudeExact returns exact Claude limits, calling the usage endpoint only
// when the shared result is older than the interval and no backoff is in
// force. After a failure the last good values are returned (with err), so a
// 429 does not drop the dashboard back to the estimate.
func (a *App) claudeExact(ctx context.Context, now time.Time) ([]model.LimitStatus, error) {
	a.mu.Lock()
	if a.oauth.NeedsUser { // keychain/credentials problem: wait for the user
		err := a.oauth.Err
		a.mu.Unlock()
		return nil, err
	}
	if a.fetching {
		a.mu.Unlock()
		sh := loadShared()
		return sh.Limits, nil
	}
	sh := loadShared()
	fresh := !sh.FetchedAt.IsZero() && now.Sub(sh.FetchedAt) < a.oauthInterval()
	waiting := now.Before(sh.NextTry)
	if fresh || waiting {
		a.mu.Unlock()
		var err error
		if waiting && sh.LastError != "" {
			err = fmt.Errorf("%s · next try %s", sh.LastError, sh.NextTry.Local().Format("15:04"))
			if !sh.FetchedAt.IsZero() {
				err = fmt.Errorf("%w · showing values from %s", err, sh.FetchedAt.Local().Format("15:04"))
			}
		}
		return sh.Limits, err
	}
	a.fetching = true
	a.mu.Unlock()

	r := fetchOAuth(ctx) // may wait on a keychain prompt; not under the lock

	a.mu.Lock()
	a.fetching = false
	a.oauth = r
	a.mu.Unlock()
	return a.recordOAuth(r, now)
}

// recordOAuth stores a fetch result in the shared cache and returns the
// limits to show.
func (a *App) recordOAuth(r limits.OAuthResult, now time.Time) ([]model.LimitStatus, error) {
	sh := loadShared()
	if r.Err == nil {
		saveShared(sharedUsage{FetchedAt: now, Limits: r.Limits})
		return r.Limits, nil
	}
	if r.NeedsUser {
		return sh.Limits, r.Err
	}
	sh.Fails++
	wait := backoff(sh.Fails, r.RetryAfter)
	sh.NextTry = now.Add(wait)
	sh.LastError = r.Err.Error()
	saveShared(sh)
	err := fmt.Errorf("%w · next try %s", r.Err, sh.NextTry.Local().Format("15:04"))
	if !sh.FetchedAt.IsZero() {
		err = fmt.Errorf("%w · showing values from %s", err, sh.FetchedAt.Local().Format("15:04"))
	}
	return sh.Limits, err
}

// OAuthShared reports the shared usage state: when exact values were last
// fetched and when the next call is due.
func (a *App) OAuthShared() (fetched, next time.Time) {
	sh := loadShared()
	next = sh.FetchedAt.Add(a.oauthInterval())
	if sh.NextTry.After(next) {
		next = sh.NextTry
	}
	return sh.FetchedAt, next
}

// OAuthFetching reports whether this process is calling the Claude usage
// endpoint right now (including a wait on a keychain prompt).
func (a *App) OAuthFetching() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.fetching
}

// RetryOAuth forgets the last result so the next Limits call fetches again
// (also after a keychain failure, which is not retried on its own).
func (a *App) RetryOAuth() {
	a.mu.Lock()
	a.oauth = limits.OAuthResult{}
	a.mu.Unlock()
}

// OAuthStatus is the last OAuth fetch (zero value when none ran yet).
func (a *App) OAuthStatus() limits.OAuthResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.oauth
}

// ReloadPrices re-reads the price table (after `prices update`).
func (a *App) ReloadPrices() {
	a.Prices = pricing.Load()
	a.Store.SetPrices(a.Prices)
}

// Refresh re-parses changed logs and saves the cache.
func (a *App) Refresh() bool {
	changed := a.Store.Refresh()
	if changed {
		_ = a.Store.Save()
	}
	return changed
}

// Limits merges log-recorded limits (Codex) with Claude exact (OAuth, at
// most once a minute) or estimated limits. err is the OAuth failure, if any.
func (a *App) Limits(ctx context.Context, now time.Time) ([]model.LimitStatus, error) {
	out := append([]model.LimitStatus(nil), a.Store.Limits()...)
	if !a.SourceEnabled("claude-code") {
		return out, nil
	}
	if a.OAuthEnabled() {
		exact, err := a.claudeExact(ctx, now)
		if len(exact) > 0 {
			return append(out, exact...), err
		}
		return append(out, limits.ClaudeEstimate(a.Store.Events(), now, a.Cfg)), err
	}
	return append(out, limits.ClaudeEstimate(a.Store.Events(), now, a.Cfg)), nil
}
