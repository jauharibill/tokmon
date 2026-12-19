// Command tokmon monitors AI token usage, cost and limits from local logs.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/agg"
	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/mcp"
	"github.com/jauharibill/tokmon/internal/pricing"
	"github.com/jauharibill/tokmon/internal/report"
	"github.com/jauharibill/tokmon/internal/tui"
	"github.com/jauharibill/tokmon/internal/version"
)

const usage = `tokmon — AI token usage, cost and limits from local logs

Usage:
  tokmon                     interactive dashboard
  tokmon --once [--since 7d] [--provider codex]
  tokmon prices update       refresh the price table from LiteLLM
  tokmon doctor              check data sources and the Claude OAuth chain step by step
  tokmon export [--format json|text|png] [--range 30d] [--provider codex] [--projects] [--out file]
                             usage report for agents, scripts and chat (png: dashboard image)
  tokmon mcp                 MCP server on stdio (tools: usage overview with chart image, usage data, limits, calls)
  tokmon sources             show which sources are on
  tokmon sources on|off <claude|codex|opencode|pi|omp|copilot|hermes|kilocode|cline|qwen|deepseek>...   switch sources (saved to config)
  tokmon sources toggle <name>...                    flip sources (saved to config)
  tokmon update [--check]    install the latest release the way tokmon was installed
  tokmon update --auto on|off   daily update check (on by default)
  tokmon version             print the version

Sources: Claude Code (~/.claude/projects), Codex (~/.codex/sessions),
opencode (~/.local/share/opencode/opencode.db, read-only).

Flags:
`

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "version" || os.Args[1] == "--version" || os.Args[1] == "-version" || os.Args[1] == "-v") {
		fmt.Println("tokmon", version.String())
		return
	}
	if len(os.Args) >= 3 && os.Args[1] == "prices" && os.Args[2] == "update" {
		n, err := pricing.Update()
		if err != nil {
			fmt.Fprintln(os.Stderr, "prices update:", err)
			os.Exit(1)
		}
		fmt.Printf("saved %d model prices to %s\n", n, pricing.CachePath())
		return
	}

	if len(os.Args) >= 2 && os.Args[1] == "doctor" {
		os.Exit(doctor())
	}
	if len(os.Args) >= 2 && os.Args[1] == "export" {
		os.Exit(exportCmd(os.Args[2:]))
	}
	if len(os.Args) >= 2 && os.Args[1] == "mcp" {
		os.Exit(mcpCmd(os.Args[2:]))
	}
	if len(os.Args) >= 2 && os.Args[1] == "update" {
		os.Exit(updateCmd(os.Args[2:]))
	}
	if len(os.Args) >= 2 && os.Args[1] == "sources" {
		os.Exit(sourcesCmd(os.Args[2:]))
	}

	fs := flag.NewFlagSet("tokmon", flag.ExitOnError)
	once := fs.Bool("once", false, "print a text summary and exit")
	since := fs.String("since", "", "start of range: 1h, 6h, 24h, 7d, 30d, today, month or YYYY-MM-DD (default: today for --once)")
	provider := fs.String("provider", "", "only this provider: claude-code, codex, opencode, pi, omp, copilot, hermes, kilocode, cline, qwen, deepseek")
	oauth := fs.Bool("claude-oauth", false, "EXPERIMENTAL: read exact Claude limits via the OAuth usage endpoint (token read from Keychain)")
	noCache := fs.Bool("no-cache", false, "ignore and do not write the parse cache")
	sources := fs.String("sources", "", "only read these sources this run, comma-separated: claude,codex,opencode,pi,omp,copilot,hermes,kilocode,cline,qwen,deepseek (not saved; see `tokmon sources`)")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, usage)
		fs.PrintDefaults()
	}
	_ = fs.Parse(os.Args[1:])

	srcs, err := app.ParseSources(*sources)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	a := app.New(app.Options{ClaudeOAuth: *oauth, NoCache: *noCache, Sources: srcs})
	a.Store.Load()

	if !*once {
		if err := tui.Run(a); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	now := time.Now()
	start, err := parseSince(*since, now)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	a.Refresh()
	lims, oerr := a.Limits(context.Background(), now)
	report.Once(os.Stdout, a.Store.Events(), lims, start, *provider, now)
	if oerr != nil {
		fmt.Fprintln(os.Stderr, "claude oauth failed (showing estimate):", oerr)
		fmt.Fprintln(os.Stderr, "run `tokmon doctor` for the step-by-step check")
	}
	for _, e := range a.Store.Errs() {
		fmt.Fprintln(os.Stderr, "warning:", e)
	}
	updateHint(a)
}

func parseSince(s string, now time.Time) (time.Time, error) {
	switch s {
	case "", "today":
		return agg.DayStart(now), nil
	case "month":
		return agg.MonthStart(now), nil
	case "all":
		return time.Time{}, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	if n, ok := strings.CutSuffix(s, "d"); ok {
		if d, err := strconv.Atoi(n); err == nil {
			return agg.DayStart(now).AddDate(0, 0, -(d - 1)), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("bad --since %q (use 1h, 6h, 24h, 7d, today, month, all or YYYY-MM-DD)", s)
}

func doctor() int {
	a := app.New(app.Options{})
	a.Store.Load()
	a.Refresh()
	fmt.Println("tokmon doctor (the access token is never printed)")
	group, failed := "", 0
	for _, c := range a.Diagnose(context.Background(), true) {
		if c.Group != group {
			group = c.Group
			fmt.Printf("\n%s\n", strings.ToUpper(group))
		}
		fmt.Printf("  %s %-18s %s\n", app.Mark(c.State), c.Name, c.Detail)
		if c.State == "fail" {
			failed++
		}
	}
	if failed > 0 {
		return 1
	}
	return 0
}

func sourcesCmd(args []string) int {
	a := app.New(app.Options{})
	if len(args) > 0 {
		verb := args[0]
		if (verb != "on" && verb != "off" && verb != "toggle") || len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: tokmon sources [on|off|toggle <claude|codex|opencode|pi|omp|copilot|hermes|kilocode|cline|qwen|deepseek>...]")
			return 2
		}
		names, err := app.ParseSources(strings.Join(args[1:], ","))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		for _, n := range names {
			on := verb == "on" || (verb == "toggle" && !a.SourceEnabled(n))
			if err := a.SetSourceEnabled(n, on); err != nil {
				fmt.Fprintln(os.Stderr, "save config:", err)
				return 1
			}
		}
	}
	for _, n := range app.SourceNames {
		st := "on "
		if !a.SourceEnabled(n) {
			st = "off"
		}
		fmt.Printf("  %s  %s\n", st, n)
	}
	if len(args) > 0 {
		fmt.Println("saved to", app.ConfigPath())
	}
	return 0
}

func exportCmd(args []string) int {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	formatF := fs.String("format", "json", "json, text or png")
	rangeF := fs.String("range", agg.DefaultRange, "1h, 6h, 24h, 7d, 30d, 90d or all")
	provider := fs.String("provider", "", "only this provider: claude-code, codex, opencode, pi, omp, copilot, hermes, kilocode, cline, qwen, deepseek")
	projects := fs.Bool("projects", false, "include the per-project breakdown (project paths may name clients)")
	out := fs.String("out", "", "output file; default stdout (png: saved under the cache dir, path printed)")
	sources := fs.String("sources", "", "only these sources this run: claude,codex,opencode,pi,omp,copilot,hermes,kilocode,cline,qwen,deepseek")
	_ = fs.Parse(args)

	rng, err := agg.NormalizeRange(*rangeF)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	srcs, err := app.ParseSources(*sources)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	a := app.New(app.Options{Sources: srcs})
	a.Store.Load()
	a.Refresh()
	now := time.Now()
	ov := report.Build(a.Store.Events(), a.LimitsOffline(now), a.EnabledSources(), now,
		report.Options{Range: rng, Provider: *provider, Projects: *projects})
	b, err := report.Render(ov, *formatF)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	switch {
	case *out == "" && *formatF == "png":
		p, err := report.SaveImage(b, "overview-"+rng, now)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println(p)
	case *out == "" || *out == "-":
		os.Stdout.Write(b)
	default:
		if err := os.WriteFile(*out, b, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Fprintln(os.Stderr, "wrote", *out)
	}
	return 0
}

func mcpCmd(args []string) int {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	live := fs.Bool("claude-oauth", false, "let tool calls refresh exact Claude limits (keychain + network, shared 5-min cache); default: use the last shared result or the estimate")
	sources := fs.String("sources", "", "only these sources: claude,codex,opencode,pi,omp,copilot,hermes,kilocode,cline,qwen,deepseek")
	_ = fs.Parse(args)
	srcs, err := app.ParseSources(*sources)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	a := app.New(app.Options{Sources: srcs})
	a.Store.Load()
	logger := log.New(os.Stderr, "tokmon mcp: ", log.LstdFlags)
	s := &mcp.Server{App: a, LiveClaude: *live, Log: logger}
	if err := s.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		logger.Println(err)
		return 1
	}
	return 0
}
