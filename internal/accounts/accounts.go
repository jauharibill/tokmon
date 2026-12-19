// Package accounts finds the Claude Code and Codex accounts on this
// machine, so usage limits can be shown for each of them.
//
// Each account is one config directory: CLAUDE_CONFIG_DIR for Claude Code,
// CODEX_HOME for Codex. The default directory (~/.claude, ~/.codex) is the
// account named "main". Other accounts come from tokmon's own config and
// from aswap profiles (~/.aswap/config.json, read only).
package accounts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Provider names, as used everywhere else in tokmon.
const (
	Claude = "claude-code"
	Codex  = "codex"
)

// Main is the name of the default account of each provider.
const Main = "main"

// Account is one login of one tool.
type Account struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	// Dir is the tool's config directory. Empty means the default
	// (~/.claude or ~/.codex).
	Dir string `json:"dir,omitempty"`
	// From says where the account was found: "default", "config" or "aswap".
	From string `json:"-"`
}

// ID names the account across tokmon, e.g. "claude-code/work".
func (a Account) ID() string { return a.Provider + "/" + a.Name }

// Default reports whether this is the tool's default directory.
func (a Account) Default() bool { return a.Dir == "" }

// ConfigEntry is one item of "accounts" in tokmon's config.
type ConfigEntry struct {
	Provider string `json:"provider"` // claude, claude-code, codex
	Name     string `json:"name"`
	Dir      string `json:"dir"`
}

// Discover lists the accounts of both providers: main first, then
// tokmon's config entries, then aswap profiles. A directory is listed once
// per provider; the first name given to it wins.
func Discover(home string, cfg []ConfigEntry) []Account {
	out := []Account{
		{Provider: Claude, Name: Main, From: "default"},
		{Provider: Codex, Name: Main, From: "default"},
	}
	for _, e := range cfg {
		p := provider(e.Provider)
		if p == "" || strings.TrimSpace(e.Name) == "" {
			continue
		}
		out = add(out, home, Account{Provider: p, Name: strings.TrimSpace(e.Name), Dir: expand(home, e.Dir), From: "config"})
	}
	for _, a := range aswapProfiles(home) {
		out = add(out, home, a)
	}
	return out
}

// add appends a unless its provider already has that directory or name.
func add(list []Account, home string, a Account) []Account {
	key := dirKey(home, a)
	for _, b := range list {
		if b.Provider == a.Provider && (dirKey(home, b) == key || b.Name == a.Name) {
			return list
		}
	}
	return append(list, a)
}

// dirKey is the account's real directory, so ~/.claude written out in full
// is the same account as the default.
func dirKey(home string, a Account) string {
	d := a.Dir
	if d == "" {
		d = DefaultDir(home, a.Provider)
	}
	if r, err := filepath.EvalSymlinks(d); err == nil {
		d = r
	}
	return filepath.Clean(d)
}

// DefaultDir is ~/.claude or ~/.codex.
func DefaultDir(home, provider string) string {
	if provider == Codex {
		return filepath.Join(home, ".codex")
	}
	return filepath.Join(home, ".claude")
}

// Path is the directory the account's files live in.
func (a Account) Path(home string) string {
	if a.Dir == "" {
		return DefaultDir(home, a.Provider)
	}
	return a.Dir
}

func provider(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "claude", "claude-code", "claudecode", "cc":
		return Claude
	case "codex", "cx":
		return Codex
	}
	return ""
}

func expand(home, d string) string {
	d = strings.TrimSpace(d)
	if d == "~" {
		return home
	}
	if r, ok := strings.CutPrefix(d, "~/"); ok {
		return filepath.Join(home, r)
	}
	return d
}

// aswapProfiles reads ~/.aswap/config.json (ASWAP_HOME if set). Profiles
// without a directory are the default account under another name, and
// opencode profiles are not accounts tokmon can query, so both are skipped.
func aswapProfiles(home string) []Account {
	root := os.Getenv("ASWAP_HOME")
	if root == "" {
		root = filepath.Join(home, ".aswap")
	}
	b, err := os.ReadFile(filepath.Join(root, "config.json"))
	if err != nil {
		return nil
	}
	var c struct {
		Profiles []struct {
			Name     string `json:"name"`
			Provider string `json:"provider"`
			Dir      string `json:"dir"`
		} `json:"profiles"`
	}
	if json.Unmarshal(b, &c) != nil {
		return nil
	}
	var out []Account
	for _, p := range c.Profiles {
		prov := provider(p.Provider)
		if prov == "" || p.Dir == "" || p.Name == "" {
			continue
		}
		out = append(out, Account{Provider: prov, Name: p.Name, Dir: expand(home, p.Dir), From: "aswap"})
	}
	return out
}

// Of returns the accounts of one provider.
func Of(list []Account, provider string) []Account {
	var out []Account
	for _, a := range list {
		if a.Provider == provider {
			out = append(out, a)
		}
	}
	return out
}

// ClaudeKeychainService is the macOS Keychain item Claude Code keeps an
// account's login in: "Claude Code-credentials" for the default directory,
// and with "-" plus the first 8 hex digits of sha256(CLAUDE_CONFIG_DIR)
// when CLAUDE_CONFIG_DIR is set.
func ClaudeKeychainService(a Account) string {
	const base = "Claude Code-credentials"
	if a.Dir == "" {
		return base
	}
	sum := sha256.Sum256([]byte(a.Dir))
	return base + "-" + hex.EncodeToString(sum[:])[:8]
}

// CodexKeyringAccount is the keyring account Codex stores a login under
// when it keeps credentials in the keyring (service "Codex Auth"):
// "cli|" plus the first 16 hex digits of sha256(canonical CODEX_HOME).
func CodexKeyringAccount(home string, a Account) string {
	d := a.Path(home)
	if r, err := filepath.EvalSymlinks(d); err == nil {
		d = r
	}
	if abs, err := filepath.Abs(d); err == nil {
		d = abs
	}
	sum := sha256.Sum256([]byte(d))
	return "cli|" + hex.EncodeToString(sum[:])[:16]
}

// ClaudeEmail is the signed-in address Claude Code records for the
// account (oauthAccount.emailAddress in .claude.json), or "". Only that
// field is read.
func ClaudeEmail(home string, a Account) string {
	p := filepath.Join(home, ".claude.json")
	if a.Dir != "" {
		p = filepath.Join(a.Dir, ".claude.json")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	var c struct {
		OAuthAccount struct {
			Email string `json:"emailAddress"`
		} `json:"oauthAccount"`
	}
	_ = json.Unmarshal(b, &c)
	return c.OAuthAccount.Email
}
