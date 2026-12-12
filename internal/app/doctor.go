package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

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
	// These tools keep logs, but no token counts, so they cannot be monitored.
	for _, s := range []struct{ name, dir string }{
		{"Qwen Code logs", filepath.Join(home, ".qwen")},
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

	if !a.SourceEnabled("claude-code") {
		add("claude oauth", "exact limits", "off", "Claude Code source is switched off")
		return cs
	}
	if !a.OAuthEnabled() && !forceOAuth {
		add("claude oauth", "exact limits", "off", "disabled — enable in the menu (m) or run with --claude-oauth")
		return cs
	}
	now := time.Now()
	sh := loadShared()
	if !sh.FetchedAt.IsZero() {
		add("claude oauth", "last fetch", "ok", fmt.Sprintf("%s (shared by all tokmon processes; one call per %s)",
			sh.FetchedAt.Local().Format("02 Jan 15:04:05"), a.oauthInterval()))
	}
	if now.Before(sh.NextTry) {
		add("claude oauth", "usage endpoint", "warn", fmt.Sprintf("not called: backing off after %d failure(s) until %s — last error: %s",
			sh.Fails, sh.NextTry.Local().Format("15:04:05"), sh.LastError))
		return cs
	}
	r := fetchOAuth(ctx)
	_, _ = a.recordOAuth(r, now)
	for _, s := range r.Steps {
		st := "ok"
		if !s.OK {
			st = "fail"
		}
		add("claude oauth", s.Name, st, s.Detail)
	}
	if a.OAuthEnabled() {
		a.mu.Lock()
		a.oauth = r // reuse this fetch for the dashboard
		a.mu.Unlock()
	}
	return cs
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
