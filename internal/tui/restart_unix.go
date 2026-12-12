//go:build unix

package tui

import (
	"os"
	"syscall"
)

// restart replaces this process with exe, keeping the arguments.
func restart(exe string) error {
	return syscall.Exec(exe, append([]string{exe}, os.Args[1:]...), os.Environ())
}
