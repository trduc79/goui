//go:build windows

package automation

import (
	"os"
	"strings"

	"goui/internal/w32"
)

// StrictInput reports whether the strict input guard is on: GOUI_STRICT is set
// to a true value (1, true, yes, on). It is read per call so a .env loaded at
// startup applies, and tests can set it.
func StrictInput() bool { return strictOn(os.Getenv("GOUI_STRICT")) }

// strictOn parses the strict setting (pure for tests).
func strictOn(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// revertTypedInput presses Ctrl+Z in the window that actually has the
// foreground, undoing text that was typed into the wrong app instead of the
// intended control.
func revertTypedInput() {
	chord, err := w32.ParseChord("Ctrl+Z")
	if err != nil {
		return
	}
	_ = w32.SendChord(chord)
}
