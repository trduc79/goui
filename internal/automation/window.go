package automation

import (
	"context"
	"fmt"
	"sort"
	"time"

	"goui/internal/w32"
)

// AllWindows lists top-level windows. By default only visible windows with a
// title are returned; includeHidden also lists hidden and untitled windows.
func (e *Engine) AllWindows(includeHidden bool) []Window {
	all := w32.TopLevelWindows()
	out := make([]Window, 0, len(all))
	for _, wi := range all {
		if !includeHidden && (!wi.Visible || wi.Title == "") {
			continue
		}
		out = append(out, windowFromW32(wi))
	}
	return out
}

// FindWindows returns top-level windows matching q, foreground first.
func (e *Engine) FindWindows(q WindowQuery) []Window {
	includeHidden := q.IncludeHidden || q.HWND != 0
	all := w32.TopLevelWindows()
	out := make([]Window, 0)
	for _, wi := range all {
		if !includeHidden && !wi.Visible {
			continue
		}
		// When only listing (no criteria), skip untitled windows.
		if q.Empty() && !includeHidden && wi.Title == "" {
			continue
		}
		w := windowFromW32(wi)
		if matchWindow(w, q) {
			out = append(out, w)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Foreground && !out[j].Foreground
	})
	return out
}

// ResolveWindow returns the first window matching q.
func (e *Engine) ResolveWindow(q WindowQuery) (Window, error) {
	wins := e.FindWindows(q)
	if len(wins) == 0 {
		return Window{}, fmt.Errorf("no window found matching %s", q.String())
	}
	return wins[0], nil
}

// WindowInfo returns current details for a handle.
func (e *Engine) WindowInfo(hwnd uintptr) (Window, error) {
	if !w32.IsWindow(hwnd) {
		return Window{}, fmt.Errorf("window %#x does not exist", hwnd)
	}
	return windowFromW32(w32.BuildWindowInfo(hwnd)), nil
}

// WindowForControl returns the top-level window that contains control hwnd.
func (e *Engine) WindowForControl(ctrlHwnd uintptr) (Window, error) {
	if !w32.IsWindow(ctrlHwnd) {
		return Window{}, fmt.Errorf("control %#x does not exist", ctrlHwnd)
	}
	root := w32.RootWindow(ctrlHwnd)
	if root == 0 {
		return Window{}, fmt.Errorf("control %#x has no top-level window", ctrlHwnd)
	}
	return e.WindowInfo(root)
}

// ForegroundWindow returns details of the current foreground window.
func (e *Engine) ForegroundWindow() (Window, error) {
	h := w32.GetForegroundWindow()
	if h == 0 {
		return Window{}, fmt.Errorf("no foreground window")
	}
	return e.WindowInfo(h)
}

// WaitWindow polls until a matching window appears or ctx/timeout expires.
func (e *Engine) WaitWindow(ctx context.Context, q WindowQuery, timeout time.Duration) (Window, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		if wins := e.FindWindows(q); len(wins) > 0 {
			return wins[0], nil
		}
		select {
		case <-ctx.Done():
			return Window{}, fmt.Errorf("window matching %s did not appear within %s", q.String(), timeout)
		case <-t.C:
		}
	}
}

// MoveWindow moves/resizes a window, leaving omitted fields unchanged.
func (e *Engine) MoveWindow(hwnd uintptr, x, y, width, height *int32) (Window, error) {
	if !w32.IsWindow(hwnd) {
		return Window{}, fmt.Errorf("window %#x does not exist", hwnd)
	}
	rect, err := w32.GetWindowRect(hwnd)
	if err != nil {
		return Window{}, err
	}
	nx, ny, nw, nh := rect.Left, rect.Top, rect.Width(), rect.Height()
	if x != nil {
		nx = *x
	}
	if y != nil {
		ny = *y
	}
	if width != nil {
		nw = *width
	}
	if height != nil {
		nh = *height
	}
	if nw <= 0 || nh <= 0 {
		return Window{}, fmt.Errorf("invalid window size %dx%d", nw, nh)
	}
	if !w32.SetWindowPos(hwnd, 0, nx, ny, nw, nh, w32.SWP_NOZORDER|w32.SWP_NOACTIVATE) {
		return Window{}, fmt.Errorf("SetWindowPos failed for window %#x", hwnd)
	}
	return e.WindowInfo(hwnd)
}

// WindowState performs a state change on a window: show, hide, maximize,
// minimize, restore, activate or close.
func (e *Engine) WindowState(ctx context.Context, hwnd uintptr, action string) (Window, error) {
	if !w32.IsWindow(hwnd) {
		return Window{}, fmt.Errorf("window %#x does not exist", hwnd)
	}
	switch action {
	case "show":
		w32.ShowWindow(hwnd, w32.SW_SHOWNOACTIVATE)
	case "hide":
		w32.ShowWindow(hwnd, w32.SW_HIDE)
	case "maximize":
		w32.ShowWindow(hwnd, w32.SW_MAXIMIZE)
	case "minimize":
		w32.ShowWindow(hwnd, w32.SW_SHOWMIN)
	case "restore":
		w32.ShowWindow(hwnd, w32.SW_RESTORE)
	case "activate", "foreground":
		if err := e.FG.SubmitForeground(ctx, hwnd, "activate window", func() error {
			return w32.EnsureForeground(hwnd, 3*time.Second)
		}); err != nil {
			return Window{}, err
		}
	case "close":
		if !w32.PostMessage(hwnd, w32.WM_CLOSE, 0, 0) {
			return Window{}, fmt.Errorf("PostMessage WM_CLOSE failed for %#x", hwnd)
		}
		time.Sleep(80 * time.Millisecond)
		if !w32.IsWindow(hwnd) {
			return Window{HWND: hwnd}, nil
		}
	default:
		return Window{}, fmt.Errorf("unknown window state %q (use show, hide, maximize, minimize, restore, activate, close)", action)
	}
	return e.WindowInfo(hwnd)
}
