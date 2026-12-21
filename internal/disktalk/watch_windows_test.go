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
	// Keep writing until a change is reported: the watch may not be armed yet.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := os.WriteFile(filepath.Join(dir, "x.gdk"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case <-changed:
		case <-time.After(200 * time.Millisecond):
			if time.Now().After(deadline) {
				t.Fatal("no change was reported")
			}
			continue
		}
		break
	}
	// Closing stop cancels the pending read: watchDir returns promptly.
	close(stop)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("watchDir did not return after stop")
	}
}

// A change with no timer help: the collector scans once at Start, then only the
// watch can make it scan again (the timer is an hour away).
func TestCollectorWakesOnAChange(t *testing.T) {
	scans := make(chan struct{}, 64)
	e := newColEnv(t, func(c *CollectorConfig) {
		c.Metrics = func(Metrics) {
			select {
			case scans <- struct{}{}:
			default:
			}
		}
	})
	e.c.Start(time.Hour)
	defer e.c.Close()
	select {
	case <-scans: // the first scan, before anything was written
	case <-time.After(5 * time.Second):
		t.Fatal("the collector never scanned")
	}
	e.chunk(0, 1, gz("a,b\n1,2\n"))
	select {
	case <-scans:
	case <-time.After(5 * time.Second):
		t.Fatal("the collector did not scan after a change (with an hour-long timer)")
	}
	// The ack follows (a scan may run while the file is still being written).
	ack := filepath.Join(e.share, e.ns, "in", AckName)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(ack); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the ack was not written")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
