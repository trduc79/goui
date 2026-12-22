//go:build windows

package envx

import (
	"os"
	"strings"
	"syscall"
	"unsafe"
)

const (
	hkeyCurrentUser  = 0x80000001
	hkeyLocalMachine = 0x80000002
	keyRead          = 0x20019
	regSZ            = 1
	regExpandSZ      = 2

	userEnvKey    = `Environment`
	machineEnvKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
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
	if v, expand, ok := registryValue(hkeyCurrentUser, userEnvKey, name); ok && v != "" {
		if expand {
			v = expandPercent(v, 0)
		}
		return v, SourceUser, true
	}
	if v, expand, ok := registryValue(hkeyLocalMachine, machineEnvKey, name); ok && v != "" {
		if expand {
			v = expandPercent(v, 0)
		}
		return v, SourceMachine, true
	}
	return "", SourceMissing, false
}

// expandPercent expands %NAME% like Windows does, but resolves NAME through
// the same layers (process, .env, user, machine) instead of the stale process
// environment only. The seen set stops a self-referencing value before it can
// branch, and depth stops very long chains.
func expandPercent(v string, depth int) string {
	return expandPercentSeen(v, depth, map[string]bool{})
}

func expandPercentSeen(v string, depth int, seen map[string]bool) string {
	if depth > 8 {
		return v
	}
	for n := 0; n < 32; n++ {
		i := strings.IndexByte(v, '%')
		if i < 0 {
			break
		}
		j := strings.IndexByte(v[i+1:], '%')
		if j < 0 {
			break
		}
		name := v[i+1 : i+1+j]
		if name == "" || seen[name] {
			break // empty, or a cycle: leave it as it is
		}
		val, ok := resolveRaw(name, depth, seen)
		if !ok {
			break // leave an unknown %NAME% as Windows does
		}
		v = v[:i] + val + v[i+j+2:]
	}
	return v
}

// resolveRaw looks name up without expanding registry values. seen holds the
// names being resolved, so a cycle stops instead of branching.
func resolveRaw(name string, depth int, seen map[string]bool) (string, bool) {
	if seen[name] {
		return "", false
	}
	seen[name] = true
	defer delete(seen, name)

	if v, ok := os.LookupEnv(name); ok && v != "" {
		return v, true
	}
	if v, ok := dotEnvValue(name); ok {
		return v, true
	}
	if v, expand, ok := registryValue(hkeyCurrentUser, userEnvKey, name); ok && v != "" {
		if expand {
			v = expandPercentSeen(v, depth+1, seen)
		}
		return v, true
	}
	if v, expand, ok := registryValue(hkeyLocalMachine, machineEnvKey, name); ok && v != "" {
		if expand {
			v = expandPercentSeen(v, depth+1, seen)
		}
		return v, true
	}
	return "", false
}

// registryValue reads one value read-only. expand says it is REG_EXPAND_SZ.
// ok is false when the key or value does not exist (or cannot be read).
func registryValue(root uintptr, subkey, name string) (value string, expand, ok bool) {
	sk, err := syscall.UTF16FromString(subkey)
	if err != nil {
		return "", false, false
	}
	var h uintptr
	if r, _, _ := procRegOpenKeyExW.Call(root, uintptr(unsafe.Pointer(&sk[0])), 0, keyRead, uintptr(unsafe.Pointer(&h))); r != 0 {
		return "", false, false
	}
	defer procRegCloseKey.Call(h)

	vn, err := syscall.UTF16FromString(name)
	if err != nil {
		return "", false, false
	}
	var typ, size uint32
	if r, _, _ := procRegQueryValueExW.Call(h, uintptr(unsafe.Pointer(&vn[0])), 0,
		uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&size))); r != 0 {
		return "", false, false
	}
	if size == 0 {
		return "", false, true
	}
	buf := make([]uint16, (size+1)/2)
	if r, _, _ := procRegQueryValueExW.Call(h, uintptr(unsafe.Pointer(&vn[0])), 0,
		uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
		return "", false, false
	}
	return syscall.UTF16ToString(buf), typ == regExpandSZ, true
}
