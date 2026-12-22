//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDirsStampTracksManifestChanges(t *testing.T) {
	dir := t.TempDir()
	if got := dirsStamp(dir); got != "" {
		t.Fatalf("empty folder stamp = %q", got)
	}
	mod := time.Unix(1000, 0)
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}

	write("x.json", "a")
	first := dirsStamp(dir)
	if first == "" {
		t.Fatal("a manifest did not change the stamp")
	}
	write("x.json", "bb") // same folder, different size
	second := dirsStamp(dir)
	if second == first {
		t.Error("an edited manifest kept the same stamp")
	}
	write("y.json", "c") // a new manifest
	if dirsStamp(dir) == second {
		t.Error("a new manifest kept the same stamp")
	}
}
