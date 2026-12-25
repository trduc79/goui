//go:build windows

package w32

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var (
	procEmptyClipboard           = user32.NewProc("EmptyClipboard")
	procSetClipboardData         = user32.NewProc("SetClipboardData")
	procRegisterClipboardFormatW = user32.NewProc("RegisterClipboardFormatW")
	procClipCreateWindowExW      = user32.NewProc("CreateWindowExW")
	procClipDestroyWindow        = user32.NewProc("DestroyWindow")
	procGlobalAlloc              = kernel32.NewProc("GlobalAlloc")
	procGlobalFree               = kernel32.NewProc("GlobalFree")
)

// secretClipboardFormats ask clipboard monitors, the clipboard history and the
// cloud clipboard to leave the content alone. Each holds a DWORD 0.
var secretClipboardFormats = []string{
	"ExcludeClipboardContentFromMonitorProcessing",
	"CanIncludeInClipboardHistory",
	"CanUploadToCloudClipboard",
}

// SetClipboardSecret puts text on the clipboard, marked to stay out of the
// clipboard history, cloud sync and monitors. Errors never carry the text.
func SetClipboardSecret(text string) error {
	data, err := syscall.UTF16FromString(text)
	if err != nil {
		return errors.New("clipboard text holds a NUL character")
	}
	return withEmptiedClipboard(func() error {
		// The markers go first: the text is never there without them.
		for _, name := range secretClipboardFormats {
			n, err := syscall.UTF16PtrFromString(name)
			if err != nil {
				return err
			}
			format, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(n)))
			if format == 0 {
				return fmt.Errorf("register clipboard format %s", name)
			}
			var zero uint32
			if err := setClipboard(format, unsafe.Pointer(&zero), 4); err != nil {
				return err
			}
		}
		return setClipboard(cfUnicodeText, unsafe.Pointer(&data[0]), uintptr(len(data)*2))
	})
}

// ClearClipboard replaces the clipboard with empty text. Empty text rather than
// nothing, so that clipboard redirection passes the change to the other side.
func ClearClipboard() error {
	return withEmptiedClipboard(func() error {
		var nul uint16
		return setClipboard(cfUnicodeText, unsafe.Pointer(&nul), 2)
	})
}

// withEmptiedClipboard opens and empties the clipboard with a message-only
// window as its owner (without an owner SetClipboardData may fail) and runs fn.
func withEmptiedClipboard(fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	class, err := syscall.UTF16PtrFromString("STATIC")
	if err != nil {
		return err
	}
	const hwndMessage = ^uintptr(2) // HWND_MESSAGE (-3)
	hwnd, _, _ := procClipCreateWindowExW.Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, hwndMessage, 0, 0, 0)
	if hwnd == 0 {
		return errors.New("could not create the clipboard owner window")
	}
	defer procClipDestroyWindow.Call(hwnd)

	opened := false
	for i := 0; i < 25; i++ {
		if r, _, _ := procOpenClipboard.Call(hwnd); r != 0 {
			opened = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !opened {
		return errors.New("clipboard is busy (another application has it open)")
	}
	defer procCloseClipboard.Call()
	if r, _, _ := procEmptyClipboard.Call(); r == 0 {
		return errors.New("could not empty the clipboard")
	}
	if err := fn(); err != nil {
		procEmptyClipboard.Call() // leave nothing half set
		return err
	}
	return nil
}

// setClipboard copies size bytes into global memory and hands it to the open
// clipboard, which owns it from then on.
func setClipboard(format uintptr, src unsafe.Pointer, size uintptr) error {
	const gmemMoveable = 2
	h, _, _ := procGlobalAlloc.Call(gmemMoveable, size)
	if h == 0 {
		return errors.New("could not allocate clipboard memory")
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		procGlobalFree.Call(h)
		return errors.New("could not lock clipboard memory")
	}
	procRtlMoveMemory.Call(p, uintptr(src), size)
	procGlobalUnlock.Call(h)
	if r, _, _ := procSetClipboardData.Call(format, h); r == 0 {
		procGlobalFree.Call(h)
		return errors.New("could not set clipboard data")
	}
	return nil
}
