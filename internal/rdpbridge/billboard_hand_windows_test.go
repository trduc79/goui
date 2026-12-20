//go:build windows

package rdpbridge

import (
	"testing"
	"time"

	"goui/internal/visualcode"
	"goui/internal/w32"
)

// TestBillboardPaintByHand draws the code with the fallback path and reads it
// back from the screen, so the fallback is known to produce a decodable code.
func TestBillboardPaintByHand(t *testing.T) {
	if testing.Short() {
		t.Skip("needs a desktop")
	}
	p := visualcode.Default()
	bb, err := NewBillboard("goui-hand-test", 40, 40, CodeSide(p)+40, CodeSide(p)+40)
	if err != nil {
		t.Skipf("no desktop: %v", err)
	}
	defer bb.Close()
	bb.mu.Lock()
	bb.forceHand = true
	bb.mu.Unlock()
	want := []byte("hand-drawn code")
	img, err := p.Encode(visualcode.Header{Ver: 1, Seq: 7, Total: 1}, want)
	if err != nil {
		t.Fatal(err)
	}
	if err := bb.Render(img); err != nil {
		t.Fatal(err)
	}
	var lastErr error
	for i := 0; i < 20; i++ {
		time.Sleep(150 * time.Millisecond)
		shot, err := w32.CaptureWindow(bb.HWND())
		if err != nil {
			lastErr = err
			continue
		}
		_, got, err := p.Decode(shot)
		if err == nil && string(got) == string(want) {
			return
		}
		lastErr = err
	}
	t.Fatalf("code drawn by hand was not readable: %v", lastErr)
}
