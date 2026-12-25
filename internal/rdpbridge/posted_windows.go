//go:build windows

package rdpbridge

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"goui/internal/w32"
)

// validInputExe reports whether exe is a Remote Desktop client.
func validInputExe(exe string) bool {
	return strings.EqualFold(exe, "mstsc.exe") || strings.EqualFold(exe, "msrdc.exe")
}

// remoteClient names the remote desktop client that owns the input window,
// as the key of the technique memory: its executable and file version, such
// as "mstsc.exe 10.0.26100.1". A client update starts the ladder over.
func remoteClient(input uintptr) string {
	path := w32.ProcessPath(w32.WindowPID(input))
	if path == "" {
		return ""
	}
	name := strings.ToLower(filepath.Base(path))
	if v := w32.FileVersion(path); v != "" {
		return name + " " + v
	}
	return name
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

// postedTechniqueFor is the technique used for one posted piece. With the
// session in front its client already has keyboard focus: the fake focus of
// focus and attach is left out, because the WM_KILLFOCUS posted after the keys
// would tell a client that really has focus that it lost it, and plain posting
// works there (section 11 of the plan).
func postedTechniqueFor(t InputTechnique, sessionInFront bool) InputTechnique {
	if t == InputTechniqueAuto {
		t = InputFocusMessages // a request, never posted as such
	}
	if sessionInFront && (t == InputFocusMessages || t == InputAttachFocus) {
		return InputPost
	}
	return t
}

// deliverKeyMessage sends one key message with the given technique.
func deliverKeyMessage(tech InputTechnique, hwnd uintptr, msg uint32, vk uint16, lp uintptr) bool {
	if tech == InputSendTimeout {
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
//
// Before every key it checks that no modifier is held on the local keyboard,
// and stops with ErrModifierHeld if one is: the client could combine the
// posted key with it.
func postTextKeys(session, hwnd uintptr, text string, delay time.Duration, technique InputTechnique) error {
	if !validInputTarget(session, hwnd) {
		return fmt.Errorf("refusing to post keys: window %#x is not the input window of session %#x (stale handle?)", hwnd, session)
	}
	return postKeys(hwnd, text, delay, postedTechniqueFor(technique, w32.IsForegroundWindow(session)))
}

// postKeys posts text to hwnd with tech, as postTextKeys describes, without
// checking that hwnd is a session's input window. Only postTextKeys, the decoy
// probes and tests that post to goui's own windows call it.
func postKeys(hwnd uintptr, text string, delay time.Duration, tech InputTechnique) error {
	return postKeysChecked(hwnd, text, delay, tech, true)
}

// postKeysChecked is postKeys; checkModifiers false posts even while a
// modifier is held, which only the modifier-bleed probe (#10) does on purpose.
func postKeysChecked(hwnd uintptr, text string, delay time.Duration, tech InputTechnique, checkModifiers bool) error {
	if tech == InputTechniqueAuto {
		tech = InputFocusMessages // auto is a request; the connect resolves it, this is a safety net
	}
	cleanup, err := focusForPost(tech, hwnd)
	if err != nil {
		return err
	}
	defer cleanup()
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if tech == InputChar {
		for _, r := range text {
			if r == '\r' {
				continue
			}
			if checkModifiers && w32.AnyModifierHeld() {
				return ErrModifierHeld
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
		if checkModifiers && w32.AnyModifierHeld() {
			return ErrModifierHeld
		}
		down, up := keyMessages(vk)
		if !deliverKeyMessage(tech, hwnd, w32.WM_KEYDOWN, vk, down) {
			return fmt.Errorf("PostMessage WM_KEYDOWN failed for window %#x", hwnd)
		}
		if !deliverKeyMessage(tech, hwnd, w32.WM_KEYUP, vk, up) {
			return fmt.Errorf("PostMessage WM_KEYUP failed for window %#x", hwnd)
		}
		if delay > 0 {
			time.Sleep(delay)
		}
	}
	return nil
}

// focusForPost gives hwnd the focus tech needs before keys are posted to it,
// and returns what undoes that.
func focusForPost(tech InputTechnique, hwnd uintptr) (cleanup func(), err error) {
	switch tech {
	case InputFocusMessages:
		w32.PostMessage(hwnd, w32.WM_SETFOCUS, 0, 0)
		return func() { w32.PostMessage(hwnd, w32.WM_KILLFOCUS, 0, 0) }, nil
	case InputAttachFocus:
		restore, ok := w32.FocusWindow(hwnd)
		if !ok {
			return nil, fmt.Errorf("could not attach to the input window's thread")
		}
		return restore, nil
	}
	return func() {}, nil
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
	session uintptr      // the top-level remote desktop session window
	input   uintptr      // its input window (IHWindowClass), which receives the posts
	tech    atomic.Int32 // InputTechnique: how the keys are delivered, set at connect
	w       *codeWatcher
}

func (p *postedDelivery) technique() InputTechnique     { return InputTechnique(p.tech.Load()) }
func (p *postedDelivery) setTechnique(t InputTechnique) { p.tech.Store(int32(t)) }

// sessionTechnique is the technique a connection attempt starts with. A
// background attempt uses the one it was asked for, or focus for auto until
// the connect picks one (startTechnique, the ladder). A foreground connection
// posts only its goodbye, while the session is behind (postLine), so it uses
// the one measured to work there, whatever was asked for: an auto connection
// that fell back may have asked for one that just failed.
func sessionTechnique(background bool, requested InputTechnique) InputTechnique {
	if background && requested != InputTechniqueAuto {
		return requested
	}
	return InputFocusMessages
}

func (p *postedDelivery) posted() bool { return true }

// bring does nothing: background input leaves the session where it is.
func (p *postedDelivery) bring() error { return nil }

func (p *postedDelivery) sessionForeground() bool { return w32.IsForegroundWindow(p.session) }

func (p *postedDelivery) send(piece string, delay time.Duration) error {
	return postTextKeys(p.session, p.input, piece, delay, p.technique())
}

// focus waits for the code to show the billboard focused and idle (black),
// without clicking. Posted keys go straight to the input window, so they need
// no local keyboard focus, and the helper takes the remote focus back by itself
// once the remote has been idle for its -focus-idle (5 s, checked every
// -focus-interval, 5 s): the 12 s wait covers one such cycle and a capture. A
// yellow code (a task is running) is waited out up to busyWait, as in the
// foreground. Keys are never posted into a red code: they would count as remote
// input and put off the helper's retake.
func (p *postedDelivery) focus(ctx context.Context, start time.Time) error {
	if err := p.w.waitBlack(ctx, start, 12*time.Second, nil); err != nil {
		Logf("host: %v", err)
		return err
	}
	return nil
}

// beforePiece runs the gates of plan section 13.8 before every piece: it waits
// for held modifiers to be released and, with the session in front, for the
// local keyboard and mouse to be idle, so posted keys neither combine with a
// held key nor interleave with what the user types into the session. Either
// wait refuses the line (retryable) when it runs out. postTextKeys checks the
// modifiers again before every key.
func (p *postedDelivery) beforePiece(ctx context.Context) error {
	if err := w32.WaitModifiersReleased(ctx, modifierWait); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		Logf("host: %v", ErrModifierHeld)
		return ErrModifierHeld
	}
	if w32.IsForegroundWindow(p.session) {
		if err := waitLocalQuiet(ctx, w32.IdleTime, inFrontQuiet, inFrontWait, 50*time.Millisecond); err != nil {
			if errors.Is(err, ErrLocalInputActive) {
				Logf("host: %v", err)
			}
			return err
		}
	}
	return nil
}

// refocus is never used in background mode (retryWaitsForFocus): the line is
// given up and the link retries it, instead of falling back to a real click.
func (p *postedDelivery) refocus(ctx context.Context) error { return ErrBillboardNotFocused }

// postClickCode posts a left click at the code's position to the session's
// input window instead of moving the real mouse there (background mode). The
// input window's handle is validated before anything is posted. With the focus
// technique the click is wrapped in WM_SETFOCUS ... WM_KILLFOCUS, as keys are
// (13.3): the client forwards input only while it believes it has focus. Other
// techniques post it plain (attach would bring the session forward).
//
// Typing no longer uses it (focus waits instead). It is kept for probe 7b
// (plan 13.3, ProbeClickWhileRed), which decides whether a posted click can
// give the billboard focus while the session is behind; if it cannot, this
// goes.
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
	if postedTechniqueFor(p.technique(), p.sessionForeground()) == InputFocusMessages {
		w32.PostMessage(p.input, w32.WM_SETFOCUS, 0, 0)
		defer w32.PostMessage(p.input, w32.WM_KILLFOCUS, 0, 0)
	}
	return postClick(p.session, p.input, pt.X, pt.Y)
}
