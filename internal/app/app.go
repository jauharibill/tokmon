// Package app wires sources, store, pricing and limits together.
package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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
}

// App owns the store and the derived limit view.
type App struct {
	Store  *store.Store
	Prices *pricing.Table
	Cfg    limits.Config
	Opts   Options

	mu    sync.Mutex
	oauth limits.OAuthResult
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
	return a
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
	if a.OAuthEnabled() {
		a.mu.Lock()
		stale := a.oauth.At.IsZero() || time.Since(a.oauth.At) > 60*time.Second
		if stale && !a.oauth.NeedsUser {
			a.mu.Unlock()
			r := limits.ClaudeOAuth(ctx) // may wait on a keychain prompt; not under the lock
			a.mu.Lock()
			a.oauth = r
		}
		r := a.oauth
		a.mu.Unlock()
		if r.Err == nil {
			return append(out, r.Limits...), nil
		}
		return append(out, limits.ClaudeEstimate(a.Store.Events(), now, a.Cfg)), r.Err
	}
	return append(out, limits.ClaudeEstimate(a.Store.Events(), now, a.Cfg)), nil
}
