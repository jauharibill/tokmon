package accounts

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiscover(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ASWAP_HOME", "")
	if err := os.MkdirAll(filepath.Join(home, ".aswap"), 0o700); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(home, ".aswap", "profiles", "work")
	cfg := `{"profiles":[
	 {"name":"main"},
	 {"name":"work","dir":"` + work + `"},
	 {"name":"dup","dir":"` + filepath.Join(home, ".claude") + `"},
	 {"name":"cx","provider":"codex","dir":"` + filepath.Join(home, ".aswap", "codex", "cx") + `"},
	 {"name":"oc","provider":"opencode","integration":"opencode","credential":"x"}]}`
	if err := os.WriteFile(filepath.Join(home, ".aswap", "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Discover(home, []ConfigEntry{
		{Provider: "claude", Name: "side", Dir: "~/side-claude"},
		{Provider: "claude", Name: "work-again", Dir: work}, // same dir as aswap's work: first name wins
		{Provider: "gemini", Name: "nope", Dir: "/x"},
	})
	want := []string{"claude-code/main", "codex/main", "claude-code/side", "claude-code/work-again", "codex/cx"}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, w := range want {
		if got[i].ID() != w {
			t.Fatalf("[%d] = %s, want %s (all: %+v)", i, got[i].ID(), w, got)
		}
	}
	if got[2].Dir != filepath.Join(home, "side-claude") || got[2].From != "config" {
		t.Fatalf("~ not expanded: %+v", got[2])
	}
	if got[4].From != "aswap" {
		t.Fatalf("from: %+v", got[4])
	}
	if n := len(Of(got, Codex)); n != 2 {
		t.Fatalf("codex accounts: %d", n)
	}
}

func TestDiscoverWithoutAswap(t *testing.T) {
	t.Setenv("ASWAP_HOME", "")
	got := Discover(t.TempDir(), nil)
	if len(got) != 2 || !got[0].Default() || !got[1].Default() {
		t.Fatalf("got %+v", got)
	}
}

func TestStoreKeys(t *testing.T) {
	main := Account{Provider: Claude, Name: Main}
	if s := ClaudeKeychainService(main); s != "Claude Code-credentials" {
		t.Fatalf("main: %s", s)
	}
	work := Account{Provider: Claude, Name: "work", Dir: "/home/me/.aswap/profiles/work"}
	// sha256("/home/me/.aswap/profiles/work") starts 25638149bd33951e.
	if s := ClaudeKeychainService(work); s != "Claude Code-credentials-25638149" {
		t.Fatalf("work: %s", s)
	}
	cx := Account{Provider: Codex, Name: "cx", Dir: "/home/me/.aswap/profiles/work"}
	if k := CodexKeyringAccount("/home/me", cx); k != "cli|25638149bd33951e" {
		t.Fatalf("codex: %s", k)
	}
}

func TestClaudeEmail(t *testing.T) {
	dir := t.TempDir()
	a := Account{Provider: Claude, Name: "w", Dir: dir}
	if e := ClaudeEmail("/nonexistent", a); e != "" {
		t.Fatalf("no file: %q", e)
	}
	_ = os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(`{"oauthAccount":{"emailAddress":"me@example.com"},"other":1}`), 0o600)
	if e := ClaudeEmail("/nonexistent", a); e != "me@example.com" {
		t.Fatalf("email: %q", e)
	}
}
