package rdpbridge

import (
	"slices"
	"testing"
	"time"
)

// dockClock drives a dockMachine with a fake clock.
type dockClock struct {
	m   *dockMachine
	now time.Time
	in  dockInputs
}

func newDockClock() *dockClock {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	return &dockClock{m: newDockMachine(DefaultDockConfig(), now), now: now, in: dockInputs{CanWake: true}}
}

// run ticks for d and returns the actions taken.
func (c *dockClock) run(d time.Duration) (got []dockAction) {
	for end := c.now.Add(d); c.now.Before(end); {
		c.now = c.now.Add(100 * time.Millisecond)
		if a := c.m.Tick(c.now, c.in); a != dockNone {
			got = append(got, a)
		}
	}
	return got
}

func (c *dockClock) docked(t *testing.T) {
	t.Helper()
	c.m.HostCanWake(true)
	if got := c.run(12 * time.Second); !slices.Equal(got, []dockAction{dockLeave, dockHide}) {
		t.Fatalf("docking took %v", got)
	}
}

func TestDockNeedsAHostThatCanWake(t *testing.T) {
	c := newDockClock()
	if got := c.run(time.Hour); got != nil {
		t.Fatalf("docked without a host that can wake: %v", got)
	}
	c.m.HostCanWake(true)
	if got := c.run(time.Second); !slices.Equal(got, []dockAction{dockLeave}) {
		t.Fatalf("got %v", got)
	}
}

func TestDockTiming(t *testing.T) {
	c := newDockClock()
	c.m.HostCanWake(true)
	c.m.SessionStarted(c.now, false)
	if got := c.run(time.Minute); got != nil {
		t.Fatalf("docked during a session: %v", got)
	}
	c.m.SessionEnded(c.now)
	if got := c.run(7 * time.Second); got != nil {
		t.Fatalf("docked before the quiet time: %v", got)
	}
	if got := c.run(1200 * time.Millisecond); !slices.Equal(got, []dockAction{dockLeave}) || c.m.tabState(false) != TabLeaving {
		t.Fatalf("got %v, tab %v", got, c.m.tabState(false))
	}
	if got := c.run(time.Second); got != nil {
		t.Fatalf("docked before 1.5 s of red: %v", got)
	}
	if got := c.run(time.Second); !slices.Equal(got, []dockAction{dockHide}) {
		t.Fatalf("got %v", got)
	}
	if c.m.tabState(false) != TabDocked || c.m.tabState(true) != TabBusy {
		t.Fatalf("tab %v / %v", c.m.tabState(false), c.m.tabState(true))
	}
}

// Anything typed or clicked, a wake, a session, a task or a half-typed line
// while the code is red cancels docking.
func TestDockCancelledWhileLeaving(t *testing.T) {
	cases := map[string]struct {
		do   func(c *dockClock) dockAction
		want dockAction
	}{
		"a key or click": {func(c *dockClock) dockAction { return c.m.Input(c.now) }, dockStay},
		"a wake":         {func(c *dockClock) dockAction { return c.m.Wake(c.now, false) }, dockShow},
		"a session":      {func(c *dockClock) dockAction { return c.m.SessionStarted(c.now, false) }, dockStay},
		"a task":         {func(c *dockClock) dockAction { c.in.Busy = true; return c.m.Tick(c.now, c.in) }, dockStay},
		"a half line":    {func(c *dockClock) dockAction { c.in.Partial = true; return c.m.Tick(c.now, c.in) }, dockStay},
	}
	for name, tc := range cases {
		c := newDockClock()
		c.m.HostCanWake(true)
		c.run(8500 * time.Millisecond)
		if got := tc.do(c); got != tc.want || c.m.state != dockShown {
			t.Errorf("%s: action %v state %v, want %v and shown", name, got, c.m.state, tc.want)
		}
		if got := c.run(time.Second); got != nil {
			t.Errorf("%s: then %v", name, got)
		}
	}
}

func TestDockWakeHoldsTheBoard(t *testing.T) {
	c := newDockClock()
	c.docked(t)
	if a := c.m.Wake(c.now, false); a != dockShow {
		t.Fatalf("wake: %v", a)
	}
	if got := c.run(19 * time.Second); got != nil {
		t.Fatalf("left before the knock had its time: %v", got)
	}
	if got := c.run(5 * time.Second); !slices.Equal(got, []dockAction{dockLeave, dockHide}) {
		t.Fatalf("got %v", got)
	}
	// Woken once: no trial limit any more.
	if got := c.run(time.Hour); got != nil || c.m.state != dockDocked {
		t.Fatalf("a helper that was woken left the dock by itself: %v", got)
	}
}

// A wake, or a session, while a person is using the session is held and acted
// on once, when they are done.
func TestDockHoldsAWakeWhileInUse(t *testing.T) {
	c := newDockClock()
	c.docked(t)
	c.in.InUse = true
	if a := c.m.Wake(c.now, true); a != dockNone {
		t.Fatalf("a wake while in use: %v", a)
	}
	if got := c.run(time.Hour); got != nil || c.m.state != dockDocked {
		t.Fatalf("the board moved while the session was in use: %v", got)
	}
	c.in.InUse = false
	if got := c.run(time.Second); !slices.Equal(got, []dockAction{dockShow}) {
		t.Fatalf("after the person was done: %v", got)
	}
}

func TestDockNeverWokenStaysShown(t *testing.T) {
	c := newDockClock()
	c.docked(t)
	c.in.InUse = true
	if got := c.run(2 * DefaultDockConfig().Trial); got != nil {
		t.Fatalf("revealed over a person's work: %v", got)
	}
	c.in.InUse = false
	if got := c.run(time.Second); !slices.Equal(got, []dockAction{dockReveal}) {
		t.Fatalf("got %v", got)
	}
	if got := c.run(time.Hour); got != nil || c.m.state != dockShown {
		t.Fatalf("docked again after the trial: %v", got)
	}
}

func TestDockNeedsRegisteredWakeKeys(t *testing.T) {
	c := newDockClock()
	c.in.CanWake = false
	c.m.HostCanWake(true)
	if got := c.run(time.Hour); got != nil {
		t.Fatalf("docked with no way to wake: %v", got)
	}
}

func TestPartialExpired(t *testing.T) {
	now := time.Now()
	if partialExpired(now, now.Add(19*time.Second), 20*time.Second) || !partialExpired(now, now.Add(20*time.Second), 20*time.Second) {
		t.Error("a half-typed line must last 20 s")
	}
	if partialExpired(now, now.Add(time.Hour), 0) {
		t.Error("with no limit a line is kept")
	}
}
