package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/accounts"
	"github.com/jauharibill/tokmon/internal/limits"
	"github.com/jauharibill/tokmon/internal/store"
)

// Check is one line of `tokmon doctor`.
type Check struct {
	Group  string
	Name   string
	State  string // "ok", "warn", "fail", "off"
	Detail string
}

// Diagnose inspects every data source and, when enabled or forced, the
// Claude OAuth chain. It never returns secrets.
func (a *App) Diagnose(ctx context.Context, forceOAuth bool) []Check {
	return append(a.diagnose(ctx, forceOAuth), a.updateChecks(ctx)...)
}

func (a *App) diagnose(ctx context.Context, forceOAuth bool) []Check {
	home, _ := os.UserHomeDir()
	var cs []Check
	add := func(g, n, st, d string) { cs = append(cs, Check{g, n, st, d}) }

	count := func(dir string) (int, error) {
		n := 0
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && filepath.Ext(p) == ".jsonl" {
				n++
			}
			return nil
		})
		return n, err
	}
	off := func(src, name string) bool {
		if a.SourceEnabled(src) {
			return false
		}
		add("sources", name, "off", "switched off — m → Sources, or `tokmon sources on "+src+"`")
		return true
	}
	for _, s := range []struct{ src, name, dir string }{
		{"claude-code", "Claude Code logs", filepath.Join(home, ".claude", "projects")},
		{"codex", "Codex logs", filepath.Join(home, ".codex", "sessions")},
		{"pi", "pi logs", filepath.Join(home, ".pi", "agent", "sessions")},
		{"omp", "omp logs", filepath.Join(home, ".omp", "agent", "sessions")},
	} {
		if off(s.src, s.name) {
			continue
		}
		if n, err := count(s.dir); err != nil {
			add("sources", s.name, "warn", s.dir+" not found")
		} else {
			add("sources", s.name, "ok", fmt.Sprintf("%d files in %s", n, s.dir))
		}
	}
	db := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	if off("opencode", "opencode") {
	} else if _, err := os.Stat(db); err != nil {
		add("sources", "opencode", "warn", db+" not found")
	} else if _, err := exec.LookPath("sqlite3"); err != nil {
		add("sources", "opencode", "fail", "sqlite3 CLI not on PATH")
	} else {
		add("sources", "opencode", "ok", db)
	}
	cpdb := filepath.Join(home, ".copilot", "session-store.db")
	if off("copilot", "Copilot CLI") {
	} else if _, err := os.Stat(cpdb); err != nil {
		add("sources", "Copilot CLI", "warn", cpdb+" not found")
	} else if _, err := exec.LookPath("sqlite3"); err != nil {
		add("sources", "Copilot CLI", "fail", "sqlite3 CLI not on PATH")
	} else {
		add("sources", "Copilot CLI", "ok", cpdb)
	}
	hermesDir := filepath.Join(home, ".hermes")
	hermesDBs := []string{filepath.Join(hermesDir, "state.db")}
	if m, _ := filepath.Glob(filepath.Join(hermesDir, "profiles", "*", "state.db")); len(m) > 0 {
		hermesDBs = append(hermesDBs, m...)
	}
	hermesFound := 0
	for _, p := range hermesDBs {
		if _, err := os.Stat(p); err == nil {
			hermesFound++
		}
	}
	if off("hermes", "Hermes") {
	} else if hermesFound == 0 {
		add("sources", "Hermes", "warn", hermesDir+" state.db not found")
	} else if _, err := exec.LookPath("sqlite3"); err != nil {
		add("sources", "Hermes", "fail", "sqlite3 CLI not on PATH")
	} else {
		add("sources", "Hermes", "ok", fmt.Sprintf("%d state.db in %s", hermesFound, hermesDir))
	}
	kdb := filepath.Join(home, ".local", "share", "kilo", "kilo.db")
	if off("kilocode", "Kilo Code") {
	} else if _, err := os.Stat(kdb); err != nil {
		add("sources", "Kilo Code", "warn", kdb+" not found")
	} else if _, err := exec.LookPath("sqlite3"); err != nil {
		add("sources", "Kilo Code", "fail", "sqlite3 CLI not on PATH")
	} else {
		add("sources", "Kilo Code", "ok", kdb)
	}
	countIf := func(dir string, match func(path string) bool) (int, error) {
		n := 0
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && match(p) {
				n++
			}
			return nil
		})
		return n, err
	}
	clineDir := filepath.Join(home, ".cline", "data", "sessions")
	if off("cline", "Cline") {
	} else if n, err := countIf(clineDir, func(p string) bool {
		return strings.HasSuffix(p, ".messages.json")
	}); err != nil {
		add("sources", "Cline", "warn", clineDir+" not found")
	} else {
		add("sources", "Cline", "ok", fmt.Sprintf("%d sessions in %s", n, clineDir))
	}
	qdir := filepath.Join(home, ".qwen")
	if off("qwen", "Qwen Code") {
	} else if tokenFiles, _ := filepath.Glob(filepath.Join(qdir, "usage", "token-usage-*.jsonl")); len(tokenFiles) > 0 {
		add("sources", "Qwen Code", "ok", fmt.Sprintf("%d usage files in %s", len(tokenFiles), filepath.Join(qdir, "usage")))
	} else if _, err := os.Stat(filepath.Join(qdir, "usage_record.jsonl")); err == nil {
		add("sources", "Qwen Code", "ok", filepath.Join(qdir, "usage_record.jsonl"))
	} else if n, err := countIf(filepath.Join(qdir, "projects"), func(p string) bool {
		if filepath.Base(filepath.Dir(p)) != "chats" {
			return false
		}
		return strings.HasSuffix(p, ".jsonl") ||
			(strings.HasSuffix(p, ".json") && !strings.HasSuffix(p, ".runtime.json"))
	}); err != nil {
		add("sources", "Qwen Code", "warn", filepath.Join(qdir, "projects")+" not found")
	} else {
		add("sources", "Qwen Code", "ok", fmt.Sprintf("%d chats in %s", n, filepath.Join(qdir, "projects")))
	}
	dshDir := filepath.Join(home, ".dsh", "sessions")
	if off("deepseek", "DeepSeek Harness") {
	} else if n, err := countIf(dshDir, func(p string) bool {
		b := filepath.Base(p)
		return strings.HasPrefix(b, "session.") &&
			(strings.HasSuffix(b, ".jsonl.zstd") || strings.HasSuffix(b, ".jsonl.zst") || strings.HasSuffix(b, ".jsonl"))
	}); err != nil {
		add("sources", "DeepSeek Harness", "warn", dshDir+" not found")
	} else {
		add("sources", "DeepSeek Harness", "ok", fmt.Sprintf("%d sessions in %s", n, dshDir))
	}
	// These tools keep logs, but no token counts, so they cannot be monitored.
	for _, s := range []struct{ name, dir string }{
		{"Qoder logs", filepath.Join(home, ".qoder")},
	} {
		if _, err := os.Stat(s.dir); err == nil {
			add("sources", s.name, "off", "not monitored: "+s.dir+" records no token usage")
		}
	}
	for _, e := range a.Store.Errs() {
		add("sources", "read error", "warn", e.Error())
	}

	add("data", "events", "ok", fmt.Sprintf("%d calls loaded", len(a.Store.Events())))
	add("data", "prices", "ok", a.Prices.Source)
	add("data", "cache", "ok", store.DefaultCachePath())
	if _, err := os.Stat(ConfigPath()); err == nil {
		add("data", "config", "ok", fmt.Sprintf("%s (claude_oauth=%v, claude_block_cost_limit=%v)", ConfigPath(), a.Cfg.ClaudeOAuth, a.Cfg.ClaudeBlockCostLimit))
	} else {
		add("data", "config", "off", ConfigPath()+" (not created yet; defaults in use)")
	}

	for _, acct := range a.Accounts() {
		if acct.Provider == accounts.Codex && !a.SourceEnabled("codex") {
			continue
		}
		where := "default " + accounts.DefaultDir(a.home, acct.Provider)
		if !acct.Default() {
			where = acct.Dir + " (from " + acct.From + ")"
		}
		detail := where
		if acct.Provider == accounts.Claude {
			if e := accounts.ClaudeEmail(a.home, acct); e != "" {
				detail += ", signed in as " + e
			}
		}
		add("accounts", acct.ID(), "ok", detail)
	}

	if a.SourceEnabled("claude-code") {
		switch {
		case !a.OAuthEnabled() && !forceOAuth:
			add("claude oauth", "exact limits", "off", "disabled — enable in the menu (m) or run with --claude-oauth")
		default:
			cs = append(cs, a.diagnoseAccounts(ctx, accounts.Claude, "claude oauth", a.OAuthEnabled())...)
			cs = append(cs, a.strayKeychainItems(ctx)...)
		}
	}
	if a.SourceEnabled("codex") {
		if !a.CodexAPIEnabled() {
			add("codex usage", "exact limits", "off", "disabled — limits come from the newest Codex log; enable per-account limits in the menu (m → Codex limits)")
		} else {
			cs = append(cs, a.diagnoseAccounts(ctx, accounts.Codex, "codex usage", a.CodexAPIEnabled())...)
		}
	}
	return cs
}

// diagnoseAccounts runs the usage fetch of every account of one provider
// (unless it is backing off) and reports each step. When the endpoint is
// on, the dashboard reuses the result.
func (a *App) diagnoseAccounts(ctx context.Context, provider, group string, keep bool) []Check {
	var cs []Check
	add := func(g, n, st, d string) { cs = append(cs, Check{g, n, st, d}) }
	now := time.Now()
	for _, acct := range accounts.Of(a.Accounts(), provider) {
		g := group + " · " + acct.Name
		sh := loadShared(acct)
		if !sh.FetchedAt.IsZero() {
			add(g, "last fetch", "ok", fmt.Sprintf("%s (shared by all tokmon processes; one call per %s per account)",
				sh.FetchedAt.Local().Format("02 Jan 15:04:05"), a.oauthInterval()))
		}
		if now.Before(sh.NextTry) {
			add(g, "usage endpoint", "warn", fmt.Sprintf("not called: backing off after %d failure(s) until %s — last error: %s",
				sh.Fails, sh.NextTry.Local().Format("15:04:05"), sh.LastError))
			continue
		}
		r := fetchFor(ctx, a.home, acct)
		_, _ = a.record(acct, r, now)
		for _, s := range r.Steps {
			st := "ok"
			if !s.OK {
				st = "fail"
			}
			add(g, s.Name, st, s.Detail)
		}
		if keep {
			a.mu.Lock()
			a.st(acct.ID()).last = r // reuse this fetch for the dashboard
			a.mu.Unlock()
		}
	}
	return cs
}

// strayKeychainItems lists Claude Code credential items that belong to no
// known account (attributes only). They are never read: an item of an
// unknown config directory is some other account, or a leftover.
func (a *App) strayKeychainItems(ctx context.Context) []Check {
	known := map[string]bool{}
	for _, acct := range accounts.Of(a.Accounts(), accounts.Claude) {
		known[accounts.ClaudeKeychainService(acct)] = true
	}
	var other []string
	for _, s := range limits.KeychainServices(ctx) {
		if !known[s] && strings.HasPrefix(s, "Claude Code-credentials") {
			other = append(other, s)
		}
	}
	if len(other) == 0 {
		return nil
	}
	return []Check{{"claude oauth", "other items", "off", "not used (no known account): " + strings.Join(other, ", ") +
		" · add the config dir under \"accounts\" in " + ConfigPath() + " to show it"}}
}

// Mark renders a check state as a symbol.
func Mark(state string) string {
	switch state {
	case "ok":
		return "✓"
	case "warn":
		return "!"
	case "fail":
		return "✗"
	}
	return "–"
}
