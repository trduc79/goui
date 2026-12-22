//go:build windows

package envx

import (
	"os"
	"syscall"
	"unsafe"
)

const (
	hkeyCurrentUser  = 0x80000001
	hkeyLocalMachine = 0x80000002
	keyRead          = 0x20019
	regSZ            = 1
	regExpandSZ      = 2
)

var (
	advapi32             = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")
)

// lookupPlatform reads the variables Windows itself holds for new processes:
// the user environment first (it overrides the machine one), then the machine
// environment. This is what a process started before setx does not see.
func lookupPlatform(name string) (string, Source, bool) {
	if v, ok := registryValue(hkeyCurrentUser, `Environment`, name); ok {
		return v, SourceUser, true
	}
	if v, ok := registryValue(hkeyLocalMachine, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, name); ok {
		return v, SourceMachine, true
	}
	return "", SourceMissing, false
}

// registryValue reads one value read-only. ok is false when the key or value
// does not exist (or cannot be read).
func registryValue(root uintptr, subkey, name string) (string, bool) {
	sk, err := syscall.UTF16FromString(subkey)
	if err != nil {
		return "", false
	}
	var h uintptr
	if r, _, _ := procRegOpenKeyExW.Call(root, uintptr(unsafe.Pointer(&sk[0])), 0, keyRead, uintptr(unsafe.Pointer(&h))); r != 0 {
		return "", false
	}
	defer procRegCloseKey.Call(h)

	vn, err := syscall.UTF16FromString(name)
	if err != nil {
		return "", false
	}
	var typ, size uint32
	if r, _, _ := procRegQueryValueExW.Call(h, uintptr(unsafe.Pointer(&vn[0])), 0,
		uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&size))); r != 0 {
		return "", false
	}
	if size == 0 {
		return "", true
	}
	buf := make([]uint16, (size+1)/2)
	if r, _, _ := procRegQueryValueExW.Call(h, uintptr(unsafe.Pointer(&vn[0])), 0,
		uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
		return "", false
	}
	v := syscall.UTF16ToString(buf)
	if typ == regExpandSZ {
		v = os.ExpandEnv(v)
	}
	return v, true
}
