package rdpbridge

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// dockedRig is a helper whose billboard can be off the screen: while it is,
// what the host types goes nowhere and the screen is blank. The helper's frame
// gate brings it back, unless a person is using the session.
type dockedRig struct {
	mu     sync.Mutex
	hidden bool
	inUse  bool
	lost   atomic.Int32 // frames that met a hidden board
}

func (r *dockedRig) set(hidden, inUse bool) {
	r.mu.Lock()
	r.hidden, r.inUse = hidden, inUse
	r.mu.Unlock()
}

func (r *dockedRig) state() (hidden, inUse bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hidden, r.inUse
}

func (r *dockedRig) beforeFrame(ctx context.Context) (bool, error) {
	revealed := false
	for {
		r.mu.Lock()
		if !r.hidden || !r.inUse {
			revealed, r.hidden = r.hidden, false
			r.mu.Unlock()
			return revealed, nil
		}
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// blankable loses what is written while the board is hidden.
type blankable struct {
	Transport
	r *dockedRig
}

func (b blankable) WriteFrame(ctx context.Context, f []byte) error {
	if hidden, _ := b.r.state(); hidden {
		b.r.lost.Add(1)
		return nil
	}
	return b.Transport.WriteFrame(ctx, f)
}

// TestDockedMidTask: the board docks while a command runs. Stdin reaches it
// because the host wakes it first, outside the send clock; the result waits
// while a person is using the session and then arrives; the command runs once.
func TestDockedMidTask(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a, b, closeFn := NewLoopback(FaultConfig{})
	defer closeFn()
	rig := &dockedRig{}
	hostLink := NewLink(blankable{a, rig}, LinkOptions{BatchWait: 100 * time.Millisecond})
	// The helper's writes go through its gate; a hidden screen would lose them.
	helperLink := NewLink(&gatedTransport{Transport: blankable{b, rig}, gate: rig}, LinkOptions{BatchWait: 100 * time.Millisecond})
	defer hostLink.Close()
	defer helperLink.Close()

	var runs atomic.Int32
	started, got := make(chan struct{}, 1), make(chan string, 1)
	release := make(chan struct{})
	exec := NewExecutor()
	const op = ExecPSStream
	exec.RegisterStream(op, func(ctx context.Context, arg string, stdin <-chan string) ([]byte, error) {
		runs.Add(1)
		started <- struct{}{}
		var all string
		for line := range stdin {
			all += line
		}
		got <- all
		<-release
		return []byte("done:" + all), nil
	})
	held := make(chan struct{})
	exec.beforeReply = func(ctx context.Context) {
		for first := true; ; first = false {
			if hidden, inUse := rig.state(); !hidden || !inUse {
				return
			}
			if first {
				close(held)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	go func() {
		pipe := NewMessagePipe(helperLink, 200)
		if _, err := HelperHandshake(ctx, pipe, Hello{Ver: 1}); err != nil {
			t.Error(err)
			return
		}
		_ = HelperServe(ctx, pipe, exec)
	}()
	sess, err := HostConnect(ctx, NewMessagePipe(hostLink, 200), nil)
	if err != nil {
		t.Fatal(err)
	}
	var wakes atomic.Int32
	sess.SendTimeout = 2 * time.Second
	// The wake takes longer than the send clock allows: it must not count.
	sess.prepare = func(ctx context.Context) error {
		if hidden, _ := rig.state(); hidden {
			wakes.Add(1)
			time.Sleep(sess.SendTimeout + 200*time.Millisecond)
			rig.set(false, false)
		}
		return nil
	}

	id := make(chan uint32, 1)
	done := make(chan Result, 1)
	rig.set(true, false) // docked before the command: it must be woken first
	go func() {
		r, err := sess.CallWithInputStream(ctx, op, "", nil, func(n uint32) { id <- n })
		if err != nil {
			t.Error(err)
		}
		done <- r
	}()
	n := <-id
	<-started
	rig.set(true, false) // docks while the command waits for its stdin
	if err := sess.SendInput(ctx, n, "x"); err != nil {
		t.Fatal(err)
	}
	rig.set(true, false)
	if err := sess.SendInputEOF(ctx, n); err != nil {
		t.Fatal(err)
	}
	if s := <-got; s != "x" {
		t.Fatalf("stdin = %q", s)
	}
	// Docked again with a person there before the result: it is held.
	rig.set(true, true)
	close(release)
	select {
	case <-held:
	case r := <-done:
		t.Fatalf("delivered over the person's work: %+v", r)
	}
	select {
	case r := <-done:
		t.Fatalf("delivered over the person's work: %+v", r)
	case <-time.After(500 * time.Millisecond):
	}
	rig.set(true, false)
	r := <-done
	if !r.OK || string(r.Data) != "done:x" || runs.Load() != 1 {
		t.Fatalf("result %+v, ran %d times", r, runs.Load())
	}
	if wakes.Load() < 3 || rig.lost.Load() != 0 {
		t.Errorf("wakes %d, frames lost on a hidden board %d", wakes.Load(), rig.lost.Load())
	}
}

// A frame for a docked board comes back without the focus; over a person's work
// it waits.
func TestDockMidSession(t *testing.T) {
	c := newDockClock()
	c.m.HostCanWake(true)
	c.m.SessionStarted(c.now, false)
	if got := c.run(time.Minute); got != nil {
		t.Fatalf("docked in a session with nothing running: %v", got)
	}
	c.in.Running = true
	if got := c.run(4900 * time.Millisecond); got != nil {
		t.Fatalf("docked before the ack had its time: %v", got)
	}
	if got := c.run(3 * time.Second); len(got) != 2 || got[0] != dockLeave || got[1] != dockHide {
		t.Fatalf("got %v", got)
	}
	if s := c.m.tabState(false); s != TabDockedSession {
		t.Fatalf("tab says %v", s)
	}
	if a := c.m.Frame(c.now, true); a != dockNone || c.m.state != dockDocked {
		t.Fatalf("a frame over a person's work: %v", a)
	}
	if a := c.m.Frame(c.now, false); a != dockReveal {
		t.Fatalf("a frame: %v", a)
	}
	// Task done: the board stays.
	c.in.Running = false
	if got := c.run(time.Hour); got != nil {
		t.Fatalf("docked in a session after the task: %v", got)
	}
}

func TestDockMidSessionLimits(t *testing.T) {
	// An older host cannot wake: never docks in its session.
	c := newDockClock()
	c.m.HostCanWake(true)
	c.m.HostCanWake(false)
	c.m.SessionStarted(c.now, false)
	c.in.Running = true
	if got := c.run(time.Minute); got != nil {
		t.Fatalf("docked in an older host's session: %v", got)
	}
	// A task driving windows with the board focused: hiding would move the focus.
	c.m.HostCanWake(true)
	c.in.Busy, c.in.Focused = true, true
	if got := c.run(time.Minute); got != nil {
		t.Fatalf("took the focus from a task: %v", got)
	}
	c.in.Focused = false
	c.run(10 * time.Second)
	if c.m.state != dockDocked || c.m.tabState(true) != TabBusy {
		t.Fatalf("state %v, tab %v", c.m.state, c.m.tabState(true))
	}
}

// A send on an open session wakes a board docked during a task, leaves a busy
// helper alone, and reports one that has left the session.
func TestPrepareSend(t *testing.T) {
	for _, c := range []struct {
		state TabState
		board bool
		sent  int
		err   error
	}{
		{TabShown, true, 0, nil},
		{TabDockedSession, false, 1, nil},
		{TabDocked, false, 0, ErrHelperLeft},
		{TabBusy, false, 0, ErrBillboardBusy},
	} {
		r := newWakeRig(wakeRig{state: c.state, board: c.board, wakesOn: 1})
		err := prepareSend(context.Background(), r.io(), true)
		if err != c.err || len(r.sent) != c.sent {
			t.Errorf("%v: err %v, sent %v", c.state, err, r.sent)
		}
	}
}
