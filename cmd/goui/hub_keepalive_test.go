package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goui/internal/rdpbridge"
)

func TestCheckKeepAlive(t *testing.T) {
	for _, c := range []struct {
		every, period time.Duration
		ok            bool
	}{
		{4 * time.Minute, 8 * time.Hour, true},
		{minKeepAliveEvery, 0, true}, // 0: no end
		{maxKeepAliveEvery, time.Minute, true},
		{10 * time.Second, time.Hour, false}, // too often
		{2 * time.Hour, time.Hour, false},    // longer than any idle limit it is for
		{0, time.Hour, false},
		{time.Minute, -time.Second, false},
	} {
		if err := checkKeepAlive(c.every, c.period); (err == nil) != c.ok {
			t.Errorf("checkKeepAlive(%v, %v) = %v, want ok=%v", c.every, c.period, err, c.ok)
		}
	}
}

// The ping is background whatever the request it is made from: a keep-alive
// runs while nobody watches and must never bring the session forward.
func TestKeepAliveTemplateIsBackgroundPing(t *testing.T) {
	p := keepAliveTemplate(hubRequest{Cmd: "keepalive", Auth: "a", Call: "c", Op: rdpbridge.ExecRestart, Arg: "x",
		Hwnd: 7, Module: 5, Quiet: 3, Resistance: "high", Input: "foreground", Technique: "attach", Strict: true, TypeDelayMs: 12})
	want := hubRequest{Cmd: "call", Op: rdpbridge.ExecLinkPing, TimeoutMs: int(keepAlivePingTimeout / time.Millisecond),
		Hwnd: 7, Module: 5, Quiet: 3, Resistance: "high", Input: "background", Posted: true, Technique: "attach", Strict: true, TypeDelayMs: 12}
	if p != want {
		t.Fatalf("template = %+v\nwant       %+v", p, want)
	}
	opts, err := hostOptionsFromRequest(p)
	if err != nil || opts.Input != rdpbridge.InputBackground {
		t.Fatalf("the hub reads the ping as %v (%v), want background", opts.Input, err)
	}
}

func TestKeepAliveDue(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 9, 0, 0, 0, time.Local)
	var k keepAlive
	if _, ok, _ := k.due(t0.Add(time.Hour), false); ok {
		t.Fatal("a ping is due while keep-alive is off")
	}
	k.start(t0, 4*time.Minute, time.Hour, hubRequest{Hwnd: 9})
	if _, ok, _ := k.due(t0.Add(3*time.Minute), false); ok {
		t.Fatal("a ping is due before the interval passed")
	}
	ping, ok, _ := k.due(t0.Add(4*time.Minute), false)
	if !ok || ping.Hwnd != 9 || ping.Op != rdpbridge.ExecLinkPing {
		t.Fatalf("due after the interval = %+v %v, want the ping for window 9", ping, ok)
	}
	if _, ok, _ := k.due(t0.Add(5*time.Minute), true); ok {
		t.Fatal("a ping is due while a session is open (a command just ran)")
	}
	// A command resets the quiet time.
	k.activity(t0.Add(5*time.Minute), nil)
	if _, ok, _ := k.due(t0.Add(8*time.Minute), false); ok {
		t.Fatal("a ping is due 3m after a command")
	}
	// At the end of the period it turns itself off and says why.
	if _, ok, expired := k.due(t0.Add(time.Hour), false); ok || !expired {
		t.Fatalf("at the end of the period: ok=%v expired=%v, want off", ok, expired)
	}
	if k.enabled() {
		t.Fatal("still on after its period")
	}
	if s := k.status(t0.Add(time.Hour)); !strings.Contains(s, "keep-alive off") || !strings.Contains(s, "period ended") {
		t.Fatalf("status = %q, want it to say the period ended", s)
	}
}

func TestKeepAliveNoEnd(t *testing.T) {
	t0 := time.Now()
	var k keepAlive
	k.start(t0, time.Minute, 0, hubRequest{})
	if _, ok, expired := k.due(t0.Add(1000*time.Hour), false); !ok || expired {
		t.Fatalf("a keep-alive with no end: ok=%v expired=%v", ok, expired)
	}
	if s := k.status(t0); !strings.Contains(s, "no end") {
		t.Fatalf("status = %q, want it to say there is no end", s)
	}
}

// Commands that reached the helper set where the ping goes; one that did not
// (a wrong window) leaves it alone.
func TestKeepAliveFollowsCommands(t *testing.T) {
	t0 := time.Now()
	var k keepAlive
	k.start(t0, time.Minute, time.Hour, hubRequest{Hwnd: 1})
	k.activity(t0, &hubRequest{Hwnd: 2, Module: 4, Input: "foreground"})
	k.activity(t0, nil)
	ping, ok, _ := k.due(t0.Add(time.Minute), false)
	if !ok || ping.Hwnd != 2 || ping.Module != 4 || ping.Input != "background" {
		t.Fatalf("ping = %+v, want window 2, module 4, background", ping)
	}
}

// keepAliveHub is a hub whose keep-alive is due, with no real window behind it.
func keepAliveHub(t *testing.T) *hubServer {
	t.Helper()
	t.Setenv("GOUI_AUDIT_FILE", filepath.Join(t.TempDir(), "audit.jsonl"))
	h := &hubServer{stats: newHubStats(time.Second), reuse: time.Second}
	h.ka.start(time.Now().Add(-time.Hour), time.Minute, 0, hubRequest{Hwnd: 0x42})
	h.isLocked = func() bool { return false }
	h.inUse = func(uintptr, time.Duration) bool { return false }
	return h
}

// While this PC is locked nothing can be typed: the ping waits, without even
// looking for the session.
func TestKeepAliveTickWaitsWhileLocked(t *testing.T) {
	h := keepAliveHub(t)
	h.isLocked = func() bool { return true }
	h.locate = func(uintptr) (uintptr, uintptr, error) {
		t.Fatal("looked for the session while this PC is locked")
		return 0, 0, nil
	}
	if h.keepAliveTick(context.Background()) {
		t.Fatal("pinged while this PC is locked")
	}
	if s := h.ka.status(time.Now()); !strings.Contains(s, "waiting: this PC is locked") {
		t.Fatalf("status = %q, want it to say it waits for the lock", s)
	}
}

// A person working in the session is input the VM sees: no ping, and the next
// one is a whole interval away.
func TestKeepAliveTickSkipsWhilePersonWorks(t *testing.T) {
	h := keepAliveHub(t)
	located := 0
	h.locate = func(hwnd uintptr) (uintptr, uintptr, error) {
		located++
		if hwnd != 0x42 {
			t.Errorf("located window %#x, want the ping's 0x42", hwnd)
		}
		return 0x42, 0x43, nil
	}
	h.inUse = func(session uintptr, within time.Duration) bool { return session == 0x42 && within == time.Minute }
	if h.keepAliveTick(context.Background()) {
		t.Fatal("pinged while the person works in the session")
	}
	if located != 1 {
		t.Fatalf("located the session %d times, want once (no connect)", located)
	}
	if _, ok, _ := h.ka.due(time.Now(), false); !ok {
		t.Fatal("the ping stopped being due while waiting for the person's input to become idle")
	}
	if s := h.ka.status(time.Now()); !strings.Contains(s, "waiting: the remote session is in front") {
		t.Fatalf("status = %q, want it to say the person is active", s)
	}
}

// A ping that cannot reach the helper is recorded and shown; it is not counted
// as a command.
func TestKeepAliveTickRecordsFailure(t *testing.T) {
	h := keepAliveHub(t)
	h.locate = func(uintptr) (uintptr, uintptr, error) { return 0, 0, errors.New("no remote desktop session window") }
	if !h.keepAliveTick(context.Background()) {
		t.Fatal("no ping was sent")
	}
	s := h.ka.status(time.Now())
	if !strings.Contains(s, "FAILED: no remote desktop session window") || !strings.Contains(s, "1 ping, 1 failed") {
		t.Fatalf("status = %q, want the failure", s)
	}
	if strings.Contains(h.stats.String(), "1 command") {
		t.Fatalf("the keep-alive ping was counted as a command: %s", h.stats.String())
	}
	// The failed ping was activity too: the next one is an interval away.
	if _, ok, _ := h.ka.due(time.Now(), false); ok {
		t.Fatal("another ping is due right after one failed")
	}
}

func TestKeepAliveRequest(t *testing.T) {
	h := &hubServer{}
	if rep := h.keepAliveRequest(hubRequest{KeepAlive: "status"}); !rep.OK || rep.Status != "keep-alive off" {
		t.Fatalf("status of a new hub = %+v", rep)
	}
	if rep := h.keepAliveRequest(hubRequest{KeepAlive: "on", EveryMs: 1000}); rep.OK || !strings.Contains(rep.Err, "interval") {
		t.Fatalf("a 1s interval = %+v, want a refusal", rep)
	}
	rep := h.keepAliveRequest(hubRequest{KeepAlive: "on", EveryMs: (4 * time.Minute).Milliseconds(), ForMs: (8 * time.Hour).Milliseconds(), Hwnd: 5})
	if !rep.OK || !strings.Contains(rep.Status, "keep-alive on: a ping after 4m0s") || !strings.Contains(rep.Status, "8h0m0s left") {
		t.Fatalf("on = %+v", rep)
	}
	if rep := h.keepAliveRequest(hubRequest{KeepAlive: "off"}); !rep.OK || rep.Status != "keep-alive off (turned off)" {
		t.Fatalf("off = %+v", rep)
	}
	if rep := h.keepAliveRequest(hubRequest{KeepAlive: "sideways"}); rep.OK {
		t.Fatalf("an unknown action was accepted: %+v", rep)
	}
}

// A bad -keep-alive does not stop the hub (it is often started by itself, from
// a .env nobody watches): keep-alive stays off.
func TestKeepAliveFromFlags(t *testing.T) {
	h := &hubServer{}
	h.startKeepAliveFromFlags(time.Second, time.Hour)
	if h.keepEvery != 0 {
		t.Fatal("a 1s interval configured automatic keep-alive")
	}
	h.startKeepAliveFromFlags(0, time.Hour)
	if h.keepEvery != 0 {
		t.Fatal("-keep-alive 0 configured it")
	}
	h.startKeepAliveFromFlags(5*time.Minute, time.Hour)
	if h.keepEvery != 5*time.Minute || h.keepFor != time.Hour || h.ka.enabled() {
		t.Fatalf("automatic config = %v/%v, enabled=%v", h.keepEvery, h.keepFor, h.ka.enabled())
	}
	req := hubRequest{Hwnd: 7}
	if !h.ka.autoStart(time.Now(), h.keepEvery, h.keepFor, req) || !h.ka.enabled() {
		t.Fatal("successful helper connection did not start automatic keep-alive")
	}
	ping, _, _ := h.ka.due(time.Now().Add(5*time.Minute), false)
	if ping.Hwnd != 7 || ping.Input != "background" {
		t.Fatalf("ping from the automatic config = %+v", ping)
	}
}

func TestKeepAliveManualOffSuppressesAutomaticRestart(t *testing.T) {
	t0 := time.Now()
	var k keepAlive
	req := hubRequest{Hwnd: 7}
	if !k.autoStart(t0, 5*time.Minute, 0, req) {
		t.Fatal("first helper connection did not start automatic keep-alive")
	}
	k.stop("turned off")
	if k.autoStart(t0.Add(time.Minute), 5*time.Minute, 0, req) || k.enabled() {
		t.Fatal("manual off was overridden by a later helper connection")
	}
	k.start(t0.Add(time.Minute), time.Minute, 0, req)
	if !k.enabled() {
		t.Fatal("manual on did not override the previous off")
	}
}
