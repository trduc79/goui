// Package filelock is a small inter-process lock for goui's shared files (the
// job history, the plugin blocklist). It uses the operating system's advisory
// lock, so a crashed process never leaves a stale lock behind and no timeout
// has to guess when a lock is abandoned.
package filelock

import (
	"errors"
	"os"
	"time"
)

// Lock is a held inter-process lock. Release it when the critical section ends.
type Lock struct{ f *os.File }

// Acquire takes an exclusive lock on path (creating it if needed), retrying
// until timeout. The OS drops the lock when the process exits.
func Acquire(path string, timeout time.Duration) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		ok, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if ok {
			return &Lock{f: f}, nil
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, errors.New("filelock: " + path + " is locked by another process")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Release unlocks and closes the file. It is safe to call more than once.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	unlock(l.f)
	l.f.Close()
	l.f = nil
}
