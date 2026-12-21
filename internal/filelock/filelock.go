// Package filelock is a tiny cross-process lock built on an exclusive file.
// It serializes a read-modify-write between goui processes (the job history
// trim, the plugin blocklist) without any platform-specific API.
package filelock

import (
	"errors"
	"os"
	"sync"
	"time"
)

// Lock takes an exclusive lock at path, retrying until timeout. A lock file
// older than stale is assumed to be left by a crashed process and is removed
// (stale <= 0 never breaks a lock). The returned release is safe to call more
// than once.
func Lock(path string, stale, timeout time.Duration) (func(), error) {
	deadline := time.Now().Add(timeout)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			var once sync.Once
			return func() { once.Do(func() { _ = os.Remove(path) }) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if st, serr := os.Stat(path); serr == nil && stale > 0 && time.Since(st.ModTime()) > stale {
			_ = os.Remove(path) // a crashed holder
			continue
		}
		if time.Now().After(deadline) {
			return nil, errors.New("filelock: " + path + " is locked by another process")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
