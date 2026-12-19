package source_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jauharibill/tokmon/internal/source"
)

// pi and omp write one JSONL session: a header, model changes, then assistant
// messages that carry their own usage and cost.
func TestPiParse(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".pi", "agent", "sessions", "--Users-t-app--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	log := `{"type":"session","version":3,"id":"s1","timestamp":"2026-11-15T14:51:49.522Z","cwd":"/Users/t/app"}
{"type":"model_change","id":"c1","timestamp":"2026-11-15T14:51:54.790Z","provider":"anthropic","modelId":"claude-opus-4-8"}
{"type":"message","id":"m1","timestamp":"2026-11-15T14:52:03.362Z","message":{"role":"user","content":"hi"}}
{"type":"message","id":"m2","timestamp":"2026-11-15T14:52:04.024Z","message":{"role":"assistant","model":"claude-opus-4-8","provider":"anthropic","durationMs":2000,"usage":{"input":100,"output":20,"cacheRead":1000,"cacheWrite":50,"totalTokens":1170,"cost":{"total":0.0123}}}}
{"type":"message","id":"m3","timestamp":"2026-11-15T14:52:06.456Z","message":{"role":"assistant","model":"claude-opus-4-8","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"total":0}}}}
{"type":"custom","id":"x1","timestamp":"2026-11-15T14:52:07.000Z","customType":"note"}
{"type":"message","id":"m4","timestamp":"2026-11-15T14:53:00.000Z","message":{"role":"assistant","usage":{"input":5,"output":7,"totalTokens":12}}}
`
	if err := os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}

	src := source.NewPi(home)
	units, err := src.Units()
	if err != nil || len(units) != 1 {
		t.Fatalf("units: %v %v", units, err)
	}
	res, err := src.Parse(units[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 {
		t.Fatalf("events: %d %+v", len(res.Events), res.Events)
	}

	e := res.Events[0]
	if e.ID != "pi:m2" || e.Provider != "pi" || e.Model != "claude-opus-4-8" || e.Session != "s1" {
		t.Fatalf("event: %+v", e)
	}
	if e.In != 100 || e.CacheRead != 1000 || e.CacheWrite != 50 || e.Out != 20 {
		t.Fatalf("tokens: %+v", e)
	}
	if e.TotalTokens() != 1170 {
		t.Fatalf("total: %d", e.TotalTokens())
	}
	if e.ReportedCost != 0.0123 {
		t.Fatalf("reported cost: %v", e.ReportedCost)
	}
	if e.Duration != 2*time.Second || e.Speed() != 10 { // durationMs -> 20 tokens / 2s
		t.Fatalf("duration: %v speed %v", e.Duration, e.Speed())
	}
	if want := time.Date(2026, 11, 15, 14, 52, 4, 24000000, time.UTC); !e.Time.Equal(want) {
		t.Fatalf("time: %v", e.Time)
	}

	// A message without a model of its own falls back to the last model_change,
	// and a call with no logged cost leaves ReportedCost at zero.
	if e2 := res.Events[1]; e2.Model != "claude-opus-4-8" || e2.ReportedCost != 0 {
		t.Fatalf("fallback: %+v", e2)
	}
}

func TestOmpUsesSameFormat(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".omp", "agent", "sessions", "-tmp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	log := `{"type":"session","version":3,"id":"o1","timestamp":"2026-11-10T02:32:47.832Z","cwd":"/tmp"}
{"type":"model_change","id":"c1","timestamp":"2026-11-10T02:32:47.927Z","model":"commandcode/claude-sonnet-5"}
{"type":"message","id":"m1","timestamp":"2026-11-10T02:33:00.000Z","message":{"role":"assistant","duration":1.5,"usage":{"input":4,"output":781,"cacheRead":0,"cacheWrite":18610,"totalTokens":19395,"cost":{"total":0.0041}}}}
`
	if err := os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	// Lock files are not records.
	if err := os.WriteFile(filepath.Join(dir, ".s.jsonl.lock.os"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	src := source.NewOmp(home)
	if src.Name() != "omp" {
		t.Fatalf("name: %s", src.Name())
	}
	units, err := src.Units()
	if err != nil || len(units) != 1 {
		t.Fatalf("units: %v %v", units, err)
	}
	res, err := src.Parse(units[0])
	if err != nil || len(res.Events) != 1 {
		t.Fatalf("parse: %v %v", res.Events, err)
	}
	e := res.Events[0]
	if e.Provider != "omp" || e.Model != "commandcode/claude-sonnet-5" || e.Project != "/tmp" {
		t.Fatalf("event: %+v", e)
	}
	if e.CacheWrite != 18610 || e.ReportedCost != 0.0041 {
		t.Fatalf("fields: %+v", e)
	}
	if e.Duration != 1500*time.Millisecond || e.Speed() != 781.0/1.5 { // omp logs seconds
		t.Fatalf("duration: %v speed %v", e.Duration, e.Speed())
	}
}
