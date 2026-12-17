//go:build windows

package w32

import (
	"testing"
	"unsafe"
)

func TestParseChord(t *testing.T) {
	cases := []struct {
		in       string
		wantKey  uint16
		wantMods int
		wantExt  bool
	}{
		{"Enter", VK_RETURN, 0, false},
		{"a", 'A', 0, false},
		{"Ctrl+A", 'A', 1, false},
		{"Control+Shift+Tab", VK_TAB, 2, false},
		{"Alt+F4", 0x73, 1, false},
		{"Delete", VK_DELETE, 0, true},
		{"Ctrl+Shift+Left", VK_LEFT, 2, true},
		{"Ctrl++", VK_OEM_PLUS, 1, false},
	}
	for _, c := range cases {
		got, err := ParseChord(c.in)
		if err != nil {
			t.Errorf("ParseChord(%q): %v", c.in, err)
			continue
		}
		if got.Key != c.wantKey || len(got.Modifiers) != c.wantMods || got.Extended != c.wantExt {
			t.Errorf("ParseChord(%q) = %+v, want key=%#x mods=%d ext=%v", c.in, got, c.wantKey, c.wantMods, c.wantExt)
		}
	}
	for _, bad := range []string{"", "Ctrl+", "NotAKey", "Ctrl+Alt"} {
		if _, err := ParseChord(bad); err == nil {
			t.Errorf("ParseChord(%q) should fail", bad)
		}
	}
}

func TestInputStructLayout(t *testing.T) {
	// INPUT is 40 bytes on x64 and 28 on x86; the union begins after the
	// DWORD type and its alignment padding.
	if ptrSize == 8 {
		if inputSize() != 40 || inputUnionOffset() != 8 {
			t.Fatalf("x64 INPUT layout: size=%d union=%d", inputSize(), inputUnionOffset())
		}
	} else {
		if inputSize() != 28 || inputUnionOffset() != 4 {
			t.Fatalf("x86 INPUT layout: size=%d union=%d", inputSize(), inputUnionOffset())
		}
	}
	if unsafe.Sizeof(uintptr(0)) != uintptr(ptrSize) {
		t.Fatal("ptrSize mismatch")
	}
	b := make([]byte, inputSize()*2)
	putKeyInputAt(b, 0, 0, 'A', keyEventUnicode)
	putKeyInputAt(b, inputSize(), 0, 'A', keyEventUnicode|keyEventKeyUp)
	// Second INPUT type at offset inputSize, second scan code at union+2.
	if got := uint32(b[inputSize()]) | uint32(b[inputSize()+1])<<8 | uint32(b[inputSize()+2])<<16 | uint32(b[inputSize()+3])<<24; got != inputKeyboard {
		t.Errorf("second input type = %d, want %d", got, inputKeyboard)
	}
	off := inputSize() + inputUnionOffset()
	if b[off] != 0 || b[off+1] != 0 || b[off+2] != 'A' || b[off+3] != 0 {
		t.Errorf("second input scan code bytes = %v", b[off:off+4])
	}
}

func TestKeyMessageLParam(t *testing.T) {
	lp := KeyMessageLParam('A')
	if lp&1 != 1 {
		t.Errorf("repeat count should be 1: %#x", lp)
	}
	if scan := (lp >> 16) & 0xff; scan != uintptr(mapScan('A')) {
		t.Errorf("scan code = %#x, want %#x", scan, mapScan('A'))
	}
	ext := KeyMessageLParam(VK_DELETE)
	if ext&(1<<24) == 0 {
		t.Errorf("extended bit missing for Delete: %#x", ext)
	}
}
