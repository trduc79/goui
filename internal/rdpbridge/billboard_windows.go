//go:build windows

package rdpbridge

import (
	"context"
	"fmt"
	"image"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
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
// Input arrives as WM_CHAR: the host types each character and a submitting
// Enter into the Remote Desktop window (real keystrokes, or key messages posted
// to its input window in background mode), the remote client forwards them as
// key events, and the window's message pump turns them into characters and a
// terminating '\r'. The window must hold keyboard focus inside the session to
// receive them; the helper takes focus back when it loses it (-keep-focus).
type Billboard struct {
	title   string
	x, y, w int
	h       int

	hwnd uintptr

	mu        sync.Mutex
	bgra      []byte // current frame as top-down 32bpp BGRA
	cw        int
	ch        int
	code      image.Image // last code rendered, kept so the colour can change
	unfocused bool        // true while the billboard lacks keyboard focus
	busy      bool        // true while the helper runs a task: the code is yellow
	onStop    func()      // button bar: set by SetButtons; nil means no bar
	onRestart func()
	busyMax   time.Duration
	busyTimer *time.Timer

	version    string // shown right-aligned in the button bar (SetVersion)
	flip       bool   // alternates on each repaint tick: see wmTimer
	menuLabel  string // optional third button that opens a menu (SetMenuButton)
	menuItems  []MenuItem
	menuOpen   bool
	paintFails int  // paints whose bitmap copy failed or was cut short
	forceHand  bool // tests: always draw the code by hand

	logMu    sync.Mutex // guards the debug log; never held with bb.mu taken after it
	logOn    bool
	logMax   int
	logLines []string
	logFont  uintptr // created on the UI thread at first paint

	// The tab of a docking helper is a second Billboard that never activates
	// (passive): it shows caption under its code and runs onClick when clicked.
	passive bool
	caption string
	capFont uintptr // created on the UI thread at first paint
	onClick func()
	// Docking: leaving draws the code red while the focus is still held, hidden
	// says the window is off screen, lastInput is the last typed character or
	// click (unix nanoseconds), and partialTTL drops a half-typed line.
	leaving    bool
	hidden     atomic.Bool
	lastInput  atomic.Int64
	partialTTL atomic.Int64
	lastChar   time.Time // UI thread only
	dock       *Docker   // nil unless the helper docks
	presence   *Presence // told of the host's keys and clicks

	linebuf string // assembled on the UI thread only
	lines   chan string
	quit    chan struct{}

	partialMu sync.Mutex    // guards partial; never held with another lock
	partial   string        // a copy of linebuf for other goroutines (Partial)
	partialCh chan struct{} // signalled when partial changes (PartialChanged)
}

// NewBillboard creates and shows the billboard window at (x,y) sized w*h pixels
// (use the GVC pixel size, e.g. visualcode.Default() -> ~400). It starts a
// dedicated UI thread with the window's message pump and returns once the window
// exists.
func NewBillboard(title string, x, y, w, h int) (*Billboard, error) {
	return startBillboard(&Billboard{title: title, x: x, y: y, w: w, h: h})
}

// newTabWindow creates the tab: topmost and never activated. onClick runs on
// the window's thread and must not block.
func newTabWindow(title string, x, y, w, h int, onClick func()) (*Billboard, error) {
	return startBillboard(&Billboard{title: title, x: x, y: y, w: w, h: h, passive: true, onClick: onClick})
}

func startBillboard(bb *Billboard) (*Billboard, error) {
	bb.lines = make(chan string, 64)
	bb.quit = make(chan struct{})
	bb.partialCh = make(chan struct{}, 1)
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
	bb.mu.Lock()
	bb.code = img
	bb.redrawLocked()
	bb.mu.Unlock()
	bb.invalidate()
	return nil
}

// SetFocused shows whether the billboard has keyboard focus. Focused, the code
// is drawn black; unfocused, its dark modules are drawn red. The host reads the
// colour from the screen, so it can tell when a command will reach the helper.
func (bb *Billboard) SetFocused(focused bool) {
	bb.mu.Lock()
	changed := bb.unfocused == focused
	bb.unfocused = !focused
	if changed && bb.code != nil {
		bb.redrawLocked()
	}
	bb.mu.Unlock()
	if changed {
		bb.invalidate()
	}
}

// SetVersion shows text (for example "0.1.0 d8846a0") at the right end of the
// button bar, so a look at the VM's screen says which build the helper is.
func (bb *Billboard) SetVersion(v string) {
	bb.mu.Lock()
	bb.version = v
	bb.mu.Unlock()
	bb.invalidate()
}

// ButtonBarHeight is the height in pixels of the Stop/Restart bar along the
// bottom of the billboard. Make the window at least this much taller than the
// code when buttons are used.
const ButtonBarHeight = 44

// SetButtons shows a Stop and a Restart button in a bar along the bottom of the
// billboard and runs the given function when one is clicked. The buttons are
// drawn by the billboard itself, not as child windows: a real button would take
// keyboard focus when clicked, and the host's typing would then go to it. Clicking
// the bar gives the billboard focus instead.
func (bb *Billboard) SetButtons(onStop, onRestart func()) {
	bb.mu.Lock()
	bb.onStop, bb.onRestart = onStop, onRestart
	bb.mu.Unlock()
	bb.invalidate()
}

// MenuItem is one entry of the billboard's menu: a label and what clicking it runs.
type MenuItem struct {
	Label string
	Run   func()
}

// SetMenuButton shows a third button, to the right of Stop and Restart. Clicking it
// opens a row of the given items just above the bar; clicking an item closes the
// row and runs it (on its own goroutine); clicking anything else closes it. An
// empty label or no items removes the button. At most four items fit.
func (bb *Billboard) SetMenuButton(label string, items []MenuItem) {
	if len(items) > 4 {
		items = items[:4]
	}
	bb.mu.Lock()
	bb.menuLabel, bb.menuItems, bb.menuOpen = label, items, false
	bb.mu.Unlock()
	bb.invalidate()
}

// layoutLocked is the layout for the window's size and code. The caller holds
// bb.mu.
func (bb *Billboard) layoutLocked() boardLayout { return layoutBoard(bb.w, bb.h, bb.ch) }

// menuButtonRect is the menu button's rectangle (client coords).
func (bb *Billboard) menuButtonRect() rectStruct {
	return toRect(layoutBoard(bb.w, bb.h, 0).Menu)
}

// menuCellsLocked are the cells of the open menu: one per item and a last one
// that only closes it. The caller holds bb.mu.
func (bb *Billboard) menuCellsLocked() []rectStruct {
	codeH := bb.ch
	if codeH == 0 {
		codeH = bb.h - ButtonBarHeight - versionLineHeight
	}
	var out []rectStruct
	for _, r := range menuCells(bb.w, bb.h, codeH, len(bb.menuItems)+1) {
		out = append(out, toRect(r))
	}
	return out
}

// menuItemRect is the rectangle of menu item i (client coords): below the code,
// so an open menu never covers it.
func (bb *Billboard) menuItemRect(i int) rectStruct {
	bb.mu.Lock()
	defer bb.mu.Unlock()
	return bb.menuCellsLocked()[i]
}

// buttonRects returns the Stop and Restart button rectangles (client coords).
func (bb *Billboard) buttonRects() (stop, restart rectStruct) {
	l := layoutBoard(bb.w, bb.h, 0)
	return toRect(l.Stop), toRect(l.Restart)
}

func toRect(r image.Rectangle) rectStruct {
	return rectStruct{int32(r.Min.X), int32(r.Min.Y), int32(r.Max.X), int32(r.Max.Y)}
}

// click handles a left click at (x, y): it takes keyboard focus and runs a button
// if one was hit. The action runs on its own goroutine, never on the UI thread.
func (bb *Billboard) click(x, y int32) {
	procSetFocus.Call(bb.hwnd)
	bb.mu.Lock()
	onStop, onRestart := bb.onStop, bb.onRestart
	items, hasMenu, open := bb.menuItems, bb.menuLabel != "" && len(bb.menuItems) > 0, bb.menuOpen
	bb.mu.Unlock()
	if onStop == nil && onRestart == nil && !hasMenu {
		return
	}
	setOpen := func(v bool) {
		bb.mu.Lock()
		bb.menuOpen = v
		bb.mu.Unlock()
		bb.invalidate()
	}
	if open {
		// The open menu lies over the buttons: whatever is clicked closes it, and
		// only one of its items runs.
		for i, it := range items {
			if bb.menuItemRect(i).contains(x, y) && it.Run != nil {
				go it.Run()
			}
		}
		setOpen(false)
		return
	}
	stop, restart := bb.buttonRects()
	switch {
	case hasMenu && bb.menuButtonRect().contains(x, y):
		setOpen(true)
	case onStop != nil && stop.contains(x, y):
		go onStop()
	case onRestart != nil && restart.contains(x, y):
		go onRestart()
	}
}

func (r rectStruct) contains(x, y int32) bool {
	return x >= r.left && x < r.right && y >= r.top && y < r.bottom
}

// paintButtons draws the version line, the button bar and the open menu on hdc.
// The caller holds bb.mu.
func (bb *Billboard) paintButtons(hdc uintptr) {
	hasMenu := bb.menuLabel != "" && len(bb.menuItems) > 0
	if bb.onStop == nil && bb.onRestart == nil && !hasMenu {
		return
	}
	l := bb.layoutLocked()
	fill := func(r rectStruct, color uintptr) {
		brush, _, _ := procCreateSolidBrush.Call(color)
		procFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), brush)
		procDeleteObject.Call(brush)
	}
	text := func(r rectStruct, s string, format uintptr) {
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(utf16ptr(s))), ^uintptr(0), uintptr(unsafe.Pointer(&r)), format|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
	}
	fill(toRect(l.Bar), 0x00F0F0F0)
	procSetBkMode.Call(hdc, 1) // TRANSPARENT
	procSetTextColor.Call(hdc, 0x00202020)
	for _, b := range []struct {
		r     image.Rectangle
		text  string
		shown bool
	}{{l.Stop, "Stop", bb.onStop != nil}, {l.Restart, "Restart", bb.onRestart != nil}, {l.Menu, bb.menuLabel, hasMenu}} {
		if !b.shown {
			continue
		}
		fill(toRect(b.r), 0x00D8D8D8)
		text(toRect(b.r), b.text, dtCenter)
	}
	if bb.version != "" && !l.Version.Empty() {
		text(toRect(l.Version), bb.version, dtRight)
	}
	if !hasMenu || !bb.menuOpen {
		return
	}
	cells := bb.menuCellsLocked()
	if len(cells) == 0 {
		return
	}
	fill(rectStruct{0, cells[0].top - 2, int32(bb.w), int32(bb.h)}, 0x00F0F0F0)
	for i, r := range cells {
		label := "Close"
		if i < len(bb.menuItems) {
			label = bb.menuItems[i].Label
		}
		fill(r, 0x00F8E8D0) // light blue: it is a choice, not a bar button
		text(r, label, dtCenter)
	}
}

// Debug log: EnableLog turns on a small text area directly below the code that
// shows the last n log lines (at most 5), so a run can be followed on the board
// itself. Log adds a line. Only that area is repainted, so the code is not
// disturbed.
const (
	logLineHeight = 14
	logMaxLines   = 5
	logGap        = 4
)

// EnableLog shows the last n lines (1..5) of the log under the code.
func (bb *Billboard) EnableLog(n int) {
	if n < 1 {
		n = 1
	}
	if n > logMaxLines {
		n = logMaxLines
	}
	bb.logMu.Lock()
	bb.logOn, bb.logMax = true, n
	bb.logMu.Unlock()
	bb.invalidateLog()
}

// Log adds one line to the debug area. It is safe from any goroutine and does
// nothing until EnableLog is called.
func (bb *Billboard) Log(line string) {
	bb.logMu.Lock()
	if !bb.logOn {
		bb.logMu.Unlock()
		return
	}
	bb.logLines = append(bb.logLines, line)
	if len(bb.logLines) > bb.logMax {
		bb.logLines = bb.logLines[len(bb.logLines)-bb.logMax:]
	}
	bb.logMu.Unlock()
	bb.invalidateLog()
}

// logRect is the debug area in client coordinates, below the code.
func (bb *Billboard) logRect(codeH int) rectStruct {
	bb.logMu.Lock()
	n := bb.logMax
	bb.logMu.Unlock()
	top := int32(codeH + logGap)
	return rectStruct{0, top, int32(bb.w), top + int32(n*logLineHeight+4)}
}

func (bb *Billboard) invalidateLog() {
	if bb.hwnd == 0 {
		return
	}
	bb.mu.Lock()
	ch := bb.ch
	bb.mu.Unlock()
	if ch == 0 {
		return
	}
	r := bb.logRect(ch)
	procInvalidateRect.Call(bb.hwnd, uintptr(unsafe.Pointer(&r)), 0) // no erase: paintLog fills it
}

// paintLog draws the debug area on hdc. The caller holds bb.mu.
func (bb *Billboard) paintLog(hdc uintptr) {
	bb.logMu.Lock()
	on := bb.logOn
	lines := append([]string(nil), bb.logLines...)
	bb.logMu.Unlock()
	if !on || bb.ch == 0 {
		return
	}
	if bb.logFont == 0 {
		face := utf16ptr("Consolas")
		bb.logFont, _, _ = procCreateFontW.Call(^uintptr(11), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0x31, uintptr(unsafe.Pointer(face))) // height -12
	}
	r := bb.logRect(bb.ch)
	white, _, _ := procCreateSolidBrush.Call(0x00FFFFFF)
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), white)
	procDeleteObject.Call(white)
	old, _, _ := procSelectObject.Call(hdc, bb.logFont)
	procSetBkMode.Call(hdc, 1)
	procSetTextColor.Call(hdc, 0x00303030)
	for i, ln := range lines {
		lr := rectStruct{r.left + 4, r.top + 2 + int32(i*logLineHeight), r.right - 4, r.top + 2 + int32((i+1)*logLineHeight)}
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(utf16ptr(ln))), ^uintptr(0), uintptr(unsafe.Pointer(&lr)), dtSingleLine|dtEndEllipsis|dtNoPrefix)
	}
	procSelectObject.Call(hdc, old)
}

// IsBusy reports whether the busy light is on: a task is running.
func (bb *Billboard) IsBusy() bool {
	bb.mu.Lock()
	defer bb.mu.Unlock()
	return bb.busy
}

// SetBusyLimit sets how long the busy light may stay on: after d it turns itself
// off, so a task that never returns cannot keep the host from sending again.
// Zero means no limit.
func (bb *Billboard) SetBusyLimit(d time.Duration) {
	bb.mu.Lock()
	bb.busyMax = d
	bb.mu.Unlock()
}

// SetBusy turns the busy light on or off. While it is on, the code's dark modules
// are drawn amber, whatever the focus: the host reads that as "a task is
// running, do not type". It turns itself off after the busy limit.
func (bb *Billboard) SetBusy(busy bool) {
	bb.mu.Lock()
	if bb.busyTimer != nil {
		bb.busyTimer.Stop()
		bb.busyTimer = nil
	}
	changed := bb.busy != busy
	bb.busy = busy
	if busy && bb.busyMax > 0 {
		bb.busyTimer = time.AfterFunc(bb.busyMax, bb.expireBusy)
	}
	if changed && bb.code != nil {
		bb.redrawLocked()
	}
	bb.mu.Unlock()
	if changed {
		bb.invalidate()
	}
}

// expireBusy turns the busy light off when a task has run past the limit.
func (bb *Billboard) expireBusy() {
	bb.mu.Lock()
	if !bb.busy {
		bb.mu.Unlock()
		return
	}
	bb.busy = false
	bb.busyTimer = nil
	if bb.code != nil {
		bb.redrawLocked()
	}
	d := bb.busyMax
	bb.mu.Unlock()
	bb.invalidate()
	Logf("helper: a task has run for over %v; the code is no longer yellow, so the host may send again", d.Round(time.Second))
}

// redrawLocked rebuilds the frame from the current code and focus state. The
// caller holds bb.mu.
func (bb *Billboard) redrawLocked() {
	b := bb.code.Bounds()
	w, h := b.Dx(), b.Dy()
	buf := make([]byte, w*h*4)
	i := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, _ := bb.code.At(b.Min.X+x, b.Min.Y+y).RGBA()
			lum := byte((r>>8 + g>>8 + bl>>8) / 3)
			if bb.busy && lum < 128 {
				// Dark module: dark amber while a task runs (B,G,R,A). Its luma is
				// still well below white, so the decoder reads the code.
				buf[i], buf[i+1], buf[i+2], buf[i+3] = 0, 140, 190, 0xFF
			} else if (bb.unfocused || bb.leaving) && lum < 128 {
				// Dark module: red while unfocused. Its luma stays well below the
				// light modules, so the decoder still reads the code.
				buf[i], buf[i+1], buf[i+2], buf[i+3] = 0, 0, 0xFF, 0xFF
			} else {
				if bb.flip && lum >= 128 {
					lum -= 4 // light module a hair darker: still far above the dark ones
				}
				buf[i], buf[i+1], buf[i+2], buf[i+3] = lum, lum, lum, 0xFF
			}
			i += 4
		}
	}
	bb.bgra, bb.cw, bb.ch = buf, w, h
}

func (bb *Billboard) invalidate() {
	if bb.hwnd != 0 {
		procInvalidateRect.Call(bb.hwnd, 0, 0) // no erase: paint draws the whole window
	}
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

// setLeaving draws the code red while the helper is about to dock, so the host
// types nothing, while the board keeps the focus.
func (bb *Billboard) setLeaving(leaving bool) {
	bb.mu.Lock()
	changed := bb.leaving != leaving
	bb.leaving = leaving
	if changed && bb.code != nil {
		bb.redrawLocked()
	}
	bb.mu.Unlock()
	if changed {
		bb.invalidate()
	}
}

// Leaving reports that the helper is about to dock.
func (bb *Billboard) Leaving() bool {
	bb.mu.Lock()
	defer bb.mu.Unlock()
	return bb.leaving
}

// Hidden reports that the billboard is docked: off screen.
func (bb *Billboard) Hidden() bool { return bb.hidden.Load() }

// hide takes the window off the screen.
func (bb *Billboard) hide() {
	bb.hidden.Store(true)
	w32.ShowWindow(bb.hwnd, swHide)
}

// show puts the window back on top without activating it.
func (bb *Billboard) show() {
	procSetWindowPos.Call(bb.hwnd, ^uintptr(0), 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpShowWindow)
	bb.hidden.Store(false)
	bb.invalidate()
}

// paintCaption writes the tab's caption in the strip under its code, in a font
// that reaches the scripts of the greetings. Caller holds bb.mu.
func (bb *Billboard) paintCaption(hdc uintptr, w, h int32) {
	if bb.caption == "" {
		return
	}
	if bb.capFont == 0 {
		face := utf16ptr("Segoe UI")
		bb.capFont, _, _ = procCreateFontW.Call(^uintptr(13), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(face))) // height -14
	}
	r := rectStruct{0, h - tabLabelHeight, w, h}
	old, _, _ := procSelectObject.Call(hdc, bb.capFont)
	procSetBkMode.Call(hdc, 1) // TRANSPARENT
	procSetTextColor.Call(hdc, 0x00202020)
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(utf16ptr(bb.caption))), ^uintptr(0), uintptr(unsafe.Pointer(&r)), dtCenter|dtVCenter|dtSingleLine|dtNoPrefix)
	procSelectObject.Call(hdc, old)
}

func (bb *Billboard) setCaption(s string) {
	bb.mu.Lock()
	bb.caption = s
	bb.mu.Unlock()
	bb.invalidate()
}

// expirePartial drops a half-typed line older than partialTTL. It runs on the
// UI thread.
func (bb *Billboard) expirePartial(now time.Time) {
	if bb.linebuf != "" && partialExpired(bb.lastChar, now, time.Duration(bb.partialTTL.Load())) {
		Logf("helper: dropping a half-typed line of %d characters", len(bb.linebuf))
		bb.linebuf = ""
		bb.setPartial("")
	}
}

// SetPresence has the billboard report the keys and clicks it receives. Call it
// before serving.
func (bb *Billboard) SetPresence(p *Presence) { bb.presence = p }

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

	exStyle, style := uintptr(wsExTopmost|wsExToolWindow), uintptr(wsPopup|wsVisible)
	if bb.passive {
		exStyle, style = exStyle|wsExNoActivate, wsPopup
	}
	hwnd, _, callErr := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16ptr(bb.title))),
		style,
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
	if bb.passive {
		bb.show()
	} else {
		procShowWindow.Call(hwnd, swShow)
		procSetFocus.Call(hwnd)
	}
	procSetTimer.Call(hwnd, repaintTimerID, repaintEvery, 0)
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

// paint draws the whole window into a memory bitmap and copies it to the screen
// in one step. Drawing straight on the window (erase to white, then the code, row
// by row) let a remote desktop client send a half-drawn frame: a white or torn
// billboard the host cannot read, which stayed that way until something repainted.
func (bb *Billboard) paint(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	w, h := int32(bb.w), int32(bb.h)
	memdc, _, _ := procCreateCompatibleDC.Call(hdc)
	bmp := uintptr(0)
	target := hdc
	var old uintptr
	if memdc != 0 {
		bmp, _, _ = procCreateCompatibleBitmap.Call(hdc, uintptr(w), uintptr(h))
		if bmp != 0 {
			old, _, _ = procSelectObject.Call(memdc, bmp)
			target = memdc
		}
	}
	full := rectStruct{0, 0, w, h}
	white, _, _ := procCreateSolidBrush.Call(0x00FFFFFF)
	procFillRect.Call(target, uintptr(unsafe.Pointer(&full)), white)
	procDeleteObject.Call(white)

	var failMsg string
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
		lines, _, callErr := procStretchDIBits.Call(
			target,
			0, 0, uintptr(int32(bb.cw)), uintptr(int32(bb.ch)),
			0, 0, uintptr(int32(bb.cw)), uintptr(int32(bb.ch)),
			uintptr(unsafe.Pointer(&bb.bgra[0])),
			uintptr(unsafe.Pointer(&bih)),
			dibRGBColors, srcCopy,
		)
		if int32(lines) != int32(bb.ch) || bb.forceHand {
			// The bitmap copy failed or was cut short: that is a white or half-drawn
			// code. Say so on the log, and draw the code module by module instead.
			bb.paintFails++
			if bb.paintFails <= 3 || bb.paintFails%50 == 0 {
				// Logged after bb.mu is released: the log line repaints the billboard.
				failMsg = fmt.Sprintf("helper: billboard paint copied %d of %d rows (%v, memory DC %v); drawing the code by hand", int32(lines), bb.ch, callErr, target == memdc && memdc != 0)
			}
			bb.paintByHand(target)
		}
	}
	bb.paintLog(target)
	bb.paintButtons(target)
	bb.paintCaption(target, w, h)
	bb.mu.Unlock()

	if target == memdc && memdc != 0 {
		procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memdc, 0, 0, srcCopy)
		procSelectObject.Call(memdc, old)
	}
	if bmp != 0 {
		procDeleteObject.Call(bmp)
	}
	if memdc != 0 {
		procDeleteDC.Call(memdc)
	}
	procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if failMsg != "" {
		Logf("%s", failMsg)
	}
}

// paintByHand draws the code from its pixel buffer as horizontal runs of one
// colour, with plain fills. It is slower than one bitmap copy but does not depend
// on it. The caller holds bb.mu.
func (bb *Billboard) paintByHand(hdc uintptr) {
	w, h := bb.cw, bb.ch
	brushes := map[uint32]uintptr{}
	defer func() {
		for _, b := range brushes {
			procDeleteObject.Call(b)
		}
	}()
	for y := 0; y < h; y++ {
		row := bb.bgra[y*w*4 : (y+1)*w*4]
		x := 0
		for x < w {
			c := uint32(row[x*4]) | uint32(row[x*4+1])<<8 | uint32(row[x*4+2])<<16 // B,G,R
			x2 := x + 1
			for x2 < w && uint32(row[x2*4])|uint32(row[x2*4+1])<<8|uint32(row[x2*4+2])<<16 == c {
				x2++
			}
			if c != 0x00FFFFFF { // the canvas is already white
				br, ok := brushes[c]
				if !ok {
					colorref := uintptr(c>>16&0xFF | c&0xFF00 | (c&0xFF)<<16) // BGR -> COLORREF 0x00BBGGRR
					br, _, _ = procCreateSolidBrush.Call(colorref)
					brushes[c] = br
				}
				r := rectStruct{int32(x), int32(y), int32(x2), int32(y + 1)}
				procFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), br)
			}
			x = x2
		}
	}
}

func (bb *Billboard) onChar(ch uintptr) {
	now := time.Now()
	bb.lastInput.Store(now.UnixNano())
	bb.presence.Heard()
	bb.expirePartial(now)
	bb.lastChar = now
	r := rune(ch)
	if r == '\r' || r == '\n' {
		if bb.linebuf != "" {
			select {
			case bb.lines <- bb.linebuf:
			default: // reader not keeping up: drop; the link will retransmit
			}
			bb.linebuf = ""
			bb.setPartial("")
		}
		return
	}
	bb.linebuf += string(r)
	bb.setPartial(bb.linebuf)
}

// setPartial publishes the line typed so far to Partial and signals
// PartialChanged. It runs on the UI thread.
func (bb *Billboard) setPartial(s string) {
	bb.partialMu.Lock()
	bb.partial = s
	bb.partialMu.Unlock()
	select {
	case bb.partialCh <- struct{}{}:
	default: // a signal is already pending
	}
}

// Partial returns the line typed so far, before its Enter.
func (bb *Billboard) Partial() string {
	bb.partialMu.Lock()
	defer bb.partialMu.Unlock()
	return bb.partial
}

// PartialChanged is signalled when the line typed so far changes. Signals
// coalesce: read Partial after one.
func (bb *Billboard) PartialChanged() <-chan struct{} { return bb.partialCh }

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
	case wmEraseBkgnd:
		return 1 // paint covers the whole window
	case wmTimer:
		// Repaint now and then: a frame a remote desktop client lost or tore is
		// put right within a few seconds instead of staying until the next change.
		// The picture is changed a little each time (light modules alternate between
		// two near-white greys). A remote desktop client can keep a stale or blank
		// picture of a big area while the helper's own screen is right; an identical
		// repaint sends nothing, so it would never heal. A different one is sent again.
		if bb := bbLookup(hwnd); bb != nil {
			bb.expirePartial(time.Now())
			bb.mu.Lock()
			bb.flip = !bb.flip
			if bb.code != nil {
				bb.redrawLocked()
			}
			bb.mu.Unlock()
		}
		procInvalidateRect.Call(hwnd, 0, 0)
		// And stay on top: another top-level window must not cover the code.
		procSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		return 0
	case wmChar:
		if bb := bbLookup(hwnd); bb != nil && !bb.passive {
			bb.onChar(wparam)
			return 0
		}
	case wmLButtonUp:
		if bb := bbLookup(hwnd); bb != nil {
			bb.presence.Heard()
			if bb.passive {
				if bb.onClick != nil {
					bb.onClick()
				}
				return 0
			}
			bb.lastInput.Store(time.Now().UnixNano())
			bb.click(int32(int16(lparam&0xFFFF)), int32(int16((lparam>>16)&0xFFFF)))
			return 0
		}
	case wmMouseActivate:
		if bb := bbLookup(hwnd); bb != nil && bb.passive {
			return maNoActivate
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
	procSetTimer         = bbUser32.NewProc("SetTimer")
	procSetWindowPos     = bbUser32.NewProc("SetWindowPos")

	procCreateCompatibleDC     = bbGDI32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = bbGDI32.NewProc("CreateCompatibleBitmap")
	procBitBlt                 = bbGDI32.NewProc("BitBlt")
	procDeleteDC               = bbGDI32.NewProc("DeleteDC")

	procStretchDIBits    = bbGDI32.NewProc("StretchDIBits")
	procCreateSolidBrush = bbGDI32.NewProc("CreateSolidBrush")
	procDeleteObject     = bbGDI32.NewProc("DeleteObject")
	procSetBkMode        = bbGDI32.NewProc("SetBkMode")
	procSetTextColor     = bbGDI32.NewProc("SetTextColor")
	procFillRect         = bbUser32.NewProc("FillRect")
	procDrawTextW        = bbUser32.NewProc("DrawTextW")
	procCreateFontW      = bbGDI32.NewProc("CreateFontW")
	procSelectObject     = bbGDI32.NewProc("SelectObject")

	procGetModuleHandleW = bbKernel32.NewProc("GetModuleHandleW")
)

const (
	wsPopup        = 0x80000000
	wsVisible      = 0x10000000
	wsExTopmost    = 0x00000008
	wsExToolWindow = 0x00000080
	wsExNoActivate = 0x08000000

	swHide          = 0
	swpShowWindow   = 0x0040
	wmMouseActivate = 0x0021
	maNoActivate    = 3

	wmDestroy    = 0x0002
	wmPaint      = 0x000F
	wmClose      = 0x0010
	wmChar       = 0x0102
	wmEraseBkgnd = 0x0014
	wmTimer      = 0x0113

	swpNoSize      = 0x0001
	swpNoMove      = 0x0002
	swpNoActivate  = 0x0010
	repaintTimerID = 1
	repaintEvery   = 2000 // ms
	wmLButtonUp    = 0x0202

	dtCenter      = 0x0001
	dtRight       = 0x0002
	dtVCenter     = 0x0004
	dtSingleLine  = 0x0020
	dtNoPrefix    = 0x0800
	dtEndEllipsis = 0x8000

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
