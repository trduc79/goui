//go:build windows

package rdpbridge

import (
	"strings"
	"testing"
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
	for _, class := range []string{"IHWindowClass", "ihwindowclass", "TscShellContainerClass"} {
		if !validInputClass(class) {
			t.Errorf("validInputClass(%q) = false", class)
		}
	}
	for _, class := range []string{"", "Chrome_WidgetWin_1", "Notepad"} {
		if validInputClass(class) {
			t.Errorf("validInputClass(%q) = true", class)
		}
	}
}

func TestPostRefusesAStaleHandle(t *testing.T) {
	// 42 is not a window: nothing may be posted to it.
	if validInputTarget(42) {
		t.Fatal("an invalid handle passed validation")
	}
	if err := postTextKeys(42, "abc", 0); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("postTextKeys err = %v", err)
	}
	if err := postClick(42, 1, 2); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("postClick err = %v", err)
	}
}
