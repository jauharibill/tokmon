package source

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/watch"
)

// Copilot reads the GitHub Copilot CLI store at ~/.copilot/session-store.db.
// assistant_usage_events holds one row per model call with the model, token
// counts and time; sessions supplies the working directory.
type Copilot struct{ db string }

func NewCopilot(home string) *Copilot {
	return &Copilot{db: filepath.Join(home, ".copilot", "session-store.db")}
}

func (c *Copilot) Name() string { return "copilot" }

func (c *Copilot) Units() ([]string, error) {
	if _, err := os.Stat(c.db); err != nil {
		return nil, nil
	}
	if _, err := exec.LookPath("sqlite3"); err != nil {
		return nil, nil
	}
	return []string{c.db}, nil
}

func (c *Copilot) Fingerprint(p string) (string, error) { return statFingerprint(p, p+"-wal") }

func (c *Copilot) WatchDirs() []watch.Target { return []watch.Target{{Path: filepath.Dir(c.db)}} }

// OpenAI semantics, like Codex: cache_read is part of input_tokens, and
// reasoning is part of output_tokens. total_nano_aiu is Copilot's own credit
// unit, not USD, so prices come from the embedded table.
const copilotQuery = `SELECT u.id AS id, u.session_id AS session_id, COALESCE(u.model,'') AS model,
  COALESCE(s.cwd,'') AS cwd, u.created_at AS created_at,
  u.input_tokens AS input, u.output_tokens AS output,
  u.cache_read_tokens AS cache_read, u.cache_write_tokens AS cache_write,
  u.reasoning_tokens AS reasoning
FROM assistant_usage_events u LEFT JOIN sessions s ON s.id = u.session_id`

type copilotRow struct {
	ID        int64  `json:"id"`
	Session   string `json:"session_id"`
	Model     string `json:"model"`
	Cwd       string `json:"cwd"`
	CreatedAt string `json:"created_at"`
	Input     int64  `json:"input"`
	Output    int64  `json:"output"`
	CacheRead int64  `json:"cache_read"`
	CacheWr   int64  `json:"cache_write"`
	Reasoning int64  `json:"reasoning"`
}

func (c *Copilot) Parse(p string) (Result, error) {
	snap, cleanup, err := snapshotSQLite(p)
	if err != nil {
		return Result{}, fmt.Errorf("copilot sqlite3: %w", err)
	}
	defer cleanup()
	// Older Copilot CLI builds have no usage table yet.
	tables, err := sqliteTables(snap)
	if err != nil {
		return Result{}, fmt.Errorf("copilot sqlite3: %w", err)
	}
	if !tables["assistant_usage_events"] {
		return Result{}, nil
	}
	out, err := exec.Command("sqlite3", "-readonly", "-json", "-cmd", ".timeout 5000", snap, copilotQuery).Output()
	if err != nil {
		return Result{}, fmt.Errorf("copilot sqlite3: %w", err)
	}
	var rows []copilotRow
	if len(out) > 0 {
		if err := json.Unmarshal(out, &rows); err != nil {
			return Result{}, fmt.Errorf("copilot json: %w", err)
		}
	}
	var res Result
	for _, r := range rows {
		if r.Input+r.Output+r.CacheRead+r.CacheWr == 0 {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, r.CreatedAt)
		if err != nil {
			continue
		}
		in := r.Input - r.CacheRead
		if in < 0 {
			in = 0
		}
		res.Events = append(res.Events, model.UsageEvent{
			ID:         "cp:" + itoa(r.ID),
			Time:       t,
			Provider:   "copilot",
			Model:      r.Model,
			Session:    r.Session,
			Project:    r.Cwd,
			In:         in,
			CacheRead:  r.CacheRead,
			CacheWrite: r.CacheWr,
			Out:        r.Output, // reasoning is already inside output_tokens
			Reasoning:  r.Reasoning,
		})
	}
	return res, nil
}

// snapshotSQLite copies a live database and its WAL to a temporary directory.
// Copilot keeps the store open while it runs, and a read-only connection still
// hits "database is locked" against an active writer.
func snapshotSQLite(p string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "tokmon-db-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	dst := filepath.Join(dir, filepath.Base(p))
	files := [][2]string{{p, dst}}
	if _, err := os.Stat(p + "-wal"); err == nil {
		files = append(files, [2]string{p + "-wal", dst + "-wal"})
	}
	for _, f := range files {
		b, err := os.ReadFile(f[0])
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && f[0] != p {
				continue
			}
			cleanup()
			return "", nil, err
		}
		if err := os.WriteFile(f[1], b, 0o600); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	return dst, cleanup, nil
}
