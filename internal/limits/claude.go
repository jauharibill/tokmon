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
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jauharibill/tokmon/internal/accounts"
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
	ClaudeBlockTokenLimit int64    `json:"claude_block_token_limit"`
	ClaudeBlockCostLimit  float64  `json:"claude_block_cost_limit"`
	ClaudeOAuth           bool     `json:"claude_oauth"`               // read exact limits via OAuth
	DisabledSources       []string `json:"disabled_sources,omitempty"` // claude-code, codex, opencode
	// ClaudeOAuthInterval is how often (seconds) the usage endpoint is
	// called, shared by every tokmon process. Default 300, minimum 60.
	ClaudeOAuthInterval int `json:"claude_oauth_interval_sec,omitempty"`
	// UpdateCheck turns the daily check for a new tokmon release on or off
	// (nil = on).
	UpdateCheck *bool `json:"update_check,omitempty"`
	// CodexUsageAPI reads exact Codex limits per account from the ChatGPT
	// usage endpoint instead of the latest value found in the logs.
	CodexUsageAPI bool `json:"codex_usage_api,omitempty"`
	// Accounts adds Claude Code / Codex accounts kept in other config
	// directories (aswap profiles are found without this).
	Accounts []accounts.ConfigEntry `json:"accounts,omitempty"`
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
	// Status is the HTTP status of the usage call (0 when not reached);
	// RetryAfter is the server's Retry-After hint, if any.
	Status     int
	RetryAfter time.Duration
}

// Access tokens are kept in memory (never on disk), one per account, so the
// keychain is read once, not every minute. A token is dropped when it
// expires or the endpoint rejects it.
var (
	tokMu    sync.Mutex
	tokCache = map[string]claudeCreds{}
)

func cachedCreds(id string) (claudeCreds, bool) {
	tokMu.Lock()
	defer tokMu.Unlock()
	c := tokCache[id]
	if c.OAuth.AccessToken == "" {
		return c, false
	}
	if c.OAuth.ExpiresAt > 0 && time.Now().Add(time.Minute).After(time.UnixMilli(c.OAuth.ExpiresAt)) {
		return c, false
	}
	return c, true
}

func setCreds(id string, c claudeCreds) {
	tokMu.Lock()
	if c.OAuth.AccessToken == "" {
		delete(tokCache, id)
	} else {
		tokCache[id] = c
	}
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

// credSource is one place Claude Code may keep its OAuth credentials.
type credSource struct {
	service, account string // keychain item
	file             string // or a JSON file
}

func (c credSource) String() string {
	if c.file != "" {
		return c.file
	}
	if c.account != "" {
		return fmt.Sprintf("keychain %q (account %s)", c.service, c.account)
	}
	return fmt.Sprintf("keychain %q", c.service)
}

var (
	dumpAttr = regexp.MustCompile(`^\s*"(svce|acct)"<blob>=(?:"(.*)"|0x[0-9A-Fa-f]+\s+"(.*)")\s*$`)
)

// KeychainServices lists the services of Claude Code credential items by
// their attributes only (`security dump-keychain` without -d never prints
// secrets). Diagnostics use it to point out items no known account owns.
func KeychainServices(ctx context.Context) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range keychainItems(ctx) {
		if !seen[c.service] {
			seen[c.service] = true
			out = append(out, c.service)
		}
	}
	return out
}

func keychainItems(ctx context.Context) []credSource {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "security", "dump-keychain").Output()
	if err != nil {
		return nil
	}
	return parseDump(string(out))
}

// parseDump picks Claude Code credential items out of dump-keychain output.
func parseDump(out string) []credSource {
	var res []credSource
	seen := map[credSource]bool{}
	var cur credSource
	flush := func() {
		if strings.HasPrefix(cur.service, "Claude Code") && strings.Contains(cur.service, "credentials") && !seen[cur] {
			seen[cur] = true
			res = append(res, cur)
		}
		cur = credSource{}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "keychain: ") {
			flush()
			continue
		}
		m := dumpAttr.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		v := m[2] + m[3]
		if m[1] == "svce" {
			cur.service = v
		} else {
			cur.account = v
		}
	}
	flush()
	return res
}

// keychainMu serialises Keychain reads, so two refreshes never put two
// macOS access prompts on screen at once.
var keychainMu sync.Mutex

func readSource(ctx context.Context, src credSource) (claudeCreds, error) {
	var raw []byte
	if src.file == "" {
		keychainMu.Lock()
		defer keychainMu.Unlock()
	}
	if src.file != "" {
		b, err := os.ReadFile(src.file)
		if err != nil {
			return claudeCreds{}, err
		}
		raw = b
	} else {
		args := []string{"find-generic-password", "-s", src.service}
		if src.account != "" {
			args = append(args, "-a", src.account)
		}
		cmd := exec.CommandContext(ctx, "security", append(args, "-w")...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if ctx.Err() != nil {
			return claudeCreds{}, errors.New("no answer to the macOS keychain prompt within 60s")
		}
		if err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = err.Error()
			}
			return claudeCreds{}, errors.New(msg)
		}
		raw = out
	}
	var c claudeCreds
	if json.Unmarshal(bytes.TrimSpace(raw), &c) != nil || c.OAuth.AccessToken == "" {
		return claudeCreds{}, errors.New("no claudeAiOauth.accessToken")
	}
	return c, nil
}

func (c claudeCreds) expiry() time.Time {
	if c.OAuth.ExpiresAt == 0 {
		return time.Time{}
	}
	return time.UnixMilli(c.OAuth.ExpiresAt)
}

func (c claudeCreds) valid(now time.Time) bool {
	e := c.expiry()
	return e.IsZero() || now.Before(e)
}

// readKeychain finds the credentials of one account. Only that account's
// own places are read: its keychain item (see accounts.ClaudeKeychainService)
// and its .credentials.json. Other "Claude Code-credentials-…" items belong
// to other accounts, so they are never used as a fallback: that would show
// one account's limits under another's name.
func readKeychain(ctx context.Context, home string, acct accounts.Account, r *OAuthResult) (claudeCreds, *OAuthResult) {
	fail := func(name, detail string) (claudeCreds, *OAuthResult) {
		x := r.fail(name, detail)
		return claudeCreds{}, &x
	}
	kctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	service := accounts.ClaudeKeychainService(acct)
	// Claude Code writes the item under the login user's account; a bare
	// service lookup can return a stale item from another user instead.
	var cands []credSource
	if u := os.Getenv("USER"); u != "" {
		cands = append(cands, credSource{service: service, account: u})
	}
	cands = append(cands,
		credSource{service: service},
		credSource{file: filepath.Join(acct.Path(home), ".credentials.json")})

	var best claudeCreds
	var bestSrc credSource
	var notes []string
	for _, src := range cands {
		c, err := readSource(kctx, src)
		switch {
		case err != nil:
			if src.file == "" || !errors.Is(err, os.ErrNotExist) {
				notes = append(notes, src.String()+": "+err.Error())
			}
		case !c.valid(time.Now()):
			notes = append(notes, src.String()+": expired "+c.expiry().Local().Format("02 Jan 15:04"))
		case best.OAuth.AccessToken == "" || (!best.expiry().IsZero() && (c.expiry().IsZero() || c.expiry().After(best.expiry()))):
			best, bestSrc = c, src
		}
		if best.OAuth.AccessToken != "" {
			break // the first usable place wins; later ones are fallbacks
		}
	}
	if best.OAuth.AccessToken == "" {
		if len(notes) == 0 {
			notes = append(notes, "no credentials in keychain item "+strconv.Quote(service)+" or "+cands[len(cands)-1].file)
		}
		hint := " · if Claude Code works, run /login in it once so it writes fresh credentials"
		if !acct.Default() {
			hint = " · run Claude Code with CLAUDE_CONFIG_DIR=" + acct.Dir + " (or `aswap run --profile <name>`) once; it refreshes the token, tokmon never does"
		}
		return fail("credentials", "no valid token found — "+strings.Join(notes, "; ")+hint)
	}
	r.step("keychain", true, "using "+bestSrc.String())
	detail := fmt.Sprintf("access token present (%d chars)", len(best.OAuth.AccessToken))
	if best.OAuth.SubscriptionType != "" {
		detail += ", plan " + best.OAuth.SubscriptionType
	}
	if e := best.expiry(); !e.IsZero() {
		detail += ", expires " + e.Local().Format("02 Jan 15:04")
	}
	r.step("credentials", true, detail)
	return best, nil
}

// ClaudeOAuth fetches exact utilisation windows of the default account.
func ClaudeOAuth(ctx context.Context) OAuthResult {
	home, _ := os.UserHomeDir()
	return ClaudeOAuthFor(ctx, home, accounts.Account{Provider: accounts.Claude, Name: accounts.Main})
}

// claudeUsageURL is the usage endpoint (a variable so tests can point it at
// a local server).
var claudeUsageURL = oauthUsageURL

// ClaudeOAuthFor fetches exact utilisation windows of one account, step by
// step. macOS may ask once per account to allow `security` to read its
// Claude Code item ("Always Allow"). The token is used as found; tokmon
// never refreshes it.
func ClaudeOAuthFor(ctx context.Context, home string, acct accounts.Account) OAuthResult {
	r := OAuthResult{At: time.Now()}
	id := acct.ID()

	c, ok := cachedCreds(id)
	if ok {
		r.step("keychain", true, "token cached in memory from an earlier read")
	} else {
		var fail *OAuthResult
		c, fail = readKeychain(ctx, home, acct, &r)
		if fail != nil {
			fail.NeedsUser = true
			return *fail
		}
		setCreds(id, c)
	}

	hctx, hcancel := context.WithTimeout(ctx, 15*time.Second)
	defer hcancel()
	req, _ := http.NewRequestWithContext(hctx, http.MethodGet, claudeUsageURL, nil)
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
	r.Status = resp.StatusCode
	if resp.StatusCode != 200 {
		r.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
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
		if resp.StatusCode == 429 {
			msg += " (rate limited"
			if r.RetryAfter > 0 {
				msg += ", retry after " + r.RetryAfter.Round(time.Second).String()
			}
			msg += ")"
		}
		if resp.StatusCode == 401 {
			setCreds(id, claudeCreds{}) // re-read the keychain next time
			msg += " (token rejected — send a prompt in Claude Code on this account to refresh it, then retry)"
		}
		return r.fail("usage endpoint", msg)
	}
	r.step("usage endpoint", true, "HTTP 200 from "+claudeUsageURL)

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
	for i := range r.Limits {
		r.Limits[i].Account = acct.Name
		r.Limits[i].Plan = c.OAuth.SubscriptionType
		ws = append(ws, fmt.Sprintf("%s %.0f%%", r.Limits[i].Window, r.Limits[i].UsedPct))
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

// parseRetryAfter reads a Retry-After header (seconds or an HTTP date).
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}
