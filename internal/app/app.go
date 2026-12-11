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
	ClaudeOAuth bool
	NoCache     bool
}

// App owns the store and the derived limit view.
type App struct {
	Store  *store.Store
	Prices *pricing.Table
	Cfg    limits.Config
	Opts   Options

	mu        sync.Mutex
	oauth     []model.LimitStatus
	oauthErr  error
	oauthTime time.Time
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
	return a
}

// Refresh loads the cache (first call), re-parses changed logs, saves.
func (a *App) Refresh() bool {
	changed := a.Store.Refresh()
	if changed {
		_ = a.Store.Save()
	}
	return changed
}

// Limits merges log-recorded limits (Codex), Claude exact or estimated.
func (a *App) Limits(ctx context.Context, now time.Time) ([]model.LimitStatus, error) {
	out := append([]model.LimitStatus(nil), a.Store.Limits()...)
	var oerr error
	if a.Opts.ClaudeOAuth {
		a.mu.Lock()
		if time.Since(a.oauthTime) > 60*time.Second {
			a.oauth, a.oauthErr = limits.ClaudeOAuth(ctx)
			a.oauthTime = time.Now()
		}
		exact, err := a.oauth, a.oauthErr
		a.mu.Unlock()
		if err == nil && len(exact) > 0 {
			return append(out, exact...), nil
		}
		oerr = err
	}
	est := limits.ClaudeEstimate(a.Store.Events(), now, a.Cfg)
	if oerr != nil {
		est.Note += " (oauth: " + oerr.Error() + ")"
	}
	return append(out, est), oerr
}
