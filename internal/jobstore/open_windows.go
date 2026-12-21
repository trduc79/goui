//go:build windows

package jobstore

import (
	"os"
	"syscall"
)

// openShared opens path for reading and lets a writer replace it. Go's os.Open
// does not pass FILE_SHARE_DELETE, so on Windows a rename over a file a reader
// has open fails with a sharing violation; this passes it.
func openShared(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}
