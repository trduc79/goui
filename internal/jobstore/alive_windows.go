//go:build windows

package jobstore

import (
	"errors"
	"os"
)

// processAlive reports whether pid names a running process. On Windows
// FindProcess opens the process and fails when it does not exist; access
// denied means it exists but belongs to another user or is elevated, so it
// counts as alive rather than being pruned.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return errors.Is(err, os.ErrPermission)
	}
	_ = p.Release()
	return true
}
