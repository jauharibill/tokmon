package source

import (
	"os"
	"path/filepath"

	"github.com/jauharibill/tokmon/internal/watch"
)

// dataFiles lists where a tool keeps one data file: first the XDG-style path
// under home (the macOS and Linux location), then, when the environment has
// them, the Windows folders %LOCALAPPDATA% and %APPDATA%. Tools built on
// different runtimes disagree on which they use, so both are checked.
func dataFiles(home, xdg, win string) []string {
	out := []string{filepath.Join(home, filepath.FromSlash(xdg))}
	if win != "" {
		for _, env := range []string{"LOCALAPPDATA", "APPDATA"} {
			if d := os.Getenv(env); d != "" {
				out = append(out, filepath.Join(d, filepath.FromSlash(win)))
			}
		}
	}
	return out
}

// pickFile returns the first existing candidate, else the first candidate.
func pickFile(cands []string) string {
	for _, p := range cands {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return cands[0]
}

// watchParents returns the directories holding the candidate files, so new
// activity is noticed wherever the tool writes.
func watchParents(cands []string) []watch.Target {
	seen := map[string]bool{}
	var out []watch.Target
	for _, p := range cands {
		d := filepath.Dir(p)
		if !seen[d] {
			seen[d] = true
			out = append(out, watch.Target{Path: d})
		}
	}
	return out
}
