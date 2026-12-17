//go:build windows

package uia

import (
	"os"
	"strings"
	"testing"
	"time"

	"goui/internal/w32"
)

func TestProbeOpenThread(t *testing.T) {
	c := NewClient()
	fgBefore := w32.GetForegroundWindow()
	snap, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	msg := -1
	replyBtn := -1
	for i, e := range snap.Elements {
		if e.AutomationID == "message-list_1797467891.174089" {
			msg = i
			continue
		}
		if msg >= 0 && e.Type == "listitem" && strings.HasPrefix(e.AutomationID, "message-list_") {
			break
		}
		if msg >= 0 && e.Type == "button" && strings.Contains(e.ClassName, "c-message__reply_count") {
			replyBtn = i
			break
		}
	}
	t.Logf("msg=%d replyBtn=%d", msg, replyBtn)
	if replyBtn < 0 {
		t.Fatal("reply button not found")
	}
	start := time.Now()
	if err := c.Expand(snap.Token, replyBtn, true); err != nil {
		t.Logf("Expand error: %v", err)
	} else {
		t.Logf("Expand ok after %v", time.Since(start))
	}
	time.Sleep(1200 * time.Millisecond)
	snap2, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	fgAfter := w32.GetForegroundWindow()
	t.Logf("foreground same=%v elements=%d", fgAfter == fgBefore, len(snap2.Elements))
	for i, e := range snap2.Elements {
		if e.Type == "list" || e.Type == "listitem" && strings.Contains(e.AutomationID, "thread") {
			name := strings.ReplaceAll(e.Name, "\n", "\\n")
			if len(name) > 100 {
				name = name[:100] + "..."
			}
			t.Logf("#%d %s aid=%q name=%q rect=%+v", i, e.Type, e.AutomationID, name, e.Rect)
		}
		if e.Type == "button" && (e.Name == "Close" || strings.Contains(e.Name, "reply") || strings.Contains(e.Name, "Repl")) {
			t.Logf("#%d button name=%q class=%q rect=%+v", i, e.Name, e.ClassName, e.Rect)
		}
	}
	if len(snap2.Elements) == len(snap.Elements) {
		// Try invokving the message list item instead.
		t.Logf("element count unchanged; trying Invoke on message listitem")
		target := -1
		for i, e := range snap2.Elements {
			if e.AutomationID == "message-list_1797467891.174089" {
				target = i
				break
			}
		}
		if target >= 0 {
			if err := c.Invoke(snap2.Token, target); err != nil {
				t.Logf("Invoke listitem error: %v", err)
			}
			time.Sleep(1200 * time.Millisecond)
			snap3, err := c.Snapshot(398726)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("after Invoke listitem: elements=%d fgSame=%v", len(snap3.Elements), w32.GetForegroundWindow() == fgBefore)
			out := os.Getenv("TEMP") + "\\goui_uia_thread_open_dump.txt"
			dumpSnapshot(c, snap3, out)
			for i, e := range snap3.Elements {
				if e.Type == "list" || e.Type == "button" && (e.Name == "Close" || strings.Contains(e.Name, "reply")) {
					name := strings.ReplaceAll(e.Name, "\n", "\\n")
					if len(name) > 100 {
						name = name[:100] + "..."
					}
					t.Logf("#%d %s aid=%q class=%q name=%q rect=%+v", i, e.Type, e.AutomationID, e.ClassName, name, e.Rect)
				}
			}
			return
		}
	}
	out := os.Getenv("TEMP") + "\\goui_uia_thread_open_dump.txt"
	dumpSnapshot(c, snap2, out)
}
