//go:build windows

package teams

import (
	"encoding/json"
	"os"
	"testing"

	"goui/internal/uia"
)

// Live tests are read-only and skipped unless GOUITEAMS_LIVE=1. They never
// select anything in the UI unless GOUITEAMS_LIVE_NAV=1 is also set.

func liveClient(t *testing.T) *Client {
	t.Helper()
	if os.Getenv("GOUITEAMS_LIVE") == "" {
		t.Skip("set GOUITEAMS_LIVE=1 to run live read-only Teams tests")
	}
	c, err := New(0)
	if err != nil {
		t.Skipf("Microsoft Teams not running: %v", err)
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

func TestLiveMinimizedSnapshot(t *testing.T) {
	liveClient(t)
	h, err := FindWindow(0)
	if err != nil {
		t.Skip(err)
	}
	c := uia.NewClient()
	defer c.Close()
	snap, err := c.Snapshot(h)
	t.Logf("snapshot while app is in its current window state: %d elements, err=%v", len(snap.Elements), err)
}

func TestLiveWindows(t *testing.T) {
	if os.Getenv("GOUITEAMS_LIVE") == "" {
		t.Skip("set GOUITEAMS_LIVE=1 to run live read-only Teams tests")
	}
	wins := Windows()
	if len(wins) == 0 {
		t.Skip("Microsoft Teams is not running")
	}
	logJSON(t, "windows", wins)
	c, err := New(wins[0].HWND)
	if err != nil {
		t.Fatalf("hwnd from Windows() is not usable: %v", err)
	}
	defer c.Close()
	if _, err := c.Status(); err != nil {
		t.Fatalf("status on listed window: %v", err)
	}
}

func TestLiveStatus(t *testing.T) {
	c := liveClient(t)
	st, err := c.Status()
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "status", st)
}

func TestLiveChats(t *testing.T) {
	c := liveClient(t)
	sb, err := c.Chats()
	if err != nil {
		t.Fatal(err)
	}
	if len(sb.Chats) == 0 {
		t.Fatal("no chats parsed")
	}
	logJSON(t, "sidebar counts", map[string]int{"chats": len(sb.Chats), "sections": len(sb.Sections)})
	for _, ch := range sb.Chats {
		if ch.Selected || ch.Unread || ch.Kind == "channel" {
			logJSON(t, "row", ch)
		}
	}
}

func TestLiveReadCurrent(t *testing.T) {
	c := liveClient(t)
	conv, err := c.ReadChat("", 5)
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "conversation", conv)
}

func TestLiveOpenCurrent(t *testing.T) {
	c := liveClient(t)
	if os.Getenv("GOUITEAMS_LIVE_NAV") == "" {
		t.Skip("set GOUITEAMS_LIVE_NAV=1 to exercise open/restore navigation")
	}
	st, err := c.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Conversation == nil || st.Conversation.Name == "" {
		t.Skip("no conversation open")
	}
	conv, err := c.OpenChat(st.Conversation.Name, 5)
	if err != nil {
		t.Fatal(err)
	}
	logJSON(t, "opened conversation", conv.Chat)
	if len(conv.Messages) == 0 {
		t.Fatal("no messages parsed after opening the current chat")
	}
}
