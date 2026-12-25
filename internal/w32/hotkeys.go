//go:build windows

package w32

import (
	"context"
	"fmt"
	"runtime"
	"unsafe"
)

// RunKeyHotkeys registers every key, without modifiers, as a system-wide
// hotkey on one thread and calls fn for each press, in the order pressed,
// until ctx is done. registered is called once all are registered; if one
// cannot be, none stay registered. fn runs on the message-loop thread.
func RunKeyHotkeys(ctx context.Context, keys []uint16, registered func(), fn func(vk uint16)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Keys may repeat in a sequence; each is registered once. The id is the
	// virtual key, unique per thread.
	seen := map[uint16]bool{}
	for _, vk := range keys {
		if seen[vk] {
			continue
		}
		if r, _, err := procRegisterHotKey.Call(0, uintptr(vk), modNoRepeat, uintptr(vk)); r == 0 {
			return fmt.Errorf("register hotkey vk 0x%02x: %v", vk, err)
		}
		seen[vk] = true
		defer procUnregisterHotKey.Call(0, uintptr(vk))
	}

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
	registered()

	var m msg
	for {
		r, _, err := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(r) {
		case 0: // WM_QUIT
			return nil
		case -1:
			return fmt.Errorf("GetMessage: %v", err)
		}
		if m.Message == wmHotkey && seen[uint16(m.WParam)] {
			fn(uint16(m.WParam))
		}
	}
}
