//go:build windows

package disktalk

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatchDir(t *testing.T) {
	dir := t.TempDir()
	changed := make(chan struct{}, 8)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		watchDir(dir, func() {
			select {
			case changed <- struct{}{}:
			default:
			}
		}, stop)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond) // let the watch start
	if err := os.WriteFile(filepath.Join(dir, "x.gdk"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no change was reported")
	}
	// Closing stop cancels the pending read: watchDir returns promptly.
	close(stop)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watchDir did not return after stop")
	}
}

// With an hour-long timer, only the watch can make the collector scan.
func TestCollectorWakesOnAChange(t *testing.T) {
	e := newColEnv(t, nil)
	e.c.Start(time.Hour)
	defer e.c.Close()
	e.chunk(0, 1, gz("a,b\n1,2\n"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(e.share, e.ns, "in", AckName)); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the collector did not scan after a change (with an hour-long timer)")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
