//go:build windows

package w32

import (
	"context"
	"fmt"
	"runtime"
	"time"
	"unsafe"
)

var (
	procRegisterHotKey     = user32.NewProc("RegisterHotKey")
	procUnregisterHotKey   = user32.NewProc("UnregisterHotKey")
	procGetMessageW        = user32.NewProc("GetMessageW")
	procPostThreadMessageW = user32.NewProc("PostThreadMessageW")
	procMessageBeep        = user32.NewProc("MessageBeep")
)

const (
	modAlt      = 0x0001
	modControl  = 0x0002
	modShift    = 0x0004
	modWin      = 0x0008
	modNoRepeat = 0x4000

	wmHotkey = 0x0312
	wmQuit   = 0x0012

	// MB_ICONHAND / MB_OK sounds for MessageBeep.
	BeepError = 0x00000010
	BeepOK    = 0x00000000
)

type msg struct {
	HWND    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      POINT
	Private uint32
}

// HotkeyModifiers converts a chord's modifier keys to RegisterHotKey MOD_* flags.
func HotkeyModifiers(c Chord) uint32 {
	var m uint32
	for _, vk := range c.Modifiers {
		switch vk {
		case VK_CONTROL:
			m |= modControl
		case VK_SHIFT:
			m |= modShift
		case VK_MENU:
			m |= modAlt
		case VK_LWIN, VK_RWIN:
			m |= modWin
		}
	}
	return m
}

// RunHotkey registers c as a system-wide hotkey and calls fn on every press
// until ctx is done. fn runs on the message-loop thread, so it should return
// quickly (start a goroutine for long work). Holding the keys does not repeat.
func RunHotkey(ctx context.Context, c Chord, fn func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const id = 1
	mods := HotkeyModifiers(c) | modNoRepeat
	if r, _, err := procRegisterHotKey.Call(0, id, uintptr(mods), uintptr(c.Key)); r == 0 {
		return fmt.Errorf("register hotkey: %v (it may already be used by Windows or another app; choose another with -hotkey)", err)
	}
	defer procUnregisterHotKey.Call(0, id)

	tid, _, _ := procGetCurrentThreadID.Call()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			procPostThreadMessageW.Call(tid, wmQuit, 0, 0)
		case <-done:
		}
	}()

	var m msg
	for {
		r, _, err := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(r) {
		case 0: // WM_QUIT
			return nil
		case -1:
			return fmt.Errorf("GetMessage: %v", err)
		}
		if m.Message == wmHotkey && m.WParam == id {
			fn()
		}
	}
}

// KeyHeld reports whether the virtual key is physically down right now.
func KeyHeld(vk uint16) bool {
	r, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return r&0x8000 != 0
}

var procGetKeyState = user32.NewProc("GetKeyState")

// CapsLockOn reports whether Caps Lock is toggled on.
func CapsLockOn() bool {
	r, _, _ := procGetKeyState.Call(uintptr(VK_CAPITAL))
	return r&1 != 0
}

// modifierKeys are the keys that change what another key does.
var modifierKeys = []uint16{VK_SHIFT, VK_CONTROL, VK_MENU, VK_LWIN, VK_RWIN}

// AnyModifierHeld reports whether Shift, Ctrl, Alt or either Windows key is
// physically down right now.
func AnyModifierHeld() bool {
	for _, vk := range modifierKeys {
		if KeyHeld(vk) {
			return true
		}
	}
	return false
}

// WaitModifiersReleased waits until Shift, Ctrl, Alt and both Windows keys are
// all up, so input sent afterwards is not combined with a held modifier.
func WaitModifiersReleased(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if !AnyModifierHeld() {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("modifier keys still held after %s", timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(15 * time.Millisecond):
		}
	}
}

// Beep plays a system sound (BeepOK or BeepError).
func Beep(kind uint32) {
	procMessageBeep.Call(uintptr(kind))
}
