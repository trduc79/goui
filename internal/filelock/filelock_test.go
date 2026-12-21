package filelock

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	unlock, err := Lock(path, time.Minute, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path, time.Minute, 50*time.Millisecond); err == nil {
		t.Fatal("a held lock must time out")
	}
	unlock()
	unlock() // idempotent
	unlock2, err := Lock(path, time.Minute, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	unlock2()
}

func TestLockBreaksStale(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	unlock, err := Lock(path, time.Minute, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}

func TestLockFreshIsNotBroken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path, time.Minute, 50*time.Millisecond); err == nil {
		t.Fatal("a fresh lock must not be broken")
	}
}
