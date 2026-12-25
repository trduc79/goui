//go:build windows

package rdpbridge

import (
	"context"
	"fmt"
	"image"
	"time"

	"goui/internal/w32"
)

// wake looks for a docking helper's tab and wakes it (see wakeHelper).
func (t *lineTyper) wake(ctx context.Context, posted, skipInUse bool) (bool, error) {
	return wakeHelper(ctx, t.wakeIO(), posted, skipInUse)
}

// prepare runs before a command's send clock starts, on a session already
// open: it waits while a person is using the remote session, and finds out
// that the helper has left the session and docked.
func (t *lineTyper) prepare(ctx context.Context) error {
	if !t.w.hasTab() {
		return nil
	}
	io := t.wakeIO()
	v := io.look()
	if v.Tab != nil && v.Tab.InUse {
		var err error
		if v, err = waitFree(ctx, io); err != nil {
			return err
		}
	}
	if v.Tab != nil && v.Tab.State == TabDocked {
		return ErrHelperLeft
	}
	return nil
}

func (t *lineTyper) wakeIO() wakeIO {
	return wakeIO{
		look:    t.lookForTab,
		inFront: t.fg.sessionForeground,
		keys: func(ctx context.Context, keys []uint16) error {
			_, err := t.sendWake(ctx, keys, InputFocusMessages, t.seeTab)
			return err
		},
		click: t.postTabClick,
		press: t.pressTab,
		now:   time.Now,
		sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		},
	}
}

// lookForTab captures the session once and reads the tab, and looks at the
// billboard.
func (t *lineTyper) lookForTab() wakeView {
	var v wakeView
	start := time.Now()
	t.w.look()
	t.w.mu.Lock()
	v.Board = t.w.seen.After(start)
	t.w.mu.Unlock()
	if img, err := t.w.capture.Capture(); err == nil {
		if s, box, ok := findTab(img); ok {
			v.Tab, v.Box = &s, box
			t.w.setTab(s)
		}
	}
	return v
}

// seeTab is the wake keys' gate: the tab must be on screen now.
func (t *lineTyper) seeTab(ctx context.Context) error {
	v := t.lookForTab()
	if v.Tab == nil {
		return ErrBillboardNotVisible
	}
	if v.Tab.InUse {
		return ErrSessionInUse
	}
	return nil
}

// tabScreenPoint is the screen point of the tab's click spot.
func (t *lineTyper) tabScreenPoint(box image.Rectangle) (w32.POINT, error) {
	rect, err := w32.GetWindowRect(t.fg.session)
	if err != nil {
		return w32.POINT{}, err
	}
	p := tabClickPoint(box)
	return w32.POINT{X: rect.Left + int32(p.X), Y: rect.Top + int32(p.Y)}, nil
}

// postTabClick posts a click on the tab with the focus technique, which leaves
// a session that is behind where it is.
func (t *lineTyper) postTabClick(ctx context.Context, box image.Rectangle) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.bg
	if err := waitWhilePaused(ctx); err != nil {
		return err
	}
	if err := d.beforePiece(ctx); err != nil {
		return err
	}
	at, err := t.tabScreenPoint(box)
	if err != nil {
		return err
	}
	pt, err := w32.ScreenToClient(d.input, at)
	if err != nil {
		return err
	}
	if !validInputTarget(d.session, d.input) {
		return fmt.Errorf("refusing to post a click: window %#x is not the input window of session %#x (stale handle?)", d.input, d.session)
	}
	inFront := d.sessionForeground()
	user := w32.GetForegroundWindow()
	w32.PostMessage(d.input, w32.WM_SETFOCUS, 0, 0)
	defer w32.PostMessage(d.input, w32.WM_KILLFOCUS, 0, 0)
	err = postClick(d.session, d.input, pt.X, pt.Y)
	if !inFront && d.sessionForeground() {
		giveForegroundBack(user)
	}
	return err
}

// pressTab clicks the tab with the real mouse, for a session in front or a
// foreground connection, behind the same gates as other input.
func (t *lineTyper) pressTab(ctx context.Context, box image.Rectangle) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := waitWhilePaused(ctx); err != nil {
		return err
	}
	if err := t.bg.beforePiece(ctx); err != nil {
		return err
	}
	if err := t.fg.Bring(); err != nil {
		return err
	}
	at, err := t.tabScreenPoint(box)
	if err != nil {
		return err
	}
	if err := t.fg.checkClickTarget(at.X, at.Y); err != nil {
		return err
	}
	Logf("host: click the helper's tab at %d,%d", at.X, at.Y)
	return w32.MouseClick(at.X, at.Y, "left", false)
}
