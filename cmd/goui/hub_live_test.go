//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"goui/internal/rdpbridge"
	"goui/internal/visualcode"
)

// TestLiveHub runs the hub over the real optical link on this PC: the first
// command connects, the next ones reuse the session, parallel commands are run
// one at a time, the session is closed after the idle time and a command after
// that connects again, and a wrong key is refused.
func TestLiveHub(t *testing.T) {
	if os.Getenv("GOUI_OPTICAL_LIVE") == "" {
		t.Skip("set GOUI_OPTICAL_LIVE=1 to run (opens a window and types)")
	}
	t.Setenv("USERPROFILE", t.TempDir()) // the hub socket lives under the home folder
	t.Setenv("HOME", os.Getenv("USERPROFILE"))
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	bb, err := rdpbridge.NewBillboard("goui link test", 100, 100, 600, 600)
	if err != nil {
		t.Fatal(err)
	}
	defer bb.Close()
	showLogOnBoard(bb)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	go keepBillboardFocused(ctx, bb, time.Second)
	hexec := helperExecutor()
	hexec.SetWorkHook(bb.SetBusy)
	helperErr := make(chan error, 1)
	go func() {
		helperErr <- rdpbridge.ServeHelper(ctx, bb, key,
			rdpbridge.Hello{Host: "local-test", User: "test", Caps: 1, Ver: 1},
			hexec, visualcode.Default(), 20*time.Second)
	}()

	h := &hubServer{
		key: key, auth: rdpbridge.LinkAuth(key), reuse: 6 * time.Second,
		jobs: make(chan *hubJob, 64), stats: newHubStats(6 * time.Second),
		locate: func(uintptr) (uintptr, uintptr, error) { return bb.HWND(), bb.HWND(), nil },
	}
	if err := os.MkdirAll(hubSocketPathDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", hubSocketPath())
	if err != nil {
		t.Fatal(err)
	}
	hctx, hstop := context.WithCancel(ctx)
	hubDone := make(chan struct{})
	go func() { h.listen(hctx, hstop, ln); close(hubDone) }()

	ping := func() hubReply {
		t.Helper()
		rep, err := hubExchange(hubRequest{Cmd: "call", Auth: h.linkAuth(), Op: rdpbridge.ExecLinkPing, TimeoutMs: 90000}, 2*time.Minute)
		if err != nil {
			t.Fatalf("exchange: %v", err)
		}
		if !rep.OK || string(rep.Data) != "pong" {
			t.Fatalf("ping reply = %+v", rep)
		}
		return rep
	}

	first := ping()
	if first.Reused || first.ConnectMs == 0 {
		t.Fatalf("first command should connect: %+v", first)
	}
	t.Logf("first: connect %dms, command %dms", first.ConnectMs, first.CallMs)
	for i := 0; i < 2; i++ {
		r := ping()
		if !r.Reused || r.ConnectMs != 0 {
			t.Fatalf("command %d should reuse the session: %+v", i+2, r)
		}
		t.Logf("reused: command %dms", r.CallMs)
	}

	// Parallel commands are queued and all answered.
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); ping() }()
	}
	wg.Wait()

	// After the idle time the hub closes the session ...
	time.Sleep(h.reuse + 3*time.Second)
	// ... and the next command connects again.
	again := ping()
	if again.Reused || again.ConnectMs == 0 {
		t.Fatalf("after the idle time the hub should connect again: %+v", again)
	}

	// A wrong key is refused.
	bad, err := hubExchange(hubRequest{Cmd: "call", Auth: "nope", Op: rdpbridge.ExecLinkPing}, 5*time.Second)
	if err != nil || bad.OK || bad.Err == "" {
		t.Fatalf("wrong key should be refused: %+v %v", bad, err)
	}

	hstop()
	<-hubDone
	cancel()
	<-helperErr
	t.Log(rdpbridge.Stats.Report())
}
