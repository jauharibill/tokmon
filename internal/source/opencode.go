package source

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
)

// Opencode reads opencode's SQLite store through the sqlite3 CLI in
// read-only mode (no cgo/driver dependency, never writes the database).
type Opencode struct{ db string }

func NewOpencode(home string) *Opencode {
	return &Opencode{db: filepath.Join(home, ".local", "share", "opencode", "opencode.db")}
}

func (o *Opencode) Name() string { return "opencode" }

func (o *Opencode) Units() ([]string, error) {
	if _, err := os.Stat(o.db); err != nil {
		return nil, nil
	}
	if _, err := exec.LookPath("sqlite3"); err != nil {
		return nil, nil
	}
	return []string{o.db}, nil
}

func (o *Opencode) Fingerprint(p string) (string, error) { return statFingerprint(p, p+"-wal") }

const opencodeQuery = `SELECT id, session_id,
  json_extract(data,'$.providerID') AS provider,
  json_extract(data,'$.modelID') AS model,
  COALESCE(json_extract(data,'$.time.created'), time_created) AS created,
  COALESCE(json_extract(data,'$.path.root'), json_extract(data,'$.path.cwd'), '') AS root,
  COALESCE(json_extract(data,'$.cost'), 0) AS cost,
  COALESCE(json_extract(data,'$.tokens.input'), 0) AS input,
  COALESCE(json_extract(data,'$.tokens.output'), 0) AS output,
  COALESCE(json_extract(data,'$.tokens.reasoning'), 0) AS reasoning,
  COALESCE(json_extract(data,'$.tokens.cache.read'), 0) AS cache_read,
  COALESCE(json_extract(data,'$.tokens.cache.write'), 0) AS cache_write
FROM message WHERE json_extract(data,'$.role') = 'assistant'`

type opencodeRow struct {
	ID         string  `json:"id"`
	Session    string  `json:"session_id"`
	Provider   string  `json:"provider"`
	Model      string  `json:"model"`
	Created    int64   `json:"created"`
	Root       string  `json:"root"`
	Cost       float64 `json:"cost"`
	Input      int64   `json:"input"`
	Output     int64   `json:"output"`
	Reasoning  int64   `json:"reasoning"`
	CacheRead  int64   `json:"cache_read"`
	CacheWrite int64   `json:"cache_write"`
}

func (o *Opencode) Parse(p string) (Result, error) {
	// mode=ro + immutable is not used: the WAL must be read to see fresh rows.
	cmd := exec.Command("sqlite3", "-readonly", "-json", p, opencodeQuery)
	out, err := cmd.Output()
	if err != nil {
		return Result{}, fmt.Errorf("opencode sqlite3: %w", err)
	}
	var rows []opencodeRow
	if len(out) > 0 {
		if err := json.Unmarshal(out, &rows); err != nil {
			return Result{}, fmt.Errorf("opencode json: %w", err)
		}
	}
	var res Result
	for _, r := range rows {
		// Anthropic-style: input excludes cache reads/writes; reasoning is
		// reported next to output and billed at the output rate.
		if r.Input+r.Output+r.Reasoning+r.CacheRead+r.CacheWrite == 0 {
			continue
		}
		res.Events = append(res.Events, model.UsageEvent{
			ID:           "oc:" + r.ID,
			Time:         time.UnixMilli(r.Created),
			Provider:     "opencode",
			Model:        r.Model,
			Session:      r.Session,
			Project:      r.Root,
			In:           r.Input,
			CacheRead:    r.CacheRead,
			CacheWrite:   r.CacheWrite,
			Out:          r.Output + r.Reasoning,
			Reasoning:    r.Reasoning,
			ReportedCost: r.Cost,
		})
	}
	return res, nil
}
