//go:build windows

package disktalk

import (
	"os"
	"syscall"
)

// FILE_FLAG_WRITE_THROUGH: a write does not return until it is on the drive.
const fileFlagWriteThrough = 0x80000000

// CreateThrough makes a new file with FILE_FLAG_WRITE_THROUGH, for the D0
// measurement of what the flag costs on the redirected drive.
func (OSFS) CreateThrough(path string) (File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_WRITE, syscall.FILE_SHARE_READ, nil,
		syscall.CREATE_NEW, syscall.FILE_ATTRIBUTE_NORMAL|fileFlagWriteThrough, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}
