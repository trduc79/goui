//go:build windows

package edge

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"goui/internal/appwin"
	"goui/internal/w32"
)

func TestWindowsShape(t *testing.T) {
	if wins := Windows(); wins == nil {
		t.Fatal("Windows() must return an empty slice, not nil")
	}
}

func TestBrowserWindowSelection(t *testing.T) {
	tests := []struct {
		class   string
		visible bool
		title   string
		want    bool
	}{
		{"Chrome_WidgetWin_1", true, "Bing", true},
		{"chrome_widgetwin_1", true, "Bing", true}, // case folding
		{"CHROME_WIDGETWIN_1", true, "Bing", true},
		{"Chrome_WidgetWin_1", false, "Bing", false}, // hidden
		{"Chrome_WidgetWin_0", true, "Bing", false},  // helper window
		{"Chrome_WidgetWin_10", true, "Bing", false}, // not exactly _1
		{"Chrome_WidgetWin_1", true, "DevTools - Bing", false},
		{"Chrome_WidgetWin_1", true, "  devtools - page", false},
		{"Chrome_WidgetWin_1", true, "DevTools - Chrome for Developers - Microsoft Edge", true}, // a page about DevTools
		{"", true, "Bing", false},
	}
	for _, tt := range tests {
		if got := browserWindow(tt.class, tt.visible, tt.title); got != tt.want {
			t.Errorf("browserWindow(%q, %v, %q) = %v, want %v", tt.class, tt.visible, tt.title, got, tt.want)
		}
	}
}

func TestFilterWindows(t *testing.T) {
	if got := filterWindows(nil); got == nil || len(got) != 0 {
		t.Fatalf("empty input = %#v, want non-nil empty", got)
	}
	in := []appwin.Window{
		{HWND: 1, Class: "Chrome_WidgetWin_1", Visible: true, Title: "Bing", PID: 1234},
		{HWND: 2, Class: "Chrome_WidgetWin_1", Visible: false, Title: "Hidden"},
		{HWND: 3, Class: "Chrome_WidgetWin_0", Visible: true},
		{HWND: 4, Class: "Chrome_WidgetWin_1", Visible: true, Title: "DevTools - Bing"},
		{HWND: 5, Class: "Chrome_WidgetWin_1", Visible: true, Title: "PWA"},
		{HWND: 6, Class: "Chrome_WidgetWin_1", Visible: true, Title: "Docs"},
	}
	out := filterWindows(in)
	if len(out) != 3 || out[0].HWND != 1 || out[1].HWND != 5 || out[2].HWND != 6 {
		t.Fatalf("filtered = %+v", out)
	}
	if got := filterWindows(in[1:4]); got == nil || len(got) != 0 {
		t.Fatalf("all dropped = %#v, want non-nil empty", got)
	}
	b, err := json.Marshal(out[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"hwnd"`, `"title"`, `"class"`, `"exe"`, `"pid"`, `"visible"`, `"minimized"`, `"foreground"`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("JSON %s lacks %s", b, key)
		}
	}
}

// edgeRunning reports whether a visible Edge browser window exists (not just
// background msedge/webview2 processes).
func edgeRunning() bool {
	found := false
	w32.EnumTopLevel(func(h uintptr) bool {
		if strings.EqualFold(w32.ProcessName(w32.WindowPID(h)), "msedge.exe") &&
			w32.IsWindowVisible(h) && strings.EqualFold(w32.ClassName(h), "Chrome_WidgetWin_1") {
			found = true
			return false
		}
		return true
	})
	return found
}

func TestLiveWindows(t *testing.T) {
	if os.Getenv("GOUIEDGE_LIVE") == "" {
		t.Skip("set GOUIEDGE_LIVE=1 to list the running Edge windows")
	}
	wins := Windows()
	if len(wins) == 0 {
		if edgeRunning() {
			t.Fatal("Edge is running but no browser window was discovered")
		}
		t.Skip("Microsoft Edge is not running")
	}
	b, err := json.MarshalIndent(wins, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("windows: %s", b)
	seen := map[uintptr]bool{}
	for _, w := range wins {
		if w.HWND == 0 {
			t.Fatalf("window without hwnd: %+v", w)
		}
		if seen[w.HWND] {
			t.Fatalf("duplicate hwnd %#x", w.HWND)
		}
		seen[w.HWND] = true
		if !w.Visible {
			t.Errorf("hidden window in the list: %+v", w)
		}
		if w.Exe != "msedge.exe" {
			t.Errorf("exe = %q", w.Exe)
		}
		if !strings.EqualFold(w.Class, "Chrome_WidgetWin_1") {
			t.Errorf("class = %q", w.Class)
		}
	}
}
