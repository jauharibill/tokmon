package demo

import (
	"os"
	"testing"
	"time"
)

// TOKMON_DEMO_HOME=dir go test ./internal/demo -run Write writes the demo
// history there (for trying tokmon without real logs: HOME=dir tokmon).
func TestWriteHome(t *testing.T) {
	home := os.Getenv("TOKMON_DEMO_HOME")
	if home == "" {
		home = t.TempDir()
	}
	if err := WriteHome(home, time.Now()); err != nil {
		t.Fatal(err)
	}
}
