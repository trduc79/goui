//go:build windows

package rdpbridge

import (
	"fmt"
	"strings"
	"time"

	"goui/internal/w32"
)

// validInputExe reports whether exe is a Remote Desktop client.
func validInputExe(exe string) bool {
	return strings.EqualFold(exe, "mstsc.exe") || strings.EqualFold(exe, "msrdc.exe")
}

// validInputClass reports whether class is a Remote Desktop input/top window.
func validInputClass(class string) bool {
	return strings.EqualFold(class, "IHWindowClass") || strings.EqualFold(class, "TscShellContainerClass")
}

// validInputTarget reports whether hwnd still belongs to a Remote Desktop
// client input window. Handles are recycled: posting to a stale one types into
// whatever window owns it now, so every posted batch checks first.
func validInputTarget(hwnd uintptr) bool {
	if hwnd == 0 || !w32.IsWindow(hwnd) {
		return false
	}
	return validInputExe(w32.ProcessName(w32.WindowPID(hwnd))) && validInputClass(w32.ClassName(hwnd))
}

// postTextKeys posts text as WM_KEYDOWN/WM_KEYUP key messages with scan codes,
// which is how background input reaches a window. Only unshifted keys are
// sent: lowercase letters, digits, space and Enter. The helper decodes lines
// case-insensitively for exactly this reason (HelloCapLowerLines).
func postTextKeys(hwnd uintptr, text string, delay time.Duration) error {
	if !validInputTarget(hwnd) {
		return fmt.Errorf("refusing to post keys: window %#x is not a Remote Desktop input window (stale handle?)", hwnd)
	}
	for _, r := range strings.ToLower(text) {
		var vk uint16
		switch {
		case r >= 'a' && r <= 'z':
			vk = uint16(r) - 'a' + 'A'
		case r >= '0' && r <= '9':
			vk = uint16(r)
		case r == ' ':
			vk = w32.VK_SPACE
		case r == '\n' || r == '\r':
			vk = w32.VK_RETURN
		default:
			continue
		}
		scan := w32.ScanCode(vk)
		down := uintptr(1) | uintptr(scan)<<16
		up := down | 0xC0000000 // key-up + previous state
		if !w32.PostMessage(hwnd, w32.WM_KEYDOWN, uintptr(vk), down) {
			return fmt.Errorf("PostMessage WM_KEYDOWN failed for window %#x", hwnd)
		}
		if !w32.PostMessage(hwnd, w32.WM_KEYUP, uintptr(vk), up) {
			return fmt.Errorf("PostMessage WM_KEYUP failed for window %#x", hwnd)
		}
		if delay > 0 {
			time.Sleep(delay)
		}
	}
	return nil
}

// postClick posts a left click at the given client coordinates of hwnd.
func postClick(hwnd uintptr, x, y int32) error {
	if !validInputTarget(hwnd) {
		return fmt.Errorf("refusing to post a click: window %#x is not a Remote Desktop input window (stale handle?)", hwnd)
	}
	lp := uintptr(uint16(x)) | uintptr(uint16(y))<<16
	for _, msg := range []struct {
		id uint32
		wp uintptr
	}{
		{w32.WM_MOUSEMOVE, 0},
		{w32.WM_LBUTTONDOWN, w32.MK_LBUTTON},
		{w32.WM_LBUTTONUP, 0},
	} {
		if !w32.PostMessage(hwnd, msg.id, msg.wp, lp) {
			return fmt.Errorf("PostMessage %#x failed for window %#x", msg.id, hwnd)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}
