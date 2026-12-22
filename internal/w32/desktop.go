//go:build windows

package w32

import "time"

var (
	procOpenInputDesktop = user32.NewProc("OpenInputDesktop")
	procSwitchDesktop    = user32.NewProc("SwitchDesktop")
	procCloseDesktop     = user32.NewProc("CloseDesktop")
)

const (
	desktopSwitchDesktop = 0x0100 // DESKTOP_SWITCHDESKTOP

	// HWND_BOTTOM puts a window at the bottom of the z-order (SetWindowPos).
	HWND_BOTTOM = 1
)

// WorkstationLocked reports whether the local workstation is locked, or
// another secure desktop (a UAC prompt) has the input: then goui's windows are
// not shown, captures come back blank and input does not reach them. While it
// is unlocked, the input desktop opens and can be switched to (it already is
// the one shown, so nothing changes); while it is locked, Winlogon's desktop
// has the input and one or the other fails.
func WorkstationLocked() bool {
	h, _, _ := procOpenInputDesktop.Call(0, 0, desktopSwitchDesktop)
	if h == 0 {
		return true
	}
	defer procCloseDesktop.Call(h)
	ok, _, _ := procSwitchDesktop.Call(h)
	return ok == 0
}

// RestoreBehind restores a minimized window without activating it and puts it
// at the bottom of the z-order, behind the user's windows, where it can be
// captured. A window that takes the foreground anyway while it is shown gives
// it back. It reports whether the window is no longer minimized.
func RestoreBehind(hwnd uintptr) bool {
	if hwnd == 0 || !IsWindow(hwnd) {
		return false
	}
	if !IsIconic(hwnd) {
		return true
	}
	foreground := RootWindow(GetForegroundWindow())
	ShowWindow(hwnd, SW_SHOWNOACTIVATE)
	SetWindowPos(hwnd, HWND_BOTTOM, 0, 0, 0, 0, SWP_NOMOVE|SWP_NOSIZE|SWP_NOACTIVATE)
	root := RootWindow(hwnd)
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if foreground != 0 && foreground != root && RootWindow(GetForegroundWindow()) == root {
			_ = EnsureForeground(foreground, time.Second)
			SetWindowPos(hwnd, HWND_BOTTOM, 0, 0, 0, 0, SWP_NOMOVE|SWP_NOSIZE|SWP_NOACTIVATE)
			break
		}
	}
	return !IsIconic(hwnd)
}
