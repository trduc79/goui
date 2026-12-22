//go:build windows

package rdpbridge

import (
	"os"
	"testing"
	"time"

	"goui/internal/visualcode"
	"goui/internal/w32"
)

// TestLiveRestoreBehind minimizes a local billboard showing a code, as a
// minimized Remote Desktop window would be (R3: it draws nothing), then
// restores it with w32.RestoreBehind: it must come back without taking the
// foreground, and its code must decode again. It opens a small window, so it
// runs only when GOUI_OPTICAL_LIVE=1. It also checks that the workstation is
// not reported locked while the test can see its own window.
func TestLiveRestoreBehind(t *testing.T) {
	if os.Getenv("GOUI_OPTICAL_LIVE") == "" {
		t.Skip("set GOUI_OPTICAL_LIVE=1 to run (opens a small window)")
	}
	if w32.WorkstationLocked() {
		t.Fatal("WorkstationLocked reports true while the desktop is in use")
	}
	p := visualcode.Default()
	bb, err := NewBillboard("goui restore test", 140, 140, 600, 600)
	if err != nil {
		t.Fatal(err)
	}
	defer bb.Close()
	img, err := p.Encode(visualcode.Header{Ver: 1, Seq: 0, Total: 1}, idlePayload)
	if err != nil {
		t.Fatal(err)
	}
	if err := bb.Render(img); err != nil {
		t.Fatal(err)
	}
	w := &codeWatcher{capture: WindowCapturer{HWND: bb.HWND()}, params: p}
	// seenSince looks at the window until the code is sighted after since.
	seenSince := func(since time.Time, timeout time.Duration) bool {
		for end := time.Now().Add(timeout); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			w.look()
			w.mu.Lock()
			seen := w.seen
			w.mu.Unlock()
			if seen.After(since) {
				return true
			}
		}
		return false
	}
	if !seenSince(time.Time{}, 5*time.Second) {
		t.Fatal("the code is not seen before minimizing")
	}

	w32.ShowWindow(bb.HWND(), w32.SW_MINIMIZE) // hands the foreground to the next window
	for end := time.Now().Add(2 * time.Second); !w32.IsIconic(bb.HWND()); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the billboard did not minimize")
		}
	}
	time.Sleep(200 * time.Millisecond)
	if seenSince(time.Now(), 500*time.Millisecond) {
		t.Fatal("the code is still read while the window is minimized")
	}
	before := w32.RootWindow(w32.GetForegroundWindow())

	t0 := time.Now()
	if !w32.RestoreBehind(bb.HWND()) {
		t.Fatal("RestoreBehind reported the window still minimized")
	}
	t.Logf("restored in %v", time.Since(t0).Round(time.Millisecond))
	if w32.IsIconic(bb.HWND()) {
		t.Fatal("still minimized")
	}
	if after := w32.RootWindow(w32.GetForegroundWindow()); after != before {
		t.Fatalf("the foreground moved from %#x to %#x", before, after)
	}
	if !seenSince(t0, 5*time.Second) {
		t.Fatal("the code is not seen after restoring behind")
	}
}
