package audit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAppendAndTail(t *testing.T) {
	l := New(filepath.Join(t.TempDir(), "sub", "audit.jsonl"))
	for i := 0; i < 3; i++ {
		if err := l.Append(Entry{Action: "job.submit", Target: "echo", Outcome: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	all := l.Tail(0)
	if len(all) != 3 {
		t.Fatalf("tail = %+v", all)
	}
	if all[0].Time.IsZero() || all[0].Action != "job.submit" {
		t.Fatalf("entry = %+v", all[0])
	}
	last := l.Tail(2)
	if len(last) != 2 {
		t.Fatalf("limit 2 = %+v", last)
	}
}

func TestTailReadsRotated(t *testing.T) {
	l := New(filepath.Join(t.TempDir(), "audit.jsonl"))
	if err := l.Append(Entry{Action: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(l.Path(), l.Path()+".1"); err != nil {
		t.Fatal(err)
	}
	if err := l.Append(Entry{Action: "new"}); err != nil {
		t.Fatal(err)
	}
	all := l.Tail(0)
	if len(all) != 2 || all[0].Action != "old" || all[1].Action != "new" {
		t.Fatalf("tail = %+v", all)
	}
}

func TestTailSkipsDamagedLine(t *testing.T) {
	l := New(filepath.Join(t.TempDir(), "audit.jsonl"))
	if err := l.Append(Entry{Action: "good"}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(l.Path(), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"action": "cut`)
	f.Close()
	if err := l.Append(Entry{Action: "after"}); err != nil {
		t.Fatal(err)
	}
	all := l.Tail(0)
	if len(all) != 2 || all[0].Action != "good" || all[1].Action != "after" {
		t.Fatalf("tail = %+v", all)
	}
}

func TestRotation(t *testing.T) {
	l := New(filepath.Join(t.TempDir(), "audit.jsonl"))
	l.maxBytes = 200
	for i := 0; i < 20; i++ {
		if err := l.Append(Entry{Action: fmt.Sprintf("act-%d", i), Outcome: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(l.Path() + ".1"); err != nil {
		t.Fatalf("no rotated file: %v", err)
	}
	newest := l.Tail(3)
	if len(newest) != 3 || newest[0].Action != "act-17" || newest[2].Action != "act-19" {
		t.Fatalf("newest = %+v", newest)
	}
}

func TestTwoLogsAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a, b := New(path), New(path)
	var wg sync.WaitGroup
	for _, l := range []*Log{a, b} {
		wg.Add(1)
		go func(l *Log) {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				if err := l.Append(Entry{Action: "x", Outcome: "ok"}); err != nil {
					t.Errorf("append: %v", err)
				}
			}
		}(l)
	}
	wg.Wait()
	if all := a.Tail(0); len(all) != 10 {
		t.Fatalf("entries = %d, want 10", len(all))
	}
}

func TestDefaultPathEnv(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.jsonl")
	t.Setenv("GOUI_AUDIT_FILE", p)
	if got := DefaultPath(); got != p {
		t.Fatalf("DefaultPath = %q, want %q", got, p)
	}
}

func TestAppendConcurrent(t *testing.T) {
	l := New(filepath.Join(t.TempDir(), "audit.jsonl"))
	done := make(chan struct{})
	for i := 0; i < 4; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 3; j++ {
				if err := l.Append(Entry{Action: "act", Outcome: "ok"}); err != nil {
					t.Errorf("append: %v", err)
				}
			}
		}()
	}
	for i := 0; i < 4; i++ {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("append deadlocked")
		}
	}
	if all := l.Tail(0); len(all) != 12 {
		t.Fatalf("entries = %d, want 12", len(all))
	}
	// The file stays valid JSON lines.
	b, _ := os.ReadFile(l.Path())
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if !strings.HasPrefix(line, `{"time"`) {
			t.Fatalf("damaged line %q", line)
		}
	}
}
