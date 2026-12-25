//go:build windows

package rdpbridge

import (
	"testing"

	"goui/internal/w32"
)

func TestWakeMessages(t *testing.T) {
	// Set 1 scan codes of F13 to F24.
	scans := []uintptr{0x64, 0x65, 0x66, 0x67, 0x68, 0x69, 0x6A, 0x6B, 0x6C, 0x6D, 0x6E, 0x76}
	for i, scan := range scans {
		vk := uint16(vkF13 + i)
		msgs, err := wakeMessages([]uint16{vk})
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) != 2 || msgs[0].msg != w32.WM_KEYDOWN || msgs[1].msg != w32.WM_KEYUP || msgs[0].vk != vk {
			t.Fatalf("%s: %+v", WakeKeyName(vk), msgs)
		}
		down, up := msgs[0].lparam, msgs[1].lparam
		if want := uintptr(1) | scan<<16; down != want {
			t.Errorf("%s down lParam = %#x, want %#x (no extended bit)", WakeKeyName(vk), down, want)
		}
		if want := down | 0xC0000000; up != want {
			t.Errorf("%s up lParam = %#x, want %#x", WakeKeyName(vk), up, want)
		}
	}
	for _, keys := range [][]uint16{nil, {'A'}, {0x7E, w32.VK_RETURN}} {
		if _, err := wakeMessages(keys); err == nil {
			t.Errorf("wakeMessages(%v) accepted", keys)
		}
	}
}
