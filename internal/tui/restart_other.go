//go:build !unix && !windows

package tui

import "errors"

func restart(exe string) error {
	return errors.New("restart is not supported on this OS; start tokmon again")
}
