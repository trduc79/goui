//go:build windows

package w32

import (
	"sync"
	"syscall"
)

var (
	enumWinMu        sync.Mutex
	enumWinCollector func(uintptr) bool
	enumWinCB        = syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
		if enumWinCollector != nil && !enumWinCollector(hwnd) {
			return 0
		}
		return 1
	})

	enumChildMu        sync.Mutex
	enumChildCollector func(uintptr) bool
	enumChildCB        = syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
		if enumChildCollector != nil && !enumChildCollector(hwnd) {
			return 0
		}
		return 1
	})
)

// EnumTopLevel calls fn for each top-level window in Z order until fn returns false.
func EnumTopLevel(fn func(hwnd uintptr) bool) {
	enumWinMu.Lock()
	defer enumWinMu.Unlock()
	enumWinCollector = fn
	defer func() { enumWinCollector = nil }()
	procEnumWindows.Call(enumWinCB, 0)
}

// EnumChildren calls fn for every descendant window of parent (depth-first
// order as provided by EnumChildWindows) until fn returns false.
func EnumChildren(parent uintptr, fn func(hwnd uintptr) bool) {
	if parent == 0 {
		return
	}
	enumChildMu.Lock()
	defer enumChildMu.Unlock()
	enumChildCollector = fn
	defer func() { enumChildCollector = nil }()
	procEnumChildWindows.Call(parent, enumChildCB, 0)
}

// WindowInfo describes a top-level window.
type WindowInfo struct {
	HWND       uintptr `json:"hwnd"`
	Title      string  `json:"title"`
	Class      string  `json:"class"`
	PID        uint32  `json:"pid"`
	Exe        string  `json:"exe"`
	Rect       RECT    `json:"rect"`
	Visible    bool    `json:"visible"`
	Enabled    bool    `json:"enabled"`
	Minimized  bool    `json:"minimized"`
	Maximized  bool    `json:"maximized"`
	Foreground bool    `json:"foreground"`
	TopMost    bool    `json:"topmost"`
	Owner      uintptr `json:"owner,omitempty"`
}

// BuildWindowInfo fills in details for a single window.
func BuildWindowInfo(hwnd uintptr) WindowInfo {
	pid := WindowPID(hwnd)
	rect, _ := GetWindowRect(hwnd)
	fg := GetForegroundWindow()
	info := WindowInfo{
		HWND:       hwnd,
		Title:      WindowCaption(hwnd),
		Class:      ClassName(hwnd),
		PID:        pid,
		Exe:        ProcessName(pid),
		Rect:       rect,
		Visible:    IsWindowVisible(hwnd),
		Enabled:    IsWindowEnabled(hwnd),
		Minimized:  IsIconic(hwnd),
		Maximized:  IsZoomed(hwnd),
		Foreground: fg != 0 && RootWindow(fg) == RootWindow(hwnd),
		TopMost:    IsTopMost(hwnd),
		Owner:      OwnerWindow(hwnd),
	}
	return info
}

// TopLevelWindows returns all top-level windows in Z order.
func TopLevelWindows() []WindowInfo {
	var out []WindowInfo
	exeByPID := map[uint32]string{}
	EnumTopLevel(func(hwnd uintptr) bool {
		info := BuildWindowInfo(hwnd)
		if info.Exe != "" {
			if e, ok := exeByPID[info.PID]; ok {
				info.Exe = e
			} else {
				exeByPID[info.PID] = info.Exe
			}
		}
		out = append(out, info)
		return true
	})
	return out
}
