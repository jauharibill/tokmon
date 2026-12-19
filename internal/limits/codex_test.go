package limits

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jauharibill/tokmon/internal/accounts"
)

func fakeJWT(claims map[string]any) string {
	b, _ := json.Marshal(claims)
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(b) + ".sig"
}

func writeCodexAuth(t *testing.T, dir string, access string) {
	t.Helper()
	id := fakeJWT(map[string]any{"email": "me@example.com",
		"https://api.openai.com/auth": map[string]any{"chatgpt_plan_type": "plus", "chatgpt_account_id": "acc-1"}})
	doc := map[string]any{"auth_mode": "chatgpt", "OPENAI_API_KEY": nil,
		"tokens": map[string]any{"id_token": id, "access_token": access, "refresh_token": "r", "account_id": "acc-1"}}
	b, _ := json.Marshal(doc)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCodexUsage(t *testing.T) {
	dir := t.TempDir()
	access := fakeJWT(map[string]any{"exp": time.Now().Add(time.Hour).Unix()})
	writeCodexAuth(t, dir, access)

	reset := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+access || r.Header.Get("ChatGPT-Account-Id") != "acc-1" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{"plan_type":"plus","rate_limit":{"allowed":true,"limit_reached":false,
		  "primary_window":{"used_percent":42,"limit_window_seconds":18000,"reset_after_seconds":7200,"reset_at":` +
			strconv.FormatInt(reset.Unix(), 10) + `},
		  "secondary_window":{"used_percent":7,"limit_window_seconds":604800,"reset_after_seconds":100,"reset_at":0}},
		  "credits":null}`))
	}))
	defer srv.Close()
	old := codexUsageURL
	codexUsageURL = srv.URL
	defer func() { codexUsageURL = old }()

	acct := accounts.Account{Provider: accounts.Codex, Name: "cx", Dir: dir}
	r := CodexUsage(context.Background(), "/nonexistent", acct)
	if r.Err != nil {
		t.Fatalf("err %v steps %+v", r.Err, r.Steps)
	}
	if len(r.Limits) != 2 {
		t.Fatalf("limits %+v", r.Limits)
	}
	p, s := r.Limits[0], r.Limits[1]
	if p.Window != "5h" || p.UsedPct != 42 || !p.ResetsAt.Equal(reset) || p.Account != "cx" || p.Plan != "plus" || p.Provider != "codex" {
		t.Fatalf("primary %+v", p)
	}
	if s.Window != "weekly" || s.ResetsAt.IsZero() { // reset_at 0 → from reset_after_seconds
		t.Fatalf("secondary %+v", s)
	}
	for _, st := range r.Steps {
		if strings.Contains(st.Detail, access) {
			t.Fatal("token leaked into diagnostics")
		}
	}
}

func TestCodexUsageExpiredToken(t *testing.T) {
	dir := t.TempDir()
	writeCodexAuth(t, dir, fakeJWT(map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}))
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()
	old := codexUsageURL
	codexUsageURL = srv.URL
	defer func() { codexUsageURL = old }()

	r := CodexUsage(context.Background(), "/nonexistent", accounts.Account{Provider: accounts.Codex, Name: "cx", Dir: dir})
	if r.Err == nil || !r.NeedsUser || called {
		t.Fatalf("expired token must not be sent: err=%v needsUser=%v called=%v", r.Err, r.NeedsUser, called)
	}
}

func TestCodexAPIKeyLogin(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"OPENAI_API_KEY":"sk-test"}`), 0o600)
	r := CodexUsage(context.Background(), "/nonexistent", accounts.Account{Provider: accounts.Codex, Name: "k", Dir: dir})
	if r.Err == nil || !strings.Contains(r.Err.Error(), "API key") || strings.Contains(r.Err.Error(), "sk-test") {
		t.Fatalf("err %v", r.Err)
	}
}
