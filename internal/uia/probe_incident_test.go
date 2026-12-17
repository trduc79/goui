//go:build windows

package uia

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestProbeIncidentChannel(t *testing.T) {
	c := NewClient()
	snap, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	target := -1
	for i, e := range snap.Elements {
		if e.AutomationID == "C0CNWQGN0JF" {
			target = i
			break
		}
	}
	if target < 0 {
		// channel not rendered in sidebar; try search later
		t.Fatal("channel not found in sidebar")
	}
	invoke := -1
	for i := target + 1; i < len(snap.Elements) && i < target+6; i++ {
		if snap.Elements[i].Type == "group" && strings.Contains(snap.Elements[i].ClassName, "p-channel_sidebar__channel") {
			invoke = i
			break
		}
	}
	if err := c.Invoke(snap.Token, invoke); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	snap2, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	out := os.Getenv("TEMP") + "\\goui_uia_incident_channel_dump.txt"
	dumpSnapshot(c, snap2, out)
	t.Logf("elements=%d dump=%s", len(snap2.Elements), out)
	for i, e := range snap2.Elements {
		if e.Type == "listitem" && strings.HasPrefix(e.AutomationID, "message-list_") {
			name := strings.ReplaceAll(e.Name, "\n", "\\n")
			if len(name) > 140 {
				name = name[:140] + "..."
			}
			t.Logf("#%d listitem aid=%q rect=%+v name=%q", i, e.AutomationID, e.Rect, name)
		}
		if e.Type == "button" && (strings.Contains(strings.ToLower(e.Name), "repl") || strings.Contains(strings.ToLower(e.Name), "thread")) {
			t.Logf("#%d button name=%q class=%q rect=%+v", i, e.Name, e.ClassName, e.Rect)
		}
	}
}
