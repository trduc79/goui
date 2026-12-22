package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShortPath(t *testing.T) {
	home, _ := os.UserHomeDir()
	if home == "" {
		t.Skip("no home folder")
	}
	if got := shortPath(filepath.Join(home, "goui", "jobs")); got != `~\goui\jobs` && got != "~/goui/jobs" {
		t.Errorf("home path = %q", got)
	}
	// The app folders become their variable form.
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		if got := shortPath(filepath.Join(local, "goui", "radar")); !strings.HasPrefix(got, "%LOCALAPPDATA%") {
			t.Errorf("local path = %q", got)
		}
	}
	if got := shortPath(`D:\elsewhere\x`); got != `D:\elsewhere\x` {
		t.Errorf("an unrelated path changed: %q", got)
	}
}
