//go:build windows

package w32

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestFileVersionOfASystemDLL(t *testing.T) {
	root := os.Getenv("SystemRoot")
	if root == "" {
		t.Skip("SystemRoot is not set")
	}
	v := FileVersion(filepath.Join(root, "System32", "kernel32.dll"))
	if !regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+$`).MatchString(v) {
		t.Fatalf("FileVersion(kernel32.dll) = %q, want major.minor.build.revision", v)
	}
	if got := FileVersion(filepath.Join(t.TempDir(), "missing.exe")); got != "" {
		t.Fatalf("FileVersion of a missing file = %q, want empty", got)
	}
}

func TestProcessPathOfThisProcess(t *testing.T) {
	path := ProcessPath(uint32(os.Getpid()))
	if !strings.EqualFold(filepath.Ext(path), ".exe") || !filepath.IsAbs(path) {
		t.Fatalf("ProcessPath(self) = %q, want an absolute .exe path", path)
	}
	if got, want := ProcessName(uint32(os.Getpid())), strings.ToLower(filepath.Base(path)); got != want {
		t.Fatalf("ProcessName(self) = %q, want %q", got, want)
	}
	if ProcessPath(0) != "" {
		t.Fatal("ProcessPath(0) should be empty")
	}
}
