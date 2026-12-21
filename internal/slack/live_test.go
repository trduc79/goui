//go:build windows

package slack

import (
	"encoding/json"
	"os"
	"testing"
)

// TestWindowsShape checks the output contract without needing Slack to run.
func TestWindowsShape(t *testing.T) {
	if wins := Windows(); wins == nil {
		t.Fatal("Windows() must return an empty slice, not nil")
	}
}

// Live tests are read-only and skipped unless GOUISLACK_LIVE=1.

func TestLiveWindows(t *testing.T) {
	if os.Getenv("GOUISLACK_LIVE") == "" {
		t.Skip("set GOUISLACK_LIVE=1 to run live read-only Slack tests")
	}
	wins := Windows()
	if len(wins) == 0 {
		t.Skip("Slack Desktop is not running")
	}
	b, err := json.MarshalIndent(wins, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("windows: %s", b)
	c, err := New(wins[0].HWND)
	if err != nil {
		t.Fatalf("hwnd from Windows() is not usable: %v", err)
	}
	defer c.Close()
	if _, err := c.Status(); err != nil {
		t.Fatalf("status on listed window: %v", err)
	}
}
