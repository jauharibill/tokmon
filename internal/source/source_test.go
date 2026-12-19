package source_test

import (
	"math"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/pricing"
	. "github.com/jauharibill/tokmon/internal/source"
	"github.com/jauharibill/tokmon/internal/store"
)

func TestClaudeParse(t *testing.T) {
	res, err := NewClaude("").Parse("testdata/claude.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	// msg_1 twice (streaming), msg_2, msg_5 + its advisor iteration;
	// synthetic and truncated lines skipped.
	if len(res.Events) != 5 {
		t.Fatalf("want 5 raw events, got %d", len(res.Events))
	}
	adv := res.Events[4]
	if !adv.Advisor || adv.ID != "cc:msg_5:req_5:adv1" || adv.Model != "claude-opus-5-5" || adv.In != 84643 || adv.Out != 3666 {
		t.Fatalf("bad advisor event: %+v", adv)
	}
	if res.Events[3].Out != 421 || res.Events[3].Model != "claude-sonnet-5-5" {
		t.Fatalf("executor usage must stay top-level: %+v", res.Events[3])
	}
	e := res.Events[1]
	if e.ID != "cc:msg_1:req_1" || e.Out != 300 || e.Reasoning != 100 || e.CacheWrite1h != 1000 || e.CacheWrite != 0 || e.CacheRead != 20000 || e.In != 10 {
		t.Fatalf("bad msg_1 event: %+v", e)
	}
	f := res.Events[2]
	if !f.Fast || f.CacheWrite != 500 || f.Project != "/p/a" {
		t.Fatalf("bad msg_2 event: %+v", f)
	}
}

type fileSource struct {
	Source
	paths []string
}

func (f fileSource) Units() ([]string, error) { return f.paths, nil }

func TestStoreDedupeAndCost(t *testing.T) {
	prices := pricing.New(map[string]pricing.Price{
		"claude-opus-5-5":   {In: 4, Out: 20, CR: 0.2, CW: 5, CW1h: 8},
		"claude-sonnet-5-5": {In: 2, Out: 10, CR: 0.1, CW: 2.5},
	})
	src := fileSource{NewClaude(""), []string{"testdata/claude.jsonl"}}
	s := store.New([]Source{src}, prices, "")
	s.Refresh()
	evs := s.Events()
	if len(evs) != 4 {
		t.Fatalf("want 4 deduped events, got %d", len(evs))
	}
	// msg_1: 10*4 + 20000*0.2 + 1000*8 + 300*20 = 40+4000+8000+6000 = 18040 /1e6
	if got := evs[0].CostUSD; math.Abs(got-0.018040) > 1e-9 || evs[0].Out != 300 {
		t.Fatalf("msg_1 cost %v out %d", got, evs[0].Out)
	}
	// msg_2 fast: (100*2 + 500*2.5 + 50*10) *2 /1e6 = (200+1250+500)*2 = 3900
	if got := evs[1].CostUSD; math.Abs(got-0.0039) > 1e-9 {
		t.Fatalf("msg_2 cost %v", got)
	}
}

func TestCodexRecords(t *testing.T) {
	res, err := NewCodex("").Parse("testdata/codex_records.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 {
		t.Fatalf("want 2 records, got %d", len(res.Events))
	}
	e := res.Events[0]
	// cached is a subset of input; reasoning a subset of output.
	if e.In != 23314-10368 || e.CacheRead != 10368 || e.Out != 223 || e.Reasoning != 20 || e.Model != "gpt-6.1-sol" || e.Project != "/p/b" || e.Session != "sess-1" {
		t.Fatalf("bad codex event: %+v", e)
	}
	if e.TotalTokens() != 23537 {
		t.Fatalf("total tokens %d", e.TotalTokens())
	}
	if len(res.Limits) != 2 {
		t.Fatalf("want 2 limit windows, got %d", len(res.Limits))
	}
	l := res.Limits[0]
	if l.Window != "5h" || l.UsedPct != 12 || l.Plan != "plus" || res.Limits[1].Window != "weekly" {
		t.Fatalf("bad limits: %+v", res.Limits)
	}
}

func TestCodexTokenCountFallback(t *testing.T) {
	res, err := NewCodex("").Parse("testdata/codex_counts.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	// The repeated token_count (same running total) is not a new call.
	if len(res.Events) != 2 {
		t.Fatalf("want 2 events, got %d", len(res.Events))
	}
	var sum int64
	for _, e := range res.Events {
		sum += e.TotalTokens()
	}
	if sum != 3100 {
		t.Fatalf("token sum %d, want 3100", sum)
	}
}

func TestLimitAsOf(t *testing.T) {
	res, _ := NewCodex("").Parse("testdata/codex_records.jsonl")
	l := res.Limits[0]
	after := l.ResetsAt.Add(1)
	if got := l.AsOf(after); got.HasPct || got.Note == "" {
		t.Fatalf("expired window must read as unknown, got %+v", got)
	}
	if got := l.AsOf(l.ResetsAt.Add(-1)); got.UsedPct != 12 {
		t.Fatalf("live window changed: %v", got.UsedPct)
	}
	_ = model.LimitStatus{}
}

func TestOpencodeBothSchemas(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	db := filepath.Join(t.TempDir(), "opencode.db")
	ddl := `
CREATE TABLE message (id text primary key, session_id text, time_created integer, data text);
CREATE TABLE session_v2 (id text primary key, directory text);
CREATE TABLE session_message (id text primary key, session_id text, type text, time_created integer, data text);
INSERT INTO session_v2 VALUES ('s1','/w/app');
-- migrated: in both tables, must count once
INSERT INTO message VALUES ('m1','s1',1000,'{"role":"assistant","providerID":"p","modelID":"old-name","tokens":{"input":10,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}}');
INSERT INTO session_message VALUES ('m1','s1','assistant',1000,'{"model":{"id":"gpt-5.4-mini","providerID":"openai"},"time":{"created":1000},"tokens":{"input":10,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}}');
-- legacy only
INSERT INTO message VALUES ('m0','s1',500,'{"role":"assistant","providerID":"p","modelID":"gpt-5.4-mini","tokens":{"input":5,"output":1,"reasoning":0,"cache":{"read":0,"write":0}}}');
-- new only, plus a non-assistant row and a row without usage
INSERT INTO session_message VALUES ('m2','s1','assistant',2000,'{"model":{"id":"gpt-5.4-mini","providerID":"9router"},"time":{"created":2000,"completed":4500},"tokens":{"input":100,"output":20,"reasoning":5,"cache":{"read":300,"write":0}}}');
INSERT INTO session_message VALUES ('u1','s1','user',1500,'{}');
INSERT INTO session_message VALUES ('m3','s1','assistant',2500,'{"model":{"id":"x","providerID":"y"},"time":{"created":2500}}');
`
	if out, err := exec.Command("sqlite3", db, ddl).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v %s", err, out)
	}
	res, err := NewOpencode(t.TempDir()).Parse(db)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]model.UsageEvent{}
	for _, e := range res.Events {
		got[e.ID] = e
	}
	if len(got) != 3 {
		t.Fatalf("want m0,m1,m2, got %d: %+v", len(got), res.Events)
	}
	if e := got["oc:m2"]; e.In != 100 || e.Out != 25 || e.CacheRead != 300 || e.Project != "/w/app" || e.Model != "gpt-5.4-mini" {
		t.Fatalf("m2: %+v", e)
	}
	if got["oc:m1"].Model != "gpt-5.4-mini" { // new schema wins for migrated rows
		t.Fatalf("m1: %+v", got["oc:m1"])
	}
	// created/completed become a wall-clock duration, which turns into speed.
	if e := got["oc:m2"]; e.Duration != 2500*time.Millisecond || e.Speed() != 10 {
		t.Fatalf("m2 duration: %+v speed %v", e.Duration, e.Speed())
	}
	if e := got["oc:m1"]; e.Duration != 0 { // no completed logged
		t.Fatalf("m1 duration: %v", e.Duration)
	}
}

func TestStoreDisabledSource(t *testing.T) {
	src := fileSource{NewClaude(""), []string{"testdata/claude.jsonl"}}
	s := store.New([]Source{src}, pricing.New(nil), "")
	s.SetDisabled([]string{"claude-code"})
	s.Refresh()
	if n := len(s.Events()); n != 0 {
		t.Fatalf("disabled source not scanned, got %d events", n)
	}
	s.SetDisabled(nil)
	s.Refresh()
	if n := len(s.Events()); n != 4 {
		t.Fatalf("re-enabled: want 4 events, got %d", n)
	}
	// Switching off again keeps the parsed units (instant re-enable).
	s.SetDisabled([]string{"claude-code"})
	s.Refresh()
	s.SetDisabled(nil)
	if n := len(s.Events()); n != 4 {
		t.Fatalf("cached units dropped while disabled: %d", n)
	}
}
