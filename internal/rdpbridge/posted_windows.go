//go:build windows

package rdpbridge

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"goui/internal/w32"
)

// validInputExe reports whether exe is a Remote Desktop client.
func validInputExe(exe string) bool {
	return strings.EqualFold(exe, "mstsc.exe") || strings.EqualFold(exe, "msrdc.exe")
}

// validInputTarget reports whether hwnd is still the input window of session.
// Handles are recycled: posting to a stale one types into whatever window owns
// it now, so every posted batch checks first (process, class and session root).
func validInputTarget(session, hwnd uintptr) bool {
	if session == 0 || hwnd == 0 || !w32.IsWindow(hwnd) || !w32.IsWindow(session) {
		return false
	}
	if !strings.EqualFold(w32.ClassName(hwnd), "IHWindowClass") {
		return false
	}
	if !validInputExe(w32.ProcessName(w32.WindowPID(hwnd))) {
		return false
	}
	return w32.RootWindow(hwnd) == w32.RootWindow(session)
}

// InputTechnique is how posted key messages are delivered (probe rows #4-#6).
type InputTechnique int

const (
	InputPost          InputTechnique = iota // plain PostMessage (the default)
	InputFocusMessages                       // WM_SETFOCUS before, WM_KILLFOCUS after
	InputAttachFocus                         // AttachThreadInput + SetFocus around the post
	InputSendTimeout                         // synchronous SendMessageTimeout
	InputChar                                // WM_CHAR per rune (known not to reach RDP; regression row)
)

var inputTechnique atomic.Int32

// The background default is focus messages: the probe showed plain posting
// does not reach the helper while the session is behind.
func init() { inputTechnique.Store(int32(InputFocusMessages)) }

// SetInputTechnique selects how posted keys are delivered.
func SetInputTechnique(t InputTechnique) { inputTechnique.Store(int32(t)) }

// CurrentInputTechnique returns the selected technique.
func CurrentInputTechnique() InputTechnique { return InputTechnique(inputTechnique.Load()) }

// String names the technique.
func (t InputTechnique) String() string {
	switch t {
	case InputPost:
		return "post"
	case InputAttachFocus:
		return "attach"
	case InputSendTimeout:
		return "sendtimeout"
	case InputChar:
		return "char"
	}
	return "focus"
}

// ParseInputTechnique reads a technique name (post, focus, attach, sendtimeout,
// char); empty means the default, focus.
func ParseInputTechnique(s string) (InputTechnique, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "focus":
		return InputFocusMessages, nil
	case "post":
		return InputPost, nil
	case "attach":
		return InputAttachFocus, nil
	case "sendtimeout":
		return InputSendTimeout, nil
	case "char":
		return InputChar, nil
	}
	return InputFocusMessages, fmt.Errorf("unknown input technique %q (post, focus, attach, sendtimeout, char)", s)
}

// deliverKeyMessage sends one key message with the selected technique.
func deliverKeyMessage(hwnd uintptr, msg uint32, vk uint16, lp uintptr) bool {
	if CurrentInputTechnique() == InputSendTimeout {
		// SMTO_ABORTIFHUNG|SMTO_BLOCK, 1s: a hung client must not hang goui.
		_, ok := w32.SendMessageTimeout(hwnd, msg, uintptr(vk), lp, 0x0002|0x0001, 1000)
		return ok
	}
	return w32.PostMessage(hwnd, msg, uintptr(vk), lp)
}

// keyFor maps a rune to the virtual key of an unshifted key press, or 0.
func keyFor(r rune) uint16 {
	switch {
	case r >= 'a' && r <= 'z':
		return uint16(r) - 'a' + 'A'
	case r >= 'A' && r <= 'Z':
		return uint16(r)
	case r >= '0' && r <= '9':
		return uint16(r)
	case r == ' ':
		return w32.VK_SPACE
	case r == '\n':
		return w32.VK_RETURN
	}
	return 0
}

// keyMessages is the posted down/up lParam pair for one key.
func keyMessages(vk uint16) (down, up uintptr) {
	down = w32.KeyMessageLParam(vk)
	return down, down | 0xC0000000 // bits 30/31: previous state, key up
}

// postTextKeys posts text as WM_KEYDOWN/WM_KEYUP key messages with scan codes,
// which is how background input reaches a window. Only unshifted keys are
// sent: lowercase letters, digits, space and Enter. The helper decodes lines
// case-insensitively for exactly this reason (HelloCapLowerLines).
func postTextKeys(session, hwnd uintptr, text string, delay time.Duration) error {
	if !validInputTarget(session, hwnd) {
		return fmt.Errorf("refusing to post keys: window %#x is not the input window of session %#x (stale handle?)", hwnd, session)
	}
	cleanup := func() {}
	switch CurrentInputTechnique() {
	case InputFocusMessages:
		w32.PostMessage(hwnd, w32.WM_SETFOCUS, 0, 0)
		cleanup = func() { w32.PostMessage(hwnd, w32.WM_KILLFOCUS, 0, 0) }
	case InputAttachFocus:
		restore, ok := w32.FocusWindow(hwnd)
		if !ok {
			return fmt.Errorf("could not attach to the input window's thread")
		}
		cleanup = restore
	}
	defer cleanup()
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if CurrentInputTechnique() == InputChar {
		for _, r := range text {
			if r == '\r' {
				continue
			}
			if !w32.PostMessage(hwnd, 0x0102 /* WM_CHAR */, uintptr(r), 0) {
				return fmt.Errorf("PostMessage WM_CHAR failed for window %#x", hwnd)
			}
			if delay > 0 {
				time.Sleep(delay)
			}
		}
		return nil
	}
	for _, r := range strings.ToLower(text) {
		if r == '\r' {
			continue
		}
		vk := keyFor(r)
		if vk == 0 {
			return fmt.Errorf("cannot post rune %q: only letters, digits, space and Enter are supported", r)
		}
		down, up := keyMessages(vk)
		if !deliverKeyMessage(hwnd, w32.WM_KEYDOWN, vk, down) {
			return fmt.Errorf("PostMessage WM_KEYDOWN failed for window %#x", hwnd)
		}
		if !deliverKeyMessage(hwnd, w32.WM_KEYUP, vk, up) {
			return fmt.Errorf("PostMessage WM_KEYUP failed for window %#x", hwnd)
		}
		if delay > 0 {
			time.Sleep(delay)
		}
	}
	return nil
}

// clickLParam packs client coordinates the way mouse messages carry them.
func clickLParam(x, y int32) uintptr {
	return uintptr(uint16(x)) | uintptr(uint16(y))<<16
}

// postClick posts a left click at the given client coordinates of hwnd.
func postClick(session, hwnd uintptr, x, y int32) error {
	if !validInputTarget(session, hwnd) {
		return fmt.Errorf("refusing to post a click: window %#x is not the input window of session %#x (stale handle?)", hwnd, session)
	}
	cr, err := w32.GetClientRect(hwnd)
	if err != nil {
		return err
	}
	if !pointInClient(x, y, cr, 0) {
		return fmt.Errorf("refusing to post a click at %d,%d: outside the input window's %dx%d client area", x, y, cr.Width(), cr.Height())
	}
	lp := clickLParam(x, y)
	for _, msg := range []struct {
		id uint32
		wp uintptr
	}{
		{w32.WM_MOUSEMOVE, 0},
		{w32.WM_LBUTTONDOWN, w32.MK_LBUTTON},
		{w32.WM_LBUTTONUP, 0},
	} {
		if !w32.PostMessage(hwnd, msg.id, msg.wp, lp) {
			return fmt.Errorf("PostMessage %#x failed for window %#x", msg.id, hwnd)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// postedDelivery types by posting key messages to the session's input window
// (background input): the session stays where it is and the real mouse and
// keyboard are not used.
type postedDelivery struct {
	session uintptr // the top-level remote desktop session window
	input   uintptr // its input window (IHWindowClass), which receives the posts
	w       *codeWatcher
}

func (p *postedDelivery) posted() bool { return true }

// bring does nothing: background input leaves the session where it is.
func (p *postedDelivery) bring() error { return nil }

func (p *postedDelivery) sessionForeground() bool { return w32.IsForegroundWindow(p.session) }

func (p *postedDelivery) send(piece string, delay time.Duration) error {
	return postTextKeys(p.session, p.input, piece, delay)
}

// focus posts a click on the code to the input window instead of moving the
// real mouse there. Local keyboard focus is not needed, and nothing waits for
// the code to turn black here: the first-piece gate requires a fresh black
// sighting before anything is typed.
func (p *postedDelivery) focus(ctx context.Context, start time.Time) error {
	return p.postClickCode()
}

// refocus is never used in background mode (retryWaitsForFocus): the line is
// given up and the link retries it, instead of falling back to a real click.
func (p *postedDelivery) refocus(ctx context.Context) error { return ErrBillboardNotFocused }

// postClickCode posts a left click at the code's position to the session's
// input window instead of moving the real mouse there (background mode). The
// input window's handle is validated before anything is posted.
func (p *postedDelivery) postClickCode() error {
	// Refresh the code position right before clicking: a stale box is how a
	// click ends up beside the board.
	p.w.look()
	box := p.w.box()
	if box.Empty() {
		return nil
	}
	rect, err := w32.GetWindowRect(p.session)
	if err != nil {
		return err
	}
	cx, cy := clickOffset(box)
	pt, err := w32.ScreenToClient(p.input, w32.POINT{X: rect.Left + int32(cx), Y: rect.Top + int32(cy)})
	if err != nil {
		return err
	}
	Logf("host: posted click at %d,%d (input %#x) for code %v", pt.X, pt.Y, p.input, box)
	return postClick(p.session, p.input, pt.X, pt.Y)
}
