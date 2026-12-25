package rdpbridge

import (
	"context"
	"errors"
	"fmt"
	"image"
	"time"
)

// The host's side of docking: before it knocks it looks for the helper's tab
// and, where one is found, wakes the billboard. This file decides what to do;
// the sends are behind wakeIO, so tests drive it without a session.

// ErrSessionInUse is returned while a person is using the remote session and
// the command's time ran out, or the caller would not wait.
var ErrSessionInUse = errors.New("rdpbridge: the remote session is in use; nothing was typed")

// ErrHelperLeft is returned when a docked helper's tab shows that it is no
// longer in the session: the command has not been sent.
var ErrHelperLeft = errors.New("rdpbridge: the helper has left the session and docked")

// ErrWakeFailed is returned when a docked helper did not show its billboard.
var ErrWakeFailed = errors.New("rdpbridge: the docked helper did not show its billboard; click the goui helper tab in the remote session and try again")

const (
	// wakeSearch is how long the host looks for a tab when it sees no billboard.
	wakeSearch = 5 * time.Second
	// wakeWait is how long one wake attempt may take to show the board: a slow
	// link has answered a ping after tens of seconds.
	wakeWait = 10 * time.Second
	// wakeCodeWait and wakeHelloWait are the connect's first waits after a wake.
	wakeCodeWait  = 30 * time.Second
	wakeHelloWait = 30 * time.Second
	wakePoll      = 100 * time.Millisecond
	// The host looks again after a person's use with a growing pause.
	inUseBackoffMin = time.Second
	inUseBackoffMax = 8 * time.Second
)

// wakeView is one look at the session.
type wakeView struct {
	Board bool // the billboard's code is on screen
	Tab   *TabStatus
	Box   image.Rectangle // the tab's outline
}

// wakeIO is what the wake needs from the host.
type wakeIO struct {
	look    func() wakeView
	inFront func() bool // the session is the foreground window
	// keys posts the wake keys with the focus technique, and click posts a
	// click on the tab the same way: both leave the session behind.
	keys  func(ctx context.Context, keys []uint16) error
	click func(ctx context.Context, box image.Rectangle) error
	// press clicks the tab with the real mouse.
	press func(ctx context.Context, box image.Rectangle) error
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

// wakeHelper looks for a docking helper's tab and wakes it. posted is a
// background connection; skipInUse fails at once, without waiting, while a
// person uses the session. woke reports that the board had to be brought back,
// so the connect should be patient. Without a tab it does nothing.
//
// Keys and posted clicks are only used with the session behind, where they are
// known to arrive; with the session in front, or for a foreground connection,
// the tab is clicked for real. Nothing is sent unless the tab was seen in the
// look just before, and nothing while it says the session is in use.
func wakeHelper(ctx context.Context, io wakeIO, posted, skipInUse bool) (woke bool, err error) {
	v := io.look()
	// A helper that is not docking has no tab: do not search long for one.
	for end := io.now().Add(wakeSearch); v.Tab == nil && !v.Board && io.now().Before(end); {
		if err := io.sleep(ctx, wakePoll); err != nil {
			return false, err
		}
		v = io.look()
	}
	// Keys, keys again, then clicks. A real click needs no second way.
	attempt := 0
	for attempt < 4 {
		if v.Tab == nil {
			break // not seen: send nothing
		}
		if v.Tab.InUse {
			if skipInUse {
				return woke, ErrSessionInUse
			}
			if v, err = waitFree(ctx, io); err != nil {
				return woke, err
			}
			continue
		}
		if v.Tab.State == TabBusy {
			for end := io.now().Add(busyWait); v.Tab != nil && v.Tab.State == TabBusy; {
				if !io.now().Before(end) {
					return woke, ErrBillboardBusy
				}
				if err := io.sleep(ctx, time.Second); err != nil {
					return woke, err
				}
				v = io.look()
			}
			continue
		}
		if v.Tab.State == TabShown && v.Board {
			// On screen, but perhaps about to leave: the keys hold it for the knock.
			if !woke && posted && !io.inFront() {
				if err := io.keys(ctx, v.Tab.Keys); err != nil {
					Logf("host: wake keys to a shown helper: %v", err)
				}
			}
			return woke, nil
		}
		if !woke {
			Logf("host: the helper's billboard is %s; waking it", v.Tab.State)
			woke = true
		}
		var send string
		switch {
		case !posted || io.inFront():
			send, err = "a click on the tab", io.press(ctx, v.Box)
		case attempt < 2:
			send, err = "the wake keys", io.keys(ctx, v.Tab.Keys)
		default:
			send, err = "a posted click on the tab", io.click(ctx, v.Box)
		}
		attempt++
		if err != nil && !errors.Is(err, ErrWakeTookFront) {
			if ctx.Err() != nil {
				return true, ctx.Err()
			}
			Logf("host: wake: %s: %v", send, err)
		} else {
			Logf("host: wake: sent %s (attempt %d)", send, attempt)
		}
		for end := io.now().Add(wakeWait); io.now().Before(end); {
			if v = io.look(); awake(v) {
				return true, nil
			}
			if v.Tab != nil && v.Tab.InUse {
				break
			}
			if err := io.sleep(ctx, wakePoll); err != nil {
				return true, err
			}
		}
		v = io.look()
		if awake(v) {
			return woke, nil
		}
	}
	if !woke {
		return false, nil
	}
	return true, fmt.Errorf("%w (%w)", ErrWakeFailed, ErrBillboardNotVisible)
}

// waitFree waits, looking less and less often, until the tab no longer says
// the session is in use. When the command's time runs out it answers
// ErrSessionInUse.
func waitFree(ctx context.Context, io wakeIO) (wakeView, error) {
	Logf("host: the remote session is in use; waiting before anything is sent")
	pause := inUseBackoffMin
	for {
		if err := io.sleep(ctx, pause); err != nil {
			return wakeView{}, ErrSessionInUse
		}
		if v := io.look(); v.Tab == nil || !v.Tab.InUse {
			return v, nil
		}
		pause = min(2*pause, inUseBackoffMax)
	}
}

// awake reports that the board is back: on screen, and the tab (when it can be
// read) no longer says otherwise.
func awake(v wakeView) bool {
	return v.Board && (v.Tab == nil || v.Tab.State == TabShown)
}

// prepareSend runs before something is sent on a session already open, and
// before its send clock starts: it waits while a person is using the remote
// session, wakes a billboard that docked during a task, and reports a helper
// that has left the session.
func prepareSend(ctx context.Context, io wakeIO, posted bool) error {
	v := io.look()
	if v.Tab == nil {
		return nil // no tab to go by: the line's own checks decide
	}
	if v.Tab.InUse {
		var err error
		if v, err = waitFree(ctx, io); err != nil {
			return err
		}
		if v.Tab == nil {
			return nil
		}
	}
	switch v.Tab.State {
	case TabShown:
		return nil
	case TabDocked:
		return ErrHelperLeft
	}
	_, err := wakeHelper(ctx, io, posted, false)
	return err
}
