package disktalk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"goui/internal/shellreq"
)

// putChunks writes a host upload into in\ the way the host CLI does.
func putChunks(t *testing.T, e *e2e, uid [8]byte, data []byte) {
	t.Helper()
	in := filepath.Join(e.share, e.ns, "in")
	if err := os.MkdirAll(in, 0o700); err != nil {
		t.Fatal(err)
	}
	for idx, off := 0, 0; off < len(data); idx, off = idx+1, off+UploadChunk {
		end := min(off+UploadChunk, len(data))
		f, err := Seal(e.keys.Upload(uid), Header{Kind: KindUpload, XID: uid, Index: uint32(idx), Attempt: 1}, data[off:end])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(in, UploadName(uid, uint32(idx))), f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// putChunk writes one upload chunk with its own header index (to make a gap or
// a wrong index).
func putChunk(t *testing.T, e *e2e, uid [8]byte, nameIdx, hdrIdx uint32, data []byte) {
	t.Helper()
	in := filepath.Join(e.share, e.ns, "in")
	if err := os.MkdirAll(in, 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := Seal(e.keys.Upload(uid), Header{Kind: KindUpload, XID: uid, Index: hdrIdx, Attempt: 1}, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(in, UploadName(uid, nameIdx)), f, 0o600); err != nil {
		t.Fatal(err)
	}
}

func diskCall(t *testing.T, h *Helper, r shellreq.DiskReq) (map[string]any, error) {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	out, err := h.Handler(nil)(context.Background(), string(b))
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	return m, nil
}

// A staged upload is found by its id or a unique prefix, and only when it is
// verified and unchanged.
func TestStagedUpload(t *testing.T) {
	root := t.TempDir()
	uid := "0102030405060708"
	dir := filepath.Join(root, uid)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := []byte("SELECT 1")
	sum := sha256.Sum256(data)
	if err := os.WriteFile(filepath.Join(dir, "q.sql"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{"name": "q.sql", "sha256": hex.EncodeToString(sum[:]), "bytes": len(data)})
	if err := os.WriteFile(filepath.Join(dir, "upload.json"), meta, 0o600); err != nil {
		t.Fatal(err)
	}
	if p, err := StagedUpload(root, uid); err != nil || p != filepath.Join(dir, "q.sql") {
		t.Errorf("%q %v", p, err)
	}
	if _, err := StagedUpload(root, "0102"); err != nil {
		t.Errorf("a prefix: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "01029999aaaaaaaa"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := StagedUpload(root, "0102"); err == nil {
		t.Error("an ambiguous prefix was accepted")
	}
	if _, err := StagedUpload(root, "ffff"); err == nil {
		t.Error("an unknown id was accepted")
	}
	if _, err := StagedUpload(root, "zz"); err == nil {
		t.Error("a non-hex id was accepted")
	}
	// A folder without a record is not an upload.
	d3 := filepath.Join(root, "aaaaaaaaaaaaaaaa")
	if err := os.MkdirAll(d3, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d3, "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := StagedUpload(root, "aaaa"); err == nil {
		t.Error("an unverified folder was accepted")
	}
	// Changed content is refused.
	if err := os.WriteFile(filepath.Join(dir, "q.sql"), []byte("DELETE"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := StagedUpload(root, uid); err == nil {
		t.Error("tampered content was accepted")
	}
}

// A host name can never leave the staging folder.
func TestUploadName(t *testing.T) {
	for in, want := range map[string]string{
		"goui.exe":                 "goui.exe",
		`..\..\goui.exe`:           "goui.exe",
		`C:\Windows\System32\x.exe`: "CWindowsSystem32x.exe",
		"..":                       "upload.bin",
		"":                         "upload.bin",
		"CON":                      "_CON",
		"com1.txt":                 "_com1.txt",
	} {
		if got := uploadName(in); got != want {
			t.Errorf("uploadName(%q) = %q, want %q", in, got, want)
		}
	}
}

// A pull that cannot be verified stages nothing.
func TestUploadBadChunks(t *testing.T) {
	e := newE2E(t, OSFS{}, func(c *Config) { c.Update = true })
	stage := func(uid [8]byte) string { return filepath.Join(e.state, "disk", "uploads", XIDString(uid)) }
	sum := sha256.Sum256([]byte("ab"))
	// A gap: chunks 0 and 2, no 1.
	uid := [8]byte{9, 1}
	putChunk(t, e, uid, 0, 0, []byte("a"))
	putChunk(t, e, uid, 2, 2, []byte("b"))
	if _, err := diskCall(t, e.h, shellreq.DiskReq{Op: shellreq.DiskPull, UID: XIDString(uid), SHA: hex.EncodeToString(sum[:]), Name: "x"}); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Errorf("a gap was accepted: %v", err)
	}
	if _, err := os.Stat(stage(uid)); !os.IsNotExist(err) {
		t.Errorf("a failed pull left %v", err)
	}
	// A chunk whose header index does not match its name.
	uid = [8]byte{9, 2}
	putChunk(t, e, uid, 0, 1, []byte("a"))
	if _, err := diskCall(t, e.h, shellreq.DiskReq{Op: shellreq.DiskPull, UID: XIDString(uid), SHA: hex.EncodeToString(sum[:]), Name: "x"}); err == nil || !strings.Contains(err.Error(), "header") {
		t.Errorf("a wrong index was accepted: %v", err)
	}
	// A chunk that does not open.
	uid = [8]byte{9, 3}
	putChunk(t, e, uid, 0, 0, []byte("a"))
	p := filepath.Join(e.share, e.ns, "in", UploadName(uid, 0))
	b, _ := os.ReadFile(p)
	b[len(b)-1] ^= 0xFF
	_ = os.WriteFile(p, b, 0o600)
	if _, err := diskCall(t, e.h, shellreq.DiskReq{Op: shellreq.DiskPull, UID: XIDString(uid), SHA: hex.EncodeToString(sum[:]), Name: "x"}); err == nil {
		t.Error("a tampered chunk was accepted")
	}
	// An empty chunk.
	uid = [8]byte{9, 4}
	putChunk(t, e, uid, 0, 0, nil)
	if _, err := diskCall(t, e.h, shellreq.DiskReq{Op: shellreq.DiskPull, UID: XIDString(uid), SHA: hex.EncodeToString(sum[:]), Name: "x"}); err == nil {
		t.Error("an empty chunk was accepted")
	}
}

// install takes only a verified upload, never a part file left by a pull that
// was interrupted.
func TestInstallNeedsAVerifiedUpload(t *testing.T) {
	called := false
	e := newE2E(t, OSFS{}, func(c *Config) {
		c.Update = true
		c.Install = func(target, path string) (string, error) { called = true; return "ok", nil }
	})
	uid := [8]byte{7}
	dir := filepath.Join(e.state, "disk", "uploads", XIDString(uid))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "part-123"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := diskCall(t, e.h, shellreq.DiskReq{Op: shellreq.DiskInstall, UID: XIDString(uid), Target: "goui"}); err == nil || !strings.Contains(err.Error(), "nothing verified") {
		t.Errorf("a part file was installable: %v", err)
	}
	if called {
		t.Error("install ran on an unverified file")
	}
}

func TestUploadPullAndInstall(t *testing.T) {
	var mu sync.Mutex
	var installed []string
	e := newE2E(t, OSFS{}, func(c *Config) {
		c.Update = true
		c.Install = func(target, path string) (string, error) {
			mu.Lock()
			installed = append(installed, target+"="+path)
			mu.Unlock()
			return "installed " + target, nil
		}
	})
	uid := [8]byte{1, 2, 3, 4, 5, 6, 7, 8}
	data := bytes.Repeat([]byte("goui upload "), 100_000) // several chunks
	putChunks(t, e, uid, data)
	sum := sha256.Sum256(data)
	call := func(r shellreq.DiskReq) (map[string]any, error) {
		b, _ := json.Marshal(r)
		out, err := e.h.Handler(nil)(context.Background(), string(b))
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			return nil, err
		}
		return m, nil
	}
	m, err := call(shellreq.DiskReq{Op: shellreq.DiskPull, UID: XIDString(uid), SHA: hex.EncodeToString(sum[:]), Name: "goui.exe"})
	if err != nil {
		t.Fatal(err)
	}
	if int64(m["bytes"].(float64)) != int64(len(data)) {
		t.Errorf("bytes = %v, want %d", m["bytes"], len(data))
	}
	got, err := os.ReadFile(m["path"].(string))
	if err != nil || !bytes.Equal(got, data) {
		t.Errorf("the staged file differs: %v", err)
	}
	if _, err := call(shellreq.DiskReq{Op: shellreq.DiskInstall, UID: XIDString(uid), Target: "plugin:edge"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	n, last := len(installed), ""
	if n > 0 {
		last = installed[0]
	}
	mu.Unlock()
	if n != 1 || !strings.HasPrefix(last, "plugin:edge=") {
		t.Errorf("installed = %v", installed)
	}
}

// Without -disk-update the disk path never brings a file in.
func TestUploadRefusals(t *testing.T) {
	off := newE2E(t, OSFS{}, nil)
	uid := [8]byte{1}
	b, _ := json.Marshal(shellreq.DiskReq{Op: shellreq.DiskPull, UID: XIDString(uid), SHA: strings.Repeat("ab", 32), Name: "x"})
	if _, err := off.h.Handler(nil)(context.Background(), string(b)); err == nil || !strings.Contains(err.Error(), "-disk-update") {
		t.Errorf("pull without -disk-update: %v", err)
	}
	if _, err := off.h.Handler(nil)(context.Background(), `{"op":"install","uid":"0100000000000000","target":"goui"}`); err == nil || !strings.Contains(err.Error(), "-disk-update") {
		t.Errorf("install without -disk-update: %v", err)
	}
	on := newE2E(t, OSFS{}, func(c *Config) { c.Update = true })
	putChunks(t, on, uid, []byte("hello"))
	b, _ = json.Marshal(shellreq.DiskReq{Op: shellreq.DiskPull, UID: XIDString(uid), SHA: strings.Repeat("ab", 32), Name: "x"})
	if _, err := on.h.Handler(nil)(context.Background(), string(b)); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Errorf("a wrong sha256 was accepted: %v", err)
	}
	// A good upload, but this helper has no install target.
	uid2 := [8]byte{2}
	putChunks(t, on, uid2, []byte("hello"))
	sum := sha256.Sum256([]byte("hello"))
	b, _ = json.Marshal(shellreq.DiskReq{Op: shellreq.DiskPull, UID: XIDString(uid2), SHA: hex.EncodeToString(sum[:]), Name: "x"})
	if _, err := on.h.Handler(nil)(context.Background(), string(b)); err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(shellreq.DiskReq{Op: shellreq.DiskInstall, UID: XIDString(uid2), Target: "goui"})
	if _, err := on.h.Handler(nil)(context.Background(), string(b)); err == nil || !strings.Contains(err.Error(), "no install target") {
		t.Errorf("install without a function: %v", err)
	}
}
