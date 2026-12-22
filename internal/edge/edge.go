//go:build windows

// Package edge discovers local Microsoft Edge browser windows so parallel
// tasks can drive separate windows instead of fighting over one.
//
// This is local UI Automation discovery only: the windows it finds can be
// targeted by the generic window/control tools (goui_window_info,
// goui_click, goui_key, ...). Edge control through edgeai (goui_remote_edge)
// is CDP-based and targets a profile/tab, not an hwnd. Edge windows living in
// a remote session are not visible to this local enumeration.
package edge

import (
	"strings"

	"goui/internal/appwin"
)

// browser selects msedge.exe content windows. Edge has no tray mode, so
// hidden or helper widget windows are filtered out in Windows.
var browser = appwin.Match{
	Name:      "Microsoft Edge",
	Processes: []string{"msedge.exe"},
	Classes:   []string{"chrome_widgetwin_1"},
}

// FindWindow locates an Edge browser window (restoring it from the tray if
// needed). hwnd may be zero to search.
func FindWindow(hwnd uintptr) (uintptr, error) {
	return appwin.Resolve(hwnd, browser)
}

// browserWindow reports whether a window is a usable Edge browser window:
// visible, class Chrome_WidgetWin_1 exactly, and not the undocked DevTools
// window. DevTools is only excluded when its title has no browser suffix
// ("DevTools - <page>"), so a normal Edge window showing a page whose title
// starts with "DevTools" is kept. Extension popups and PWA windows are Edge
// windows and are kept too.
func browserWindow(class string, visible bool, title string) bool {
	if !visible || !strings.EqualFold(class, "Chrome_WidgetWin_1") {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(title))
	if strings.HasPrefix(low, "devtools") && !strings.Contains(low, "microsoft edge") {
		return false
	}
	return true
}

// filterWindows keeps the browser windows of in, preserving its order.
func filterWindows(in []appwin.Window) []appwin.Window {
	out := make([]appwin.Window, 0, len(in))
	for _, w := range in {
		if browserWindow(w.Class, w.Visible, w.Title) {
			out = append(out, w)
		}
	}
	return out
}

// Windows lists every visible Edge browser window, best candidate first
// (foreground and unminimized first). Nothing is restored or activated. Each
// hwnd is a separate target for the generic window/control tools, so tasks can
// run in parallel, one per window.
func Windows() []appwin.Window {
	return filterWindows(appwin.List(browser))
}
