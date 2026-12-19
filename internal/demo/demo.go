// Package demo writes a deterministic, made-up usage history into a home
// directory (Claude Code logs, Codex rollouts, an opencode database) in the
// same formats the real tools write. It is used for README screenshots and
// tests, so no real usage data is ever published.
package demo

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var projects = []string{"/Users/demo/work/shop-api", "/Users/demo/work/web-app", "/Users/demo/oss/tokmon"}

// WriteHome fills home with 30 days of usage ending at now. opencode data
// needs the sqlite3 CLI and is skipped without it.
func WriteHome(home string, now time.Time) error {
	r := rand.New(rand.NewPCG(42, 7))
	if err := writeClaude(home, now, r); err != nil {
		return err
	}
	if err := writeCodex(home, now, r); err != nil {
		return err
	}
	if _, err := exec.LookPath("sqlite3"); err == nil {
		if err := writeOpencode(home, now, r); err != nil {
			return err
		}
	}
	cfg := filepath.Join(home, ".config", "tokmon")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{"claude_block_cost_limit": 8}`+"\n"), 0o644)
}

// activity is the relative amount of work on a day (weekends are quiet).
func activity(d time.Time, r *rand.Rand) float64 {
	if time.Since(d) < 24*time.Hour { // today is always busy, for screenshots
		return 1.4
	}
	if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return 0.15 + 0.2*r.Float64()
	}
	return 0.6 + 0.8*r.Float64()
}

// callTimes spreads n calls over working hours of day d, never after now.
// Today's calls fall in the 9 hours before now, so screenshots look the
// same whatever time they are taken.
func callTimes(d, now time.Time, n int, r *rand.Rand) []time.Time {
	var ts []time.Time
	from, span := d.Add(8*time.Hour), 11*60
	if now.Sub(d) < 24*time.Hour {
		from, span = now.Add(-9*time.Hour), 9*60
	}
	for range n {
		t := from.Add(time.Duration(r.IntN(span))*time.Minute + time.Duration(r.IntN(60))*time.Second)
		if t.Before(now) {
			ts = append(ts, t)
		}
	}
	return ts
}

func days(now time.Time) []time.Time {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var ds []time.Time
	for i := 29; i >= 0; i-- {
		ds = append(ds, today.AddDate(0, 0, -i))
	}
	return ds
}

func writeClaude(home string, now time.Time, r *rand.Rand) error {
	models := []struct {
		name string
		w    float64
	}{{"claude-opus-5-5", 0.78}, {"claude-sonnet-5-5", 0.17}, {"claude-haiku-5-5", 0.05}}
	files := map[string]*strings.Builder{}
	id := 0
	for _, d := range days(now) {
		for _, t := range callTimes(d, now, int(90*activity(d, r)), r) {
			id++
			p := projects[r.IntN(len(projects))]
			x, m := r.Float64(), models[0].name
			for _, c := range models {
				if x < c.w {
					m = c.name
					break
				}
				x -= c.w
			}
			cw := 0
			if r.IntN(4) == 0 {
				cw = 500 + r.IntN(6000)
			}
			line, _ := json.Marshal(map[string]any{
				"type": "assistant", "timestamp": t.UTC().Format(time.RFC3339Nano),
				"requestId": fmt.Sprintf("req_demo_%d", id), "sessionId": fmt.Sprintf("demo-%s-%s", filepath.Base(p), d.Format("0102")),
				"cwd": p,
				"message": map[string]any{
					"id": fmt.Sprintf("msg_demo_%d", id), "model": m,
					"usage": map[string]any{
						"input_tokens": 20 + r.IntN(2500), "cache_read_input_tokens": 15000 + r.IntN(140000),
						"cache_creation_input_tokens": cw, "output_tokens": 80 + r.IntN(2600),
						"cache_creation": map[string]any{"ephemeral_5m_input_tokens": 0, "ephemeral_1h_input_tokens": cw},
					},
				},
			})
			key := filepath.Join("-Users-demo-"+filepath.Base(p), "demo-"+d.Format("0102")+".jsonl")
			if files[key] == nil {
				files[key] = &strings.Builder{}
			}
			files[key].Write(append(line, '\n'))
		}
	}
	for rel, b := range files {
		p := filepath.Join(home, ".claude", "projects", rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func writeCodex(home string, now time.Time, r *rand.Rand) error {
	id := 0
	ds := days(now)
	for di, d := range ds {
		if di%2 == 1 && di != len(ds)-1 { // Codex every other day, and today
			continue
		}
		ts := callTimes(d, now, int(40*activity(d, r)), r)
		if len(ts) == 0 {
			continue
		}
		var b strings.Builder
		sess := fmt.Sprintf("demo-codex-%s", d.Format("0102"))
		p := projects[r.IntN(2)]
		w := func(t time.Time, typ string, payload any) {
			line, _ := json.Marshal(map[string]any{"timestamp": t.UTC().Format(time.RFC3339Nano), "type": typ, "payload": payload})
			b.Write(append(line, '\n'))
		}
		w(ts[0].Add(-time.Second), "session_meta", map[string]any{"id": sess, "cwd": p})
		model := "gpt-6.1-sol"
		if r.IntN(3) == 0 {
			model = "gpt-5.6-sol"
		}
		w(ts[0].Add(-time.Second), "turn_context", map[string]any{"model": model, "cwd": p})
		for i, t := range sortTimes(ts) {
			id++
			in := 4000 + r.IntN(60000)
			w(t, "token_usage_record", map[string]any{"session_id": sess, "response_id": fmt.Sprintf("resp_demo_%d", id),
				"usage": map[string]any{"input_tokens": in, "cached_input_tokens": in * (60 + r.IntN(35)) / 100,
					"output_tokens": 100 + r.IntN(1800), "reasoning_output_tokens": r.IntN(300)}})
			if di == len(ds)-1 && i == len(ts)-1 { // latest limits, written with today's last call
				w(t, "event_msg", map[string]any{"type": "token_count", "rate_limits": map[string]any{
					"plan_type": "pro",
					"primary":   map[string]any{"used_percent": 34.0, "window_minutes": 300, "resets_at": now.Add(2*time.Hour + 10*time.Minute).Unix()},
					"secondary": map[string]any{"used_percent": 61.0, "window_minutes": 10080, "resets_at": now.Add(3*24*time.Hour + 5*time.Hour).Unix()},
				}})
			}
		}
		dir := filepath.Join(home, ".codex", "sessions", d.Format("2006"), d.Format("01"), d.Format("02"))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "rollout-"+sess+".jsonl"), []byte(b.String()), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func sortTimes(ts []time.Time) []time.Time {
	for i := 1; i < len(ts); i++ {
		for j := i; j > 0 && ts[j].Before(ts[j-1]); j-- {
			ts[j], ts[j-1] = ts[j-1], ts[j]
		}
	}
	return ts
}

func writeOpencode(home string, now time.Time, r *rand.Rand) error {
	dir := filepath.Join(home, ".local", "share", "opencode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var sql strings.Builder
	sql.WriteString(`CREATE TABLE session_v2 (id text primary key, directory text);
CREATE TABLE session_message (id text primary key, session_id text, type text, time_created integer, data text);
BEGIN;
INSERT INTO session_v2 VALUES ('demo-oc','/Users/demo/oss/tokmon');
`)
	id := 0
	for _, d := range days(now) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday && r.IntN(3) != 0 {
			continue // opencode mostly on weekends
		}
		for _, t := range callTimes(d, now, int(60*activity(d, r)), r) {
			id++
			model, prov := "deepseek-v4-flash", "opencode-go"
			if r.IntN(3) == 0 {
				model, prov = "gpt-5.6-sol", "openai"
			}
			out := int64(50 + r.IntN(900))
			// opencode logs created/completed, which tokmon turns into a
			// speed; pick 15-120 output tokens per second plus 1s of overhead.
			secs := float64(out)/float64(15+r.IntN(105)) + 1
			data, _ := json.Marshal(map[string]any{
				"model": map[string]any{"id": model, "providerID": prov},
				"time":  map[string]any{"created": t.UnixMilli(), "completed": t.Add(time.Duration(secs * float64(time.Second))).UnixMilli()},
				"tokens": map[string]any{"input": 500 + r.IntN(9000), "output": out, "reasoning": r.IntN(200),
					"cache": map[string]any{"read": 4000 + r.IntN(60000), "write": 0}},
			})
			fmt.Fprintf(&sql, "INSERT INTO session_message VALUES ('demo_oc_%d','demo-oc','assistant',%d,'%s');\n",
				id, t.UnixMilli(), strings.ReplaceAll(string(data), "'", "''"))
		}
	}
	sql.WriteString("COMMIT;\n")
	db := filepath.Join(dir, "opencode.db")
	_ = os.Remove(db)
	cmd := exec.Command("sqlite3", db)
	cmd.Stdin = strings.NewReader(sql.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("sqlite3: %v %s", err, out)
	}
	return nil
}
