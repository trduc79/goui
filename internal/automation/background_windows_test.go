//go:build windows

package automation

import (
	"context"
	"fmt"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// A hidden test window with child controls on its own message-loop thread.
// Everything in this file exercises background (non-foreground) operations:
// no window is shown, activated or given keyboard focus.

var (
	bgUser32 = syscall.NewLazyDLL("user32.dll")
	bgKernel = syscall.NewLazyDLL("kernel32.dll")

	bgRegisterClassExW = bgUser32.NewProc("RegisterClassExW")
	bgCreateWindowExW  = bgUser32.NewProc("CreateWindowExW")
	bgDefWindowProcW   = bgUser32.NewProc("DefWindowProcW")
	bgGetMessageW      = bgUser32.NewProc("GetMessageW")
	bgTranslateMessage = bgUser32.NewProc("TranslateMessage")
	bgDispatchMessageW = bgUser32.NewProc("DispatchMessageW")
	bgPostQuitMessage  = bgUser32.NewProc("PostQuitMessage")
	bgPostMessageW     = bgUser32.NewProc("PostMessageW")
	bgDestroyWindow    = bgUser32.NewProc("DestroyWindow")
	bgSendMessageW     = bgUser32.NewProc("SendMessageW")
	bgGetModuleHandleW = bgKernel.NewProc("GetModuleHandleW")
)

type bgWndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type bgMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ X, Y int32 }
}

type bgHits struct {
	lbuttonDown atomic.Int32
	lbuttonUp   atomic.Int32
	keyDown     atomic.Int32
	keyUp       atomic.Int32
	mouseWheel  atomic.Int32
	command     atomic.Int32
	lastCmd     atomic.Int64
}

const (
	bgWM_DESTROY      = 0x0002
	bgWM_CLOSE        = 0x0010
	bgWM_COMMAND      = 0x0111
	bgWM_KEYDOWN      = 0x0100
	bgWM_KEYUP        = 0x0101
	bgWM_LBUTTONDOWN  = 0x0201
	bgWM_LBUTTONUP    = 0x0202
	bgWM_MOUSEWHEEL   = 0x020A
	bgBM_GETCHECK     = 0x00F0
	bgBN_CLICKED      = 0
	bgWS_POPUP        = 0x80000000
	bgWS_CHILD        = 0x40000000
	bgWS_BORDER       = 0x00800000
	bgBS_AUTOCHECKBOX = 0x00000003
)

var bgTestHits bgHits

func bgWndProc(hwnd, msg, wp, lp uintptr) uintptr {
	switch msg {
	case bgWM_LBUTTONDOWN:
		bgTestHits.lbuttonDown.Add(1)
	case bgWM_LBUTTONUP:
		bgTestHits.lbuttonUp.Add(1)
	case bgWM_KEYDOWN:
		bgTestHits.keyDown.Add(1)
	case bgWM_KEYUP:
		bgTestHits.keyUp.Add(1)
	case bgWM_MOUSEWHEEL:
		bgTestHits.mouseWheel.Add(1)
	case bgWM_COMMAND:
		if int((wp>>16)&0xffff) == bgBN_CLICKED {
			bgTestHits.lastCmd.Store(int64(wp & 0xffff))
			bgTestHits.command.Add(1)
		}
	case bgWM_CLOSE:
		bgDestroyWindow.Call(hwnd)
		return 0
	case bgWM_DESTROY:
		bgPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := bgDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

var bgWndProcCB = syscall.NewCallback(bgWndProc)

type bgTestWin struct {
	hwnd   uintptr
	edit   uintptr
	button uintptr
	check  uintptr
	done   chan struct{}
}

func newBgTestWin(t *testing.T) *bgTestWin {
	t.Helper()
	bgTestHits.lbuttonDown.Store(0)
	bgTestHits.lbuttonUp.Store(0)
	bgTestHits.keyDown.Store(0)
	bgTestHits.keyUp.Store(0)
	bgTestHits.mouseWheel.Store(0)
	bgTestHits.command.Store(0)
	bgTestHits.lastCmd.Store(0)

	w := &bgTestWin{done: make(chan struct{})}
	type createResult struct {
		err error
	}
	created := make(chan createResult, 1)

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(w.done)
		fail := func(err error) { created <- createResult{err: err} }

		inst, _, _ := bgGetModuleHandleW.Call(0)
		className, err := syscall.UTF16PtrFromString(fmt.Sprintf("GouiBgTestWindow%d", time.Now().UnixNano()))
		if err != nil {
			fail(err)
			return
		}
		wc := bgWndClassEx{
			cbSize:        uint32(unsafe.Sizeof(bgWndClassEx{})),
			lpfnWndProc:   bgWndProcCB,
			hInstance:     inst,
			lpszClassName: className,
		}
		atom, _, regErr := bgRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 {
			fail(fmt.Errorf("RegisterClassExW: %v", regErr))
			return
		}
		title, _ := syscall.UTF16PtrFromString("goui background test")
		hwnd, _, err := bgCreateWindowExW.Call(
			0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(title)),
			bgWS_POPUP, 0, 0, 400, 300, 0, 0, inst, 0)
		if hwnd == 0 {
			fail(fmt.Errorf("CreateWindowExW parent: %v", err))
			return
		}
		w.hwnd = hwnd
		mk := func(cls, text string, style uintptr, id uintptr) uintptr {
			c, _ := syscall.UTF16PtrFromString(cls)
			txt, _ := syscall.UTF16PtrFromString(text)
			h, _, _ := bgCreateWindowExW.Call(0, uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(txt)),
				style, 10, 10, 120, 30, hwnd, id, inst, 0)
			return h
		}
		w.button = mk("BUTTON", "&Click Me", bgWS_CHILD, 101)
		w.edit = mk("EDIT", "", bgWS_CHILD|bgWS_BORDER, 102)
		w.check = mk("BUTTON", "Check", bgWS_CHILD|bgBS_AUTOCHECKBOX, 103)
		if w.button == 0 || w.edit == 0 || w.check == 0 {
			fail(fmt.Errorf("failed to create child controls"))
			return
		}
		created <- createResult{}
		var msg bgMsg
		for {
			r, _, _ := bgGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			if int32(r) <= 0 {
				break
			}
			bgTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			bgDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}()

	res := <-created
	if res.err != nil {
		t.Fatalf("creating test window: %v", res.err)
	}
	t.Cleanup(func() {
		bgPostMessageW.Call(w.hwnd, bgWM_CLOSE, 0, 0)
		select {
		case <-w.done:
		case <-time.After(2 * time.Second):
			t.Errorf("test window message loop did not exit")
		}
	})
	return w
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestBackgroundControlOperations(t *testing.T) {
	w := newBgTestWin(t)
	e := NewEngine()
	ctx := context.Background()

	// Control enumeration includes hidden/untitled windows.
	cs, err := e.Controls(w.hwnd, ControlQuery{IncludeHidden: true}, true)
	if err != nil {
		t.Fatalf("Controls: %v", err)
	}
	if len(cs) < 3 {
		t.Fatalf("expected at least 3 child controls, got %d", len(cs))
	}
	found := map[uintptr]string{}
	for _, c := range cs {
		found[c.HWND] = c.Type
	}
	if found[w.button] != "button" || found[w.edit] != "edit" || found[w.check] != "button" {
		t.Fatalf("unexpected control types: %v", found)
	}

	// Standard button: background click must use BM_CLICK and fire BN_CLICKED.
	res, err := e.Click(ctx, w.hwnd, &ControlQuery{HWND: w.button}, ClickOptions{})
	if err != nil {
		t.Fatalf("Click button: %v", err)
	}
	if res.Method != "bm_click" || !res.Clicked {
		t.Fatalf("button click result: %+v", res)
	}
	waitFor(t, "BN_CLICKED for button", func() bool {
		return bgTestHits.lastCmd.Load() == 101 && bgTestHits.command.Load() >= 1
	})

	// Auto-checkbox toggles without foreground through BM_CLICK.
	if got, _, _ := bgSendMessageW.Call(w.check, bgBM_GETCHECK, 0, 0); got != 0 {
		t.Fatalf("checkbox initially checked (%d)", got)
	}
	res, err = e.Click(ctx, w.hwnd, &ControlQuery{HWND: w.check}, ClickOptions{})
	if err != nil {
		t.Fatalf("Click checkbox: %v", err)
	}
	if res.Method != "bm_click" {
		t.Fatalf("checkbox click method = %q", res.Method)
	}
	waitFor(t, "checkbox toggled", func() bool {
		got, _, _ := bgSendMessageW.Call(w.check, bgBM_GETCHECK, 0, 0)
		return got == 1
	})

	// WM_SETTEXT replaces, and background type append/read-back works.
	resText, err := e.SetText(w.hwnd, ControlQuery{HWND: w.edit}, "set in background")
	if err != nil {
		t.Fatalf("SetText: %v", err)
	}
	if resText.Method != "wm_settext" || resText.Text != "set in background" {
		t.Fatalf("SetText result: %+v", resText)
	}
	resText, err = e.TypeText(ctx, w.hwnd, &ControlQuery{HWND: w.edit}, "typed text", TypeOptions{})
	if err != nil {
		t.Fatalf("TypeText background: %v", err)
	}
	if resText.Method != "background" || resText.Text != "typed text" {
		t.Fatalf("TypeText background result: %+v", resText)
	}
	resText, err = e.TypeText(ctx, w.hwnd, &ControlQuery{HWND: w.edit}, " + appended", TypeOptions{Append: true})
	if err != nil {
		t.Fatalf("TypeText append: %v", err)
	}
	if resText.Text != "typed text + appended" {
		t.Fatalf("TypeText append result: %q", resText.Text)
	}

	// Background key chord posts key messages to the target window.
	kr, err := e.Key(ctx, w.hwnd, nil, "Control+A", false)
	if err != nil {
		t.Fatalf("Key background: %v", err)
	}
	if kr.Method != "background" {
		t.Fatalf("Key method = %q", kr.Method)
	}
	waitFor(t, "posted key messages", func() bool {
		return bgTestHits.keyDown.Load() == 2 && bgTestHits.keyUp.Load() == 2
	})

	// Background click at screen coordinates posts mouse messages.
	x, y := int32(120), int32(130)
	cr, err := e.Click(ctx, w.hwnd, nil, ClickOptions{X: &x, Y: &y})
	if err != nil {
		t.Fatalf("Click coordinates background: %v", err)
	}
	if cr.Method != "background" || !cr.Clicked {
		t.Fatalf("coordinate click result: %+v", cr)
	}
	waitFor(t, "posted mouse click messages", func() bool {
		return bgTestHits.lbuttonDown.Load() == 1 && bgTestHits.lbuttonUp.Load() == 1
	})

	// Background scroll posts WM_MOUSEWHEEL.
	sr, err := e.Scroll(ctx, w.hwnd, ScrollOptions{Delta: -2})
	if err != nil {
		t.Fatalf("Scroll background: %v", err)
	}
	if sr.Method != "background" {
		t.Fatalf("Scroll method = %q", sr.Method)
	}
	waitFor(t, "posted mouse wheel", func() bool {
		return bgTestHits.mouseWheel.Load() == 1
	})

	// Non-foreground window geometry/state operations.
	mv, err := e.MoveWindow(w.hwnd, int32Ptr(20), int32Ptr(30), int32Ptr(500), int32Ptr(350))
	if err != nil {
		t.Fatalf("MoveWindow: %v", err)
	}
	if mv.Rect.Left != 20 || mv.Rect.Top != 30 || mv.Rect.Width() != 500 || mv.Rect.Height() != 350 {
		t.Fatalf("MoveWindow rect: %+v", mv.Rect)
	}
	st, err := e.WindowState(ctx, w.hwnd, "hide")
	if err != nil {
		t.Fatalf("WindowState hide: %v", err)
	}
	if st.Visible {
		t.Fatalf("window should be hidden: %+v", st)
	}

	// Operations without a background target must fail instead of silently
	// falling back to the foreground (no foreground job may be enqueued).
	if _, err := e.TypeText(ctx, 0, nil, "x", TypeOptions{}); err == nil {
		t.Error("TypeText without a window should fail in background mode")
	}
	if _, err := e.Key(ctx, 0, nil, "Enter", false); err == nil {
		t.Error("Key without a window should fail in background mode")
	}
	if _, err := e.Scroll(ctx, 0, ScrollOptions{Delta: 1}); err == nil {
		t.Error("Scroll without a window should fail in background mode")
	}
	if q := e.FG.Status(); q.Total != 0 {
		t.Fatalf("background operations must not enqueue foreground jobs: %+v", q)
	}
}

func int32Ptr(v int32) *int32 { return &v }
