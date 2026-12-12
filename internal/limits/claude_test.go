package limits

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
)

func TestClaudeBlocks(t *testing.T) {
	base := time.Date(2026, 12, 12, 8, 20, 0, 0, time.UTC)
	evs := []model.UsageEvent{
		{Provider: "claude-code", Model: "claude-opus-5-5", Time: base, In: 1, CostUSD: 1, Priced: true},
		{Provider: "claude-code", Model: "claude-opus-5-5", Time: base.Add(4 * time.Hour), In: 1, CostUSD: 1, Priced: true}, // same block (08:00-13:00)
		{Provider: "codex", Time: base.Add(4 * time.Hour), In: 99},                                                          // ignored
		{Provider: "claude-code", Model: "round-robin", Time: base.Add(5*time.Hour + time.Minute), In: 99},                  // router traffic ignored
		{Provider: "claude-code", Model: "claude-opus-5-5", Time: base.Add(5 * time.Hour), In: 1, CostUSD: 1, Priced: true}, // 13:20 -> new block 13:00
	}
	now := base.Add(6 * time.Hour)
	bs := ClaudeBlocks(evs, now)
	if len(bs) != 2 || bs[0].Totals.Calls != 2 || bs[1].Totals.Calls != 1 {
		t.Fatalf("blocks: %+v", bs)
	}
	if !bs[1].Active || bs[1].End != time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC) {
		t.Fatalf("active block wrong: %+v", bs[1])
	}
	est := ClaudeEstimate(evs, now, Config{ClaudeBlockCostLimit: 4})
	if !est.HasPct || est.UsedPct != 25 {
		t.Fatalf("estimate pct %v", est.UsedPct)
	}
}

func TestParseOAuthUsage(t *testing.T) {
	var raw map[string]json.RawMessage
	_ = json.Unmarshal([]byte(`{"five_hour":{"utilization":42.5,"resets_at":"2026-12-12T13:00:00Z"},"seven_day":{"utilization":10,"resets_at":"2026-12-15T00:00:00Z"},"seven_day_opus":null,"extra":{"foo":1}}`), &raw)
	ls := parseOAuthUsage(raw, time.Now())
	if len(ls) != 2 || ls[0].Window != "5h" || ls[0].UsedPct != 42.5 || ls[1].Window != "weekly" {
		t.Fatalf("parsed %+v", ls)
	}
}

func TestParseDump(t *testing.T) {
	out := `keychain: "/Users/x/Library/Keychains/login.keychain-db"
version: 512
class: "genp"
attributes:
    "acct"<blob>="old"
    "svce"<blob>="Claude Code-credentials"
keychain: "/Users/x/Library/Keychains/login.keychain-db"
class: "genp"
attributes:
    "acct"<blob>="x"
    "svce"<blob>=0x436C61756465  "Claude Code-credentials-1a2b3c4d"
keychain: "/Users/x/Library/Keychains/login.keychain-db"
class: "genp"
attributes:
    "acct"<blob>="x"
    "svce"<blob>="Some Other App"
`
	got := parseDump(out)
	if len(got) != 2 || got[0].account != "old" || got[1].service != "Claude Code-credentials-1a2b3c4d" || got[1].account != "x" {
		t.Fatalf("parseDump: %+v", got)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	if d := parseRetryAfter("120", now); d != 2*time.Minute {
		t.Fatalf("seconds: %v", d)
	}
	if d := parseRetryAfter("Sat, 12 Dec 2026 08:05:00 GMT", now); d != 5*time.Minute {
		t.Fatalf("date: %v", d)
	}
	if d := parseRetryAfter("", now); d != 0 {
		t.Fatalf("empty: %v", d)
	}
}
