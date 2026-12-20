//go:build windows

package w32

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLiveWatchKeyPresses sends five Insert presses with SendInput and checks
// that the hook sees them (as injected keys, so includeInjected is set), and that
// four presses do not trigger it. It presses Insert on this PC (harmless: it only toggles overwrite mode in some editors), so it needs
// GOUI_KEY_LIVE=1.
func TestLiveWatchKeyPresses(t *testing.T) {
	if os.Getenv("GOUI_KEY_LIVE") == "" {
		t.Skip("set GOUI_KEY_LIVE=1 to run (presses Insert on this PC)")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fired := make(chan struct{}, 4)
	go func() {
		_ = WatchKeyPresses(ctx, VK_INSERT, 5, 1500*time.Millisecond, true, func() { fired <- struct{}{} })
	}()
	time.Sleep(500 * time.Millisecond) // let the hook install
	esc, _ := ParseChord("insert")
	for i := 0; i < 4; i++ {
		_ = SendChord(esc)
		time.Sleep(60 * time.Millisecond)
	}
	select {
	case <-fired:
		t.Fatal("fired after only four presses")
	case <-time.After(400 * time.Millisecond):
	}
	_ = SendChord(esc)
	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Fatal("five quick Insert presses did not fire the stop")
	}
}
