//go:build windows

package rdpbridge

import (
	"context"
	"errors"
	"fmt"
	"image"
	"sync"
	"sync/atomic"
	"time"

	"goui/internal/visualcode"
	"goui/internal/w32"
)

// ForegroundTyper types host->remote lines into a session that must be the
// foreground window for the remote client to forward keystrokes. Bring makes
// the session the active window and remembers the one the user had; Restore
// hands focus back to that window. The host calls Bring before it starts
// listening for the helper, so the helper's billboard is on screen, and before
// each typed line. Restore runs when the connection ends or fails.
//
// The remote billboard also needs keyboard focus inside the remote desktop. The
// host clicks the code before typing, using the box it last decoded; that click
// is the same one a person makes by hand.
type ForegroundTyper struct {
	Session uintptr       // the top-level remote desktop session window
	Input   uintptr       // the session input window (IHWindowClass)
	Timeout time.Duration // how long to wait for the session to come forward

	// Capture and Params let the typer look at the session itself. It cannot rely
	// on the link's reader for fresh sightings: the link writes its acknowledgements
	// from the reader's goroutine, which is busy typing while the typer waits.
	Capture ScreenReader
	Params  visualcode.Params

	mu   sync.Mutex
	prev uintptr         // window to restore; 0 when nothing was taken
	code image.Rectangle // where the billboard's code was last found, in session coordinates
	seen time.Time       // when the code was last found

	tint      visualcode.Tint // colour of the code's dark modules in the last sighting
	badAt     time.Time       // when the code was last seen red or yellow
	lastClick time.Time
}

// typeDelay is the pause after each typed character, in nanoseconds. The remote
// desktop client can drop keys that arrive too fast, so the default is
// conservative; SetTypeDelay lets a user trade safety for speed.
var typeDelay atomic.Int64

func init() { typeDelay.Store(int64(8 * time.Millisecond)) }

// SetTypeDelay sets the pause after each character the host types into the
// session. Zero types as fast as the input queue accepts.
func SetTypeDelay(d time.Duration) {
	if d < 0 {
		d = 0
	}
	typeDelay.Store(int64(d))
}

// typeChunk is how many characters are typed between focus checks. A smaller
// chunk limits what could land in the wrong window if focus moves mid-line.
const typeChunk = 24

// ErrBillboardNotFocused is returned when the billboard does not take keyboard
// focus in time, so typing would reach another window. Nothing was left typed
// into it.
var ErrBillboardNotFocused = errors.New("rdpbridge: the helper's billboard does not have keyboard focus in the remote session (its code is red); nothing was typed")

// busyWait is the longest the host waits for a yellow (task running) code to
// turn black before it gives up. The helper clears its own yellow after its task
// limit, so this only has to be a little longer than that.
const busyWait = 150 * time.Second

// ErrBillboardBusy is returned when the helper's code stays yellow: it is still
// running a task, so the host did not type.
var ErrBillboardBusy = errors.New("rdpbridge: the helper is still running a task (its code is yellow); nothing was typed")

// SetTint records the colour of the billboard's code in the last capture: black
// when it has focus and is idle, red when it lacks focus, yellow while the helper
// runs a task. It is the OnTint hook of the host's optical transport, called just
// before SetCode for the same capture.
func (f *ForegroundTyper) SetTint(t visualcode.Tint) {
	f.mu.Lock()
	f.tint = t
	if t == visualcode.TintRed || t == visualcode.TintYellow {
		f.badAt = time.Now()
	}
	f.mu.Unlock()
}

// waitFocused waits for a sighting taken after `after` that shows the billboard
// focused. While the code is red it clicks the code (at most every 1.5 s) to
// give the billboard focus. It returns ErrBillboardNotVisible if no sighting
// arrives and ErrBillboardNotFocused if the code stays red.
func (f *ForegroundTyper) waitFocused(ctx context.Context, after time.Time, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	busyDeadline := time.Now().Add(busyWait)
	sawAny, sawRed, sawYellow := false, false, false
	for {
		f.look()
		f.mu.Lock()
		fresh := f.seen.After(after)
		tint := f.tint
		retry := time.Since(f.lastClick) > 1500*time.Millisecond
		f.mu.Unlock()
		if fresh {
			sawAny = true
			switch tint {
			case visualcode.TintBlack:
				return nil
			case visualcode.TintYellow:
				// A task is running on the helper: never type, never click (a click
				// would disturb the task). Keep waiting, up to busyWait.
				sawYellow = true
				if deadline.Before(busyDeadline) {
					deadline = busyDeadline
				}
			case visualcode.TintRed:
				sawRed = true
				if retry {
					if err := f.clickCode(); err != nil {
						return err
					}
					f.mu.Lock()
					f.lastClick = time.Now()
					f.mu.Unlock()
				}
			}
		}
		if time.Now().After(deadline) {
			switch {
			case sawYellow:
				return ErrBillboardBusy
			case sawRed:
				return ErrBillboardNotFocused
			case sawAny:
				return ErrBillboardNotVisible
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

// typeChunks types s in small pieces while a watcher keeps capturing the session
// in parallel, so checking focus costs no waiting between pieces. A piece is
// typed only when a sighting taken since the previous piece began shows the
// billboard focused and none since the line began showed it red or yellow. The
// final Enter is its own piece and needs a sighting taken after the last
// character, so a line is never submitted into another window. It reports false
// when focus was lost part-way.
func (f *ForegroundTyper) typeChunks(ctx context.Context, s string) (bool, error) {
	runes := []rune(s)
	var pieces []string
	for len(runes) > 0 {
		n := min(typeChunk, len(runes))
		pieces = append(pieces, string(runes[:n]))
		runes = runes[n:]
	}
	if len(pieces) > 0 {
		// Start with Enter: anything left half-typed in the billboard from an earlier
		// aborted line is ended there and discarded by the helper, instead of being
		// glued to the front of this line. Empty lines are ignored by the helper.
		pieces[0] = "\n" + pieces[0]
	}
	pieces = append(pieces, "\n") // Enter, as its own checked piece

	// The watcher looks at the session until the line is done.
	wctx, wcancel := context.WithCancel(ctx)
	wdone := make(chan struct{})
	go func() {
		defer close(wdone)
		for wctx.Err() == nil {
			f.look()
			select {
			case <-wctx.Done():
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	defer func() { wcancel(); <-wdone }()

	lineStart := time.Now()
	var waited time.Duration
	pieceStart, pieceEnd := lineStart, lineStart
	for i, piece := range pieces {
		if i > 0 {
			if err := waitWhilePaused(ctx); err != nil {
				return false, err
			}
			// Enter must follow a sighting taken after the last character; other
			// pieces only need one taken since the previous piece began.
			since := pieceStart
			if i == len(pieces)-1 {
				since = pieceEnd
			}
			w0 := time.Now()
			ok, err := f.clearSince(ctx, since, lineStart, 3*time.Second)
			waited += time.Since(w0)
			Stats.Add("type.check", time.Since(w0))
			if err != nil {
				return false, err
			}
			if !ok {
				return false, nil
			}
		}
		if postedFirstPieceGate(i, PostedInput()) {
			// Never post the leading Enter blind: require a fresh black
			// sighting before the first piece too.
			w0 := time.Now()
			ok, err := f.clearSince(ctx, time.Now(), lineStart, 3*time.Second)
			waited += time.Since(w0)
			if err != nil {
				return false, err
			}
			if !ok {
				return false, nil
			}
		}
		if i == len(pieces)-1 && StrictEnabled() {
			// Strict: the Enter that ends the line is only sent when the remote
			// screen was just seen and the session owns the foreground.
			visible := true
			if err := f.codeVisible(ctx, 2*time.Second); err != nil {
				visible = false
			}
			send, revert := strictEnterActionFor(true, PostedInput(), w32.IsForegroundWindow(f.Session), visible)
			if !send {
				Logf("host: strict: the remote screen was not verified before Enter; not pressing it")
				if revert {
					revertStrayInput()
				}
				return false, ErrBillboardNotFocused
			}
		}
		pieceStart = time.Now()
		// SendInput normally: the remote client only forwards keystrokes it
		// receives as real input. In background mode the same keys are posted
		// as window messages instead.
		if PostedInput() {
			if err := postTextKeys(f.Session, f.Input, piece, time.Duration(typeDelay.Load())); err != nil {
				return false, err
			}
		} else if err := w32.SendTextDelay(piece, time.Duration(typeDelay.Load())); err != nil {
			return false, err
		}
		pieceEnd = time.Now()
		Stats.Add("type.send", pieceEnd.Sub(pieceStart))
	}
	Stats.Inc("type.chars", int64(len(s)))
	Logf("host: typed %d chars in %v (%v of it waiting for focus checks)", len(s), time.Since(lineStart).Round(10*time.Millisecond), waited.Round(10*time.Millisecond))
	return true, nil
}

// revertStrayInput presses Ctrl+Z in the window that actually has the
// foreground, undoing text that went to the wrong app (Word, Excel, an editor)
// instead of the remote session. Used by the strict input guard.
func revertStrayInput() {
	chord, err := w32.ParseChord("Ctrl+Z")
	if err != nil {
		return
	}
	if err := w32.SendChord(chord); err != nil {
		Logf("host: strict: could not revert the stray input: %v", err)
		return
	}
	Logf("host: strict: reverted the stray input with Ctrl+Z")
}

// clearSince waits for a sighting taken after since that shows the billboard
// focused and idle. It reports false if the code was seen red or yellow after
// lineStart, or if no good sighting arrives within timeout.
func (f *ForegroundTyper) clearSince(ctx context.Context, since, lineStart time.Time, timeout time.Duration) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		f.mu.Lock()
		bad := f.badAt.After(lineStart)
		good := f.seen.After(since) && f.tint == visualcode.TintBlack
		f.mu.Unlock()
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

// codeMaxAge is how old the last sighting of the billboard code may be when the
// host types. A code the host cannot currently see may be covered by another
// window, and keystrokes would then land in that window instead.
const codeMaxAge = 3 * time.Second

// ErrBillboardNotVisible is returned when the host cannot see the helper's
// billboard code, so it types nothing. The usual cause is a remote session on
// its lock screen or sign-in page, or a helper that is not running.
var ErrBillboardNotVisible = errors.New("rdpbridge: the helper's billboard code is not visible in the remote session; " +
	"the remote may be locked or signed out (sign in again; after a sign-out the helper must be started again), " +
	"or the helper is not running. Nothing was typed")

// ErrNoSession is returned when the session window handle is missing.
var ErrNoSession = errors.New("rdpbridge: session window is required for foreground typing")

// SetCode records where the billboard's code was found in the last capture of
// the session. It is the OnFound hook of the host's optical transport.
func (f *ForegroundTyper) SetCode(box image.Rectangle) {
	f.mu.Lock()
	f.code = box
	f.seen = time.Now()
	f.mu.Unlock()
}

// look captures the session now and refreshes what is known about the code:
// where it is and what colour it is. A capture in which the code cannot be read
// changes nothing, so a covered code goes stale.
func (f *ForegroundTyper) look() {
	if f.Capture == nil {
		return
	}
	t0 := time.Now()
	defer func() { Stats.Since("capture.look", t0) }()
	img, err := f.Capture.Capture()
	if err != nil {
		return
	}
	f.mu.Lock()
	hint := f.code
	f.mu.Unlock()
	box, _, _, err := f.Params.DecodeNear(img, hint)
	if err != nil {
		return
	}
	f.SetTint(visualcode.DarkTint(img, box))
	f.SetCode(box)
}

// codeVisible waits until the code has been seen within codeMaxAge, and fails
// with ErrBillboardNotVisible if it is not seen in time. A code that was never
// seen is not visible either.
func (f *ForegroundTyper) codeVisible(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	first := true
	for {
		f.mu.Lock()
		recent := !f.code.Empty() && time.Since(f.seen) <= 300*time.Millisecond
		f.mu.Unlock()
		if first && recent {
			return nil // the reader or an earlier line saw it a moment ago
		}
		first = false
		f.look()
		f.mu.Lock()
		fresh := !f.code.Empty() && time.Since(f.seen) <= codeMaxAge
		f.mu.Unlock()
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

// Bring makes the session the foreground window if it is not already.
func (f *ForegroundTyper) Bring() error {
	if f.Session == 0 {
		return ErrNoSession
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if w32.IsForegroundWindow(f.Session) {
		return nil
	}
	if prev := w32.GetForegroundWindow(); prev != 0 && w32.RootWindow(prev) != w32.RootWindow(f.Session) {
		f.prev = prev
	}
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return w32.EnsureForeground(f.Session, timeout)
}

// clickCode clicks beside the billboard's code (top right), so the remote gives the
// billboard keyboard focus. It does nothing until the code has been found.
func (f *ForegroundTyper) clickCode() error {
	// Refresh the code position right before clicking: a stale box is how a
	// click ends up beside the board.
	f.look()
	f.mu.Lock()
	box := f.code
	f.mu.Unlock()
	if box.Empty() {
		return nil
	}
	rect, err := w32.GetWindowRect(f.Session)
	if err != nil {
		return err
	}
	cx, cy := clickOffset(box)
	x, y := rect.Left+int32(cx), rect.Top+int32(cy)
	// Always give the billboard focus: if the right margin is off the session
	// (the board sits at the screen edge), click the code itself instead.
	if err := f.checkClickTarget(x, y); err != nil {
		cx, cy = box.Min.X+box.Dx()/2, box.Min.Y+box.Dy()/2
		x, y = rect.Left+int32(cx), rect.Top+int32(cy)
		Logf("host: the code's right margin is not clickable (%v); clicking the code centre at %d,%d", err, x, y)
		if err := f.checkClickTarget(x, y); err != nil {
			return err
		}
	}
	Logf("host: click code at %d,%d (code box %v in window at %d,%d)", x, y, box, rect.Left, rect.Top)
	return w32.MouseClick(x, y, "left", false)
}

// postClickCode posts a left click at the code's position to the session's
// input window instead of moving the real mouse there (background mode). The
// input window's handle is validated before anything is posted.
func (f *ForegroundTyper) postClickCode() error {
	// Refresh the code position right before clicking: a stale box is how a
	// click ends up beside the board.
	f.look()
	f.mu.Lock()
	box := f.code
	f.mu.Unlock()
	if box.Empty() {
		return nil
	}
	rect, err := w32.GetWindowRect(f.Session)
	if err != nil {
		return err
	}
	cx, cy := clickOffset(box)
	pt, err := w32.ScreenToClient(f.Input, w32.POINT{X: rect.Left + int32(cx), Y: rect.Top + int32(cy)})
	if err != nil {
		return err
	}
	Logf("host: posted click at %d,%d (input %#x) for code %v", pt.X, pt.Y, f.Input, box)
	return postClick(f.Session, f.Input, pt.X, pt.Y)
}

// clickOffset is where, relative to the session window, the host clicks to give
// the billboard focus: the top-right corner of the code's quiet margin, not on
// its modules (the pointer is part of the captured screen, and a pointer over
// the modules hides them). The mouse pointer can be set large, and a large
// pointer hanging down and to the right of the click point would cover the code
// if it were left of it, so the click is to the right of the code, near its top
// edge, where the pointer's body falls on the margin and the empty screen
// beyond it. The margin is a quarter of the outline's size (4 of the 32
// modules, per side, plus the outline itself), so its middle is box.Dx()/16
// from the outline.
func clickOffset(box image.Rectangle) (x, y int) {
	margin := box.Dx() / 8
	return box.Max.X + margin/2, box.Min.Y + margin/2
}

// ErrClickOutsideSession is returned when the point the host would click is not
// inside the session's screen area (for example the window moved or was resized
// since the code was last seen, as it does when the client reconnects). The
// click is refused, so it cannot hit the title bar's close button or another
// window, and nothing is typed.
var ErrClickOutsideSession = errors.New("rdpbridge: the code's position is no longer inside the remote session window " +
	"(it moved, resized or is covered); nothing was clicked or typed")

// pointInClient reports whether (x, y) lies inside client, with a margin of
// inset pixels kept clear of its edges.
func pointInClient(x, y int32, client w32.RECT, inset int32) bool {
	return x >= client.Left+inset && x < client.Right-inset &&
		y >= client.Top+inset && y < client.Bottom-inset
}

// checkClickTarget refuses a click that would not land in the session's client
// area: not on the title bar, the connection bar or the caption buttons, and not
// on another window that covers the session.
func (f *ForegroundTyper) checkClickTarget(x, y int32) error {
	if !w32.IsWindowVisible(f.Session) || w32.IsIconic(f.Session) {
		return fmt.Errorf("%w (the session window is hidden or minimized)", ErrClickOutsideSession)
	}
	cr, err := w32.GetClientRect(f.Session)
	if err != nil {
		return err
	}
	tl, err := w32.ClientToScreen(f.Session, w32.POINT{})
	if err != nil {
		return err
	}
	client := w32.RECT{Left: tl.X, Top: tl.Y, Right: tl.X + cr.Width(), Bottom: tl.Y + cr.Height()}
	if !pointInClient(x, y, client, 4) {
		return fmt.Errorf("%w (point %d,%d is outside the client area %d,%d-%d,%d)",
			ErrClickOutsideSession, x, y, client.Left, client.Top, client.Right, client.Bottom)
	}
	// The window under the point must be the session's. Hit-testing can find no
	// window at all over a remote-desktop surface; then the session must at least
	// be the foreground window, since Bring made it so before the click.
	hit := w32.WindowFromPoint(w32.POINT{X: x, Y: y})
	session := w32.RootWindow(f.Session)
	switch {
	case hit != 0 && w32.RootWindow(hit) != session:
		root := w32.RootWindow(hit)
		return fmt.Errorf("%w (point %d,%d belongs to window %#x %q, not the session %#x)",
			ErrClickOutsideSession, x, y, root, w32.WindowCaption(root), session)
	case hit == 0 && !w32.IsForegroundWindow(session):
		return fmt.Errorf("%w (no window found at %d,%d and the session %#x is not the foreground window)",
			ErrClickOutsideSession, x, y, session)
	}
	return nil
}

// TypeLine brings the session forward if needed, clicks the code so the remote
// billboard has focus, waits until the code shows it has, then types line plus
// Enter in small pieces, checking focus before each piece and before Enter. If
// focus is lost part-way, the half-typed line is ended with Enter once the
// billboard has focus again (the helper discards it) and the line is retyped.
func (f *ForegroundTyper) TypeLine(ctx context.Context, line string) error {
	Stats.Inc("type.lines", 1)
	err := f.typeLine(ctx, line)
	if err == nil {
		// Which input mode actually delivered the line (dashboard counter).
		Stats.Inc("type.lines."+inputModeName(PostedInput()), 1)
	}
	if errors.Is(err, ErrBillboardNotVisible) || errors.Is(err, ErrBillboardNotFocused) || errors.Is(err, ErrBillboardBusy) {
		Stats.Inc("type.refused", 1)
		// Refused for now, nothing wrong with the link: the Link sends the frame
		// again instead of failing the session.
		return MarkRetryable(err)
	}
	return err
}

// inputModeName labels the input mode for metrics.
func inputModeName(posted bool) string {
	if posted {
		return "background"
	}
	return "foreground"
}

func (f *ForegroundTyper) typeLine(ctx context.Context, line string) error {
	for attempt := 0; attempt < 4; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := waitWhilePaused(ctx); err != nil {
			return err
		}
		pre := time.Now()
		if !PostedInput() {
			if err := f.Bring(); err != nil {
				return err
			}
		}
		if err := f.codeVisible(ctx, 10*time.Second); err != nil {
			Logf("host: %v", err)
			return err
		}
		// Click the code before every line, even when it already looks focused. The
		// click is also what gives the Remote Desktop window's input area keyboard
		// focus inside the local client, which SendInput needs; a focused-looking
		// billboard alone does not prove the keystrokes get there. (Skipping the
		// click made the remote helper never receive the host's knock.)
		start := time.Now()
		if PostedInput() {
			// Background mode: post the click to the input window instead of
			// moving the real mouse; local keyboard focus is not needed.
			if err := f.postClickCode(); err != nil {
				return err
			}
			f.mu.Lock()
			f.lastClick = time.Now()
			f.mu.Unlock()
		} else {
			if err := f.clickCode(); err != nil {
				return err
			}
			f.mu.Lock()
			f.lastClick = time.Now()
			f.mu.Unlock()
			if err := f.waitFocused(ctx, start, 12*time.Second); err != nil {
				Logf("host: %v", err)
				return err
			}
		}
		Stats.Since("type.prelude", pre)
		ok, err := f.typeChunks(ctx, line)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		Stats.Inc("type.retypes", 1)
		Logf("host: the billboard lost focus while typing; ending the partial line and typing it again")
		if !retryWaitsForFocus(PostedInput()) {
			// Never fall back to the real click (and the real mouse) in
			// background mode: let the link retry the frame instead.
			return ErrBillboardNotFocused
		}
		if err := f.waitFocused(ctx, time.Now(), 12*time.Second); err != nil {
			Logf("host: %v", err)
			return err
		}
		if _, err := f.typeChunks(ctx, ""); err != nil { // Enter only: ends the partial line
			return err
		}
	}
	return ErrBillboardNotFocused
}

// Restore gives focus back to the window that was active before the host took
// the session forward. It is safe to call more than once and when nothing was
// taken.
func (f *ForegroundTyper) Restore() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.prev != 0 && w32.IsWindow(f.prev) {
		w32.Activate(f.prev)
	}
	f.prev = 0
}

// waitCode waits until the host has seen the billboard's code, so it knows
// where to click. It reports false if the code is not seen within timeout.
func (f *ForegroundTyper) waitCode(ctx context.Context, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		seen := !f.code.Empty()
		f.mu.Unlock()
		if seen {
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
