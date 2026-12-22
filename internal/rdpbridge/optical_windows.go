//go:build windows

package rdpbridge

import (
	"image"

	"goui/internal/w32"
)

// Windows host-side optical adapters: the half of the optical carrier that goui
// itself runs. The host reads the remote->host uplink by screenshotting the
// Windows App session window and lets visualcode locate the GVC code within it;
// it writes the host->remote downlink by posting typed lines into the session's
// input window (IHWindowClass), where they land in the helper's focused sink.
//
// The in-session helper half (the billboard window that renders GVC codes and
// the input sink that receives the typed lines) is a separate binary that runs
// inside the remote desktop; see billboard_windows.go.
//
// These adapters are exercised live, not in unit tests: there is no remote
// session in CI. They use only w32 primitives that are already covered
// (CaptureWindow via PrintWindow, PostText via WM_CHAR), so the untested surface
// here is just the wiring.

// WindowCapturer implements ScreenReader by screenshotting a window. The whole
// window image is handed to visualcode.Decode, which finds the GVC code by its
// border ring, so the exact billboard position need not be known in advance.
type WindowCapturer struct {
	HWND uintptr // the Windows App session window (TscShellContainerClass)
	// RestoreMinimized restores the window behind the user's windows, without
	// activating it, when a capture finds it minimized: a minimized session
	// draws nothing (R3). Background sessions set it; the foreground brings the
	// session forward anyway.
	RestoreMinimized bool
}

// Capture returns the current pixels of the session window.
func (c WindowCapturer) Capture() (image.Image, error) {
	if c.RestoreMinimized && w32.IsIconic(c.HWND) {
		restoreSessionBehind(c.HWND)
	}
	return w32.CaptureWindow(c.HWND)
}

func init() { workstationLocked = w32.WorkstationLocked }

// restoreSessionBehind restores a minimized session window behind the user's
// windows, without activating it, and says so. Only a Remote Desktop client's
// window is touched: a handle left over from a closed session may name another
// app's window now. It reports whether the window is no longer minimized.
func restoreSessionBehind(session uintptr) bool {
	if !validInputExe(w32.ProcessName(w32.WindowPID(session))) {
		return false
	}
	if !w32.RestoreBehind(session) {
		return false
	}
	Stats.Inc("session.restored", 1)
	Logf("host: the session window was minimized; restored it behind your windows, without focus")
	return true
}

// giveForegroundBack puts the user's window back in front, without a key,
// after something of goui's brought the session forward. user is the window
// that was in front before; nothing happens when it is gone or already back.
func giveForegroundBack(user uintptr) {
	if user == 0 || !w32.IsWindow(user) || w32.IsForegroundWindow(user) {
		return
	}
	if w32.ActivateWithoutKeys(user) {
		Stats.Inc("session.gaveback", 1)
		Logf("host: gave your window %#x the foreground back", user)
		return
	}
	Logf("host: could not give your window %#x the foreground back", user)
}
