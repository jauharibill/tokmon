package source

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/watch"
)

// Qwen reads Qwen Code usage data under ~/.qwen. Current versions write one
// JSONL record per API response to usage/token-usage-YYYY-MM.jsonl; older
// versions wrote one aggregate line per session to usage_record.jsonl, and
// chat transcripts under projects/<project>/chats/ also carry per-turn usage.
// The per-call file is preferred; the others are fallbacks so nothing is
// counted twice.
type Qwen struct{ root string }

func NewQwen(home string) *Qwen {
	return &Qwen{root: filepath.Join(home, ".qwen")}
}

func (q *Qwen) Name() string { return "qwen" }

func (q *Qwen) Units() ([]string, error) {
	tokenFiles, _ := filepath.Glob(filepath.Join(q.root, "usage", "token-usage-*.jsonl"))
	sort.Strings(tokenFiles)
	if len(tokenFiles) > 0 {
		return tokenFiles, nil
	}
	history := filepath.Join(q.root, "usage_record.jsonl")
	if _, err := os.Stat(history); err == nil {
		return []string{history}, nil
	}
	projects := filepath.Join(q.root, "projects")
	var out []string
	err := filepath.WalkDir(projects, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == projects {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || filepath.Base(filepath.Dir(path)) != "chats" {
			return nil
		}
		base := filepath.Base(path)
		switch {
		case strings.HasSuffix(base, ".jsonl"):
			out = append(out, path)
		case strings.HasSuffix(base, ".json") && !strings.HasSuffix(base, ".runtime.json"):
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (q *Qwen) Fingerprint(p string) (string, error) { return statFingerprint(p) }

func (q *Qwen) WatchDirs() []watch.Target { return []watch.Target{{Path: q.root, Recurse: true}} }

// qwenUsage is the Gemini-style usageMetadata on a chat transcript record.
type qwenUsage struct {
	PromptTokenCount        int64 `json:"promptTokenCount"`
	CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
	TotalTokenCount         int64 `json:"totalTokenCount"`
	CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
	ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
}

type qwenRecord struct {
	UUID          string     `json:"uuid"`
	SessionID     string     `json:"sessionId"`
	Timestamp     string     `json:"timestamp"`
	Type          string     `json:"type"`
	Cwd           string     `json:"cwd"`
	Model         string     `json:"model"`
	UsageMetadata *qwenUsage `json:"usageMetadata"`
}

// qwenTokenRecord is one line of usage/token-usage-YYYY-MM.jsonl.
type qwenTokenRecord struct {
	ID             string `json:"id"`
	Timestamp      string `json:"timestamp"`
	SessionID      string `json:"sessionId"`
	Model          string `json:"model"`
	InputTokens    int64  `json:"inputTokens"`
	OutputTokens   int64  `json:"outputTokens"`
	CachedTokens   int64  `json:"cachedTokens"`
	ThoughtsTokens int64  `json:"thoughtsTokens"`
	TotalTokens    int64  `json:"totalTokens"`
}

type qwenModelRecord struct {
	Requests       int64 `json:"requests"`
	InputTokens    int64 `json:"inputTokens"`
	OutputTokens   int64 `json:"outputTokens"`
	CachedTokens   int64 `json:"cachedTokens"`
	ThoughtsTokens int64 `json:"thoughtsTokens"`
	TotalTokens    int64 `json:"totalTokens"`
}

// qwenHistoryRecord is one line of usage_record.jsonl: the aggregate of one
// session per model, written when the session ends.
type qwenHistoryRecord struct {
	SessionID string                     `json:"sessionId"`
	Timestamp int64                      `json:"timestamp"` // unix milliseconds, end time
	StartTime int64                      `json:"startTime"`
	Project   string                     `json:"project"`
	Models    map[string]qwenModelRecord `json:"models"`
}

type qwenLegacyTokens struct {
	Input    int64 `json:"input"`
	Output   int64 `json:"output"`
	Cached   int64 `json:"cached"`
	Thoughts int64 `json:"thoughts"`
	Total    int64 `json:"total"`
}

type qwenLegacyChat struct {
	SessionID string `json:"sessionId"`
	Messages  []struct {
		ID        string            `json:"id"`
		Timestamp string            `json:"timestamp"`
		Type      string            `json:"type"`
		Model     string            `json:"model"`
		Tokens    *qwenLegacyTokens `json:"tokens"`
	} `json:"messages"`
}

// qwenEvent turns a Gemini-style usage sample into a tokmon event: prompt
// includes cached content, while candidates and thoughts are separate; tokmon
// keeps input, cache read, and output (with reasoning included) disjoint.
func qwenEvent(id string, ts time.Time, session, project, modelName string, prompt, candidates, cached, thoughts int64) (model.UsageEvent, bool) {
	if prompt+candidates+thoughts <= 0 {
		return model.UsageEvent{}, false
	}
	in := prompt - cached
	if in < 0 {
		in = 0
	}
	return model.UsageEvent{
		ID:        id,
		Time:      ts,
		Provider:  "qwen",
		Model:     modelName,
		Session:   session,
		Project:   project,
		In:        in,
		CacheRead: cached,
		Out:       candidates + thoughts,
		Reasoning: thoughts,
	}, true
}

func (q *Qwen) Parse(p string) (Result, error) {
	base := filepath.Base(p)
	switch {
	case strings.HasPrefix(base, "token-usage-") && strings.HasSuffix(base, ".jsonl"):
		return q.parseTokenUsage(p)
	case base == "usage_record.jsonl":
		return q.parseHistory(p)
	case strings.HasSuffix(base, ".jsonl"):
		return q.parseChatJSONL(p)
	default:
		return q.parseLegacyChat(p)
	}
}

func (q *Qwen) parseTokenUsage(p string) (Result, error) {
	var res Result
	err := eachLine(p, func(b []byte) {
		var r qwenTokenRecord
		if json.Unmarshal(b, &r) != nil {
			return
		}
		t, err := time.Parse(time.RFC3339Nano, r.Timestamp)
		if err != nil {
			return
		}
		if r.ID == "" {
			r.ID = r.SessionID + ":" + r.Model + ":" + r.Timestamp
		}
		ev, ok := qwenEvent("qw:"+r.ID, t, r.SessionID, "", r.Model,
			r.InputTokens, r.OutputTokens, r.CachedTokens, r.ThoughtsTokens)
		if ok {
			res.Events = append(res.Events, ev)
		}
	})
	return res, err
}

func (q *Qwen) parseHistory(p string) (Result, error) {
	var res Result
	err := eachLine(p, func(b []byte) {
		var r qwenHistoryRecord
		if json.Unmarshal(b, &r) != nil {
			return
		}
		ms := r.Timestamp
		if ms <= 0 {
			ms = r.StartTime
		}
		if ms <= 0 {
			return
		}
		t := time.UnixMilli(ms)
		for name, m := range r.Models {
			id := "qw:hist:" + r.SessionID + ":" + name + ":" + itoa(r.Timestamp)
			ev, ok := qwenEvent(id, t, r.SessionID, r.Project, name,
				m.InputTokens, m.OutputTokens, m.CachedTokens, m.ThoughtsTokens)
			if ok {
				res.Events = append(res.Events, ev)
			}
		}
	})
	return res, err
}

func (q *Qwen) parseChatJSONL(p string) (Result, error) {
	var res Result
	fallbackSession := strings.TrimSuffix(filepath.Base(p), ".jsonl")
	err := eachLine(p, func(b []byte) {
		var r qwenRecord
		if json.Unmarshal(b, &r) != nil || r.Type != "assistant" || r.UsageMetadata == nil {
			return
		}
		t, err := time.Parse(time.RFC3339Nano, r.Timestamp)
		if err != nil {
			return
		}
		session := firstNonEmpty(r.SessionID, fallbackSession)
		id := firstNonEmpty(r.UUID, session+":"+r.Timestamp)
		u := r.UsageMetadata
		ev, ok := qwenEvent("qw:"+id, t, session, r.Cwd, r.Model,
			u.PromptTokenCount, u.CandidatesTokenCount, u.CachedContentTokenCount, u.ThoughtsTokenCount)
		if ok {
			res.Events = append(res.Events, ev)
		}
	})
	return res, err
}

func (q *Qwen) parseLegacyChat(p string) (Result, error) {
	var res Result
	b, err := os.ReadFile(p)
	if err != nil {
		return Result{}, err
	}
	var chat qwenLegacyChat
	if err := json.Unmarshal(b, &chat); err != nil {
		return Result{}, err
	}
	session := firstNonEmpty(chat.SessionID, strings.TrimSuffix(filepath.Base(p), ".json"))
	for _, m := range chat.Messages {
		if m.Type != "gemini" || m.Tokens == nil {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, m.Timestamp)
		if err != nil {
			continue
		}
		id := firstNonEmpty(m.ID, session+":"+m.Timestamp)
		tk := m.Tokens
		ev, ok := qwenEvent("qw:"+id, t, session, "", m.Model,
			tk.Input, tk.Output, tk.Cached, tk.Thoughts)
		if ok {
			res.Events = append(res.Events, ev)
		}
	}
	return res, nil
}
