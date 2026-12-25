//go:build windows

package w32

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseEventLeftDown   = 0x0002
	mouseEventLeftUp     = 0x0004
	mouseEventRightDown  = 0x0008
	mouseEventRightUp    = 0x0010
	mouseEventMiddleDown = 0x0020
	mouseEventMiddleUp   = 0x0040
	mouseEventWheel      = 0x0800

	keyEventExtended = 0x0001
	keyEventKeyUp    = 0x0002
	keyEventUnicode  = 0x0004
)

var ptrSize = func() int {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		return 8
	}
	return 4
}()

// PostMouseClick posts mouse move/down/up messages to hwnd at client
// coordinates (x, y) without taking the foreground. double adds a second
// down/up pair with a double-click message.
func PostMouseClick(hwnd uintptr, x, y int32, button string, double bool) error {
	lp := uintptr(uint16(x)) | uintptr(uint16(y))<<16
	var downMsg, upMsg, dblMsg uint32
	var downWParam uintptr
	switch button {
	case "left":
		downMsg, upMsg, dblMsg, downWParam = WM_LBUTTONDOWN, WM_LBUTTONUP, WM_LBUTTONDBLCLK, MK_LBUTTON
	case "right":
		downMsg, upMsg, dblMsg, downWParam = WM_RBUTTONDOWN, WM_RBUTTONUP, WM_RBUTTONDBLCLK, MK_RBUTTON
	case "middle":
		downMsg, upMsg, dblMsg, downWParam = WM_MBUTTONDOWN, WM_MBUTTONUP, WM_MBUTTONDBLCLK, MK_MBUTTON
	default:
		return fmt.Errorf("unknown mouse button %q", button)
	}
	post := func(msg uint32, wp, lp uintptr) error {
		if !PostMessage(hwnd, msg, wp, lp) {
			return fmt.Errorf("PostMessage %#x failed for window %#x", msg, hwnd)
		}
		return nil
	}
	if err := post(WM_MOUSEMOVE, 0, lp); err != nil {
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

// PostText posts WM_CHAR for each rune of text to hwnd, optionally followed by
// Enter. It does not take the foreground; the target app routes the characters
// to its focused control.
func PostText(hwnd uintptr, text string, submit bool) error {
	for _, r := range text {
		if !PostMessage(hwnd, WM_CHAR, uintptr(r), 0) {
			return fmt.Errorf("PostMessage WM_CHAR failed for window %#x", hwnd)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if submit {
		if err := SendKeyBackground(hwnd, VK_RETURN, false); err != nil {
			return err
		}
	}
	return nil
}

// PostPasteText types multi-line text into hwnd in the background: each UTF-16
// code unit is posted as WM_CHAR (so the target's keyboard layout does not
// reinterpret it), "\n" and "\r\n" become Enter and "\t" becomes Tab. delay is
// the pause after each character. It stops early when stop returns true.
func PostPasteText(hwnd uintptr, text string, delay time.Duration, stop func() bool) error {
	for i, r := range text {
		if stop != nil && stop() {
			return errors.New("paste cancelled")
		}
		switch r {
		case '\r':
			if i+1 < len(text) && text[i+1] == '\n' {
				continue // the \n that follows sends Enter
			}
			fallthrough
		case '\n':
			if err := SendKeyBackground(hwnd, VK_RETURN, false); err != nil {
				return err
			}
		case '\t':
			if err := SendKeyBackground(hwnd, VK_TAB, false); err != nil {
				return err
			}
		default:
			for _, u := range utf16.Encode([]rune{r}) {
				if !PostMessage(hwnd, WM_CHAR, uintptr(u), 1) {
					return fmt.Errorf("PostMessage WM_CHAR failed for window %#x", hwnd)
				}
			}
		}
		time.Sleep(delay)
	}
	return nil
}

func inputSize() int {
	if ptrSize == 8 {
		return 40
	}
	return 28
}

func newInput(typ uint32) []byte {
	b := make([]byte, inputSize())
	binary.LittleEndian.PutUint32(b[0:], typ)
	return b
}

func inputUnionOffset() int {
	if ptrSize == 8 {
		return 8
	}
	return 4
}

func putMouseInput(b []byte, dx, dy int32, mouseData, flags uint32) {
	base := inputUnionOffset()
	binary.LittleEndian.PutUint32(b[base:], uint32(dx))
	binary.LittleEndian.PutUint32(b[base+4:], uint32(dy))
	binary.LittleEndian.PutUint32(b[base+8:], mouseData)
	binary.LittleEndian.PutUint32(b[base+12:], flags)
}

func putKeyInput(b []byte, vk, scan uint16, flags uint32) {
	base := inputUnionOffset()
	binary.LittleEndian.PutUint16(b[base:], vk)
	binary.LittleEndian.PutUint16(b[base+2:], scan)
	binary.LittleEndian.PutUint32(b[base+4:], flags)
}

func putKeyInputAt(b []byte, off int, vk, scan uint16, flags uint32) {
	base := off + inputUnionOffset()
	binary.LittleEndian.PutUint32(b[off:], inputKeyboard)
	binary.LittleEndian.PutUint16(b[base:], vk)
	binary.LittleEndian.PutUint16(b[base+2:], scan)
	binary.LittleEndian.PutUint32(b[base+4:], flags)
}

func sendInput(b []byte) error {
	return sendInputs(b, len(b), 1)
}

func sendInputs(b []byte, size, count int) error {
	r, _, err := procSendInput.Call(uintptr(count), uintptr(pointerOf(b)), uintptr(size))
	injected()
	if int(r) != count {
		return fmt.Errorf("SendInput failed: %v", err)
	}
	return nil
}

func pointerOf(b []byte) uintptr {
	if len(b) == 0 {
		return 0
	}
	return uintptr(unsafe.Pointer(&b[0]))
}

// MouseClick moves the real cursor to screen coordinates (x, y) and performs a
// foreground mouse click using SendInput.
func MouseClick(x, y int32, button string, double bool) error {
	if err := interrupted(); err != nil {
		return fmt.Errorf("%w; the click was not made", err)
	}
	if !SetCursorPos(x, y) {
		return fmt.Errorf("SetCursorPos(%d, %d) failed", x, y)
	}
	time.Sleep(15 * time.Millisecond)
	var down, up uint32
	switch button {
	case "", "left":
		down, up = mouseEventLeftDown, mouseEventLeftUp
	case "right":
		down, up = mouseEventRightDown, mouseEventRightUp
	case "middle":
		down, up = mouseEventMiddleDown, mouseEventMiddleUp
	default:
		return fmt.Errorf("unknown mouse button %q (use left, right or middle)", button)
	}
	click := func() error {
		b := newInput(inputMouse)
		putMouseInput(b, 0, 0, 0, down)
		if err := sendInput(b); err != nil {
			return err
		}
		time.Sleep(18 * time.Millisecond)
		b = newInput(inputMouse)
		putMouseInput(b, 0, 0, 0, up)
		return sendInput(b)
	}
	if err := click(); err != nil {
		return err
	}
	if double {
		time.Sleep(70 * time.Millisecond)
		if err := click(); err != nil {
			return err
		}
	}
	return nil
}

// MouseWheel sends wheel input; delta is in multiples of WHEEL_DELTA (120),
// positive scrolls up.
func MouseWheel(delta int32) error {
	b := newInput(inputMouse)
	putMouseInput(b, 0, 0, uint32(delta), mouseEventWheel)
	return sendInput(b)
}

func mapScan(vk uint16) uint16 {
	r, _, _ := procMapVirtualKeyW.Call(uintptr(vk), 0)
	return uint16(r & 0xff)
}

// KeyEvent sends a single virtual-key press or release with SendInput.
func KeyEvent(vk uint16, extended, keyup bool) error {
	flags := uint32(0)
	if extended {
		flags |= keyEventExtended
	}
	if keyup {
		flags |= keyEventKeyUp
	}
	b := newInput(inputKeyboard)
	putKeyInput(b, vk, mapScan(vk), flags)
	return sendInput(b)
}

// SendChord presses modifiers and key in order, then releases them in reverse.
func SendChord(c Chord) error {
	if err := interrupted(); err != nil {
		return fmt.Errorf("%w; the keys were not sent", err)
	}
	for _, m := range c.Modifiers {
		ext := m == VK_LWIN || m == VK_RWIN
		if err := KeyEvent(m, ext, false); err != nil {
			return err
		}
	}
	if err := KeyEvent(c.Key, c.Extended, false); err != nil {
		return err
	}
	time.Sleep(12 * time.Millisecond)
	if err := KeyEvent(c.Key, c.Extended, true); err != nil {
		return err
	}
	for i := len(c.Modifiers) - 1; i >= 0; i-- {
		m := c.Modifiers[i]
		ext := m == VK_LWIN || m == VK_RWIN
		if err := KeyEvent(m, ext, true); err != nil {
			return err
		}
	}
	return nil
}

// SendKey sends a single named key press (not a chord).
func SendKey(vk uint16, extended bool) error {
	if err := interrupted(); err != nil {
		return fmt.Errorf("%w; the key was not sent", err)
	}
	if err := KeyEvent(vk, extended, false); err != nil {
		return err
	}
	time.Sleep(10 * time.Millisecond)
	return KeyEvent(vk, extended, true)
}

func sendUnicodeUnit(unit uint16, keyup bool) error {
	flags := uint32(keyEventUnicode)
	if keyup {
		flags |= keyEventKeyUp
	}
	b := newInput(inputKeyboard)
	putKeyInput(b, 0, unit, flags)
	return sendInput(b)
}

// sendUnicodeChar posts a complete key-down/key-up pair for one UTF-16 code
// unit in a single SendInput call so the pair cannot be split or reordered.
func sendUnicodeChar(unit uint16) error {
	size := inputSize()
	b := make([]byte, size*2)
	putKeyInputAt(b, 0, 0, unit, keyEventUnicode)
	putKeyInputAt(b, size, 0, unit, keyEventUnicode|keyEventKeyUp)
	return sendInputs(b, size, 2)
}

// SendText types literal text using Unicode SendInput events. Newlines become
// Enter and tabs become Tab. A small pause between characters gives the target
// application's message loop time to process each keystroke; without it,
// RichEdit/Notepad and other controls drop or reorder injected characters.
func SendText(text string) error { return SendTextDelay(text, 8*time.Millisecond) }

// SendTextDelay is SendText with a chosen pause after each character. A longer
// pause is safer for a remote desktop client that can drop keys sent too fast;
// a shorter one types faster.
func SendTextDelay(text string, perChar time.Duration) error {
	for i, r := range []rune(text) {
		if err := interrupted(); err != nil {
			return fmt.Errorf("%w; %d of %d characters were typed", err, i, len([]rune(text)))
		}
		switch r {
		case '\n':
			if err := SendKey(VK_RETURN, false); err != nil {
				return err
			}
			time.Sleep(10 * time.Millisecond)
		case '\t':
			if err := SendKey(VK_TAB, false); err != nil {
				return err
			}
			time.Sleep(10 * time.Millisecond)
		case '\r':
			// ignore; \r\n is handled by the \n case
		default:
			units := utf16.Encode([]rune{r})
			for _, u := range units {
				if err := sendUnicodeChar(u); err != nil {
					return err
				}
				time.Sleep(perChar)
			}
		}
	}
	return nil
}

// Focus messages and a focus helper for background input probes.
const (
	WM_SETFOCUS  = 0x0007
	WM_KILLFOCUS = 0x0008
)

// FocusWindow attaches to hwnd's input queue (when needed) and gives it
// keyboard focus. It returns a restore function and whether it worked. The OS
// thread is locked while attached (AttachThreadInput is per thread) and a hung
// target is refused instead of blocking goui.
func FocusWindow(hwnd uintptr) (func(), bool) {
	tid, _, _ := procGetWindowThreadProcessID.Call(hwnd)
	if tid == 0 {
		return func() {}, false
	}
	// Never attach to a thread that is not pumping messages: the attach would
	// block this process until it does.
	if _, ok := SendMessageTimeout(hwnd, 0x0000 /* WM_NULL */, 0, 0, 0x0002|0x0001, 200); !ok {
		return func() {}, false
	}
	runtime.LockOSThread()
	locked := true
	unlock := func() {
		if locked {
			runtime.UnlockOSThread()
			locked = false
		}
	}
	cur, _, _ := procGetCurrentThreadID.Call()
	attached := false
	if cur != tid {
		r, _, _ := procAttachThreadInput.Call(cur, tid, 1)
		if r == 0 {
			unlock()
			return func() {}, false
		}
		attached = true
	}
	procSetFocus.Call(hwnd)
	return func() {
		if attached {
			procAttachThreadInput.Call(cur, tid, 0)
		}
		unlock()
	}, true
}

// ScanCode maps a virtual key to its scan code, for posted key messages.
func ScanCode(vk uint16) uint16 {
	r, _, _ := procMapVirtualKeyW.Call(uintptr(vk), 0)
	return uint16(r)
}

// KeyMessageLParam builds the lParam for WM_KEYDOWN / WM_KEYUP.
func KeyMessageLParam(vk uint16) uintptr {
	scan, _, _ := procMapVirtualKeyW.Call(uintptr(vk), 0)
	lp := uintptr(1) | (scan&0xff)<<16
	if isExtendedVK(vk) {
		lp |= 1 << 24
	}
	return lp
}

func postKeyMessage(hwnd uintptr, vk uint16, extended, keyup bool) error {
	scan := mapScan(vk)
	lp := uintptr(1) | uintptr(scan&0xff)<<16
	if extended {
		lp |= 1 << 24
	}
	msg := uint32(WM_KEYDOWN)
	if keyup {
		lp |= 1<<30 | 1<<31
		msg = WM_KEYUP
	}
	if !PostMessage(hwnd, msg, uintptr(vk), lp) {
		return fmt.Errorf("PostMessage %#x failed for %#x", msg, hwnd)
	}
	return nil
}

// SendKeyBackground posts WM_KEYDOWN / WM_KEYUP to a window.
func SendKeyBackground(hwnd uintptr, vk uint16, extended bool) error {
	if err := postKeyMessage(hwnd, vk, extended, false); err != nil {
		return err
	}
	time.Sleep(8 * time.Millisecond)
	return postKeyMessage(hwnd, vk, extended, true)
}

// SendChordBackground posts a key chord to a window in the background.
func SendChordBackground(hwnd uintptr, c Chord) error {
	for _, m := range c.Modifiers {
		if err := postKeyMessage(hwnd, m, m == VK_LWIN || m == VK_RWIN, false); err != nil {
			return err
		}
	}
	if err := postKeyMessage(hwnd, c.Key, c.Extended, false); err != nil {
		return err
	}
	time.Sleep(8 * time.Millisecond)
	if err := postKeyMessage(hwnd, c.Key, c.Extended, true); err != nil {
		return err
	}
	for i := len(c.Modifiers) - 1; i >= 0; i-- {
		m := c.Modifiers[i]
		if err := postKeyMessage(hwnd, m, m == VK_LWIN || m == VK_RWIN, true); err != nil {
			return err
		}
	}
	return nil
}

// UTF16Ptr is a helper for APIs needing a NUL-terminated UTF-16 string.
func UTF16Ptr(s string) (*uint16, error) {
	return syscall.UTF16PtrFromString(s)
}

// ErrNoWindow is returned when no window matches a query.
var ErrNoWindow = errors.New("no matching window")

var injectHook atomic.Pointer[func()]

var interrupt atomic.Pointer[func() error]

// SetInterrupt sets what is asked before each input step (a typed character, a
// key chord, a click); an error stops the step and the rest. nil clears it.
func SetInterrupt(f func() error) { interrupt.Store(&f) }

func interrupted() error {
	if f := interrupt.Load(); f != nil && *f != nil {
		return (*f)()
	}
	return nil
}

// SetInjectHook sets what runs after each input goui injects (SendInput and
// keybd_event), so a watcher can tell it from a person's.
func SetInjectHook(f func()) { injectHook.Store(&f) }

func injected() {
	if f := injectHook.Load(); f != nil && *f != nil {
		(*f)()
	}
}
