package rdpbridge

import (
	"context"
	"errors"
	"image"
	"sync"
	"time"

	"goui/internal/visualcode"
)

// codeWatcher keeps what the host knows about the helper's billboard code in
// the session window: where it was last found, when, and in which colour. It
// captures the session itself (look) and is also fed by the host transport's
// reader (SetCode, SetTint). It knows nothing about how keys are sent, so the
// foreground and the background (posted) deliveries share it, and it makes no
// Win32 calls: tests drive it with synthetic captures.
type codeWatcher struct {
	// capture and params let the watcher look at the session itself. It cannot
	// rely on the link's reader for fresh sightings: the link writes its
	// acknowledgements from the reader's goroutine, which is busy typing while
	// the typer waits.
	capture ScreenReader
	params  visualcode.Params
	levels  resistanceMemory

	mu    sync.Mutex
	code  image.Rectangle // where the billboard's code was last found, in session coordinates
	seen  time.Time       // when the code was last found
	tint  visualcode.Tint // colour of the code's dark modules in the last sighting
	badAt time.Time       // when the code was last seen red or yellow
	// What the watcher's last own sighting showed of the idle code: whether the
	// helper was idle (waiting for a knock), whether it echoes probe lines
	// (13.4), and the echo.
	idle   bool
	echoes bool
	echo   string
	// The docking helper's tab, when one has been seen: whether it last said a
	// person is using the session, and when it was last read.
	tabSeen bool
	inUse   bool
	tabAt   time.Time
}

// tabEvery is how often the watch reads the tab while a line is typed.
const tabEvery = 500 * time.Millisecond

func (w *codeWatcher) setTab(s TabStatus) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tabSeen, w.inUse, w.tabAt = true, s.InUse, time.Now()
}

func (w *codeWatcher) hasTab() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.tabSeen
}

// personActive reports that the tab last said a person is using the session.
func (w *codeWatcher) personActive() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inUse
}

// lookTab rereads a known tab when its last reading is old.
func (w *codeWatcher) lookTab() {
	w.mu.Lock()
	due := w.tabSeen && time.Since(w.tabAt) >= tabEvery
	w.mu.Unlock()
	if !due || w.capture == nil {
		return
	}
	if img, err := w.capture.Capture(); err == nil {
		if s, _, ok := findTab(img); ok {
			w.setTab(s)
		}
	}
}

// idlePayload is what the helper shows while it waits for a host knock. The
// host cannot read it as a link frame, so the transport drops it, but the host
// can see the code, find where to click, and tell that the helper is idle.
var idlePayload = []byte("idle")

// busyWait is the longest the host waits for a yellow (task running) code to
// turn black before it gives up. The helper clears its own yellow after its task
// limit, so this only has to be a little longer than that.
const busyWait = 150 * time.Second

// codeMaxAge is how old the last sighting of the billboard code may be when the
// host types. A code the host cannot currently see may be covered by another
// window, and keystrokes would then land in that window instead.
const codeMaxAge = 3 * time.Second

// ErrBillboardNotFocused is returned when the billboard does not take keyboard
// focus in time, so typing would reach another window. Nothing was left typed
// into it.
var ErrBillboardNotFocused = errors.New("rdpbridge: the helper's billboard does not have keyboard focus in the remote session (its code is red); nothing was typed")

// ErrBillboardBusy is returned when the helper's code stays yellow: it is still
// running a task, so the host did not type.
var ErrBillboardBusy = errors.New("rdpbridge: the helper is still running a task (its code is yellow); nothing was typed")

// ErrBillboardNotVisible is returned when the host cannot see the helper's
// billboard code, so it types nothing. The usual cause is a remote session on
// its lock screen or sign-in page, or a helper that is not running.
var ErrBillboardNotVisible = errors.New("rdpbridge: the helper's billboard code is not visible in the remote session; " +
	"the remote may be locked or signed out (sign in again; after a sign-out the helper must be started again), " +
	"or the helper is not running. Nothing was typed")

// SetTint records the colour of the billboard's code in the last capture: black
// when it has focus and is idle, red when it lacks focus, yellow while the helper
// runs a task. It is the OnTint hook of the host's optical transport, called just
// before SetCode for the same capture.
func (w *codeWatcher) SetTint(t visualcode.Tint) {
	w.mu.Lock()
	w.tint = t
	if t == visualcode.TintRed || t == visualcode.TintYellow {
		w.badAt = time.Now()
	}
	w.mu.Unlock()
}

// SetCode records where the billboard's code was found in the last capture of
// the session. It is the OnFound hook of the host's optical transport.
func (w *codeWatcher) SetCode(box image.Rectangle) {
	w.mu.Lock()
	w.code = box
	w.seen = time.Now()
	w.mu.Unlock()
}

// box returns where the code was last found (empty until it has been).
func (w *codeWatcher) box() image.Rectangle {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.code
}

// look captures the session now and refreshes what is known about the code:
// where it is and what colour it is. A capture in which the code cannot be read
// changes nothing, so a covered code goes stale.
func (w *codeWatcher) look() {
	if w.capture == nil {
		return
	}
	t0 := time.Now()
	defer func() { Stats.Since("capture.look", t0) }()
	img, err := w.capture.Capture()
	if err != nil {
		return
	}
	i, box, hdr, payload, err := visualcode.DecodeNearAny(img, w.box(), w.levels.grids(w.params)...)
	w.levels.worked(w.params, i)
	if err != nil {
		return
	}
	w.SetTint(visualcode.DarkTint(img, box))
	w.SetCode(box)
	idle, echoes, echo := false, false, ""
	if hdr.Seq == 0 && hdr.Total == 1 { // the idle code is one code, never a chunk
		idle, echoes, echo = parseIdlePayload(payload)
	}
	w.mu.Lock()
	w.idle, w.echoes, w.echo = idle, echoes, echo
	w.mu.Unlock()
}

// helperIdle reports whether the watcher's last own sighting showed the
// helper's idle code, waiting for a knock, rather than a session's frames.
func (w *codeWatcher) helperIdle() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.idle
}

// helperEchoes reports whether the last sighting showed the idle code of a
// helper that echoes probe lines.
func (w *codeWatcher) helperEchoes() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.idle && w.echoes
}

// waitEcho looks at the session until the idle code echoes the whole probe
// line, and returns the last echo that held the probe's prefix and nonce. ok is
// false when none did within timeout: the probe was not delivered. An echo
// that never grows to the whole line is returned when the time is up, for
// classifyEcho to call incomplete.
func (w *codeWatcher) waitEcho(ctx context.Context, probe string, timeout time.Duration) (echo string, ok bool) {
	deadline := time.Now().Add(timeout)
	for {
		w.look()
		w.mu.Lock()
		got := w.echo
		w.mu.Unlock()
		if r, _ := classifyEcho(probe, got); r != echoNone {
			echo, ok = got, true
			if echoComplete(probe, got) {
				return echo, true
			}
		}
		if !time.Now().Before(deadline) {
			return echo, ok
		}
		select {
		case <-ctx.Done():
			return echo, ok
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// watch keeps capturing the session every 10 ms until stop is called, so
// checking focus between typed pieces costs no waiting. stop returns once the
// loop has ended.
func (w *codeWatcher) watch(ctx context.Context) (stop func()) {
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for wctx.Err() == nil {
			w.look()
			w.lookTab()
			select {
			case <-wctx.Done():
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	return func() { cancel(); <-done }
}

// seenSince waits until the code has been seen, in any colour, after since. It
// returns ErrBillboardNotVisible when it is not seen within timeout.
func (w *codeWatcher) seenSince(ctx context.Context, since time.Time, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		w.look()
		w.mu.Lock()
		fresh := w.seen.After(since)
		w.mu.Unlock()
		if fresh {
			return nil
		}
		if time.Now().After(deadline) {
			return ErrBillboardNotVisible
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// waitBlack waits for a sighting taken after `after` that shows the billboard
// focused and idle (black). On every red sighting it calls onRed, if set: the
// foreground delivery clicks the code there, at the rate it chooses. A yellow
// code (a task is running) is waited out up to busyWait and never passed to
// onRed: a click would disturb the task. It returns ErrBillboardBusy if the code
// stays yellow, ErrBillboardNotFocused if it stays red, and
// ErrBillboardNotVisible if no sighting arrives.
func (w *codeWatcher) waitBlack(ctx context.Context, after time.Time, timeout time.Duration, onRed func() error) error {
	deadline := time.Now().Add(timeout)
	busyDeadline := time.Now().Add(busyWait)
	sawRed, sawYellow := false, false
	for {
		w.look()
		w.mu.Lock()
		fresh := w.seen.After(after)
		tint := w.tint
		w.mu.Unlock()
		if fresh {
			switch tint {
			case visualcode.TintBlack:
				return nil
			case visualcode.TintYellow:
				// A task is running on the helper: never type, never click. Keep
				// waiting, up to busyWait.
				sawYellow = true
				if deadline.Before(busyDeadline) {
					deadline = busyDeadline
				}
			case visualcode.TintRed:
				sawRed = true
				if onRed != nil {
					if err := onRed(); err != nil {
						return err
					}
				}
			}
		}
		if time.Now().After(deadline) {
			switch {
			case sawYellow:
				return ErrBillboardBusy
			case sawRed:
				return ErrBillboardNotFocused
			}
			return ErrBillboardNotVisible
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// clearSince waits for a sighting taken after since that shows the billboard
// focused and idle. It reports false if the code was seen red or yellow after
// lineStart, or if no good sighting arrives within timeout.
func (w *codeWatcher) clearSince(ctx context.Context, since, lineStart time.Time, timeout time.Duration) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		w.mu.Lock()
		bad := w.badAt.After(lineStart)
		good := w.seen.After(since) && w.tint == visualcode.TintBlack
		w.mu.Unlock()
		if bad {
			return false, nil
		}
		if good {
			return true, nil
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// codeVisible waits until the code has been seen within codeMaxAge, and fails
// with ErrBillboardNotVisible if it is not seen in time. A code that was never
// seen is not visible either.
func (w *codeWatcher) codeVisible(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	first := true
	for {
		w.mu.Lock()
		recent := !w.code.Empty() && time.Since(w.seen) <= 300*time.Millisecond
		w.mu.Unlock()
		if first && recent {
			return nil // the reader or an earlier line saw it a moment ago
		}
		first = false
		w.look()
		w.mu.Lock()
		fresh := !w.code.Empty() && time.Since(w.seen) <= codeMaxAge
		w.mu.Unlock()
		if fresh {
			return nil
		}
		if time.Now().After(deadline) {
			return ErrBillboardNotVisible
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// waitCode waits until the host has seen the billboard's code, so it knows
// where to click. It reports false if the code is not seen within timeout.
func (w *codeWatcher) waitCode(ctx context.Context, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !w.box().Empty() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return false
}
