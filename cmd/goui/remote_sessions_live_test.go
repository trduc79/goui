//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"testing"
	"time"

	"goui/internal/rdpbridge"
	"goui/internal/teams"
	"goui/internal/visualcode"
)

// TestLiveTeamsSessions drives the local Microsoft Teams through three separate
// helper sessions over the real optical link on this PC: session 1 opens Teams,
// session 2 goes to Calendar, session 3 goes to Chat. Each session ends with a
// goodbye, so the next one must be accepted at once. It opens a billboard window,
// launches Teams and clicks in it, so it runs only when GOUI_OPTICAL_LIVE=1 and
// GOUI_LIVE_TEAMS=1.
func TestLiveTeamsSessions(t *testing.T) {
	if os.Getenv("GOUI_OPTICAL_LIVE") == "" || os.Getenv("GOUI_LIVE_TEAMS") == "" {
		t.Skip("set GOUI_OPTICAL_LIVE=1 and GOUI_LIVE_TEAMS=1 to run (opens a window, starts Teams and clicks in it)")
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
	if rec, err := rdpbridge.StartRecorder("local-test"); err == nil {
		defer rec.Stop() // feeds the dashboard
	}
	defer func() { t.Log(rdpbridge.Stats.Report()) }()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	// The real helper retakes the foreground every few seconds; Teams opening and
	// clicking would otherwise cover the billboard.
	go keepBillboardFocused(ctx, bb, time.Second)
	// Same wiring as the real helper: yellow code while a task runs.
	hexec := helperExecutor()
	hexec.SetTaskTimeout(2 * time.Minute)
	bb.SetBusyLimit(2 * time.Minute)
	hexec.SetWorkHook(bb.SetBusy)
	helperErr := make(chan error, 1)
	go func() {
		helperErr <- rdpbridge.ServeHelper(ctx, bb, key,
			rdpbridge.Hello{Host: "local-test", User: "test", Caps: 1, Ver: 1},
			hexec, visualcode.Default(), 20*time.Second)
	}()

	// session runs fn inside one helper session and then says goodbye.
	session := func(name string, fn func(s *rdpbridge.HostSession)) {
		t.Helper()
		start := time.Now()
		sctx, scancel := context.WithTimeout(ctx, 60*time.Second)
		defer scancel()
		s, err := rdpbridge.ConnectHost(sctx, bb.HWND(), bb.HWND(), key, visualcode.Default(), rdpbridge.HostOptions{})
		if err != nil {
			t.Fatalf("session %q: connect: %v", name, err)
		}
		t.Logf("session %q connected after %v", name, time.Since(start).Round(100*time.Millisecond))
		fn(s)
		s.Close()
	}
	act := func(s *rdpbridge.HostSession, name string) string {
		t.Helper()
		arg, _ := json.Marshal(map[string]any{"app": "teams", "action": "click", "name": name, "type": "Button"})
		res, err := s.Call(context.Background(), rdpbridge.ExecAppAct, string(arg))
		if err != nil || !res.OK {
			t.Fatalf("act %s: err=%v ok=%v data=%q", name, err, res.OK, res.Data)
		}
		var out struct {
			Matched int    `json:"matched"`
			Window  string `json:"window"`
		}
		_ = json.Unmarshal(res.Data, &out)
		if out.Matched != 1 {
			t.Fatalf("act %s matched %d elements", name, out.Matched)
		}
		return out.Window
	}

	session("open teams", func(s *rdpbridge.HostSession) {
		// Use the Teams window that is already open; never launch Teams.
		if _, err := teams.FindWindow(0); err != nil {
			t.Fatalf("no Teams window is open (open Teams first, this test does not launch it): %v", err)
		}
		res, err := s.Call(context.Background(), rdpbridge.ExecLinkPing, "")
		if err != nil || !res.OK {
			t.Fatalf("ping: err=%v ok=%v", err, res.OK)
		}
	})
	session("activity", func(s *rdpbridge.HostSession) {
		t.Logf("after Activity click the window is %q", act(s, "Activity"))
	})
	session("calendar", func(s *rdpbridge.HostSession) {
		t.Logf("after Calendar click the window is %q", act(s, "Calendar"))
	})
	session("chat", func(s *rdpbridge.HostSession) {
		t.Logf("after Chat click the window is %q", act(s, "Chat"))
	})
	cancel()
	<-helperErr
}
