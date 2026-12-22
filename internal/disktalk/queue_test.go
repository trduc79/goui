package disktalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A queued request runs once, in order, and survives a second poll and a
// helper restart.
func TestQueueRunsEachRequestOnce(t *testing.T) {
	var mu sync.Mutex
	var ran []string
	run := func(_ context.Context, op uint8, arg string) ([]byte, error) {
		mu.Lock()
		ran = append(ran, fmt.Sprintf("%d:%s", op, arg))
		mu.Unlock()
		return nil, nil
	}
	e := newE2E(t, OSFS{}, func(c *Config) { c.Queue, c.QueueExec = true, run })
	s1, _, err := Enqueue(e.share, e.ns, e.keys,  44, `{"query":"SELECT 1"}`, true)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	s2, _, err := Enqueue(e.share, e.ns, e.keys,  45, `{"op":"status"}`, false)
	if err != nil || s2 != s1+1 {
		t.Fatalf("enqueue 2: %d %d %v", s1, s2, err)
	}
	e.h.pollQueue()
	mu.Lock()
	got := append([]string(nil), ran...)
	mu.Unlock()
	want := []string{`44:{"query":"SELECT 1"}`, `45:{"op":"status"}`}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("ran %q, want %q", got, want)
	}
	if last, epoch := e.h.QueueState(); last != s2 || epoch == "" {
		t.Errorf("queue state %d %q, want %d", last, epoch, s2)
	}
	// The same files again: nothing runs twice.
	e.h.pollQueue()
	// And a restart keeps the position.
	h2, err := NewHelper(Config{Remote: e.share, StateDir: e.state, Keys: e.keys, Namespace: e.ns, Queue: true, QueueExec: run})
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	h2.pollQueue()
	mu.Lock()
	n := len(ran)
	mu.Unlock()
	if n != 2 {
		t.Errorf("%d requests ran again after a second poll and a restart", n-2)
	}
}

// A request file that cannot be opened is retried a few rounds and then
// skipped, so the queue does not stop for ever.
func TestQueueSkipsABadRequest(t *testing.T) {
	var mu sync.Mutex
	var ran []int
	e := newE2E(t, OSFS{}, func(c *Config) {
		c.Queue = true
		c.QueueExec = func(_ context.Context, op uint8, arg string) ([]byte, error) {
			mu.Lock()
			ran = append(ran, int(op))
			mu.Unlock()
			return nil, nil
		}
	})
	if _, _, err := Enqueue(e.share, e.ns, e.keys,  46, `{}`, false); err != nil {
		t.Fatal(err)
	}
	// Corrupt the first request (as a torn write would) and queue another.
	in := join(e.share, e.ns, "in")
	files, _ := filepath.Glob(join(in, "r*.gdk"))
	if len(files) != 1 {
		t.Fatalf("request files: %v", files)
	}
	if err := os.WriteFile(files[0], []byte("not a sealed file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Enqueue(e.share, e.ns, e.keys,  47, `{}`, false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		e.h.pollQueue()
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ran) != 1 || ran[0] != 47 {
		t.Errorf("ran %v, want only the good request (47)", ran)
	}
}

// The answer of a request is a sealed file under out\res\, which the collector
// never touches.
func TestQueueReply(t *testing.T) {
	e := newE2E(t, OSFS{}, func(c *Config) {
		c.Queue = true
		c.QueueExec = func(_ context.Context, op uint8, arg string) ([]byte, error) {
			if op == 44 {
				return []byte(`{"cols":["n"],"rows":[[1]]}`), nil
			}
			return nil, errors.New("boom")
		}
	})
	type replyBody struct {
		Seq  uint64 `json:"seq"`
		RID  string `json:"rid"`
		OK   bool   `json:"ok"`
		Data []byte `json:"data"`
		Err  string `json:"err"`
	}
	read := func(seq uint64) replyBody {
		t.Helper()
		b, err := os.ReadFile(join(e.share, e.ns, "out", ResponseDir, ResponseName(seq)))
		if err != nil {
			t.Fatal(err)
		}
		hdr, pt, err := Open(e.keys.Queue(e.ns), b)
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Kind != KindRequest || uint64(hdr.Index) != seq || hdr.Attempt != 3 {
			t.Errorf("reply header %+v for seq %d", hdr, seq)
		}
		var m replyBody
		if err := json.Unmarshal(pt, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	ok, ridOK, err := Enqueue(e.share, e.ns, e.keys, 44, `{}`, true)
	if err != nil {
		t.Fatal(err)
	}
	e.h.pollQueue()
	if m := read(ok); !m.OK || m.RID != ridOK || m.Seq != ok || string(m.Data) != `{"cols":["n"],"rows":[[1]]}` {
		t.Errorf("answer = %+v (rid %s)", m, ridOK)
	}
	bad, _, err := Enqueue(e.share, e.ns, e.keys, 45, `{}`, true)
	if err != nil {
		t.Fatal(err)
	}
	e.h.pollQueue()
	if m := read(bad); m.OK || !strings.Contains(m.Err, "boom") {
		t.Errorf("error answer = %+v", m)
	}
	// No answer when the host did not ask for one.
	quiet, _, err := Enqueue(e.share, e.ns, e.keys, 44, `{}`, false)
	if err != nil {
		t.Fatal(err)
	}
	e.h.pollQueue()
	if _, err := os.Stat(join(e.share, e.ns, "out", ResponseDir, ResponseName(quiet))); !os.IsNotExist(err) {
		t.Errorf("an answer was written for a request that asked for none: %v", err)
	}
}

// The head is rewritten (and resealed) on every enqueue, and each rewrite has
// its own nonce: two heads never share one.
func TestQueueNoncesAreUnique(t *testing.T) {
	e := newE2E(t, OSFS{}, nil)
	var got [][]byte
	for i := 0; i < 3; i++ {
		if _, _, err := Enqueue(e.share, e.ns, e.keys,  44, `{}`, false); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(join(e.share, e.ns, "in", QueueHeadName))
		if err != nil {
			t.Fatal(err)
		}
		h, _, err := Open(e.keys.Queue(e.ns), b)
		if err != nil {
			t.Fatal(err)
		}
		for _, prev := range got {
			if prev[6] == b[6] && bytes.Equal(prev[6:14], b[6:14]) {
				t.Errorf("two heads share a file id: % x and % x", prev[6:14], b[6:14])
			}
		}
		_ = h
		got = append(got, b)
	}
}
