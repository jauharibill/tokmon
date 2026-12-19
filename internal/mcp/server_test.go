package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jauharibill/tokmon/internal/app"
)

// A temporary HOME with one Claude Code log, so no real data, keychain or
// network is touched.
func testServer(t *testing.T) *Server {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".claude", "projects", "-w-app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	line := func(id string, at time.Time, out int) string {
		return `{"type":"assistant","timestamp":"` + at.Format(time.RFC3339) + `","sessionId":"s1","cwd":"/w/app","requestId":"r` + id +
			`","message":{"id":"m` + id + `","model":"claude-opus-5-5","usage":{"input_tokens":100,"output_tokens":` +
			itoa(out) + `,"cache_read_input_tokens":1000,"cache_creation_input_tokens":0}}}`
	}
	log := line("1", now.Add(-2*time.Hour), 50) + "\n" + line("2", now.Add(-26*time.Hour), 80) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	a := app.New(app.Options{NoCache: true})
	return &Server{App: a}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func rpc(t *testing.T, s *Server, reqs ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(strings.Join(reqs, "\n")+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	var res []map[string]any
	sc := bufio.NewScanner(&out)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil || m["jsonrpc"] != "2.0" {
			t.Fatalf("stdout line is not JSON-RPC: %q (%v)", sc.Text(), err)
		}
		res = append(res, m)
	}
	return res
}

func result(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	r, ok := m["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", m)
	}
	return r
}

func TestProtocol(t *testing.T) {
	s := testServer(t)
	res := rpc(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":4,"method":"nope"}`,
		`not json`,
	)
	if len(res) != 5 { // the notification gets no reply
		t.Fatalf("want 5 replies, got %d: %v", len(res), res)
	}
	if v := result(t, res[0])["protocolVersion"]; v != "2025-03-26" {
		t.Fatalf("protocol version %v", v)
	}
	tools := result(t, res[1])["tools"].([]any)
	var names []string
	for _, tl := range tools {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "usage_overview,usage_data,usage_limits,recent_calls" {
		t.Fatalf("tools %v", names)
	}
	if res[3]["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("unknown method: %v", res[3])
	}
	if res[4]["error"].(map[string]any)["code"].(float64) != -32700 {
		t.Fatalf("parse error: %v", res[4])
	}
}

func TestTools(t *testing.T) {
	s := testServer(t)
	res := rpc(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"usage_overview","arguments":{"range":"7d"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"usage_data","arguments":{"range":"24h"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"usage_limits","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"recent_calls","arguments":{"limit":5}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"usage_overview","arguments":{"range":"fortnight"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"usage_overview","arguments":{"bogus":1}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"usage_data","arguments":{"range":"24h","image":false}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"usage_limits","arguments":{"image":false}}}`,
	)
	// Overview: text + a decodable PNG; no project path unless asked.
	ov := result(t, res[0])["content"].([]any)
	if len(ov) != 2 {
		t.Fatalf("overview blocks: %d", len(ov))
	}
	text := ov[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "2 calls") || strings.Contains(text, "/w/app") {
		t.Fatalf("overview text: %s", text)
	}
	checkPNG(t, ov[1].(map[string]any))
	if strings.Contains(text, "MEDIA:") {
		t.Fatal("server must not write MEDIA: directives")
	}
	// Data: structured JSON with the single call of the last 24h, plus the chart by default.
	dataRes := result(t, res[1])
	dataText := dataRes["content"].([]any)
	if len(dataText) != 3 {
		t.Fatalf("usage_data blocks: %d", len(dataText))
	}
	jsonText := dataText[0].(map[string]any)["text"].(string)
	if !json.Valid([]byte(jsonText)) {
		t.Fatal("usage_data text block must stay pure JSON")
	}
	checkPNG(t, dataText[1].(map[string]any))
	data := dataRes["structuredContent"].(map[string]any)
	if data["totals"].(map[string]any)["calls"].(float64) != 1 || data["range"] != "24h" {
		t.Fatalf("usage_data: %v", data["totals"])
	}
	// Limits: text + the chart.
	limRes := result(t, res[2])
	limContent := limRes["content"].([]any)
	if len(limContent) != 2 {
		t.Fatalf("usage_limits blocks: %d", len(limContent))
	}
	checkPNG(t, limContent[1].(map[string]any))
	if lim := limRes["structuredContent"].(map[string]any)["limits"].([]any); len(lim) == 0 {
		t.Fatal("usage_limits: no Claude estimate")
	}
	// Recent calls stay text only.
	if got := len(result(t, res[3])["content"].([]any)); got != 1 {
		t.Fatalf("recent_calls blocks: %d", got)
	}
	if calls := result(t, res[3])["structuredContent"].(map[string]any)["calls"].([]any); len(calls) != 2 {
		t.Fatalf("recent_calls: %d", len(calls))
	}
	for _, i := range []int{4, 5} {
		if result(t, res[i])["isError"] != true {
			t.Fatalf("bad arguments must be a tool error: %v", res[i])
		}
	}
	if res[6]["error"] == nil {
		t.Fatalf("unknown tool must be a protocol error: %v", res[6])
	}
	// image:false keeps JSON and limits as a single text block.
	for _, i := range []int{7, 8} {
		if got := len(result(t, res[i])["content"].([]any)); got != 1 {
			t.Fatalf("image=false should return one block, got %d: %v", got, res[i])
		}
	}
}

func checkPNG(t *testing.T, blk map[string]any) {
	t.Helper()
	if blk["type"] != "image" || blk["mimeType"] != "image/png" {
		t.Fatalf("image block: %v", blk["type"])
	}
	raw, _ := base64.StdEncoding.DecodeString(blk["data"].(string))
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != 1200 {
		t.Fatalf("png: %v %+v", err, cfg)
	}
}
