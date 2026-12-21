//go:build windows

package edge

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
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
		want    bool
	}{
		{"Chrome_WidgetWin_1", true, true},
		{"Chrome_WidgetWin_1", false, false}, // hidden browser window
		{"Chrome_WidgetWin_0", true, false},  // helper window
		{"Chrome_WidgetWin_0", false, false},
		{"Notepad", true, false},
	}
	for _, tt := range tests {
		if got := browserWindow(tt.class, tt.visible); got != tt.want {
			t.Errorf("browserWindow(%q, %v) = %v, want %v", tt.class, tt.visible, got, tt.want)
		}
	}
}

func TestLiveWindows(t *testing.T) {
	if os.Getenv("GOUIEDGE_LIVE") == "" {
		t.Skip("set GOUIEDGE_LIVE=1 to list the running Edge windows")
	}
	wins := Windows()
	if len(wins) == 0 {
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
		if !strings.Contains(strings.ToLower(w.Class), "chrome_widgetwin_1") {
			t.Errorf("class = %q", w.Class)
		}
	}
}
