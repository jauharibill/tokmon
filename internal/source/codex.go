package source

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/watch"
)

// Codex reads Codex CLI rollouts: ~/.codex/sessions/YYYY/MM/DD/*.jsonl and
// archived ones, which Codex moves to ~/.codex/archived_sessions/.
type Codex struct{ roots []string }

func NewCodex(home string) *Codex {
	base := filepath.Join(home, ".codex")
	return &Codex{roots: []string{filepath.Join(base, "sessions"), filepath.Join(base, "archived_sessions")}}
}

func (c *Codex) Name() string { return "codex" }

func (c *Codex) Units() ([]string, error) {
	var out []string
	for _, root := range c.roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if p == root {
					return fs.SkipDir
				}
				return nil
			}
			if !d.IsDir() && strings.HasSuffix(p, ".jsonl") {
				out = append(out, p)
			}
			return nil
		})
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func (c *Codex) Fingerprint(p string) (string, error) { return statFingerprint(p) }

func (c *Codex) WatchDirs() []watch.Target {
	out := make([]watch.Target, len(c.roots))
	for i, root := range c.roots {
		out[i] = watch.Target{Path: root, Recurse: true}
	}
	return out
}

// OpenAI semantics: cached_input_tokens is a SUBSET of input_tokens, and
// reasoning_output_tokens is a SUBSET of output_tokens.
type codexUsage struct {
	Input      int64 `json:"input_tokens"`
	Cached     int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
	Reasoning  int64 `json:"reasoning_output_tokens"`
	Total      int64 `json:"total_tokens"`
}

type codexWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int64   `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

type codexLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type codexPayload struct {
	Type       string      `json:"type"`
	ID         string      `json:"id"`
	SessionID  string      `json:"session_id"`
	Cwd        string      `json:"cwd"`
	Model      string      `json:"model"`
	ResponseID string      `json:"response_id"`
	Usage      *codexUsage `json:"usage"`
	Info       *struct {
		Total *codexUsage `json:"total_token_usage"`
		Last  *codexUsage `json:"last_token_usage"`
	} `json:"info"`
	RateLimits *struct {
		Primary   *codexWindow `json:"primary"`
		Secondary *codexWindow `json:"secondary"`
		PlanType  string       `json:"plan_type"`
	} `json:"rate_limits"`
}

var codexKeys = [][]byte{
	[]byte(`"token_usage_record"`), []byte(`"token_count"`),
	[]byte(`"turn_context"`), []byte(`"session_meta"`),
}

func (c *Codex) Parse(p string) (Result, error) {
	var (
		res      Result
		records  []model.UsageEvent // token_usage_record: one per response
		counts   []model.UsageEvent // token_count fallback (older CLI versions)
		curModel string
		cwd      string
		session  string
		lastTot  int64 = -1
		limTime  time.Time
		limits   []model.LimitStatus
		// Fallback IDs use the file name, not the path: archiving moves the
		// rollout to another folder and must not count it twice.
		name = filepath.Base(p)
	)
	err := eachLine(p, func(line []byte) {
		hit := false
		for _, k := range codexKeys {
			if bytes.Contains(line, k) {
				hit = true
				break
			}
		}
		if !hit {
			return
		}
		var l codexLine
		if json.Unmarshal(line, &l) != nil {
			return
		}
		var pl codexPayload
		if json.Unmarshal(l.Payload, &pl) != nil {
			return
		}
		ts, tsErr := time.Parse(time.RFC3339Nano, l.Timestamp)
		if tsErr != nil && l.Type != "session_meta" && l.Type != "turn_context" {
			return // an event without a valid time would land in year 1
		}
		switch {
		case l.Type == "session_meta":
			session, cwd = pl.ID, pl.Cwd
		case l.Type == "turn_context":
			if pl.Model != "" {
				curModel = pl.Model
			}
			if pl.Cwd != "" {
				cwd = pl.Cwd
			}
		case l.Type == "token_usage_record" && pl.Usage != nil:
			if pl.SessionID != "" && session == "" {
				session = pl.SessionID
			}
			ev := codexEvent(*pl.Usage, ts, curModel, session, cwd)
			ev.ID = "cx:" + pl.ResponseID
			if pl.ResponseID == "" {
				ev.ID = "cx:" + name + ":" + l.Timestamp
			}
			records = append(records, ev)
		case l.Type == "event_msg" && pl.Type == "token_count":
			if pl.Info != nil && pl.Info.Last != nil && pl.Info.Total != nil {
				// token_count is re-emitted without a new call; only a change in
				// the running total marks a new response.
				if pl.Info.Total.Total != lastTot {
					lastTot = pl.Info.Total.Total
					ev := codexEvent(*pl.Info.Last, ts, curModel, session, cwd)
					ev.ID = "cx:" + name + ":" + itoa(int64(len(counts))) + ":" + l.Timestamp
					counts = append(counts, ev)
				}
			}
			if rl := pl.RateLimits; rl != nil && (rl.Primary != nil || rl.Secondary != nil) && !ts.Before(limTime) {
				limTime = ts
				limits = limits[:0]
				for _, w := range []*codexWindow{rl.Primary, rl.Secondary} {
					if w == nil {
						continue
					}
					limits = append(limits, model.LimitStatus{
						Provider: "codex",
						Window:   windowName(w.WindowMinutes),
						UsedPct:  w.UsedPercent,
						HasPct:   true,
						ResetsAt: time.Unix(w.ResetsAt, 0),
						Source:   "exact",
						Plan:     rl.PlanType,
						Updated:  ts,
					})
				}
			}
		}
	})
	if len(records) > 0 {
		res.Events = records
	} else {
		res.Events = counts
	}
	res.Limits = limits
	return res, err
}

func codexEvent(u codexUsage, ts time.Time, mdl, session, cwd string) model.UsageEvent {
	cached := min(u.Cached, u.Input)
	write := min(u.CacheWrite, u.Input-cached)
	return model.UsageEvent{
		Time:       ts,
		Provider:   "codex",
		Model:      mdl,
		Session:    session,
		Project:    cwd,
		In:         u.Input - cached - write,
		CacheRead:  cached,
		CacheWrite: write,
		Out:        u.Output, // reasoning already included
		Reasoning:  u.Reasoning,
	}
}

func windowName(min int64) string {
	switch {
	case min <= 0:
		return "?"
	case min%10080 == 0:
		if min == 10080 {
			return "weekly"
		}
		return itoa(min/10080) + "w"
	case min%1440 == 0:
		return itoa(min/1440) + "d"
	case min%60 == 0:
		return itoa(min/60) + "h"
	default:
		return itoa(min) + "m"
	}
}
