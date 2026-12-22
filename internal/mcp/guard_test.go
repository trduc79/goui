package mcp

import (
	"testing"
)

func TestClosesWindow(t *testing.T) {
	for chord, want := range map[string]bool{
		"Alt+F4":     true,
		"alt + f4":   true,
		"ALT+F4":     true,
		"Control+F4": false,
		"Alt+Tab":    false,
		"F4":         false,
		"Enter":      false,
	} {
		if got := closesWindow(chord); got != want {
			t.Errorf("closesWindow(%q) = %v, want %v", chord, got, want)
		}
	}
}
