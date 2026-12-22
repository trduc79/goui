//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"goui/internal/rdpbridge"
	"goui/internal/visualcode"
)

// TestLiveBusyLight runs a slow task on a local helper and watches the colour of
// the billboard's code from screen captures, as the host does: it must be black
// before the task, yellow while the task runs, and back to black after it.
// It opens a window for a few seconds, so it needs GOUI_OPTICAL_LIVE=1.
func TestLiveBusyLight(t *testing.T) {
	if os.Getenv("GOUI_OPTICAL_LIVE") == "" {
		t.Skip("set GOUI_OPTICAL_LIVE=1 to run (opens a small window)")
	}
	if v := os.Getenv("GOUI_TYPE_DELAY"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			t.Fatal(err)
		}
		rdpbridge.SetTypeDelay(d)
		defer rdpbridge.SetTypeDelay(8 * time.Millisecond)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	bb, err := rdpbridge.NewBillboard("goui link test", 100, 100, 600, 600)
	if err != nil {
		t.Fatal(err)
	}
	defer bb.Close()
	showLogOnBoard(bb) // watch the run on the board itself

	const slowOp uint8 = 0x7F
	const taskTime = 6 * time.Second
	hexec := helperExecutor()
	hexec.Register(slowOp, func(ctx context.Context, arg string) ([]byte, error) {
		select {
		case <-time.After(taskTime):
		case <-ctx.Done():
		}
		return []byte("done"), nil
	})
	hexec.SetTaskTimeout(2 * time.Minute)
	bb.SetBusyLimit(2 * time.Minute)
	var opStarted, opEnded atomic.Int64
	var t0 time.Time
	hexec.SetWorkHook(func(working bool) {
		if working {
			opStarted.Store(int64(time.Since(t0)))
		} else {
			opEnded.Store(int64(time.Since(t0)))
		}
		bb.SetBusy(working)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	go keepBillboardFocused(ctx, bb, time.Second)
	helperErr := make(chan error, 1)
	go func() {
		helperErr <- rdpbridge.ServeHelper(ctx, bb, key,
			rdpbridge.Hello{Host: "local-test", User: "test", Caps: 1, Ver: 1},
			hexec, visualcode.Default(), 20*time.Second)
	}()

	sess, err := rdpbridge.ConnectHost(ctx, bb.HWND(), bb.HWND(), key, visualcode.Default(), rdpbridge.HostOptions{})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer sess.Close()

	// Sample the code colour from captures, until the call returns.
	cap := rdpbridge.WindowCapturer{HWND: bb.HWND()}
	p := visualcode.Default()
	type sample struct {
		at   time.Duration
		tint visualcode.Tint
	}
	var timeline []sample
	start := time.Now()
	t0 = start
	look := func() {
		img, err := cap.Capture()
		if err != nil {
			return
		}
		box, _, _, err := p.DecodeLocated(img)
		if err != nil {
			return
		}
		timeline = append(timeline, sample{time.Since(start).Round(100 * time.Millisecond), visualcode.DarkTint(img, box)})
	}
	for i := 0; i < 5; i++ {
		look()
		time.Sleep(200 * time.Millisecond)
	}
	done := make(chan error, 1)
	callStart := time.Since(start)
	go func() {
		res, err := sess.Call(ctx, slowOp, "")
		if err == nil && string(res.Data) != "done" {
			err = context.DeadlineExceeded
		}
		done <- err
	}()
	var callErr error
loop:
	for {
		select {
		case callErr = <-done:
			break loop
		case <-time.After(200 * time.Millisecond):
			look()
		}
	}
	callEnd := time.Since(start)
	for i := 0; i < 5; i++ {
		time.Sleep(200 * time.Millisecond)
		look()
	}
	if callErr != nil {
		t.Fatalf("slow call: %v", callErr)
	}

	counts := map[visualcode.Tint]int{}
	var last visualcode.Tint = -1
	for _, s := range timeline {
		counts[s.tint]++
		if s.tint != last {
			t.Logf("t=%v code is %v", s.at, s.tint)
			last = s.tint
		}
	}
	t.Logf("call ran from %v to %v; samples: black=%d yellow=%d red=%d unknown=%d",
		callStart.Round(100*time.Millisecond), callEnd.Round(100*time.Millisecond),
		counts[visualcode.TintBlack], counts[visualcode.TintYellow], counts[visualcode.TintRed], counts[visualcode.TintUnknown])
	t.Logf("helper started the task at %v and finished it at %v (light is set at those instants)",
		time.Duration(opStarted.Load()).Round(10*time.Millisecond), time.Duration(opEnded.Load()).Round(10*time.Millisecond))
	if counts[visualcode.TintYellow] == 0 {
		t.Fatal("the code never turned yellow while the task ran")
	}
	if timeline[len(timeline)-1].tint == visualcode.TintYellow {
		t.Fatal("the code is still yellow after the task finished")
	}
	cancel()
	<-helperErr
}
