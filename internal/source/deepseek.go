package source

import (
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/watch"
	"github.com/klauspost/compress/zstd"
)

// Deepseek reads DeepSeek Harness (dsh) session logs under
// ~/.dsh/sessions/<encoded-cwd>/session-<uuid>/session.v4.jsonl.zstd.
// The files are zstd-compressed JSONL: a session header line with id and cwd,
// followed by events including "assistant/message" with a usage block
// (inputTokens is uncached input; cacheReadTokens is separate).
type Deepseek struct{ root string }

func NewDeepseek(home string) *Deepseek {
	return &Deepseek{root: filepath.Join(home, ".dsh", "sessions")}
}

func (d *Deepseek) Name() string { return "deepseek" }

func (d *Deepseek) Units() ([]string, error) {
	var out []string
	err := filepath.WalkDir(d.root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			if path == d.root {
				return fs.SkipDir
			}
			return nil
		}
		if e.IsDir() {
			return nil
		}
		base := filepath.Base(path)
		if strings.HasPrefix(base, "session.") &&
			(strings.HasSuffix(base, ".jsonl.zstd") || strings.HasSuffix(base, ".jsonl.zst") || strings.HasSuffix(base, ".jsonl")) {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (d *Deepseek) Fingerprint(p string) (string, error) { return statFingerprint(p) }

func (d *Deepseek) WatchDirs() []watch.Target { return []watch.Target{{Path: d.root, Recurse: true}} }

type dshUsage struct {
	InputTokens      int64 `json:"inputTokens"`
	OutputTokens     int64 `json:"outputTokens"`
	TotalTokens      int64 `json:"totalTokens"`
	CacheReadTokens  int64 `json:"cacheReadTokens"`
	CacheWriteTokens int64 `json:"cacheWriteTokens"`
}

type dshLine struct {
	Type string `json:"type"`
	Seq  int64  `json:"seq"`
	Time int64  `json:"time"` // unix milliseconds
	ID   string `json:"id"`   // session header
	Cwd  string `json:"cwd"`  // session header
	Data *struct {
		Usage   *dshUsage `json:"usage"`
		Message *struct {
			ID     string `json:"id"`
			Source *struct {
				Provider string `json:"provider"`
				Model    string `json:"model"`
			} `json:"source"`
		} `json:"message"`
	} `json:"data"`
}

func (d *Deepseek) Parse(p string) (Result, error) {
	f, err := os.Open(p)
	if err != nil {
		return Result{}, err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(p, ".zstd") || strings.HasSuffix(p, ".zst") {
		dec, err := zstd.NewReader(f)
		if err != nil {
			return Result{}, err
		}
		defer dec.Close()
		r = dec
	}
	session, cwd := filepath.Base(filepath.Dir(p)), ""
	var res Result
	err = eachLineReader(r, func(b []byte) {
		var l dshLine
		if json.Unmarshal(b, &l) != nil {
			return
		}
		switch l.Type {
		case "session":
			if l.ID != "" {
				session = l.ID
			}
			cwd = l.Cwd
		case "assistant/message":
			if l.Data == nil || l.Data.Usage == nil || l.Data.Message == nil || l.Time <= 0 {
				return
			}
			u := l.Data.Usage
			if u.InputTokens+u.OutputTokens+u.CacheReadTokens+u.CacheWriteTokens == 0 {
				return
			}
			modelName := ""
			if l.Data.Message.Source != nil {
				modelName = l.Data.Message.Source.Model
			}
			id := l.Data.Message.ID
			if id == "" {
				id = session + ":" + itoa(l.Seq)
			}
			res.Events = append(res.Events, model.UsageEvent{
				ID:         "ds:" + id,
				Time:       time.UnixMilli(l.Time),
				Provider:   "deepseek",
				Model:      modelName,
				Session:    session,
				Project:    cwd,
				In:         u.InputTokens,
				CacheRead:  u.CacheReadTokens,
				CacheWrite: u.CacheWriteTokens,
				Out:        u.OutputTokens,
			})
		}
	})
	return res, err
}
