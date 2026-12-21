//go:build windows

package edge

import (
	"encoding/json"
	"os"
	"testing"
)

func TestWindowsShape(t *testing.T) {
	if wins := Windows(); wins == nil {
		t.Fatal("Windows() must return an empty slice, not nil")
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
	for _, w := range wins {
		if w.HWND == 0 {
			t.Fatalf("window without hwnd: %+v", w)
		}
	}
}
