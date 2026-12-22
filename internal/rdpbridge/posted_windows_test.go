//go:build windows

package rdpbridge

import (
	"strings"
	"testing"

	"goui/internal/w32"
)

func TestValidInputTargetParts(t *testing.T) {
	for _, exe := range []string{"mstsc.exe", "MSRDC.EXE", "MsRdc.exe"} {
		if !validInputExe(exe) {
			t.Errorf("validInputExe(%q) = false", exe)
		}
	}
	for _, exe := range []string{"", "notepad.exe", "msedge.exe", "windows365.exe"} {
		if validInputExe(exe) {
			t.Errorf("validInputExe(%q) = true", exe)
		}
	}
}

func TestPostRefusesAStaleHandle(t *testing.T) {
	// 42 is not a window: nothing may be posted to it, and a mismatched pair
	// must be refused too.
	if validInputTarget(42, 42) || validInputTarget(0, 0) {
		t.Fatal("an invalid handle passed validation")
	}
	if err := postTextKeys(0, 42, "abc", 0); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("postTextKeys err = %v", err)
	}
	if err := postClick(0, 42, 1, 2); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("postClick err = %v", err)
	}
}

func TestKeyEncoding(t *testing.T) {
	for _, tt := range []struct {
		r  rune
		vk uint16
	}{
		{'a', 'A'}, {'z', 'Z'}, {'A', 'A'}, {'0', '0'}, {'7', '7'},
		{' ', w32.VK_SPACE}, {'\n', w32.VK_RETURN}, {'\r', 0}, {'-', 0},
	} {
		if got := keyFor(tt.r); got != tt.vk {
			t.Errorf("keyFor(%q) = %#x, want %#x", tt.r, got, tt.vk)
		}
	}
	down, up := keyMessages('A')
	if down&0xFFFF != 1 || down>>16 == 0 || up != down|0xC0000000 {
		t.Fatalf("A messages: down=%#x up=%#x", down, up)
	}
	if lp := clickLParam(10, 20); lp != 10|20<<16 {
		t.Fatalf("clickLParam = %#x", lp)
	}
}

func TestInputTechniqueNames(t *testing.T) {
	for _, name := range []string{"post", "focus", "attach", "sendtimeout", "char"} {
		tech, err := ParseInputTechnique(name)
		if err != nil || tech.String() != name {
			t.Errorf("%q -> %v, %v", name, tech, err)
		}
	}
	if tech, err := ParseInputTechnique(""); err != nil || tech != InputFocusMessages {
		t.Errorf("default = %v, %v", tech, err)
	}
	if _, err := ParseInputTechnique("nope"); err == nil {
		t.Error("unknown technique accepted")
	}
}
