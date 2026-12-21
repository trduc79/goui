//go:build windows

// Package appwin locates the main window of a desktop application for UIA
// adapters, including apps that are running in the Windows system tray.
package appwin

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"goui/internal/w32"
)

// Match selects an application's main top-level window.
type Match struct {
	// Name is used in error messages, e.g. "Microsoft Teams".
	Name string
	// Processes are executable names, case-insensitive (e.g. "slack.exe").
	Processes []string
	// Classes are class-name substrings, case-insensitive (e.g.
	// "chrome_widgetwin").
	Classes []string
	// Title is an optional window-title substring, case-insensitive.
	Title string
}

func (m Match) name() string {
	if m.Name != "" {
		return m.Name
	}
	return "app"
}

// RestoreIfHidden shows hwnd without activating it when it is hidden, which is
// the state of an app's main window while it lives in the system tray. If the
// app still steals the foreground while being shown, the previously foreground
// window is restored. It reports whether the window was shown.
func RestoreIfHidden(hwnd uintptr) bool {
	if hwnd == 0 || w32.IsWindowVisible(hwnd) {
		return false
	}
	foreground := w32.RootWindow(w32.GetForegroundWindow())
	w32.ShowWindow(hwnd, w32.SW_SHOWNOACTIVATE)
	time.Sleep(300 * time.Millisecond)
	if foreground != 0 && foreground != w32.RootWindow(hwnd) &&
		w32.RootWindow(w32.GetForegroundWindow()) == w32.RootWindow(hwnd) {
		_ = w32.EnsureForeground(foreground, time.Second)
	}
	return true
}

// Resolve returns hwnd's root window when non-zero (restoring it from the tray
// if hidden), otherwise the best matching window found by Find.
func Resolve(hwnd uintptr, m Match) (uintptr, error) {
	if hwnd != 0 {
		if !w32.IsWindow(hwnd) {
			return 0, fmt.Errorf("%s window %#x does not exist", m.name(), hwnd)
		}
		h := w32.RootWindow(hwnd)
		RestoreIfHidden(h)
		return h, nil
	}
	return Find(m)
}

func hasProcess(processes []string, exe string) bool {
	for _, p := range processes {
		if strings.EqualFold(p, exe) {
			return true
		}
	}
	return false
}

func anyContains(s string, subs []string) bool {
	for _, sub := range subs {
		if sub != "" && strings.Contains(s, strings.ToLower(sub)) {
			return true
		}
	}
	return false
}

// score ranks a candidate window for Match. Negative means not a candidate.
//
// A visible window beats a hidden one, a matching title beats a mere class
// match, and empty-title helper shells rank below real content windows even
// when they are visible.
func score(m Match, visible bool, class, title string) int {
	classOK := anyContains(class, m.Classes)
	titleOK := m.Title != "" && strings.Contains(title, strings.ToLower(m.Title))
	if !classOK && !titleOK {
		return -1
	}
	s := 0
	if visible {
		s += 10
	}
	if titleOK {
		s += 20
	}
	if classOK {
		s += 2
	}
	if title != "" {
		s++
	} else {
		s -= 5
	}
	return s
}

// rank scores one top-level window for m; a negative score means it is not a
// candidate. Visible windows in use outrank minimized, hidden or other-profile
// ones: an app can have several windows (Teams allows several profiles).
func rank(m Match, h uintptr, visible bool, class, title string) int {
	s := score(m, visible, class, title)
	if s >= 0 && visible {
		if !w32.IsIconic(h) {
			s += 3
		}
		if w32.RootWindow(h) == w32.RootWindow(w32.GetForegroundWindow()) {
			s += 4
		}
	}
	return s
}

// Find returns the best matching top-level window for m. When the best match
// is hidden (the app is in the system tray), Find restores it without
// activation before returning.
func Find(m Match) (uintptr, error) {
	best := uintptr(0)
	bestScore := -1
	bestVisible := false
	w32.EnumTopLevel(func(h uintptr) bool {
		exe := strings.ToLower(w32.ProcessName(w32.WindowPID(h)))
		if !hasProcess(m.Processes, exe) {
			return true
		}
		visible := w32.IsWindowVisible(h)
		s := rank(m, h, visible, strings.ToLower(w32.ClassName(h)), strings.ToLower(w32.WindowCaption(h)))
		if s > bestScore {
			best, bestScore, bestVisible = h, s, visible
		}
		return true
	})
	if best == 0 {
		return 0, fmt.Errorf("%s window not found", m.name())
	}
	if !bestVisible {
		RestoreIfHidden(best)
	}
	return w32.RootWindow(best), nil
}

// Window is one matched top-level window.
type Window struct {
	HWND       uintptr `json:"hwnd"`
	Title      string  `json:"title"`
	Class      string  `json:"class"`
	Exe        string  `json:"exe"`
	PID        uint32  `json:"pid,omitempty"`
	Visible    bool    `json:"visible"`
	Minimized  bool    `json:"minimized"`
	Foreground bool    `json:"foreground"`
}

// List returns every top-level window of the app matching m, best candidate
// first using the same ranking as Find. Unlike Find it never restores hidden
// windows, so it is safe for discovery: each returned hwnd can be handed to an
// adapter to run a separate task (e.g. a detached Slack/Teams conversation).
func List(m Match) []Window {
	type scored struct {
		w Window
		s int
	}
	best := map[uintptr]scored{}
	fg := w32.RootWindow(w32.GetForegroundWindow())
	w32.EnumTopLevel(func(h uintptr) bool {
		exeRaw := w32.ProcessName(w32.WindowPID(h))
		if !hasProcess(m.Processes, strings.ToLower(exeRaw)) {
			return true
		}
		visible := w32.IsWindowVisible(h)
		class := w32.ClassName(h)
		title := w32.WindowCaption(h)
		s := rank(m, h, visible, strings.ToLower(class), strings.ToLower(title))
		if s < 0 {
			return true
		}
		root := w32.RootWindow(h)
		if cur, ok := best[root]; ok && cur.s >= s {
			return true
		}
		best[root] = scored{
			w: Window{
				HWND:       h,
				Title:      title,
				Class:      class,
				Exe:        exeRaw,
				PID:        w32.WindowPID(h),
				Visible:    visible,
				Minimized:  w32.IsIconic(h),
				Foreground: fg != 0 && root == fg,
			},
			s: s,
		}
		return true
	})
	list := make([]scored, 0, len(best))
	for _, sc := range best {
		list = append(list, sc)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].s != list[j].s {
			return list[i].s > list[j].s
		}
		return list[i].w.HWND < list[j].w.HWND
	})
	out := make([]Window, len(list))
	for i, sc := range list {
		out[i] = sc.w
	}
	return out
}
