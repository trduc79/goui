package rdpbridge

import (
	"context"
	"errors"
	"time"
)

// A task that drives windows (SetWindowOps) is not started while a person is
// using the session: the helper holds it until the session has been quiet, or
// gives up. It never starts after giving up, so it gives up before the host
// stops waiting: the host says how long it may hold (Exec.Hold), and a host
// that does not say gets a short limit.

// ErrSessionNotStarted is a task given up because a person kept using the
// remote session.
var ErrSessionNotStarted = errors.New("the remote session is in use; the task was not started")

// ErrPersonTookOver stops a running task before its next input step.
var ErrPersonTookOver = errors.New("stopped: a person started using the remote session")

const (
	// holdUnstated is the longest hold when the host did not say (an older
	// host, or the disk queue): well inside the host's default timeout.
	holdUnstated = time.Minute
	// holdLongest is the longest hold without a task timeout.
	holdLongest = 10 * time.Minute
	// holdMargin is what the host keeps of its own timeout for the send and
	// for the answer to come back.
	holdMargin = 30 * time.Second
	holdPoll   = 250 * time.Millisecond
)

// PersonGate keeps window-driving tasks out of a person's way.
type PersonGate struct {
	// Presence says whether a person is there.
	Presence *Presence
	// Watch, when set, runs as a task starts and lets it stop before an input
	// step once a person has used the session after since. It returns what ends
	// the watch.
	Watch func(since time.Time) (stop func())

	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

func (g *PersonGate) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *PersonGate) pause(ctx context.Context) error {
	if g.sleep != nil {
		return g.sleep(ctx, holdPoll)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(holdPoll):
		return nil
	}
}

type holdKey struct{}

// withHostHold says until when the host allows a task to be held.
func withHostHold(ctx context.Context, until time.Time) context.Context {
	return context.WithValue(ctx, holdKey{}, until)
}

// giveUpAt is when a task that cannot start yet is given up.
func (g *PersonGate) giveUpAt(ctx context.Context, taskTimeout time.Duration) time.Time {
	limit := taskTimeout
	if limit <= 0 {
		limit = holdLongest
	}
	now := g.clock()
	host, stated := ctx.Value(holdKey{}).(time.Time)
	if !stated {
		return now.Add(min(limit, holdUnstated))
	}
	if t := now.Add(limit); t.Before(host) {
		return t
	}
	return host
}

// wait returns when no person is using the session. After until it gives up. A
// cancelled context (the session ended) returns its error: nothing may start.
func (g *PersonGate) wait(ctx context.Context, op uint8, until time.Time) error {
	logged := false
	for g.Presence.InUse() {
		if !g.clock().Before(until) {
			Logf("helper: op %#x not started: the session stayed in use", op)
			return ErrSessionNotStarted
		}
		if !logged {
			Logf("helper: op %#x is held: a person is using the session", op)
			logged = true
		}
		if err := g.pause(ctx); err != nil {
			return err
		}
	}
	if logged {
		Logf("helper: the session is quiet; starting op %#x", op)
	}
	return ctx.Err()
}

// hostHold is what a host puts in Exec.Hold: the whole seconds the helper may
// hold the task, plus one; 0 when ctx has no deadline.
func hostHold(ctx context.Context, now time.Time) uint32 {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	left := max(deadline.Sub(now)-holdMargin, 0)
	return uint32(left/time.Second) + 1
}
