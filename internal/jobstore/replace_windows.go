//go:build windows

package jobstore

import (
	"os"
	"syscall"
	"time"
	"unsafe"
)

var procReplaceFile = syscall.NewLazyDLL("kernel32.dll").NewProc("ReplaceFileW")

// replaceFile puts tmp in place of path. os.Rename (MoveFileEx) refuses to
// replace a file that a reader has open, even one that allows deletion, so
// ReplaceFileW is tried first; it is made for this and keeps the target's
// attributes. A missing target, or a failure, falls back to a plain rename,
// retried briefly for transient sharing violations.
func replaceFile(tmp, path string) error {
	to, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	from, err := syscall.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	var last error
	for i := 0; i < 20; i++ {
		if _, serr := os.Stat(path); os.IsNotExist(serr) {
			last = os.Rename(tmp, path)
		} else if r, _, rerr := procReplaceFile.Call(
			uintptr(unsafe.Pointer(to)), uintptr(unsafe.Pointer(from)), 0, 0, 0, 0); r != 0 {
			return nil
		} else {
			last = rerr
		}
		if last == nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return last
}
