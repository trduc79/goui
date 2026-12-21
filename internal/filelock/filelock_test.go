package filelock

import (
	"path/filepath"
	"testing"
	"time"
)

func TestAcquire(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	l, err := Acquire(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(path, 50*time.Millisecond); err == nil {
		t.Fatal("a held lock must time out")
	}
	l.Release()
	l.Release() // idempotent
	l2, err := Acquire(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	l2.Release()
}
