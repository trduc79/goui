//go:build windows

package windowsapp

import (
	"encoding/json"
	"os"
	"testing"
)

// Live tests are read-only and skipped unless GOUIWINAPP_LIVE=1. They never
// start a remote connection.

func liveClient(t *testing.T) *Client {
	t.Helper()
	if os.Getenv("GOUIWINAPP_LIVE") == "" {
		t.Skip("set GOUIWINAPP_LIVE=1 to run live read-only Windows App tests")
	}
	c, err := Open(0)
	if err != nil {
		t.Skipf("Windows App not available: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func logJSON(t *testing.T, label string, v any) {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %s", label, b)
}

func TestLiveStatus(t *testing.T) {
	c := liveClient(t)
	st, err := c.Status()
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "status", st)
	if st.View == "" {
		t.Error("selected nav view not detected")
	}
}

func TestLiveDevices(t *testing.T) {
	c := liveClient(t)
	devices, err := c.Devices()
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) == 0 {
		t.Fatal("no devices parsed")
	}
	for _, d := range devices {
		logJSON(t, "device", d)
	}
}
