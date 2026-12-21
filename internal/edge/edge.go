//go:build windows

// Package edge discovers Microsoft Edge windows so parallel tasks can drive
// separate windows instead of fighting over one.
package edge

import "goui/internal/appwin"

// browser selects Edge's content windows: msedge.exe, Chromium widget class.
var browser = appwin.Match{
	Name:      "Microsoft Edge",
	Processes: []string{"msedge.exe"},
	Classes:   []string{"chrome_widgetwin"},
}

// Windows lists every Edge browser window, best candidate first (visible,
// unminimized and foreground windows first). Hidden helper windows are not
// returned and nothing is restored. Each hwnd is a separate target: pass it to
// the window/control tools to run tasks in parallel, one per window.
func Windows() []appwin.Window { return appwin.List(browser) }
