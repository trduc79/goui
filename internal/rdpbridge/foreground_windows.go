//go:build windows

package rdpbridge

import (
	"context"
	"errors"
	"fmt"
	"image"
	"sync"
	"time"

	"goui/internal/w32"
)

// foregroundDelivery types with real input (SendInput) into a session that must
// be the foreground window for the remote client to forward keystrokes. Bring
// makes the session the active window and remembers the one the user had;
// Restore hands focus back to that window.
//
// The remote billboard also needs keyboard focus inside the remote desktop. The
// host clicks the code before typing, using the box it last decoded; that click
// is the same one a person makes by hand.
type foregroundDelivery struct {
	session uintptr       // the top-level remote desktop session window
	timeout time.Duration // how long to wait for the session to come forward
	w       *codeWatcher

	mu        sync.Mutex
	prev      uintptr // window to restore; 0 when nothing was taken
	lastClick time.Time
}

// ErrNoSession is returned when the session window handle is missing.
var ErrNoSession = errors.New("rdpbridge: session window is required for foreground typing")

func (f *foregroundDelivery) posted() bool { return false }

func (f *foregroundDelivery) bring() error { return f.Bring() }

func (f *foregroundDelivery) sessionForeground() bool { return w32.IsForegroundWindow(f.session) }

// beforePiece has nothing to check in the foreground: the focus checks between
// pieces cover it, and SendInput is the user's own keyboard path.
func (f *foregroundDelivery) beforePiece(ctx context.Context) error { return nil }

// send types with SendInput: the remote client only forwards keystrokes it
// receives as real input.
func (f *foregroundDelivery) send(piece string, delay time.Duration) error {
	return w32.SendTextDelay(piece, delay)
}

// focus clicks the code before every line, even when it already looks focused.
// The click is also what gives the Remote Desktop window's input area keyboard
// focus inside the local client, which SendInput needs; a focused-looking
// billboard alone does not prove the keystrokes get there. (Skipping the click
// made the remote helper never receive the host's knock.) Then it waits until
// the code shows the billboard has focus, clicking again while it stays red.
func (f *foregroundDelivery) focus(ctx context.Context, start time.Time) error {
	if err := f.clickCode(); err != nil {
		return err
	}
	f.mu.Lock()
	f.lastClick = time.Now()
	f.mu.Unlock()
	if err := f.w.waitBlack(ctx, start, 12*time.Second, f.clickWhileRed); err != nil {
		Logf("host: %v", err)
		return err
	}
	return nil
}

// refocus waits for the billboard to have focus again after it was lost
// part-way through a line, clicking the code while it stays red.
func (f *foregroundDelivery) refocus(ctx context.Context) error {
	if err := f.w.waitBlack(ctx, time.Now(), 12*time.Second, f.clickWhileRed); err != nil {
		Logf("host: %v", err)
		return err
	}
	return nil
}

// clickWhileRed clicks the code to give the billboard focus, at most every
// 1.5 s. It is waitBlack's onRed hook.
func (f *foregroundDelivery) clickWhileRed() error {
	f.mu.Lock()
	retry := time.Since(f.lastClick) > 1500*time.Millisecond
	f.mu.Unlock()
	if !retry {
		return nil
	}
	if err := f.clickCode(); err != nil {
		return err
	}
	f.mu.Lock()
	f.lastClick = time.Now()
	f.mu.Unlock()
	return nil
}

// Bring makes the session the foreground window if it is not already.
func (f *foregroundDelivery) Bring() error {
	if f.session == 0 {
		return ErrNoSession
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if w32.IsForegroundWindow(f.session) {
		return nil
	}
	if prev := w32.GetForegroundWindow(); prev != 0 && w32.RootWindow(prev) != w32.RootWindow(f.session) {
		f.prev = prev
	}
	timeout := f.timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return w32.EnsureForeground(f.session, timeout)
}

// Restore gives focus back to the window that was active before the host took
// the session forward. It is safe to call more than once and when nothing was
// taken.
func (f *foregroundDelivery) Restore() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.prev != 0 && w32.IsWindow(f.prev) {
		w32.Activate(f.prev)
	}
	f.prev = 0
}

// clickCode clicks beside the billboard's code (top right), so the remote gives the
// billboard keyboard focus. It does nothing until the code has been found.
func (f *foregroundDelivery) clickCode() error {
	// Refresh the code position right before clicking: a stale box is how a
	// click ends up beside the board.
	f.w.look()
	box := f.w.box()
	if box.Empty() {
		return nil
	}
	rect, err := w32.GetWindowRect(f.session)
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
func (f *foregroundDelivery) checkClickTarget(x, y int32) error {
	if !w32.IsWindowVisible(f.session) || w32.IsIconic(f.session) {
		return fmt.Errorf("%w (the session window is hidden or minimized)", ErrClickOutsideSession)
	}
	cr, err := w32.GetClientRect(f.session)
	if err != nil {
		return err
	}
	tl, err := w32.ClientToScreen(f.session, w32.POINT{})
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
	session := w32.RootWindow(f.session)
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
