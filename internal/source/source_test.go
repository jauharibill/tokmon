package source_test

import (
	"math"
	"testing"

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
