//go:build !windows

package jobstore

import "syscall"

// processAlive reports whether pid names a running process. Signal 0 checks
// for existence without touching it; a permission error still means it exists.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
