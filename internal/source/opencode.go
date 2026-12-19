package source

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/watch"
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

// The database and its -wal file live in this directory; writes to the wal
// are what signal new activity. Watch only the directory itself: it also
// holds snapshot/repos trees that are not usage logs.
func (o *Opencode) WatchDirs() []watch.Target { return []watch.Target{{Path: filepath.Dir(o.db)}} }

// Legacy schema (until ~Oct 2026): one row per message in `message`.
const opencodeLegacy = `SELECT id, session_id,
  json_extract(data,'$.providerID') AS provider,
  json_extract(data,'$.modelID') AS model,
  COALESCE(json_extract(data,'$.time.created'), time_created) AS created,
  COALESCE(json_extract(data,'$.time.completed'), 0) AS completed,
  COALESCE(json_extract(data,'$.path.root'), json_extract(data,'$.path.cwd'), '') AS root,
  COALESCE(json_extract(data,'$.cost'), 0) AS cost,
  COALESCE(json_extract(data,'$.tokens.input'), 0) AS input,
  COALESCE(json_extract(data,'$.tokens.output'), 0) AS output,
  COALESCE(json_extract(data,'$.tokens.reasoning'), 0) AS reasoning,
  COALESCE(json_extract(data,'$.tokens.cache.read'), 0) AS cache_read,
  COALESCE(json_extract(data,'$.tokens.cache.write'), 0) AS cache_write
FROM message WHERE json_extract(data,'$.role') = 'assistant'`

// Current schema: `session_message` (type 'assistant') with the model under
// data.model and the project directory on session_v2. Migrated legacy rows
// keep their id, so legacy rows are only read when absent here. Token fields
// mean the same in both (input excludes cache; reasoning is separate).
const opencodeV2 = `SELECT m.id AS id, m.session_id AS session_id,
  json_extract(m.data,'$.model.providerID') AS provider,
  json_extract(m.data,'$.model.id') AS model,
  COALESCE(json_extract(m.data,'$.time.created'), m.time_created) AS created,
  COALESCE(json_extract(m.data,'$.time.completed'), 0) AS completed,
  COALESCE(s.directory, '') AS root,
  COALESCE(json_extract(m.data,'$.cost'), 0) AS cost,
  COALESCE(json_extract(m.data,'$.tokens.input'), 0) AS input,
  COALESCE(json_extract(m.data,'$.tokens.output'), 0) AS output,
  COALESCE(json_extract(m.data,'$.tokens.reasoning'), 0) AS reasoning,
  COALESCE(json_extract(m.data,'$.tokens.cache.read'), 0) AS cache_read,
  COALESCE(json_extract(m.data,'$.tokens.cache.write'), 0) AS cache_write
FROM session_message m LEFT JOIN session_v2 s ON s.id = m.session_id
WHERE m.type = 'assistant'`

// opencodeQuery picks the query for the tables this database has.
func opencodeQuery(tables map[string]bool) string {
	switch {
	case tables["session_message"] && tables["message"]:
		return opencodeV2 + "\nUNION ALL\n" + opencodeLegacy +
			" AND id NOT IN (SELECT id FROM session_message)"
	case tables["session_message"]:
		return opencodeV2
	}
	return opencodeLegacy
}

func sqliteTables(p string) (map[string]bool, error) {
	out, err := exec.Command("sqlite3", "-readonly", p,
		"SELECT name FROM sqlite_master WHERE type='table'").Output()
	if err != nil {
		return nil, err
	}
	t := map[string]bool{}
	for _, n := range strings.Fields(string(out)) {
		t[n] = true
	}
	return t, nil
}

type opencodeRow struct {
	ID         string  `json:"id"`
	Session    string  `json:"session_id"`
	Provider   string  `json:"provider"`
	Model      string  `json:"model"`
	Created    int64   `json:"created"`
	Completed  int64   `json:"completed"`
	Root       string  `json:"root"`
	Cost       float64 `json:"cost"`
	Input      int64   `json:"input"`
	Output     int64   `json:"output"`
	Reasoning  int64   `json:"reasoning"`
	CacheRead  int64   `json:"cache_read"`
	CacheWrite int64   `json:"cache_write"`
}

// durationMs turns the logged created/completed pair into a wall-clock
// duration; 0 when the tool did not log a completion time.
func durationMs(created, completed int64) time.Duration {
	if created <= 0 || completed <= created {
		return 0
	}
	return time.Duration(completed-created) * time.Millisecond
}

func (o *Opencode) Parse(p string) (Result, error) {
	// mode=ro + immutable is not used: the WAL must be read to see fresh rows.
	tables, err := sqliteTables(p)
	if err != nil {
		return Result{}, fmt.Errorf("opencode sqlite3: %w", err)
	}
	cmd := exec.Command("sqlite3", "-readonly", "-json", p, opencodeQuery(tables))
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
		if r.Input+r.Output+r.Reasoning+r.CacheRead+r.CacheWrite == 0 || r.Created <= 0 {
			continue // no usage, or no time (would land in 1970)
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
			Duration:     durationMs(r.Created, r.Completed),
		})
	}
	return res, nil
}
