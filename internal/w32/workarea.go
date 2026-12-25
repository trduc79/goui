//go:build windows

package w32

import "unsafe"

var procSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")

// WorkArea is the primary screen without the taskbar and other app bars; ok is
// false when it cannot be read.
func WorkArea() (r RECT, ok bool) {
	const spiGetWorkArea = 0x0030
	ret, _, _ := procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&r)), 0)
	return r, ret != 0
}
