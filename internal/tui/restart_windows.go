//go:build windows

package tui

import (
	"os"
	"os/exec"
)

// restart launches a fresh tokmon and lets this process exit: Windows has no
// exec that replaces the running process in place.
func restart(exe string) error {
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}
