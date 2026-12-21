//go:build windows

package radar

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

// The hub lock on Windows: LockFileEx on one byte of .lock, held for the life of
// the process. Unlike a pid file it is released by the system when the process
// dies, so a crash never leaves a stale lock.

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32.NewProc("LockFileEx")
	procUnlockFileEx = kernel32.NewProc("UnlockFileEx")
)

const (
	lockfileFailImmediately = 0x1
	lockfileExclusiveLock   = 0x2
	errorLockViolation      = syscall.Errno(33)
)

type fileLock struct {
	f  *os.File
	ol syscall.Overlapped
}

func acquireLock(path string) (*fileLock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	l := &fileLock{f: f}
	r1, _, e := procLockFileEx.Call(f.Fd(), lockfileExclusiveLock|lockfileFailImmediately, 0, 1, 0, uintptr(unsafe.Pointer(&l.ol)))
	if r1 == 0 {
		f.Close()
		if errors.Is(e, errorLockViolation) {
			return nil, ErrLocked
		}
		return nil, e
	}
	return l, nil
}

func (l *fileLock) release() error {
	procUnlockFileEx.Call(l.f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&l.ol)))
	return l.f.Close()
}
