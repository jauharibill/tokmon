package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/accounts"
	"github.com/jauharibill/tokmon/internal/limits"
	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/store"
)

// sharedUsage is one account's usage-endpoint result, shared by every
// tokmon process (dashboard, --once, statusline, doctor, MCP), so together
// they call the endpoint at most once per interval per account and back off
// together after a 429. It holds the utilisation percentages only, never
// the token.
type sharedUsage struct {
	FetchedAt time.Time           `json:"fetched_at"`
	Limits    []model.LimitStatus `json:"limits"`
	NextTry   time.Time           `json:"next_try"`
	Fails     int                 `json:"fails"`
	LastError string              `json:"last_error,omitempty"`
}

// The usage calls (variables so tests can count calls).
var (
	fetchClaude = limits.ClaudeOAuthFor
	fetchCodex  = limits.CodexUsage
)

func fetchFor(ctx context.Context, home string, a accounts.Account) limits.OAuthResult {
	if a.Provider == accounts.Codex {
		return fetchCodex(ctx, home, a)
	}
	return fetchClaude(ctx, home, a)
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// sharedUsagePath is claude_usage.json for the default Claude account (the
// file older versions wrote) and usage-<provider>-<name>.json otherwise.
func sharedUsagePath(a accounts.Account) string {
	dir := filepath.Dir(store.DefaultCachePath())
	if a.Provider == accounts.Claude && a.Default() {
		return filepath.Join(dir, "claude_usage.json")
	}
	return filepath.Join(dir, "usage-"+a.Provider+"-"+unsafeName.ReplaceAllString(a.Name, "_")+".json")
}

func loadShared(a accounts.Account) sharedUsage {
	var s sharedUsage
	if b, err := os.ReadFile(sharedUsagePath(a)); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	for i := range s.Limits {
		s.Limits[i].Provider = a.Provider
		s.Limits[i].Account = a.Name // files from older versions have none
	}
	return s
}

func saveShared(a accounts.Account, s sharedUsage) {
	p := sharedUsagePath(a)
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

// oauthInterval is the normal time between usage calls of one account.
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
// each account's last shared usage result when its endpoint is on (Updated =
// when it was fetched), Codex from logs otherwise, and the Claude estimate
// when the default account has no exact values. Exports and the MCP server
// use this so a headless call never blocks on a macOS keychain prompt.
func (a *App) LimitsOffline(now time.Time) []model.LimitStatus {
	lims, _ := a.limits(context.Background(), now, false)
	return lims
}

// accountLimits is the exact limits of the accounts of one provider, from
// the endpoint (live) or the shared cache only. ok reports whether any
// account had values.
func (a *App) accountLimits(ctx context.Context, now time.Time, provider string, live bool) (out []model.LimitStatus, errs []string, ok bool) {
	for _, acct := range accounts.Of(a.Accounts(), provider) {
		var l []model.LimitStatus
		var err error
		if live {
			l, err = a.exact(ctx, now, acct)
		} else {
			sh := loadShared(acct)
			l = sh.Limits
			for i := range l {
				l[i].Updated = sh.FetchedAt
			}
		}
		// A signed-out or expired account that is not the default is the
		// normal state of an idle profile: it is noted on its own rows
		// instead of marking the whole provider as failed.
		idle := ""
		if err != nil && !acct.Default() && a.needsUser(acct) {
			idle = idleNote(provider)
		} else if err != nil {
			errs = append(errs, acct.Name+": "+err.Error())
		}
		if len(l) > 0 {
			ok = true
			for i := range l {
				if idle != "" {
					l[i].Note = idle
				}
			}
			out = append(out, l...)
			continue
		}
		// An account without values still gets a row, so a missing or
		// signed-out account shows up instead of silently disappearing.
		// The default account is left out when a fallback (estimate or
		// logs) stands in for it.
		if acct.Default() {
			continue
		}
		note := "no data yet"
		switch {
		case idle != "":
			note = idle
		case err != nil:
			note = "not available — m → Diagnostics"
		}
		out = append(out, model.LimitStatus{Provider: provider, Account: acct.Name, Source: "exact", Note: note})
	}
	return out, errs, ok
}

// limits merges every provider's windows; err sums up failed accounts.
func (a *App) limits(ctx context.Context, now time.Time, live bool) ([]model.LimitStatus, error) {
	var out []model.LimitStatus
	var errs []string
	var logCodex []model.LimitStatus
	for _, l := range a.Store.Limits() {
		if l.Provider == "codex" {
			logCodex = append(logCodex, l)
		} else {
			out = append(out, l)
		}
	}
	if a.SourceEnabled("codex") {
		if a.CodexAPIEnabled() {
			l, e, ok := a.accountLimits(ctx, now, accounts.Codex, live)
			if !ok {
				out = append(out, a.logCodex(logCodex)...)
			}
			out = append(out, l...)
			for _, s := range e {
				errs = append(errs, "Codex "+s)
			}
		} else {
			out = append(out, a.logCodex(logCodex)...)
		}
	}
	if a.SourceEnabled("claude-code") {
		var l []model.LimitStatus
		var e []string
		if a.OAuthEnabled() {
			l, e, _ = a.accountLimits(ctx, now, accounts.Claude, live)
			for _, s := range e {
				errs = append(errs, "Claude "+s)
			}
		}
		if !hasAccount(l, accounts.Main) {
			out = append(out, a.claudeEstimate(now))
		}
		out = append(out, l...)
	}
	var err error
	if len(errs) > 0 {
		err = fmt.Errorf("%s", strings.Join(errs, " · "))
	}
	return out, err
}

// needsUser reports whether the account's last fetch stopped at its
// credentials (signed out, expired token, keychain refused).
func (a *App) needsUser(acct accounts.Account) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.state[acct.ID()]
	return s != nil && s.last.NeedsUser
}

func idleNote(provider string) string {
	tool := "Claude Code"
	if provider == accounts.Codex {
		tool = "Codex"
	}
	return "signed out or token expired — use " + tool + " on this account once (tokmon doctor for details)"
}

func hasAccount(ls []model.LimitStatus, name string) bool {
	for _, l := range ls {
		if l.Account == name && l.HasPct {
			return true
		}
	}
	return false
}

// claudeEstimate is the 5h block estimate. Every Claude account writes to
// the same projects/ folder when profiles share it (aswap does), so with
// several accounts the estimate is their combined use.
func (a *App) claudeEstimate(now time.Time) model.LimitStatus {
	e := limits.ClaudeEstimate(a.Store.Events(), now, a.Cfg)
	if len(accounts.Of(a.Accounts(), accounts.Claude)) > 1 {
		e.Account = "all accounts"
	}
	return e
}

// logCodex marks log-derived Codex windows as unattributed when there are
// several Codex accounts: the logs show whichever account ran last.
func (a *App) logCodex(ls []model.LimitStatus) []model.LimitStatus {
	if len(accounts.Of(a.Accounts(), accounts.Codex)) < 2 {
		return ls
	}
	out := make([]model.LimitStatus, len(ls))
	for i, l := range ls {
		l.Account = "last used"
		out[i] = l
	}
	return out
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
