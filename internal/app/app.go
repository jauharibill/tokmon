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

	"github.com/jauharibill/tokmon/internal/accounts"
	"github.com/jauharibill/tokmon/internal/limits"
	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/pricing"
	"github.com/jauharibill/tokmon/internal/source"
	"github.com/jauharibill/tokmon/internal/store"
	"github.com/jauharibill/tokmon/internal/watch"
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
var SourceNames = []string{"claude-code", "codex", "opencode", "pi", "omp", "copilot", "hermes", "kilocode", "cline", "qwen", "deepseek"}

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
	case "hermes", "hermes-agent", "hermes-agent-cli":
		return "hermes", true
	case "kilocode", "kilo", "kilo-code":
		return "kilocode", true
	case "cline", "cline-cli":
		return "cline", true
	case "qwen", "qwen-code", "qwencli":
		return "qwen", true
	case "deepseek", "dsh", "deepseek-harness", "deepseek-harness-cli":
		return "deepseek", true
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
			return nil, fmt.Errorf("unknown source %q (use claude, codex, opencode, pi, omp, copilot, hermes, kilocode, cline, qwen, deepseek or all)", f)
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

	home string
	// accts is found once per process (Accounts); state is per account ID.
	acctOnce sync.Once
	accts    []accounts.Account

	mu    sync.Mutex
	state map[string]*acctState
}

// acctState is this process's view of one account's usage endpoint.
type acctState struct {
	last     limits.OAuthResult
	fetching bool
}

// ConfigPath is ~/.config/tokmon/config.json (on Windows, under
// %USERPROFILE%).
func ConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "tokmon", "config.json")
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
		home:   home,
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

// Accounts lists the Claude Code and Codex accounts whose limits are shown
// (see package accounts). It is worked out once per process.
func (a *App) Accounts() []accounts.Account {
	a.acctOnce.Do(func() {
		home := a.home
		if home == "" {
			home, _ = os.UserHomeDir()
			a.home = home
		}
		a.accts = accounts.Discover(home, a.Cfg.Accounts)
	})
	return a.accts
}

func (a *App) st(id string) *acctState {
	if a.state == nil {
		a.state = map[string]*acctState{}
	}
	s := a.state[id]
	if s == nil {
		s = &acctState{}
		a.state[id] = s
	}
	return s
}

// SetClaudeOAuth switches exact Claude limits on/off, persists the choice,
// and forces a fresh fetch on the next Limits call.
func (a *App) SetClaudeOAuth(on bool) error {
	a.mu.Lock()
	a.Opts.ClaudeOAuth = on
	a.mu.Unlock()
	a.retry(accounts.Claude)
	a.Cfg.ClaudeOAuth = on
	return a.SaveConfig()
}

// OAuthEnabled reports whether exact Claude limits are requested.
func (a *App) OAuthEnabled() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Opts.ClaudeOAuth
}

// SetCodexAPI switches exact per-account Codex limits on/off and persists
// the choice.
func (a *App) SetCodexAPI(on bool) error {
	a.mu.Lock()
	a.Cfg.CodexUsageAPI = on
	a.mu.Unlock()
	a.retry(accounts.Codex)
	return a.SaveConfig()
}

// CodexAPIEnabled reports whether exact Codex limits are requested.
func (a *App) CodexAPIEnabled() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Cfg.CodexUsageAPI
}

// exact returns one account's exact limits, calling its usage endpoint only
// when the shared result is older than the interval and no backoff is in
// force. After a failure the last good values are returned (with err), so a
// 429 does not drop the dashboard back to the estimate.
func (a *App) exact(ctx context.Context, now time.Time, acct accounts.Account) ([]model.LimitStatus, error) {
	id := acct.ID()
	a.mu.Lock()
	st := a.st(id)
	if st.last.NeedsUser { // keychain/credentials problem: wait for the user
		err := st.last.Err
		a.mu.Unlock()
		return loadShared(acct).Limits, err
	}
	if st.fetching {
		a.mu.Unlock()
		return loadShared(acct).Limits, nil
	}
	sh := loadShared(acct)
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
	st.fetching = true
	a.mu.Unlock()

	r := fetchFor(ctx, a.home, acct) // may wait on a keychain prompt; not under the lock

	a.mu.Lock()
	st.fetching = false
	st.last = r
	a.mu.Unlock()
	return a.record(acct, r, now)
}

// record stores a fetch result in the account's shared cache and returns
// the limits to show.
func (a *App) record(acct accounts.Account, r limits.OAuthResult, now time.Time) ([]model.LimitStatus, error) {
	sh := loadShared(acct)
	if r.Err == nil {
		saveShared(acct, sharedUsage{FetchedAt: now, Limits: r.Limits})
		return r.Limits, nil
	}
	if r.NeedsUser {
		return sh.Limits, r.Err
	}
	sh.Fails++
	wait := backoff(sh.Fails, r.RetryAfter)
	sh.NextTry = now.Add(wait)
	sh.LastError = r.Err.Error()
	saveShared(acct, sh)
	err := fmt.Errorf("%w · next try %s", r.Err, sh.NextTry.Local().Format("15:04"))
	if !sh.FetchedAt.IsZero() {
		err = fmt.Errorf("%w · showing values from %s", err, sh.FetchedAt.Local().Format("15:04"))
	}
	return sh.Limits, err
}

// UsageState sums up a provider's usage endpoint across its accounts: the
// oldest successful fetch, the soonest next call, and how many accounts
// there are.
func (a *App) UsageState(provider string) (fetched, next time.Time, n int) {
	for _, acct := range accounts.Of(a.Accounts(), provider) {
		n++
		sh := loadShared(acct)
		if sh.FetchedAt.IsZero() {
			continue
		}
		if fetched.IsZero() || sh.FetchedAt.Before(fetched) {
			fetched = sh.FetchedAt
		}
		nx := sh.FetchedAt.Add(a.oauthInterval())
		if sh.NextTry.After(nx) {
			nx = sh.NextTry
		}
		if next.IsZero() || nx.Before(next) {
			next = nx
		}
	}
	return fetched, next, n
}

// OAuthShared reports when exact Claude values were last fetched and when
// the next call is due (across accounts).
func (a *App) OAuthShared() (fetched, next time.Time) {
	f, n, _ := a.UsageState(accounts.Claude)
	return f, n
}

// Fetching reports whether this process is calling a provider's usage
// endpoint right now (including a wait on a keychain prompt).
func (a *App) Fetching(provider string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, s := range a.state {
		if s.fetching && strings.HasPrefix(id, provider+"/") {
			return true
		}
	}
	return false
}

// OAuthFetching reports whether any usage endpoint is being called.
func (a *App) OAuthFetching() bool {
	return a.Fetching(accounts.Claude) || a.Fetching(accounts.Codex)
}

// retry forgets a provider's last results so the next Limits call fetches
// again (also after a keychain failure, which is not retried on its own).
func (a *App) retry(provider string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id := range a.state {
		if strings.HasPrefix(id, provider+"/") {
			delete(a.state, id)
		}
	}
}

// RetryOAuth forgets the last Claude and Codex results.
func (a *App) RetryOAuth() {
	a.retry(accounts.Claude)
	a.retry(accounts.Codex)
}

// OAuthStatus is the last Claude fetch of the default account, with
// NeedsUser set when any account waits for the user.
func (a *App) OAuthStatus() limits.OAuthResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	var r limits.OAuthResult
	if s := a.state[accounts.Claude+"/"+accounts.Main]; s != nil {
		r = s.last
	}
	for _, s := range a.state {
		if s.last.NeedsUser {
			r.NeedsUser = true
		}
	}
	return r
}

// ReloadPrices re-reads the price table (after `prices update`).
func (a *App) ReloadPrices() {
	a.Prices = pricing.Load()
	a.Store.SetPrices(a.Prices)
}

// WatchDirs returns the existing directories whose changes indicate new usage
// for the enabled sources (see source.Watchable). Callers may re-ask on a
// timer to pick up roots that were created after the first answer.
func (a *App) WatchDirs() []watch.Target {
	var out []watch.Target
	for _, s := range source.All(a.home) {
		w, ok := s.(source.Watchable)
		if !ok || !a.SourceEnabled(s.Name()) {
			continue
		}
		for _, d := range w.WatchDirs() {
			if st, err := os.Stat(d.Path); err == nil && st.IsDir() && !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return out
}

// Refresh re-parses changed logs and saves the cache.
func (a *App) Refresh() bool {
	changed := a.Store.Refresh()
	if changed {
		_ = a.Store.Save()
	}
	return changed
}

// Limits merges every provider's limit windows: exact per-account values
// from the usage endpoints when they are on (at most one call per account
// per interval), else Codex from logs and the Claude estimate. err sums up
// the accounts whose fetch failed.
func (a *App) Limits(ctx context.Context, now time.Time) ([]model.LimitStatus, error) {
	return a.limits(ctx, now, true)
}
