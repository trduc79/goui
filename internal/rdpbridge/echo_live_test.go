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

// TestLiveLadder runs the technique ladder against a local billboard showing
// the echoing idle code. Every technique reaches a local window, so the first
// rung stands in for one the client drops: it posts only the first keys of its
// probe. The ladder must call that rung's echo incomplete, move on, and read
// the second rung's whole probe, whose leading Enter ends the partial line.
// Keys are posted only to the test's own window. GOUI_OPTICAL_LIVE=1 runs it.
func TestLiveLadder(t *testing.T) {
	if os.Getenv("GOUI_OPTICAL_LIVE") == "" {
		t.Skip("set GOUI_OPTICAL_LIVE=1 to run (opens a small window)")
	}
	p := visualcode.Default()
	bb, err := NewBillboard("goui ladder test", 120, 120, 600, 600)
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
	w := &codeWatcher{capture: WindowCapturer{HWND: bb.HWND()}, params: p}
	deadline := time.Now().Add(5 * time.Second)
	for !w.helperEchoes() {
		if time.Now().After(deadline) {
			t.Fatal("the idle code was not read as an echoing one")
		}
		w.look()
		time.Sleep(50 * time.Millisecond)
	}

	dropping := InputFocusMessages // the rung that loses keys
	var waits []time.Duration
	attempt := func(ctx context.Context, tech InputTechnique, probe string) (string, bool, error) {
		keys := "\n" + probe
		if tech == dropping {
			keys = keys[:11] // Enter and the first 10 keys
		}
		if err := postKeys(bb.HWND(), keys, 8*time.Millisecond, InputPost); err != nil {
			return "", false, err
		}
		t0 := time.Now()
		echo, _ := w.waitEcho(ctx, probe, probeEchoWait)
		waits = append(waits, time.Since(t0))
		return echo, false, nil
	}
	t0 := time.Now()
	res, err := runLadder(ctx, []InputTechnique{dropping, InputAttachFocus}, newProbeLine, attempt)
	t.Logf("ladder: %+v, %v, in %v (echo waits %v)", res, err, time.Since(t0).Round(10*time.Millisecond), waits)
	if err != nil {
		t.Fatal(err)
	}
	if res.Technique != InputAttachFocus || res.Result != echoDelivered || !res.Measured {
		t.Fatalf("ladder picked %+v, want attach, delivered, measured", res)
	}
	if len(waits) != 2 || waits[0] < probeEchoWait {
		t.Fatalf("echo waits %v: the dropping rung should wait the full %v", waits, probeEchoWait)
	}
}
