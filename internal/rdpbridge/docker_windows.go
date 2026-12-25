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
	Busy     func() bool // a task is running (besides the billboard's busy light)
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
}

// StartDocker shows the tab and docks bb when nothing needs it, until ctx ends.
// Call it before ServeHelper.
func StartDocker(ctx context.Context, bb *Billboard, opt DockOptions) (*Docker, error) {
	w, h := TabSize()
	d := &Docker{bb: bb, opt: opt, events: make(chan func(*dockMachine), 16), done: ctx.Done()}
	tab, err := newTabWindow("goui helper tab", opt.Tab.X, opt.Tab.Y, w, h, "goui helper", func() {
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

func (d *Docker) hostCanWake() {
	if d != nil {
		d.send(func(m *dockMachine) { m.HostCanWake() })
	}
}

func (d *Docker) busy() bool { return d.bb.IsBusy() || (d.opt.Busy != nil && d.opt.Busy()) }

func (d *Docker) run(ctx context.Context) {
	// Giving the focus back attaches this thread's input to other windows.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	m := newDockMachine(d.opt.Config, time.Now())
	t := time.NewTicker(dockTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			d.tab.Close()
			return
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
				Busy:    d.busy(),
				Partial: d.bb.Partial() != "",
				CanWake: len(d.opt.Keys) > 0 && d.opt.Ready != nil && d.opt.Ready(),
				InUse:   d.opt.Presence.InUse(),
			}))
		}
		d.draw(m.tabState(d.busy()), d.opt.Presence.InUse())
	}
}

// draw puts the state on the tab, in its code and in words.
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
	caption := "goui helper"
	if inUse {
		caption = "goui: in use"
	}
	d.tab.setCaption(caption)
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
		if w32.IsForegroundWindow(d.bb.HWND()) && d.prev != 0 && w32.IsWindow(d.prev) && w32.IsWindowVisible(d.prev) {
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
		if d.busy() {
			return // never move the focus while a task runs
		}
		if err := w32.EnsureForeground(d.bb.HWND(), time.Second); err != nil {
			Logf("helper: woken, but could not take the focus: %v", err)
		}
	case dockReveal:
		Logf("helper: never woken since it docked %v ago: showing the billboard again and staying shown until a restart", d.opt.Config.Trial)
		d.bb.show()
	}
}
