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
	s1, err := Enqueue(e.share, e.ns, e.keys, 44, `{"query":"SELECT 1"}`)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	s2, err := Enqueue(e.share, e.ns, e.keys, 45, `{"op":"status"}`)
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
	if _, err := Enqueue(e.share, e.ns, e.keys, 46, `{}`); err != nil {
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
	if _, err := Enqueue(e.share, e.ns, e.keys, 47, `{}`); err != nil {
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
	read := func(seq uint64) map[string]any {
		t.Helper()
		b, err := os.ReadFile(join(e.share, e.ns, "out", ResponseDir, ResponseName(seq)))
		if err != nil {
			t.Fatal(err)
		}
		_, pt, err := Open(e.keys.Queue(e.ns), b)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(pt, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	ok, err := Enqueue(e.share, e.ns, e.keys, 44, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	e.h.pollQueue()
	if m := read(ok); m["ok"] != true || m["data"] != `{"cols":["n"],"rows":[[1]]}` {
		t.Errorf("answer = %v", m)
	}
	bad, err := Enqueue(e.share, e.ns, e.keys, 45, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	e.h.pollQueue()
	if m := read(bad); m["ok"] != false || !strings.Contains(fmt.Sprint(m["err"]), "boom") {
		t.Errorf("error answer = %v", m)
	}
}

// The head is rewritten (and resealed) on every enqueue, and each rewrite has
// its own nonce: two heads never share one.
func TestQueueNoncesAreUnique(t *testing.T) {
	e := newE2E(t, OSFS{}, nil)
	var got [][]byte
	for i := 0; i < 3; i++ {
		if _, err := Enqueue(e.share, e.ns, e.keys, 44, `{}`); err != nil {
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
