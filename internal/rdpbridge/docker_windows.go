//go:build windows

package rdpbridge

import (
	"context"
	"image"
	"runtime"
	"slices"
	"time"

	"goui/internal/w32"
)

// dockTick is how often the docker looks at the billboard.
const dockTick = 100 * time.Millisecond

// partialLineTTL is when a docking helper drops a half-typed line.
const partialLineTTL = 20 * time.Second

// DockOptions sets up docking.
type DockOptions struct {
	Tab    image.Point // the tab's top-left corner on the screen
	Keys   []uint16    // the wake keys the tab names
	Config DockConfig
	Ready  func() bool // the wake keys are registered
	// Presence says whether a person is using the session.
	Presence *Presence
	// Greet gives the tab a word under its code that keeps changing (-debug).
	Greet bool
	// Running says a task is running or its result is being sent. Whether one
	// drives windows is the billboard's busy light.
	Running func() bool
}

// Docker hides and shows a helper's billboard (see dock.go). One goroutine owns
// the state; everything else sends it events. A nil Docker does nothing.
type Docker struct {
	bb, tab *Billboard
	opt     DockOptions
	events  chan func(*dockMachine)
	done    <-chan struct{}

	prev      uintptr // the window that had the focus before the board did
	lastInput int64
	drawn     TabStatus
	hello     string // the greeting on the tab
}

// StartDocker shows the tab and docks bb when nothing needs it, until ctx ends.
// Call it before ServeHelper.
func StartDocker(ctx context.Context, bb *Billboard, opt DockOptions) (*Docker, error) {
	w, h := TabSize(opt.Greet)
	d := &Docker{bb: bb, opt: opt, events: make(chan func(*dockMachine), 16), done: ctx.Done()}
	tab, err := newTabWindow("goui helper tab", opt.Tab.X, opt.Tab.Y, w, h, func() {
		select {
		case d.events <- d.wakeEvent("a click on the tab"):
		default: // one is already on its way
		}
	})
	if err != nil {
		return nil, err
	}
	d.tab = tab
	d.draw(TabShown, false)
	d.greet()
	bb.partialTTL.Store(int64(partialLineTTL))
	bb.dock = d
	go d.run(ctx)
	return d, nil
}

func (d *Docker) send(f func(*dockMachine)) {
	if d == nil {
		return
	}
	select {
	case d.events <- f:
	case <-d.done:
	}
}

func (d *Docker) wakeEvent(by string) func(*dockMachine) {
	return func(m *dockMachine) {
		Logf("helper: woken by %s", by)
		inUse := d.opt.Presence.InUse()
		if inUse {
			Logf("helper: held while the session is in use")
		}
		d.apply(m.Wake(time.Now(), inUse))
	}
}

// Wake brings the billboard back: by says what asked for it.
func (d *Docker) Wake(by string) {
	if d != nil {
		d.send(d.wakeEvent(by))
	}
}

func (d *Docker) sessionStarted() {
	if d != nil {
		d.send(func(m *dockMachine) { d.apply(m.SessionStarted(time.Now(), d.opt.Presence.InUse())) })
	}
}

func (d *Docker) sessionEnded() {
	if d != nil {
		d.send(func(m *dockMachine) { m.SessionEnded(time.Now()) })
	}
}

func (d *Docker) hostCanWake(can bool) {
	if d != nil {
		d.send(func(m *dockMachine) { m.HostCanWake(can) })
	}
}

// framePoll is how often a held frame or result looks whether the person is
// done.
const framePoll = 200 * time.Millisecond

// beforeFrame brings a docked board back before something is drawn for the
// host, waiting while a person is using the session. revealed reports that the
// board had been off the screen.
func (d *Docker) beforeFrame(ctx context.Context) (revealed bool, err error) {
	for {
		hidden := d.bb.Hidden()
		done := make(chan bool, 1)
		d.send(func(m *dockMachine) {
			d.apply(m.Frame(time.Now(), d.opt.Presence.InUse()))
			done <- !d.bb.Hidden()
		})
		select {
		case shown := <-done:
			if shown {
				return hidden, nil
			}
		case <-ctx.Done():
			return false, ctx.Err()
		case <-d.done:
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(framePoll):
		}
	}
}

// holdReply waits while the board is docked and a person is using the session,
// so a result's send clock does not start against them.
func (d *Docker) holdReply(ctx context.Context) {
	logged := false
	for d.bb.Hidden() && d.opt.Presence.InUse() {
		if !logged {
			Logf("helper: a result is held while the session is in use")
			logged = true
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(framePoll):
		}
	}
}

func (d *Docker) run(ctx context.Context) {
	// Giving the focus back attaches this thread's input to other windows.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	m := newDockMachine(d.opt.Config, time.Now())
	t := time.NewTicker(dockTick)
	defer t.Stop()
	// Changed from this loop, so a moving word shows that it runs, and the
	// repaint that the tab's window does too.
	hello := time.NewTicker(helloEvery)
	defer hello.Stop()
	for {
		select {
		case <-ctx.Done():
			d.tab.Close()
			return
		case <-hello.C:
			d.greet()
		case f := <-d.events:
			f(m)
		case <-t.C:
			if fg := w32.GetForegroundWindow(); fg != 0 && fg != d.bb.HWND() && fg != d.tab.HWND() {
				d.prev = fg
			}
			if in := d.bb.lastInput.Load(); in != d.lastInput {
				d.lastInput = in
				d.apply(m.Input(time.Now()))
			}
			d.apply(m.Tick(time.Now(), dockInputs{
				Busy:    d.bb.IsBusy(),
				Running: d.opt.Running != nil && d.opt.Running(),
				Focused: w32.IsForegroundWindow(d.bb.HWND()),
				Partial: d.bb.Partial() != "",
				CanWake: len(d.opt.Keys) > 0 && d.opt.Ready != nil && d.opt.Ready(),
				InUse:   d.opt.Presence.InUse(),
			}))
		}
		d.draw(m.tabState(d.bb.IsBusy()), d.opt.Presence.InUse())
	}
}

// greet puts another greeting under the tab's code, on a tab that has one.
func (d *Docker) greet() {
	if !d.opt.Greet {
		return
	}
	d.hello = nextHello(d.hello)
	d.tab.setCaption(d.hello)
}

// draw puts the state on the tab, in its code.
func (d *Docker) draw(state TabState, inUse bool) {
	if state == d.drawn.State && inUse == d.drawn.InUse {
		return
	}
	status := TabStatus{State: state, InUse: inUse, Keys: slices.Clone(d.opt.Keys)}
	img, err := status.image()
	if err != nil {
		Logf("helper: the tab cannot be drawn: %v", err)
		return
	}
	d.drawn = status
	_ = d.tab.Render(img)
}

func (d *Docker) apply(a dockAction) {
	switch a {
	case dockLeave:
		Logf("helper: docking in %v (the code is red; a key or a click cancels)", d.opt.Config.Leaving)
		d.bb.setLeaving(true)
	case dockStay:
		Logf("helper: docking cancelled")
		d.bb.setLeaving(false)
	case dockHide:
		// The focus goes back only if the board still has it, and without
		// synthetic keys or clicks, which would reach the window in front.
		if !d.bb.IsBusy() && w32.IsForegroundWindow(d.bb.HWND()) && d.prev != 0 && w32.IsWindow(d.prev) && w32.IsWindowVisible(d.prev) {
			if !w32.ActivateWithoutKeys(d.prev) {
				Logf("helper: could not give the focus back before docking")
			}
		}
		d.bb.hide()
		d.bb.setLeaving(false)
		Logf("helper: docked; wake it with the keys on the tab or click the tab")
	case dockShow:
		d.bb.setLeaving(false)
		d.bb.show()
		if d.bb.IsBusy() {
			return // never move the focus while a task drives windows
		}
		if err := w32.EnsureForeground(d.bb.HWND(), time.Second); err != nil {
			Logf("helper: woken, but could not take the focus: %v", err)
		}
	case dockReveal:
		d.bb.setLeaving(false)
		if d.bb.Hidden() {
			Logf("helper: showing the billboard again, without taking the focus")
			d.bb.show()
		}
	}
}
