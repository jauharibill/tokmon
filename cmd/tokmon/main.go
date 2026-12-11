// Command tokmon monitors AI token usage, cost and limits from local logs.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jauharibill/tokmon/internal/agg"
	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/pricing"
	"github.com/jauharibill/tokmon/internal/report"
	"github.com/jauharibill/tokmon/internal/tui"
)

const usage = `tokmon — AI token usage, cost and limits from local logs

Usage:
  tokmon                     interactive dashboard
  tokmon --once [--since 7d] [--provider codex]
  tokmon prices update       refresh the price table from LiteLLM

Sources: Claude Code (~/.claude/projects), Codex (~/.codex/sessions),
opencode (~/.local/share/opencode/opencode.db, read-only).

Flags:
`

func main() {
	if len(os.Args) >= 3 && os.Args[1] == "prices" && os.Args[2] == "update" {
		n, err := pricing.Update()
		if err != nil {
			fmt.Fprintln(os.Stderr, "prices update:", err)
			os.Exit(1)
		}
		fmt.Printf("saved %d model prices to %s\n", n, pricing.CachePath())
		return
	}

	fs := flag.NewFlagSet("tokmon", flag.ExitOnError)
	once := fs.Bool("once", false, "print a text summary and exit")
	since := fs.String("since", "", "start of range: 24h, 7d, 30d, today, month or YYYY-MM-DD (default: today for --once)")
	provider := fs.String("provider", "", "only this provider: claude-code, codex, opencode")
	oauth := fs.Bool("claude-oauth", false, "EXPERIMENTAL: read exact Claude limits via the OAuth usage endpoint (token read from Keychain)")
	noCache := fs.Bool("no-cache", false, "ignore and do not write the parse cache")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, usage)
		fs.PrintDefaults()
	}
	_ = fs.Parse(os.Args[1:])

	a := app.New(app.Options{ClaudeOAuth: *oauth, NoCache: *noCache})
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
	lims, _ := a.Limits(context.Background(), now)
	report.Once(os.Stdout, a.Store.Events(), lims, start, *provider, now)
	for _, e := range a.Store.Errs() {
		fmt.Fprintln(os.Stderr, "warning:", e)
	}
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
	return time.Time{}, fmt.Errorf("bad --since %q (use 24h, 7d, today, month, all or YYYY-MM-DD)", s)
}
