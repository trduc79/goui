//go:build windows

package uia

import (
	"os"
	"strings"
	"testing"
	"time"

	"goui/internal/w32"
)

func threadListIdx(snap Snapshot) int {
	for i, e := range snap.Elements {
		if e.Type == "list" && strings.HasPrefix(e.Name, "Thread in ") {
			return i
		}
	}
	return -1
}

func threadItems(snap Snapshot) []int {
	li := threadListIdx(snap)
	if li < 0 {
		return nil
	}
	var out []int
	for i := li + 1; i < len(snap.Elements); i++ {
		e := snap.Elements[i]
		if e.Type == "listitem" && strings.Contains(e.AutomationID, "-thread-list-") {
			out = append(out, i)
		}
		if e.Type == "list" { // next list
			break
		}
	}
	return out
}

func TestProbeScrollThread(t *testing.T) {
	c := NewClient()
	foreground := w32.GetForegroundWindow()
	snap, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	li := threadListIdx(snap)
	t.Logf("thread list #%d %q rect=%+v", li, snap.Elements[li].Name, snap.Elements[li].Rect)
	items := threadItems(snap)
	t.Logf("thread items: %d", len(items))
	for _, i := range items {
		e := snap.Elements[i]
		name := strings.ReplaceAll(e.Name, "\n", "\\n")
		if len(name) > 70 {
			name = name[:70] + "..."
		}
		t.Logf("  #%d aid=%q rect=%+v off=%v name=%q", i, e.AutomationID, e.Rect, e.Offscreen, name)
	}
	if len(items) == 0 {
		t.Fatal("no thread items")
	}
	start := time.Now()
	err = c.ScrollIntoView(snap.Token, items[0])
	t.Logf("ScrollIntoView(first) err=%v took=%v", err, time.Since(start))
	time.Sleep(1200 * time.Millisecond)
	snap2, err := c.Snapshot(398726)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("after ScrollIntoView: fgSame=%v elements=%d", w32.GetForegroundWindow() == foreground, len(snap2.Elements))
	li2 := threadListIdx(snap2)
	t.Logf("thread list #%d %q rect=%+v", li2, snap2.Elements[li2].Name, snap2.Elements[li2].Rect)
	for _, i := range threadItems(snap2) {
		e := snap2.Elements[i]
		name := strings.ReplaceAll(e.Name, "\n", "\\n")
		if len(name) > 70 {
			name = name[:70] + "..."
		}
		t.Logf("  #%d aid=%q rect=%+v off=%v name=%q", i, e.AutomationID, e.Rect, e.Offscreen, name)
	}
	out := os.Getenv("TEMP") + "\\goui_uia_thread_scrolled_dump.txt"
	dumpSnapshot(c, snap2, out)
}
