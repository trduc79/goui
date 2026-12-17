//go:build windows

package rdpbridge

import (
	"context"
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
}

// Capture returns the current pixels of the session window.
func (c WindowCapturer) Capture() (image.Image, error) {
	return w32.CaptureWindow(c.HWND)
}

// KeyTyper implements LineWriter by posting a line of WM_CHAR events followed by
// Enter into a window. Posting WM_CHAR (rather than SendInput scancodes) means
// the remote keyboard layout does not reinterpret the characters.
type KeyTyper struct {
	HWND uintptr // the session input window (IHWindowClass)
}

// TypeLine posts line plus a submitting Enter. ctx is accepted for interface
// symmetry; PostText does not block on the remote.
func (k KeyTyper) TypeLine(ctx context.Context, line string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return w32.PostText(k.HWND, line, true)
}

// NewWindowsHostTransport builds the host optical Transport over a live session:
// sessionHWND is screenshotted for the uplink, inputHWND is typed into for the
// downlink. Pair it with a Link (and a Sealer) exactly like the loopback tests.
func NewWindowsHostTransport(sessionHWND, inputHWND uintptr, o OpticalOptions) Transport {
	return NewHostTransport(KeyTyper{HWND: inputHWND}, WindowCapturer{HWND: sessionHWND}, o)
}
