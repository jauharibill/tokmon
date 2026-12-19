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

// Kilo reads the Kilo Code CLI SQLite store
// (~/.local/share/kilo/kilo.db). Its schema follows opencode's: one row per
// message in `message` (older) or `session_message` (current), with the
// session's `directory` supplying the project. Read through the sqlite3 CLI
// so no cgo/driver dependency is needed and the database is never written.
type Kilo struct{ db string }

func NewKilo(home string) *Kilo {
	return &Kilo{db: filepath.Join(home, ".local", "share", "kilo", "kilo.db")}
}

func (k *Kilo) Name() string { return "kilocode" }

func (k *Kilo) Units() ([]string, error) {
	if _, err := os.Stat(k.db); err != nil {
		return nil, nil
	}
	if _, err := exec.LookPath("sqlite3"); err != nil {
		return nil, nil
	}
	return []string{k.db}, nil
}

func (k *Kilo) Fingerprint(p string) (string, error) { return statFingerprint(p, p+"-wal") }

func (k *Kilo) WatchDirs() []watch.Target { return []watch.Target{{Path: filepath.Dir(k.db)}} }

// Legacy Kilo schema: one row per message in `message`; session.directory
// holds the project root (data.path.cwd is a fallback).
const kiloLegacy = `SELECT m.id AS id, m.session_id AS session_id,
  json_extract(m.data,'$.providerID') AS provider,
  json_extract(m.data,'$.modelID') AS model,
  COALESCE(json_extract(m.data,'$.time.created'), m.time_created) AS created,
  COALESCE(json_extract(m.data,'$.time.completed'), 0) AS completed,
  COALESCE(s.directory, json_extract(m.data,'$.path.cwd'), '') AS root,
  COALESCE(json_extract(m.data,'$.cost'), 0) AS cost,
  COALESCE(json_extract(m.data,'$.tokens.input'), 0) AS input,
  COALESCE(json_extract(m.data,'$.tokens.output'), 0) AS output,
  COALESCE(json_extract(m.data,'$.tokens.reasoning'), 0) AS reasoning,
  COALESCE(json_extract(m.data,'$.tokens.cache.read'), 0) AS cache_read,
  COALESCE(json_extract(m.data,'$.tokens.cache.write'), 0) AS cache_write
FROM message m LEFT JOIN session s ON s.id = m.session_id
WHERE json_extract(m.data,'$.role') = 'assistant'`

// Current schema shared with opencode: `session_message` rows of type
// 'assistant', with the model under data.model.
const kiloV2 = `SELECT m.id AS id, m.session_id AS session_id,
  json_extract(m.data,'$.model.providerID') AS provider,
  json_extract(m.data,'$.model.id') AS model,
  COALESCE(json_extract(m.data,'$.time.created'), m.time_created) AS created,
  COALESCE(json_extract(m.data,'$.time.completed'), 0) AS completed,
  COALESCE(s.directory, json_extract(m.data,'$.path.cwd'), '') AS root,
  COALESCE(json_extract(m.data,'$.cost'), 0) AS cost,
  COALESCE(json_extract(m.data,'$.tokens.input'), 0) AS input,
  COALESCE(json_extract(m.data,'$.tokens.output'), 0) AS output,
  COALESCE(json_extract(m.data,'$.tokens.reasoning'), 0) AS reasoning,
  COALESCE(json_extract(m.data,'$.tokens.cache.read'), 0) AS cache_read,
  COALESCE(json_extract(m.data,'$.tokens.cache.write'), 0) AS cache_write
FROM session_message m LEFT JOIN session s ON s.id = m.session_id
WHERE m.type = 'assistant'`

func kiloQuery(tables map[string]bool) string {
	hasSession := tables["session"]
	legacy := kiloLegacy
	v2 := kiloV2
	if !hasSession {
		legacy = strings.Replace(legacy, " LEFT JOIN session s ON s.id = m.session_id", "", 1)
		v2 = strings.Replace(v2, " LEFT JOIN session s ON s.id = m.session_id", "", 1)
		legacy = strings.Replace(legacy, "COALESCE(s.directory, ", "COALESCE(", 1)
		v2 = strings.Replace(v2, "COALESCE(s.directory, ", "COALESCE(", 1)
	}
	switch {
	case tables["session_message"] && tables["message"]:
		return v2 + "\nUNION ALL\n" + legacy +
			" AND m.id NOT IN (SELECT id FROM session_message)"
	case tables["session_message"]:
		return v2
	}
	return legacy
}

type kiloRow struct {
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

func (k *Kilo) Parse(p string) (Result, error) {
	snap, cleanup, err := snapshotSQLite(p)
	if err != nil {
		return Result{}, fmt.Errorf("kilocode sqlite3: %w", err)
	}
	defer cleanup()
	tables, err := sqliteTables(snap)
	if err != nil {
		return Result{}, fmt.Errorf("kilocode sqlite3: %w", err)
	}
	if !tables["message"] && !tables["session_message"] {
		return Result{}, nil
	}
	out, err := exec.Command("sqlite3", "-readonly", "-json", snap, kiloQuery(tables)).Output()
	if err != nil {
		return Result{}, fmt.Errorf("kilocode sqlite3: %w", err)
	}
	var rows []kiloRow
	if len(out) > 0 {
		if err := json.Unmarshal(out, &rows); err != nil {
			return Result{}, fmt.Errorf("kilocode json: %w", err)
		}
	}
	var res Result
	for _, r := range rows {
		// Same semantics as opencode: input excludes cache; reasoning is
		// reported next to output and billed at the output rate.
		if r.Input+r.Output+r.Reasoning+r.CacheRead+r.CacheWrite == 0 || r.Created <= 0 {
			continue
		}
		res.Events = append(res.Events, model.UsageEvent{
			ID:           "kc:" + r.ID,
			Time:         time.UnixMilli(r.Created),
			Provider:     "kilocode",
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
