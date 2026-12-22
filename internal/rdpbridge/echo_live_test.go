//go:build windows

package rdpbridge

import (
	"context"
	"os"
	"testing"
	"time"

	"goui/internal/visualcode"
)

// TestLiveIdleEcho opens a local billboard showing the helper's echoing idle
// code, posts a probe line to it the way background input posts keys, and
// reads the echo back from captures of the window, as the host reads it from a
// session. Keys are posted only to the test's own window. It opens a small
// window for a few seconds, so it runs only when GOUI_OPTICAL_LIVE=1.
func TestLiveIdleEcho(t *testing.T) {
	if os.Getenv("GOUI_OPTICAL_LIVE") == "" {
		t.Skip("set GOUI_OPTICAL_LIVE=1 to run (opens a small window)")
	}
	p := visualcode.Default()
	// A GVC frame is about 480 px square; a smaller client area clips it.
	bb, err := NewBillboard("goui echo test", 120, 120, 600, 600)
	if err != nil {
		t.Fatal(err)
	}
	defer bb.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stop, err := echoIdle(ctx, bb, p)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	// The host can tell an echoing helper before anything is typed.
	w := &codeWatcher{capture: WindowCapturer{HWND: bb.HWND()}, params: p}
	deadline := time.Now().Add(5 * time.Second)
	for !w.helperEchoes() {
		if time.Now().After(deadline) {
			t.Fatalf("the idle code was not read as an echoing one (idle=%v)", w.helperIdle())
		}
		w.look()
		time.Sleep(50 * time.Millisecond)
	}

	probe, err := newProbeLine()
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	// The leading Enter ends anything typed before, as the typer's does; no
	// Enter after the probe, so it stays the partial line the idle code echoes.
	if err := postKeys(bb.HWND(), "\n"+probe, 8*time.Millisecond, InputPost); err != nil {
		t.Fatal(err)
	}
	echo, ok := w.waitEcho(ctx, probe, 1500*time.Millisecond)
	r, differ := classifyEcho(probe, echo)
	t.Logf("probe %q: echo %q after %v: %v %v", probe, echo, time.Since(t0).Round(10*time.Millisecond), r, differ)
	if !ok || (r != echoDelivered && r != echoCapsLock) {
		t.Fatalf("the probe was not echoed whole: %v", r)
	}

	// A line that is not a probe never shows, not even after a probe.
	if err := postKeys(bb.HWND(), "\nhunter2", 8*time.Millisecond, InputPost); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	w.look()
	if !w.helperEchoes() {
		t.Fatal("the idle code went away")
	}
	w.mu.Lock()
	shown := w.echo
	w.mu.Unlock()
	if shown != "" {
		t.Fatalf("a line that is not a probe was echoed: %q", shown)
	}
}
