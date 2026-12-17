package automation

import (
	"context"
	"fmt"
	"strings"
	"time"

	"goui/internal/w32"
)

// ClickOptions controls a click action.
type ClickOptions struct {
	Button     string `json:"button,omitempty"` // left (default), right, middle
	Double     bool   `json:"double,omitempty"`
	Foreground bool   `json:"foreground,omitempty"`
	X          *int32 `json:"x,omitempty"` // screen coordinate
	Y          *int32 `json:"y,omitempty"` // screen coordinate
}

// ClickResult reports what a click did.
type ClickResult struct {
	Method  string   `json:"method"` // background, bm_click, foreground
	Window  Window   `json:"window"`
	Control *Control `json:"control,omitempty"`
	Point   Point    `json:"point"`
	Button  string   `json:"button"`
	Double  bool     `json:"double,omitempty"`
	Clicked bool     `json:"clicked"`
}

// Click clicks a control, a window, or screen coordinates. Background clicks
// post window messages (no foreground needed); foreground clicks are queued
// and use real SendInput after activating the window.
func (e *Engine) Click(ctx context.Context, winHwnd uintptr, ctrlQ *ControlQuery, opts ClickOptions) (ClickResult, error) {
	button := strings.ToLower(opts.Button)
	if button == "" {
		button = "left"
	}
	if button != "left" && button != "right" && button != "middle" {
		return ClickResult{}, fmt.Errorf("unknown button %q (use left, right or middle)", opts.Button)
	}
	if (opts.X == nil) != (opts.Y == nil) {
		return ClickResult{}, fmt.Errorf("x and y must be provided together")
	}

	var win Window
	var err error
	if winHwnd != 0 {
		win, err = e.WindowInfo(winHwnd)
		if err != nil {
			return ClickResult{}, err
		}
	}

	var ctrl *Control
	if ctrlQ != nil {
		if winHwnd == 0 {
			return ClickResult{}, fmt.Errorf("a window is required to resolve a control")
		}
		c, err := e.ResolveControl(winHwnd, *ctrlQ)
		if err != nil {
			return ClickResult{}, err
		}
		ctrl = &c
	}

	// Work out the screen point to click.
	var point Point
	switch {
	case ctrl != nil:
		p, err := controlCenterScreen(ctrl.HWND, ctrl.Rect)
		if err != nil {
			return ClickResult{}, err
		}
		point = p
	case opts.X != nil:
		point = Point{X: *opts.X, Y: *opts.Y}
	case winHwnd != 0:
		p, err := windowClientCenterScreen(winHwnd, win)
		if err != nil {
			return ClickResult{}, err
		}
		point = p
	default:
		return ClickResult{}, fmt.Errorf("nothing to click: provide a window, a control, or x/y screen coordinates")
	}

	result := ClickResult{
		Window:  win,
		Control: ctrl,
		Point:   point,
		Button:  button,
		Double:  opts.Double,
		Clicked: true,
	}

	forceForeground := opts.Foreground
	if winHwnd == 0 && ctrl == nil && opts.X != nil && !opts.Foreground {
		// A bare coordinate background click has no explicit window target;
		// find the window at that point.
		forceForeground = false
	}

	if forceForeground {
		root := winHwnd
		desc := fmt.Sprintf("foreground %s click at (%d,%d)", button, point.X, point.Y)
		p := point
		err := e.FG.Submit(ctx, root, desc, func() error {
			// Activation can restore/move the window, so recompute the target
			// point inside the foreground job when no explicit x/y was given.
			if opts.X == nil {
				if ctrl != nil {
					if cp, cerr := controlCenterScreen(ctrl.HWND, ctrl.Rect); cerr == nil {
						p = cp
					}
				} else if winHwnd != 0 {
					if wp, werr := windowClientCenterScreen(winHwnd, win); werr == nil {
						p = wp
					}
				}
			}
			return w32.MouseClick(p.X, p.Y, button, opts.Double)
		})
		if err != nil {
			return ClickResult{}, err
		}
		result.Point = p
		result.Method = "foreground"
		return result, nil
	}

	// Background click.
	target := winHwnd
	if ctrl != nil {
		target = ctrl.HWND
	} else if winHwnd == 0 {
		// Bare coordinate click: target the deepest window at the point.
		target = w32.WindowFromPoint(w32.POINT{X: point.X, Y: point.Y})
		if target == 0 {
			return ClickResult{}, fmt.Errorf("no window found at (%d,%d)", point.X, point.Y)
		}
	}
	if target == 0 {
		return ClickResult{}, fmt.Errorf("no target window for background click")
	}

	if ctrl != nil && ctrl.Class == "Button" && optionsNoPoint(opts) && button == "left" {
		// Standard buttons understand BM_CLICK even when the window is in the
		// background or partially hidden.
		if err := postBMClick(ctrl.HWND, opts.Double); err != nil {
			return ClickResult{}, err
		}
		result.Method = "bm_click"
		result.Clicked = true
		return result, nil
	}

	pt, err := w32.ScreenToClient(target, w32.POINT{X: point.X, Y: point.Y})
	if err != nil {
		return ClickResult{}, err
	}
	if err := postMouseClick(target, pt.X, pt.Y, button, opts.Double); err != nil {
		return ClickResult{}, err
	}
	result.Method = "background"
	result.Clicked = true
	return result, nil
}

func optionsNoPoint(o ClickOptions) bool { return o.X == nil && o.Y == nil }

func controlCenterScreen(hwnd uintptr, fallback Rect) (Point, error) {
	p, err := w32.ClientCenterScreen(hwnd)
	if err == nil {
		return Point{X: p.X, Y: p.Y}, nil
	}
	if fallback.Width() > 0 && fallback.Height() > 0 {
		return fallback.Center(), nil
	}
	return Point{}, fmt.Errorf("cannot determine screen position of control %#x", hwnd)
}

func windowClientCenterScreen(hwnd uintptr, win Window) (Point, error) {
	p, err := w32.ClientCenterScreen(hwnd)
	if err == nil {
		return Point{X: p.X, Y: p.Y}, nil
	}
	if win.Rect.Width() > 0 && win.Rect.Height() > 0 {
		return win.Rect.Center(), nil
	}
	return Point{}, fmt.Errorf("cannot determine screen position of window %#x", hwnd)
}

func makeLParam(x, y int32) uintptr {
	return uintptr(uint16(x)) | uintptr(uint16(y))<<16
}

func postBMClick(hwnd uintptr, double bool) error {
	if !w32.PostMessage(hwnd, w32.BM_CLICK, 0, 0) {
		return fmt.Errorf("PostMessage BM_CLICK failed for control %#x", hwnd)
	}
	if double {
		time.Sleep(60 * time.Millisecond)
		if !w32.PostMessage(hwnd, w32.BM_CLICK, 0, 0) {
			return fmt.Errorf("PostMessage BM_CLICK failed for control %#x", hwnd)
		}
	}
	return nil
}

func postMouseClick(hwnd uintptr, x, y int32, button string, double bool) error {
	lp := makeLParam(x, y)
	var downMsg, upMsg, dblMsg uint32
	var downWParam uintptr
	switch button {
	case "left":
		downMsg, upMsg, dblMsg, downWParam = w32.WM_LBUTTONDOWN, w32.WM_LBUTTONUP, w32.WM_LBUTTONDBLCLK, w32.MK_LBUTTON
	case "right":
		downMsg, upMsg, dblMsg, downWParam = w32.WM_RBUTTONDOWN, w32.WM_RBUTTONUP, w32.WM_RBUTTONDBLCLK, w32.MK_RBUTTON
	case "middle":
		downMsg, upMsg, dblMsg, downWParam = w32.WM_MBUTTONDOWN, w32.WM_MBUTTONUP, w32.WM_MBUTTONDBLCLK, w32.MK_MBUTTON
	}
	post := func(msg uint32, wp, lp uintptr) error {
		if !w32.PostMessage(hwnd, msg, wp, lp) {
			return fmt.Errorf("PostMessage %#x failed for window %#x", msg, hwnd)
		}
		return nil
	}
	if err := post(w32.WM_MOUSEMOVE, 0, lp); err != nil {
		return err
	}
	time.Sleep(8 * time.Millisecond)
	if err := post(downMsg, downWParam, lp); err != nil {
		return err
	}
	time.Sleep(15 * time.Millisecond)
	if err := post(upMsg, 0, lp); err != nil {
		return err
	}
	if double {
		time.Sleep(15 * time.Millisecond)
		if err := post(dblMsg, downWParam, lp); err != nil {
			return err
		}
		time.Sleep(15 * time.Millisecond)
		if err := post(upMsg, 0, lp); err != nil {
			return err
		}
	}
	return nil
}

// TextResult reports the result of a text-setting/typing action.
type TextResult struct {
	Method  string   `json:"method"` // wm_settext, background, foreground
	Window  Window   `json:"window,omitempty"`
	Control *Control `json:"control,omitempty"`
	Text    string   `json:"text,omitempty"`
	Submit  string   `json:"submit,omitempty"`
}

// SetText replaces a control's text with WM_SETTEXT in the background.
func (e *Engine) SetText(winHwnd uintptr, ctrlQ ControlQuery, text string) (TextResult, error) {
	win, err := e.WindowInfo(winHwnd)
	if err != nil {
		return TextResult{}, err
	}
	ctrl, err := e.ResolveControl(winHwnd, ctrlQ)
	if err != nil {
		return TextResult{}, err
	}
	if err := w32.SetTextMessage(ctrl.HWND, text, 1000); err != nil {
		return TextResult{}, err
	}
	if fresh, ferr := e.ControlInfo(ctrl.HWND); ferr == nil {
		ctrl = fresh
	}
	res := TextResult{Method: "wm_settext", Window: win, Control: &ctrl}
	res.Text = ctrl.Text
	return res, nil
}

// TypeOptions controls TypeText.
type TypeOptions struct {
	Append     bool `json:"append,omitempty"`
	Submit     bool `json:"submit,omitempty"`
	Foreground bool `json:"foreground,omitempty"`
}

// singleBackgroundEdit finds the only visible, enabled edit control in win,
// used for background typing when no control selector is given.
func (e *Engine) singleBackgroundEdit(winHwnd uintptr) (Control, error) {
	cs, err := e.Controls(winHwnd, ControlQuery{Type: "edit"}, false)
	if err != nil {
		return Control{}, err
	}
	var edits []Control
	for _, c := range cs {
		if c.Visible && c.Enabled && c.Rect.Width() > 0 && c.Rect.Height() > 0 {
			edits = append(edits, c)
		}
	}
	switch len(edits) {
	case 0:
		return Control{}, fmt.Errorf("no visible editable control found in window %#x; pass a control selector (e.g. control_hwnd) or set foreground=true", winHwnd)
	case 1:
		return edits[0], nil
	default:
		return Control{}, fmt.Errorf("window %#x has %d edit controls; pass a control selector to choose one (or set foreground=true)", winHwnd, len(edits))
	}
}

// TypeText enters text. By default it works in the background and never
// touches the foreground: with a control selector (or the window's single edit
// control) it sets the control's text through WM_SETTEXT. Set Foreground=true
// to activate the window and type with real SendInput instead.
func (e *Engine) TypeText(ctx context.Context, winHwnd uintptr, ctrlQ *ControlQuery, text string, opts TypeOptions) (TextResult, error) {
	var win Window
	var err error
	if winHwnd != 0 {
		win, err = e.WindowInfo(winHwnd)
		if err != nil {
			return TextResult{}, err
		}
	}
	var ctrl *Control
	if ctrlQ != nil {
		if winHwnd == 0 {
			return TextResult{}, fmt.Errorf("a window is required to resolve a control")
		}
		c, err := e.ResolveControl(winHwnd, *ctrlQ)
		if err != nil {
			return TextResult{}, err
		}
		ctrl = &c
	}

	if !opts.Foreground {
		if winHwnd == 0 {
			return TextResult{}, fmt.Errorf("no window to type into in the background; target a window (with a control selector or a single edit control) or set foreground=true to type into the current foreground window")
		}
		if ctrl == nil {
			c, err := e.singleBackgroundEdit(winHwnd)
			if err != nil {
				return TextResult{}, err
			}
			ctrl = &c
		}
		// Background: WM_SETTEXT with optional append.
		final := text
		if opts.Append {
			final = controlText(ctrl.HWND, ctrl.Class) + text
		}
		if err := w32.SetTextMessage(ctrl.HWND, final, 1000); err != nil {
			return TextResult{}, err
		}
		res := TextResult{Method: "background", Window: win, Control: ctrl}
		if opts.Submit {
			if method, err := submitBackground(winHwnd, ctrl.HWND); err == nil {
				res.Submit = method
			} else {
				res.Submit = "failed: " + err.Error()
			}
		}
		if fresh, ferr := e.ControlInfo(ctrl.HWND); ferr == nil {
			ctrl = &fresh
		}
		res.Control = ctrl
		res.Text = ctrl.Text
		return res, nil
	}

	desc := "type text"
	if winHwnd != 0 {
		desc = fmt.Sprintf("type text into window %#x", winHwnd)
	}
	err = e.FG.Submit(ctx, winHwnd, desc, func() error {
		if ctrl != nil {
			p, err := controlCenterScreen(ctrl.HWND, ctrl.Rect)
			if err != nil {
				return err
			}
			if err := w32.MouseClick(p.X, p.Y, "left", false); err != nil {
				return err
			}
			time.Sleep(35 * time.Millisecond)
			if ctrl != nil && !opts.Append {
				if err := w32.SendChord(w32.Chord{Modifiers: []uint16{w32.VK_CONTROL}, Key: 'A'}); err != nil {
					return err
				}
				time.Sleep(40 * time.Millisecond)
				if text == "" {
					if err := w32.SendKey(w32.VK_DELETE, true); err != nil {
						return err
					}
				}
			} else {
				// Move the caret to the end of the field.
				if err := w32.SendKey(w32.VK_END, true); err != nil {
					return err
				}
			}
		}
		if text != "" {
			if err := w32.SendText(text); err != nil {
				return err
			}
		}
		if opts.Submit {
			time.Sleep(15 * time.Millisecond)
			if err := w32.SendKey(w32.VK_RETURN, false); err != nil {
				return err
			}
		}
		// Let the target process finish processing the injected input before
		// the server reads the control back or starts the next action.
		time.Sleep(180 * time.Millisecond)
		return nil
	})
	if err != nil {
		return TextResult{}, err
	}
	res := TextResult{Method: "foreground", Window: win, Control: ctrl}
	if opts.Submit {
		res.Submit = "foreground_enter"
	}
	if ctrl != nil {
		if fresh, ferr := e.ControlInfo(ctrl.HWND); ferr == nil {
			ctrl = &fresh
			res.Control = ctrl
		}
		res.Text = ctrl.Text
	}
	return res, nil
}

// submitBackground tries to trigger the default/OK button (or posts Enter to
// the control) without stealing the foreground.
func submitBackground(winHwnd, ctrlHwnd uintptr) (string, error) {
	if winHwnd != 0 {
		cs, err := eControlsRaw(winHwnd)
		if err == nil {
			var fallback *Control
			for i := range cs {
				c := &cs[i]
				if !c.Visible || !c.Enabled || c.Class != "Button" {
					continue
				}
				style := w32.Style(c.HWND) & 0xF
				if style == 1 || c.ID == 1 { // BS_DEFPUSHBUTTON or IDOK
					if w32.PostMessage(c.HWND, w32.BM_CLICK, 0, 0) {
						return "default_button_bm_click", nil
					}
				}
				if c.ID == 1 && fallback == nil {
					fallback = c
				}
			}
			if fallback != nil {
				if w32.PostMessage(fallback.HWND, w32.BM_CLICK, 0, 0) {
					return "ok_button_bm_click", nil
				}
			}
		}
	}
	if ctrlHwnd != 0 {
		if err := w32.SendKeyBackground(ctrlHwnd, w32.VK_RETURN, false); err == nil {
			return "background_enter", nil
		}
	}
	return "", fmt.Errorf("could not submit in the background")
}

func eControlsRaw(winHwnd uintptr) ([]Control, error) {
	e := &Engine{}
	return e.Controls(winHwnd, ControlQuery{IncludeHidden: true}, true)
}

// KeyResult reports a key action.
type KeyResult struct {
	Method  string   `json:"method"`
	Window  Window   `json:"window,omitempty"`
	Control *Control `json:"control,omitempty"`
	Chord   string   `json:"chord"`
}

// Key sends a key chord such as "Enter", "Control+A", "Alt+F4". With a window
// and foreground=false it posts key messages in the background; otherwise it
// runs via the foreground queue with SendInput.
func (e *Engine) Key(ctx context.Context, winHwnd uintptr, ctrlQ *ControlQuery, chord string, foreground bool) (KeyResult, error) {
	c, err := w32.ParseChord(chord)
	if err != nil {
		return KeyResult{}, err
	}
	var win Window
	if winHwnd != 0 {
		win, err = e.WindowInfo(winHwnd)
		if err != nil {
			return KeyResult{}, err
		}
	}
	var ctrl *Control
	if ctrlQ != nil {
		if winHwnd == 0 {
			return KeyResult{}, fmt.Errorf("a window is required to resolve a control")
		}
		cc, err := e.ResolveControl(winHwnd, *ctrlQ)
		if err != nil {
			return KeyResult{}, err
		}
		ctrl = &cc
	}

	if !foreground {
		if winHwnd == 0 {
			return KeyResult{}, fmt.Errorf("no window to send keys to in the background; target a window or set foreground=true to send to the current foreground window")
		}
		target := winHwnd
		if ctrl != nil {
			target = ctrl.HWND
		}
		if err := w32.SendChordBackground(target, c); err != nil {
			return KeyResult{}, err
		}
		return KeyResult{Method: "background", Window: win, Control: ctrl, Chord: chord}, nil
	}

	desc := "key " + chord
	if winHwnd != 0 {
		desc += fmt.Sprintf(" in window %#x", winHwnd)
	}
	err = e.FG.Submit(ctx, winHwnd, desc, func() error {
		if ctrl != nil {
			p, err := controlCenterScreen(ctrl.HWND, ctrl.Rect)
			if err != nil {
				return err
			}
			if err := w32.MouseClick(p.X, p.Y, "left", false); err != nil {
				return err
			}
			time.Sleep(30 * time.Millisecond)
		}
		return w32.SendChord(c)
	})
	if err != nil {
		return KeyResult{}, err
	}
	return KeyResult{Method: "foreground", Window: win, Control: ctrl, Chord: chord}, nil
}

// ScrollOptions controls mouse-wheel scrolling.
type ScrollOptions struct {
	// Delta is in wheel notches; positive scrolls up, negative down.
	Delta      int32  `json:"delta,omitempty"`
	Foreground bool   `json:"foreground,omitempty"`
	X          *int32 `json:"x,omitempty"`
	Y          *int32 `json:"y,omitempty"`
}

// ScrollResult reports a scroll action.
type ScrollResult struct {
	Method string `json:"method"`
	Window Window `json:"window,omitempty"`
	Point  Point  `json:"point"`
	Delta  int32  `json:"delta"`
}

// Scroll scrolls the mouse wheel over a window (background via
// WM_MOUSEWHEEL or foreground via SendInput).
func (e *Engine) Scroll(ctx context.Context, winHwnd uintptr, opts ScrollOptions) (ScrollResult, error) {
	delta := opts.Delta
	if delta == 0 {
		delta = -3 // default: three notches down
	}
	wheelDelta := delta * 120
	var win Window
	var err error
	if winHwnd != 0 {
		win, err = e.WindowInfo(winHwnd)
		if err != nil {
			return ScrollResult{}, err
		}
	}
	var point Point
	switch {
	case opts.X != nil && opts.Y != nil:
		point = Point{X: *opts.X, Y: *opts.Y}
	case winHwnd != 0:
		p, err := windowClientCenterScreen(winHwnd, win)
		if err != nil {
			return ScrollResult{}, err
		}
		point = p
	default:
		p, err := w32.CursorPos()
		if err != nil {
			return ScrollResult{}, err
		}
		point = Point{X: p.X, Y: p.Y}
	}

	if !opts.Foreground {
		if winHwnd == 0 {
			return ScrollResult{}, fmt.Errorf("no window to scroll in the background; target a window or set foreground=true to scroll at the cursor/coordinates in the foreground")
		}
		wparam := uintptr(uint16(wheelDelta)) << 16
		lparam := uintptr(uint16(point.X)) | uintptr(uint16(point.Y))<<16
		if !w32.PostMessage(winHwnd, w32.WM_MOUSEWHEEL, wparam, lparam) {
			return ScrollResult{}, fmt.Errorf("PostMessage WM_MOUSEWHEEL failed for %#x", winHwnd)
		}
		return ScrollResult{Method: "background", Window: win, Point: point, Delta: delta}, nil
	}

	err = e.FG.Submit(ctx, winHwnd, "mouse wheel", func() error {
		if !w32.SetCursorPos(point.X, point.Y) {
			return fmt.Errorf("SetCursorPos(%d,%d) failed", point.X, point.Y)
		}
		time.Sleep(10 * time.Millisecond)
		return w32.MouseWheel(wheelDelta)
	})
	if err != nil {
		return ScrollResult{}, err
	}
	return ScrollResult{Method: "foreground", Window: win, Point: point, Delta: delta}, nil
}
