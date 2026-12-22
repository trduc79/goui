//go:build windows

package rdpbridge

import (
	"context"
	"crypto/rand"
	"os"
	"testing"
	"time"

	"goui/internal/visualcode"
)

// TestLiveOpticalLoopback runs the real Windows optical link on this PC: a
// billboard window acts as the helper's display and input sink, and the host
// captures and types into that same window. It opens a visible window for a
// short time, so it runs only when GOUI_OPTICAL_LIVE=1.
func TestLiveOpticalLoopback(t *testing.T) {
	if os.Getenv("GOUI_OPTICAL_LIVE") == "" {
		t.Skip("set GOUI_OPTICAL_LIVE=1 to run the live optical loopback (opens a small window)")
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	// A GVC frame is about 480 px square; a smaller client area clips it and the
	// decoder never finds the finder marks.
	bb, err := NewBillboard("goui link test", 100, 100, 600, 600+ButtonBarHeight)
	if err == nil {
		bb.SetButtons(func() {}, func() {}) // the bar must not disturb the code
	}
	if err != nil {
		t.Fatal(err)
	}
	defer bb.Close()

	exec := NewExecutor()
	exec.Register(ExecLinkPing, func(ctx context.Context, arg string) ([]byte, error) {
		return []byte("pong"), nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	helperErr := make(chan error, 1)
	go func() {
		helperErr <- ServeHelper(ctx, bb, key, Hello{Host: "local-test", User: "test", Caps: 1, Ver: 1}, exec, visualcode.Default(), 5*time.Minute)
	}()

	sess, err := ConnectHost(ctx, bb.HWND(), bb.HWND(), key, visualcode.Default(), HostOptions{})
	if err != nil {
		t.Fatalf("connect over optical link: %v", err)
	}
	defer sess.Close()

	res, err := sess.Call(ctx, ExecLinkPing, "")
	if err != nil {
		t.Fatalf("ping call: %v", err)
	}
	if !res.OK || string(res.Data) != "pong" {
		t.Fatalf("ping result = ok=%v data=%q", res.OK, res.Data)
	}

	// An operation that was never registered must be refused, not run.
	// (The app list is registered by the real helper, not by this test.)
	res, err = sess.Call(ctx, ExecScreenshot, "")
	if err != nil {
		t.Fatalf("unregistered call: %v", err)
	}
	if res.OK {
		t.Fatal("unregistered operation was allowed")
	}
	cancel()
	<-helperErr
}
