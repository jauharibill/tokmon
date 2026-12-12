package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jauharibill/tokmon/internal/app"
	"github.com/jauharibill/tokmon/internal/update"
	"github.com/jauharibill/tokmon/internal/version"
)

// updateCmd implements `tokmon update [--check] [--auto on|off]`.
func updateCmd(args []string) int {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	checkOnly := fs.Bool("check", false, "only check for a new release, do not install")
	auto := fs.String("auto", "", "turn the daily update check on or off (saved to config)")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, "Usage: tokmon update [--check] [--auto on|off]\n\n"+
			"Checks GitHub for a newer release and installs it the way tokmon was\n"+
			"installed (Homebrew, go install, or a release binary).\n\n")
		fs.PrintDefaults()
	}
	_ = fs.Parse(args)

	if *auto != "" {
		a := app.New(app.Options{})
		on := *auto == "on" || *auto == "true"
		if !on && *auto != "off" && *auto != "false" {
			fmt.Fprintln(os.Stderr, "--auto takes on or off")
			return 2
		}
		if err := a.SetUpdateCheck(on); err != nil {
			fmt.Fprintln(os.Stderr, "could not save config:", err)
			return 1
		}
		fmt.Printf("daily update check %s (saved to %s)\n", map[bool]string{true: "on", false: "off"}[on], app.ConfigPath())
		return 0
	}

	cur := version.String()
	ctx := context.Background()
	st, err := update.Check(ctx, true, time.Now())
	if err != nil {
		fmt.Fprintln(os.Stderr, "update check failed:", err)
		return 1
	}
	plan := update.Detect()
	if !st.Newer(cur) {
		if cur == "dev" {
			fmt.Printf("latest release is %s; this is a development build (%s)\n", st.Latest, plan.Reason)
		} else {
			fmt.Printf("tokmon %s is up to date (latest release %s)\n", cur, st.Latest)
		}
		return 0
	}
	fmt.Printf("tokmon %s is available (you have %s): %s\n", st.Latest, cur, st.URL)
	if plan.Method == update.Unknown {
		fmt.Fprintln(os.Stderr, "cannot install automatically:", plan.Reason)
		return 1
	}
	fmt.Printf("install via %s: %s\n", plan.Method, plan.Command(st.Latest))
	if *checkOnly {
		return 0
	}
	res, err := update.Install(ctx, plan, st, st.Latest)
	if err != nil {
		fmt.Fprintln(os.Stderr, "update failed:", err)
		return 1
	}
	fmt.Printf("updated to tokmon %s (%s)\n", res.Version, res.Exe)
	return 0
}

// updateHint prints a one-line notice to stderr when the cached check knows
// of a newer release. It never uses the network.
func updateHint(a *app.App) {
	if !a.UpdateCheckEnabled() {
		return
	}
	if st := update.Load(); st.Newer(version.String()) {
		fmt.Fprintf(os.Stderr, "tokmon %s is available (you have %s) · run: tokmon update\n", st.Latest, version.String())
	}
}
