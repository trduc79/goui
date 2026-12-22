//go:build windows

package w32

import (
	"syscall"
	"unsafe"
)

var (
	advapi32                = syscall.NewLazyDLL("advapi32.dll")
	procOpenProcessToken    = advapi32.NewProc("OpenProcessToken")
	procGetTokenInformation = advapi32.NewProc("GetTokenInformation")
)

const (
	tokenQuery          = 0x0008
	tokenElevationClass = 20 // TokenElevation
)

// IsElevated reports whether this process runs with an elevated token (high
// integrity). The error is non-nil when the token cannot be read; a caller
// using this for a security decision must treat that as elevated (fail closed).
func IsElevated() (bool, error) {
	proc, _ := syscall.GetCurrentProcess()
	var token syscall.Handle
	if r, _, err := procOpenProcessToken.Call(uintptr(proc), tokenQuery, uintptr(unsafe.Pointer(&token))); r == 0 {
		return false, err
	}
	defer syscall.CloseHandle(token)
	var elevation, size uint32
	if r, _, err := procGetTokenInformation.Call(uintptr(token), tokenElevationClass,
		uintptr(unsafe.Pointer(&elevation)), unsafe.Sizeof(elevation), uintptr(unsafe.Pointer(&size))); r == 0 {
		return false, err
	}
	return elevation != 0, nil
}
