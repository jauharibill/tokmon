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

// Claude reads Claude Code transcripts: ~/.claude/projects/**/*.jsonl
// (subagent transcripts live in <session>/subagents/*.jsonl).
type Claude struct{ root string }

func NewClaude(home string) *Claude {
	return &Claude{root: filepath.Join(home, ".claude", "projects")}
}

func (c *Claude) Name() string { return "claude-code" }

func (c *Claude) Units() ([]string, error) {
	var out []string
	err := filepath.WalkDir(c.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == c.root {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(p, ".jsonl") {
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

func (c *Claude) Fingerprint(p string) (string, error) { return statFingerprint(p) }

func (c *Claude) WatchDirs() []watch.Target { return []watch.Target{{Path: c.root, Recurse: true}} }

type claudeLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	RequestID string `json:"requestId"`
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Advisor   string `json:"advisorModel"`
	Message   struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			Input         int64 `json:"input_tokens"`
			Output        int64 `json:"output_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			CacheSplit    *struct {
				M5 int64 `json:"ephemeral_5m_input_tokens"`
				H1 int64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
			Details *struct {
				Thinking int64 `json:"thinking_tokens"`
			} `json:"output_tokens_details"`
			Speed      string `json:"speed"`
			Iterations []struct {
				Type        string `json:"type"`
				Model       string `json:"model"`
				Input       int64  `json:"input_tokens"`
				Output      int64  `json:"output_tokens"`
				CacheRead   int64  `json:"cache_read_input_tokens"`
				CacheCreate int64  `json:"cache_creation_input_tokens"`
			} `json:"iterations"`
		} `json:"usage"`
	} `json:"message"`
}

var (
	kwAssistant = []byte(`"assistant"`)
	kwUsage     = []byte(`"usage"`)
)

func (c *Claude) Parse(p string) (Result, error) {
	var res Result
	err := eachLine(p, func(line []byte) {
		if !bytes.Contains(line, kwUsage) || !bytes.Contains(line, kwAssistant) {
			return
		}
		res.Events = append(res.Events, parseClaudeLine(line)...)
	})
	return res, err
}

// parseClaudeLine returns the main call and, when the advisor tool ran,
// one extra event per advisor iteration: the top-level usage only sums the
// executor's "message" iterations, advisor tokens are billed on top.
func parseClaudeLine(line []byte) []model.UsageEvent {
	var l claudeLine
	if json.Unmarshal(line, &l) != nil || l.Type != "assistant" || l.Message.Usage == nil {
		return nil
	}
	u := l.Message.Usage
	if l.Message.Model == "" || l.Message.Model == "<synthetic>" {
		return nil
	}
	if u.Input+u.Output+u.CacheCreation+u.CacheRead == 0 {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, l.Timestamp)
	if err != nil {
		return nil
	}
	ev := model.UsageEvent{
		Time:      t,
		Provider:  "claude-code",
		Model:     l.Message.Model,
		Session:   l.SessionID,
		Project:   l.Cwd,
		In:        u.Input,
		CacheRead: u.CacheRead,
		Out:       u.Output, // thinking tokens are already inside output_tokens
		Fast:      u.Speed == "fast",
	}
	if u.Details != nil {
		ev.Reasoning = u.Details.Thinking
	}
	if s := u.CacheSplit; s != nil && s.M5+s.H1 == u.CacheCreation {
		ev.CacheWrite, ev.CacheWrite1h = s.M5, s.H1
	} else {
		ev.CacheWrite = u.CacheCreation
	}
	// One response is written as several lines (one per content block) that
	// share message.id; resumed sessions copy lines into new files. Dedupe on it.
	switch {
	case l.Message.ID != "" && l.RequestID != "":
		ev.ID = "cc:" + l.Message.ID + ":" + l.RequestID
	case l.Message.ID != "":
		ev.ID = "cc:" + l.Message.ID
	default:
		ev.ID = "cc:" + l.SessionID + ":" + l.Timestamp
	}
	out := []model.UsageEvent{ev}
	adv := 0
	for _, it := range u.Iterations {
		if it.Type != "advisor_message" {
			continue
		}
		adv++
		mdl := it.Model
		if mdl == "" {
			mdl = l.Advisor
		}
		if mdl == "" {
			mdl = l.Message.Model
		}
		out = append(out, model.UsageEvent{
			ID:         ev.ID + ":adv" + itoa(int64(adv)),
			Time:       t,
			Provider:   "claude-code",
			Model:      mdl,
			Session:    l.SessionID,
			Project:    l.Cwd,
			In:         it.Input,
			CacheRead:  it.CacheRead,
			CacheWrite: it.CacheCreate,
			Out:        it.Output,
			Advisor:    true,
		})
	}
	return out
}
