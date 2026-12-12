package source_test

import (
	"os/exec"
	"path/filepath"
	"testing"

	. "github.com/jauharibill/tokmon/internal/source"
)

func TestCopilotSchemaWithoutUsageTable(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	db := filepath.Join(t.TempDir(), "session-store.db")
	ddl := `CREATE TABLE sessions (id TEXT PRIMARY KEY, cwd TEXT); INSERT INTO sessions VALUES ('s1','/w');`
	if out, err := exec.Command("sqlite3", db, ddl).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v %s", err, out)
	}
	res, err := NewCopilot("").Parse(db)
	if err != nil || len(res.Events) != 0 {
		t.Fatalf("want no events and no error, got %v %v", res.Events, err)
	}
}

func TestCopilotParse(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	db := filepath.Join(t.TempDir(), "session-store.db")
	ddl := `
CREATE TABLE sessions (id TEXT PRIMARY KEY, cwd TEXT);
CREATE TABLE assistant_usage_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT, model TEXT, input_tokens INTEGER, output_tokens INTEGER,
  cache_read_tokens INTEGER, cache_write_tokens INTEGER, reasoning_tokens INTEGER,
  created_at TEXT);
INSERT INTO sessions VALUES ('s1','/w/app');
-- input_tokens includes cache reads; output_tokens includes reasoning
INSERT INTO assistant_usage_events VALUES (1,'s1','gpt-5-mini',25789,1226,25600,0,1088,'2026-08-15T08:49:56.368Z');
-- a call with no tokens at all is not a billed call
INSERT INTO assistant_usage_events VALUES (2,'s1','gpt-5-mini',0,0,0,0,0,'2026-08-15T08:49:57.000Z');
`
	if out, err := exec.Command("sqlite3", db, ddl).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v %s", err, out)
	}
	res, err := NewCopilot("").Parse(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("want 1 event, got %d", len(res.Events))
	}
	e := res.Events[0]
	if e.ID != "cp:1" || e.Provider != "copilot" || e.Model != "gpt-5-mini" || e.Project != "/w/app" || e.Session != "s1" {
		t.Fatalf("bad event identity: %+v", e)
	}
	if e.In != 189 || e.CacheRead != 25600 || e.Out != 1226 || e.Reasoning != 1088 {
		t.Fatalf("want disjoint input and output-with-reasoning, got %+v", e)
	}
	if e.Time.UTC().Format("2006-01-02T15:04:05Z") != "2026-08-15T08:49:56Z" {
		t.Fatalf("bad time: %v", e.Time)
	}
}
