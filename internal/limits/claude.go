// Package limits derives usage-limit windows that logs do not record directly.
package limits

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jauharibill/tokmon/internal/agg"
	"github.com/jauharibill/tokmon/internal/model"
)

const blockLen = 5 * time.Hour

// Block is a Claude 5-hour session window.
type Block struct {
	Start, End time.Time
	Totals     agg.Totals
	Active     bool
}

// ClaudeBlocks splits Claude Code events into 5-hour windows: a window
// starts at the hour of the first call after the previous window ended.
// This mirrors how Claude subscription limits reset; it is an estimate.
func ClaudeBlocks(evs []model.UsageEvent, now time.Time) []Block {
	var out []Block
	var cur *Block
	for _, e := range evs {
		if !subscriptionCall(e) {
			continue
		}
		if cur == nil || !e.Time.Before(cur.End) {
			start := e.Time.Truncate(time.Hour)
			out = append(out, Block{Start: start, End: start.Add(blockLen)})
			cur = &out[len(out)-1]
		}
		cur.Totals.Add(e)
	}
	if n := len(out); n > 0 && now.Before(out[n-1].End) {
		out[n-1].Active = true
	}
	return out
}

// subscriptionCall keeps native Claude models only: Claude Code can also be
// pointed at a router (9router aliases like "cc/…", "round-robin", GPT models),
// and that traffic does not count against the Claude subscription.
func subscriptionCall(e model.UsageEvent) bool {
	return e.Provider == "claude-code" && strings.HasPrefix(e.Model, "claude-") && !strings.Contains(e.Model, "/")
}

// Config holds optional user-set limits used for the estimate.
type Config struct {
	ClaudeBlockTokenLimit int64   `json:"claude_block_token_limit"`
	ClaudeBlockCostLimit  float64 `json:"claude_block_cost_limit"`
	ClaudeOAuth           bool    `json:"claude_oauth"` // read exact limits via OAuth
}

// ClaudeEstimate turns the active block into a LimitStatus.
func ClaudeEstimate(evs []model.UsageEvent, now time.Time, cfg Config) model.LimitStatus {
	ls := model.LimitStatus{Provider: "claude-code", Window: "5h", Source: "estimate", Updated: now}
	bs := ClaudeBlocks(evs, now)
	if len(bs) == 0 || !bs[len(bs)-1].Active {
		ls.Note = "no active 5h block"
		return ls
	}
	b := bs[len(bs)-1]
	ls.ResetsAt = b.End
	ls.Note = fmt.Sprintf("%s tokens, $%.2f in block", human(b.Totals.Tokens()), b.Totals.Cost)
	switch {
	case cfg.ClaudeBlockCostLimit > 0:
		ls.UsedPct, ls.HasPct = 100*b.Totals.Cost/cfg.ClaudeBlockCostLimit, true
	case cfg.ClaudeBlockTokenLimit > 0:
		ls.UsedPct, ls.HasPct = 100*float64(b.Totals.Tokens())/float64(cfg.ClaudeBlockTokenLimit), true
	}
	return ls
}

func human(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.2fB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

// ---- exact limits via the Claude OAuth usage endpoint (opt-in) ----
//
// EXPERIMENTAL / UNVERIFIED: the endpoint, header and response shape below are
// what Claude Code's /usage screen is understood to use; they are not a
// documented API. Any failure returns an error and callers fall back to the
// estimate. The access token is read from the macOS Keychain at call time,
// kept in memory only, and never logged or written to disk.

const (
	oauthUsageURL = "https://api.anthropic.com/api/oauth/usage"
	oauthBeta     = "oauth-2025-04-20"
	keychainItem  = "Claude Code-credentials"
)

// Step is one diagnostic step of the OAuth fetch. Details never contain the
// token itself.
type Step struct {
	Name   string
	OK     bool
	Detail string
}

// OAuthResult is the outcome of one OAuth fetch.
type OAuthResult struct {
	Limits []model.LimitStatus
	Steps  []Step
	Err    error
	At     time.Time
	// NeedsUser is set when the keychain or credentials step failed: retrying
	// on a timer would only pop the macOS prompt again, so callers wait for
	// the user to retry from the menu or diagnostics.
	NeedsUser bool
}

// The access token is kept in memory (never on disk) so the keychain is read
// once, not every minute. It is dropped when it expires or the endpoint
// rejects it.
var (
	tokMu    sync.Mutex
	tokCache claudeCreds
)

func cachedCreds() (claudeCreds, bool) {
	tokMu.Lock()
	defer tokMu.Unlock()
	c := tokCache
	if c.OAuth.AccessToken == "" {
		return c, false
	}
	if c.OAuth.ExpiresAt > 0 && time.Now().Add(time.Minute).After(time.UnixMilli(c.OAuth.ExpiresAt)) {
		return c, false
	}
	return c, true
}

func setCreds(c claudeCreds) {
	tokMu.Lock()
	tokCache = c
	tokMu.Unlock()
}

func (r *OAuthResult) step(name string, ok bool, detail string) {
	r.Steps = append(r.Steps, Step{name, ok, detail})
}

func (r *OAuthResult) fail(name, detail string) OAuthResult {
	r.step(name, false, detail)
	r.Err = errors.New(name + ": " + detail)
	return *r
}

type claudeCreds struct {
	OAuth struct {
		AccessToken      string   `json:"accessToken"`
		ExpiresAt        int64    `json:"expiresAt"` // unix ms
		Scopes           []string `json:"scopes"`
		SubscriptionType string   `json:"subscriptionType"`
	} `json:"claudeAiOauth"`
}

// readKeychain reads and validates the Claude Code credentials. On failure
// it returns r with the failed step recorded.
func readKeychain(ctx context.Context, r *OAuthResult) (claudeCreds, *OAuthResult) {
	fail := func(name, detail string) (claudeCreds, *OAuthResult) {
		x := r.fail(name, detail)
		return claudeCreds{}, &x
	}
	kctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(kctx, "security", "find-generic-password", "-s", keychainItem, "-w")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	switch {
	case kctx.Err() != nil:
		return fail("keychain", "no answer to the macOS keychain prompt within 60s")
	case err != nil:
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if strings.Contains(msg, "could not be found") {
			msg = "item \"" + keychainItem + "\" not found — is Claude Code logged in with a Claude subscription (/login)?"
		}
		return fail("keychain", msg)
	}
	r.step("keychain", true, "item \""+keychainItem+"\" read")

	var c claudeCreds
	if json.Unmarshal(bytes.TrimSpace(out), &c) != nil || c.OAuth.AccessToken == "" {
		return fail("credentials", "item has no claudeAiOauth.accessToken (API-key login instead of subscription?)")
	}
	detail := fmt.Sprintf("access token present (%d chars)", len(c.OAuth.AccessToken))
	if c.OAuth.SubscriptionType != "" {
		detail += ", plan " + c.OAuth.SubscriptionType
	}
	if c.OAuth.ExpiresAt > 0 {
		exp := time.UnixMilli(c.OAuth.ExpiresAt)
		if time.Now().After(exp) {
			return fail("credentials", "access token expired at "+exp.Local().Format("02 Jan 15:04")+
				" — send any prompt in Claude Code so it refreshes the token, then retry")
		}
		detail += ", expires " + exp.Local().Format("02 Jan 15:04")
	}
	r.step("credentials", true, detail)

	return c, nil
}

// ClaudeOAuth fetches exact utilisation windows step by step. macOS may ask
// once to allow `security` to read the Claude Code item ("Always Allow").
func ClaudeOAuth(ctx context.Context) OAuthResult {
	r := OAuthResult{At: time.Now()}

	c, ok := cachedCreds()
	if ok {
		r.step("keychain", true, "token cached in memory from an earlier read")
	} else {
		var fail *OAuthResult
		c, fail = readKeychain(ctx, &r)
		if fail != nil {
			fail.NeedsUser = true
			return *fail
		}
		setCreds(c)
	}

	hctx, hcancel := context.WithTimeout(ctx, 15*time.Second)
	defer hcancel()
	req, _ := http.NewRequestWithContext(hctx, http.MethodGet, oauthUsageURL, nil)
	req.Header.Set("Authorization", "Bearer "+c.OAuth.AccessToken)
	req.Header.Set("anthropic-beta", oauthBeta)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "tokmon")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return r.fail("usage endpoint", "request failed: "+strings.ReplaceAll(err.Error(), c.OAuth.AccessToken, "<token>"))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		msg := fmt.Sprintf("HTTP %d", resp.StatusCode)
		var e struct {
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil && e.Error.Message != "" {
			msg += " " + e.Error.Type + ": " + e.Error.Message
		}
		if resp.StatusCode == 401 {
			setCreds(claudeCreds{}) // re-read the keychain next time
			msg += " (token rejected — send a prompt in Claude Code to refresh it, then retry)"
		}
		return r.fail("usage endpoint", msg)
	}
	r.step("usage endpoint", true, "HTTP 200 from "+oauthUsageURL)

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return r.fail("response", "not a JSON object")
	}
	r.Limits = parseOAuthUsage(raw, r.At)
	if len(r.Limits) == 0 {
		keys := make([]string, 0, len(raw))
		for k := range raw {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return r.fail("response", "no {utilization, resets_at} windows found; top-level keys: "+strings.Join(keys, ", "))
	}
	var ws []string
	for _, l := range r.Limits {
		ws = append(ws, fmt.Sprintf("%s %.0f%%", l.Window, l.UsedPct))
	}
	r.step("response", true, strings.Join(ws, ", "))
	return r
}

func parseOAuthUsage(raw map[string]json.RawMessage, now time.Time) []model.LimitStatus {
	var out []model.LimitStatus
	for k, v := range raw {
		var w struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    string   `json:"resets_at"`
		}
		if json.Unmarshal(v, &w) != nil || w.Utilization == nil {
			continue
		}
		ls := model.LimitStatus{
			Provider: "claude-code",
			Window:   oauthWindowName(k),
			UsedPct:  *w.Utilization,
			HasPct:   true,
			Source:   "exact",
			Updated:  now,
		}
		if t, err := time.Parse(time.RFC3339Nano, w.ResetsAt); err == nil {
			ls.ResetsAt = t
		}
		out = append(out, ls)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Window < out[j].Window })
	return out
}

func oauthWindowName(k string) string {
	switch k {
	case "five_hour":
		return "5h"
	case "seven_day":
		return "weekly"
	}
	if r, ok := strings.CutPrefix(k, "seven_day_"); ok {
		return strings.ReplaceAll(r, "_", " ") + " weekly"
	}
	return strings.ReplaceAll(k, "_", " ")
}
