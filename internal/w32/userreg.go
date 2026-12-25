//go:build windows

package w32

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	procRegCreateKeyExW  = advapi32.NewProc("RegCreateKeyExW")
	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW   = advapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW  = advapi32.NewProc("RegDeleteValueW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")
)

const (
	hkcu              = 0x80000001
	regKeyRead        = 0x20019
	regKeyWrite       = 0x20006
	regTypeSZ         = 1
	regTypeExpandSZ   = 2
	errorFileNotFound = 2
)

// UserRegistryString reads a string value under HKEY_CURRENT_USER, unexpanded.
// ok is false when the key or the value does not exist.
func UserRegistryString(subkey, name string) (value string, ok bool, err error) {
	sk, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		return "", false, err
	}
	vn, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false, err
	}
	var h uintptr
	r, _, _ := procRegOpenKeyExW.Call(hkcu, uintptr(unsafe.Pointer(sk)), 0, regKeyRead, uintptr(unsafe.Pointer(&h)))
	if r == errorFileNotFound {
		return "", false, nil
	}
	if r != 0 {
		return "", false, fmt.Errorf("open registry key: %w", syscall.Errno(r))
	}
	defer procRegCloseKey.Call(h)

	var typ, size uint32
	r, _, _ = procRegQueryValueExW.Call(h, uintptr(unsafe.Pointer(vn)), 0,
		uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&size)))
	if r == errorFileNotFound {
		return "", false, nil
	}
	if r != 0 {
		return "", false, fmt.Errorf("read registry value: %w", syscall.Errno(r))
	}
	if typ != regTypeSZ && typ != regTypeExpandSZ {
		return "", false, fmt.Errorf("registry value has type %d, not a string", typ)
	}
	buf := make([]uint16, size/2+1)
	size = uint32(len(buf) * 2)
	r, _, _ = procRegQueryValueExW.Call(h, uintptr(unsafe.Pointer(vn)), 0,
		uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r != 0 {
		return "", false, fmt.Errorf("read registry value: %w", syscall.Errno(r))
	}
	return syscall.UTF16ToString(buf), true, nil
}

// SetUserRegistryString writes a REG_SZ value under HKEY_CURRENT_USER, creating
// the key if needed. Errors never carry the value.
func SetUserRegistryString(subkey, name, value string) error {
	sk, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		return err
	}
	vn, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	data, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	var h uintptr
	if r, _, _ := procRegCreateKeyExW.Call(hkcu, uintptr(unsafe.Pointer(sk)), 0, 0, 0, regKeyWrite, 0,
		uintptr(unsafe.Pointer(&h)), 0); r != 0 {
		return fmt.Errorf("open registry key for writing: %w", syscall.Errno(r))
	}
	defer procRegCloseKey.Call(h)
	if r, _, _ := procRegSetValueExW.Call(h, uintptr(unsafe.Pointer(vn)), 0, regTypeSZ,
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2)); r != 0 {
		return fmt.Errorf("write registry value: %w", syscall.Errno(r))
	}
	return nil
}

// DeleteUserRegistryValue removes a value under HKEY_CURRENT_USER. A value that
// is not there is not an error.
func DeleteUserRegistryValue(subkey, name string) error {
	sk, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		return err
	}
	vn, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	var h uintptr
	r, _, _ := procRegOpenKeyExW.Call(hkcu, uintptr(unsafe.Pointer(sk)), 0, regKeyWrite, uintptr(unsafe.Pointer(&h)))
	if r == errorFileNotFound {
		return nil
	}
	if r != 0 {
		return fmt.Errorf("open registry key for writing: %w", syscall.Errno(r))
	}
	defer procRegCloseKey.Call(h)
	if r, _, _ := procRegDeleteValueW.Call(h, uintptr(unsafe.Pointer(vn))); r != 0 && r != errorFileNotFound {
		return fmt.Errorf("delete registry value: %w", syscall.Errno(r))
	}
	return nil
}

// BroadcastEnvironmentChange tells running programs (Explorer above all) that
// the user environment changed, so what they start next sees the new values.
func BroadcastEnvironmentChange() error {
	const (
		hwndBroadcast   = 0xffff
		wmSettingChange = 0x001A
	)
	env, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return err
	}
	if _, ok := SendMessageTimeout(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(env)), SMTO_ABORTIFHUNG, 5000); !ok {
		return fmt.Errorf("some window did not take the environment change in time")
	}
	return nil
}
