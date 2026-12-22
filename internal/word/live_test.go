//go:build windows

package word

import (
	"encoding/json"
	"os"
	"testing"
)

// Live tests are read-only and skipped unless GOUI_WORD_LIVE=1 and Word is
// already open. They never start Word and never change a document.

func liveClient(t *testing.T) *Client {
	t.Helper()
	if os.Getenv("GOUI_WORD_LIVE") == "" {
		t.Skip("set GOUI_WORD_LIVE=1 to run live read-only Word tests")
	}
	c, err := New(0)
	if err != nil {
		t.Skipf("Microsoft Word not running: %v", err)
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
	if st.Document == "" {
		t.Error("no document name")
	}
}

func TestLiveRead(t *testing.T) {
	c := liveClient(t)
	res, err := c.Read(5000)
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "read", map[string]any{
		"document":   res.Document,
		"paragraphs": len(res.Paragraphs),
		"words":      res.Words,
		"chars":      res.Chars,
		"truncated":  res.Truncated,
	})
	if res.Text == "" {
		t.Error("no document text")
	}
}

func TestLiveSnapshot(t *testing.T) {
	c := liveClient(t)
	nodes, err := c.Snapshot(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) == 0 {
		t.Error("empty snapshot")
	}
	logJSON(t, "snapshot head", nodes[:1])
}
