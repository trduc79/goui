//go:build windows

package slack

import (
	"encoding/json"
	"os"
	"testing"
)

// Live tests are read-only and skipped unless GOUISLACK_LIVE=1.

func TestLiveWindows(t *testing.T) {
	if os.Getenv("GOUISLACK_LIVE") == "" {
		t.Skip("set GOUISLACK_LIVE=1 to run live read-only Slack tests")
	}
	wins := Windows()
	if len(wins) == 0 {
		t.Fatal("no Slack windows found")
	}
	b, err := json.MarshalIndent(wins, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("windows: %s", b)
}
