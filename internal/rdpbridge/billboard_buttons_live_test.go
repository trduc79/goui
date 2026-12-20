//go:build windows

package rdpbridge

import (
	"os"
	"sync/atomic"
	"testing"
	"time"

	"goui/internal/visualcode"
	"goui/internal/w32"
)

// TestLiveBillboardButtons clicks the Stop and Restart buttons on a real
// billboard window with the mouse, and checks that the bar is drawn, that a
// click does not run the wrong button, and that the code still decodes with the
// bar under it. It moves the pointer briefly, so it needs GOUI_OPTICAL_LIVE=1.
func TestLiveBillboardButtons(t *testing.T) {
	if os.Getenv("GOUI_OPTICAL_LIVE") == "" {
		t.Skip("set GOUI_OPTICAL_LIVE=1 to run (opens a window and clicks it)")
	}
	const x0, y0, w, h = 100, 100, 600, 600 + ButtonBarHeight
	bb, err := NewBillboard("goui button test", x0, y0, w, h)
	if err != nil {
		t.Fatal(err)
	}
	defer bb.Close()
	var stops, restarts atomic.Int32
	bb.SetButtons(func() { stops.Add(1) }, func() { restarts.Add(1) })
	p := visualcode.Default()
	img, err := p.Encode(visualcode.Header{Ver: 1, Seq: 1, Total: 1}, []byte("idle"))
	if err != nil {
		t.Fatal(err)
	}
	if err := bb.Render(img); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)

	// The code must still decode, and the bar must be drawn under it.
	capImg, err := WindowCapturer{HWND: bb.HWND()}.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := p.DecodeLocated(capImg); err != nil {
		t.Fatalf("code does not decode with the button bar present: %v", err)
	}
	stopR, restartR := bb.buttonRects()
	r, g, b, _ := capImg.At(int(stopR.left)+6, int(stopR.top)+6).RGBA()
	if r>>8 < 200 || r>>8 > 230 || g>>8 != r>>8 || b>>8 != r>>8 {
		t.Errorf("stop button not drawn: pixel %d,%d,%d", r>>8, g>>8, b>>8)
	}

	click := func(rc rectStruct) {
		cx := x0 + int(rc.left+rc.right)/2
		cy := y0 + int(rc.top+rc.bottom)/2
		if err := w32.MouseClick(int32(cx), int32(cy), "left", false); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	click(restartR)
	if stops.Load() != 0 || restarts.Load() != 1 {
		t.Fatalf("after clicking Restart: stop=%d restart=%d", stops.Load(), restarts.Load())
	}
	click(stopR)
	if stops.Load() != 1 || restarts.Load() != 1 {
		t.Fatalf("after clicking Stop: stop=%d restart=%d", stops.Load(), restarts.Load())
	}
	// A click on the code area runs nothing but gives the billboard focus.
	if err := w32.MouseClick(x0+240, y0+240, "left", false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if stops.Load() != 1 || restarts.Load() != 1 {
		t.Fatalf("click on the code ran a button: stop=%d restart=%d", stops.Load(), restarts.Load())
	}
	if !w32.IsForegroundWindow(bb.HWND()) {
		t.Error("billboard does not have focus after being clicked")
	}
}
