package rdpbridge

import (
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// A paint that blocks (it once locked bb.mu twice) leaves a white window the
// host cannot read. This one paints a real window, so -short does not skip it.
func TestBillboardPaintReturns(t *testing.T) {
	bb, err := NewBillboard("goui paint test", 0, 0, 260, 280+ButtonBarHeight)
	if err != nil {
		t.Skipf("no window can be made here: %v", err)
	}
	defer bb.Close()

	sendTimeout := syscall.NewLazyDLL("user32.dll").NewProc("SendMessageTimeoutW")
	// WM_PAINT sent directly runs paint on the window's thread; WM_NULL after it
	// is answered only if that thread came back.
	for _, msg := range []uintptr{wmPaint, 0} {
		var result uintptr
		r, _, callErr := sendTimeout.Call(bb.HWND(), msg, 0, 0, 0, uintptr((5 * time.Second).Milliseconds()), uintptr(unsafe.Pointer(&result)))
		if r == 0 {
			t.Fatalf("the window thread did not answer message %#x: %v", msg, callErr)
		}
	}
}
