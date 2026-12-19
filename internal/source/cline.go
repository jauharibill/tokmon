package source

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/watch"
)

// Cline reads the Cline CLI session transcripts under
// ~/.cline/data/sessions/<session>/<session>.messages.json. Each assistant
// message carries the model and the token metrics of that call; the sibling
// <session>.json holds the working directory.
type Cline struct{ root string }

func NewCline(home string) *Cline {
	return &Cline{root: filepath.Join(home, ".cline", "data", "sessions")}
}

func (c *Cline) Name() string { return "cline" }

func (c *Cline) Units() ([]string, error) {
	var out []string
	err := filepath.WalkDir(c.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == c.root {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(path, ".messages.json") {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Cline) Fingerprint(p string) (string, error) { return statFingerprint(p) }

func (c *Cline) WatchDirs() []watch.Target { return []watch.Target{{Path: c.root, Recurse: true}} }

type clineMetrics struct {
	InputTokens      int64   `json:"inputTokens"`
	OutputTokens     int64   `json:"outputTokens"`
	CacheReadTokens  int64   `json:"cacheReadTokens"`
	CacheWriteTokens int64   `json:"cacheWriteTokens"`
	Cost             float64 `json:"cost"`
	TotalCost        float64 `json:"totalCost"`
}

type clineMessage struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	TS        int64  `json:"ts"` // unix milliseconds
	ModelInfo *struct {
		ID       string `json:"id"`
		Provider string `json:"provider"`
	} `json:"modelInfo"`
	Metrics *clineMetrics `json:"metrics"`
}

type clineTranscript struct {
	SessionID string         `json:"sessionId"`
	Messages  []clineMessage `json:"messages"`
}

func (c *Cline) Parse(p string) (Result, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return Result{}, err
	}
	var tr clineTranscript
	if err := json.Unmarshal(b, &tr); err != nil {
		return Result{}, err
	}
	session := tr.SessionID
	if session == "" {
		session = strings.TrimSuffix(filepath.Base(p), ".messages.json")
	}
	project := ""
	if sb, err := os.ReadFile(strings.TrimSuffix(p, ".messages.json") + ".json"); err == nil {
		var meta struct {
			Cwd           string `json:"cwd"`
			WorkspaceRoot string `json:"workspace_root"`
		}
		if json.Unmarshal(sb, &meta) == nil {
			project = firstNonEmpty(meta.Cwd, meta.WorkspaceRoot)
		}
	}
	var res Result
	for _, m := range tr.Messages {
		if m.Role != "assistant" || m.Metrics == nil || m.TS <= 0 {
			continue
		}
		u := m.Metrics
		if u.InputTokens+u.OutputTokens+u.CacheReadTokens+u.CacheWriteTokens == 0 {
			continue
		}
		// Cline normalises inputTokens to the full prompt, cache reads/writes
		// included; tokmon keeps them disjoint.
		in := u.InputTokens - u.CacheReadTokens - u.CacheWriteTokens
		if in < 0 {
			in = 0
		}
		id := m.ID
		if id == "" {
			id = session + ":" + itoa(m.TS)
		}
		modelID := ""
		if m.ModelInfo != nil {
			modelID = m.ModelInfo.ID
		}
		cost := u.Cost
		if cost <= 0 {
			cost = u.TotalCost
		}
		res.Events = append(res.Events, model.UsageEvent{
			ID:           "cln:" + id,
			Time:         time.UnixMilli(m.TS),
			Provider:     "cline",
			Model:        modelID,
			Session:      session,
			Project:      project,
			In:           in,
			CacheRead:    u.CacheReadTokens,
			CacheWrite:   u.CacheWriteTokens,
			Out:          u.OutputTokens,
			ReportedCost: cost,
		})
	}
	return res, nil
}
