// Package mcp serves tokmon over the Model Context Protocol (stdio,
// newline-delimited JSON-RPC 2.0) so agents can read usage, limits and a
// chart image. stdout carries protocol messages only; logs go to stderr.
package mcp

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/jauharibill/tokmon/internal/agg"
	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/format"
	"github.com/jauharibill/tokmon/internal/model"
	"github.com/jauharibill/tokmon/internal/report"
	"github.com/jauharibill/tokmon/internal/version"
)

const latestVersion = "2025-06-18"

var supportedVersions = map[string]bool{"2025-06-18": true, "2025-03-26": true, "2024-11-05": true}

// Server answers MCP requests from one client.
type Server struct {
	App *app.App
	// LiveClaude lets usage calls refresh exact Claude limits (keychain +
	// network, shared 5-min cache). Off by default: a headless server must
	// never block on a macOS keychain prompt.
	LiveClaude bool
	Now        func() time.Time
	Log        *log.Logger

	out  io.Writer
	wmu  sync.Mutex
	rmu  sync.Mutex
	last time.Time
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve reads requests from r until EOF and writes responses to w.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	s.out = w
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.Log == nil {
		s.Log = log.New(io.Discard, "", 0)
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req request
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			s.send(response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}})
			continue
		}
		if len(req.ID) == 0 { // notification: never answered
			continue
		}
		res, rerr := s.handle(ctx, req)
		resp := response{JSONRPC: "2.0", ID: req.ID}
		if rerr != nil {
			resp.Error = rerr
		} else {
			resp.Result = res
		}
		s.send(resp)
	}
	return sc.Err()
}

func (s *Server) send(r response) {
	b, err := json.Marshal(r)
	if err != nil {
		b, _ = json.Marshal(response{JSONRPC: "2.0", ID: r.ID, Error: &rpcError{-32603, "encode: " + err.Error()}})
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.out.Write(append(b, '\n'))
}

func (s *Server) handle(ctx context.Context, req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := latestVersion
		if supportedVersions[p.ProtocolVersion] {
			v = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "tokmon", "title": "tokmon AI usage monitor", "version": version.String()},
			"instructions": "tokmon reports AI token usage, API-equivalent cost and usage limits for Claude Code, Codex and opencode " +
				"on this machine. Use usage_overview for a summary with a chart image, usage_data for JSON, usage_limits for " +
				"remaining quota, recent_calls for individual calls. The usage tools attach the chart image by default; pass " +
				"image:false to skip it. Costs are list-price equivalents, not subscription bills.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": toolDefs()}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params"}
		}
		res, err := s.call(ctx, p.Name, p.Arguments)
		if err != nil {
			if _, unknown := err.(unknownTool); unknown {
				return nil, &rpcError{-32602, err.Error()}
			}
			return toolError(err.Error()), nil
		}
		return res, nil
	}
	return nil, &rpcError{-32601, "method not found: " + req.Method}
}

type unknownTool string

func (u unknownTool) Error() string { return "unknown tool: " + string(u) }

func toolError(msg string) map[string]any {
	return map[string]any{"content": []any{textBlock(msg)}, "isError": true}
}

func textBlock(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

// ---- tools ----

var (
	rangeProp = map[string]any{"type": "string", "enum": agg.RangeNames, "default": agg.DefaultRange,
		"description": "Time span: 1h (per minute), 6h (per 5 minutes), 24h (per hour), 7d/30d/90d (per day) or all (since the first call)."}
	providerProp = map[string]any{"type": "string", "enum": append([]string{""}, app.SourceNames...), "default": "",
		"description": "Only this provider; empty for all."}
	projectsProp = map[string]any{"type": "boolean", "default": false,
		"description": "Include per-project breakdown. Project paths can name clients: only set when the user asks for projects."}
	imageProp = map[string]any{"type": "boolean", "default": true,
		"description": "Attach the PNG chart. On by default; set false for text or JSON only."}
)

func toolDefs() []map[string]any {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	}
	ro := map[string]any{"readOnlyHint": true, "openWorldHint": false}
	return []map[string]any{
		{
			"name":  "usage_overview",
			"title": "AI usage overview (with chart)",
			"description": "Summary of AI token usage and API-equivalent cost on this machine (Claude Code, Codex, opencode) for a range, " +
				"with a PNG dashboard image: cost per day/hour stacked by provider, totals, per-provider share, usage limits and top models. " +
				"The text part works in any client. When replying in a chat channel (Slack, Telegram), include the image attachment " +
				"from this result in your reply so the user sees the chart.",
			"inputSchema": obj(map[string]any{"range": rangeProp, "provider": providerProp, "projects": projectsProp,
				"image": imageProp}),
			"annotations": ro,
		},
		{
			"name":  "usage_data",
			"title": "AI usage data (JSON + chart)",
			"description": "Machine-readable usage for a range: totals, per provider, top models, the cost/token/call series per hour or day split by provider, limits and unpriced models. " +
				"The chart image is attached by default; pass image:false for JSON only.",
			"inputSchema": obj(map[string]any{"range": rangeProp, "provider": providerProp, "projects": projectsProp, "image": imageProp}),
			"annotations": ro,
		},
		{
			"name":  "usage_limits",
			"title": "AI usage limits (with chart)",
			"description": "Remaining usage limits: Claude 5-hour and weekly windows (exact via OAuth when enabled in tokmon, else an estimate from logs) and Codex windows from its logs, with reset times and how fresh each value is. " +
				"The chart image is attached by default; range only affects that chart. Pass image:false for text only.",
			"inputSchema": obj(map[string]any{"range": rangeProp, "image": imageProp}),
			"annotations": ro,
		},
		{
			"name":        "recent_calls",
			"title":       "Recent AI calls",
			"description": "Most recent model calls with time, provider, model, tokens and API-equivalent cost.",
			"inputSchema": obj(map[string]any{
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 20},
				"provider": providerProp,
				"model":    map[string]any{"type": "string", "description": "Only models whose name contains this text."},
				"projects": projectsProp,
			}),
			"annotations": ro,
		},
	}
}

type args struct {
	Range    string `json:"range"`
	Provider string `json:"provider"`
	Projects bool   `json:"projects"`
	Image    *bool  `json:"image"`
	Limit    int    `json:"limit"`
	Model    string `json:"model"`
}

func (s *Server) call(ctx context.Context, name string, raw json.RawMessage) (map[string]any, error) {
	var a args
	if len(raw) > 0 && string(raw) != "null" {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&a); err != nil {
			return nil, fmt.Errorf("invalid arguments: %v", err)
		}
	}
	if a.Provider != "" {
		if n, ok := app.SourceName(a.Provider); ok {
			a.Provider = n
		} else {
			return nil, fmt.Errorf("unknown provider %q (use %s or empty for all)", a.Provider, strings.Join(app.SourceNames, ", "))
		}
	}
	rng, err := agg.NormalizeRange(a.Range)
	if err != nil {
		return nil, err
	}
	switch name {
	case "usage_overview":
		ov := s.overview(ctx, rng, a)
		text := report.Text(ov)
		content := []any{textBlock(text)}
		if wantsImage(a.Image) {
			blk, note, err := s.chart(ov, "overview", rng)
			if err != nil {
				return nil, err
			}
			if note != "" {
				text = strings.TrimRight(text, "\n") + "\n" + note + "\n"
				content[0] = textBlock(text)
			}
			content = append(content, blk)
		}
		return map[string]any{"content": content}, nil
	case "usage_data":
		ov := s.overview(ctx, rng, a)
		b, _ := json.Marshal(ov)
		var structured map[string]any
		_ = json.Unmarshal(b, &structured)
		content := []any{textBlock(string(b))}
		if wantsImage(a.Image) {
			blk, note, err := s.chart(ov, "data", rng)
			if err != nil {
				return nil, err
			}
			content = append(content, blk)
			if note != "" {
				content = append(content, textBlock(note))
			}
		}
		return map[string]any{"content": content, "structuredContent": structured}, nil
	case "usage_limits":
		ov := s.overview(ctx, rng, args{})
		var lines []string
		for _, l := range ov.Limits {
			lines = append(lines, report.LimitLine(l, ov.GeneratedAt))
		}
		if len(lines) == 0 {
			lines = append(lines, "no limit data")
		}
		text := strings.Join(lines, "\n")
		content := []any{textBlock(text)}
		if wantsImage(a.Image) {
			blk, note, err := s.chart(ov, "limits", rng)
			if err != nil {
				return nil, err
			}
			if note != "" {
				text += "\n" + note + "\n"
				content[0] = textBlock(text)
			}
			content = append(content, blk)
		}
		return map[string]any{
			"content":           content,
			"structuredContent": map[string]any{"limits": ov.Limits, "generated_at": ov.GeneratedAt},
		}, nil
	case "recent_calls":
		return s.recentCalls(rng, a), nil
	}
	return nil, unknownTool(name)
}

// wantsImage reports whether a chart should be attached; unset means yes.
func wantsImage(p *bool) bool { return p == nil || *p }

// chart renders the dashboard PNG and saves a copy under the export cache.
// The note is empty when the copy could not be written.
func (s *Server) chart(ov report.Overview, kind, rng string) (map[string]any, string, error) {
	b, err := report.PNG(ov)
	if err != nil {
		return nil, "", fmt.Errorf("render chart: %v", err)
	}
	note := ""
	if p, err := report.SaveImage(b, kind+"-"+rng, s.Now()); err == nil {
		note = "Chart image attached (also saved at " + p + ")."
	}
	return map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(b)}, note, nil
}

// refresh re-reads changed logs at most every 5 seconds.
func (s *Server) refresh() {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	if time.Since(s.last) < 5*time.Second {
		return
	}
	s.App.Refresh()
	for _, e := range s.App.Store.Errs() {
		s.Log.Println("warning:", e)
	}
	s.last = time.Now()
}

func (s *Server) limits(ctx context.Context, now time.Time) []model.LimitStatus {
	if s.LiveClaude {
		l, err := s.App.Limits(ctx, now)
		if err != nil {
			s.Log.Println("claude oauth:", err)
		}
		return l
	}
	return s.App.LimitsOffline(now)
}

func (s *Server) overview(ctx context.Context, rng string, a args) report.Overview {
	s.refresh()
	now := s.Now()
	return report.Build(s.App.Store.Events(), s.limits(ctx, now), s.App.EnabledSources(), now,
		report.Options{Range: rng, Provider: a.Provider, Projects: a.Projects})
}

func (s *Server) recentCalls(rng string, a args) map[string]any {
	s.refresh()
	n := a.Limit
	if n <= 0 {
		n = 20
	}
	n = min(n, 200)
	now := s.Now()
	per := agg.NewPeriod(rng, nil, time.Time{}, now, 0)
	evs := agg.Filter(s.App.Store.Events(), per.Start, a.Provider)
	type callOut struct {
		Time     time.Time `json:"time"`
		Provider string    `json:"provider"`
		Model    string    `json:"model"`
		Project  string    `json:"project,omitempty"`
		Input    int64     `json:"input_tokens"`
		Cache    int64     `json:"cache_read_tokens"`
		Output   int64     `json:"output_tokens"`
		CostUSD  *float64  `json:"cost_usd"`
	}
	var calls []callOut
	var lines []string
	for i := len(evs) - 1; i >= 0 && len(calls) < n; i-- {
		e := evs[i]
		if a.Model != "" && !strings.Contains(strings.ToLower(e.Model), strings.ToLower(a.Model)) {
			continue
		}
		c := callOut{Time: e.Time, Provider: e.Provider, Model: e.Model, Input: e.InputTokens(), Cache: e.CacheRead, Output: e.Out}
		cost := "?"
		if e.Priced {
			v := e.CostUSD
			c.CostUSD = &v
			cost = format.USD(v)
		}
		line := fmt.Sprintf("%s  %-11s %-28s in %-7s cache %-7s out %-7s %s", e.Time.Local().Format("02 Jan 15:04:05"),
			e.Provider, format.Trunc(e.Model, 28), format.Tokens(c.Input), format.Tokens(c.Cache), format.Tokens(c.Output), cost)
		if a.Projects {
			c.Project = format.Project(e.Project)
			line += "  " + c.Project
		}
		calls = append(calls, c)
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		lines = append(lines, "no calls in "+per.Span)
	}
	return map[string]any{
		"content":           []any{textBlock(strings.Join(lines, "\n"))},
		"structuredContent": map[string]any{"calls": calls, "span": per.Span},
	}
}
