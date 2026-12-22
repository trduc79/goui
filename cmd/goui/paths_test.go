package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRemotePath: a path from the helper keeps its user's name out too.
func TestRemotePath(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Users\someone\goui\shell\disk\uploads\ab\goui.exe`: `~\goui\shell\disk\uploads\ab\goui.exe`,
		`c:\users\Some One\x`:      `~\x`,
		`D:\data\uploads\goui.exe`: `D:\data\uploads\goui.exe`,
		`\\server\share\Users\x`:   `\\server\share\Users\x`,
	} {
		if got := remotePath(in); got != want {
			t.Errorf("remotePath(%q) = %q, want %q", in, got, want)
		}
	}
}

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
