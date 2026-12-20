//go:build windows

package w32

import (
	"context"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var (
	procSetWindowsHookExW   = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx      = user32.NewProc("CallNextHookEx")
)

const (
	whKeyboardLL = 13
	wmKeyDown    = 0x0100
	wmKeyUp      = 0x0101
	wmSysKeyDown = 0x0104
	wmSysKeyUp   = 0x0105
	llkhfInject  = 0x10 // key event was injected (SendInput), not physical
)

type kbdLLHook struct {
	VKCode    uint32
	ScanCode  uint32
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

// WatchKeyPresses watches the physical keyboard (a low-level hook) and calls fn
// when vk is pressed n times with at most within between presses. Keys are never
// swallowed. Injected keys (including goui's own SendInput) are ignored unless
// includeInjected is set: input arriving through Remote Desktop may be marked as
// injected, so the helper, which runs inside the session, must count them.
// It blocks until ctx is done; fn runs on the hook thread, so keep it short.
func WatchKeyPresses(ctx context.Context, vk uint16, n int, within time.Duration, includeInjected bool, fn func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	counter := &PressCounter{N: n, Within: within}
	var hook uintptr
	down := false // key currently held: auto-repeat must not count as presses
	cb := syscall.NewCallback(func(code int32, wparam, lparam uintptr) uintptr {
		if code >= 0 {
			k := (*kbdLLHook)(*(*unsafe.Pointer)(unsafe.Pointer(&lparam)))
			if k.VKCode == uint32(vk) && (includeInjected || k.Flags&llkhfInject == 0) {
				switch wparam {
				case wmKeyUp, wmSysKeyUp:
					down = false
				case wmKeyDown, wmSysKeyDown:
					if !down {
						down = true
						if counter.Press(time.Now()) {
							fn()
						}
					}
				}
			}
		}
		r, _, _ := procCallNextHookEx.Call(hook, uintptr(code), wparam, lparam)
		return r
	})
	h, _, err := procSetWindowsHookExW.Call(whKeyboardLL, cb, 0, 0)
	if h == 0 {
		return fmt.Errorf("install keyboard hook: %v", err)
	}
	hook = h
	defer procUnhookWindowsHookEx.Call(hook)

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
		case 0:
			return nil
		case -1:
			return fmt.Errorf("GetMessage: %v", err)
		}
	}
}
