package source

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/watch"
)

// PiLike reads pi and omp sessions, which share one format (omp is a fork of
// pi): a JSONL file per session under <home>/.<tool>/agent/sessions/<project>/.
//
// Every assistant message carries its own token counts and the cost the tool
// itself computed, so prices come from the log when they are present.
type PiLike struct{ name, root string }

// NewPi reads ~/.pi/agent/sessions.
func NewPi(home string) *PiLike {
	return &PiLike{name: "pi", root: filepath.Join(home, ".pi", "agent", "sessions")}
}

// NewOmp reads ~/.omp/agent/sessions.
func NewOmp(home string) *PiLike {
	return &PiLike{name: "omp", root: filepath.Join(home, ".omp", "agent", "sessions")}
}

func (p *PiLike) Name() string { return p.name }

func (p *PiLike) Units() ([]string, error) {
	var out []string
	err := filepath.WalkDir(p.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == p.root {
				return fs.SkipDir
			}
			return nil
		}
		// Sessions are ".jsonl"; lock files such as ".x.jsonl.lock.os" are not
		// records and must be ignored.
		if !d.IsDir() && strings.HasSuffix(path, ".jsonl") {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (p *PiLike) Fingerprint(path string) (string, error) { return statFingerprint(path) }

func (p *PiLike) WatchDirs() []watch.Target { return []watch.Target{{Path: p.root, Recurse: true}} }

// usage is the provider-neutral block pi/omp write per assistant message:
// totalTokens = input + output + cacheRead + cacheWrite. Reasoning tokens, if
// any, are already inside output. cost is the tool's own figure in USD.
type piUsage struct {
	Input       int64 `json:"input"`
	Output      int64 `json:"output"`
	CacheRead   int64 `json:"cacheRead"`
	CacheWrite  int64 `json:"cacheWrite"`
	TotalTokens int64 `json:"totalTokens"`
	Cost        *struct {
		Total float64 `json:"total"`
	} `json:"cost"`
}

type piMessage struct {
	Role       string   `json:"role"`
	Model      string   `json:"model"`
	Provider   string   `json:"provider"`
	DurationMs int64    `json:"durationMs"` // pi
	Duration   float64  `json:"duration"`   // omp, in seconds
	Usage      *piUsage `json:"usage"`
}

// piDuration is the wall-clock time of one message, in either spelling.
func (m piMessage) piDuration() time.Duration {
	switch {
	case m.DurationMs > 0:
		return time.Duration(m.DurationMs) * time.Millisecond
	case m.Duration > 0:
		return time.Duration(m.Duration * float64(time.Second))
	}
	return 0
}

type piLine struct {
	Type      string     `json:"type"`
	ID        string     `json:"id"`
	Timestamp string     `json:"timestamp"`
	Cwd       string     `json:"cwd"`
	ModelID   string     `json:"modelId"` // pi's model_change
	Model     string     `json:"model"`   // omp's model_change
	Message   *piMessage `json:"message"`
}

func (p *PiLike) Parse(path string) (Result, error) {
	var res Result
	session, cwd, lastModel := "", "", ""
	err := eachLine(path, func(b []byte) {
		var l piLine
		if json.Unmarshal(b, &l) != nil {
			return
		}
		switch l.Type {
		case "session":
			session, cwd = l.ID, l.Cwd
		case "model_change":
			if m := firstNonEmpty(l.ModelID, l.Model); m != "" {
				lastModel = m
			}
		case "message":
			m := l.Message
			if m == nil || m.Role != "assistant" || m.Usage == nil || m.Usage.TotalTokens == 0 {
				return
			}
			t, err := time.Parse(time.RFC3339Nano, l.Timestamp)
			if err != nil {
				return
			}
			u := m.Usage
			ev := model.UsageEvent{
				ID:         p.name + ":" + firstNonEmpty(l.ID, session+"@"+l.Timestamp),
				Time:       t,
				Provider:   p.name,
				Model:      firstNonEmpty(m.Model, lastModel),
				Session:    session,
				Project:    cwd,
				In:         u.Input,
				CacheRead:  u.CacheRead,
				CacheWrite: u.CacheWrite,
				Out:        u.Output,
				Duration:   m.piDuration(),
			}
			if u.Cost != nil && u.Cost.Total > 0 {
				ev.ReportedCost = u.Cost.Total
			}
			res.Events = append(res.Events, ev)
		}
	})
	return res, err
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
