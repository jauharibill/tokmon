//go:build !windows

package update

import "os"

// replaceExe atomically replaces exe with the freshly downloaded binary.
func replaceExe(tmp, exe string) error { return os.Rename(tmp, exe) }

// cleanupOld does nothing outside Windows: the old binary is replaced in
// place, never moved aside.
func cleanupOld(string) {}
