//go:build windows

// Package w32 is a dependency-free wrapper around the Windows APIs used by
// goui: window discovery, input, foreground control and screen capture.
package w32

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")

	procEnumWindows              = user32.NewProc("EnumWindows")
	procEnumChildWindows         = user32.NewProc("EnumChildWindows")
	procIsWindow                 = user32.NewProc("IsWindow")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsWindowEnabled          = user32.NewProc("IsWindowEnabled")
	procIsIconic                 = user32.NewProc("IsIconic")
	procIsZoomed                 = user32.NewProc("IsZoomed")
	procGetWindowTextLengthW     = user32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procSetWindowTextW           = user32.NewProc("SetWindowTextW")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procGetClientRect            = user32.NewProc("GetClientRect")
	procClientToScreen           = user32.NewProc("ClientToScreen")
	procScreenToClient           = user32.NewProc("ScreenToClient")
	procGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procBringWindowToTop         = user32.NewProc("BringWindowToTop")
	procShowWindow               = user32.NewProc("ShowWindow")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procGetWindowLongW           = user32.NewProc("GetWindowLongW")
	procGetWindow                = user32.NewProc("GetWindow")
	procGetParent                = user32.NewProc("GetParent")
	procGetAncestor              = user32.NewProc("GetAncestor")
	procGetDlgCtrlID             = user32.NewProc("GetDlgCtrlID")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procSendMessageTimeoutW      = user32.NewProc("SendMessageTimeoutW")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procSetCursorPos             = user32.NewProc("SetCursorPos")
	procGetAsyncKeyState         = user32.NewProc("GetAsyncKeyState")
	procMapVirtualKeyW           = user32.NewProc("MapVirtualKeyW")
	procKeybdEvent               = user32.NewProc("keybd_event")
	procSendInput                = user32.NewProc("SendInput")
	procAttachThreadInput        = user32.NewProc("AttachThreadInput")
	procSetFocus                 = user32.NewProc("SetFocus")
	procSetActiveWindow          = user32.NewProc("SetActiveWindow")
	procSwitchToThisWindow       = user32.NewProc("SwitchToThisWindow")
	procAllowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")
	procWindowFromPoint          = user32.NewProc("WindowFromPoint")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procSetProcessDPIAware       = user32.NewProc("SetProcessDPIAware")
	procGetDC                    = user32.NewProc("GetDC")
	procGetWindowDC              = user32.NewProc("GetWindowDC")
	procReleaseDC                = user32.NewProc("ReleaseDC")
	procPrintWindow              = user32.NewProc("PrintWindow")
	procShellExecuteW            = shell32.NewProc("ShellExecuteW")

	procGetCurrentThreadID         = kernel32.NewProc("GetCurrentThreadId")
	procOpenProcess                = kernel32.NewProc("OpenProcess")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
	procCloseHandle                = kernel32.NewProc("CloseHandle")

	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
	procCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procDeleteObject       = gdi32.NewProc("DeleteObject")
	procBitBlt             = gdi32.NewProc("BitBlt")
)

// RECT is a Windows rectangle.
type RECT struct {
	Left, Top, Right, Bottom int32
}

func (r RECT) Width() int32  { return r.Right - r.Left }
func (r RECT) Height() int32 { return r.Bottom - r.Top }

// POINT is a Windows point.
type POINT struct {
	X, Y int32
}

const (
	WM_CLOSE         = 0x0010
	WM_SETTEXT       = 0x000C
	WM_GETTEXT       = 0x000D
	WM_KEYDOWN       = 0x0100
	WM_KEYUP         = 0x0101
	WM_CHAR          = 0x0102
	WM_MOUSEMOVE     = 0x0200
	WM_LBUTTONDOWN   = 0x0201
	WM_LBUTTONUP     = 0x0202
	WM_LBUTTONDBLCLK = 0x0203
	WM_RBUTTONDOWN   = 0x0204
	WM_RBUTTONUP     = 0x0205
	WM_RBUTTONDBLCLK = 0x0206
	WM_MBUTTONDOWN   = 0x0207
	WM_MBUTTONUP     = 0x0208
	WM_MBUTTONDBLCLK = 0x0209
	WM_MOUSEWHEEL    = 0x020A
	BM_CLICK         = 0x00F5

	MK_LBUTTON = 0x0001
	MK_RBUTTON = 0x0002
	MK_MBUTTON = 0x0010

	SMTO_BLOCK       = 0x0001
	SMTO_ABORTIFHUNG = 0x0002
	SMTO_NORMAL      = 0x0000

	SW_HIDE           = 0
	SW_SHOWNORMAL     = 1
	SW_SHOWMIN        = 2
	SW_MAXIMIZE       = 3
	SW_SHOWNOACTIVATE = 4
	SW_SHOW           = 5
	SW_MINIMIZE       = 6
	SW_RESTORE        = 9

	SWP_NOSIZE       = 0x0001
	SWP_NOMOVE       = 0x0002
	SWP_NOZORDER     = 0x0004
	SWP_NOACTIVATE   = 0x0010
	SWP_FRAMECHANGED = 0x0020
	SWP_SHOWWINDOW   = 0x0040

	GWL_STYLE   = ^uintptr(15) // -16
	GWL_EXSTYLE = ^uintptr(19) // -20

	WS_EX_TOPMOST = 0x00000008
	WS_VISIBLE    = 0x10000000
	WS_DISABLED   = 0x08000000

	GW_OWNER = 4
	GA_ROOT  = 2

	SM_CXSCREEN        = 0
	SM_CYSCREEN        = 1
	SM_XVIRTUALSCREEN  = 76
	SM_YVIRTUALSCREEN  = 77
	SM_CXVIRTUALSCREEN = 78
	SM_CYVIRTUALSCREEN = 79

	PW_CLIENTONLY        = 0x00000001
	PW_RENDERFULLCONTENT = 0x00000002

	SRCCOPY        = 0x00CC0020
	DIB_RGB_COLORS = 0
	BI_RGB         = 0

	PROCESS_QUERY_LIMITED_INFORMATION = 0x1000

	VK_BACK       = 0x08
	VK_TAB        = 0x09
	VK_RETURN     = 0x0D
	VK_SHIFT      = 0x10
	VK_CONTROL    = 0x11
	VK_MENU       = 0x12
	VK_PAUSE      = 0x13
	VK_CAPITAL    = 0x14
	VK_ESCAPE     = 0x1B
	VK_SPACE      = 0x20
	VK_PRIOR      = 0x21
	VK_NEXT       = 0x22
	VK_END        = 0x23
	VK_HOME       = 0x24
	VK_LEFT       = 0x25
	VK_UP         = 0x26
	VK_RIGHT      = 0x27
	VK_DOWN       = 0x28
	VK_SNAPSHOT   = 0x2C
	VK_INSERT     = 0x2D
	VK_DELETE     = 0x2E
	VK_LWIN       = 0x5B
	VK_RWIN       = 0x5C
	VK_APPS       = 0x5D
	VK_NUMLOCK    = 0x90
	VK_SCROLL     = 0x91
	VK_LSHIFT     = 0xA0
	VK_RSHIFT     = 0xA1
	VK_LCONTROL   = 0xA2
	VK_RCONTROL   = 0xA3
	VK_LMENU      = 0xA4
	VK_RMENU      = 0xA5
	VK_OEM_1      = 0xBA
	VK_OEM_PLUS   = 0xBB
	VK_OEM_COMMA  = 0xBC
	VK_OEM_MINUS  = 0xBD
	VK_OEM_PERIOD = 0xBE
	VK_OEM_2      = 0xBF
	VK_OEM_3      = 0xC0
	VK_OEM_4      = 0xDB
	VK_OEM_5      = 0xDC
	VK_OEM_6      = 0xDD
	VK_OEM_7      = 0xDE
)

// HWNDTopMost / HWNDNoTopMost are the special SetWindowPos handles.
var (
	HWNDTopMost   = ^uintptr(0) // -1
	HWNDNoTopMost = ^uintptr(1) // -2
)

// InitDPI opts the process into per-monitor DPI awareness so window and screen
// coordinates are physical pixels.
func InitDPI() {
	proc := user32.NewProc("SetProcessDpiAwarenessContext")
	if err := proc.Find(); err == nil {
		proc.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
		return
	}
	procSetProcessDPIAware.Call()
}

// IsWindow reports whether hwnd is an existing window.
func IsWindow(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsWindow.Call(hwnd)
	return r != 0
}

func IsWindowVisible(hwnd uintptr) bool {
	r, _, _ := procIsWindowVisible.Call(hwnd)
	return r != 0
}

func IsWindowEnabled(hwnd uintptr) bool {
	r, _, _ := procIsWindowEnabled.Call(hwnd)
	return r != 0
}

func IsIconic(hwnd uintptr) bool {
	r, _, _ := procIsIconic.Call(hwnd)
	return r != 0
}

func IsZoomed(hwnd uintptr) bool {
	r, _, _ := procIsZoomed.Call(hwnd)
	return r != 0
}

func WindowCaption(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, int(n)+1)
	r, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:r])
}

func ClassName(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	buf := make([]uint16, 256)
	r, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:r])
}

func WindowPID(hwnd uintptr) uint32 {
	var pid uint32
	if hwnd == 0 {
		return 0
	}
	procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}

func GetWindowRect(hwnd uintptr) (RECT, error) {
	var r RECT
	if hwnd == 0 {
		return r, errors.New("invalid window handle")
	}
	ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 {
		return r, fmt.Errorf("GetWindowRect(%#x) failed", hwnd)
	}
	return r, nil
}

func GetClientRect(hwnd uintptr) (RECT, error) {
	var r RECT
	ok, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 {
		return r, fmt.Errorf("GetClientRect(%#x) failed", hwnd)
	}
	return r, nil
}

func ClientToScreen(hwnd uintptr, p POINT) (POINT, error) {
	ok, _, _ := procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&p)))
	if ok == 0 {
		return p, fmt.Errorf("ClientToScreen(%#x) failed", hwnd)
	}
	return p, nil
}

func ScreenToClient(hwnd uintptr, p POINT) (POINT, error) {
	ok, _, _ := procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&p)))
	if ok == 0 {
		return p, fmt.Errorf("ScreenToClient(%#x) failed", hwnd)
	}
	return p, nil
}

func ClientCenterScreen(hwnd uintptr) (POINT, error) {
	r, err := GetClientRect(hwnd)
	if err != nil {
		return POINT{}, err
	}
	p := POINT{X: r.Width() / 2, Y: r.Height() / 2}
	return ClientToScreen(hwnd, p)
}

func WindowCenterScreen(hwnd uintptr) (POINT, error) {
	r, err := GetWindowRect(hwnd)
	if err != nil {
		return POINT{}, err
	}
	return POINT{X: r.Left + r.Width()/2, Y: r.Top + r.Height()/2}, nil
}

func RootWindow(hwnd uintptr) uintptr {
	if hwnd == 0 {
		return 0
	}
	r, _, _ := procGetAncestor.Call(hwnd, GA_ROOT)
	if r != 0 {
		return r
	}
	// Fallback for unusual windows.
	cur := hwnd
	for i := 0; i < 64; i++ {
		p, _, _ := procGetParent.Call(cur)
		if p == 0 {
			return cur
		}
		cur = p
	}
	return cur
}

func ParentWindow(hwnd uintptr) uintptr {
	r, _, _ := procGetParent.Call(hwnd)
	return r
}

func OwnerWindow(hwnd uintptr) uintptr {
	r, _, _ := procGetWindow.Call(hwnd, GW_OWNER)
	return r
}

func ControlID(hwnd uintptr) int32 {
	r, _, _ := procGetDlgCtrlID.Call(hwnd)
	return int32(r)
}

func Style(hwnd uintptr) uint32 {
	r, _, _ := procGetWindowLongW.Call(hwnd, GWL_STYLE)
	return uint32(r)
}

func ExStyle(hwnd uintptr) uint32 {
	r, _, _ := procGetWindowLongW.Call(hwnd, GWL_EXSTYLE)
	return uint32(r)
}

func IsTopMost(hwnd uintptr) bool { return ExStyle(hwnd)&WS_EX_TOPMOST != 0 }

func GetForegroundWindow() uintptr {
	r, _, _ := procGetForegroundWindow.Call()
	return r
}

func SetForegroundWindow(hwnd uintptr) bool {
	r, _, _ := procSetForegroundWindow.Call(hwnd)
	return r != 0
}

func BringWindowToTop(hwnd uintptr) bool {
	r, _, _ := procBringWindowToTop.Call(hwnd)
	return r != 0
}

func ShowWindow(hwnd uintptr, cmd int) bool {
	r, _, _ := procShowWindow.Call(hwnd, uintptr(cmd))
	return r != 0
}

func SetWindowPos(hwnd, insertAfter uintptr, x, y, cx, cy int32, flags uint32) bool {
	r, _, _ := procSetWindowPos.Call(hwnd, insertAfter, uintptr(x), uintptr(y), uintptr(cx), uintptr(cy), uintptr(flags))
	return r != 0
}

func PostMessage(hwnd uintptr, msg uint32, wparam, lparam uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procPostMessageW.Call(hwnd, uintptr(msg), wparam, lparam)
	return r != 0
}

func SendMessageTimeout(hwnd uintptr, msg uint32, wparam, lparam uintptr, flags uint32, timeoutMS uint32) (uintptr, bool) {
	var result uintptr
	r, _, _ := procSendMessageTimeoutW.Call(hwnd, uintptr(msg), wparam, lparam, uintptr(flags), uintptr(timeoutMS), uintptr(unsafe.Pointer(&result)))
	return result, r != 0
}

// TextMessage reads a control's text using WM_GETTEXT with a timeout. It works
// across processes for standard controls (Edit, Button, Static, ...).
func TextMessage(hwnd uintptr, timeoutMS uint32) string {
	if hwnd == 0 {
		return ""
	}
	buf := make([]uint16, 4096)
	n, ok := SendMessageTimeout(hwnd, WM_GETTEXT, uintptr(len(buf)-1), uintptr(unsafe.Pointer(&buf[0])), SMTO_ABORTIFHUNG|SMTO_BLOCK, timeoutMS)
	if !ok || n == 0 {
		return ""
	}
	if int(n) >= len(buf) {
		n = uintptr(len(buf) - 1)
	}
	return syscall.UTF16ToString(buf[:n])
}

// SetTextMessage sets a control's text using WM_SETTEXT with a timeout.
func SetTextMessage(hwnd uintptr, text string, timeoutMS uint32) error {
	u, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	r, ok := SendMessageTimeout(hwnd, WM_SETTEXT, 0, uintptr(unsafe.Pointer(u)), SMTO_ABORTIFHUNG|SMTO_BLOCK, timeoutMS)
	if !ok {
		return fmt.Errorf("WM_SETTEXT timed out on window %#x", hwnd)
	}
	if r == 0 {
		return fmt.Errorf("window %#x rejected WM_SETTEXT", hwnd)
	}
	return nil
}

func SetWindowText(hwnd uintptr, text string) error {
	u, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	r, _, _ := procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(u)))
	if r == 0 {
		return fmt.Errorf("SetWindowText(%#x) failed", hwnd)
	}
	return nil
}

func CursorPos() (POINT, error) {
	var p POINT
	ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	if ok == 0 {
		return p, errors.New("GetCursorPos failed")
	}
	return p, nil
}

// GiveBackForeground puts original back in front when app has taken the
// foreground from it. A UI Automation pattern (Select, Invoke, Expand) on some
// apps activates their window; goui calls this after such a call so the user's
// window comes back at once. It does nothing when original is app itself (the
// user was working in the app), when original is gone, or when app is not in
// front (the user has already moved on).
func GiveBackForeground(app, original uintptr) {
	if !shouldGiveBackForeground(RootWindow(app), RootWindow(original), RootWindow(GetForegroundWindow()), original != 0 && IsWindow(original)) {
		return
	}
	_ = EnsureForeground(original, time.Second)
}

// shouldGiveBackForeground is the decision of GiveBackForeground on root
// windows: give it back only when the app is in front and was not before.
func shouldGiveBackForeground(appRoot, originalRoot, currentRoot uintptr, originalAlive bool) bool {
	return originalAlive && appRoot != 0 && originalRoot != 0 &&
		originalRoot != appRoot && currentRoot == appRoot
}

// WaitForAppIdle waits until the app owning hwnd is no longer foreground or
// until no mouse or keyboard activity has been observed for timeout.
func WaitForAppIdle(hwnd uintptr, timeout time.Duration) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	root := RootWindow(hwnd)
	lastPos, _ := CursorPos()
	idleSince := time.Now()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		fg := GetForegroundWindow()
		if fg == 0 || RootWindow(fg) != root {
			return
		}
		pos, err := CursorPos()
		if err == nil && (pos.X != lastPos.X || pos.Y != lastPos.Y) {
			lastPos = pos
			idleSince = time.Now()
		}
		keyDown := false
		for vk := uintptr(8); vk <= 0x5F; vk++ {
			r, _, _ := procGetAsyncKeyState.Call(vk)
			if r&0x8000 != 0 {
				keyDown = true
				break
			}
		}
		if keyDown {
			idleSince = time.Now()
		}
		if time.Since(idleSince) >= timeout {
			return
		}
		<-ticker.C
	}
}

// WaitForSlackIdle is kept for the Slack adapter; it is an alias of
// WaitForAppIdle.
func WaitForSlackIdle(hwnd uintptr, timeout time.Duration) { WaitForAppIdle(hwnd, timeout) }

// OpenURL opens an external URL with the default Windows shell handler.
func OpenURL(url string) error {
	u16, err := syscall.UTF16PtrFromString(url)
	if err != nil {
		return err
	}
	r, _, callErr := procShellExecuteW.Call(0, 0, uintptr(unsafe.Pointer(u16)), 0, 0, 1)
	runtime.KeepAlive(u16)
	if r <= 32 {
		return fmt.Errorf("ShellExecuteW(%q) failed: %v", url, callErr)
	}
	return nil
}

func SetCursorPos(x, y int32) bool {
	r, _, _ := procSetCursorPos.Call(uintptr(x), uintptr(y))
	return r != 0
}

func WindowFromPoint(p POINT) uintptr {
	r, _, _ := procWindowFromPoint.Call(uintptr(unsafe.Pointer(&p)))
	return r
}

func SystemMetric(index int) int32 {
	r, _, _ := procGetSystemMetrics.Call(uintptr(index))
	return int32(r)
}

func VirtualScreenRect() RECT {
	return RECT{
		Left:   SystemMetric(SM_XVIRTUALSCREEN),
		Top:    SystemMetric(SM_YVIRTUALSCREEN),
		Right:  SystemMetric(SM_XVIRTUALSCREEN) + SystemMetric(SM_CXVIRTUALSCREEN),
		Bottom: SystemMetric(SM_YVIRTUALSCREEN) + SystemMetric(SM_CYVIRTUALSCREEN),
	}
}

// ProcessName returns the lower-case executable base name for pid.
func ProcessName(pid uint32) string {
	path := ProcessPath(pid)
	if path == "" {
		return ""
	}
	return strings.ToLower(filepath.Base(path))
}

// ProcessPath returns the full path of pid's executable, or "".
func ProcessPath(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, _, _ := procOpenProcess.Call(PROCESS_QUERY_LIMITED_INFORMATION, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	ok, _, _ := procQueryFullProcessImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || size == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:size])
}

// KeyChord maps a single key name (or character) to its virtual-key code.
func KeyNameToVK(name string) (vk uint16, extended bool, ok bool) {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return 0, false, false
	}
	if len(s) == 1 {
		c := s[0]
		if c >= 'a' && c <= 'z' {
			return uint16(c - 'a' + 'A'), false, true
		}
		if c >= '0' && c <= '9' {
			return uint16(c), false, true
		}
	}
	named := map[string]uint16{
		"backspace": VK_BACK, "back": VK_BACK, "bksp": VK_BACK,
		"tab":   VK_TAB,
		"enter": VK_RETURN, "return": VK_RETURN,
		"shift": VK_SHIFT,
		"ctrl":  VK_CONTROL, "control": VK_CONTROL,
		"alt": VK_MENU, "menu": VK_MENU,
		"pause": VK_PAUSE, "capslock": VK_CAPITAL, "caps": VK_CAPITAL,
		"esc": VK_ESCAPE, "escape": VK_ESCAPE,
		"space": VK_SPACE, "spacebar": VK_SPACE,
		"pgup": VK_PRIOR, "pageup": VK_PRIOR, "prior": VK_PRIOR,
		"pgdn": VK_NEXT, "pagedown": VK_NEXT, "next": VK_NEXT,
		"end": VK_END, "home": VK_HOME,
		"left": VK_LEFT, "up": VK_UP, "right": VK_RIGHT, "down": VK_DOWN,
		"printscreen": VK_SNAPSHOT, "prtsc": VK_SNAPSHOT, "prtscr": VK_SNAPSHOT,
		"insert": VK_INSERT, "ins": VK_INSERT,
		"delete": VK_DELETE, "del": VK_DELETE,
		"win": VK_LWIN, "lwin": VK_LWIN, "rwin": VK_RWIN, "super": VK_LWIN, "meta": VK_LWIN,
		"apps": VK_APPS, "contextmenu": VK_APPS,
		"numlock": VK_NUMLOCK, "scrolllock": VK_SCROLL,
		"lshift": VK_LSHIFT, "rshift": VK_RSHIFT,
		"lctrl": VK_LCONTROL, "rctrl": VK_RCONTROL,
		"lalt": VK_LMENU, "ralt": VK_RMENU,
		"semicolon": VK_OEM_1, "plus": VK_OEM_PLUS, "equals": VK_OEM_PLUS,
		"comma": VK_OEM_COMMA, "minus": VK_OEM_MINUS, "period": VK_OEM_PERIOD,
		"slash": VK_OEM_2, "backtick": VK_OEM_3, "grave": VK_OEM_3,
		"leftbracket": VK_OEM_4, "backslash": VK_OEM_5,
		"rightbracket": VK_OEM_6, "quote": VK_OEM_7,
		"multiply": 0x6A, "add": 0x6B, "subtract": 0x6D, "decimal": 0x6E, "divide": 0x6F,
	}
	if v, ok := named[s]; ok {
		return v, isExtendedVK(v), true
	}
	if strings.HasPrefix(s, "f") {
		var n int
		if _, err := fmt.Sscanf(s, "f%d", &n); err == nil && n >= 1 && n <= 24 {
			return uint16(0x70 + n - 1), false, true
		}
	}
	if strings.HasPrefix(s, "num") && len(s) == 4 && s[3] >= '0' && s[3] <= '9' {
		return uint16(0x60 + int(s[3]-'0')), false, true
	}
	return 0, false, false
}

func isExtendedVK(vk uint16) bool {
	switch vk {
	case VK_LEFT, VK_UP, VK_RIGHT, VK_DOWN, VK_PRIOR, VK_NEXT, VK_END, VK_HOME,
		VK_INSERT, VK_DELETE, VK_SNAPSHOT, VK_NUMLOCK, VK_RWIN, VK_APPS, 0x6F:
		return true
	}
	return false
}

// Chord describes a parsed key combination such as Ctrl+Shift+S.
type Chord struct {
	Modifiers []uint16
	Key       uint16
	Extended  bool
}

// ParseChord parses e.g. "Control+A", "Ctrl+Shift+Tab", "Enter", "Alt+F4".
func ParseChord(s string) (Chord, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Chord{}, errors.New("empty key chord")
	}
	if s == "+" {
		return Chord{Key: VK_OEM_PLUS}, nil
	}
	// A trailing "++" means a modifier plus the literal '+' key
	// (e.g. "Ctrl++" -> "Ctrl+plus").
	if strings.HasSuffix(s, "++") {
		s = s[:len(s)-2] + "+plus"
	}
	parts := strings.Split(s, "+")
	if len(parts) == 0 {
		return Chord{}, errors.New("empty key chord")
	}
	var c Chord
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return Chord{}, fmt.Errorf("empty key in chord %q", s)
		}
		lp := strings.ToLower(p)
		var mod uint16
		switch lp {
		case "ctrl", "control":
			mod = VK_CONTROL
		case "shift":
			mod = VK_SHIFT
		case "alt", "menu":
			mod = VK_MENU
		case "win", "meta", "super", "lwin":
			mod = VK_LWIN
		}
		if mod != 0 && i < len(parts)-1 {
			c.Modifiers = append(c.Modifiers, mod)
			continue
		}
		if i != len(parts)-1 {
			return Chord{}, fmt.Errorf("unexpected key %q in chord %q", p, s)
		}
		vk, ext, ok := KeyNameToVK(p)
		if !ok {
			return Chord{}, fmt.Errorf("unknown key %q", p)
		}
		if isModifierVK(vk) {
			return Chord{}, fmt.Errorf("chord %q has no main key", s)
		}
		c.Key = vk
		c.Extended = ext
	}
	if c.Key == 0 {
		return Chord{}, fmt.Errorf("chord %q has no main key", s)
	}
	return c, nil
}

func isModifierVK(vk uint16) bool {
	switch vk {
	case VK_SHIFT, VK_CONTROL, VK_MENU, VK_LWIN, VK_RWIN, VK_LSHIFT, VK_RSHIFT, VK_LCONTROL, VK_RCONTROL, VK_LMENU, VK_RMENU:
		return true
	}
	return false
}

// Activate attempts to bring hwnd's top-level window to the foreground once.
func Activate(hwnd uintptr) bool { return activate(hwnd, true) }

// ActivateWithoutKeys is Activate without its last resorts, the Alt tap and
// the title-bar click: both are input that reaches the window the user has in
// front. It may fail where Activate would succeed.
func ActivateWithoutKeys(hwnd uintptr) bool { return activate(hwnd, false) }

func activate(hwnd uintptr, withInput bool) bool {
	root := RootWindow(hwnd)
	if root == 0 || !IsWindow(root) {
		return false
	}
	if IsForegroundWindow(root) {
		return true
	}
	if IsIconic(root) {
		ShowWindow(root, SW_RESTORE)
		time.Sleep(15 * time.Millisecond)
	}
	procAllowSetForegroundWindow.Call(^uintptr(0)) // ASFW_ANY = -1

	fg := GetForegroundWindow()
	curThread, _, _ := procGetCurrentThreadID.Call()
	fgThread, _, _ := procGetWindowThreadProcessID.Call(fg, 0)
	targetThread, _, _ := procGetWindowThreadProcessID.Call(root, 0)

	attachedFg, attachedTarget := false, false
	if fgThread != 0 && fgThread != curThread {
		if r, _, _ := procAttachThreadInput.Call(curThread, fgThread, 1); r != 0 {
			attachedFg = true
		}
	}
	if targetThread != 0 && targetThread != curThread && targetThread != fgThread {
		if r, _, _ := procAttachThreadInput.Call(curThread, targetThread, 1); r != 0 {
			attachedTarget = true
		}
	}
	defer func() {
		if attachedTarget {
			procAttachThreadInput.Call(curThread, targetThread, 0)
		}
		if attachedFg {
			procAttachThreadInput.Call(curThread, fgThread, 0)
		}
	}()

	// Only a hidden window needs showing. For a visible one the call does nothing
	// useful, and a process's first ShowWindow call can take its show-state from
	// its startup info (a hidden start hides the window), so skip it.
	if !IsWindowVisible(root) {
		ShowWindow(root, SW_SHOW)
	}
	procBringWindowToTop.Call(root)
	procSetForegroundWindow.Call(root)
	if IsForegroundWindow(root) {
		return true
	}
	procSetActiveWindow.Call(root)
	if IsForegroundWindow(root) {
		return true
	}
	// SwitchToThisWindow is old but works even when SetForegroundWindow is
	// refused because of the foreground lock.
	if err := procSwitchToThisWindow.Find(); err == nil {
		procSwitchToThisWindow.Call(root, 1)
		if IsForegroundWindow(root) {
			return true
		}
	}
	if !withInput {
		return false
	}
	// ALT tap makes Windows treat us as having received user input.
	procKeybdEvent.Call(uintptr(VK_MENU), 0, 0, 0)
	procKeybdEvent.Call(uintptr(VK_MENU), 0, 2, 0) // KEYEVENTF_KEYUP
	injected()
	procSetForegroundWindow.Call(root)
	procBringWindowToTop.Call(root)
	if IsForegroundWindow(root) {
		return true
	}
	// Last resort: a synthetic click on the target's title bar (if it is the
	// window actually visible at that point). This works even when the current
	// foreground window belongs to a higher integrity level, where synthetic
	// keys and SetForegroundWindow are blocked by Windows. Rate-limited so it
	// can never turn into a double-click.
	if tryTitleBarClick(root) {
		time.Sleep(60 * time.Millisecond)
	}
	return IsForegroundWindow(root)
}

var (
	titleClickMu   sync.Mutex
	titleClickLast = map[uintptr]time.Time{}
)

func tryTitleBarClick(root uintptr) bool {
	now := time.Now()
	titleClickMu.Lock()
	if last, ok := titleClickLast[root]; ok && now.Sub(last) < 500*time.Millisecond {
		titleClickMu.Unlock()
		return false
	}
	titleClickLast[root] = now
	titleClickMu.Unlock()

	r, err := GetWindowRect(root)
	if err != nil || r.Width() <= 0 || r.Height() <= 0 {
		return false
	}
	caption := SystemMetric(4) // SM_CYCAPTION
	if caption < 8 {
		caption = 24
	}
	border := SystemMetric(33) + SystemMetric(92) // SM_CYSIZEFRAME + SM_CXPADDEDBORDER
	if border < 0 || border > r.Height()/4 {
		border = 0
	}
	y := r.Top + border + caption/2
	if y >= r.Bottom {
		y = r.Top + r.Height()/2
	}
	p := POINT{X: r.Left + r.Width()/2, Y: y}
	hit := WindowFromPoint(p)
	if hit == 0 || RootWindow(hit) != RootWindow(root) {
		return false
	}
	if err := MouseClick(p.X, p.Y, "left", false); err != nil {
		return false
	}
	return true
}

// IsForegroundWindow reports whether hwnd (or its top-level root) is the
// current foreground window.
func IsForegroundWindow(hwnd uintptr) bool {
	root := RootWindow(hwnd)
	return root != 0 && RootWindow(GetForegroundWindow()) == root
}

// EnsureForeground activates hwnd and waits until it is the foreground window.
func EnsureForeground(hwnd uintptr, timeout time.Duration) error {
	if !IsWindow(hwnd) {
		return fmt.Errorf("window %#x does not exist", hwnd)
	}
	root := RootWindow(hwnd)
	deadline := time.Now().Add(timeout)
	for {
		if IsForegroundWindow(root) {
			return nil
		}
		Activate(root)
		if IsForegroundWindow(root) {
			return nil
		}
		if time.Now().After(deadline) {
			fg := GetForegroundWindow()
			return fmt.Errorf("could not bring window %#x (%q) to the foreground within %s; foreground is %#x (%q)",
				root, WindowCaption(root), timeout, fg, WindowCaption(fg))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TopMost sets or clears the topmost window style.
func TopMost(hwnd uintptr, on bool) bool {
	after := HWNDNoTopMost
	if on {
		after = HWNDTopMost
	}
	flags := uint32(SWP_NOMOVE | SWP_NOSIZE)
	if on {
		flags |= SWP_SHOWWINDOW
	}
	return SetWindowPos(hwnd, after, 0, 0, 0, 0, flags)
}

type lastInputInfo struct {
	cbSize uint32
	dwTime uint32
}

var (
	procGetLastInputInfo = user32.NewProc("GetLastInputInfo")
	procGetTickCount     = syscall.NewLazyDLL("kernel32.dll").NewProc("GetTickCount")
)

// IdleTime is how long ago the last mouse or keyboard input reached this
// session (not the whole machine). It is 0 when it cannot be read, which makes
// callers treat the session as busy.
func IdleTime() time.Duration {
	li := lastInputInfo{cbSize: uint32(unsafe.Sizeof(lastInputInfo{}))}
	if r, _, _ := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li))); r == 0 {
		return 0
	}
	now, _, _ := procGetTickCount.Call()
	return time.Duration(uint32(now)-li.dwTime) * time.Millisecond
}
