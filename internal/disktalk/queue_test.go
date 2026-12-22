package disktalk

import (
	"context"
	"fmt"
	"os"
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
	if seq, err := Enqueue(e.share, e.ns, e.keys, 44, `{"query":"SELECT 1"}`); err != nil || seq != 1 {
		t.Fatalf("enqueue: %d %v", seq, err)
	}
	if seq, err := Enqueue(e.share, e.ns, e.keys, 45, `{"op":"status"}`); err != nil || seq != 2 {
		t.Fatalf("enqueue 2: %d %v", seq, err)
	}
	e.h.pollQueue()
	mu.Lock()
	got := append([]string(nil), ran...)
	mu.Unlock()
	want := []string{`44:{"query":"SELECT 1"}`, `45:{"op":"status"}`}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("ran %q, want %q", got, want)
	}
	if last, epoch := e.h.QueueState(); last != 2 || epoch == "" {
		t.Errorf("queue state %d %q", last, epoch)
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
	in := join(e.share, e.ns, "in")
	if err := os.MkdirAll(in, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(join(in, RequestName(1)), []byte("not a sealed file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Enqueue(e.share, e.ns, e.keys, 46, `{}`); err != nil { // becomes seq 2
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		e.h.pollQueue()
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ran) != 1 || ran[0] != 46 {
		t.Errorf("ran %v, want only the good request (46)", ran)
	}
}
