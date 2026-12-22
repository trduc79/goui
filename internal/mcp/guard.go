package mcp

import "strings"

// closesWindow says whether a chord is the window-close shortcut (Alt+F4).
func closesWindow(chord string) bool {
	c := strings.ToLower(strings.ReplaceAll(chord, " ", ""))
	return strings.Contains(c, "alt+") && strings.Contains(c, "f4")
}
