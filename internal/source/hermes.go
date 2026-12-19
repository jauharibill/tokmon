package source

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/watch"
)

// Hermes reads the Hermes agent's SQLite state databases
// (~/.hermes/state.db for the default profile and
// ~/.hermes/profiles/<name>/state.db per profile). The session_model_usage
// table aggregates token counts, cost and API call counts per session, model,
// billing provider and task; sessions.cwd supplies the project directory.
// An agent that talks to an OpenAI-compatible proxy (e.g. aswap) never writes
// Claude Code transcripts, so this table is the only usage record for it.
type Hermes struct{ root string }

func NewHermes(home string) *Hermes {
	return &Hermes{root: filepath.Join(home, ".hermes")}
}

func (h *Hermes) Name() string { return "hermes" }

func (h *Hermes) Units() ([]string, error) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		return nil, nil
	}
	var out []string
	if _, err := os.Stat(filepath.Join(h.root, "state.db")); err == nil {
		out = append(out, filepath.Join(h.root, "state.db"))
	}
	profiles, _ := filepath.Glob(filepath.Join(h.root, "profiles", "*", "state.db"))
	sort.Strings(profiles)
	return append(out, profiles...), nil
}

func (h *Hermes) Fingerprint(p string) (string, error) { return statFingerprint(p, p+"-wal") }

// WatchDirs covers the default state.db and every profile directory without
// recursing into ~/.hermes, which also holds tools, venvs and node_modules.
func (h *Hermes) WatchDirs() []watch.Target {
	out := []watch.Target{{Path: h.root}}
	profiles, _ := filepath.Glob(filepath.Join(h.root, "profiles", "*"))
	for _, p := range profiles {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			out = append(out, watch.Target{Path: p})
		}
	}
	return out
}

// hermesQuery reads one row per (session, model, billing provider/base URL,
// mode, task). The
// JOIN is dropped by Parse when an older database has no sessions table.
const hermesQuery = `SELECT u.session_id AS session_id, u.model AS model,
  u.billing_provider AS billing_provider, u.billing_base_url AS billing_base_url,
  u.billing_mode AS billing_mode, u.task AS task,
  u.api_call_count AS api_call_count,
  u.input_tokens AS input, u.output_tokens AS output,
  u.cache_read_tokens AS cache_read, u.cache_write_tokens AS cache_write,
  u.reasoning_tokens AS reasoning,
  u.estimated_cost_usd AS estimated_cost, u.actual_cost_usd AS actual_cost,
  COALESCE(s.cwd, '') AS cwd, u.first_seen AS first_seen, u.last_seen AS last_seen
FROM session_model_usage u LEFT JOIN sessions s ON s.id = u.session_id`

type hermesRow struct {
	Session    string  `json:"session_id"`
	Model      string  `json:"model"`
	Billing    string  `json:"billing_provider"`
	BaseURL    string  `json:"billing_base_url"`
	Mode       string  `json:"billing_mode"`
	Task       string  `json:"task"`
	APICalls   int64   `json:"api_call_count"`
	Input      int64   `json:"input"`
	Output     int64   `json:"output"`
	CacheRead  int64   `json:"cache_read"`
	CacheWrite int64   `json:"cache_write"`
	Reasoning  int64   `json:"reasoning"`
	Estimated  float64 `json:"estimated_cost"`
	Actual     float64 `json:"actual_cost"`
	Cwd        string  `json:"cwd"`
	FirstSeen  float64 `json:"first_seen"`
	LastSeen   float64 `json:"last_seen"`
}

// hermesProfile names the profile a database belongs to: "default" for
// ~/.hermes/state.db, otherwise the directory under profiles/.
func hermesProfile(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return "?"
	}
	if rel == "state.db" {
		return "default"
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) == 3 && parts[0] == "profiles" {
		return parts[1]
	}
	return "?"
}

func (h *Hermes) Parse(p string) (Result, error) {
	snap, cleanup, err := snapshotSQLite(p)
	if err != nil {
		return Result{}, fmt.Errorf("hermes sqlite3: %w", err)
	}
	defer cleanup()
	tables, err := sqliteTables(snap)
	if err != nil {
		return Result{}, fmt.Errorf("hermes sqlite3: %w", err)
	}
	if !tables["session_model_usage"] {
		return Result{}, nil // database from a Hermes without the usage table
	}
	q := hermesQuery
	if !tables["sessions"] {
		q = strings.Replace(q, " LEFT JOIN sessions s ON s.id = u.session_id", "", 1)
		q = strings.Replace(q, "COALESCE(s.cwd, '')", "''", 1)
	}
	out, err := exec.Command("sqlite3", "-readonly", "-json", snap, q).Output()
	if err != nil {
		return Result{}, fmt.Errorf("hermes sqlite3: %w", err)
	}
	var rows []hermesRow
	if len(out) > 0 {
		if err := json.Unmarshal(out, &rows); err != nil {
			return Result{}, fmt.Errorf("hermes json: %w", err)
		}
	}
	profile := hermesProfile(h.root, p)
	var res Result
	for _, r := range rows {
		if r.Input+r.Output+r.Reasoning+r.CacheRead+r.CacheWrite == 0 {
			continue // no usage
		}
		ts := r.LastSeen
		if ts <= 0 {
			ts = r.FirstSeen
		}
		if ts <= 0 {
			continue // no time (would land in 1970)
		}
		sec := int64(ts)
		nsec := int64((ts - float64(sec)) * float64(time.Second))
		cost := r.Actual
		if cost <= 0 {
			cost = r.Estimated
		}
		// One row aggregates every call of a session/model/billing/task, so
		// the proportional parts are kept apart the way Hermes records them:
		// input excludes cache reads/writes; reasoning is part of output.
		res.Events = append(res.Events, model.UsageEvent{
			ID:           "hm:" + profile + ":" + r.Session + ":" + r.Model + ":" + r.Billing + ":" + r.BaseURL + ":" + r.Mode + ":" + r.Task,
			Time:         time.Unix(sec, nsec),
			Provider:     "hermes",
			Model:        r.Model,
			Session:      r.Session,
			Project:      r.Cwd,
			In:           r.Input,
			CacheRead:    r.CacheRead,
			CacheWrite:   r.CacheWrite,
			Out:          r.Output,
			Reasoning:    r.Reasoning,
			ReportedCost: cost,
		})
	}
	return res, nil
}
