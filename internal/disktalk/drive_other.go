//go:build !windows

package disktalk

import (
	"errors"
	"io/fs"
	"syscall"
)

type threadHandle uintptr

func currentThread() threadHandle { return 0 }

// There is no CancelSynchronousIo here; the watchdog can only abandon a worker.
func cancelSyncIO(threadHandle) {}

func IsDown(err error) bool {
	var en syscall.Errno
	return errors.As(err, &en) && (en == syscall.ENODEV || en == syscall.ENETUNREACH || en == syscall.EACCES)
}

func IsDiskFull(err error) bool { return errors.Is(err, syscall.ENOSPC) }

func IsPathNotFound(err error) bool { return errors.Is(err, fs.ErrNotExist) }

func ErrCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrStalled) {
		return "stalled"
	}
	return shortErr(err)
}
