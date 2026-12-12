package app

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/jauharibill/tokmon/internal/update"
	"github.com/jauharibill/tokmon/internal/version"
)

// UpdateCheckEnabled reports whether tokmon may check GitHub for a new
// release (at most once a day). On by default; off with "update_check": false
// in the config or TOKMON_NO_UPDATE_CHECK=1.
func (a *App) UpdateCheckEnabled() bool {
	if v := os.Getenv("TOKMON_NO_UPDATE_CHECK"); v != "" && v != "0" {
		return false
	}
	return a.Cfg.UpdateCheck == nil || *a.Cfg.UpdateCheck
}

// SetUpdateCheck switches the daily update check and saves the choice.
func (a *App) SetUpdateCheck(on bool) error {
	a.Cfg.UpdateCheck = &on
	return a.SaveConfig()
}

// updateChecks reports the version, how updates install, and the latest
// release (from the shared cache; the network only when a check is due).
func (a *App) updateChecks(ctx context.Context) []Check {
	cur := version.String()
	cs := []Check{{"update", "version", "ok", "tokmon " + cur}}
	plan := update.Detect()
	if plan.Method == update.Unknown {
		cs = append(cs, Check{"update", "install method", "warn", plan.Reason})
	} else {
		cs = append(cs, Check{"update", "install method", "ok", plan.Method.String() + " (" + plan.Exe + ")"})
	}
	if !a.UpdateCheckEnabled() {
		return append(cs, Check{"update", "latest release", "off", "automatic check is off (menu → Updates, or \"update_check\" in the config)"})
	}
	st, err := update.Check(ctx, false, time.Now())
	switch {
	case st.Latest == "" && err != nil:
		cs = append(cs, Check{"update", "latest release", "warn", "check failed: " + err.Error()})
	case st.Latest == "":
		cs = append(cs, Check{"update", "latest release", "warn", "not checked yet"})
	case st.Newer(cur):
		cs = append(cs, Check{"update", "latest release", "warn", fmt.Sprintf("%s available (checked %s) · install: tokmon update · %s",
			st.Latest, st.CheckedAt.Local().Format("02 Jan 15:04"), plan.Command(st.Latest))})
	default:
		cs = append(cs, Check{"update", "latest release", "ok", fmt.Sprintf("%s, up to date (checked %s)", st.Latest, st.CheckedAt.Local().Format("02 Jan 15:04"))})
	}
	return cs
}
