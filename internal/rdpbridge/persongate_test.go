package rdpbridge

import (
	"context"
	"errors"
	"testing"
	"time"
)

// personRig is a session with a fake clock: a person types until typedUntil.
type personRig struct {
	now        time.Time
	last       time.Time
	typedUntil time.Time
	gate       *PersonGate
}

func newPersonRig(typing time.Duration) *personRig {
	r := &personRig{now: time.Unix(1000, 0)}
	r.typedUntil = r.now.Add(typing)
	p := NewPresence(5*time.Second, func() time.Duration { return r.now.Sub(r.last) })
	p.now = func() time.Time { return r.now }
	r.gate = &PersonGate{Presence: p, now: p.now, sleep: func(ctx context.Context, d time.Duration) error {
		r.run(d)
		return ctx.Err()
	}}
	r.run(time.Second)
	return r
}

func (r *personRig) run(d time.Duration) {
	for end := r.now.Add(d); r.now.Before(end); {
		r.now = r.now.Add(presencePoll)
		if r.now.Before(r.typedUntil) {
			r.last = r.now
		}
		r.gate.Presence.sample()
	}
}

func windowExec(r *personRig) (*Executor, *int) {
	ran := new(int)
	e := NewExecutor()
	e.SetWindowOps(DrivesWindows)
	e.SetPersonGate(r.gate)
	fn := func(context.Context, string) ([]byte, error) { *ran++; return nil, nil }
	e.Register(ExecAppAct, fn)
	e.Register(ExecCmd, fn)
	return e, ran
}

func TestWindowOpWaitsForThePerson(t *testing.T) {
	// Quiet soon enough: held, then run once.
	r := newPersonRig(10 * time.Second)
	e, ran := windowExec(r)
	start := r.now
	if _, err := e.Call(context.Background(), ExecAppAct, ""); err != nil || *ran != 1 {
		t.Fatalf("err %v, ran %d", err, *ran)
	}
	if held := r.now.Sub(start); held < 10*time.Second {
		t.Errorf("held only %v", held)
	}

	// A shell is not delayed.
	r = newPersonRig(time.Hour)
	e, ran = windowExec(r)
	start = r.now
	if _, err := e.Call(context.Background(), ExecCmd, ""); err != nil || *ran != 1 || r.now != start {
		t.Fatalf("shell: err %v, ran %d", err, *ran)
	}

	// Never quiet: given up, not run, and the same id is not run later.
	h := newHelperState(e)
	ctx := withHostHold(context.Background(), r.now.Add(20*time.Second))
	start = r.now
	*ran = 0
	first := h.handle(ctx, Exec{ID: 1, Op: ExecAppAct})
	if held := r.now.Sub(start); held < 20*time.Second || held > 21*time.Second {
		t.Errorf("held %v, want the host's 20 s", held)
	}
	r.typedUntil = r.now
	r.run(10 * time.Second)
	if again := h.handle(context.Background(), Exec{ID: 1, Op: ExecAppAct}); string(again) != string(first) || *ran != 0 {
		t.Fatalf("given-up task ran %d times", *ran)
	}

	// The session ends while held: nothing starts.
	r = newPersonRig(time.Hour)
	e, ran = windowExec(r)
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.Call(cctx, ExecAppAct, ""); !errors.Is(err, context.Canceled) || *ran != 0 {
		t.Fatalf("err %v, ran %d", err, *ran)
	}
}

func TestPersonGateOffAndLimits(t *testing.T) {
	r := newPersonRig(time.Hour)
	ctx := context.Background()
	if d := r.gate.giveUpAt(ctx, 2*time.Minute).Sub(r.now); d != holdUnstated {
		t.Errorf("unstated hold %v", d)
	}
	if d := r.gate.giveUpAt(withHostHold(ctx, r.now.Add(time.Hour)), 2*time.Minute).Sub(r.now); d != 2*time.Minute {
		t.Errorf("hold past the task timeout: %v", d)
	}
	r.gate.Presence = NewPresence(0, nil) // -focus-idle 0
	e, ran := windowExec(r)
	if _, err := e.Call(ctx, ExecAppAct, ""); err != nil || *ran != 1 {
		t.Fatalf("off: err %v, ran %d", err, *ran)
	}
}

// A person who starts while a task runs is seen by its watch.
func TestPersonGateWatch(t *testing.T) {
	r := newPersonRig(0)
	var since time.Time
	stopped := false
	r.gate.Watch = func(s time.Time) func() { since = s; return func() { stopped = true } }
	e, _ := windowExec(r)
	e.Register(ExecAppAct, func(context.Context, string) ([]byte, error) {
		if r.gate.Presence.UsedSince(since) {
			t.Error("seen before anyone typed")
		}
		r.typedUntil = r.now.Add(time.Second)
		r.run(2 * time.Second)
		if !r.gate.Presence.UsedSince(since) {
			t.Error("the person was not seen")
		}
		return nil, nil
	})
	if _, err := e.Call(context.Background(), ExecAppAct, ""); err != nil || !stopped {
		t.Fatalf("err %v, watch ended %v", err, stopped)
	}
}

func TestExecHold(t *testing.T) {
	for _, in := range []Exec{{ID: 7, Op: ExecCmd, Arg: "dir", Hold: 151}, {ID: 8, Op: ExecAppAct, Arg: "x"}} {
		got, err := DecodeExec(in.Encode())
		if err != nil || got != in {
			t.Errorf("got %+v, %v; want %+v", got, err, in)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if h := hostHold(ctx, time.Now()); h < 149 || h > 151 {
		t.Errorf("hold %d", h)
	}
	if h := hostHold(context.Background(), time.Now()); h != 0 {
		t.Errorf("no deadline: %d", h)
	}
}
