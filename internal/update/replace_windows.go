//go:build windows

package update

import "os"

// replaceExe swaps the running binary: Windows lets a running executable be
// renamed but not overwritten or deleted, so the old one moves aside first.
func replaceExe(tmp, exe string) error {
	old := exe + ".old"
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return err
	}
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Rename(old, exe) // put the old binary back
		return err
	}
	// Deleting the old binary only works once this process has exited; the
	// next start removes it.
	_ = os.Remove(old)
	return nil
}

// cleanupOld removes the previous binary an update left beside exe.
func cleanupOld(exe string) {
	if exe != "" {
		_ = os.Remove(exe + ".old")
	}
}
