package rdpbridge

import "time"

// Docking (helper -dock): while no session is open the helper hides its
// billboard and leaves a small tab on screen, and the host wakes it before it
// knocks. This file is the state machine; it is pure and takes the time from
// its caller, so tests drive it with a fake clock. docker_windows.go applies
// its actions to the windows.
//
//	shown   -> leaving  no session, task or half-typed line, quiet long enough,
//	                    and a host has said it can wake a docked helper
//	leaving -> shown    any typed character or click, a wake, or any of the above
//	leaving -> docked   Leaving has passed
//	docked  -> shown    a wake, a session, or Trial without ever being woken
//	                    (then the helper stays shown)
//
// While a person is using the session the board never comes back or takes the
// focus: a wake or a session is held until the session has been quiet.
//
// Docking during a task or a session is not done: both keep the board shown.

// DockConfig times the docking.
type DockConfig struct {
	Quiet   time.Duration // after input, a session or a task, how long the board stays
	Leaving time.Duration // how long the code is red, focus still held, before docking
	Hold    time.Duration // how long the board stays after a wake, for the knock
	Trial   time.Duration // a helper never woken returns to shown this long after docking
}

// DefaultDockConfig is the helper's timing.
func DefaultDockConfig() DockConfig {
	return DockConfig{Quiet: 8 * time.Second, Leaving: 1500 * time.Millisecond, Hold: 20 * time.Second, Trial: 10 * time.Minute}
}

// dockState is where the board is.
type dockState int

const (
	dockShown dockState = iota
	dockLeaving
	dockDocked
)

// dockAction is what the windows have to do after an event.
type dockAction int

const (
	dockNone   dockAction = iota
	dockLeave             // draw the code red, keep the focus
	dockStay              // docking cancelled: draw the code as usual
	dockHide              // give the focus back if the board has it, and hide it
	dockShow              // show the board and take the focus (not while a task runs)
	dockReveal            // show the board without taking the focus
)

// dockInputs is what holds the board on screen at a tick.
type dockInputs struct {
	Busy    bool // a task is running
	Partial bool // a line is half typed
	CanWake bool // the wake keys are registered
	InUse   bool // a person is using the session
}

type dockMachine struct {
	cfg     DockConfig
	state   dockState
	hostOK  bool // a host has said it can wake a docked helper
	session bool
	woken   bool // woken at least once in this run
	gaveUp  bool // docked once and never woken: stay shown
	waiting bool // a wake is held until the person is done

	holdUntil time.Time // the board does not leave before this
	since     time.Time // when leaving or docked began
}

func newDockMachine(cfg DockConfig, now time.Time) *dockMachine {
	return &dockMachine{cfg: cfg, holdUntil: now.Add(cfg.Quiet)}
}

func (m *dockMachine) hold(until time.Time) {
	if until.After(m.holdUntil) {
		m.holdUntil = until
	}
}

// toShown returns to shown and reports what that takes: cancelling a leave, or
// bringing the board back with fromDocked.
func (m *dockMachine) toShown(fromDocked dockAction) dockAction {
	was := m.state
	m.state = dockShown
	switch was {
	case dockLeaving:
		return dockStay
	case dockDocked:
		return fromDocked
	}
	return dockNone
}

// HostCanWake records that the host of a session can wake a docked helper.
func (m *dockMachine) HostCanWake() { m.hostOK = true }

// SessionStarted keeps the board shown for as long as the session is open. A
// session cannot begin while docked (nothing can be typed then), but if one
// does the board comes back.
func (m *dockMachine) SessionStarted(now time.Time, inUse bool) dockAction {
	m.session = true
	return m.bringBack(inUse)
}

// bringBack shows the board, or holds that while a person is using the session.
func (m *dockMachine) bringBack(inUse bool) dockAction {
	if inUse && m.state == dockDocked {
		m.waiting = true
		return dockNone
	}
	if m.state == dockDocked {
		return m.toShown(dockShow)
	}
	return m.toShown(dockNone)
}

// SessionEnded starts the quiet time.
func (m *dockMachine) SessionEnded(now time.Time) {
	m.session = false
	m.hold(now.Add(m.cfg.Quiet))
}

// Input is a typed character or a click on the board: it cancels a leave.
func (m *dockMachine) Input(now time.Time) dockAction {
	m.hold(now.Add(m.cfg.Quiet))
	if m.state == dockLeaving {
		return m.toShown(dockNone)
	}
	return dockNone
}

// Wake is the wake sequence or a click on the tab. The board is held for the
// knock. A board already shown is given the focus again. With a person using
// the session nothing moves until they are done.
func (m *dockMachine) Wake(now time.Time, inUse bool) dockAction {
	m.woken = true
	m.hold(now.Add(m.cfg.Hold))
	if inUse {
		return m.bringBack(true)
	}
	m.state, m.waiting = dockShown, false
	return dockShow
}

// Tick moves the machine on.
func (m *dockMachine) Tick(now time.Time, in dockInputs) dockAction {
	if in.Busy || in.Partial {
		m.hold(now.Add(m.cfg.Quiet))
	}
	blocked := m.session || in.Busy || in.Partial || !in.CanWake
	if m.waiting && !in.InUse {
		m.waiting = false
		m.hold(now.Add(m.cfg.Hold))
		if m.state == dockDocked {
			return m.toShown(dockShow)
		}
	}
	switch m.state {
	case dockShown:
		if blocked || !m.hostOK || m.gaveUp || now.Before(m.holdUntil) {
			return dockNone
		}
		m.state, m.since = dockLeaving, now
		return dockLeave
	case dockLeaving:
		if blocked {
			return m.toShown(dockNone)
		}
		if now.Sub(m.since) >= m.cfg.Leaving {
			m.state, m.since = dockDocked, now
			return dockHide
		}
	case dockDocked:
		if !m.woken && !in.InUse && now.Sub(m.since) >= m.cfg.Trial {
			m.state, m.gaveUp = dockShown, true
			return dockReveal
		}
	}
	return dockNone
}

// tabState is what the tab says in this state.
func (m *dockMachine) tabState(busy bool) TabState {
	switch {
	case m.state == dockLeaving:
		return TabLeaving
	case m.state == dockDocked && busy:
		return TabBusy
	case m.state == dockDocked:
		return TabDocked
	}
	return TabShown
}

// partialExpired reports that a half-typed line whose last character came at
// last has lasted ttl; a ttl of 0 keeps it. Such a line would block docking for
// ever.
func partialExpired(last, now time.Time, ttl time.Duration) bool {
	return ttl > 0 && now.Sub(last) >= ttl
}
