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
