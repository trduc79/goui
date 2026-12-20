//go:build windows

package w32

import (
	"errors"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	procOpenClipboard              = user32.NewProc("OpenClipboard")
	procCloseClipboard             = user32.NewProc("CloseClipboard")
	procGetClipboardData           = user32.NewProc("GetClipboardData")
	procIsClipboardFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
	procGlobalLock                 = kernel32.NewProc("GlobalLock")
	procGlobalUnlock               = kernel32.NewProc("GlobalUnlock")
	procGlobalSize                 = kernel32.NewProc("GlobalSize")
	procRtlMoveMemory              = kernel32.NewProc("RtlMoveMemory")
)

const cfUnicodeText = 13

// ErrNoClipboardText is returned when the clipboard holds no text.
var ErrNoClipboardText = errors.New("clipboard does not contain text")

// ClipboardText returns the clipboard's Unicode text. Another process may hold
// the clipboard briefly, so opening it is retried for about half a second.
func ClipboardText() (string, error) {
	opened := false
	for i := 0; i < 25; i++ {
		if r, _, _ := procOpenClipboard.Call(0); r != 0 {
			opened = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !opened {
		return "", errors.New("clipboard is busy (another application has it open)")
	}
	defer procCloseClipboard.Call()

	if r, _, _ := procIsClipboardFormatAvailable.Call(cfUnicodeText); r == 0 {
		return "", ErrNoClipboardText
	}
	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", ErrNoClipboardText
	}
	size, _, _ := procGlobalSize.Call(h)
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return "", errors.New("could not lock clipboard data")
	}
	defer procGlobalUnlock.Call(h)
	units := make([]uint16, size/2)
	if len(units) == 0 {
		return "", nil
	}
	procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&units[0])), p, uintptr(len(units)*2))
	for i, u := range units {
		if u == 0 {
			units = units[:i]
			break
		}
	}
	return string(utf16.Decode(units)), nil
}
