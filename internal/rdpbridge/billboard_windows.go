//go:build windows

package rdpbridge

import (
	"context"
	"fmt"
	"image"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"goui/internal/w32"
)

// Billboard is the in-session helper's window: it both renders GVC-1 codes for
// the host to screenshot (ScreenWriter) and collects the lines the host types
// (LineReader), so one window is the whole optical endpoint the helper runs.
//
// IMPORTANT: this is GUI syscall code that only runs meaningfully inside a real
// desktop/RDP session; it is reviewed but not covered by automated tests (CI has
// no session). The host-side adapters in optical_windows.go and the entire link,
// codec and session stack above are what the tests exercise.
//
// Input arrives as WM_CHAR: the host's KeyTyper posts each character and a
// submitting Enter, which the window's message pump turns into a terminating
// '\r'. The window must hold keyboard focus inside the session to receive them
// (the plan's click channel re-focuses it if the user clicks away).
type Billboard struct {
	title   string
	x, y, w int
	h       int

	hwnd uintptr

	mu   sync.Mutex
	bgra []byte // current frame as top-down 32bpp BGRA
	cw   int
	ch   int

	linebuf string // assembled on the UI thread only
	lines   chan string
	quit    chan struct{}
}

// NewBillboard creates and shows the billboard window at (x,y) sized w*h pixels
// (use the GVC pixel size, e.g. visualcode.Default() -> ~400). It starts a
// dedicated UI thread with the window's message pump and returns once the window
// exists.
func NewBillboard(title string, x, y, w, h int) (*Billboard, error) {
	bb := &Billboard{
		title: title, x: x, y: y, w: w, h: h,
		lines: make(chan string, 64),
		quit:  make(chan struct{}),
	}
	errc := make(chan error, 1)
	go bb.run(errc)
	if err := <-errc; err != nil {
		return nil, err
	}
	return bb, nil
}

// HWND returns the billboard's window handle (0 until created).
func (bb *Billboard) HWND() uintptr { return bb.hwnd }

// Render paints img onto the billboard. It satisfies ScreenWriter.
func (bb *Billboard) Render(img image.Image) error {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	buf := make([]byte, w*h*4)
	i := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			lum := byte((r>>8 + g>>8 + bl>>8) / 3)
			buf[i], buf[i+1], buf[i+2], buf[i+3] = lum, lum, lum, 0xFF
			i += 4
		}
	}
	bb.mu.Lock()
	bb.bgra, bb.cw, bb.ch = buf, w, h
	bb.mu.Unlock()
	if bb.hwnd != 0 {
		procInvalidateRect.Call(bb.hwnd, 0, 1) // TRUE: erase background
	}
	return nil
}

// ReadLine returns the next complete typed line. It satisfies LineReader.
func (bb *Billboard) ReadLine(ctx context.Context) (string, error) {
	select {
	case l := <-bb.lines:
		return l, nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-bb.quit:
		return "", ErrClosed
	}
}

// Close destroys the window and stops the pump.
func (bb *Billboard) Close() error {
	if bb.hwnd != 0 {
		w32.PostMessage(bb.hwnd, wmClose, 0, 0)
	}
	return nil
}

func (bb *Billboard) run(errc chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hinst, _, _ := procGetModuleHandleW.Call(0)
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	className := utf16ptr("GouiBillboard")

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   wndProcCB,
		hInstance:     hinst,
		hCursor:       cursor,
		hbrBackground: colorWindow + 1,
		lpszClassName: className,
	}
	// Ignore the error: a non-zero atom or "class already exists" are both fine.
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, callErr := procCreateWindowExW.Call(
		wsExTopmost|wsExToolWindow,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16ptr(bb.title))),
		wsPopup|wsVisible,
		uintptr(int32(bb.x)), uintptr(int32(bb.y)),
		uintptr(int32(bb.w)), uintptr(int32(bb.h)),
		0, 0, hinst, 0,
	)
	if hwnd == 0 {
		errc <- fmt.Errorf("rdpbridge: CreateWindowExW failed: %v", callErr)
		return
	}
	bb.hwnd = hwnd
	bbStore(hwnd, bb)
	procShowWindow.Call(hwnd, swShow)
	procSetFocus.Call(hwnd)
	errc <- nil

	var msg msgStruct
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 { // 0 = WM_QUIT, -1 = error
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
	bbDelete(hwnd)
	close(bb.quit)
}

func (bb *Billboard) paint(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	bb.mu.Lock()
	if len(bb.bgra) > 0 && bb.cw > 0 && bb.ch > 0 {
		bih := bitmapInfoHeader{
			biSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			biWidth:       int32(bb.cw),
			biHeight:      -int32(bb.ch), // negative: top-down rows
			biPlanes:      1,
			biBitCount:    32,
			biCompression: biRGB,
		}
		procStretchDIBits.Call(
			hdc,
			0, 0, uintptr(int32(bb.cw)), uintptr(int32(bb.ch)),
			0, 0, uintptr(int32(bb.cw)), uintptr(int32(bb.ch)),
			uintptr(unsafe.Pointer(&bb.bgra[0])),
			uintptr(unsafe.Pointer(&bih)),
			dibRGBColors, srcCopy,
		)
	}
	bb.mu.Unlock()
	procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
}

func (bb *Billboard) onChar(ch uintptr) {
	r := rune(ch)
	if r == '\r' || r == '\n' {
		if bb.linebuf != "" {
			select {
			case bb.lines <- bb.linebuf:
			default: // reader not keeping up: drop; the link will retransmit
			}
			bb.linebuf = ""
		}
		return
	}
	bb.linebuf += string(r)
}

// --- window-procedure dispatch (hwnd -> *Billboard) ---

var (
	bbMu     sync.Mutex
	bbByHWND = map[uintptr]*Billboard{}

	wndProcCB = syscall.NewCallback(billboardWndProc)
)

func bbStore(hwnd uintptr, bb *Billboard) {
	bbMu.Lock()
	bbByHWND[hwnd] = bb
	bbMu.Unlock()
}

func bbDelete(hwnd uintptr) {
	bbMu.Lock()
	delete(bbByHWND, hwnd)
	bbMu.Unlock()
}

func bbLookup(hwnd uintptr) *Billboard {
	bbMu.Lock()
	defer bbMu.Unlock()
	return bbByHWND[hwnd]
}

func billboardWndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	switch msg {
	case wmPaint:
		if bb := bbLookup(hwnd); bb != nil {
			bb.paint(hwnd)
			return 0
		}
	case wmChar:
		if bb := bbLookup(hwnd); bb != nil {
			bb.onChar(wparam)
			return 0
		}
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wparam, lparam)
	return r
}

// NewWindowsHelperTransport wires a Billboard into the helper optical Transport:
// it renders frames to the billboard and reads frames from the lines typed into
// it. Pair it with a Link (and a Sealer) exactly like the loopback tests.
func NewWindowsHelperTransport(bb *Billboard, o OpticalOptions) Transport {
	return NewHelperTransport(bb, bb, o)
}

func utf16ptr(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return nil
	}
	return p
}

// --- Win32 procs, structs and constants (kept local so w32 is untouched) ---

var (
	bbUser32   = syscall.NewLazyDLL("user32.dll")
	bbGDI32    = syscall.NewLazyDLL("gdi32.dll")
	bbKernel32 = syscall.NewLazyDLL("kernel32.dll")

	procRegisterClassExW = bbUser32.NewProc("RegisterClassExW")
	procCreateWindowExW  = bbUser32.NewProc("CreateWindowExW")
	procDefWindowProcW   = bbUser32.NewProc("DefWindowProcW")
	procPostQuitMessage  = bbUser32.NewProc("PostQuitMessage")
	procGetMessageW      = bbUser32.NewProc("GetMessageW")
	procTranslateMessage = bbUser32.NewProc("TranslateMessage")
	procDispatchMessageW = bbUser32.NewProc("DispatchMessageW")
	procInvalidateRect   = bbUser32.NewProc("InvalidateRect")
	procBeginPaint       = bbUser32.NewProc("BeginPaint")
	procEndPaint         = bbUser32.NewProc("EndPaint")
	procShowWindow       = bbUser32.NewProc("ShowWindow")
	procSetFocus         = bbUser32.NewProc("SetFocus")
	procLoadCursorW      = bbUser32.NewProc("LoadCursorW")

	procStretchDIBits = bbGDI32.NewProc("StretchDIBits")

	procGetModuleHandleW = bbKernel32.NewProc("GetModuleHandleW")
)

const (
	wsPopup        = 0x80000000
	wsVisible      = 0x10000000
	wsExTopmost    = 0x00000008
	wsExToolWindow = 0x00000080

	wmDestroy = 0x0002
	wmPaint   = 0x000F
	wmClose   = 0x0010
	wmChar    = 0x0102

	swShow      = 5
	idcArrow    = 32512
	colorWindow = 5

	biRGB        = 0
	dibRGBColors = 0
	srcCopy      = 0x00CC0020
)

type wndClassExW struct {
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

type pointStruct struct{ x, y int32 }

type msgStruct struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      pointStruct
}

type rectStruct struct{ left, top, right, bottom int32 }

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     rectStruct
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}
