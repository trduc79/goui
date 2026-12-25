package rdpbridge

import (
	"context"
	"errors"
	"time"
)

// Gates on every posted (background) piece, plan section 13.8. Posted keys
// reach the session without the local keyboard, but the remote desktop client
// may still mix in what the local keyboard does: a held modifier, or keys the
// user types into a session that is in front. The gates pause background input
// while either could happen. A refused line is retried by the link; the next
// line's leading Enter discards anything typed before the refusal.

// ErrModifierHeld is returned when Shift, Ctrl, Alt or a Windows key is held on
// the local keyboard: a posted key could be combined with it. The line is
// refused and retried once the key is released.
var ErrModifierHeld = errors.New("rdpbridge: a modifier key (Shift, Ctrl, Alt or Windows) is held on the local keyboard; " +
	"background input waits until it is released")

// ErrLocalInputActive is returned when the session is in front and the local
// keyboard or mouse is in use: posted keys would interleave with what the user
// types into the session. The line is refused and retried.
var ErrLocalInputActive = errors.New("rdpbridge: the session is in front and the local keyboard or mouse is in use; " +
	"background input waits until they have been idle for 2 s")

const (
	// modifierWait is how long a piece waits for held modifiers to be released
	// before the line is refused.
	modifierWait = 2 * time.Second
	// inFrontQuiet is how long the local keyboard and mouse must have been idle
	// before keys are posted into a session that is in front.
	inFrontQuiet = 2 * time.Second
	// inFrontWait is how long a piece waits for that quiet before the line is
	// refused.
	inFrontWait = 10 * time.Second
)

// waitLocalQuiet waits until idle reports at least quiet without local input,
// polling every poll, and returns ErrLocalInputActive if that has not happened
// within timeout. idle is w32.IdleTime outside tests; it reports 0 when it
// cannot read the time, which counts as input.
func waitLocalQuiet(ctx context.Context, idle func() time.Duration, quiet, timeout, poll time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if idle() >= quiet {
			return nil
		}
		if !time.Now().Before(deadline) {
			return ErrLocalInputActive
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

// refusedForNow reports whether err refuses a line only for now: nothing is
// wrong with the link, so it sends the frame again instead of failing the
// session.
func refusedForNow(err error) bool {
	for _, e := range []error{ErrBillboardNotVisible, ErrBillboardNotFocused, ErrBillboardBusy, ErrModifierHeld, ErrLocalInputActive, ErrSessionInUse} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}
