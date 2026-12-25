package rdpbridge

import (
	"testing"
	"time"
)

// idleClock is a session with a fake clock: touch is any input it counts.
type idleClock struct {
	p          *Presence
	now, input time.Time
}

func newIdleClock(quiet time.Duration) *idleClock {
	c := &idleClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	c.input = c.now.Add(-time.Hour)
	c.p = NewPresence(quiet, func() time.Duration { return c.now.Sub(c.input) })
	c.p.now = func() time.Time { return c.now }
	c.p.sample()
	return c
}

func (c *idleClock) run(d time.Duration) {
	for end := c.now.Add(d); c.now.Before(end); {
		c.now = c.now.Add(presencePoll)
		c.p.sample()
	}
}

func (c *idleClock) touch() { c.input = c.now }

func TestPresenceSeesAPerson(t *testing.T) {
	c := newIdleClock(5 * time.Second)
	c.run(time.Second)
	if c.p.InUse() {
		t.Fatal("in use with no input")
	}
	start := c.now
	c.touch()
	c.run(time.Second)
	if !c.p.InUse() || !c.p.UsedSince(start.Add(-time.Second)) {
		t.Fatal("a person's input was not seen")
	}
	c.run(5 * time.Second)
	if c.p.InUse() {
		t.Fatal("still in use after the quiet time")
	}
}

// The host's typing, clicking and wake keys, and goui's own injected input, are
// input too and must not count as a person.
func TestPresenceKnowsTheHostsInput(t *testing.T) {
	c := newIdleClock(5 * time.Second)
	for range 20 { // typed characters reach the board just after the input time
		c.touch()
		c.run(50 * time.Millisecond)
		c.p.Heard()
	}
	c.run(time.Second)
	// A click: its mouse move is counted before the click arrives.
	c.touch()
	c.run(300 * time.Millisecond)
	c.p.Heard()
	c.run(time.Second)
	for range 10 {
		c.touch()
		c.p.Injected()
		c.run(200 * time.Millisecond)
	}
	c.run(time.Second)
	if c.p.InUse() {
		t.Fatal("the host's own input was taken for a person")
	}
	// A person between goui's own injections is still seen.
	c.p.Injected()
	c.run(300 * time.Millisecond)
	c.touch()
	c.run(time.Second)
	if !c.p.InUse() {
		t.Fatal("a person 300 ms after an injection was not seen")
	}
}

func TestPresenceOff(t *testing.T) {
	c := newIdleClock(0)
	c.touch()
	c.run(time.Second)
	if c.p.InUse() || (*Presence)(nil).InUse() {
		t.Fatal("-focus-idle 0 must never report a person")
	}
}
