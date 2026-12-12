package app

import (
	"slices"
	"testing"
)

func TestParseSources(t *testing.T) {
	got, err := ParseSources("claude, oc,codex")
	if err != nil || !slices.Equal(got, []string{"claude-code", "opencode", "codex"}) {
		t.Fatalf("got %v %v", got, err)
	}
	if _, err := ParseSources("gemini"); err == nil {
		t.Fatal("want error for unknown source")
	}
	a := &App{Opts: Options{Sources: []string{"opencode"}}}
	if off := a.disabledList(); !slices.Equal(off, []string{"claude-code", "codex"}) {
		t.Fatalf("disabledList %v", off)
	}
}
