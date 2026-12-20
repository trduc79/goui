//go:build windows

package remotedesktop

import (
	"encoding/json"
	"os"
	"testing"
)

// Live tests are read-only and skipped unless GOUIRDP_LIVE=1. They never
// press Connect and never type into a dialog.

func liveClient(t *testing.T) *Client {
	t.Helper()
	if os.Getenv("GOUIRDP_LIVE") == "" {
		t.Skip("set GOUIRDP_LIVE=1 to run live read-only Remote Desktop Connection tests")
	}
	c, err := Open(0)
	if err != nil {
		t.Skipf("Remote Desktop Connection not available: %v", err)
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
	if st.Computer == "" {
		t.Error("Computer box text not read")
	}
}

func TestLiveRecentComputers(t *testing.T) {
	c := liveClient(t)
	recent, err := c.RecentComputers()
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "recent", recent)
}
