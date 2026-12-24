package disktalk

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"goui/internal/shellreq"
)

// stageZip writes a zip (built from name->content, a name ending in / is a
// directory) into the helper's upload area as a verified upload and returns its
// uid.
func stageZip(t *testing.T, e *e2e, entries map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		if len(name) > 0 && name[len(name)-1] == '/' {
			if _, err := zw.Create(name); err != nil {
				t.Fatal(err)
			}
			continue
		}
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	uid := "0102030405060708"
	dir := filepath.Join(e.h.cfg.UploadDir, uid)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg.zip"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	meta, _ := json.Marshal(uploadMeta{Name: "pkg.zip", SHA: hex.EncodeToString(sum[:]), Bytes: int64(len(data))})
	if err := os.WriteFile(filepath.Join(dir, uploadMetaName), meta, 0o600); err != nil {
		t.Fatal(err)
	}
	return uid
}

// A verified staged zip extracts to the chosen directory, folders and all.
func TestUnzipExtracts(t *testing.T) {
	e := newE2E(t, OSFS{}, func(c *Config) { c.Update = true })
	uid := stageZip(t, e, map[string]string{
		"pwsh.exe":         "MZ fake binary",
		"Modules/":         "",
		"Modules/mod.psd1": "@{}",
	})
	dest := filepath.Join(t.TempDir(), "pwsh")
	m, err := diskCall(t, e.h, shellreq.DiskReq{Op: shellreq.DiskUnzip, UID: uid, To: dest})
	if err != nil {
		t.Fatalf("unzip: %v", err)
	}
	if m["files"].(float64) != 2 {
		t.Errorf("files = %v, want 2", m["files"])
	}
	for _, rel := range []string{"pwsh.exe", filepath.Join("Modules", "mod.psd1")} {
		if _, err := os.Stat(filepath.Join(dest, rel)); err != nil {
			t.Errorf("%s not extracted: %v", rel, err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dest, "pwsh.exe"))
	if err != nil || string(b) != "MZ fake binary" {
		t.Errorf("pwsh.exe content = %q, %v", b, err)
	}
}

// A path-traversal entry is refused and nothing escapes the destination.
func TestUnzipRejectsZipSlip(t *testing.T) {
	e := newE2E(t, OSFS{}, func(c *Config) { c.Update = true })
	for _, bad := range []string{"../escape.txt", `..\escape.txt`, "a/../../escape.txt"} {
		uid := stageZip(t, e, map[string]string{bad: "x"})
		dest := filepath.Join(t.TempDir(), "out")
		if _, err := diskCall(t, e.h, shellreq.DiskReq{Op: shellreq.DiskUnzip, UID: uid, To: dest}); err == nil {
			t.Errorf("entry %q was accepted", bad)
		}
		// The parent of dest must not have gained an escape.txt.
		if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "escape.txt")); err == nil {
			t.Errorf("entry %q escaped the destination", bad)
		}
	}
}

// Unzip needs -disk-update, like pull and install.
func TestUnzipNeedsUpdate(t *testing.T) {
	e := newE2E(t, OSFS{}, nil) // Update defaults to false
	if _, err := diskCall(t, e.h, shellreq.DiskReq{Op: shellreq.DiskUnzip, UID: "0102030405060708", To: filepath.Join(t.TempDir(), "x")}); err == nil {
		t.Error("unzip ran without -disk-update")
	}
}

// A relative or empty destination is refused before anything is read.
func TestUnzipRejectsBadDest(t *testing.T) {
	e := newE2E(t, OSFS{}, func(c *Config) { c.Update = true })
	uid := stageZip(t, e, map[string]string{"a.txt": "x"})
	for _, to := range []string{"", "relative/dir"} {
		if _, err := diskCall(t, e.h, shellreq.DiskReq{Op: shellreq.DiskUnzip, UID: uid, To: to}); err == nil {
			t.Errorf("destination %q was accepted", to)
		}
	}
}

// A staged file that changed after it was recorded is refused.
func TestUnzipRejectsTamperedUpload(t *testing.T) {
	e := newE2E(t, OSFS{}, func(c *Config) { c.Update = true })
	uid := stageZip(t, e, map[string]string{"a.txt": "x"})
	if err := os.WriteFile(filepath.Join(e.h.cfg.UploadDir, uid, "pkg.zip"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := diskCall(t, e.h, shellreq.DiskReq{Op: shellreq.DiskUnzip, UID: uid, To: filepath.Join(t.TempDir(), "x")}); err == nil {
		t.Error("a tampered upload was unzipped")
	}
}
