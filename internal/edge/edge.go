//go:build windows

// Package edge discovers local Microsoft Edge browser windows so parallel
// tasks can drive separate windows instead of fighting over one.
//
// This is local UI Automation discovery only: the windows it finds can be
// targeted by the generic window/control tools (goui_window_info,
// goui_click, goui_key, ...). Edge control through edgeai (goui_remote_edge)
// is CDP-based and targets a profile/tab, not an hwnd; when Edge runs in a
// remote session this package lists nothing locally.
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

// browserWindow reports whether a window is a visible Edge browser window.
// Chrome_WidgetWin_0 are helper windows and hidden windows are not usable
// targets.
func browserWindow(class string, visible bool) bool {
	return visible && strings.Contains(strings.ToLower(class), "chrome_widgetwin_1")
}

// Windows lists every visible Edge browser window, best candidate first
// (foreground and unminimized first). Nothing is restored or activated. Each
// hwnd is a separate target for the generic window/control tools, so tasks can
// run in parallel, one per window.
func Windows() []appwin.Window {
	all := appwin.List(browser)
	out := make([]appwin.Window, 0, len(all))
	for _, w := range all {
		if browserWindow(w.Class, w.Visible) {
			out = append(out, w)
		}
	}
	return out
}
