package pricing

import (
	"math"
	"testing"

	"github.com/jauharibill/tokmon/internal/model"
)

func TestEmbeddedHasCurrentModels(t *testing.T) {
	tb := Embedded()
	for _, m := range []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "gpt-6.1-sol", "gpt-6-luna"} {
		if _, ok := tb.Lookup(m); !ok {
			t.Errorf("missing price for %s", m)
		}
	}
	p, _ := tb.Lookup("claude-opus-5-5")
	if p.In != 4 || p.Out != 20 {
		t.Errorf("opus 5.5 price %+v, want $4/$20", p)
	}
}

func TestLookupNormalizes(t *testing.T) {
	tb := New(map[string]Price{"claude-opus-5": {In: 5, Out: 25}})
	for _, m := range []string{"cc/claude-opus-5", "anthropic/claude-opus-5", "claude-opus-5-20260101", "Claude-Opus-5"} {
		if _, ok := tb.Lookup(m); !ok {
			t.Errorf("lookup %q failed", m)
		}
	}
}

func TestApplyUnknownAndFree(t *testing.T) {
	tb := New(map[string]Price{})
	e := model.UsageEvent{Model: "round-robin", In: 100}
	tb.Apply(&e)
	if e.Priced {
		t.Fatal("unknown model must be unpriced, not $0")
	}
	f := model.UsageEvent{Model: "tencent/hy4-flash:free", In: 100}
	tb.Apply(&f)
	if !f.Priced || f.CostUSD != 0 {
		t.Fatal("free model should be priced at $0")
	}
}

func TestApplyDefaultsCacheRates(t *testing.T) {
	tb := New(map[string]Price{"m": {In: 10, Out: 10}})
	e := model.UsageEvent{Model: "m", CacheRead: 1e6, CacheWrite: 1e6, CacheWrite1h: 1e6}
	tb.Apply(&e)
	// 0.1x + 1.25x + 2x of $10
	if math.Abs(e.CostUSD-33.5) > 1e-9 {
		t.Fatalf("cost %v want 33.5", e.CostUSD)
	}
}
