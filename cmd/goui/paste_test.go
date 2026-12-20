package main

import (
	"strings"
	"testing"

	"goui/internal/w32"
)

func TestPreparePaste(t *testing.T) {
	text, n, err := preparePaste("a\r\nb\rc\nd", 10)
	if err != nil || text != "a\nb\nc\nd" || n != 7 {
		t.Fatalf("got %q %d %v", text, n, err)
	}
	// Characters, not bytes: 3 runes of multi-byte UTF-8.
	if _, n, err := preparePaste("héé", 3); err != nil || n != 3 {
		t.Fatalf("unicode count: %d %v", n, err)
	}
	if _, _, err := preparePaste("", 10); err == nil {
		t.Error("empty text accepted")
	}
	_, n, err = preparePaste(strings.Repeat("x", 1001), 1000)
	if err == nil || n != 1001 {
		t.Errorf("over-limit text accepted: %d %v", n, err)
	}
	if _, _, err := preparePaste(strings.Repeat("x", 1000), 1000); err != nil {
		t.Errorf("text at the limit refused: %v", err)
	}
}

func TestDefaultPasteHotkey(t *testing.T) {
	c, err := w32.ParseChord(defaultPasteHotkey)
	if err != nil {
		t.Fatal(err)
	}
	if c.Key != 'V' {
		t.Errorf("key = %#x, want V", c.Key)
	}
	if got := w32.HotkeyModifiers(c); got != 0x0002|0x0001|0x0004 { // MOD_CONTROL|MOD_ALT|MOD_SHIFT
		t.Errorf("modifiers = %#x, want MOD_CONTROL|MOD_ALT|MOD_SHIFT", got)
	}
}
