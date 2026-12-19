package source_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/source"
)

func TestHermesParse(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	home := t.TempDir()
	db := filepath.Join(home, ".hermes", "profiles", "work", "state.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	ddl := `
CREATE TABLE sessions (id TEXT PRIMARY KEY, cwd TEXT);
CREATE TABLE session_model_usage (
  session_id TEXT, model TEXT, billing_provider TEXT DEFAULT '', billing_base_url TEXT DEFAULT '',
  billing_mode TEXT DEFAULT '', task TEXT DEFAULT '', api_call_count INTEGER DEFAULT 0,
  input_tokens INTEGER DEFAULT 0, output_tokens INTEGER DEFAULT 0,
  cache_read_tokens INTEGER DEFAULT 0, cache_write_tokens INTEGER DEFAULT 0,
  reasoning_tokens INTEGER DEFAULT 0, estimated_cost_usd REAL DEFAULT 0,
  actual_cost_usd REAL DEFAULT 0, first_seen REAL, last_seen REAL);
INSERT INTO sessions VALUES ('s1','/w/app');
INSERT INTO session_model_usage (session_id, model, billing_provider, task, input_tokens, output_tokens, cache_read_tokens, reasoning_tokens, estimated_cost_usd, actual_cost_usd, first_seen, last_seen)
  VALUES ('s1','claude-sonnet-4','anthropic','', 100, 30, 500, 10, 0.5, 0.25, 1000, 2000.5);
INSERT INTO session_model_usage (session_id, model, billing_provider, task, input_tokens, last_seen)
  VALUES ('s1','empty','x','', 0, 2000);
INSERT INTO session_model_usage (session_id, model, billing_provider, task, input_tokens, last_seen)
  VALUES ('s2','no-time','x','', 10, 0);
`
	if out, err := exec.Command("sqlite3", db, ddl).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v %s", err, out)
	}
	src := source.NewHermes(home)
	units, err := src.Units()
	if err != nil || len(units) != 1 {
		t.Fatalf("units: %v %v", units, err)
	}
	res, err := src.Parse(units[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("events: %d %+v", len(res.Events), res.Events)
	}
	e := res.Events[0]
	if e.ID != "hm:work:s1:claude-sonnet-4:anthropic:::" {
		t.Fatalf("id: %q", e.ID)
	}
	if e.Provider != "hermes" || e.Model != "claude-sonnet-4" || e.Project != "/w/app" || e.Session != "s1" {
		t.Fatalf("event: %+v", e)
	}
	if e.In != 100 || e.Out != 30 || e.CacheRead != 500 || e.Reasoning != 10 {
		t.Fatalf("tokens: %+v", e)
	}
	if e.ReportedCost != 0.25 || e.Time.Unix() != 2000 {
		t.Fatalf("cost/time: %+v", e)
	}
}

func TestHermesOlderDBWithoutSessions(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	home := t.TempDir()
	db := filepath.Join(home, ".hermes", "state.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	ddl := `
CREATE TABLE session_model_usage (
  session_id TEXT, model TEXT, billing_provider TEXT DEFAULT '', billing_base_url TEXT DEFAULT '',
  billing_mode TEXT DEFAULT '', task TEXT DEFAULT '', api_call_count INTEGER DEFAULT 0,
  input_tokens INTEGER DEFAULT 0, output_tokens INTEGER DEFAULT 0,
  cache_read_tokens INTEGER DEFAULT 0, cache_write_tokens INTEGER DEFAULT 0,
  reasoning_tokens INTEGER DEFAULT 0, estimated_cost_usd REAL DEFAULT 0,
  actual_cost_usd REAL DEFAULT 0, first_seen REAL, last_seen REAL);
INSERT INTO session_model_usage (session_id, model, input_tokens, last_seen) VALUES ('s1','m',10,100);
`
	if out, err := exec.Command("sqlite3", db, ddl).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v %s", err, out)
	}
	res, err := source.NewHermes(home).Parse(db)
	if err != nil || len(res.Events) != 1 {
		t.Fatalf("events: %v %v", res.Events, err)
	}
	if res.Events[0].Project != "" || res.Events[0].ID != "hm:default:s1:m::::" {
		t.Fatalf("event: %+v", res.Events[0])
	}
}

func TestKiloParse(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	home := t.TempDir()
	db := filepath.Join(home, ".local", "share", "kilo", "kilo.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	ddl := `
CREATE TABLE session (id text primary key, directory text);
CREATE TABLE message (id text primary key, session_id text, time_created integer, data text);
INSERT INTO session VALUES ('s1','/w/app');
INSERT INTO message VALUES ('m1','s1',1000,'{"role":"assistant","providerID":"kilo","modelID":"kilo-auto/free","time":{"created":1000},"path":{"cwd":"/x"},"tokens":{"input":100,"output":20,"reasoning":5,"cache":{"read":300,"write":0}},"cost":0.01}');
INSERT INTO message VALUES ('u1','s1',1100,'{"role":"user"}');
INSERT INTO message VALUES ('m2','s1',1200,'{"role":"assistant","modelID":"x","tokens":{"input":0,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}');
`
	if out, err := exec.Command("sqlite3", db, ddl).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v %s", err, out)
	}
	src := source.NewKilo(home)
	units, err := src.Units()
	if err != nil || len(units) != 1 {
		t.Fatalf("units: %v %v", units, err)
	}
	res, err := src.Parse(units[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("events: %d", len(res.Events))
	}
	e := res.Events[0]
	if e.ID != "kc:m1" || e.Provider != "kilocode" || e.Model != "kilo-auto/free" || e.Project != "/w/app" {
		t.Fatalf("event: %+v", e)
	}
	if e.In != 100 || e.Out != 25 || e.Reasoning != 5 || e.CacheRead != 300 || e.ReportedCost != 0.01 {
		t.Fatalf("tokens: %+v", e)
	}
}

func TestClineParse(t *testing.T) {
	home := t.TempDir()
	sid := "1781390000000_abc"
	dir := filepath.Join(home, ".cline", "data", "sessions", sid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := `{"session_id":"1781390000000_abc","cwd":"/w/app","workspace_root":"/w"}`
	if err := os.WriteFile(filepath.Join(dir, sid+".json"), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	msgs := `{"version":1,"sessionId":"1781390000000_abc","messages":[
{"id":"a1","role":"assistant","ts":1781390203750,"modelInfo":{"id":"gpt-5","provider":"openai"},"metrics":{"inputTokens":3448,"outputTokens":539,"cacheReadTokens":1000,"cacheWriteTokens":200}},
{"id":"u1","role":"user","ts":1781390200000},
{"id":"a2","role":"assistant","ts":1781390204000,"metrics":{"inputTokens":0,"outputTokens":0}}
]}`
	if err := os.WriteFile(filepath.Join(dir, sid+".messages.json"), []byte(msgs), 0o644); err != nil {
		t.Fatal(err)
	}
	src := source.NewCline(home)
	units, err := src.Units()
	if err != nil || len(units) != 1 {
		t.Fatalf("units: %v %v", units, err)
	}
	res, err := src.Parse(units[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("events: %d", len(res.Events))
	}
	e := res.Events[0]
	if e.ID != "cln:a1" || e.Provider != "cline" || e.Model != "gpt-5" || e.Project != "/w/app" || e.Session != sid {
		t.Fatalf("event: %+v", e)
	}
	// inputTokens is the full prompt including cache read/write.
	if e.In != 2248 || e.CacheRead != 1000 || e.CacheWrite != 200 || e.Out != 539 {
		t.Fatalf("tokens: %+v", e)
	}
}

func TestQwenTokenUsage(t *testing.T) {
	home := t.TempDir()
	usageDir := filepath.Join(home, ".qwen", "usage")
	if err := os.MkdirAll(usageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := `{"schemaVersion":1,"id":"tr1","timestamp":"2026-11-15T10:00:00.000Z","localDate":"2026-11-15","localMonth":"2026-11","sessionId":"s1","model":"qwen3-coder-plus","inputTokens":1000,"outputTokens":50,"cachedTokens":600,"thoughtsTokens":20,"totalTokens":1070}
`
	if err := os.WriteFile(filepath.Join(usageDir, "token-usage-2026-11.jsonl"), []byte(rec), 0o644); err != nil {
		t.Fatal(err)
	}
	src := source.NewQwen(home)
	units, err := src.Units()
	if err != nil || len(units) != 1 {
		t.Fatalf("units: %v %v", units, err)
	}
	res, err := src.Parse(units[0])
	if err != nil || len(res.Events) != 1 {
		t.Fatalf("events: %v %v", res.Events, err)
	}
	e := res.Events[0]
	if e.ID != "qw:tr1" || e.Provider != "qwen" || e.Model != "qwen3-coder-plus" || e.Session != "s1" {
		t.Fatalf("event: %+v", e)
	}
	if e.In != 400 || e.CacheRead != 600 || e.Out != 70 || e.Reasoning != 20 {
		t.Fatalf("tokens: %+v", e)
	}
}

func TestQwenHistoryFallback(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".qwen")
	if err := os.MkdirAll(filepath.Join(root, "projects", "-w-app", "chats"), 0o755); err != nil {
		t.Fatal(err)
	}
	// No token-usage files: the session history record is used instead.
	line := `{"version":1,"sessionId":"s2","timestamp":1781390200000,"startTime":1781390100000,"project":"/w/app","models":{"qwen3-coder":{"requests":2,"inputTokens":1000,"outputTokens":80,"cachedTokens":200,"thoughtsTokens":10,"totalTokens":1090}}}
`
	if err := os.WriteFile(filepath.Join(root, "usage_record.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	src := source.NewQwen(home)
	units, err := src.Units()
	if err != nil || len(units) != 1 || filepath.Base(units[0]) != "usage_record.jsonl" {
		t.Fatalf("units: %v %v", units, err)
	}
	res, err := src.Parse(units[0])
	if err != nil || len(res.Events) != 1 {
		t.Fatalf("events: %v %v", res.Events, err)
	}
	e := res.Events[0]
	if e.Model != "qwen3-coder" || e.Project != "/w/app" || e.In != 800 || e.CacheRead != 200 || e.Out != 90 || e.Reasoning != 10 {
		t.Fatalf("event: %+v", e)
	}
}

func TestDeepseekParse(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".dsh", "sessions", "--w-app--", "session-s1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	log := `{"type":"session","version":4,"id":"session-s1","createdAt":1790774280000,"cwd":"/w/app"}
{"type":"assistant/message","seq":15,"time":1790774283804,"data":{"message":{"id":"m1","source":{"provider":"p","model":"deepseek-v4"}},"usage":{"inputTokens":2779,"outputTokens":96,"totalTokens":8668,"cacheReadTokens":5793}}}
{"type":"assistant/message","seq":16,"time":1790774283900,"data":{"message":{"id":"m2","source":{"provider":"p","model":"deepseek-v4"}},"usage":{"inputTokens":0,"outputTokens":0,"cacheReadTokens":0}}}
`
	var buf bytes.Buffer
	enc, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := enc.Write([]byte(log)); err != nil {
		t.Fatal(err)
	}
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "session.v4.jsonl.zstd")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	src := source.NewDeepseek(home)
	units, err := src.Units()
	if err != nil || len(units) != 1 {
		t.Fatalf("units: %v %v", units, err)
	}
	res, err := src.Parse(units[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("events: %d", len(res.Events))
	}
	e := res.Events[0]
	if e.ID != "ds:m1" || e.Provider != "deepseek" || e.Model != "deepseek-v4" || e.Project != "/w/app" || e.Session != "session-s1" {
		t.Fatalf("event: %+v", e)
	}
	if e.In != 2779 || e.CacheRead != 5793 || e.Out != 96 || e.TotalTokens() != 8668 {
		t.Fatalf("tokens: %+v", e)
	}
	_ = model.UsageEvent{}
}
