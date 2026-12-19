package limits

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/accounts"
	"github.com/jauharibill/tokmon/internal/model"
)

// ---- exact Codex limits via the ChatGPT usage endpoint (opt-in) ----
//
// EXPERIMENTAL: this is the call Codex CLI makes for its /status screen
// (codex-rs backend-client, GET {chatgpt_base_url}/wham/usage with the
// login's access token and ChatGPT-Account-Id). It is not a documented API.
// Codex logs only record the limits of whichever account ran last, and
// aswap profiles share one sessions/ folder, so this call is the only way
// to see each account separately.
//
// The login is read from $CODEX_HOME/auth.json, or from the keyring item
// Codex writes when cli_auth_credentials_store is "keyring" or "auto". The
// access token is kept in memory only and never refreshed by tokmon: a
// refresh would rotate the refresh token under Codex and sign it out.

// codexUsageURL is the usage endpoint (a variable so tests can point it at
// a local server).
var codexUsageURL = "https://chatgpt.com/backend-api/wham/usage"

const codexKeyringService = "Codex Auth"

type codexAuth struct {
	Mode   string  `json:"auth_mode"`
	APIKey *string `json:"OPENAI_API_KEY"`
	Tokens *struct {
		IDToken     json.RawMessage `json:"id_token"`
		AccessToken string          `json:"access_token"`
		AccountID   string          `json:"account_id"`
	} `json:"tokens"`
}

// codexLogin is what tokmon needs from a Codex login.
type codexLogin struct {
	access    string
	accountID string
	email     string
	plan      string
	expires   time.Time
	source    string
}

// readCodexLogin finds one account's login: auth.json first (Codex's
// default store), then its keyring item.
func readCodexLogin(ctx context.Context, home string, acct accounts.Account) (codexLogin, []string, error) {
	var notes []string
	file := filepath.Join(acct.Path(home), "auth.json")
	raw, err := os.ReadFile(file)
	src := file
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			notes = append(notes, file+": "+err.Error())
		}
		key := accounts.CodexKeyringAccount(home, acct)
		keychainMu.Lock()
		defer keychainMu.Unlock()
		kctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(kctx, "security", "find-generic-password", "-s", codexKeyringService, "-a", key, "-w")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, kerr := cmd.Output()
		src = fmt.Sprintf("keychain %q (account %s)", codexKeyringService, key)
		switch {
		case kctx.Err() != nil:
			return codexLogin{}, notes, errors.New("no answer to the macOS keychain prompt within 60s")
		case kerr != nil:
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = kerr.Error()
			}
			notes = append(notes, src+": "+msg)
			return codexLogin{}, notes, fmt.Errorf("no Codex login in %s or the keychain — run `codex login` with CODEX_HOME=%s", file, acct.Path(home))
		}
		raw = out
	}
	var a codexAuth
	if json.Unmarshal(bytes.TrimSpace(raw), &a) != nil {
		return codexLogin{}, notes, errors.New(src + ": not a Codex auth document")
	}
	if a.Tokens == nil || a.Tokens.AccessToken == "" {
		if a.APIKey != nil && *a.APIKey != "" {
			return codexLogin{}, notes, errors.New("signed in with an API key: API keys have no ChatGPT plan limits")
		}
		return codexLogin{}, notes, errors.New(src + ": no ChatGPT access token")
	}
	l := codexLogin{access: a.Tokens.AccessToken, accountID: a.Tokens.AccountID, source: src}
	var at struct {
		Exp int64 `json:"exp"`
	}
	if jwtClaims(a.Tokens.AccessToken, &at) && at.Exp > 0 {
		l.expires = time.Unix(at.Exp, 0)
	}
	// id_token is stored as the raw JWT string.
	var idt string
	if json.Unmarshal(a.Tokens.IDToken, &idt) == nil {
		var c struct {
			Email string `json:"email"`
			Auth  struct {
				Plan      string `json:"chatgpt_plan_type"`
				AccountID string `json:"chatgpt_account_id"`
			} `json:"https://api.openai.com/auth"`
		}
		if jwtClaims(idt, &c) {
			l.email, l.plan = c.Email, c.Auth.Plan
			if l.accountID == "" {
				l.accountID = c.Auth.AccountID
			}
		}
	}
	return l, notes, nil
}

// jwtClaims decodes a JWT's payload without verifying it (tokmon only
// reads its own user's expiry and plan from it).
func jwtClaims(tok string, v any) bool {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	return err == nil && json.Unmarshal(b, v) == nil
}

// CodexUsage fetches one Codex account's limit windows, step by step.
func CodexUsage(ctx context.Context, home string, acct accounts.Account) OAuthResult {
	r := OAuthResult{At: time.Now()}
	l, notes, err := readCodexLogin(ctx, home, acct)
	if err != nil {
		x := r.fail("credentials", err.Error()+noteSuffix(notes))
		x.NeedsUser = true
		return x
	}
	detail := "using " + l.source
	if l.plan != "" {
		detail += ", plan " + l.plan
	}
	if !l.expires.IsZero() {
		detail += ", access token expires " + l.expires.Local().Format("02 Jan 15:04")
	}
	r.step("credentials", true, detail)
	if !l.expires.IsZero() && time.Now().After(l.expires) {
		x := r.fail("credentials", "access token expired "+l.expires.Local().Format("02 Jan 15:04")+
			" — run Codex on this account once to refresh it (tokmon never refreshes tokens)")
		x.NeedsUser = true
		return x
	}

	hctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(hctx, http.MethodGet, codexUsageURL, nil)
	req.Header.Set("Authorization", "Bearer "+l.access)
	if l.accountID != "" {
		req.Header.Set("ChatGPT-Account-Id", l.accountID)
	}
	req.Header.Set("User-Agent", "tokmon")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return r.fail("usage endpoint", "request failed: "+strings.ReplaceAll(err.Error(), l.access, "<token>"))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	r.Status = resp.StatusCode
	if resp.StatusCode != 200 {
		r.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
		msg := fmt.Sprintf("HTTP %d", resp.StatusCode)
		switch resp.StatusCode {
		case 401:
			msg += " (token rejected — run Codex on this account once to refresh it, then retry)"
		case 403:
			msg += " (refused; the endpoint may not accept tokmon's request)"
		case 429:
			msg += " (rate limited)"
		}
		return r.fail("usage endpoint", msg)
	}
	r.step("usage endpoint", true, "HTTP 200 from "+codexUsageURL)
	r.Limits = parseCodexUsage(body, acct.Name, r.At)
	if len(r.Limits) == 0 {
		return r.fail("response", "no rate_limit windows in the response")
	}
	var ws []string
	for _, x := range r.Limits {
		ws = append(ws, fmt.Sprintf("%s %.0f%%", x.Window, x.UsedPct))
	}
	r.step("response", true, strings.Join(ws, ", "))
	return r
}

func noteSuffix(notes []string) string {
	if len(notes) == 0 {
		return ""
	}
	return " (" + strings.Join(notes, "; ") + ")"
}

type codexWindowJSON struct {
	UsedPercent        float64 `json:"used_percent"`
	LimitWindowSeconds int64   `json:"limit_window_seconds"`
	ResetAfterSeconds  int64   `json:"reset_after_seconds"`
	ResetAt            int64   `json:"reset_at"`
}

// parseCodexUsage reads the /wham/usage payload: plan_type and
// rate_limit.{primary_window, secondary_window}.
func parseCodexUsage(body []byte, account string, now time.Time) []model.LimitStatus {
	var p struct {
		Plan      string `json:"plan_type"`
		RateLimit *struct {
			Primary   *codexWindowJSON `json:"primary_window"`
			Secondary *codexWindowJSON `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if json.Unmarshal(body, &p) != nil || p.RateLimit == nil {
		return nil
	}
	var out []model.LimitStatus
	for _, w := range []*codexWindowJSON{p.RateLimit.Primary, p.RateLimit.Secondary} {
		if w == nil {
			continue
		}
		ls := model.LimitStatus{
			Provider: "codex",
			Account:  account,
			Window:   CodexWindowName(w.LimitWindowSeconds / 60),
			UsedPct:  w.UsedPercent,
			HasPct:   true,
			Source:   "exact",
			Plan:     p.Plan,
			Updated:  now,
		}
		switch {
		case w.ResetAt > 0:
			ls.ResetsAt = time.Unix(w.ResetAt, 0)
		case w.ResetAfterSeconds > 0:
			ls.ResetsAt = now.Add(time.Duration(w.ResetAfterSeconds) * time.Second)
		}
		out = append(out, ls)
	}
	return out
}

// CodexWindowName names a window by its length: "5h", "weekly", "30d"…
func CodexWindowName(min int64) string {
	switch {
	case min <= 0:
		return "?"
	case min%10080 == 0:
		if min == 10080 {
			return "weekly"
		}
		return strconv.FormatInt(min/10080, 10) + "w"
	case min%1440 == 0:
		return strconv.FormatInt(min/1440, 10) + "d"
	case min%60 == 0:
		return strconv.FormatInt(min/60, 10) + "h"
	}
	return strconv.FormatInt(min, 10) + "m"
}
