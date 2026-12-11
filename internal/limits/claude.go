// Package limits derives usage-limit windows that logs do not record directly.
package limits

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"sort"
	"strings"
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

func keychainToken(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "security", "find-generic-password", "-s", keychainItem, "-w").Output()
	if err != nil {
		return "", errors.New("keychain: Claude Code credentials not found")
	}
	var c struct {
		OAuth struct {
			AccessToken string `json:"accessToken"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(bytes.TrimSpace(out), &c) != nil || c.OAuth.AccessToken == "" {
		return "", errors.New("keychain: unexpected credential format")
	}
	return c.OAuth.AccessToken, nil
}

// ClaudeOAuth fetches exact utilisation windows. Never returns the token.
func ClaudeOAuth(ctx context.Context) ([]model.LimitStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tok, err := keychainToken(ctx)
	if err != nil {
		return nil, err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, oauthUsageURL, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("anthropic-beta", oauthBeta)
	req.Header.Set("User-Agent", "tokmon")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oauth usage: request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("oauth usage: HTTP %d", resp.StatusCode)
	}
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("oauth usage: bad JSON")
	}
	return parseOAuthUsage(raw, time.Now()), nil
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
