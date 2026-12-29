// Package pricing turns token counts into API-equivalent USD cost.
//
// The embedded prices.json is a trimmed copy of LiteLLM's
// model_prices_and_context_window.json (USD per 1M tokens). `tokmon prices
// update` downloads a fresh copy into the cache dir, which then wins.
package pricing

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
)

//go:embed prices.json
var embedded []byte

// Price is USD per 1M tokens. Zero cache fields fall back to provider rules.
type Price struct {
	In   float64 `json:"in"`
	Out  float64 `json:"out"`
	CR   float64 `json:"cr,omitempty"`   // cache read
	CW   float64 `json:"cw,omitempty"`   // cache write (5m)
	CW1h float64 `json:"cw1h,omitempty"` // cache write (1h)
}

// Table maps a normalised model id to its price.
type Table struct {
	prices map[string]Price
	Source string
}

const liteLLMURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

// CachePath is where `prices update` stores the downloaded table.
func CachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".cache")
	}
	return filepath.Join(dir, "tokmon", "prices.json")
}

// Load returns the cached table if present, else the embedded one.
func Load() *Table {
	if b, err := os.ReadFile(CachePath()); err == nil {
		var m map[string]Price
		if json.Unmarshal(b, &m) == nil && len(m) > 0 {
			return &Table{prices: m, Source: CachePath()}
		}
	}
	return Embedded()
}

// Embedded returns the table compiled into the binary.
func Embedded() *Table {
	var m map[string]Price
	if err := json.Unmarshal(embedded, &m); err != nil {
		panic(fmt.Sprintf("embedded prices.json: %v", err))
	}
	return &Table{prices: m, Source: "embedded"}
}

// New builds a table from a map (tests).
func New(m map[string]Price) *Table { return &Table{prices: m, Source: "test"} }

var dateSuffix = regexp.MustCompile(`-\d{8}$`)

// Normalize strips router prefixes ("cc/", "cx/", "openai/") and date suffixes.
func Normalize(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	m = strings.TrimSuffix(m, ":free")
	return m
}

// Lookup finds the price for a model id, trying a few spellings.
func (t *Table) Lookup(modelID string) (Price, bool) {
	n := Normalize(modelID)
	for _, k := range []string{n, dateSuffix.ReplaceAllString(n, "")} {
		if p, ok := t.prices[k]; ok {
			return p, true
		}
	}
	return Price{}, false
}

// IsFree reports router model ids that are explicitly free tiers.
func IsFree(m string) bool {
	m = strings.ToLower(m)
	return strings.HasSuffix(m, ":free") || strings.HasSuffix(m, "-free")
}

// Apply sets CostUSD/Priced on the event.
func (t *Table) Apply(e *model.UsageEvent) {
	if IsFree(e.Model) {
		e.CostUSD, e.Priced = 0, true
		return
	}
	p, ok := t.Lookup(e.Model)
	if !ok {
		e.Priced = false
		e.CostUSD = 0
		return
	}
	cr := p.CR
	if cr == 0 {
		cr = p.In * 0.1
	}
	cw := p.CW
	if cw == 0 {
		cw = p.In * 1.25
	}
	cw1h := p.CW1h
	if cw1h == 0 {
		cw1h = p.In * 2
	}
	cost := float64(e.In)*p.In +
		float64(e.CacheRead)*cr +
		float64(e.CacheWrite)*cw +
		float64(e.CacheWrite1h)*cw1h +
		float64(e.Out)*p.Out
	cost /= 1e6
	if e.Fast {
		cost *= 2
	}
	e.CostUSD = cost
	e.Priced = true
}

// Update downloads the LiteLLM table, trims it, and writes it to CachePath.
func Update() (int, error) {
	c := &http.Client{Timeout: 60 * time.Second}
	resp, err := c.Get(liteLLMURL)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("download prices: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return 0, err
	}
	m, err := Trim(b)
	if err != nil {
		return 0, err
	}
	out, _ := json.MarshalIndent(m, "", " ")
	if err := os.MkdirAll(filepath.Dir(CachePath()), 0o755); err != nil {
		return 0, err
	}
	return len(m), os.WriteFile(CachePath(), out, 0o644)
}

// Trim converts a LiteLLM price file into our compact per-1M format.
func Trim(raw []byte) (map[string]Price, error) {
	var d map[string]json.RawMessage
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, err
	}
	type llm struct {
		Provider string   `json:"litellm_provider"`
		Mode     string   `json:"mode"`
		In       *float64 `json:"input_cost_per_token"`
		Out      *float64 `json:"output_cost_per_token"`
		CR       *float64 `json:"cache_read_input_token_cost"`
		CW       *float64 `json:"cache_creation_input_token_cost"`
		CW1h     *float64 `json:"cache_creation_input_token_cost_above_1hr"`
	}
	keep := map[string]bool{"anthropic": true, "openai": true, "gemini": true, "deepseek": true, "xai": true, "mistral": true}
	out := map[string]Price{}
	for k, v := range d {
		var e llm
		if json.Unmarshal(v, &e) != nil || !keep[e.Provider] || e.In == nil || e.Out == nil {
			continue
		}
		if e.Mode != "" && e.Mode != "chat" && e.Mode != "responses" {
			continue
		}
		p := Price{In: *e.In * 1e6, Out: *e.Out * 1e6}
		if e.CR != nil {
			p.CR = *e.CR * 1e6
		}
		if e.CW != nil {
			p.CW = *e.CW * 1e6
		}
		if e.CW1h != nil {
			p.CW1h = *e.CW1h * 1e6
		}
		out[Normalize(k)] = p
	}
	return out, nil
}
